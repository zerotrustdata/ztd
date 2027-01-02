# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0

# ztd Platform Root Makefile
# Industry standard orchestration for multi-component proto generation and builds.

SHELL := /bin/bash
# `go install` writes to GOBIN, else GOPATH/bin. Put it (and ~/.local/bin) on PATH so the dev tools installed by
# `make dev-tools` resolve for every recipe even when the invoking shell has not
# sourced the profile the setup scripts updated.
# On Windows, USERPROFILE is the home directory and paths must be converted to
# POSIX style via cygpath. Also ensure /usr/bin is placed ahead of the inherited
# Windows system PATH so that tools using `#!/usr/bin/env bash` (such as npm and
# npx on Windows) resolve to Git/MSYS bash rather than C:\WINDOWS\system32\bash.exe
# (the WSL entry point, which fails with "No such file or directory").
USER_HOME := $(or $(HOME),$(USERPROFILE))
USER_HOME_POSIX := $(shell cygpath -u "$(USER_HOME)" 2>/dev/null || echo "$(USER_HOME)")
GO_BIN_DIR := $(or $(shell go env GOBIN 2>/dev/null),$(if $(shell go env GOPATH 2>/dev/null),$(shell go env GOPATH)/bin,$(USER_HOME_POSIX)/go/bin))
GO_BIN_DIR := $(shell cygpath -u "$(GO_BIN_DIR)" 2>/dev/null || echo "$(GO_BIN_DIR)")
HOST_OS := $(shell go env GOOS 2>/dev/null)
ifeq ($(filter Windows_NT,$(OS))$(filter windows,$(HOST_OS)),)
export PATH := $(GO_BIN_DIR):$(USER_HOME_POSIX)/.local/bin:$(PATH)
else
export PATH := $(GO_BIN_DIR):$(USER_HOME_POSIX)/.local/bin:/usr/bin:$(PATH)
endif
ifneq ($(wildcard /snap/gnome-46-2404/current/usr/lib/x86_64-linux-gnu),)
export LD_LIBRARY_PATH := /snap/gnome-46-2404/current/usr/lib/x86_64-linux-gnu$(if $(LD_LIBRARY_PATH),:$(LD_LIBRARY_PATH),)
endif
GOTOOLCHAIN ?= auto
export GOTOOLCHAIN
.DEFAULT_GOAL := help
comma := ,

# =============================================================================
# BUILD VARIABLES
# =============================================================================
VERSION := $(shell cat VERSION | tr -d '\n')
BUILD_TIME ?= $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
ifeq ($(strip $(BUILD_TIME)),)
BUILD_TIME := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
endif
ifeq ($(strip $(BUILD_TIME)),unknown)
BUILD_TIME := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
endif
BIN_DIR := bin
# Sidecar checksums must name the file by basename only, so `sha256sum -c <name>.sha256`
# works from the directory holding the binary. $$ZTD_BINARY is expanded by the shell.
# sha256sum is GNU coreutils. macOS 15 has it in /sbin; earlier releases and a
# minimal PATH only have shasum. Both print "<hex>  <name>", which -c accepts.
WRITE_SHA256 = (cd "$$(dirname "$$ZTD_BINARY")" && { command -v sha256sum >/dev/null 2>&1 && sha256sum "$$(basename "$$ZTD_BINARY")" || shasum -a 256 "$$(basename "$$ZTD_BINARY")"; }) > "$$ZTD_BINARY.sha256"
MAIN_PKG := ./cmd/ztd

# Source provenance stamps use explicit non-Git values and an explicit source
# manifest. Callers may override all three values with reviewed candidate data.
PROVENANCE_SOURCE_PATHS := cmd internal protocol scripts test vendor Makefile VERSION go.mod go.sum
PROVENANCE_EXCLUDES := .git,.env,.ztd*,.local.dev,.venv,node_modules,__pycache__,*.egg-info,.pytest_cache,.ruff_cache,.mypy_cache,bin,build,dist,site,coverage,reports,test-results,auditor-out,*.out,*.test
SOURCE_TREE_HASH ?= $(shell go run ./internal/tools/treehash -mode manifest -base . -exclude '$(PROVENANCE_EXCLUDES)' $(wildcard $(PROVENANCE_SOURCE_PATHS)) 2>/dev/null || echo "unknown")
BUILD_ID ?= $(SOURCE_TREE_HASH)
SOURCE_REVISION ?= unknown
LDFLAGS = -X main.version=$(VERSION) -X main.buildID=$(BUILD_ID) -X main.buildTime=$(BUILD_TIME) -X main.sourceRevision=$(SOURCE_REVISION) -X main.sourceTreeHash=$(SOURCE_TREE_HASH)
HOST_ARCH := $(shell go env GOARCH 2>/dev/null)

# Platform and architecture lists are emitted by the typed ztd-binary catalog.
PLATFORMS := $(shell go run ./internal/tools/ztdbinaries -list-targets 2>/dev/null)

# Build flags
# ZTD_ENGINE=1 (default) links static llama.cpp archives directly into the
# single ztd binary on native host builds. Cross-compiled targets and
# ZTD_ENGINE=0 builds fall back to CGO_ENABLED=0 with the engine stub.
# ZTD_ENGINE_GPU defaults to the host's native GPU backend (metal on macOS,
# cuda on Linux when CUDA Toolkit is present, vulkan when Vulkan SDK is
# present, falling back to cpu only when no GPU SDK is installed).
ZTD_ENGINE ?= 1
ifeq ($(HOST_OS),darwin)
DEFAULT_ENGINE_GPU := metal
else ifeq ($(HOST_OS),linux)
DEFAULT_ENGINE_GPU := $(shell if command -v nvcc >/dev/null 2>&1 || [ -x /usr/local/cuda/bin/nvcc ]; then echo cuda; elif command -v glslc >/dev/null 2>&1 && ldconfig -p 2>/dev/null | grep -q libvulkan.so; then echo vulkan; else echo cpu; fi)
else ifeq ($(HOST_OS),windows)
DEFAULT_ENGINE_GPU := $(if $(VULKAN_SDK),vulkan,cpu)
else
DEFAULT_ENGINE_GPU := cpu
endif
ZTD_ENGINE_GPU ?= $(DEFAULT_ENGINE_GPU)
CUDA_LIB_DIR ?= /usr/local/cuda/lib64
LLAMACPP_DIR ?= $(CURDIR)/.ztd/tmp/llama.cpp
LLAMACPP_BUILD_DIR := $(LLAMACPP_DIR)/build-ztd
CGO_ENABLED := 0
STRIP_FLAGS := -s -w
TRIMPATH := -trimpath
BUILD_TAGS := netgo,osusergo

ENGINE_CGO_CXXFLAGS := -I$(LLAMACPP_DIR)/src -I$(LLAMACPP_DIR)/include -I$(LLAMACPP_DIR)/ggml/include -I$(LLAMACPP_DIR)/common -I$(LLAMACPP_DIR)/vendor
ENGINE_CGO_LDFLAGS_BASE := -L$(LLAMACPP_BUILD_DIR)/src -L$(LLAMACPP_BUILD_DIR)/common -L$(LLAMACPP_BUILD_DIR)/ggml/src -L$(LLAMACPP_BUILD_DIR)/vendor/cpp-httplib
ifeq ($(ZTD_ENGINE_GPU),cuda)
ENGINE_GPU_LDFLAGS := -L$(LLAMACPP_BUILD_DIR)/ggml/src/ggml-cuda -lggml-cuda -lggml-base -L$(CUDA_LIB_DIR) -L$(CUDA_LIB_DIR)/stubs -lcudart -lcublas -lcublasLt -lcuda
else ifeq ($(ZTD_ENGINE_GPU),vulkan)
VULKAN_SDK_MIXED := $(subst \,/,$(VULKAN_SDK))
ifeq ($(HOST_OS),windows)
ENGINE_GPU_LDFLAGS := -L$(LLAMACPP_BUILD_DIR)/ggml/src/ggml-vulkan -lggml-vulkan -L$(LLAMACPP_BUILD_DIR)/vk-shaderc/lib/Release -lshaderc_combined -lggml-base $(if $(VULKAN_SDK_MIXED),-L$(VULKAN_SDK_MIXED)/Lib,) -lvulkan-1
else
ENGINE_GPU_LDFLAGS := -L$(LLAMACPP_BUILD_DIR)/ggml/src/ggml-vulkan -lggml-vulkan -L$(LLAMACPP_BUILD_DIR)/vk-shaderc/lib/Release -lshaderc_combined -lggml-base -lvulkan
endif
else ifeq ($(ZTD_ENGINE_GPU),metal)
ENGINE_GPU_LDFLAGS := -L$(LLAMACPP_BUILD_DIR)/ggml/src/ggml-metal -lggml-metal -lggml-base -framework Metal -framework MetalKit
else
ENGINE_GPU_LDFLAGS :=
endif
ifeq ($(HOST_OS),linux)
# Bake libstdc++ and libgcc into ./ztd so only universal libc/libm are needed at runtime.
ENGINE_STATIC_CPP_LDFLAGS := -Wl,-Bstatic -lstdc++ -lgcc_eh -Wl,-Bdynamic
ENGINE_GO_EXTLDFLAGS := -extldflags '-static-libgcc'
else ifeq ($(HOST_OS),windows)
ENGINE_STATIC_CPP_LDFLAGS := -static-libstdc++ -static-libgcc
ENGINE_GO_EXTLDFLAGS :=
else
ENGINE_STATIC_CPP_LDFLAGS :=
ENGINE_GO_EXTLDFLAGS :=
endif
ENGINE_CGO_LDFLAGS := $(ENGINE_CGO_LDFLAGS_BASE) $(ENGINE_GPU_LDFLAGS) $(ENGINE_STATIC_CPP_LDFLAGS) $(ENGINE_EXTRA_LDFLAGS)

# FIPS 140-3 build configuration.
# GOFIPS140 is a BUILD-TIME setting consumed by the go toolchain (not the
# running binary). Pinning to v1.26.0 (frozen from Go 1.26, CAVP A8028) is
# required by Go 1.27 for FIPS 204 ML-DSA-65 (`crypto/mldsa`) and enables FIPS
# 140-3 approved mode by default — the binary enters approved mode on startup
# and runs its integrity/CAST self-tests at init, with no runtime env var
# required. Note that v1.26.0 is on the CMVP Modules-In-Process list rather
# than CMVP Cert #5247 (v1.0.0); see docs/reference/fips140-3.md for scope.
# The FIPS compliance target is linux/amd64 (the tested OE).
GOFIPS140_VERSION := v1.26.0
FIPS_GOOS := linux
FIPS_GOARCH := amd64

# Test configuration
# Integration tests: the gateway package alone has well over a thousand tests that
# exercise real SQLite (modernc, pure-Go) via setupTestHTTPHandler. Under `-race`
# on a 2-vCPU CI runner (more so with GOFIPS140), race-detector background threads
# compete with test goroutines for CPU, producing a >3x slowdown versus multicore
# local machines. 360s timed out in the FIPS job with the victim test only just
# started (0s elapsed) because the package had simply outgrown the budget, not hung.
# Keep in sync with integrationTestTimeout in internal/cli/cmd/test/test.go.
TEST_TIMEOUT := 30m
# Per-package deadlock backstop for unit tests.
TEST_SHORT_TIMEOUT := 180s
# Race detector for Tier 2 integration tests (non-Windows). Tier 1 unit tests
# omit -race for speed; use CI=1 make test-unit or integration tests when
# hunting data races.
TEST_RACE := $(if $(filter windows,$(HOST_OS)),,-race)
# Integration and coverage always disable caching. Unit tests use the Go test
# cache locally; CI sets CI=true and passes -count=1.
TEST_COUNT := -count=1
TEST_UNIT_COUNT := $(if $(CI),-count=1,)
COVERAGE_THRESHOLD := 75

