GO ?= go
GORELEASER ?= goreleaser
GOLANGCI_LINT ?= golangci-lint
LINT_TARGETS ?= linux/amd64 darwin/amd64 windows/amd64
GOVULNCHECK_VERSION := v1.7.0
GOVULNDB := https://vuln.go.dev
GO_MIN_VERSION := $(shell sed -n 's/^go[[:space:]][[:space:]]*//p' go.mod)
GO_MIN_TOOLCHAIN := go$(GO_MIN_VERSION)
GO_TOOLCHAIN := $(shell sed -n 's/^toolchain[[:space:]][[:space:]]*//p' go.mod)
BINARY := ag-cli
COMMAND := ./cmd/ag-cli
BIN_DIR := bin
MAN_DIR ?= dist/man/man1
RACE_PACKAGES ?= ./...
RACE_OPTIONS ?= atexit_sleep_ms=0
RELEASE_TARGETS ?= linux/amd64 linux/arm64 linux/loong64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
PLATFORM_TEST_TARGETS ?= darwin/amd64 windows/amd64
VULNCHECK_TARGETS ?= $(RELEASE_TARGETS)
VULNCHECK_PACKAGE_TARGETS ?= linux/amd64 darwin/amd64 windows/amd64
VULNCHECK_BUILD ?= 1
VULNCHECK_BINARY_DIR ?=

EXE :=
ifeq ($(strip $(GO_MIN_VERSION)),)
$(error go.mod must declare the minimum supported Go version)
endif
ifeq ($(strip $(GO_TOOLCHAIN)),)
$(error go.mod must declare the preferred release toolchain)
endif

export GOTOOLCHAIN := $(GO_TOOLCHAIN)

LOCAL_GO = GOTOOLCHAIN=local $(GO)
HOST_GOOS := $(shell $(LOCAL_GO) env GOOS 2>/dev/null)

ifeq ($(HOST_GOOS),windows)
EXE := .exe
endif

BIN := $(BIN_DIR)/$(BINARY)$(EXE)
COVERAGE_FILE ?= coverage.out
VERSION ?=
REPOSITORY ?= hust-open-atom-club/atomgit-cli
NOTES_FILE ?=
RELEASE_NAME ?=
PRERELEASE ?=

.DEFAULT_GOAL := build

.PHONY: all go-min-version go-version build cross-build install uninstall test test-min-go test-race test-contract test-contract-live test-platform-compile vet fix-check lint lint-version vulncheck fmt fmt-check docs-reference docs-reference-check docs-man docs-man-check coverage release release-snapshot publish clean help

all: lint test build

go-min-version:
	@actual="$$(GOTOOLCHAIN=$(GO_MIN_TOOLCHAIN) $(GO) env GOVERSION)"; \
	if [ "$$actual" != "$(GO_MIN_TOOLCHAIN)" ]; then \
		echo "Expected minimum Go toolchain $(GO_MIN_TOOLCHAIN), got $$actual" >&2; \
		exit 1; \
	fi; \
	echo "Minimum Go toolchain: $$actual"

go-version:
	@actual="$$($(GO) env GOVERSION)"; \
	if [ "$$actual" != "$(GO_TOOLCHAIN)" ]; then \
		echo "Expected release Go toolchain $(GO_TOOLCHAIN), got $$actual" >&2; \
		exit 1; \
	fi; \
	echo "Release Go toolchain: $$actual"

build:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN) $(COMMAND)

cross-build:
	@set -eu; \
	output_dir="$$(mktemp -d)"; \
	trap 'rm -rf "$$output_dir"' 0 HUP INT TERM; \
	for target in $(RELEASE_TARGETS); do \
		goos=$${target%/*}; \
		goarch=$${target#*/}; \
		echo "Building $$goos/$$goarch"; \
		GOOS="$$goos" GOARCH="$$goarch" CGO_ENABLED=0 \
			$(GO) build -trimpath -o "$$output_dir/ag-$$goos-$$goarch" $(COMMAND); \
	done

install:
	$(GO) install $(COMMAND)

