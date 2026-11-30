BINARY     := oi
CMD        := ./cmd/oi
BUILD_DIR  := bin
INSTALL_DIR ?= $(HOME)/.local/bin
GO         := go
GOFMT      := gofmt
PKGS       := ./...

.PHONY: all
all: fmt-check vet lint test build ## Run fmt-check, vet, lint, test, then build (default CI-style target)

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the oi binary into bin/
	mkdir -p $(BUILD_DIR)
	$(GO) build -o $(BUILD_DIR)/$(BINARY) $(CMD)

.PHONY: install
install: build ## Build and install oi to $(INSTALL_DIR) (override with INSTALL_DIR=...)
	mkdir -p "$(INSTALL_DIR)"
	install -m 0755 $(BUILD_DIR)/$(BINARY) "$(INSTALL_DIR)/$(BINARY)"

.PHONY: install-release
install-release: ## Download and install the latest release binary for this platform (INSTALL_DIR=...)
	INSTALL_DIR="$(INSTALL_DIR)" sh scripts/install.sh

.PHONY: run
run: ## Run oi with ARGS, e.g. make run ARGS="list-remote --limit 5"
	$(GO) run $(CMD) $(ARGS)

.PHONY: test
test: ## Run the test suite
	$(GO) test $(PKGS)

.PHONY: test-verbose
test-verbose: ## Run the test suite with verbose output
	$(GO) test -v $(PKGS)

.PHONY: test-race
test-race: ## Run the test suite with the race detector
	$(GO) test -race $(PKGS)

.PHONY: cover
cover: ## Run tests with coverage and print a per-package summary
	$(GO) test -coverprofile=coverage.out $(PKGS)
	$(GO) tool cover -func=coverage.out

.PHONY: cover-html
cover-html: cover ## Open an HTML coverage report
	$(GO) tool cover -html=coverage.out

.PHONY: vet
vet: ## Run go vet
	$(GO) vet $(PKGS)

.PHONY: fmt
fmt: ## Format source files in place
	$(GOFMT) -w .

.PHONY: fmt-check
fmt-check: ## Fail if any files are not gofmt-formatted
	@unformatted=$$($(GOFMT) -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "The following files are not gofmt-formatted:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

.PHONY: lint
lint: ## Run golangci-lint if installed, otherwise fall back to vet + fmt-check
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not found, falling back to 'go vet' + fmt-check (run 'make lint-install' to get full linting)"; \
		$(MAKE) vet fmt-check; \
	fi

.PHONY: lint-install
lint-install: ## Install golangci-lint into $(shell go env GOPATH)/bin
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest

.PHONY: tidy
tidy: ## Tidy go.mod/go.sum
	$(GO) mod tidy

.PHONY: tidy-check
tidy-check: ## Fail if go.mod/go.sum aren't tidy
	@set -eu; \
	bak=$$(mktemp -d); \
	trap 'rm -rf "$$bak"' EXIT; \
	cp go.mod "$$bak/go.mod"; \
	cp go.sum "$$bak/go.sum"; \
	$(GO) mod tidy; \
	if diff -q go.mod "$$bak/go.mod" >/dev/null && diff -q go.sum "$$bak/go.sum" >/dev/null; then \
		echo "go.mod/go.sum are tidy"; \
	else \
		echo "go.mod/go.sum are not tidy; run 'make tidy'"; \
		cp "$$bak/go.mod" go.mod; \
		cp "$$bak/go.sum" go.sum; \
		exit 1; \
	fi

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf $(BUILD_DIR) dist coverage.out

.PHONY: ci
ci: fmt-check vet lint test-race ## Everything CI should run