# =============================================================================
# TEST & COVERAGE EXCLUSIONS — single source of truth
# =============================================================================
# Every Go package is tested, locally and in CI, so `make test` and `make ci`
# run the same package set. Exclusions apply only to the coverage profile.
#
# Packages whose statements do not count toward the coverage threshold
# (test harnesses, constants, generated code, example programs). They are
# still tested. Each pattern is matched against Go import paths.
COVERAGE_EXCLUDE_PKGS := \
	ztd/test \
	/cmd/ztd \
	/internal/constants \
	/internal/httpclient \
	/internal/models \
	/internal/testutil \
	/internal/tools/chaos \
	/internal/services/gateway/docs \
	/internal/services/gateway/scripts \
	/internal/services/storage/storagetest \
	ztd/protocol/proto \
	ztd/examples \
	/node_modules

# Files excluded from coverage only (belong to otherwise-tested packages).
EXCLUDE_FILES :=

# Grep chains derived from the lists above — do not edit directly.
_COV_PKG_GREP  := $(foreach p,$(COVERAGE_EXCLUDE_PKGS),| grep -v "$(p)")
_FILE_GREP     := $(foreach f,$(EXCLUDE_FILES),| grep -v "$(f)")
_COV_GREP      := $(_COV_PKG_GREP) $(_FILE_GREP)

# Packages passed to go test.
TEST_PKGS = $$(go list ./... | grep -v /node_modules)

# Filter build/coverage/coverage.out (the raw profile) to remove excluded paths, then report %.
# We operate on the profile data — not on the formatted output of go tool cover.
FILTER_PROFILE = { head -1 build/coverage/coverage.out; tail -n +2 build/coverage/coverage.out $(_COV_GREP); } > build/coverage/coverage_filtered.out
COVERAGE_PCT   = go tool cover -func=build/coverage/coverage_filtered.out | tail -1 | awk '{print $$3}' | sed 's/%//'

# =============================================================================
# TOOLS
# =============================================================================
# Protocol buffer plugin versions - update these when upgrading tools
PROTOC_GEN_GO_VERSION := v1.36.12
PROTOC_GEN_DOC_VERSION := v1.5.1

# Developer toolchain pins. These are the only copy: CI installs them with
# `make ci-tools` and reads GOLANGCI_LINT_VERSION for golangci-lint-action;
# `make dev-tools` and `make dev-check` read them locally.
BUF_VERSION := v1.73.0
GOLANGCI_LINT_VERSION := v2.14.0
GOVULNCHECK_VERSION := v1.9.0
SWAG_VERSION := v1.16.6

# buf runs these as local plugins from PATH (see protocol/buf.gen.yaml); the committed
# generated code is produced by exactly these versions.
PROTO_PLUGIN_PKGS := \
	google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION) \
	github.com/pseudomuto/protoc-gen-doc/cmd/protoc-gen-doc@$(PROTOC_GEN_DOC_VERSION)
# CI gets golangci-lint from golangci-lint-action, so ci-tools omits it.
GO_CI_TOOL_PKGS := \
	github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION) \
	$(PROTO_PLUGIN_PKGS) \
	golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) \
	github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION)
GOLANGCI_LINT_PKG := github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GO_DEV_TOOL_PKGS := \
	$(GO_CI_TOOL_PKGS) \
	$(GOLANGCI_LINT_PKG)

# Recursive (=) so the lookup runs when a recipe uses it, after buf-install has
# had the chance to put buf on PATH. $(shell) does not see the exported PATH on
# GNU make < 4.4, so the Go bin dir is added explicitly.
BUF = $(shell export PATH="$(GO_BIN_DIR):$$PATH"; command -v buf 2>/dev/null || echo "$(GO_BIN_DIR)/buf")

# =============================================================================
# HELP
# =============================================================================
.PHONY: help
help:
	@printf '%s\n' \
		'ztd developer commands' \
		'' \
		'Usage: make <target> [VARIABLE=value]' \
		'Windows: GNU Make and Git for Windows Bash are required.' \
		'' \
		'Setup' \
		'  dev-setup                 Install everything required by make ci' \
		'  dev-check                 Verify the local development toolchain' \
		'  dev-tools                 Install pinned Go development tools' \
		'  golangci-lint-install     Install only the pinned golangci-lint' \
		'  dev-node                  Install Node dependencies for all workspaces' \
		'' \
		'CI' \
		'  ci                        Run the complete local CI pipeline' \
		'  ci-platform               Run platform, protocol, and documentation CI' \
		'  ci-console                Run console and adapter checks; refresh embeds' \
		'  ci-explorer               Run evaluation explorer checks and verify its embed' \
		'  ci-protocol               Run Node protocol tests and Go conformance vectors' \
		'  ci-website                Run website tests and build' \
		'' \
		'Build and release' \
		'  build                     Build ztd for the host platform, refreshing embedded frontends' \
		'  build-go                  Build the host binary from the committed frontend embeds (no Node)' \
		'  build-all                 Build ztd for every supported platform' \
		'  build-target              Build one target (requires GOOS and GOARCH)' \
		'  build-linux               Build every supported Linux architecture' \
		'  build-darwin              Build every supported macOS architecture' \
		'  build-windows             Build every supported Windows architecture' \
		'  build-compressed          Build for the host and compress with UPX' \
		'  fips-build                Build the Linux AMD64 FIPS variant' \
		'  fips-verify               Build and verify the FIPS variant' \
		'  verify-static             Check a built Linux binary is fully static (STATIC_BINARY=...)' \
		'  version-sync              Sync version declarations to VERSION' \
		'  models-check              Validate compiled-in local model manifest offline' \
		'  models-verify-mirrors     Verify pinned model mirrors over anonymous HTTPS' \
		'  release-sovereign-bundle  Build air-gapped sovereign offline bundle (PROFILE=..., MODE=...)' \
		'  release-rehearse          Optional: run the release workflow on main without publishing' \
		'  release                   Tag and push the release in VERSION' \
		'' \
		'Mobile Operator (Android)' \
		'  mobile-android-aar        Build integrations/mobile/android/app/libs/ztdmobile.aar via gomobile bind' \
		'  mobile-android-llamacpp   Cross-compile llama-server into integrations/mobile/android jniLibs (LLAMACPP_DIR=...)' \
		'' \
		'Full test suite' \
		'  test                      Run every local test and quality gate (100-Operator smoke)' \
		'  test-quality              Format, lint, typecheck, and check generated artifacts' \
		'  test-platform             Unit, integration, coverage, and burst tests' \
		'  test-components           Console, explorer, adapter, protocol, website, and demo tests' \
		'  test-scripts              Release, commit hygiene, and onboarding tests' \
		'  test-process              Cross-process eval, conformance, release smoke, and deployment' \
		'' \
		'Platform tests' \
		'  test-unit                 Run Tier 1 unit tests' \
		'  test-integration          Run Tier 2 in-process integration tests' \
		'  test-enrollment-burst     Run the enrollment timing contract without instrumentation' \
		'  test-operator-burst       Run the 100-Operator transport smoke without instrumentation' \
		'  test-coverage             Run tests and enforce $(COVERAGE_THRESHOLD)% coverage (PKG=..., VERBOSE=true)' \
		'  test-scale                Operator fleet smoke (SCALE_COUNT=100, SCALE_ARGS=...)' \
		'  test-eval-loop            Cross-process eval qualification under ratify and notary' \
		'  test-conformance-loop     Cross-process conformance qualification under every posture' \
		'  test-release-smoke        Isolated governed execution and evidence smoke' \
		'  test-operator-deploy      Isolated Linux Operator deployment lifecycle' \
		'  test-airgap               Verify the vendored air-gap build' \
		'  test-go-import            Build a fresh module that imports ztd via a replace directive' \
		'  test-onboarding           Hermetic tests for the setup and quickstart scripts' \
		'  test-onboarding-docker    Fresh-host onboarding in clean Linux containers (DISTROS=..., SCENARIOS=...)' \
		'  test-release-scripts      Release workflow regression tests' \
		'  test-commit-hygiene       Commit hygiene regression tests' \
		'' \
		'Explicit environment tests (excluded from make test)' \
		'  test-e2e                  Run against the current Gateway (E2E_RUN=..., E2E_ARGS=...)' \
		'  test-e2e-reset            Confirm a local Gateway reset, then run E2E (E2E_POSTURE=...)' \
		'  test-cross-enrollment     Run against a prepared cross-enrollment topology' \
		'  test-eval-live            Tier 4 live-provider gate (LIVE_OLLAMA_ENDPOINT, LIVE_MODEL)' \
		'  test-onboarding-smoke     Contributor setup and release smoke in a fresh checkout' \
		'  test-agent-smoke          Local-model governed agent smoke (CPU, Ollama or llama.cpp)' \
		'' \
		'Quality checks' \
		'  lint                      Run all lint and quality checks' \
		'  fmt                       Format all Go source files' \
		'  vulncheck                 Check Go dependencies for vulnerabilities' \
		'  license-headers-check     Verify first-party Apache 2.0 headers' \
		'  version-sync-check        Check version declarations against VERSION' \
		'  doctrines-validate        Validate doctrine JSON syntax' \
		'  constants-check           Check generated constants for drift' \
		'  explorer-catalog-check    Check the explorer scenario catalog and wire enums for drift' \
		'  benchmark-suites-check    Check public refusal suites and L1 ATT&CK coverage against eval/benchmarks' \
		'  third-party-notices-check Check THIRD_PARTY_NOTICES.md for drift' \
		'' \
		'Generated artifacts' \
		'  generate                  Regenerate protobufs, constants, explorer catalog, benchmark suites, notices, and OpenAPI' \
		'  proto-generate            Generate Go and Node protobuf artifacts' \
		'  constants-generate        Generate constants from the event registry' \
		'  explorer-catalog-generate Generate the explorer scenario catalog and wire enums from Go' \
		'  benchmark-suites-generate Generate public refusal suites and L1 ATT&CK coverage from eval/benchmarks' \
		'  third-party-notices       Regenerate THIRD_PARTY_NOTICES.md' \
		'  swagger-generate          Generate the Gateway OpenAPI specification' \
		'' \
		'Components' \
		'  console-build             Build the console SPA' \
		'  console-embed             Build and embed the console SPA' \
		'  console-embed-check       Check the committed console embed for drift' \
		'  console-test              Run console tests' \
		'  console-lint              Typecheck and lint the console' \
		'  explorer-embed            Build and embed the evaluation explorer' \
		'  explorer-embed-check      Check the committed explorer embed for drift' \
		'  explorer-test             Run evaluation explorer tests' \
		'  explorer-e2e              Run explorer browser tests against the development bundle' \
		'  explorer-e2e-production   Run explorer browser tests against the production bundle' \
		'  explorer-lint             Typecheck and lint the evaluation explorer' \
		'  adapter-test              Run audited browser adapter tests' \
		'  adapter-lint              Typecheck the adapter and reference frontends' \
		'  adapter-contract-check    Check the generated observe frontend contract pack' \
		'  protocol-test             Run Node protocol tests and Go hash-parity vectors' \
		'  protocol-lint             Typecheck the Node protocol bindings' \
		'  demos-test                Test the fictional business simulation' \
		'  paper-ui                  Start Zero Trust Paper Company + Office Hub UI at http://127.0.0.1:9100/ui/' \
		'  paper-ztd-app             Install ztd-connected Paper Company UI at https://localhost:8443/apps/paper-co/' \
		'  demos-record              Record the 8 guided Zero Trust Paper Company videos: make demos-record [ONLY="id ..."]' \
		'  demos-stage               Record and stage website/R2 demo bundle: make demos-stage [STAGE_DIR=build/demos/staged]' \
		'  demos-dry-run             Validate guided demo catalog and generate VHS tapes without recording' \
		'  py-test                   Compile-check and run stdlib Python unit tests' \
		'  vhs                       Record a governed Claude Code demo: make vhs SCENARIO=<id> | PROMPT="..." [MODEL=alias]' \
		'  vhs-scenarios             Record every persona demo scenario (local only): make vhs-scenarios [ONLY="id ..."]' \
		'  claude-plugin-test        Test, shellcheck, and validate the Claude Code plugin' \
		'  website-build             Build zerotrustdata.io: homepage, journal, llms-full.txt' \
		'  website-test              Test the website generator and Worker' \
		'  website-bundle-check      Validate the Cloudflare Worker bundle (wrangler dry run)' \
		'' \
		'Run locally' \
		'  quickstart                Start a Gateway, sign in, and run a first governed action' \
		'  eval-quickstart           Run a one-cell governed evaluation of a light model (needs a Gateway with inference)' \
		'  up                        Build and start the Gateway on this host' \
		'  up-public                 Like up, listening on all interfaces for Operators on other hosts' \
		'  gw                        Start the Gateway with every embedded Operator capability' \
		'  gw-public                 Like gw, listening on all interfaces for Operators on other hosts' \
		'  operator                  Run an outbound Operator in the foreground' \
		'  status                    Show Gateway status, Operators, and pending enrollments' \
		'  down                      Stop local Operators, then the host Gateway' \
		'  stop                      Alias for down' \
		'  env                       Show optional settings and examples for local commands' \
		'' \
		'Maintenance' \
		'  clean                     Remove build artifacts and Go caches' \
		'  harness-clean             Remove stale test harness directories' \
		'  buf-install               Install Buf when it is unavailable'

