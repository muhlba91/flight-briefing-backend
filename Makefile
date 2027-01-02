ACTIONLINT   ?= actionlint
RUMDL        ?= rumdl
GITLEAKS     ?= gitleaks
GOLANGCILINT ?= golangci-lint
HADOLINT     ?= hadolint
SHELLCHECK   ?= shellcheck
SQLC         ?= sqlc
TRIVY        ?= trivy

ARTIFACT_NAME     := flight-briefing-backend
IMAGE             ?= $(ARTIFACT_NAME):local
TESTPARALLELISM   := 8
FUZZTIME          ?= 30s
GENERATED         := internal/api/api.gen.go
OAPI_CODEGEN      := go tool oapi-codegen -config api/oapi-codegen.yaml
VERSION           ?= local
GITSHA            ?= $(shell git rev-parse --short HEAD)
SBOM              ?= bin/sbom.cdx.json
DB_TEST_OWNER_URL ?= postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing_test?sslmode=disable
DB_TEST_APP_URL   ?= postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing_test?sslmode=disable

.PHONY: help check lint lint-go lint-markdown lint-actions lint-containerfile lint-shell fix secrets test fuzz vulncheck scan license-gate build smoke clean run generate generate-check

.DEFAULT_GOAL := help

help: ## list the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "%-16s %s\n", $$1, $$2}'

check: lint test vulncheck generate-check scan secrets ## run all checks

lint: lint-go lint-markdown lint-actions lint-containerfile lint-shell ## run all linters

lint-go: ## run golangci-lint and go vet
	$(GOLANGCILINT) run -c .golangci.yml
	go vet ./...

lint-markdown: ## run rumdl
	$(RUMDL) check . llms.txt

lint-actions: ## run actionlint on the workflows
	$(ACTIONLINT)

lint-containerfile: ## run hadolint on the Containerfile
	$(HADOLINT) Containerfile

lint-shell: ## run shellcheck on shell scripts
	$(SHELLCHECK) .github/scripts/*.sh

fix: ## format the Go code
	$(GOLANGCILINT) fmt -c .golangci.yml

secrets: ## run gitleaks over the working tree
	$(GITLEAKS) detect --no-git --source . --redact

test: ## run the unit and database tests
	DB_OWNER_URL=$(DB_TEST_OWNER_URL) DB_APP_URL=$(DB_TEST_APP_URL) CGO_ENABLED=1 go test -trimpath -race -v -p 1 -tags=all -parallel $(TESTPARALLELISM) -timeout 2h -covermode atomic -coverprofile=covprofile ./...

# go test fuzzes one target at a time
fuzz: ## run each fuzz target for FUZZTIME
	set -e; packages=$$(go list ./...); for package in $$packages; do \
		listed=$$(go test -list '^Fuzz' $$package); \
		for target in $$(echo "$$listed" | grep '^Fuzz'); do \
			go test -trimpath -run '^$$' -fuzz "^$$target\$$" -fuzztime $(FUZZTIME) $$package; \
		done; \
	done

vulncheck: ## run govulncheck
	go tool govulncheck ./...

# licenses of Go modules are read from the module cache
scan: ## Trivy vulnerabilities, licenses and SBOM
	go mod download
	$(TRIVY) fs --config trivy.yaml --scanners vuln .
	$(TRIVY) fs --config trivy.yaml --scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --exit-code 1 .
	$(TRIVY) fs --config trivy.yaml --scanners license --exit-code 1 .
	mkdir -p $(dir $(SBOM))
	$(TRIVY) fs --config trivy.yaml --scanners license --format cyclonedx --output $(SBOM) .
	$(MAKE) license-gate

# the license scan passes a component without a detected license, this target does not
license-gate: ## require a license for every third-party component in the SBOM
	jq -e --arg own "$$(go list -m)" \
		'[.components[]? | select(.type != "application" and .name != $$own)] | length > 0 and all(.licenses | length > 0)' \
		$(SBOM)

build: ## build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=$(VERSION) -X main.Gitsha=$(GITSHA)" -o bin/$(ARTIFACT_NAME) ./cmd/$(ARTIFACT_NAME)

smoke: ## smoke-test a built container image against PostgreSQL
	.github/scripts/smoke.sh $(IMAGE)

clean: ## remove the build and test output
	rm -rf bin covprofile

run: ## serve the API and the internal port
	go run ./cmd/$(ARTIFACT_NAME) serve

generate: ## generate the server and database code
	$(OAPI_CODEGEN) -o $(GENERATED) api/openapi.yaml
	$(SQLC) generate

generate-check: ## fail if the generated code is not current
	$(OAPI_CODEGEN) api/openapi.yaml | diff -u $(GENERATED) -
	$(SQLC) diff