uninstall:
	@set -eu; \
	if ! goos="$$($(LOCAL_GO) env GOOS)"; then \
		echo "Unable to query GOOS from the local Go command" >&2; \
		exit 1; \
	fi; \
	if [ -z "$$goos" ]; then \
		echo "Refusing to uninstall with an empty GOOS" >&2; \
		exit 1; \
	fi; \
	if ! gobin="$$($(LOCAL_GO) env GOBIN)"; then \
		echo "Unable to query GOBIN from the local Go command" >&2; \
		exit 1; \
	fi; \
	if [ -z "$$gobin" ]; then \
		if ! gopath="$$($(LOCAL_GO) env GOPATH)"; then \
			echo "Unable to query GOPATH from the local Go command" >&2; \
			exit 1; \
		fi; \
		case "$$goos" in \
			windows) install_root=$${gopath%%;*} ;; \
			*) install_root=$${gopath%%:*} ;; \
		esac; \
		if [ -z "$$install_root" ] || [ "$$install_root" = "/" ]; then \
			echo "Refusing to uninstall with an empty or root GOPATH" >&2; \
			exit 1; \
		fi; \
		gobin="$$install_root/bin"; \
	fi; \
	if [ -z "$$gobin" ] || [ "$$gobin" = "/" ]; then \
		echo "Refusing to uninstall with an empty or root GOBIN" >&2; \
		exit 1; \
	fi; \
	suffix=""; \
	if [ "$$goos" = "windows" ]; then suffix=".exe"; fi; \
	target="$$gobin/$(BINARY)$$suffix"; \
	echo "Removing $$target"; \
	rm -f -- "$$target"

test:
	$(GO) test ./...

# Offline fixtures also run as part of the normal test suite and existing CI.
test-contract:
	$(GO) test ./internal/apicontract ./internal/api -count=1

# An explicit invocation is the opt-in. No CLI config or default user token is read.
test-contract-live:
	@test -n "$$ATOMGIT_CONTRACT_TOKEN" -a -n "$$ATOMGIT_CONTRACT_REPO" || { \
		echo "Set dedicated ATOMGIT_CONTRACT_TOKEN and ATOMGIT_CONTRACT_REPO=owner/repo" >&2; exit 1; \
	}
	ATOMGIT_CONTRACT_LIVE=1 $(GO) test -tags=contractlive ./internal/api -run '^TestLiveAPIContracts$$' -count=1 -v

test-min-go:
	GOTOOLCHAIN=$(GO_MIN_TOOLCHAIN) $(GO) test ./...

test-race:
	GORACE="$(RACE_OPTIONS)" $(GO) test -race -count=1 $(RACE_PACKAGES)

test-platform-compile:
	@set -eu; \
	for target in $(PLATFORM_TEST_TARGETS); do \
		goos=$${target%/*}; \
		goarch=$${target#*/}; \
		echo "Compiling tests for $$goos/$$goarch"; \
		GOOS="$$goos" GOARCH="$$goarch" CGO_ENABLED=0 \
			$(GO) test -exec=true ./...; \
	done

lint-version:
	@sh scripts/check-golangci-lint.sh "$(GOLANGCI_LINT)"

vet: lint-version
	"$(GOLANGCI_LINT)" run --enable-only govet ./...

fix-check:
	$(GO) fix -diff ./...

lint: fmt-check fix-check
	@set -eu; \
	for target in $(LINT_TARGETS); do \
		goos=$${target%/*}; \
		goarch=$${target#*/}; \
		echo "Linting $$goos/$$goarch"; \
		GOOS="$$goos" GOARCH="$$goarch" "$(GOLANGCI_LINT)" run ./...; \
	done

vulncheck:
	@GO="$(GO)" \
		GOVULNCHECK_VERSION="$(GOVULNCHECK_VERSION)" \
		GOVULNDB="$(GOVULNDB)" \
		RELEASE_GO_TOOLCHAIN="$(GO_TOOLCHAIN)" \
		VULNCHECK_TARGETS="$(VULNCHECK_TARGETS)" \
		VULNCHECK_PACKAGE_TARGETS="$(VULNCHECK_PACKAGE_TARGETS)" \
		VULNCHECK_BUILD="$(VULNCHECK_BUILD)" \
		VULNCHECK_BINARY_DIR="$(VULNCHECK_BINARY_DIR)" \
		./scripts/vulncheck.sh

fmt: lint-version
	"$(GOLANGCI_LINT)" fmt ./...

fmt-check: lint-version
	"$(GOLANGCI_LINT)" fmt --diff ./...

docs-reference:
	$(GO) run ./scripts/generate-command-reference

docs-reference-check:
	$(GO) run ./scripts/generate-command-reference --check

docs-man:
	$(GO) run ./scripts/generate-manpages --output "$(MAN_DIR)"

# Manuals are build artifacts, not checked-in documentation. Verify fresh output
# against a second generation and run coverage/escaping/parser regression tests.
docs-man-check:
	@set -eu; \
	man_check_dir="$$(mktemp -d)"; \
	trap 'rm -rf "$$man_check_dir"' 0 HUP INT TERM; \
	$(GO) run ./scripts/generate-manpages --output "$$man_check_dir"; \
	$(GO) run ./scripts/generate-manpages --output "$$man_check_dir" --check
	$(GO) test ./internal/mangen ./scripts/generate-manpages