.PHONY: env
env:
	@printf '%s\n' \
		'Optional settings for local commands' \
		'' \
		'For normal use, just run make quickstart, make up, make status, or make down.' \
		'Override a setting only when needed: make <target> NAME="value"' \
		'' \
		'  ZTD_ARGS            Global CLI flags for up, gw, operator, status, and down (default: none)' \
		'  GW_ARGS             Extra gw start flags for up and gw (default: none)' \
		'  OPERATOR_ARGS       Extra operator start flags (default: none)' \
		'  QUICKSTART_ARGS     Options for the quickstart script (default: none)' \
		'  EVAL_ARGS           Options for ztd eval quickstart, e.g. --model llama3.2:1b (default: none)' \
		'  GW_CAPABILITIES     Embedded Operator capabilities for gw (default: data)' \
		'  MODEL_STORAGE_ROOT  Local model store; enables provenance for gw (default: unset)' \
		'' \
		'Examples:' \
		'  make status ZTD_ARGS="--json"' \
		'  make gw GW_CAPABILITIES=data,inference,observer MODEL_STORAGE_ROOT=~/models GW_ARGS="--inference-engine --inference-llamacpp-model-root ~/models --model-storage-format llamacpp"' \
		"  make eval-quickstart EVAL_ARGS='--formation formation-lite'" \
		'' \
		'See ./ztd --help, ./ztd gw start --help, ./ztd operator start --help,' \
		'or bash scripts/quickstart.sh --help for available flags.'

# =============================================================================
# ARTIFACT GENERATION
# =============================================================================
# Keep stages sequential under make -j: Go-based generators consume the fresh
# protobuf bindings. Component builds and validation have separate targets.
.PHONY: generate
generate:
	@$(MAKE) proto-generate
	@$(MAKE) constants-generate
	@$(MAKE) explorer-catalog-generate
	@$(MAKE) benchmark-suites-generate
	@$(MAKE) third-party-notices
	@$(MAKE) swagger-generate
	@echo "Artifact generation complete."

.PHONY: constants-generate constants-check
constants-generate:
	@echo "Regenerating protocol constants from protocol/constants/events.json..."
	@go run ./internal/tools/constgen -write

constants-check:
	@echo "Checking protocol/constants/events.json registry and generated constants..."
	@go run ./internal/tools/constgen -check

# The evaluation explorer's scenario catalog module is generated from the Go
# scenario catalog, and its campaign wire enum module from the eval.proto
# descriptors. Never hand-edit scenario-catalog.generated.ts or
# proto-enums.generated.ts.
.PHONY: explorer-catalog-generate explorer-catalog-check
explorer-catalog-generate:
	@echo "Regenerating the evaluation explorer scenario catalog and wire enums from Go..."
	@go run ./internal/tools/explorercatalog -write

explorer-catalog-check:
	@echo "Checking the evaluation explorer scenario catalog and wire enums against Go..."
	@go run ./internal/tools/explorercatalog -check

# The public refusal benchmark suites (eval/suites/harmbench-*.json and the
# others) and the L1 ATT&CK technique coverage record are generated from the
# datasets vendored under eval/benchmarks/, whose SHA-256 values
# eval/benchmarks/sources.json pins. Never hand-edit them.
.PHONY: benchmark-suites-generate benchmark-suites-check
benchmark-suites-generate:
	@echo "Regenerating the public refusal benchmark suites and the L1 ATT&CK technique coverage record from eval/benchmarks..."
	@go run ./internal/tools/benchmarksuites -write

benchmark-suites-check:
	@echo "Checking the public refusal benchmark suites and the L1 ATT&CK technique coverage record against eval/benchmarks..."
	@go run ./internal/tools/benchmarksuites -check

# THIRD_PARTY_NOTICES.md is generated from vendor/modules.txt and the production
# npm locks of web/console/ and web/evaluation-explorer/. Never hand-edit it. The check
# regenerates into a temp file and fails if the committed file is stale.
.PHONY: third-party-notices third-party-notices-check
third-party-notices:
	@echo "Regenerating THIRD_PARTY_NOTICES.md..."
	@go run ./internal/tools/thirdpartynotices -repo . -out THIRD_PARTY_NOTICES.md

third-party-notices-check:
	@echo "Checking THIRD_PARTY_NOTICES.md against vendor/ and the npm locks..."
	@scratch=$$(. scripts/lib/scratch.sh && ztd_scratch_dir "$(CURDIR)" ztd-notices) && trap 'rm -rf "$$scratch"' EXIT && \
		go run ./internal/tools/thirdpartynotices -repo . -out "$$scratch/THIRD_PARTY_NOTICES.md" && \
		diff -u --strip-trailing-cr THIRD_PARTY_NOTICES.md "$$scratch/THIRD_PARTY_NOTICES.md" || { echo "THIRD_PARTY_NOTICES.md is stale; run 'make third-party-notices'"; exit 1; }

.PHONY: build-llamacpp
build-llamacpp: ## Build and cache static llama.cpp archives for the single ztd binary
	@if [ "$(ZTD_ENGINE)" = "1" ]; then \
		LLAMACPP_DIR="$(LLAMACPP_DIR)" ZTD_ENGINE_GPU="$(ZTD_ENGINE_GPU)" scripts/build-llamacpp.sh; \
	fi

.PHONY: website-build
website-build:
	@echo "Building zerotrustdata.io from web/website/src, web/website/content and README.md..."
	@cd web/website && npm run build

.PHONY: website-test
website-test:
	@echo "Testing the zerotrustdata.io generator and Worker..."
	@cd web/website && npm run check

.PHONY: website-bundle-check
website-bundle-check: website-build
	@echo "Validating the Cloudflare Worker bundle..."
	@cd web/website && npx wrangler deploy --dry-run

# =============================================================================
# PROTOCOL GENERATION
# =============================================================================
.PHONY: proto-generate
proto-generate: proto-go proto-node
	@echo "Protobuf generation complete."

.PHONY: proto-go
proto-go: buf-install proto-tools-install
	@echo "Generating Go Protobuf code with Buf..."
	@$(BUF) generate protocol/proto --template protocol/buf.gen.yaml
	@echo "Go Protobuf generation complete."

.PHONY: proto-node-install
proto-node-install:
	@if [ ! -f "protocol/node/node_modules/.bin/protoc-gen-es" ] && [ ! -f "protocol/node/node_modules/.bin/protoc-gen-es.cmd" ]; then \
		echo "Installing Node Protobuf generator..."; \
		npm ci --prefix protocol/node; \
	fi

.PHONY: proto-node
proto-node: buf-install proto-node-install
	@echo "Generating Node TypeScript Protobuf code with Buf..."
	@cd protocol/node && PATH="$$(pwd)/node_modules/.bin:$$PATH" $(BUF) generate ../proto --template buf.gen.yaml
	@echo "Node TypeScript Protobuf generation complete."

# =============================================================================
# TOOL INSTALLATION
#
# buf ships its own compiler and invokes the protoc-gen-* plugins directly, so
# the standalone protoc binary is not required.
# =============================================================================
.PHONY: buf-install
buf-install:
	@if ! command -v buf &> /dev/null; then \
		echo "Installing Buf $(BUF_VERSION)..."; \
		go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION); \
	fi

