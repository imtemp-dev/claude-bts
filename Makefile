BINARY_NAME := bts
MODULE := github.com/imtemp-dev/claude-bts
VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -ldflags "-s -w -X $(MODULE)/pkg/version.Version=$(VERSION) -X $(MODULE)/pkg/version.Commit=$(COMMIT) -X $(MODULE)/pkg/version.Date=$(DATE)"
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
DEST := $(DESTDIR)$(BINDIR)

.PHONY: build install test lint clean release-local

build: ## Build the binary
	go build $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/bts

# The new binary is written beside the old one and renamed over it, so it
# gets a new inode.  Copying over the old file in place keeps its inode:
# hooks may be running that binary, and macOS keeps the old one's cached
# code signature and kills the new one on launch (exit 137, bts #68).
install: build ## Install to ~/.local/bin (or PREFIX=<dir>, BINDIR=<dir>, DESTDIR=<dir>)
	@mkdir -p $(DEST)
	install -m 0755 bin/$(BINARY_NAME) $(DEST)/.$(BINARY_NAME).new
	mv -f $(DEST)/.$(BINARY_NAME).new $(DEST)/$(BINARY_NAME)
	@echo "Installed to $(DEST)/$(BINARY_NAME) ($(VERSION) $(COMMIT))"

test: ## Run tests
	go test -race ./...

lint: ## Run linters
	go vet ./...
	$(shell go env GOPATH)/bin/golangci-lint run

clean: ## Remove build artifacts
	rm -rf bin/ dist/

release-local: ## Test goreleaser locally (no publish)
	goreleaser release --snapshot --clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-15s\033[0m %s\n", $$1, $$2}'