coverage:
	$(GO) test ./... -coverprofile=$(COVERAGE_FILE)
	$(GO) tool cover -func=$(COVERAGE_FILE)

release:
	@test -n "$(VERSION)" || { \
		echo "VERSION is required (example: make release VERSION=vX.Y.Z)"; \
		exit 1; \
	}
	GORELEASER="$(GORELEASER)" TAG=$(VERSION) ./scripts/build-release.sh

release-snapshot:
	@test -n "$(VERSION)" || { \
		echo "VERSION is required (example: make release-snapshot VERSION=vX.Y.Z)"; \
		exit 1; \
	}
	AG_RELEASE_SNAPSHOT=1 GORELEASER="$(GORELEASER)" TAG=$(VERSION) ./scripts/build-release.sh

publish:
	@test -n "$(VERSION)" || { \
		echo "VERSION is required (example: make publish VERSION=v0.5.0 NOTES_FILE=notes.md)"; \
		exit 1; \
	}
	@test -n "$(NOTES_FILE)" || { \
		echo "NOTES_FILE is required (example: make publish VERSION=v0.5.0 NOTES_FILE=notes.md)"; \
		exit 1; \
	}
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) build
	$(MAKE) release VERSION="$(VERSION)" GORELEASER="$(GORELEASER)"
	AG_RELEASE_CLI="$(abspath $(BIN))" node scripts/publish-atomgit-release.js \
		--repo "$(REPOSITORY)" \
		--version "$(VERSION)" \
		--dir "dist/$(VERSION)" \
		--notes-file "$(NOTES_FILE)" \
		--target "$$(git rev-parse HEAD)" $(if $(RELEASE_NAME),--name "$(RELEASE_NAME)",) $(if $(filter 1 true yes,$(PRERELEASE)),--prerelease,)

clean:
	@rm -rf $(BIN_DIR) dist
	@rm -f $(COVERAGE_FILE)

help:
	@echo "AtomGit CLI development targets:"
	@echo ""
	@echo "Build and installation:"
	@echo "  make build                  Build a local binary at $(BIN)"
	@echo "  make install                Build and install to GOBIN or GOPATH/bin"
	@echo "  make uninstall              Remove the binary from GOBIN or GOPATH/bin"
	@echo ""
	@echo "Checks:"
	@echo "  make go-min-version         Download and verify minimum Go $(GO_MIN_VERSION)"
	@echo "  make go-version             Download and verify release $(GO_TOOLCHAIN)"
	@echo "  make test                   Run the standard test suite"
	@echo "  make test-min-go            Run tests with minimum Go $(GO_MIN_VERSION)"
	@echo "  make test-contract          Run offline API contracts and regressions"
	@echo "  make test-contract-live     Opt in to dedicated-account GET-only smoke checks"
	@echo "  make test-race              Run race detection for $(RACE_PACKAGES)"
	@echo "  make test-platform-compile  Compile tests for macOS and Windows targets"
	@echo "  make lint-version           Verify the pinned golangci-lint version"
	@echo "  make vet                    Run only govet for the current platform"
	@echo "  make fix-check              Check for unapplied go fix suggestions"
	@echo "  make lint                   Check formatting, go fix, and lint all three OS targets"
	@echo "  make cross-build            Compile all seven supported release targets"
	@echo "  make vulncheck              Build and scan all $(GO_TOOLCHAIN) release binaries"
	@echo "  make coverage               Run tests and generate $(COVERAGE_FILE)"
	@echo "  make docs-reference         Regenerate docs/command-reference.md"
	@echo "  make docs-reference-check   Check command reference is up to date"
	@echo "  make docs-man               Generate section 1 manuals into MAN_DIR"
	@echo "  make docs-man-check         Check manual coverage and reproducibility"
	@echo ""
	@echo "Maintenance:"
	@echo "  make fmt                    Format Go source files with configured gofmt"
	@echo "  make release VERSION=vX.Y.Z Build a tagged release from a clean worktree"
	@echo "  make release-snapshot VERSION=vX.Y.Z"
	@echo "                              Build local test archives without tag validation"
	@echo "  make publish VERSION=vX.Y.Z NOTES_FILE=notes.md"
	@echo "                              Validate, build, upload, and verify an AtomGit Release"
	@echo "  make clean                  Remove local build, release, and coverage files"