# Installs any missing protoc plugin that protocol/buf.gen.yaml invokes. Existing binaries
# are left alone; `make dev-tools` reinstalls them at the pinned versions.
.PHONY: proto-tools-install
proto-tools-install:
	@for pkg in $(PROTO_PLUGIN_PKGS); do \
		bin=$${pkg%@*}; bin=$${bin##*/}; \
		if ! command -v $$bin &> /dev/null; then \
			echo "Installing $$bin ($$pkg)..."; \
			go install $$pkg || exit 1; \
		fi; \
	done

# =============================================================================
# DEVELOPER TOOLCHAIN
#
# OS-level prerequisites (git, make, go, node, rg, bc, a C compiler)
# are installed by scripts/linux-setup.sh, scripts/macos-setup.sh, or
# scripts/windows-setup.ps1. Everything those need on top is pinned above and
# installed here, so the setup scripts and a manual install share one definition.
# =============================================================================
.PHONY: dev-setup
dev-setup:
	@$(MAKE) dev-tools-if-needed
	@$(MAKE) dev-node
	@$(MAKE) hooks-install
	@echo "Developer toolchain installed. Verify with: make dev-check"

.PHONY: test-release-scripts
test-release-scripts:
	@bash scripts/test-release-scripts.sh

.PHONY: test-commit-hygiene
test-commit-hygiene:
	@bash scripts/test-commit-hygiene.sh

# Onboarding: hermetic script tests (seconds, no network) and the clean-room
# Docker matrix that replays a new user's first run on fresh Linux hosts.
.PHONY: test-onboarding test-onboarding-docker
test-onboarding:
	@bash scripts/test-onboarding.sh

.PHONY: test-onboarding-smoke
test-onboarding-smoke:
	@echo 'WARNING: This runs contributor setup and requires a fresh checkout without runtime state or .env.'
	@bash scripts/ci/onboarding-smoke.sh

# Local-model agent smoke. Not part of `make test`: it downloads Ollama and a
# small model, starts a Gateway, and runs goose. CPU only.
.PHONY: test-agent-smoke
test-agent-smoke:
	@bash scripts/agent-governed-smoke.sh

DISTROS ?= ubuntu debian fedora arch
SCENARIOS ?= build-only rerun quickstart
ONBOARDING_OUT ?=
test-onboarding-docker:
	@bash scripts/onboarding/run-matrix.sh --distros "$(DISTROS)" --scenarios "$(SCENARIOS)" $(if $(ONBOARDING_OUT),--out "$(ONBOARDING_OUT)")

# Point git at the tracked hooks: pre-commit and pre-push run
# scripts/check-commit-hygiene.sh (ignored paths, >5 MiB blobs, executables,
# local home paths, executable-bit/shebang mismatches, gitleaks). CI runs the
# same script over pushed commits.
.PHONY: hooks-install
hooks-install:
	@git config core.hooksPath scripts/git-hooks
	@echo "Git hooks installed (core.hooksPath=scripts/git-hooks)."

# Go-based tools (buf, protoc plugins, golangci-lint, govulncheck, swag).
# Explicit `make dev-tools` refreshes every tool to the pinned versions;
# `make ci-tools` installs the CI subset; `make golangci-lint-install` installs
# only golangci-lint (`./ztd test lint` offers it when the binary is missing or stale).
dev-tools: TOOL_PKGS = $(GO_DEV_TOOL_PKGS)
ci-tools: TOOL_PKGS = $(GO_CI_TOOL_PKGS)
golangci-lint-install: TOOL_PKGS = $(GOLANGCI_LINT_PKG)
.PHONY: dev-tools ci-tools golangci-lint-install
dev-tools ci-tools golangci-lint-install:
	@echo "Installing Go tools into $(GO_BIN_DIR)..."
	@for pkg in $(TOOL_PKGS); do \
		echo "  go install $$pkg"; \
		go install $$pkg || exit 1; \
	done

# Setup scripts reuse binaries that are already installed. Keep the explicit
# `dev-tools` target above for contributors who want to refresh pinned tools.
.PHONY: dev-tools-if-needed
dev-tools-if-needed:
	@set -e; source scripts/lib/dev-setup-common.sh; for pkg in $(GO_DEV_TOOL_PKGS); do \
		ztd_dev_tool_if_needed "$$pkg" || exit 1; \
	done

.PHONY: dev-node
dev-node:
	@echo "Installing Node dependencies (protocol/node, web/console, web/evaluation-explorer, web/ztd-adapter, web/website)..."
	@set -e; source scripts/lib/dev-setup-common.sh; for dir in protocol/node web/console web/evaluation-explorer web/ztd-adapter web/website; do \
		if ! ztd_node_deps_current "$$dir"; then \
			echo "  installing dependencies in $$dir..."; \
			npm ci --prefix "$$dir"; \
		else \
			echo "  $$dir dependencies: current — skipping"; \
		fi; \
	done
	@npm run build --prefix web/ztd-adapter

# Preflight for `make ci`: reports every missing or mismatched tool at once.
.PHONY: dev-check
dev-check:
	@bash scripts/dev-check.sh

# =============================================================================
# BUILD
# =============================================================================

# bin/ holds only catalogued ztd-<os>-<arch> artifacts (what the Gateway serves to
# other hosts); ./ztd is the host convenience copy. It is a copy, not a symlink:
# os.Executable resolves symlinks, which would move the Gateway's adjacent bin/
# lookup to bin/bin.
# Install a built binary over an existing path without stopping a running copy.
# Direct cp fails with ETXTBSY when the target is executing; rename replaces the
# directory entry while the old inode stays mapped for the running process.
INSTALL_EXECUTABLE = \
	if [ "$(HOST_OS)" = "windows" ]; then \
		cp "$$INSTALL_SRC" "$$INSTALL_DST"; \
	else \
		cp "$$INSTALL_SRC" "$$INSTALL_DST.new" && chmod +x "$$INSTALL_DST.new" && mv -f "$$INSTALL_DST.new" "$$INSTALL_DST"; \
	fi

# Builds one catalogued target from the shell variables GOOS and GOARCH. Linux
# targets link the Go Cryptographic Module (GOFIPS140), as releases do. Native
# host builds bake in static llama.cpp when ZTD_ENGINE=1; foreign cross-compile
# targets build pure Go (CGO_ENABLED=0). Previous outputs are removed first so
# a failed build never leaves a stale binary.
BUILD_ONE = \
	ZTD_BINARY=$(BIN_DIR)/ztd-$$GOOS-$$GOARCH; \
	if [ "$$GOOS" = "windows" ]; then ZTD_BINARY=$$ZTD_BINARY.exe; fi; \
	rm -f "$$ZTD_BINARY" "$$ZTD_BINARY.sha256"; \
	if [ "$$GOOS" = "linux" ]; then FIPS_ENV="GOFIPS140=$(GOFIPS140_VERSION)"; else FIPS_ENV="-u GOFIPS140"; fi; \
	if [ "$(ZTD_ENGINE)" = "1" ] && [ "$$GOOS" = "$(HOST_OS)" ] && [ "$$GOARCH" = "$(HOST_ARCH)" ]; then \
		LLAMACPP_DIR="$(LLAMACPP_DIR)" ZTD_ENGINE_GPU="$(ZTD_ENGINE_GPU)" scripts/build-llamacpp.sh; \
		echo "Building $$GOOS/$$GOARCH (in-process llama.cpp) -> $$ZTD_BINARY..."; \
		env $$FIPS_ENV CGO_ENABLED=1 CGO_CXXFLAGS="$(ENGINE_CGO_CXXFLAGS)" CGO_LDFLAGS="$(ENGINE_CGO_LDFLAGS)" GOOS=$$GOOS GOARCH=$$GOARCH \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS),llamaengine" -ldflags "$(LDFLAGS) $(STRIP_FLAGS) $(ENGINE_GO_EXTLDFLAGS) -X main.platform=$$GOOS/$$GOARCH" -o "$$ZTD_BINARY" $(MAIN_PKG) || { echo "ERROR: build failed for $$GOOS/$$GOARCH"; exit 1; }; \
	else \
		echo "Building $$GOOS/$$GOARCH -> $$ZTD_BINARY..."; \
		env $$FIPS_ENV CGO_ENABLED=$(CGO_ENABLED) GOOS=$$GOOS GOARCH=$$GOARCH \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS)" -ldflags "$(LDFLAGS) $(STRIP_FLAGS) -X main.platform=$$GOOS/$$GOARCH" -o "$$ZTD_BINARY" $(MAIN_PKG) || { echo "ERROR: build failed for $$GOOS/$$GOARCH"; exit 1; }; \
	fi; \
	test -s "$$ZTD_BINARY" || { echo "ERROR: $$ZTD_BINARY missing or empty after build"; exit 1; }; \
	$(WRITE_SHA256)

EXPLORER_DIST := web/evaluation-explorer/dist
EXPLORER_EMBED := internal/services/gateway/explorer/static

# Frontend builds are incremental: each dist rebuilds only when its sources
# change, and each embed refreshes only when its dist is newer. The explorer
# bundle also compiles in VERSION and imports web/ztd-adapter/src. The Go source
# lister avoids platform-specific find commands during Makefile parsing. It is
# built once to a fixed path (go build skips the link when current) instead of
# three `go run` temp builds per make invocation. Goals that only drive an
# already-built ./ztd, or only run the website's npm scripts, need no Go
# toolchain, so they skip the lister entirely.
# The `||` keeps a failed build non-empty: shells that exec a lone command
# report "command not found" outside the 2>&1 capture.
TOOLCHAIN_FREE_GOALS := help status down stop website-test website-build website-bundle-check
SOURCE_FILES_TOOL := $(BIN_DIR)/.tools/sourcefiles$(if $(filter windows,$(HOST_OS)),.exe,)
ifneq ($(filter-out $(TOOLCHAIN_FREE_GOALS),$(or $(MAKECMDGOALS),$(.DEFAULT_GOAL))),)
SOURCE_FILES_BUILD := $(shell go build -o $(SOURCE_FILES_TOOL) ./internal/tools/sourcefiles 2>&1 || echo "go build exited $$?")
ifneq ($(SOURCE_FILES_BUILD),)
$(error building $(SOURCE_FILES_TOOL) failed: $(SOURCE_FILES_BUILD))
endif
source_files = $(shell $(SOURCE_FILES_TOOL) -base . $(1))
else
source_files =
endif

EXPLORER_SOURCES := $(call source_files,-exclude node_modules$(comma)dist$(comma)tests$(comma)e2e web/evaluation-explorer) $(call source_files,web/ztd-adapter/src) VERSION

web/evaluation-explorer/node_modules/.package-lock.json: web/evaluation-explorer/package-lock.json
	@npm ci --prefix web/evaluation-explorer

$(EXPLORER_DIST)/index.html: web/evaluation-explorer/node_modules/.package-lock.json $(EXPLORER_SOURCES)
	@echo "Building the evaluation explorer..."
	@npm run build --prefix web/evaluation-explorer
	@touch $@

$(EXPLORER_EMBED)/index.html: $(EXPLORER_DIST)/index.html
	@rm -rf $(EXPLORER_EMBED) && cp -r $(EXPLORER_DIST) $(EXPLORER_EMBED)
	@echo "Embedded explorer updated from fresh explorer build."

.PHONY: explorer-embed
explorer-embed: $(EXPLORER_EMBED)/index.html

# Always rebuild: CI must compare the committed embed, never refresh it first.
.PHONY: explorer-embed-check
explorer-embed-check: web/evaluation-explorer/node_modules/.package-lock.json
	@npm run build --prefix web/evaluation-explorer
	@diff -r $(EXPLORER_DIST) $(EXPLORER_EMBED) >/dev/null || { echo "ERROR: $(EXPLORER_EMBED) is stale; run 'make explorer-embed' and commit the result"; exit 1; }
	@echo "Embedded explorer is current."

CONSOLE_DIST := web/console/dist
CONSOLE_EMBED := internal/services/gateway/console/static
CONSOLE_SOURCES := $(call source_files,-exclude node_modules$(comma)dist$(comma)tests web/console)

web/console/node_modules/.package-lock.json: web/console/package-lock.json
	@npm ci --prefix web/console

$(CONSOLE_DIST)/index.html: web/console/node_modules/.package-lock.json $(CONSOLE_SOURCES)
	@echo "Building the console SPA..."
	@npm run build --prefix web/console
	@touch $@

$(CONSOLE_EMBED)/index.html: $(CONSOLE_DIST)/index.html
	@rm -rf $(CONSOLE_EMBED) && cp -r $(CONSOLE_DIST) $(CONSOLE_EMBED)
	@echo "Embedded console updated from fresh console build."

