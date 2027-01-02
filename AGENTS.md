# AGENTS.md

This file provides guidance and operational constraints for AI coding agents, autonomous workers, and coding assistants operating in this repository.

## What this repository is

**ztd** is a zero-trust execution and evidence platform for AI agents, human operators, and distributed target runtimes:
- A **Gateway** (Policy Decision Point, PDP) admits typed intent.
- A host-side **Operator** (Policy Execution Point, PEP) independently re-verifies and executes it.
- Every mutation is cryptographically signed and recorded at the local execution boundary.

**Core Principle**: *A model can ask, but it cannot directly act.*

### Polyglot Monorepo Structure

- **Go** (`cmd/ztd/`, `internal/`) — The single static `ztd` binary. Runs as Gateway (`ztd gw start`), Operator (`ztd operator start`), CLI, TUI, and evaluation/compliance tooling.
- **`protocol/`** — Canonical Protobuf contracts (`protocol/proto/ztd/`) plus generated Go and TypeScript bindings and JSON constant registries. Shared wire contract for every service.
- **`web/console/`** — Browser frontend: React + TypeScript (Vite) SPA, embedded in the Go binary and served by the Gateway at `/console/`. Handles passkey authentication, human approvals, Operator inventory/binding, and evaluation management (its committed embed is compiled by `make build` and refreshed with `make console-embed`). The browser communicates only with the Gateway.
- **`web/ztd-adapter/` and `web/evaluation-explorer/`** — Audited browser adapter + contract pack for generated observe frontends, and the **Governed Scaling Index (GSI)** evaluation explorer SPA (its committed embed is compiled by `make build` and refreshed with `make explorer-embed`).
- **`eval/`** — Evaluation fixtures, campaign schemas, and benchmark datasets.

