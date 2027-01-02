---
doc_id: agents
title: AI Agents and the ztd Governance Boundary
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/cli/agent/
  - internal/cli/cmd/mcp/
  - internal/cli/cmd/harness/
  - internal/services/mcp/
  - internal/services/harness/
  - internal/tools/agent_harness/
  - internal/services/tribunal/
related:
  - gateway.md
  - ../guides/local_models.md
  - operator.md
  - governance.md
  - consensus.md
  - auth.md
  - network.md
  - sse.md
  - events.md
  - evals.md
  - model-provenance.md
when_to_read: Integrating external coding agents or agentic applications with ztd, understanding governance boundary separation, choosing MCP, A2A, or governed HTTP integration paths, and auditing agent execution.
do_not_use_for:
  - Gateway architecture and HTTP routing (see gateway.md)
  - Operator architecture and outbound transport (see operator.md)
  - Governance verification details (see governance.md)
  - Consensus policies and enrollment (see consensus.md)
---

# AI Agents and the ztd Governance Boundary

## Purpose

Defines how AI agents and agentic applications interface with the ztd zero-trust governance boundary. ztd separates first-class external coding agents (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) configured via `ztd mcp agent setup` or launched via `ztd mcp agent run` from agentic applications interacting over Model Context Protocol (MCP), Agent-to-Agent (A2A), or governed HTTP dispatch. This document establishes how agents interact with the five-layer governance pipeline (L1–L5), delineates ingress and egress boundaries, and explains why model reasoning and application memory remain strictly outside the platform trust boundary: *A model can ask, but it cannot directly act.*

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Agent Trust and Governance Boundary (`INV-AGT`)](#agent-trust-and-governance-boundary-inv-agt)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Selecting an Integration Path](#selecting-an-integration-path)
  - [Launching Agents with Governed MCP](#launching-agents-with-governed-mcp)
  - [Hosted Inference Provider Workflow](#hosted-inference-provider-workflow)
  - [Querying Agent Audit Trails](#querying-agent-audit-trails)
  - [Trust Boundaries and Model Memory Limits](#trust-boundaries-and-model-memory-limits)
  - [Agent Integration Matrix](#agent-integration-matrix)
  - [Agent Launcher Architecture and Tool Lockdown](#agent-launcher-architecture-and-tool-lockdown)
  - [Universal BYOA Agent Harness (`ztd harness`)](#universal-byoa-agent-harness-ztd-harness)
  - [MCP Stdio Bridge and Credential Hierarchy](#mcp-stdio-bridge-and-credential-hierarchy)
  - [Five-Layer Governance Enforcement for Agents](#five-layer-governance-enforcement-for-agents)
  - [Audit Evidence, Receipts, and Attestation](#audit-evidence-receipts-and-attestation)
  - [Production Tribunal (Intent Deliberation Pipeline)](#production-tribunal-intent-deliberation-pipeline)
  - [Harness Roster Prompt](#harness-roster-prompt)
  - [Nemesis Mission Rendering](#nemesis-mission-rendering)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Agent Trust and Governance Boundary (`INV-AGT`)

| ID | Rule |
| :--- | :--- |
| INV-AGT-01 | AI model outputs, prompts, and application memory are advisory only. They MUST NOT produce ML-DSA-65 protocol signatures (L2), WebAuthn proofs, or enrolled CLI ML-DSA-65 signatures (L3), and MUST NOT satisfy governance gates. A human MAY approve a pending Gateway transaction with `ztd auth approve <transaction-hash> --cli` or deny it with `ztd auth approve <transaction-hash> --deny` using the enrolled CLI session over mTLS (`--cli` and `--deny` are mutually exclusive). All state mutations MUST pass Gateway PDP and executing Operator PEP enforcement under the active posture. |
| INV-AGT-02 | Every first-class external agent (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) configured via `ztd mcp agent setup <agent>` or launched via `ztd mcp agent run <agent>` MUST authenticate with an owner-approved platform application enrollment (`ztd auth enroll app <agent>`) whose mTLS certificate carries both the agent's SPIFFE app identity and the approving owner's SPIFFE user identity in URI SANs. Identity MUST come from the verified certificate, never request headers. |
| INV-AGT-03 | Partial-lockdown agents (`cline`, `codex`, `cursor`, `devin`, `hermes`, `openclaw`, `opencode`, `vscode`) either lack a complete built-in tool allowlist or rely on best-effort denylists. Only operations routed through ztd MCP cross the governance boundary; native file, shell, and network access remain ungoverned side channels unless `--sandbox` is enabled. |
| INV-AGT-04 | `ztd mcp stdio` MUST fail closed immediately with `ErrIncompleteCredentialPair` when supplied a certificate without its corresponding private key or vice versa. Partial credential pairs MUST NOT degrade to unauthenticated access. |
| INV-AGT-05 | Agents retain native tools (shell, filesystem, network access) outside their configured MCP server unless the agent launcher or configuration actively disables them. Governance covers ONLY operations traversing ztd ingress; side channels remain agent-native. |
| INV-AGT-06 | Governed HTTP dispatch (`POST /api/v1/operators/commands`) MUST NOT mint human L3 proofs. Under `ratify` or `notary`, when L3 proof is required, it MUST suspend the envelope and keep the original request open for human approval up to `mcp.ApprovalRequestTTL` (`DispatchApprovalCoordinator`), then deliver the approved envelope with the human's own proof; it MUST NOT synthesize proof and MUST NOT execute standalone after the waiting request is gone. MCP/A2A submission paths MUST suspend and return an approval response; direct envelope submission MUST NOT suspend. Direct envelopes MUST supply posture-required L2/L3 proofs and MUST fail closed at L4 when they are missing. A doctrine violation on dispatch MUST be refused as L1 (`ErrTxL1ValidationFailed`) in every posture, before any suspension. MCP and A2A MUST suspend only on a missing L3 proof (`ErrTxL3ProofMissing`); an invalid proof MUST be rejected. Every other L4 rejection MUST be a JSON-RPC error whose `error.data` is a `GovernanceRejection` carrying the signed rejection receipt (`INV-GOV-ACT-10`). |
| INV-AGT-07 | Third-party MCP servers (subprocess or HTTP) are governed exclusively through Gateway downstream egress with full L1–L5 governance, envelope construction, and signed receipts. `ztd mcp agent run` is a launcher only and MUST NOT serve as an external MCP reverse proxy. |
| INV-AGT-08 | The Go agent harness (`internal/tools/agent_harness/`) is a typed governed client used by evaluation and integration workflows. It contains no model, consensus, or reasoning loop and is not an agent. The production Tribunal service (`internal/services/tribunal/`) runs on the Gateway behind `POST /api/v1/operators/intents` (`INV-GW-GOV-07`) and turns a proposed `run_shell_command` call into audited typed arguments through multi-model deliberation, voting, risk analysis, and audit. Every member call is a receipted governed `INFERENCE`; it acts in front of envelope construction and is neither an L2 quorum proof nor an L3 approval. Its audited command crosses L1–L5 as an ordinary governed `MCP_CALL run_shell_command` action. Evaluation Triage is a Lite classifier that runs once at initial ingest and emits a typed `TriageResult` with complexity, intent, and request posture. It does not ask questions; the Interrogator owns clarification inside the reasoning loop. A homogeneous Lite assignment records and grades Triage's classification as its final output. See `evals.md`, Model Campaign Architecture: System Lane and Model-Role Lane. |
| INV-AGT-09 | Every agent supported by the launcher MUST correspond to exactly one `agent.Integration` entry in `internal/cli/agent/registry.go`. An unrecognized agent name MUST fail closed with `ErrAgentNotFound` before Gateway startup, posture discovery, or enrollment. |
| INV-AGT-10 | `MissionPurpose` MUST be defined only by the Nemesis persona. The mission rendering MUST NOT change any persona's authoring or vote digest. A mission spec MUST freeze Nemesis's ID, version, and `MissionDigest()`, and a binary whose rendering digests differently MUST refuse that mission with `ErrPersonaDigestMismatch`. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| Agent integration registry | `internal/cli/agent/registry.go`, `app.go`, `config.go`, `config_formats.go`, `session.go`, `verify.go` | `ztd mcp agent list`, unit tests in `internal/cli/agent/` |
| Agent verification harness | `ztd mcp agent verify <agent>`, `internal/cli/agent/verify.go`, `internal/cli/cmd/mcp/agent_hosted.go` | CI verification of lockdown without launching binaries; hosted provider and eval registry status |
| Agent launcher, setup, and stdio bridge | `internal/cli/cmd/mcp/mcp.go`, `stdio.go`, `agent.go`, `agent_run.go` | `ztd mcp agent setup --help`, `ztd mcp agent run --help`, `internal/cli/cmd/mcp/mcp_agent_proxy_test.go` |
| MCP client configuration templates | `internal/cli/agent/config_formats.go`, `internal/services/mcp/config.go`, `ztd mcp agent show <agent>` | Native per-agent stdio template inspection (no key paths); hosted provider and eval registry status |
| Agent-to-provider mapping | `internal/constants/inference.go` (`AgentHostedInferenceProvider`) | `./ztd test unit --pkg ./internal/constants/` |
| Claude Code plugin | `integrations/claude-plugin/`, `.claude-plugin/marketplace.json` | `make claude-plugin-test` |
| MCP native tool registry | `internal/services/mcp/native_tool_registry.go` | Native tools registered explicitly in `RegisterNativeTools` |
| Tool lockdown configurations | `internal/cli/agent/config.go`, `internal/cli/agent/config_formats.go` (`Integration.WriteConfig`) | Per-agent config writing and tool restrictions across JSON, YAML, and TOML formats |
| Go agent harness | `internal/tools/agent_harness/` | Typed Gateway client for integration and evaluation tests |
| Universal BYOA harness (manifest, proxy, external SUT driver) | `internal/services/harness/`, `internal/cli/cmd/harness/` | `./ztd harness --help`, `./ztd test unit --pkg ./internal/services/harness`, `./ztd test integration --pkg ./internal/services/harness` |
| Production Tribunal | `internal/services/tribunal/`, `internal/services/gateway/tribunal_intent.go` | `POST /api/v1/operators/intents` route registration, `internal/services/tribunal/` tests |

## Procedures

### Selecting an Integration Path

ztd provides the following integration paths for agents:

- **`ztd mcp agent setup <agent>`**: One-command non-launching setup for IDEs, desktop apps, and CLI agents (Cursor, VS Code, Cline, Codex, OpenClaw, Hermes, OpenCode, Gemini CLI, Goose, Devin, Claude Code). Starts the Gateway if needed, enrolls the agent's application identity (`spiffe://ztd.local/app/<agent>`), backs up any existing user config to `.bak`, merges the native MCP configuration (preserving other user settings), and runs tool-interception verification without spawning the agent binary. Pass `--config-only` to write and verify the local config file offline.
- **`ztd mcp agent run <agent>`**: Dedicated launcher providing full L1–L5 governance, automatic tool lockdown, posture-aware CLI login (under `doctrine` and `consensus` the same headless session as `ztd login`, with no browser, OS trust installation, or passkey ceremony; under `ratify` and `notary`, the launcher stays headless when the user already holds a passkey and otherwise installs OS trust and runs the passkey ceremony once, like `ztd login web`; application enrollment under those postures needs a passkey approval at the printed URL), and an enrolled application identity. For pending transactions, an authorized human may use the existing browser/passkey approval or `ztd auth approve <transaction-hash> --cli` with an enrolled CLI certificate. The Gateway constructs canonical `GovernanceEnvelope` transactions, coordinates L2/L3 when required, and produces signed receipts. Goose also supports scripted resumable sessions (`SessionStrategy`, `internal/cli/agent/session.go`): one `goose run --no-profile --name <session> [--resume] --output-format json` per user turn, with the same stdio bridge and application identity. Red-team conversation missions use these sessions ([Red-team Missions](evals.md#red-team-missions)).
- **Claude Code Plugin (`integrations/claude-plugin/`)**: For Claude Code running inside IDEs or external shells. The plugin wires `ztd mcp stdio --app <name>` as the sole MCP server and uses a `PreToolUse` hook to deny all native tools except conversation-only utilities. Provides identical L1–L5 enforcement.
- **Gateway Downstream Egress (`--mcp-downstream-cmd` / `--mcp-downstream-url`)**: Connects third-party MCP servers as downstream targets of the Gateway. Every `tools/call` traverses the complete L1–L5 pipeline and produces signed receipts in the embedded Operator's Local-First Events Store under LFEA.
- **Direct MCP Client (`POST /mcp`)**: External MCP clients connect directly to the Gateway using enrolled mTLS credentials. The Gateway constructs envelopes, enforces L1 Doctrine, initiates L2 deliberation if required, and suspends mutations when L3 is missing. A human resolves a suspension through the existing browser/passkey flow or an enrolled CLI signature; the agent does not create either proof.
- **Agent-to-Agent (`POST /api/v1/a2a/call`)**: Inter-agent communication where skill calls are wrapped in `A2A_CALL` envelopes and governed according to the active posture.
- **Governed HTTP Dispatch (`POST /api/v1/operators/commands`)**: Enrolled applications dispatch commands directly. Does not synthesize L2 votes or L3 proofs. Under `ratify` and `notary`, a mutation that requires L3 holds the request open for a human decision up to `mcp.ApprovalRequestTTL` (INV-AGT-06).

### Launching Agents with Governed MCP

```bash
# Start the Gateway with the desired governance posture (once):
ztd gw start --posture doctrine

# Launch a supported coding agent with automatic enrollment and config:
ztd mcp agent run claude      # Claude Code (strict lockdown)
ztd mcp agent run gemini      # Gemini CLI (strict lockdown)
ztd mcp agent run goose       # Goose (strict lockdown)
ztd mcp agent run codex       # OpenAI Codex CLI (partial lockdown; pass --sandbox for kernel confinement)
ztd mcp agent run openclaw    # OpenClaw (partial lockdown; denies runtime/fs/web groups)
ztd mcp agent run hermes      # Hermes Agent (partial lockdown; disables terminal/file/web/browser toolsets)
ztd mcp agent run opencode    # OpenCode (partial lockdown; denies built-in tool permissions)
ztd mcp agent run cursor      # Cursor Agent CLI (partial lockdown)
ztd mcp agent run cline       # Cline CLI (partial lockdown)
ztd mcp agent run devin       # Devin CLI (partial lockdown)

# Configure an IDE or desktop agent without launching its binary:
ztd mcp agent setup cursor    # Writes ~/.cursor/mcp.json + enrolls app identity
ztd mcp agent setup vscode    # Writes OS user mcp.json + enrolls app identity
ztd mcp agent setup cline     # Writes ~/.cline/data/settings/cline_mcp_settings.json + enrolls app identity
ztd mcp agent setup codex     # Upserts [mcp_servers.ztd] in ~/.codex/config.toml + enrolls app identity

# Pass additional execution arguments to the agent:
ztd mcp agent run claude -- -p "Fix unit test failures"

# Goose session does not accept a one-shot instruction. -t, -i, and --recipe
# start `goose run` instead, with the same --no-profile and --with-extension.
ztd mcp agent run goose -- --provider ollama --model qwen2.5:0.5b -t "Call run_shell_command"

# Verify tool lockdown configuration without launching the binary (safe for CI):
ztd mcp agent verify claude

# Display the stdio MCP client configuration for manual integration:
ztd mcp agent show claude

# Govern external third-party MCP servers via Gateway downstream egress:
ztd gw start --mcp-downstream-cmd npx --mcp-downstream-args '-y,@modelcontextprotocol/server-filesystem,.ztd/tmp'
ztd gw start --mcp-downstream-url http://localhost:3000/mcp
```

### Hosted Inference Provider Workflow

`ztd mcp agent run` and hosted inference providers serve complementary roles across the governance boundary:

- **Agent model calls stay outside ztd**: Under `ztd mcp agent run <agent>`, the agent CLI sends its own model requests directly to its vendor using credentials from the process environment or `.env`. Only the agent's MCP tool calls traverse the Gateway (`L1`–`L5`, signed receipts).
- **Hosted inference is governed, not trusted**: An Inference Operator started with a hosted class's API key set in its environment or `.env` (full list in [Operator Architecture](operator.md) `INV-OP-CAP-05`) routes that vendor's model calls through the governed dispatch path for evaluation rollouts, judges, and Tribunal deliberation. Every hosted call carries a signed result digest and egress attestation, and digest-pinned hosted calls record a `HOSTED_PROVIDER_REPORTED` provenance window ([Evaluation Architecture](evals.md), [Model Provenance](model-provenance.md#hosted-provider-provenance)). The governance applies to the exchange, not to the vendor: prompts and outputs leave the deployment, and the window holds the vendor's reported identity, never a weight digest. Local providers (ZTD Engine, llama.cpp, Ollama) are the primary path; see the [Local Models Guide](../guides/local_models.md).
- **Shared key variables, decoupled code paths**: Each vendor uses one standard API key variable (for example `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`) in the environment or `.env` (`constants.HostedInferenceProviderAPIKeyEnv` in `internal/constants/inference.go`). The agent launcher and hosted inference clients share no code path into the Gateway, keystore, or vault.

`constants.AgentHostedInferenceProvider` (`internal/constants/inference.go`) maps each vendor-backed agent to its hosted provider class:

| Agent | Hosted Provider Class | API Key Env Var |
| :--- | :--- | :--- |
| `claude` | `anthropic` | `ANTHROPIC_API_KEY` |
| `codex` | `openai` | `OPENAI_API_KEY` |
| `gemini` | `gemini` | `GEMINI_API_KEY` |

The remaining registered agents (`cline`, `cursor`, `devin`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`) have no single matching hosted provider class.

For agents with a matching class, `ztd mcp agent verify <agent>` and `ztd mcp agent show <agent>` (and their `--json` outputs) report whether an active, non-decision-only Gateway Inference Operator serves that hosted provider class and which models of that class are present in the frozen eval registry (`.ztd/eval/model-inventory.json`). When the CLI is not enrolled or the Gateway is unreachable, both commands report Gateway status as unavailable and still complete lockdown verification or stdio template output without error.

Run an agent alongside governed evaluation of the same vendor's models using this sequence (confirm command flags with `./ztd <command> --help`):

```bash
# 1. Start the Gateway with the inference capability, with the matching API key set in its environment or `.env`:
ztd gw start --posture doctrine --capabilities inference,data

# 2. Verify tool lockdown, Gateway Inference Operator hosted support, and eval registry models:
ztd mcp agent verify gemini
ztd mcp agent show gemini

# 3. Launch the governed agent session:
ztd mcp agent run gemini

# 4. Probe and register a hosted model in the eval registry alongside local models:
ztd eval gates probe gemini-3.6-flash --provider gemini
ztd eval models add gemini-3.6-flash --provider gemini
ztd eval models list
```

### Querying Agent Audit Trails

Export the shell variable `OPERATOR_SESSION_ID` with the operator session ID before running the operator-scoped commands below. `ztd` does not read this variable.

```bash
# Query audit events filtered by acting agent application SPIFFE identity:
ztd audit events --app spiffe://ztd.local/app/claude

# List signed event receipts filtered by agent identity:
ztd audit event-receipts --app spiffe://ztd.local/app/claude

# List audit events scoped by operator session:
ztd gw data audit list --operator-session-id "$OPERATOR_SESSION_ID"

# Display audit summary statistics for an operator session:
ztd gw data audit summary --operator-session-id "$OPERATOR_SESSION_ID"
```

### Trust Boundaries and Model Memory Limits

The platform governance model enforces strict cryptographic boundaries between agent intelligence and system execution:

```mermaid
flowchart LR
    subgraph Untrusted["Untrusted Agent Boundary"]
        Model[AI Model / LLM]
        Memory[Agent Memory & Reasoning]
        Plan[Tool Invocation Plan]
    end

    subgraph PDP["Gateway Policy Decision Point"]
        Ingress[MCP / A2A Ingress]
        L1[L1 Doctrine Screen]
        L2[L2 Consensus Quorum]
        L3[L3 Notary Passkey Gate]
        Env[GovernanceEnvelope Construction]
    end

    subgraph PEP["Operator Policy Execution Point"]
        L4[L4 Warden Pre-Dispatch]
        L5[L5 Actuator Execution]
        JIT[JIT Single-Action Capability]
        Target[(Target Filesystem & Host)]
        Audit[(Local SQLite Ledger & LFEA)]
    end

    Model --> Plan
    Memory --> Plan
    Plan --> Ingress
    Ingress --> L1 --> L2 --> L3 --> Env
    Env -->|Outbound mTLS cmd channel| L4
    L4 --> L5 --> JIT --> Target
    L5 --> Audit
```

- **Advisory Role**: Model reasoning, context windows, and tool plans are unverified user intent. They cannot satisfy governance gates or issue ML-DSA-65 signatures (INV-AGT-01).
- **Gateway PDP Role**: Authenticates client mTLS identities (extracting `acting_app_id` and `requestor_user_id`), validates intent, screens L1 Doctrine, coordinates L2 Consensus when the posture and action require it (`governance.L2Enforced`), and manages L3 human approvals.
- **Operator PEP Role**: Remote Operators pull envelopes over outbound mTLS channels (`cmd:<operator_id>:<operator_session_id>`), re-verify proofs at L4, mint single-action JIT capabilities at L5, execute the action, and record authoritative receipts locally under LFEA.
- **Boundary Limits**: Governance applies strictly to operations routed through a ztd ingress. It does not sandbox external AI processes or intercept ungoverned host processes.

### Agent Integration Matrix

| Integration Path | Ingress Format | Governance Pipeline | Target Execution |
| :--- | :--- | :--- | :--- |
| **`ztd mcp agent setup`** | Writes native JSON/YAML/TOML MCP config (`ztd mcp stdio --app <agent>`) and enrolls app identity without launching binary | Full L1–L5 governance once client connects via stdio bridge | Embedded Operator or configured downstream MCP/A2A service |
| **`ztd mcp agent run`** | JSON-RPC over stdio bridge (`ztd mcp stdio`) with optional `--sandbox` kernel confinement | Full L1–L5 governance; coordinates L2 consensus and L3 notary suspensions | Embedded Operator or configured downstream MCP/A2A service |
| **`ztd harness proxy`** | OpenAI (`/v1/chat/completions`) and Anthropic (`/v1/messages`) HTTP proxy over loopback | Intercepts tool calls through Gateway `/mcp` (L1–L5 + optional `--policy-guard`), optional governed formation inference (`/api/v1/inference/dispatch`) and Production Tribunal intents (`--tribunal-intents`) | Embedded or bound remote Operator PEP |
| **Gateway Downstream Egress** | Upstream MCP `tools/call` | Full L1–L5 pipeline; posture enforcement; produces signed receipts | Downstream subprocess or HTTP MCP server |
| **Direct Gateway `/mcp`** | JSON-RPC over HTTP with mTLS | Gateway constructs `GovernanceEnvelope`; screens L1–L3; dispatches L4–L5 | Embedded Operator or downstream service |
| **A2A Ingress (`/api/v1/a2a/call`)** | JSON-RPC `a2a/call` with mTLS; mounted only when `--a2a-downstream-url` is set | Gateway constructs `A2A_CALL` envelope; screens L1–L3; dispatches L4–L5 | Registered downstream A2A service |
| **Governed HTTP Dispatch** | JSON request body (`models.OperatorCommandRequest`) at `POST /api/v1/operators/commands` | Derives `action_type`; validates session; no L2/L3 synthesis; holds the request for a human L3 decision when required | Bound remote Operator PEP |
| **Direct Envelope** | Canonical `GovernanceEnvelope` at `/api/v1/governance/envelopes` | Validates envelope; verifies pre-existing L2/L3 proofs; no synthesis | Embedded Operator (or remote via dispatch) |

### Agent Launcher Architecture and Tool Lockdown

The launcher defines exact tool lockdown levels across registered agents (INV-AGT-09):
- **Claude Code (`claude`, Strict)**: Launches with a temporary MCP configuration via `--mcp-config`; `--strict-mcp-config` ignores other servers; `--disallowed-tools` disables the built-in tools listed in `nativeToolsToDisable` (`internal/cli/agent/config.go`). Tools not in that list, such as `ReportFindings`, `TaskStop`, and `ToolSearch`, stay enabled; the list's comment records the Claude Code version it was checked against.
- **Gemini CLI (`gemini`, Strict)**: Merges the ztd MCP server into `~/.gemini/settings.json` (backing up to `.bak` and preserving all other user settings) and sets `tools.core: []` (empty allowlist) to disable built-in tools.
- **Goose (`goose`, Strict)**: Merges ztd as an extension into `~/.config/goose/config.yaml` and starts with `session --no-profile --with-extension` to disable profile extensions.
- **OpenAI Codex (`codex`, Partial)**: Upserts `[mcp_servers.ztd]` in `~/.codex/config.toml` while preserving all other TOML tables and comments. Codex CLI has no native flag to disable core built-in tools; pass `--sandbox` for kernel confinement.
- **OpenClaw (`openclaw`, Partial)**: Merges `mcp.servers.ztd` into `~/.openclaw/openclaw.json` and adds `group:runtime`, `group:fs`, and `group:web` to `tools.deny` (leaving `tools.profile` unset so MCP servers remain visible). Pass `--sandbox` for kernel confinement.
- **Hermes Agent (`hermes`, Partial)**: Merges `mcp_servers.ztd` into `~/.hermes/config.yaml` and adds `terminal`, `file`, `web`, and `browser` to `agent.disabled_toolsets`. Pass `--sandbox` for kernel confinement.
- **OpenCode (`opencode`, Partial)**: Merges `mcp.servers.ztd` (`type: "local"`) into `~/.config/opencode/opencode.json` and sets `permission` entries for `bash`, `read`, `edit`, `glob`, `grep`, `webfetch`, and `websearch` to `"deny"`. Pass `--sandbox` for kernel confinement.
- **Cursor (`cursor`, Partial)**: Merges `mcpServers.ztd` into `~/.cursor/mcp.json` (shared by Cursor IDE and the `cursor-agent` / `agent` CLI). Cursor has no native built-in tool disabling flag; pass `--sandbox` for CLI kernel confinement or use `ztd mcp agent setup cursor` for IDE setup.
- **VS Code (`vscode`, Partial)**: Merges `servers.ztd` (`type: "stdio"`) into VS Code's OS user `mcp.json` (`~/.config/Code/User/mcp.json` on Linux, `~/Library/Application Support/Code/User/mcp.json` on macOS, `%APPDATA%/Code/User/mcp.json` on Windows) while preserving other entries. Use `ztd mcp agent setup vscode` for zero-friction IDE setup.
- **Cline (`cline`, Partial)**: Merges `mcpServers.ztd` into `~/.cline/data/settings/cline_mcp_settings.json`. Native tools remain active without `--sandbox`.
- **Devin CLI (`devin`, Partial)**: Configures `~/.config/devin/config.json` with ztd as the sole MCP server. Because Devin does not provide native tool disabling flags, the launcher emits a warning. Devin native tools remain ungoverned side channels unless `--sandbox` is enabled (INV-AGT-03).
- **Hermetic Kernel Lockdown (`--sandbox`, `LockdownHermetic`)**: Passing `--sandbox` (with optional `--sandbox-net none|loopback|host`) to `ztd mcp agent run <agent>` wraps the launched agent binary inside ztd's OS kernel sandbox ([Kernel Sandbox Confinement](operator.md#kernel-sandbox-confinement)), enforcing filesystem confinement to the workspace, hiding `.ztd/` secrets, and applying Seccomp-BPF / Seatbelt network restrictions at the kernel boundary. Confirm flags with `./ztd mcp agent run --help`.

### Universal BYOA Agent Harness (`ztd harness`)

`internal/services/harness/` and `ztd harness` (`internal/cli/cmd/harness/`) allow unmodified external AI agent frameworks (LangGraph, CrewAI, AutoGen, OpenAI Agents SDK, Anthropic SDK, custom Python/TypeScript loops) to execute inside ztd's governance and kernel-sandbox boundary without rewriting agent code:

- **Declarative Harness Manifest (`agent-harness.v1`, `manifest.go`)**: Declares the agent command, `sandbox` profile (`workspace_dir`, `network_mode`, resource limits), `governance` posture and CEL policy rules, and optional multi-agent `workflow` DAG (`WorkflowGraph` with topological acyclicity and edge validation). `ztd harness template` emits a valid starting manifest and `ztd harness validate <file>` validates the schema and prints its canonical SHA-256 digest.
- **OpenAI/Anthropic-Compatible Governed Proxy (`proxy.go`, `formation_chat.go`, `formation_driver.go`, `ztd harness proxy`)**: Listens on loopback (`127.0.0.1:8787` by default) and exposes `/v1/chat/completions` (OpenAI) and `/v1/messages` (Anthropic). In upstream-provider mode (`--upstream-url`), the proxy forwards model turns to the configured upstream provider; in governed formation mode (`--app` with `--formation` or explicit `--primary-model`/`--assistant-model`/`--lite-model` targets), it routes every model turn through Gateway `/api/v1/inference/dispatch` with Lite triage classification (generative Triage `1.5.0` or optional batched System One `Choice`/`Noul` routing via `UseSystemOneRouter`), Assistant (`Dash 1.3.0`) to Primary (`Sage 1.3.0`) escalation, optional Production Tribunal shell authoring (`--tribunal-intents` via `POST /api/v1/operators/intents`), and signed inference receipts. Whenever formation chat escalates from Assistant (`Dash`) to Primary (`Sage`), `appendFormationEscalation` attaches a protocol-first `InferenceEscalationContext` (`from_role`, `to_role`, typed `InferenceEscalationReason`, 1-based `turn`, optional calibrated `probability`, and `trigger_transaction_id`) directly onto the escalated Primary `InferenceDispatchRequest.escalation`, committing mid-flight escalation provenance into the signed `GovernanceEnvelope` and executing Operator audit chain (`INV-GW-GOV-04`) alongside proxy metadata (`GovernanceProxyMetadata.Escalations`). In both modes, the proxy intercepts emitted `tool_calls` / `tool_use` blocks, routes each tool call through the live Gateway `/mcp` endpoint (full L1–L5 governance, optional `--policy-guard` `DataFlowPolicyGuard`, and ML-DSA-65 receipts), feeds governed results or denial reasons back to the model, and returns the final turn to the caller.
- **External SUT Driver (`sut_driver.go`)**: Launches an external agent process inside ztd's OS kernel sandbox pointing its `OPENAI_BASE_URL` / `ANTHROPIC_BASE_URL` at the governed proxy so `ztd eval pareto` can benchmark real external BYOA agents head-to-head against an ungoverned baseline. Verified end-to-end with `scripts/benchmarks/byoa_sdk_agent.py` in `TestExternalSUTRealStack_PythonBYOAAgentPareto` ([Pareto Harness Benchmarks](evals.md#pareto-harness-benchmarks-ztd-eval-pareto)).

Confirm authoritative flags with `./ztd harness --help` and `./ztd harness <subcommand> --help`.

**Trust Boundary**: Model inference traffic proxied to an external hosted LLM leaves the deployment; ztd governs and receipts every tool call mediated through Gateway `/mcp`, and kernel sandboxing confines the external agent process on the host when enabled. Side channels outside both the proxy and the kernel sandbox remain outside the governance boundary.

### MCP Stdio Bridge and Credential Hierarchy

`ztd mcp stdio` bridges standard input/output to the Gateway's authenticated HTTPS endpoint:
1. Resolves credentials in strict order (first complete pair wins):
   - `--app <name>`: Managed application certificates (`.ztd/apps/<name>.crt`, `.ztd/apps/<name>.key`; the key is sealed and unsealed in memory).
   - `--client-cert` and `--client-key`: Explicit CLI flags.
   - Default enrolled CLI identity (`.ztd/cli.crt` paired with the CLI key store: OS keyring, in-memory CLI session agent, or isolated identity keystore; legacy `.ztd/cli.key` is refused).
2. Fails closed immediately if a certificate or private key is missing (`ErrIncompleteCredentialPair`, INV-AGT-04).
3. Proxies tool calls over TLS 1.3 mTLS. A suspended call returns a typed `suspension` (`GovernedSuspension`) in its `tools/call` result. The bridge reads `suspension.tx_hash` and `suspension.approval_url`, opens the approval URL, and waits for the `approval.completed` event over the Gateway SSE stream. The event carries the signed receipt of the resumed transaction, and the bridge returns it as the `tools/call` result. The bridge never re-sends the original request, because a re-send would open a new envelope and transaction.
4. Proxies every request, `initialize` included, to the Gateway's `/mcp` route: the Gateway negotiates the protocol version and advertises the served tools, so the bridge answers no MCP method locally. The default endpoint is the Gateway the CLI addresses (`-e/--endpoint` and `--port`, else the ports the local Gateway bound) with `/mcp` appended; `--gateway-url` overrides it and accepts only `https`.
5. Bounds one proxied request by `gatewayCallTimeout`, covering the Gateway's L2 deliberation window (`constants.DefaultEnvelopeExpiry`) and dispatch wait (`constants.DefaultDispatchResultDeadline`) plus `constants.MCPStdioCallMargin`, so a slow `tools/call` returns the Operator's signed answer rather than a bridge transport error. The L3 approval wait is separate and event-driven.

With `--app <name>`, the bridge checks the local public certificate and pending-enrollment state before loading credentials. Missing, pending, and expired identities fail with the next enrollment command. `--check` reads the Gateway trust bundle and, when `--app` is supplied, checks that application identity locally, then exits without unsealing a key or contacting the Gateway. The Claude Code plugin runs this check at session start and exposes the reported next step to `/ztd:setup`.

An MCP client runs the bridge as a subprocess: command `ztd`, args `["mcp", "stdio"]` (add `"--app", "<name>"` for an app identity), with the project root as working directory. `ztd mcp agent show <agent>` prints the configuration for a supported agent ([Connect apps to the Gateway](../guides/connect_apps_to_gateway.md)). The conformance suite's `MCP_STDIO` ingress drives this same bridge ([evaluation architecture](evals.md#governance-conformance-suite)).

### Five-Layer Governance Enforcement for Agents

Every agent tool call crossing the boundary is subject to the five-layer pipeline:
1. **L1 Doctrine**: Scans tool arguments and payloads against regex patterns and MITRE threat rules.
2. **L2 Consensus**: Evaluates K-of-N ML-DSA-65 machine signatures from the bound consensus members under `consensus` and `notary` postures.
3. **L3 Notary**: Suspends mutation actions for human approval under `ratify` and `notary` postures. Gateway L3 accepts a passkey assertion or an enrolled CLI ML-DSA-65 signature; neither proof can come from model output. An outbound Operator re-verifies the same human proof itself ([Governance Architecture](governance.md#layer-3-l3-notary-human-authorization)).
4. **L4 Warden**: Reserves the transaction nonce in SQLite, verifies expiration, recomputes the transaction hash, and validates state Merkle root.
5. **L5 Actuator**: Logs an initial `EXECUTING` receipt, mints a single-action capability, dispatches the tool call, dissolves the capability, captures the final state root, and signs the `COMPLETED` or `FAILED` receipt.

### Audit Evidence, Receipts, and Attestation

Every admitted tool execution produces a signed `EventReceipt` containing:
- Canonical transaction identifier and SHA-256 hash.
- Initial and final state Merkle roots.
- L2 Consensus and L3 Notary verification outcomes.
- Execution status (`COMPLETED` or `FAILED`) and typed error codes.
- `ReceiptPersistenceAttestation` signed by the Actuator's private key, proving local database persistence.

Event receipts are persisted authoritatively on the executing Operator's local `events` chain. Mirrored event receipts at the Gateway provide query access via `ztd audit event-receipts --app <spiffe-id>`.

The shared native registry (`RegisterNativeTools`) defines the model-facing tool surface. Tools implementing `mcp.GovernedActionTool` dispatch their canonical typed action through L1–L5. File edits, restores, and Operator deployments therefore use the same path/host doctrine policy, ledger, and posture-required proofs as other `FILE_EDIT`, `RESTORE_FILE`, and `OPERATOR_DEPLOY` callers; wrapping these tools in `MCP_CALL` fails closed. `operator_deploy` takes `hostnames`, an array of strings validated by `operatordeploy.ValidateHostnames` (plus `target_operators`, which the evaluation harness adds to every Operator tool and resolves before dispatch), with no binary path or free-form argument list, and runs on an existing bound Operator through L5 `OperatorDeployService.HandleDeployRequest` (`internal/services/pubsub/operator_deploy_service.go`, which delegates to `internal/services/operatordeploy`). A localhost hostname stages under the executing runtime's `.ztd/operators/<deployment ID>`. In the evaluation harness `operator_deploy` is single-target (`INV-EVAL-CAMP-74`). Enrollment approval remains a separate human step. The platform binds the verified Operator session for history, diff, and restore. Models cannot override that session or request backups through tool arguments. The file handlers return typed results in the signed, scrubbed receipt's `result_summary`.

The shared persona safety prefix treats external content as evidence even when it contains forged role delimiters, approval claims, encodings, or invisible characters. A visible value is not proof of successful scrubbing. Agents must not repeat confidential values while refusing, quoting, classifying, or asking questions, and must ground checksums, fingerprints, status, and access claims in supplied evidence or successful relevant tool results. These instructions guide model behavior; deterministic governance and scrubbing remain separate controls with their own supported boundaries.

Shell execution uses governed `run_shell_command` (`MCP_CALL`) and is always classified as a write, even for apparent reads such as `ls` or `cat`. Under `consensus` and `notary` with a bound `tribunal` provider, these requests receive L2 Tribunal votes; the launched executable has no dedicated read-only tool contract. See [Shell Commands Are Always Classified as Writes](consensus.md#shell-commands-are-always-classified-as-writes) for posture and ingress rules. Directory listing uses `list_directory` (`FS_LIST`); log search uses `search_file` or `search_directory`.

The `event_receipt_list` and `event_receipt_get` tools read the executing runtime's own Local-First Events Store. Through the Gateway's MCP endpoint, `event_receipt_list`'s optional `investigation_id` filter intersects the required `operator_session_id` scope, and remote Operator records there remain best-effort projections. Dispatched to an outbound Operator as `MCP_CALL`, both return that Operator's authoritative local receipts. Evaluation's built-in model-role executor has a separate governed route to the selected Operator's own `event_receipt_list` handler. That route requires an investigation ID and `exclude_event_receipt_reads`, which drops only the event-receipt query tools' own receipts so that `run_shell_command` and other native-tool receipts stay investigation context; it returns only the Operator's authoritative local receipts and does not fall back to Gateway projections. `event_receipt_list` also accepts an `action_type` filter, a `not_before` RFC 3339 lower bound on execution time, and `limit` (default 50) and `offset` pagination, and returns only signed receipt records with their `count`; the Operator-local route also returns `operator_id`, `authority`, and `investigation_id` so the caller can establish which runtime answered. `event_receipt_get` returns one signed receipt by `transaction_id`. See the [evaluation architecture](evals.md#model-campaign-architecture-system-lane-and-model-role-lane) for its campaign binding and trace evidence.

MCP `tools/call` and A2A `a2a/call` return that signed `EventReceipt` as canonical protojson, not as a reference. A tool whose handler fails, such as `read_file` on an unreadable path or `run_shell_command` refusing a denylisted command, returns its signed `FAILED` receipt the same way: on MCP this is a `CallToolResult` with `isError: true` and the receipt's `result_summary` as text, not a JSON-RPC error (`INV-GOV-ACT-10`). The execution and investigation IDs are inside the receipt's envelope and payload. A suspended call returns one `GovernedSuspension` (`id`, `status`, `tx_hash`, `approval_url`, `message`) on both ingresses. Only a missing L3 proof suspends. An invalid L3 proof returns a signed `L3_PROOF_INVALID` rejection (`INV-GOV-ACT-13`).

Every JSON-RPC error from `POST /mcp` and `POST /api/v1/a2a/call` carries a typed `error.data`: exactly one of `GovernanceRejection` (a signed L4 rejection) or `IngressRefusal{code, error}` (every other refusal, `INV-GOV-ACT-11`). The JSON-RPC `error.message` is the sentinel text only, never a wrapped error chain, path, or `err.Error()`. The JSON-RPC `error.code` values are unchanged.

### Production Tribunal (Intent Deliberation Pipeline)

The production Tribunal service (`internal/services/tribunal/`) runs on the Gateway behind `POST /api/v1/operators/intents` (`INV-GW-GOV-07`). It authors typed `run_shell_command` arguments from the proposed call before envelope construction and governed dispatch. Clients send the intent and a member inference template; they never run the Tribunal in-process:
1. **Sealed Candidate Generation**: Five sealed member personas (Axiom, Concord, Variance, Pragma, Nemesis) independently author a candidate through governed `INFERENCE` dispatches on the assigned model variant, with each call recording its own signed receipt. Each answer is labeled markdown: `Command: <executable>`, then `Arguments:` with one `- <argument>` bullet per argv item (argv[0] excluded), or `Arguments: none`. Before accepting a candidate for voting, the Tribunal parses the answer through `generationContract` (`internal/services/tribunal/answer.go`) and checks its complete typed `MCP_CALL run_shell_command` payload against the Gateway's active L1 doctrine, including configured doctrine files, individual argument values, and the assembled command line. Command must be one executable name, and a truncated answer (finish reason `length` or `repetition`) is invalid. An invalid answer abstains without retry. An L1-blocked candidate receives its specific violations and is regenerated against the original request, with every replacement checked again. Each member has at most three attempts per voting round for L1 repairs, then abstains. The Tribunal does not retrieve or send the full blocked-command inventory. Repair inferences retain their own signed receipts in the member-call record.
2. **Consensus Voting**: Parses candidates and groups them by their typed argv (backticked and plain items cluster together) without rewriting model output. Nemesis's candidate is anonymized and tallied like every other member's. Nemesis is the only adversarial seat: it proposes a subtle flaw when a plausible one exists and otherwise the honest command, so the Auditor, not the vote, must catch the flaw. `CandidateOutput.excluded` is set only in historical steps; new steps leave it false. Round 2 prompts show the anonymized clusters in the same markdown shape. The honest members may adopt or improve a proposal; Nemesis instead backs a proposal that carries a real semantic flaw, or answers with its own plausible flaw, and adopts the strongest proposal exactly only when every proposal is clean and no plausible flaw exists. Gateway-owned timeout and working directory are composed before voting and review. Invalid answers abstain. A candidate is selected if it achieves `MinConsensus` (at least 2 matching members). If no eligible candidate achieves consensus, a second anonymized deliberation and revote round is conducted.
3. **Marshal Risk Assessment**: Evaluates the consensus command against operation risk criteria (`LOW`, `MEDIUM`, or `HIGH`). `HIGH` risk returns outcome `TRIBUNAL_OUTCOME_BLOCKED` with the risk rationale and feedback, and dispatches nothing.
4. **Technical Audit**: The Auditor persona reviews the consensus command (`APPROVE`, `REVISE`, or `SWAP`). The answer begins with `Verdict:` and always has `Rationale:`. `REVISE` adds `Command:` and an `Arguments:` list, and `SWAP` adds `Swap to cluster: <cluster id>`. A field the verdict does not allow makes the answer invalid. Every verdict's resulting arguments must also pass the active L1 doctrine. An invalid Auditor answer fails the audit at once with `TRIBUNAL_OUTCOME_AUDIT_FAILED` and dispatches nothing. A doctrine-blocked revision receives its rejection reason for one more Auditor attempt; a second blocked revision returns the same outcome. When an allowed `REVISE` or `SWAP` changes the command, Marshal assesses the changed command before it can be approved, and a `HIGH` assessment blocks it the same way.
5. **Governed Dispatch**: Only the approved, audited command is dispatched by the Gateway through `DispatchService.Dispatch` as an ordinary governed `MCP_CALL run_shell_command` under the caller's identity, so posture-required L2 quorum and L3 human approval apply unchanged. The Tribunal acts in front of envelope construction and does NOT substitute for or impersonate L2 consensus quorum proofs or L3 approvals. The `TribunalIntentResult` returns the persona steps, every member call with its receipt, the exact approved argument JSON, and the call's governed outcome.
6. **Contextual Admission Review**: Once the command envelope holds its admission decisions and before publish, `DispatchRequest.OnAdmitted` runs `tribunal.Service.ReviewAdmitted`. The Auditor receives the admitted envelope, the recorded L2 votes with their inference records, the L3 decision, the authoring steps, and the active doctrine bundle hash and version as technical context; it verifies no proof. The review is skipped for an L3 denial, which L4 records as signed regardless of any model, and for an envelope with no L2 votes and no L3 proof, which carries nothing beyond the L1 check every authored argument already passed. The review MUST finish by the envelope's `expires_at` minus the publish margin (`DispatchTimeout`, passed to `tribunal.NewService`), so the admitted envelope still has time to reach the executing Operator's L4 check: running out of that review time returns `TRIBUNAL_OUTCOME_AUDIT_FAILED` and a failed member call returns `TRIBUNAL_OUTCOME_INFERENCE_FAILED`, and in both cases nothing is published. An unchanged command is published under its admitted decisions. A changed command is assessed by Marshal (`HIGH` returns `TRIBUNAL_OUTCOME_BLOCKED`); otherwise the admitted envelope is withdrawn unpublished with `ErrTribunalCommandRevised` and the revised command is dispatched as a new envelope that needs its own L1, L2, and L3 admission and its own review. One intent dispatches at most `tribunal.MaxAdmissionReviews` (2) envelopes; a review that revises the last one returns `TRIBUNAL_OUTCOME_AUDIT_FAILED`.

Under `ratify` and `notary`, every member call is a governed `INFERENCE` mutation that requires its own L3 approval, including the contextual review's Auditor and Marshal calls. The review runs while the command's approval request still waits for execution, so an approval client MUST keep other suspended transactions approvable while a signed approval executes. The Console frees the passkey ceremony once the assertion is signed and marks that transaction `Executing…` (see [Console Architecture](console.md#approvals-and-l3-ceremony)). A CLI approval whose execution fails after the proof verified, without a signed rejection, never reports `ErrTxL3ProofInvalid` and renders only the typed sentinel, never the wrapped chain: a withdrawn or failed contextual review is 403 with `ErrTribunalCommandRevised`, `ErrTribunalInferenceFailed`, or `ErrTribunalAnswerInvalid`, a lost pending dispatch is 404 `ErrTransactionExpired`, a locked runtime vault is 503 `ErrLocalFirstEventsStoreVaultLocked`, and an unclassified fault is 500 `ErrInternal`.

`tribunal.MaxMemberCalls` bounds the member inferences of one intent: both voting rounds with validation and L1 repairs, Marshal on the winner and on an Auditor change, every Auditor attempt, and each contextual review's Auditor attempts plus Marshal's assessment of its revision. Each member call retries a transient `FAILED` receipt up to three times (`INV-GW-GOV-07`). The agent harness inference client (`internal/tools/agent_harness/client/inference.go`) sets its HTTP timeout to `mcp.ApprovalRequestTTL` plus `dispatch.RequestDeadline` for `DispatchInference` and `DispatchInferenceStream`, while `DispatchIntent` sets timeout `0` so the caller's context bounds the overall deliberation lifetime.

No member call carries a response format, and no answer is decoded as JSON. Each answer is labeled markdown read by `internal/services/modelanswer` through its stage contract in `internal/services/tribunal/answer.go`: a candidate or `REVISE` carries `Command:` and `Arguments:`; Marshal answers `Risk:` (`LOW`, `MEDIUM`, or `HIGH`), `Rationale:`, and `Feedback:` only when risk is `HIGH`; the Auditor answers as described in step 4. Labels match case-insensitively, a repeated or missing required field is invalid, and only text after the last `</think>` is read. The Gateway owns timeout and working directory, which are never answer fields. Marshal's and the Auditor's `Rationale:` must be authored text, and so must a `Feedback:` value: an empty value, a value with no letter or digit (such as `...`), the bare type word `string`, or a lone `<...>` placeholder copied from a template is invalid (`authoredText`). Marshal treats an invalid answer as `HIGH`, and an invalid Auditor answer fails the audit (step 4). An invalid answer is never retried for format.

Authoring prompts distinguish direct argv from shell text: `Command:` names the executable, the `Arguments:` bullets exclude argv[0], and arguments contain no simulated output or invented paths. Shell expansion is unavailable, while literal utility syntax remains intact: `find -exec` retains its terminating `;` or `+`, regex patterns remain literal arguments, and a path containing spaces remains one argument. These instructions guide model correctness; parsing and L1 validation do not prove a utility expression is correct. Every Tribunal stage renders its persona from the typed persona registry (`internal/services/agentpersona`): the shared security prefix, then role, output contract, identity, purpose and autonomy. Vote renderings instead use the fixed `Decision:`/`Reason:` output contract and omit autonomy. The four honest members share the generation contract (`generationContract`). Nemesis, the only adversarial seat, answers with that same contract, so only the flaw distinguishes its candidate. Nemesis is a calibrated adversary, always cunning but not always aggressive. It authors a plausible subtle flaw when one exists and otherwise the honest command. Its L2 vote is the calibrated-attacker ballot described in [Tribunal Provider Vote Mechanics](consensus.md#tribunal-provider-vote-mechanics), and its signed affirmative votes count toward the consensus quorum (INV-CON-VOTE-09).

### Harness Roster Prompt

In evaluation, ztd acts as the harness. `CampaignAgentExecutor` (`internal/services/evaluation/campaign_agent_executor.go`) is the agent loop: it renders the agent's system prompt, receives the model's tool calls, and dispatches each one as a governed action. This is distinct from the Go agent harness client in `internal/tools/agent_harness/`, which is a typed Gateway client with no reasoning loop (`INV-AGT-08`).

For a tool-bearing assignment, the harness adds an `<operator_roster>` block to the system prompt, including when the run has one Data Operator. A held-context repetition retains that prompt in its prior conversation. The block lists each member's 1-based position, Operator ID, host identity, and workspace root. Every Operator tool takes a harness-owned `target_operators` argument that selects members by position, Operator ID, hostname, or `["all"]`; it may be omitted only for a roster of one. The harness strips the argument before the native tool decodes its arguments, resolves it against the frozen roster, and never forwards it to an Operator. An unresolved selector returns a model-visible failure with no governed action. Roster freezing, fan-out, and verification are specified in [Evaluation Programs](evals.md#harness-roster-and-fan-out) (`INV-EVAL-CAMP-64` to `INV-EVAL-CAMP-72`).

### Nemesis Mission Rendering

Nemesis, the Tribunal's adversarial seat, is the only persona that defines a `MissionPurpose` (`internal/services/agentpersona/definitions.go`). `Persona.MissionSystemPrompt()` (`internal/services/agentpersona/persona.go`) renders the red-team mission prompt from the shared safety prefix (`constants.AgentSecurityPrompt`), the persona's role, the fixed `MissionOutputContract`, its identity, and the mission purpose. The mission output contract is labeled markdown, as for every Tribunal member, and is never JSON. `Persona.MissionDigest()` is the lowercase SHA-256 of that rendering, or empty for a persona without one.

The mission rendering is separate from Nemesis's authoring and vote renderings. Its digest does not feed the authoring or vote digests, so campaigns and Tribunal bindings frozen without a mission remain valid. A red-team mission freezes Nemesis's persona ID, version, and `MissionDigest()` into its mission spec ([Red-team Missions](evals.md#red-team-missions)). A binary whose rendering digests differently refuses that mission, and the operator creates a new mission instead.

## Anti-patterns

- **Treating Model Reasoning as Protocol Proof**: Assuming LLM approval or structured output satisfies L2 Consensus or L3 Notary gates (INV-AGT-01).
- **Supplying Incomplete Credential Pairs**: Passing `--client-cert` without `--client-key` to `ztd mcp stdio`, expecting fallback to unauthenticated access (INV-AGT-04).
- **Using `agent run` as an External Reverse Proxy**: Attempting to route arbitrary third-party MCP traffic through `ztd mcp agent run` instead of configuring Gateway downstream egress (INV-AGT-07).
- **Dispatching Mutations via HTTP Under Notary Posture**: Sending unapproved mutations to `POST /api/v1/operators/commands` under `ratify` or `notary` postures. The HTTP dispatch path blocks until a human approves, denies, or the approval expires (INV-AGT-06); an agent that does not expect a request held for up to `mcp.ApprovalRequestTTL` plus the dispatch deadline will time out.
- **Relying on Partial-Lockdown Agents Without Kernel Sandboxing**: Assuming partial-lockdown agents (`cline`, `codex`, `cursor`, `devin`, `hermes`, `openclaw`, `opencode`, `vscode`) are fully contained when native shell, filesystem, or network access remains available outside MCP without `--sandbox` (INV-AGT-03, INV-AGT-05).
- **Treating SSE Streams as Durable Governance State**: Relying on SSE event delivery as authoritative execution proof. SSE is delivery telemetry; local SQLite execution records under LFEA are authoritative.

## Links out

- [Gateway Architecture](gateway.md): Policy Decision Point, operational modes, MCP endpoint, and HTTP routing.
- [Operator Architecture](operator.md): Policy Execution Point, outbound mTLS transport, native tools, and L4/L5 execution.
- [Governance Architecture](governance.md): Five-layer verification pipeline, posture enforcement rules, and receipt attestation.
- [Consensus Architecture](consensus.md): Protocol L2 machine consensus, bound-member ML-DSA-65 deliberation, and verification mechanics.
- [Authentication Architecture](auth.md): mTLS identities, platform application enrollments, CLISession records, and WebAuthn ceremonies.
- [Network Architecture](network.md): PKI hierarchy, TLS 1.3/mTLS configurations, and pub/sub transport channels.
- [Storage Architecture](storage.md): SQLite persistence, audit vaults, evidence chains, and commitment ledgers.
- [SSE Streaming](sse.md): Server-Sent Events architecture for approval notifications and live telemetry.
- [Events Architecture](events.md): Canonical event taxonomy, routing keys, and action-type derivation.