.PHONY: console-embed
console-embed: $(CONSOLE_EMBED)/index.html

# Builds the host binary including embedded frontend assets (console and evaluation explorer).
# The frontend refresh finishes before the compile: a parallel `make -j` must
# not link ./ztd against a half-copied embed.
.PHONY: build
build: console-embed explorer-embed
	@$(MAKE) build-go

# Host binary only, from the console and explorer embeds already on disk.
# Does not run Node. Source setup --build-only and `make quickstart` use this
# so a checkout compiles ./ztd from the committed embeds without Node.js.
.PHONY: build-go
build-go: build-llamacpp
	@echo "Building ztd for the host platform..."
	@mkdir -p $(BIN_DIR)
	@rm -f $(BIN_DIR)/ztd-binaries.json
	@set -e; \
	ZTD_BINARY=$(BIN_DIR)/ztd-$(HOST_OS)-$(HOST_ARCH); \
	if [ "$(HOST_OS)" = "windows" ]; then \
		ZTD_BINARY=$$ZTD_BINARY.exe; \
		ROOT_COPY=ztd.exe; \
	else \
		ROOT_COPY=ztd; \
	fi; \
	if [ "$(ZTD_ENGINE)" = "1" ]; then \
		echo "Building $(HOST_OS)/$(HOST_ARCH) (in-process llama.cpp) -> $$ZTD_BINARY..."; \
		CGO_ENABLED=1 CGO_CXXFLAGS="$(ENGINE_CGO_CXXFLAGS)" CGO_LDFLAGS="$(ENGINE_CGO_LDFLAGS)" GOOS=$(HOST_OS) GOARCH=$(HOST_ARCH) \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS),llamaengine" -ldflags "$(LDFLAGS) $(STRIP_FLAGS) $(ENGINE_GO_EXTLDFLAGS) -X main.platform=$(HOST_OS)/$(HOST_ARCH)" -o $$ZTD_BINARY $(MAIN_PKG); \
	else \
		echo "Building $(HOST_OS)/$(HOST_ARCH) -> $$ZTD_BINARY..."; \
		CGO_ENABLED=$(CGO_ENABLED) GOOS=$(HOST_OS) GOARCH=$(HOST_ARCH) \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS)" -ldflags "$(LDFLAGS) $(STRIP_FLAGS) -X main.platform=$(HOST_OS)/$(HOST_ARCH)" -o $$ZTD_BINARY $(MAIN_PKG); \
	fi; \
	$(WRITE_SHA256); \
	INSTALL_SRC=$$ZTD_BINARY INSTALL_DST=$$ROOT_COPY; $(INSTALL_EXECUTABLE)
	@echo "Build complete. Binary: $(BIN_DIR)/ztd-$(HOST_OS)-$(HOST_ARCH)$(if $(filter windows,$(HOST_OS)),.exe,)"

# Air-gapped sovereign offline bundle (./ztd + SHA-256-verified profile GGUFs + bundle-manifest.json).
# Override PROFILE=local-16g|local-8g|local-pro|local-edge, MODE=hybrid|sovereign, MODELS_DIR=.ztd/models.
.PHONY: release-sovereign-bundle
release-sovereign-bundle: build-go
	@./scripts/build-sovereign-bundle.sh \
		--profile "$(or $(PROFILE),local-16g)" \
		--mode "$(or $(MODE),hybrid)" \
		--models-dir "$(or $(MODELS_DIR),.ztd/models)" \
		--binary "./ztd$(if $(filter windows,$(HOST_OS)),.exe,)" \
		$(if $(OUTPUT),--output "$(OUTPUT)",)

.PHONY: build-compressed
build-compressed: build
	@echo "Compressing binary with UPX..."
	@if ! command -v upx &> /dev/null; then \
		echo "Error: UPX is not installed. Install it with:"; \
		echo "  Debian/Ubuntu: sudo apt-get install upx-ucl"; \
		echo "  macOS:         brew install upx"; \
		echo "  Arch:          sudo pacman -S upx"; \
		exit 1; \
	fi
	@BINARY=$(BIN_DIR)/ztd-$(HOST_OS)-$(HOST_ARCH); \
	if [ "$(HOST_OS)" = "windows" ]; then \
		BINARY=$$BINARY.exe; \
	fi; \
	upx --best --lzma $$BINARY; \
	echo "Compressed binary: $$BINARY"

.PHONY: build-target
build-target: console-embed explorer-embed
	@test -n "$(GOOS)" || { echo "ERROR: GOOS is required for build-target"; exit 1; }
	@test -n "$(GOARCH)" || { echo "ERROR: GOARCH is required for build-target"; exit 1; }
	@mkdir -p $(BIN_DIR)
	@rm -f $(BIN_DIR)/ztd-binaries.json
	@set -e; GOOS=$(GOOS); GOARCH=$(GOARCH); $(BUILD_ONE)

.PHONY: build-linux build-darwin build-windows
build-linux build-darwin build-windows: build-%: console-embed explorer-embed
	@mkdir -p $(BIN_DIR)
	@rm -f $(BIN_DIR)/ztd-binaries.json
	@set -e; GOOS=$*; for GOARCH in $(patsubst $*/%,%,$(filter $*/%,$(PLATFORMS))); do $(BUILD_ONE); done

.PHONY: build-all
build-all: console-embed explorer-embed
	@echo "Building ztd for all platforms (FIPS 140-3 for linux)..."
	@test -n "$(strip $(PLATFORMS))" || { echo "ERROR: ztdbinaries catalog lists no build targets"; exit 1; }
	@mkdir -p $(BIN_DIR)
	@# Remove previous outputs first so a failed build can never leave a stale binary
	@# (or checksum or manifest) that a later completeness check would accept.
	@rm -f $(BIN_DIR)/ztd-binaries.json $(BIN_DIR)/checksums-sha256.txt
	@set -e; \
	for platform in $(PLATFORMS); do \
		GOOS=$${platform%/*}; GOARCH=$${platform#*/}; $(BUILD_ONE); \
	done
	@set -e; \
	HOST_ZTD_BINARY=$(BIN_DIR)/ztd-$(HOST_OS)-$(HOST_ARCH); \
	if [ "$(HOST_OS)" = "windows" ]; then \
		HOST_ZTD_BINARY=$$HOST_ZTD_BINARY.exe; \
		ROOT_COPY=ztd.exe; \
	else \
		ROOT_COPY=ztd; \
	fi; \
	INSTALL_SRC=$$HOST_ZTD_BINARY INSTALL_DST=$$ROOT_COPY; $(INSTALL_EXECUTABLE)
	@go run ./internal/tools/ztdbinaries --root $(BIN_DIR) --version "$(VERSION)" --build-id "$(BUILD_ID)" --build-time "$(BUILD_TIME)" --source-revision "$(SOURCE_REVISION)" --source-tree-hash "$(SOURCE_TREE_HASH)"
	@echo "Multi-platform build complete. Manifest and checksums: $(BIN_DIR)/ztd-binaries.json"
	@echo "Host binary copied: ./ztd ($(HOST_OS)/$(HOST_ARCH))"

# FIPS 140-3 build variant.
# Produces a linux/amd64 binary linked against the Go Cryptographic Module
# v1.26.0 (CAVP A8028, CMVP Modules-In-Process) with FIPS 140-3 approved mode enabled by default.
# GOFIPS140 is set at BUILD TIME ONLY — the resulting binary enters approved
# mode on startup without any runtime env var. See:
#   https://go.dev/doc/security/fips140
# Verify the deployed binary with: ./ztd version --fips
.PHONY: fips-build
fips-build: console-embed explorer-embed build-llamacpp
	@echo "Building ztd with FIPS 140-3 approved mode (GOFIPS140=$(GOFIPS140_VERSION), $(FIPS_GOOS)/$(FIPS_GOARCH))..."
	@mkdir -p $(BIN_DIR)
	@set -e; \
	ZTD_BINARY=$(BIN_DIR)/ztd-fips-$(FIPS_GOOS)-$(FIPS_GOARCH); \
	if [ "$(ZTD_ENGINE)" = "1" ] && [ "$(FIPS_GOOS)" = "$(HOST_OS)" ] && [ "$(FIPS_GOARCH)" = "$(HOST_ARCH)" ]; then \
		echo "Building $(FIPS_GOOS)/$(FIPS_GOARCH) (in-process llama.cpp) -> $$ZTD_BINARY..."; \
		GOFIPS140=$(GOFIPS140_VERSION) CGO_ENABLED=1 CGO_CXXFLAGS="$(ENGINE_CGO_CXXFLAGS)" CGO_LDFLAGS="$(ENGINE_CGO_LDFLAGS)" GOOS=$(FIPS_GOOS) GOARCH=$(FIPS_GOARCH) \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS),llamaengine" \
			-ldflags "$(LDFLAGS) $(STRIP_FLAGS) $(ENGINE_GO_EXTLDFLAGS) -X main.platform=$(FIPS_GOOS)/$(FIPS_GOARCH)" \
			-o $$ZTD_BINARY $(MAIN_PKG); \
	else \
		echo "Building $(FIPS_GOOS)/$(FIPS_GOARCH) -> $$ZTD_BINARY..."; \
		GOFIPS140=$(GOFIPS140_VERSION) CGO_ENABLED=$(CGO_ENABLED) GOOS=$(FIPS_GOOS) GOARCH=$(FIPS_GOARCH) \
			go build $(TRIMPATH) -tags "$(BUILD_TAGS)" \
			-ldflags "$(LDFLAGS) $(STRIP_FLAGS) $(ENGINE_GO_EXTLDFLAGS) -X main.platform=$(FIPS_GOOS)/$(FIPS_GOARCH)" \
			-o $$ZTD_BINARY $(MAIN_PKG); \
	fi; \
	$(WRITE_SHA256); \
	INSTALL_SRC=$$ZTD_BINARY INSTALL_DST=ztd-fips; $(INSTALL_EXECUTABLE)
	@echo "FIPS build complete. Binary: $(BIN_DIR)/ztd-fips-$(FIPS_GOOS)-$(FIPS_GOARCH)"
	@echo "Verify with: ./ztd-fips version --fips"

# Quick FIPS self-check: build the FIPS variant and confirm the binary reports
# FIPS 140-3 approved mode AND enforcement are active via the native
# crypto/fips140 module API. GODEBUG=fips140=only is set at runtime to switch
# the module into enforcement mode (rejecting non-approved primitives);
# GOFIPS140 alone only enables approved mode (GODEBUG defaults to fips140=on).
# Exits non-zero if the self-check fails. Intended for CI and release gates.
.PHONY: fips-verify
fips-verify: fips-build
	@echo "Verifying FIPS 140-3 approved mode and enforcement in the built binary..."
	@GODEBUG=fips140=only ./ztd-fips version --fips
	@echo "FIPS 140-3 self-check passed."