Full architectural specifications live in `docs/` — see [Where to look before making changes](#where-to-look-before-making-changes).

---

## Build and Test

> **CRITICAL**: Always use `./ztd test <suite>` or the listed `make` targets rather than invoking `go test` directly. They configure mandatory environment variables, tags, and FIPS settings.

```bash
# Build the unified binary (writes bin/ztd-<os>-<arch> and repo-root ./ztd)
make build
./ztd --help

# Go platform test suites
./ztd test unit          # Tier 1: fast, no network or disk dependencies, parallel-safe
./ztd test integration   # Tier 2: real local SQLite/PKI/pub-sub, race detector, NO t.Parallel()
./ztd test e2e           # Tier 3: against an already-running stack
./ztd test coverage      # Coverage report
./ztd test lint          # golangci-lint; make lint also runs vulncheck and doctrine validation
./ztd test chaos         # Chaos & fault injection tests
./ztd test summary       # Chaos test summary
./ztd test public-loop --candidate candidate.json --output evidence.json
./ztd test eval-loop     # Cross-process eval qualification under ratify and notary
./ztd test conformance-loop --posture ratify  # Cross-process conformance qualification (all postures by default)
./ztd test release-smoke # Isolated governed execution and local evidence smoke
./ztd test scale         # Real Operator fleet scale qualification

# Narrow Go integration tests by package or test name
./ztd test integration --pkg ./internal/cli/cmd/gw --run TestGatewayConnect

# Console (React/TS) — run from web/console/ or via root makefile
cd web/console && npm test         # Run Vitest once
make console-test                  # Run Vitest suite from repo root
make console-lint                  # Typecheck (tsc --noEmit) + Oxlint
make console-embed   # Rebuild console and refresh Gateway embedded assets (commit static/)
make console-embed-check           # Fails if committed embedded assets are stale relative to web/console/

# Claude Code plugin (integrations/claude-plugin/)
make claude-plugin-test            # Hook tests, shellcheck, claude plugin validate

# Protocol / Code Generation
make proto-generate       # Regenerate Go and TypeScript bindings (never hand-edit output)
make constants-check      # Verify generated event/action-type constants match protocol definitions
make models-check         # Validate compiled-in local model manifest offline
make models-verify-mirrors # Verify pinned model mirrors over anonymous HTTPS
make swagger-generate     # Regenerate Gateway OpenAPI spec from Go Swagger annotations
make doctrines-validate   # Validate doctrine definitions
```

---

## High-Level Architecture

### The Five-Layer Governance Pipeline

Every governed mutation is represented as a canonical protobuf `GovernanceEnvelope` that must pass all five layers before execution. Universal checks (hash integrity, replay nonce, expiry, state-root check, payload decode) fail closed across all postures:

| Layer | Owner | Responsibilities |
| :--- | :--- | :--- |
| **L1 Doctrine** | Gateway + Operator | Forbidden-pattern and MITRE ATT&CK-style heuristic checks. Always enforced. |
| **L2 Consensus** | Gateway (coord.), Operator (verify) | $K$-of-$N$ ML-DSA-65 (FIPS 204) quorum signature check over `<tx_hash>\|<decision>`. |
| **L3 Notary** | Gateway (coord.), Operator (verify) | Human authorization gate (WebAuthn, or signed CLI cryptographic proof for outbound Operators). |
| **L4 Warden** | Executing Operator | Pre-dispatch gate: nonce reservation, TTL expiry, hash recalculation, state-root check, and posture-required L2/L3 proofs. |
| **L5 Actuator** | Executing Operator | Sole execution boundary: signs `EXECUTING`/`COMPLETED`/`FAILED` receipts, mints short-lived capabilities, dispatches handler, appends to local commitment ledger. |

#### Governance Postures
Set via `--posture doctrine|consensus|ratify|notary` at Gateway startup (immutable at runtime). Posture determines whether L2/L3 gate execution or are merely audited: `consensus` requires L2, `ratify` requires L3, and `notary` requires both. **L1, L4, and L5 are unconditionally enforced.**

### Runtime Modes (Three Distinct Owners)

Do not conflate these three runtime execution modes:
1. **Gateway HTTP / Control Plane**: `gateway.GatewayModeService` in `internal/services/gateway/`.
2. **Embedded (In-Process) Operator Substrate**: `embedded.Service` in `internal/services/gateway/embedded/`. Used strictly for Gateway-local actions.
3. **Outbound Operator (Remote PEP)**: `services.ZtdoService` in `internal/services/ztdo.go` (started from `internal/cli/serve/operator.go`). Connects strictly outbound over mTLS to `cmd:<operator_id>:<operator_session_id>`. Operators expose **no inbound listening ports**. `ZtdoService` must **never** instantiate or construct `mcp.GatewayService`.

### Ingress Paths

- **Supported Ingress**: MCP (`POST /mcp` or stdio), A2A (`POST /api/v1/a2a/call`), governed HTTP dispatch (`POST /api/v1/operators/commands`), direct envelope submission (`POST /api/v1/governance/envelopes`), and CLI `operator run`.
- **Fail-Closed Boundary**: Direct envelope submission and governed HTTP dispatch must never synthesize or forge missing L2/L3 proofs; they fail closed at L4 instead.
- **Out of Scope**: Client-native tools, external MCP wrappers, and unmonitored side channels are explicitly outside the governance boundary.

### Storage: Local-First Events Architecture (LFEA)

Each executing runtime (Gateway, each Operator) is strictly authoritative for its own SQLite audit DB (which holds the execution events), and state root under `.ztd/`.
- Gateway-mirrored receipts are best-effort projections only — never treat them as authoritative over an Operator's local store.
- All `.ztd/` filesystem I/O **must** route through `RuntimeFileService` (`internal/services/fs/`). Never use raw `os` file operations or hardcoded path literals.

---

## Repository Map

```text
cmd/ztd/              Binary entry point
internal/cli/cmd/     Cobra CLI command groups (up, down, models, gw, auth, consensus, mcp, operator, autochthon, vault,
                      test, audit, report, public, swagger, tui, version, compliance, eval, harness, engine)
internal/services/    Gateway, outbound Operator, governance (L1–L5), consensus, storage, network,
                      vault, SSE, pubsub, MCP native tools, evaluation, compliance
protocol/             Canonical Protobuf contracts, constants registries, generated Go/TypeScript bindings
web/console/              Browser console (React + TypeScript + Vite), embedded in Gateway at /console/
web/ztd-adapter/          Audited browser adapter + observe-frontend contract pack
web/evaluation-explorer/  Frontend SPA for live Governed Scaling Index (GSI) model-campaign inspection
web/website/              Static zerotrustdata.io site, Build in Public journal, and Cloudflare Worker
integrations/claude-plugin/  Claude Code plugin (marketplace manifest in .claude-plugin/)
integrations/mobile/      Embeddable Go Mobile Operator (ztdmobile) and native Android Kotlin app
posttrain-kit/            Local SFT, preference, GRPO, System One decider, and Phase-0 eval gate toolkit
eval/                     Evaluation fixtures, campaign schemas, benchmark datasets
examples/                 Runnable Go, domain policy packs (examples/domain-packs/), engine policy, external console, MCP client configs, and cloud deployment (examples/deploy/)
examples/demos/           Runnable fictional business sandboxes (Zero Trust Paper Company)
docs/                     Full platform documentation and developer invariant specifications
```

---

## Where to Look Before Making Changes

`docs/devs/` is written specifically for maintainers and coding agents, enforcing concrete invariant IDs (`INV-*`). Review the corresponding guide before editing code in that area:

- **`docs/devs/devs.md`** — Coding invariants: error handling conventions (`internal/constants/errors.go`), typed-contract requirements, `.ztd/` filesystem rules, dependency construction order, doctrine loading, and native MCP tool registration.
- **`docs/devs/python.md`** — Python coding invariants: PEP 723 packaging, network/filesystem security, typed contracts, CLI stream discipline, and deterministic `unittest` coverage.
- **`docs/devs/codemap.md`** — Package architecture map detailing runtime modes, CLI groups, and persistence store ownership.
- **`docs/devs/tests.md`** — Four-tier test model, test isolation rules, fixture lifecycle (`t.Cleanup`, banning `t.Parallel()` in Tier 2/3, avoiding double teardown of `NewGatewayFixture`), and `testutil` helpers.
- **`docs/architecture/console.md`** — Console frontend architecture, routing, API client, and embed lifecycle.
- **`docs/devs/docs.md`** — Documentation formatting, catalogs, and audit rules for edits under `docs/`.
- **`docs/architecture/`** — Subsystem architecture documents (`overview.md`, `gateway.md`, `operator.md`, `governance.md`, `consensus.md`, `auth.md`, `network.md`, `encryption.md`, `storage.md`, `events.md`, `agents.md`, `console.md`, `protocol.md`, `evals.md`, `engine.md`, `models.md`, `model-provenance.md`, `lora-training-workflow.md`, `public_spectator.md`, `sse.md`, `scripts.md`).
- **CLI Flags & Defaults** — Always confirm via `./ztd <command> --help`; do not rely on static memory or older text documentation for flag inventories.

---

## Critical Invariants for Agents Editing Code

These rules prevent frequent architectural, security, and runtime regressions:

1. **Pipeline Integrity**:
   - Never bypass the envelope/L1–L5 pipeline for any new mutation.
   - Classify mutations in the action/event registries, wrap them in a `GovernanceEnvelope`, and let L4/L5 handle verification and dispatch. Never call internal mutation handlers directly.

2. **No Shims or Concealed Mutations**:
   - Do not add backwards-compatibility shims for legacy or broken paths.
   - Never write `ensure*` or `getOrCreate*` helper functions that hide a write inside a lookup/getter.
   - Search before implementing; extend existing services, utilities, and constants rather than introducing duplicate implementations.

3. **Error Handling**:
   - Sentinel errors reside exclusively in `internal/constants/errors.go`.
   - Wrap errors with `%w` and relevant operational context.
   - Never inspect or match rendered error strings (`err.Error() == ...`); always use `errors.Is` or `errors.As`.

4. **Strictly Typed Wire Contracts**:
   - Known schemas (envelopes, proofs, receipts, HTTP payloads) must remain strongly typed.
   - Never use `google.protobuf.Any` or `map[string]any` / `map[string]interface{}` when a typed contract exists or can be defined.

5. **Filesystem Isolation**:
   - All `.ztd/` runtime state operations must route through `fs.RuntimeFileService`.
   - Path constants must come from `internal/constants/paths.go`. Never construct ad-hoc paths or call raw `os` filesystem primitives directly for runtime state.

6. **Native MCP Tool Registration**:
   - Native MCP tools must implement `mcp.NativeTool`.
   - Register tools explicitly in `RegisterNativeTools` (`internal/services/mcp/native_tool_registry.go`). Never register tools inside package `init()`, and never duplicate tool lists into documentation.

7. **Generated Artifacts**:
   - Protobuf bindings, Gateway OpenAPI specs, and event/action-type constants must only change via their sources and generator commands (`make proto-generate`, `make swagger-generate`, `make constants-generate`). Never hand-edit generated files. Doctrine JSON is hand-authored source validated by `make doctrines-validate`.

8. **Testing Discipline**:
   - Always execute platform test suites through `./ztd test <suite>` or the corresponding `make` targets — never run bare `go test` for platform suites.
   - **Never** call `t.Parallel()` in Go Tier 2 (integration) or Tier 3 (E2E) tests.
   - Obtain isolated runtime roots using `testutil.TempDir` or `testutil.TestPaths` (never append `.ztd` by hand).
   - `NewGatewayFixture` registers its own `t.Cleanup` teardown; do not manually stop its Gateway or close its databases a second time.

9. **Atomic Updates**:
   - Whenever behavior, flags, or contracts change, update documentation and regenerate relevant artifacts within the same change.

