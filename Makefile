SHELL       := /bin/bash
.SHELLFLAGS := -ec

BINARY    := vicare-exporter
DEV_IMAGE ?= vicare-exporter:dev

# the same golangci-lint as CI (.github/workflows/ci.yaml)
GOLANGCI_LINT_VERSION ?= v2.16.0
GOVULNCHECK_VERSION   ?= v1.11.0

# `make` with no target builds the binary; `make help` lists everything.
.DEFAULT_GOAL := build

.PHONY: help
help: ## Show this help (all available targets)
	@echo "vicare-exporter: available make targets:"
	@echo ""
	@grep -hE '^[a-zA-Z0-9_.-]+:.*?## ' $(MAKEFILE_LIST) \
	  | sort \
	  | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the exporter binary (./vicare-exporter)
	go build -trimpath -o $(BINARY) ./cmd

# The exporter reads VICARE_* from the environment and from a .env file in the
# working directory or a parent; see docs/configuration.md.
.PHONY: run
run: ## Run the exporter locally (needs VICARE_CLIENT_ID, VICARE_USERNAME, VICARE_PASSWORD, e.g. in .env)
	go run ./cmd

.PHONY: image
image: ## Build the container image (DEV_IMAGE, default vicare-exporter:dev)
	docker build -t $(DEV_IMAGE) .

.PHONY: test
test: ## Run the tests with the race detector
	go test -race ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint, the same version as CI
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

.PHONY: fmt
fmt: ## Format the code with golangci-lint's formatters
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) fmt ./...

.PHONY: vuln
vuln: ## Report known vulnerabilities in code paths the exporter calls (govulncheck)
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	go mod tidy

.PHONY: test-data
test-data: ## Fetch your devices' features into internal/collector/testdata (needs the VICARE_* login)
	go run ./cmd/get-test-data

.PHONY: check
check: ## Full pre-PR check: vet, tests and lint
	@echo "==> [1/3] go vet"
	@$(MAKE) --no-print-directory vet
	@echo "==> [2/3] go test"
	@$(MAKE) --no-print-directory test
	@echo "==> [3/3] golangci-lint"
	@$(MAKE) --no-print-directory lint

.PHONY: clean
clean: ## Remove the built binary and test results
	rm -f $(BINARY) test-results.xml