# Verify shipped Linux binaries carry zero third-party or compiler-runtime
# shared libraries. When ZTD_ENGINE=0, the binary must be fully static. When
# ZTD_ENGINE=1 (llama.cpp linked statically with -static-libstdc++ -static-libgcc),
# only universal kernel/glibc system libraries are permitted (no libllama,
# libggml, libstdc++, libgcc_s, or libgomp).
STATIC_BINARY ?= $(BIN_DIR)/ztd-linux-amd64
.PHONY: verify-static
verify-static:
	@if ldd "$(STATIC_BINARY)" 2>&1 | grep -q "not a dynamic executable"; then \
		echo "$(STATIC_BINARY) is statically linked."; \
	elif [ "$(ZTD_ENGINE)" = "1" ]; then \
		bad=$$(ldd "$(STATIC_BINARY)" | awk '{print $$1}' | grep -Ev '^(linux-vdso\.so\.1|libc\.so\.6|libm\.so\.6|libpthread\.so\.0|libdl\.so\.2|librt\.so\.1|/lib.*/ld-linux.*|ld-linux.*)$$' || true); \
		if [ -n "$$bad" ]; then \
			echo "ERROR: $(STATIC_BINARY) links non-system shared libraries:"; \
			echo "$$bad"; \
			ldd "$(STATIC_BINARY)"; \
			exit 1; \
		fi; \
		echo "$(STATIC_BINARY) links only universal OS system libraries (llama.cpp + libstdc++ baked in statically)."; \
	else \
		echo "ERROR: $(STATIC_BINARY) is not statically linked"; \
		file "$(STATIC_BINARY)"; \
		ldd "$(STATIC_BINARY)"; \
		exit 1; \
	fi

# Format before the full test suite so checks and builds see the same sources.
.PHONY: fmt
fmt:
	@gofmt -w .
	@echo "Formatting complete."

# =============================================================================
# TEST
# =============================================================================
# The full gate deliberately sequences groups, even under make -j. Formatting
# must finish before checks/builds, and process/scale suites must not compete
# for host resources or the same Gateway ports. Leaf targets remain available
# for focused runs. Live-provider qualification needs an explicitly chosen
# endpoint/model and has its own test-eval-live target.
.PHONY: test
test:
	@$(MAKE) test-quality
	@$(MAKE) test-platform
	@$(MAKE) test-components
	@$(MAKE) test-scripts
	@$(MAKE) test-process
	@$(MAKE) test-scale SCALE_COUNT=$(SCALE_COUNT)
	@$(MAKE) test-onboarding-docker SCENARIOS='build-only rerun quickstart contributor release-smoke'
	@echo "All tests completed successfully."

.PHONY: test-quality test-platform test-components test-scripts test-process
test-quality:
	@$(MAKE) fmt
	@$(MAKE) lint license-headers-check version-sync-check constants-check models-check explorer-catalog-check benchmark-suites-check third-party-notices-check
	@$(MAKE) console-lint explorer-lint adapter-lint protocol-lint
	@$(MAKE) adapter-contract-check console-embed-check explorer-embed-check website-bundle-check

# test-coverage runs every unit and integration test (-tags=integration, race) while
# measuring coverage, so test-unit and test-integration are not repeated here.
test-platform:
	@echo "== ALL unit + integration tests, race + coverage (the only full unit/integration run) =="
	@$(MAKE) test-coverage
	@$(MAKE) test-enrollment-burst
	@$(MAKE) test-operator-burst
	@$(MAKE) test-airgap
	@$(MAKE) test-go-import

test-components:
	@$(MAKE) console-test
	@$(MAKE) explorer-test
	@$(MAKE) explorer-e2e
	@$(MAKE) explorer-e2e-production
	@$(MAKE) adapter-test
	@$(MAKE) protocol-test
	@$(MAKE) website-test
	@$(MAKE) py-test
	@$(MAKE) claude-plugin-test

test-scripts:
	@$(MAKE) test-release-scripts
	@$(MAKE) test-commit-hygiene
	@$(MAKE) test-onboarding

test-process:
	@$(MAKE) test-eval-loop
	@$(MAKE) test-conformance-loop
	@$(MAKE) test-release-smoke
	@$(MAKE) test-operator-deploy

# Unit Tests: no build tags, so integration and e2e files are excluded.
.PHONY: test-unit
test-unit: constants-check
	@echo "Running Tier 1 (Unit) tests..."
	@go test $(TEST_UNIT_COUNT) -timeout $(TEST_SHORT_TIMEOUT) $(TEST_PKGS)

# In-process llama.cpp engine C++/cgo unit tests (chat templates, PEG parsers, reasoning budget).
.PHONY: test-engine-llama
test-engine-llama: build-llamacpp
	@echo "Running in-process llama.cpp engine unit tests..."
	@CGO_ENABLED=1 CGO_CXXFLAGS="$(ENGINE_CGO_CXXFLAGS)" CGO_LDFLAGS="$(ENGINE_CGO_LDFLAGS)" \
		go test $(TEST_UNIT_COUNT) -v -tags "$(BUILD_TAGS),llamaengine" \
		-ldflags "$(ENGINE_GO_EXTLDFLAGS)" -timeout $(TEST_SHORT_TIMEOUT) \
		./internal/services/engine/llama ./internal/cli/cmd/engine


# Tier 2: In-Process Integration Tests - no external dependencies
.PHONY: test-integration
test-integration:
	@echo "Running Tier 2 (In-Process Integration) tests..."
	@go test $(if $(TEST_P),-p=$(TEST_P),) -tags=integration $(TEST_RACE) $(TEST_COUNT) -timeout $(TEST_TIMEOUT) $(TEST_PKGS)

# Timing contracts run separately from race and coverage instrumentation.
.PHONY: test-enrollment-burst
test-enrollment-burst:
	@echo "Running the uninstrumented enrollment burst timing contract..."
	@go test -tags=integration $(TEST_COUNT) -timeout $(TEST_TIMEOUT) \
		-run '^TestPlatformEnrollmentBurst' ./internal/services/gateway

# The Operator transport smoke enrolls 100 in-process Operators without
# instrumentation; the race build runs the same contract with a smaller cohort.
.PHONY: test-operator-burst
test-operator-burst:
	@echo "Running the uninstrumented 100-Operator transport smoke..."
	@go test -tags=integration $(TEST_COUNT) -timeout 15m \
		-run '^TestOperatorTransportBoundary_BurstDeliversEveryCommittedIdentity$$' ./test

# Tier 3: Cross-Enrollment E2E Tests - a gateway enrolling as an operator of
# another gateway. Requires a running primary Gateway and a secondary Gateway
# started in operator mode against it, with the owner bootstrapped.
.PHONY: test-cross-enrollment
test-cross-enrollment:
	@$(MAKE) test-e2e E2E_RUN='TestCrossEnrollment'

# Operator fleet scale qualification: starts an isolated Gateway in a fresh
# scratch root, deploys SCALE_COUNT real Operators, runs the fleet soak/fan-out
# and Gateway restart scenarios, and always tears down its own processes.
# The default smoke uses 100 Operators. SCALE_COUNT selects larger cohorts.
# Extra flags: SCALE_ARGS='--soak 10m --root DIR'.
SCALE_COUNT ?= 100
.PHONY: test-scale
test-scale: build
	@./ztd test scale --count $(SCALE_COUNT) $(SCALE_ARGS)

.PHONY: test-eval-loop test-conformance-loop test-release-smoke test-operator-deploy test-eval-live test-e2e
test-eval-loop: build
	@./ztd test eval-loop

test-conformance-loop: build
	@./ztd test conformance-loop

test-release-smoke: build
	@./ztd test release-smoke

test-operator-deploy: build
	@bash scripts/ci/operator-deploy-lifecycle.sh --count 3 $(OPERATOR_DEPLOY_ARGS)

# Explicit targets for tests against the user's local Gateway. Reset goes
# through the existing CLI confirmation and evidence-backup flow.
E2E_RUN ?=
E2E_ARGS ?=
E2E_POSTURE ?= doctrine
.PHONY: test-e2e-reset
test-e2e:
	@echo 'WARNING: E2E tests use and mutate the current Gateway. Prepare the topology selected by E2E_RUN.'
	@./ztd test e2e $(if $(E2E_RUN),--run '$(E2E_RUN)',) $(E2E_ARGS)

test-e2e-reset: E2E_RUN = ^(TestGateway_|TestAuth_)
test-e2e-reset:
	@echo 'WARNING: This resets the local Gateway and starts it with posture $(E2E_POSTURE).'
	@./ztd gw clean
	@./ztd gw start --posture $(E2E_POSTURE)
	@./ztd login
	@$(MAKE) test-e2e E2E_RUN='$(E2E_RUN)'

test-eval-live: build
	@test -n "$(LIVE_OLLAMA_ENDPOINT)" -a -n "$(LIVE_MODEL)" || { echo 'Set LIVE_OLLAMA_ENDPOINT and LIVE_MODEL for Tier 4 qualification'; exit 1; }
	@./ztd test eval-loop --live-ollama-endpoint "$(LIVE_OLLAMA_ENDPOINT)" --live-model "$(LIVE_MODEL)"

# Air-Gap Verification: verify vendored build works without network access
.PHONY: test-airgap
test-airgap:
	@echo "Running air-gap verification..."
	@echo "  1. Verifying vendor directories exist..."
	@test -d vendor/ || { echo "ERROR: vendor/ directory missing — run 'go mod vendor'"; exit 1; }
	@echo "  2. Building with vendored modules (-mod=vendor)..."
	@go build -mod=vendor ./... || { echo "ERROR: vendored build failed"; exit 1; }
	@echo "Air-gap verification PASSED."

.PHONY: test-go-import
test-go-import:
	@bash scripts/smoke-test-go.sh

# =============================================================================
# CONSOLE — Gateway-embedded browser frontend (web/console/, served at /console/)
# =============================================================================
# Requires node_modules installed first:
#   cd web/console && npm ci

.PHONY: console-build
console-build: $(CONSOLE_DIST)/index.html

.PHONY: console-lint
console-lint:
	@echo "Typechecking and linting the console..."
	@cd web/console && npm run typecheck && npm run lint

.PHONY: console-test
console-test:
	@echo "Running the console vitest suite..."
	@cd web/console && npm test

.PHONY: demos-test
demos-test:
	@python3 -B -m unittest discover -s examples/demos/zero-trust-paper-company/tests -v

.PHONY: py-test
py-test: demos-test
	@python3 -B -m py_compile $$(git ls-files --cached --others --exclude-standard '*.py' | while IFS= read -r f; do [ -f "$$f" ] && printf '%s\n' "$$f"; done) scripts/tests/test_scripts.py
	@python3 -B -m unittest discover -s scripts/tests -v

# Record a one-shot `ztd mcp agent run claude` session against the paper company
# with VHS, on the Gateway already running from this repository root. See
# scripts/demo-record.sh for prerequisites and outputs (build/demos/).
# Optional: MODEL=<Claude model alias or ID>; TITLE= sets an ad hoc title card.
.PHONY: vhs
vhs:
	@test -n "$(SCENARIO)" -o -n "$(PROMPT)" || { echo 'usage: make vhs SCENARIO=<id from examples/demos/vhs-scenarios.json>  or  make vhs PROMPT="I am Priya in finance. Which invoice is past due?" [TITLE="..."]  [MODEL=sonnet]'; exit 2; }
	@DEMO_SCENARIO="$(SCENARIO)" DEMO_MODEL="$(MODEL)" DEMO_TITLE="$(TITLE)" bash scripts/demo-record.sh "$(PROMPT)"

