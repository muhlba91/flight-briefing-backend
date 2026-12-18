ACTIONLINT ?= actionlint
RUMDL      ?= rumdl
GITLEAKS   ?= gitleaks

.PHONY: help check lint lint-markdown lint-actions secrets

.DEFAULT_GOAL := help

help: ## list the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "%-14s %s\n", $$1, $$2}'

check: lint secrets ## run the linters and the secret scan

lint: lint-markdown lint-actions ## run all linters

lint-markdown: ## run rumdl
	$(RUMDL) check . llms.txt

lint-actions: ## run actionlint on the workflows
	$(ACTIONLINT)

secrets: ## run gitleaks over the working tree
	$(GITLEAKS) detect --no-git --source . --redact
