ACTIONLINT   ?= actionlint
RUMDL        ?= rumdl
GITLEAKS     ?= gitleaks
GOLANGCILINT ?= golangci-lint
HADOLINT     ?= hadolint

ARTIFACT_NAME   := flight-briefing-backend
TESTPARALLELISM := 8
GENERATED       := internal/api/api.gen.go
OAPI_CODEGEN    := go tool oapi-codegen -config api/oapi-codegen.yaml
VERSION         ?= local
GITSHA          ?= $(shell git rev-parse --short HEAD)

.PHONY: help check lint lint-go lint-markdown lint-actions lint-containerfile fix secrets test vulncheck build clean run generate generate-check

.DEFAULT_GOAL := help

help: ## list the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "%-16s %s\n", $$1, $$2}'

check: lint test vulncheck generate-check secrets ## run all checks

lint: lint-go lint-markdown lint-actions lint-containerfile ## run all linters

lint-go: ## run golangci-lint, go vet and check go.mod
	$(GOLANGCILINT) run -c .golangci.yml
	go vet ./...
	go mod tidy -diff

lint-markdown: ## run rumdl
	$(RUMDL) check . llms.txt

lint-actions: ## run actionlint on the workflows
	$(ACTIONLINT)

lint-containerfile: ## run hadolint on the Containerfile
	$(HADOLINT) Containerfile

fix: ## format the Go code
	$(GOLANGCILINT) fmt -c .golangci.yml

secrets: ## run gitleaks over the working tree
	$(GITLEAKS) detect --no-git --source . --redact

test: ## run the unit tests
	CGO_ENABLED=1 go test -race -v -tags=all -parallel $(TESTPARALLELISM) -timeout 2h -covermode atomic -coverprofile=covprofile ./...

vulncheck: ## run govulncheck
	go tool govulncheck ./...

build: ## build the binary into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=$(VERSION) -X main.Gitsha=$(GITSHA)" -o bin/$(ARTIFACT_NAME) ./cmd/$(ARTIFACT_NAME)

clean: ## remove the build and test output
	rm -rf bin covprofile

run: ## serve the API and the internal port
	go run ./cmd/$(ARTIFACT_NAME) serve

generate: ## generate the server code from api/openapi.yaml
	$(OAPI_CODEGEN) -o $(GENERATED) api/openapi.yaml

generate-check: ## fail if the generated code is not current
	$(OAPI_CODEGEN) api/openapi.yaml | diff -u $(GENERATED) -