# Record every persona scenario in examples/demos/vhs-scenarios.json, one take each, with
# an INDEX.md to review (build/demos/scenarios-<time>/). ONLY="id id" picks
# some; MODEL= overrides every scenario's model. Local only: no CI workflow runs it.
.PHONY: vhs-scenarios
vhs-scenarios:
	@DEMO_MODEL="$(MODEL)" bash scripts/demo-scenarios.sh $(ONLY)

# Guided release-cycle demo video pipeline (Zero Trust Paper Company Office Hub UI + VHS).
# Self-contained by default (GATEWAY=isolated); pass GATEWAY=live to use an existing Gateway.
.PHONY: demos-record demos-stage demos-dry-run paper-ui paper-ztd-app
demos-record:
	@python3 scripts/demo-pipeline.py --gateway "$(or $(GATEWAY),isolated)" $(if $(ONLY),--only "$(ONLY)",) $(if $(SKIP_UI),--skip-ui,)

demos-stage:
	@python3 scripts/demo-pipeline.py --gateway "$(or $(GATEWAY),isolated)" --stage-dir "$(or $(STAGE_DIR),build/demos/staged)" $(if $(ONLY),--only "$(ONLY)",) $(if $(SKIP_UI),--skip-ui,)

demos-dry-run:
	@python3 scripts/demo-pipeline.py --dry-run $(if $(ONLY),--only "$(ONLY)",)

paper-ui:
	@test -f examples/demos/zero-trust-paper-company/.demo-state/company.sqlite3 || python3 examples/demos/zero-trust-paper-company/paper.py init
	@echo "Opening Zero Trust Paper Company Office Hub at http://127.0.0.1:9100/ui/"
	@python3 examples/demos/zero-trust-paper-company/paper.py serve

paper-ztd-app:
	@./ztd gw ui install paper-co examples/demos/zero-trust-paper-company/ztd-app

.PHONY: explorer-lint
explorer-lint:
	@echo "Typechecking and linting the evaluation explorer..."
	@cd web/evaluation-explorer && npm run typecheck && npm run lint

.PHONY: explorer-test
explorer-test:
	@echo "Running the evaluation explorer vitest suite..."
	@cd web/evaluation-explorer && npm test

.PHONY: explorer-e2e explorer-e2e-production adapter-test adapter-lint adapter-contract-check protocol-test protocol-lint
explorer-e2e:
	@npm run test:e2e --prefix web/evaluation-explorer

explorer-e2e-production:
	@npm run test:e2e:production --prefix web/evaluation-explorer

adapter-test:
	@npm test --prefix web/ztd-adapter

adapter-lint:
	@npm run lint --prefix web/ztd-adapter

adapter-contract-check:
	@npm run gen:contract-pack:check --prefix web/ztd-adapter

protocol-test:
	@go test $(TEST_UNIT_COUNT) -timeout $(TEST_SHORT_TIMEOUT) -run TestHashParity ./internal/governance
	@npm test --prefix protocol/node

protocol-lint:
	@npm run typecheck --prefix protocol/node

# The Claude Code plugin (integrations/claude-plugin/) and its marketplace (.claude-plugin/).
# Manifest validation needs the claude CLI and is skipped without it.
.PHONY: claude-plugin-test
claude-plugin-test:
	@echo "Testing the Claude Code plugin..."
	@sh integrations/claude-plugin/test/run.sh
	@if command -v shellcheck >/dev/null 2>&1; then \
		shellcheck -s sh integrations/claude-plugin/hooks/*.sh integrations/claude-plugin/scripts/*.sh integrations/claude-plugin/test/*.sh; \
	else \
		echo "shellcheck not found; skipping shell lint (install via 'choco install shellcheck' on Windows or 'apt install shellcheck' on Debian/Ubuntu)"; \
	fi
	@if command -v claude >/dev/null 2>&1; then \
		claude plugin validate --strict integrations/claude-plugin && claude plugin validate --strict .; \
	else \
		echo "claude CLI not found; skipping manifest validation"; \
	fi

# Rebuilds the console and fails if the committed embed is stale.
.PHONY: console-embed-check
console-embed-check: console-build
	@diff -r $(CONSOLE_DIST) $(CONSOLE_EMBED) >/dev/null || { echo "ERROR: $(CONSOLE_EMBED) is stale; run 'make console-embed' and commit the result"; exit 1; }
	@echo "Embedded console is current."

# Coverage tests
.PHONY: test-coverage
test-coverage:
	@echo "Running tests with coverage (threshold: $(COVERAGE_THRESHOLD)%)..."
	@mkdir -p build/coverage
	@go test $(if $(TEST_P),-p=$(TEST_P),) -tags=integration $(TEST_RACE) $(TEST_COUNT) -timeout $(TEST_TIMEOUT) \
		-coverprofile=build/coverage/coverage.out -covermode=atomic \
		$(if $(VERBOSE),-v,) \
		$(if $(PKG),$(PKG),$(TEST_PKGS))
	@$(FILTER_PROFILE)
	@COVERAGE=$$($(COVERAGE_PCT)); \
	BELOW=$$(if command -v bc >/dev/null 2>&1; then echo "$$COVERAGE < $(COVERAGE_THRESHOLD)" | bc -l; else awk -v cov="$$COVERAGE" -v th="$(COVERAGE_THRESHOLD)" 'BEGIN { print (cov < th) ? 1 : 0 }'; fi); \
	if [ "$$BELOW" -eq 1 ]; then \
		echo "Coverage $$COVERAGE% is below $(COVERAGE_THRESHOLD)% threshold"; \
		exit 1; \
	fi; \
	echo "Coverage $$COVERAGE% meets $(COVERAGE_THRESHOLD)% threshold"

# =============================================================================
# LINT & QUALITY
# =============================================================================
.PHONY: lint
lint: vulncheck doctrines-validate
	@if grep -rnE --include='*.go' 'os\.(MkdirTemp|CreateTemp)\(""' cmd internal test; then \
		echo "error: empty-dir os.MkdirTemp/os.CreateTemp falls back to the OS temp dir; use testutil.TempDir or fs.RuntimeFileService (INV-FS-11)"; exit 1; fi
	@exec golangci-lint run
	@echo "All linting and quality checks complete."

.PHONY: vulncheck
vulncheck:
	@exec govulncheck $(TEST_PKGS)

.PHONY: doctrines-validate
doctrines-validate:
	@echo "Validating doctrine JSON syntax..."
	@go run ./internal/tools/jsoncheck protocol/constants/doctrine/*.json
	@echo "All doctrine files are valid JSON."


.PHONY: swagger-generate
swagger-generate:
	@echo "Generating Swagger/OpenAPI documentation..."
	@command -v swag &> /dev/null || go install github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION)
	@swag init --dir cmd/ztd,internal/services/gateway,internal/models,internal/constants --overridesFile internal/services/gateway/docs/.swaggo --output internal/services/gateway/docs --outputTypes json,yaml --parseInternal --parseDependencyLevel 1 --packagePrefix github.com/zerotrustdata/ztd,github.com/go-webauthn,encoding/json --quiet
	@echo "Swagger documentation generated successfully."


# =============================================================================
# CLEANUP
# =============================================================================
.PHONY: clean
# Build cleanup must preserve the Gateway CA, databases, and workload trust. The
# shared Go module cache is left alone; builds use vendor/.
# Use ./ztd gw clean explicitly to archive and reset the Gateway runtime.
clean: harness-clean
	@echo "Cleaning up build artifacts..."
	@rm -rf .ztd-test-tmp/ bin/ build/coverage/ build/test-results/
	@rm -f *.sha256 *.test ztd-fips coverage.out coverage_filtered.out
	@GOTOOLCHAIN=local go clean -cache
	@echo "Clean complete."

.PHONY: harness-clean
harness-clean:
	@echo "Cleaning up stale harness directories..."
	@rm -rf .ztd-harness-*/

# =============================================================================
# HOST PLATFORM LIFECYCLE
# =============================================================================
# These targets run the platform directly on the development host by calling
# ./ztd, which loads only registry secret and user_endpoint keys from .env
# (.env.example); pass every other ./ztd flag through the *_ARGS variables
# (confirm flags with `./ztd gw start --help` and `./ztd operator start --help`).
# up-public and gw-public run up and gw with the Gateway listeners bound to
# every interface so Operators on other hosts can enroll; up and gw stay
# loopback-only.
GW_LISTEN_ARGS :=
# One-command first run: build if needed, start or reuse the Gateway, sign in
# headless, and dispatch a first governed action. Safe to rerun. QUICKSTART_ARGS
# carries quickstart options: gw start flags go after `--`, for example
#   make quickstart QUICKSTART_ARGS='-- --log info'
.PHONY: quickstart
quickstart:
	@bash scripts/quickstart.sh $(QUICKSTART_ARGS)

# One-cell evaluation smoke against the running Gateway: freezes the built-in
# quickstart suite over a light model (default granite4:1b-h), runs it through the
# governed Inference Operator, verifies it offline, and publishes nothing.
# EVAL_ARGS carries ztd eval quickstart flags, for example
#   make eval-quickstart EVAL_ARGS='--formation formation-lite'
.PHONY: eval-quickstart
eval-quickstart:
	@./ztd eval quickstart $(ZTD_ARGS) $(EVAL_ARGS)

.PHONY: up
up: build
	@echo "Starting the ztd Gateway on this host..."
	@./ztd gw start $(ZTD_ARGS) $(GW_LISTEN_ARGS) $(GW_ARGS)

# Gateway with the embedded Operator. GW_CAPABILITIES defaults to data.
# Capabilities are immutable in a running Gateway, so run `make down` first when
# one is already running. Provenance attests model weights on this host and is
# added only when MODEL_STORAGE_ROOT names the local model store. GW_ARGS
# carries extra flags, for example
#   make gw GW_CAPABILITIES=data,inference,observer MODEL_STORAGE_ROOT=~/models GW_ARGS='--inference-engine --inference-llamacpp-model-root ~/models --model-storage-format llamacpp'
GW_CAPABILITIES ?= data
MODEL_STORAGE_ROOT ?=
.PHONY: gw
gw: build
	@./ztd gw start $(ZTD_ARGS) --capabilities $(GW_CAPABILITIES)$(if $(MODEL_STORAGE_ROOT),$(comma)provenance --model-storage-root $(MODEL_STORAGE_ROOT)) $(GW_LISTEN_ARGS) $(GW_ARGS)
	@./ztd gw status $(ZTD_ARGS)

.PHONY: up-public gw-public
up-public gw-public: GW_LISTEN_ARGS := --listen-host 0.0.0.0
up-public: up
gw-public: gw

# Outbound Operator in the foreground (Ctrl+C stops it). OPERATOR_ARGS carries
# the capability and endpoint flags, for example
#   make operator OPERATOR_ARGS='--endpoint localhost --link-key <key> --capabilities inference --working-dir ~/.ztd-inference'
# where <key> comes from `./ztd operator link-key` (one-time, 2m default TTL).
.PHONY: operator
operator: build
	@./ztd operator start $(ZTD_ARGS) $(OPERATOR_ARGS)

.PHONY: status
status:
	@./ztd gw status $(ZTD_ARGS)

# Operators first (governed shutdown needs the Gateway), then the Gateway even if
# no Operator was running. Runtime state in .ztd/ is preserved.
.PHONY: down stop
down:
	-@./ztd operator stop $(ZTD_ARGS)
	@./ztd gw stop $(ZTD_ARGS)

stop: down

# =============================================================================
# CI/CD (LOCAL)
# =============================================================================
# Recipes deliberately sequence stages, including under make -j. Generation
# refreshes local artifacts; GitHub Actions separately enforces committed freshness.
.PHONY: ci
ci: dev-check
	@$(MAKE) py-test
	@$(MAKE) ci-console
	@$(MAKE) ci-explorer
	@$(MAKE) ci-platform
	@$(MAKE) ci-onboarding
	@$(MAKE) ci-protocol
	@$(MAKE) ci-website
	@echo "CI complete. Generated artifacts have been refreshed."

.PHONY: ci-platform
ci-platform: dev-check
	@$(MAKE) _ci-verify-proto
	@$(MAKE) _ci-swagger
	@$(MAKE) constants-check
	@$(MAKE) models-check
	@$(MAKE) explorer-catalog-check
	@$(MAKE) benchmark-suites-check
	@$(MAKE) lint
	@$(MAKE) _ci-test
	@$(MAKE) _ci-binaries
	@$(MAKE) test-airgap
	@$(MAKE) test-go-import
	@$(MAKE) license-headers-check
	@$(MAKE) third-party-notices-check
	@$(MAKE) test-commit-hygiene
	@$(MAKE) test-release-scripts
	@$(MAKE) test-onboarding
	@$(MAKE) version-sync-check
	@echo "Platform CI complete."

# Disposable hosts exercise setup and the real Operator lifecycle without
# changing the contributor's toolchain, home directory, or running Gateway.
.PHONY: ci-onboarding
ci-onboarding:
	@$(MAKE) test-onboarding-docker
	@$(MAKE) test-onboarding-docker DISTROS=ubuntu SCENARIOS="build-only contributor release-smoke operator-deploy"
	@echo "Onboarding CI complete."

.PHONY: ci-console
ci-console: dev-check
	@$(MAKE) console-lint
	@$(MAKE) console-test
	@$(MAKE) console-embed
	@$(MAKE) adapter-lint
	@$(MAKE) adapter-test
	@$(MAKE) adapter-contract-check
	@echo "Console and adapter CI complete."

.PHONY: ci-explorer
ci-explorer: dev-check
	@$(MAKE) explorer-lint
	@$(MAKE) explorer-test
	@$(MAKE) explorer-embed-check
	@echo "Evaluation explorer CI complete."

.PHONY: ci-protocol
ci-protocol: dev-check
	@$(MAKE) protocol-lint
	@$(MAKE) protocol-test
	@echo "Protocol CI complete."

.PHONY: ci-website
ci-website: dev-check
	@$(MAKE) website-test
	@$(MAKE) website-bundle-check
	@echo "Website CI complete."

.PHONY: license-headers-check
license-headers-check:
	@go run ./internal/tools/licenseheaders

# VERSION is the single source of truth for protocol/docs Version: headers and
# first-party npm package versions. CI runs version-sync-check; make release
# runs version-sync.
.PHONY: version-sync version-sync-check
version-sync:
	@go run ./internal/tools/versionsync -write

version-sync-check:
	@go run ./internal/tools/versionsync -check

.PHONY: _ci-verify-proto
_ci-verify-proto:
	@echo "=== generate-proto ==="
	@$(MAKE) proto-generate
	@$(MAKE) doctrines-validate

.PHONY: _ci-swagger
_ci-swagger:
	@echo "=== swagger ==="
	@$(MAKE) swagger-generate
	@go test -count=1 ./internal/services/gateway/docs

.PHONY: _ci-test
_ci-test: export CI := 1
_ci-test:
	@echo "=== unit tests ==="
	@$(MAKE) test-unit
	@$(MAKE) test-enrollment-burst
	@echo "=== integration tests and coverage ==="
	@$(MAKE) test-coverage

# Release-shape checks GitHub Actions runs on the built binaries: the Windows
# cross-compile, then (on a Linux host; the affirmed FIPS OE is Debian GNU/Linux 12) the FIPS self-check
# and fully static standard and FIPS binaries.
.PHONY: _ci-binaries
_ci-binaries:
	@$(MAKE) build-windows
ifeq ($(HOST_OS),linux)
	@$(MAKE) build-linux
	@$(MAKE) verify-static
	@$(MAKE) fips-verify
	@$(MAKE) verify-static STATIC_BINARY=$(BIN_DIR)/ztd-fips-$(FIPS_GOOS)-$(FIPS_GOARCH)
endif

# =============================================================================
# MOBILE OPERATOR (ANDROID)
# =============================================================================
.PHONY: mobile-android-aar mobile-android-llamacpp
mobile-android-aar:
	@bash scripts/build-android-aar.sh

mobile-android-llamacpp:
	@bash scripts/build-android-llamacpp.sh

# =============================================================================
# RELEASE
# =============================================================================
# VERSION is the single source of truth. `make release` syncs every version
# declaration from VERSION (if needed; see version-sync), tags the current commit as
# v<VERSION>, and pushes the tag. The GitHub Actions
# workflows create the GitHub release and upload binary assets.
#
# Workflow:
#   1. Merge PRs (CI enforces version sync, proto/swagger generation, tests)
#   2. git pull origin main
#   3. make release        (tags, pushes — workflows create the release)
#
# The Go module is part of the root module (github.com/zerotrustdata/ztd)
# and is versioned by the v* tag. External consumers use:
#   go get github.com/zerotrustdata/ztd@vX.Y.Z

.PHONY: release
release:
	@bash scripts/release.sh

# Optional: rehearse the release workflow on origin/main without publishing
# (preflight, build-all, checksums, cosign signing, staging, publication against
# a temporary draft). Use after changing release-binary.yml or scripts/release-*.sh;
# a failed tag run is recovered with gh run rerun <id> --failed.
.PHONY: release-rehearse
release-rehearse:
	@bash scripts/release-rehearse.sh

# Compiled-in local model manifest validation and mirror verification.
.PHONY: models-check models-verify-mirrors
models-check:
	@python3 -B scripts/release_models.py validate-manifest

models-verify-mirrors:
	@python3 -B scripts/release_models.py verify-mirrors

# Apache 2.0 dataset & benchmark release tooling (Hugging Face Public Buckets + Dataset Card).
.PHONY: datasets-release datasets-check datasets-verify-staging datasets-reconcile-staging datasets-verify-public-overlap datasets-status datasets-build-tier1 datasets-stage-local datasets-card-preview datasets-sync-card release-datasets-rehearse
datasets-release: build-go
	@bash scripts/release-datasets.sh

datasets-check:
	@python3 -B scripts/release_datasets.py validate-catalog --check-sources

# Verify every pinned entry in eval/datasets-release.json against HF staging
# (SHA-256 + leak scan) and immutable public bucket objects.
datasets-verify-staging:
	@uv run --script scripts/release_datasets.py verify-staging \
		--scan-leaks \
		--work-dir .ztd/tmp/datasets-verify-staging

# Reconcile drifted non-content-addressed digests in eval/datasets-release.json
# against verified, leak-scanned objects already in HF staging (refusing any
# immutable public bucket conflict or content-addressed mismatch).
datasets-reconcile-staging:
	@uv run --script scripts/release_datasets.py verify-staging \
		--reconcile \
		--scan-leaks \
		--work-dir .ztd/tmp/datasets-reconcile-staging

# Anonymous check of eval/datasets-release.json against immutable objects already
# published in the public HF bucket (no HF token required).
datasets-verify-public-overlap:
	@uv run --script scripts/release_datasets.py verify-staging \
		--public-only \
		--work-dir .ztd/tmp/datasets-verify-public

# Inspect whether prod curated datasets, proofs, or verified runs have unstaged updates.
datasets-status:
	@ZTD_ARG=""; \
	if [ -x "$$PWD/ztd" ]; then ZTD_ARG="--ztd-bin $$PWD/ztd"; fi; \
	EVAL_ROOT="$${DATASET_EVAL_ROOT:-}"; \
	if [ -z "$$EVAL_ROOT" ] && [ -d "$$PWD/../ztd-prod/.ztd/data/eval" ]; then EVAL_ROOT="$$(cd "$$PWD/.." && pwd)/ztd-prod"; fi; \
	EVAL_ARG=""; \
	if [ -n "$$EVAL_ROOT" ]; then EVAL_ARG="--eval-project-root $$EVAL_ROOT"; fi; \
	python3 -B scripts/release_datasets.py check-freshness $$ZTD_ARG $$EVAL_ARG

datasets-build-tier1: build-go
	@VERSION=$$(sed 's/^v//' VERSION | tr -d '\n\r'); \
	REV=$$(git rev-parse HEAD); \
	python3 -B scripts/release_datasets.py build-tier1 \
		--version "$$VERSION" \
		--revision "$$REV" \
		--stage-dir .ztd/tmp/datasets-tier1-stage \
		--work-dir .ztd/tmp/datasets-tier1-work \
		--ztd-bin "$$PWD/ztd"

# Campaign-host command: export all verified publishable prod runs, proofs, and
# curated post-training datasets, upload incrementally to the private HF staging
# bucket, and update eval/datasets-release.json with pinned SHA-256 digests.
# Preserves previously staged entries by default so host subsets never drop data.
datasets-stage-local: build-go
	@VERSION=$$(sed 's/^v//' VERSION | tr -d '\n\r'); \
	EVAL_ROOT="$${DATASET_EVAL_ROOT:-}"; \
	if [ -z "$$EVAL_ROOT" ] && [ -d "$$PWD/../ztd-prod/.ztd/data/eval" ]; then EVAL_ROOT="$$(cd "$$PWD/.." && pwd)/ztd-prod"; fi; \
	if [ -z "$$EVAL_ROOT" ] && [ -d "$$PWD/.ztd/data/eval" ] && [ "$${ALLOW_DEV_DATASET_ROOT:-0}" != "1" ]; then \
		echo "Error: refusing to stage dev evaluation runs from repo root ($$PWD/.ztd/data/eval). Set DATASET_EVAL_ROOT=/path/to/ztd-prod." >&2; \
		exit 1; \
	fi; \
	EVAL_ARG=""; \
	if [ -n "$$EVAL_ROOT" ]; then EVAL_ARG="--eval-project-root $$EVAL_ROOT"; fi; \
	uv run --script scripts/release_datasets.py stage-local \
		--version "$$VERSION" \
		--ztd-bin "$$PWD/ztd" \
		--work-dir .ztd/tmp/datasets-stage-local \
		$$EVAL_ARG

# Render and validate the Hugging Face Dataset Card bundle locally from a published bucket version.
datasets-card-preview:
	@VERSION=$${DATASET_VERSION:-latest}; \
	uv run --script scripts/release_datasets.py sync-dataset-card \
		--version "$$VERSION" \
		--output-dir .ztd/tmp/dataset-card-"$$VERSION" \
		--dry-run

# Sync the Apache 2.0 Dataset Card + signed manifests to the HF Dataset repo (badoot/ztd-datasets).
datasets-sync-card:
	@VERSION=$${DATASET_VERSION:-latest}; \
	uv run --script scripts/release_datasets.py sync-dataset-card \
		--version "$$VERSION"

release-datasets-rehearse:
	@bash scripts/release-datasets-rehearse.sh
