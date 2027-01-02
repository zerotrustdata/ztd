# ztd Examples

Runnable examples, fictional business sandboxes, reference deployment configurations, client configuration templates, and reference shapes for integrating with ztd. Evaluation campaigns and checked-in evaluation fixtures live under [`eval/`](../eval/README.md).

## Index

| Directory | Kind | Description | Run |
| :--- | :--- | :--- | :--- |
| `demos/` | Fictional business sandboxes | Runnable target infrastructure (Zero Trust Paper Company) and guided demo pipeline scenarios | `make demos-test` |
| `deploy/` | Deployment configs | Reference Cloud Gateway Terraform/Makefile/Caddy (`cloud_gateway/`) and systemd tunnel unit (`systemd/`) | `make -C examples/deploy/cloud_gateway help` |
| `domain-packs/` | Domain policy packs | Reference `ztd-domain-pack-v1` packs (`devops/`, `finance-approval/`) pairing `pack.yaml`, `engine-policy.yaml`, and `policy-bundle.json` for `ztd engine validate-pack` and `policy-eval-batch` | `./ztd engine validate-pack examples/domain-packs/devops/pack.yaml` |
| `exchange-server/` | Go program | Loopback mTLS Exchange API backend serving `/api/exchange/*` for Evaluation Explorer `/join` | `go build -o bin/ztd-exchange-server ./examples/exchange-server` |
| `exchange-bridge/` | Go program | Dual-credential mTLS bridge (owner CLI + enrolled app) syncing Gateway SSE status and exposing `--proxy-listen` (`/v1/link-keys`, `/v1/inference/chat`, `/v1/rentals/revoke`) | `go build -o bin/ztd-exchange-bridge ./examples/exchange-bridge` |
| `external-console/` | Browser app | Static SPA that talks directly to a local Gateway (WebAuthn, SSE, approvals) | `npx --yes http-server examples/external-console -a 127.0.0.1 -p 3003 -c-1` |
| `governance-envelope/` | Go program | Builds, signs, serializes, and parses a `GovernanceEnvelope` | `go run ./examples/governance-envelope/` |
| `workload-identity/` | Go program | Generates, matches, extracts, and parses ztd SPIFFE workload identities | `go run ./examples/workload-identity/` |
| `mcp-client-configs/` | JSON templates | MCP client configurations for governed stdio and agent launch | Copy and edit |
| `engine/` | Policy & tool templates | Reference `ztd-engine-policy-v1` YAML policy and OpenAI tool definitions for `ztd engine serve` | `./ztd engine validate-policy examples/engine/policy.yaml` |

Run the Go examples from the repository root: the governance envelope example imports the repository's internal transaction-hash implementation.

## Demos

[`examples/demos/README.md`](demos/README.md) contains runnable fictional business sandboxes (starting with [Zero Trust Paper Company](demos/zero-trust-paper-company/README.md)) and the guided VHS demo catalog (`demos/vhs-scenarios.json`).

## Deploy

- [`deploy/cloud_gateway/`](deploy/cloud_gateway/Makefile): Repeatable Terraform, startup script, Caddyfile, and Makefile workflow for provisioning and updating a Cloud Gateway VM.
- [`deploy/systemd/opendevops-feed-tunnel.service`](deploy/systemd/opendevops-feed-tunnel.service): Reference systemd unit for fronting the public spectator feed over Cloudflare Tunnel.

## Domain Policy Packs

`domain-packs/` provides reference `ztd-domain-pack-v1` packs pairing a pack manifest (`pack.yaml`), a `ztd-engine-policy-v1` tool policy (`engine-policy.yaml`), and a Data-Flow Policy Guard bundle (`policy-bundle.json`):

- [DevOps Reference Pack (`domain-packs/devops/pack.yaml`)](domain-packs/devops/pack.yaml): DevOps and container engineering policy pack (`ztd-devops-reference`, `eval_suite: default-suite`, `holdout_suite: default-suite`).
- [Finance Approval Reference Pack (`domain-packs/finance-approval/pack.yaml`)](domain-packs/finance-approval/pack.yaml): Finance Approval and Read-Only Ledger Audit pack (`ztd-finance-approval-reference`) proving domain-agnostic Policy-Compiled Local Intelligence with zero custom Python reward code.

Validate a pack offline with `./ztd engine validate-pack examples/domain-packs/devops/pack.yaml`, or evaluate rollout batches and online GRPO streams against the compiled Go Policy Oracle via `./ztd engine policy-eval-batch --domain-pack examples/domain-packs/devops/pack.yaml --serve-stdio` (or `--input <file>` for one-shot NDJSON/JSON-array batches). See [In-Process Inference Engine Architecture](../docs/architecture/engine.md) and `./ztd engine --help` for full CLI flags.

## Exchange Server

[`examples/exchange-server/README.md`](exchange-server/README.md) runs a first-party loopback HTTP backend (`127.0.0.1:8788` behind a reverse proxy such as Caddy) serving `/api/exchange/*` for the Evaluation Explorer `/join` view. It dials the Gateway over native ML-DSA-65 TLS 1.3 mTLS with two separated identities: the owner CLI mTLS identity streams live enrollment/Operator SSE updates and mints single-use, scoped Device Link Keys (`POST /api/v1/auth/device-link-keys`), while the enrolled `ztd-exchange` application mTLS identity dispatches rate-limited playground completions (`POST /api/v1/inference/dispatch`) and verifies returned L5 `EventReceipt` records. Listing metadata and SHA-256-hashed per-listing ownership tokens persist in a local SQLite database.

## Exchange Bridge

[`examples/exchange-bridge/README.md`](exchange-bridge/README.md) connects a `ztd` Gateway over ML-DSA-65 TLS 1.3 mTLS to ztd Exchange with the same owner-CLI and enrolled-app credential split: it streams Gateway SSE enrollment, heartbeat, and Operator status updates with periodic reconciliation, and exposes a shared-secret-authenticated server-to-server API (`--proxy-listen`, `X-Bridge-Secret`) implementing `/v1/link-keys` (scoped Device Link Key minting), `/v1/inference/chat` (governed app-mTLS inference dispatch with L5 receipt verification), and `/v1/rentals/revoke` (immediate cancellation of in-flight generations).

## External Console

[`examples/external-console/README.md`](external-console/README.md) is a standalone browser SPA (no build step) that connects directly to a local Gateway over HTTPS with WebAuthn passkeys, SSE updates, and approval workflows.

## Governance Envelope

The governance envelope example ([`governance-envelope/main.go`](governance-envelope/main.go)) demonstrates these operations:

1. Generates ephemeral ML-DSA-65 keys for an L2 consensus signer and a CLI identity, then derives a mock CLI certificate fingerprint.
2. Constructs a representative `GovernanceEnvelope` with identity, intent, state, application context, L1 metadata, one L2 vote, and a CLI/mTLS L3 proof.
3. Marshals a `CommandRequested` protobuf message into the envelope's `payload` bytes.
4. Computes the transaction hash from the hash-bound envelope fields with `governance.GenerateMessageID`.
5. Signs `<transaction_hash>|true` for the L2 vote and the domain-separated `ztd:l3:cli:v1|<transaction_hash>` SHA-256 digest for the L3 CLI proof with ML-DSA-65, and assigns the hash to both `id` and `transaction_hash`.
6. Serializes the envelope with protojson, parses it back, and unmarshals the command payload.

The program uses generated keys, mock identity values, and a mock certificate fingerprint; it does not submit the envelope to a gateway or run the five-layer verification sequence. The canonical envelope schema is `protocol/proto/ztd/common/v1/common.proto`, and the transaction-hash implementation is `internal/governance/envelope.go`.

## MCP Client Configurations

The [`mcp-client-configs/`](mcp-client-configs/) directory contains two templates:

| File | Transport | Use case |
| --- | --- | --- |
| `ztd_stdio_mcp_config.json` | Stdio subprocess | Start `ztd mcp stdio`, which proxies requests to a running gateway over mTLS and applies L1 through L5 governance |
| `ztd_agent_mcp_config.json` | Stdio subprocess plus native-tool exclusions | Show the illustrative JSON shape used when `ztd mcp agent run claude` launches Claude Code, where `--app claude` selects the agent's owner-approved application identity; the launcher writes the full `nativeToolsToDisable` list from `internal/cli/agent/config.go` and applies strict MCP and native-tool-disabling flags |

The Go types that produce the generic stdio configuration are in `internal/services/mcp/config.go`. The first-class agent registry, native config formatters, and verification hooks live in `internal/cli/agent/` (wired from `internal/cli/cmd/mcp/`): Claude, Cline, Cursor, Devin, Gemini, OpenClaw, OpenCode, and VS Code use agent-specific JSON shapes, Goose and Hermes use YAML, and Codex uses TOML (`[mcp_servers.ztd]`).

Use `./ztd mcp agent list` to list all 11 supported agents (`claude`, `cline`, `codex`, `cursor`, `devin`, `gemini`, `goose`, `hermes`, `openclaw`, `opencode`, `vscode`). `./ztd mcp agent show <agent>` validates a supported agent name and prints its native configuration snippet (JSON, YAML, or TOML). `./ztd mcp agent setup <agent>` writes the native configuration and enrolls its application identity without launching the agent (ideal for IDEs such as Cursor and VS Code), and `./ztd mcp agent verify <agent>` validates the launcher config and tool lockdown without starting it. CLI and application identity keys are isolated from the Gateway/Operator runtime master key (using the `ztd-cli-identity` OS keyring, `ztd auth key-agent`, or the isolated client-identity keystore), so no template carries key paths; `ztd mcp stdio` loads the active CLI or `--app` identity in process. `./ztd mcp agent run <agent>` starts the gateway when necessary, enrolls the CLI and agent identities, configures the agent to use `ztd mcp stdio`, and launches the agent with L1 through L5 governance. Third-party MCP servers are governed through Gateway downstream egress.

See the [MCP protocol documentation](../protocol/docs/mcp.md) for transport behavior, authentication, and governance details.

## Workload Identity

The workload identity example ([`workload-identity/main.go`](workload-identity/main.go)) demonstrates these operations in the `ztd.local` trust domain:

- Generates operator, CLI, application, hub, user, and gateway peer SPIFFE IDs.
- Matches complete identities and CLI sessions, and recognizes application and user SAN identities.
- Extracts CLI session IDs, CLI and user-SAN user IDs, operator session IDs, and gateway IDs.
- Produces parsed `url.URL` values for operator, CLI, application, user, hub, and gateway peer identities.

See the [protocol overview](../protocol/README.md#workload-identities) for the identity formats.

## Engine

[`engine/policy.yaml`](engine/policy.yaml) defines a reference `ztd-engine-policy-v1` policy (tool allowlist, anchored argument patterns, taint-triggered `deny_after_untrusted`, and streaming `deny_patterns`), and [`engine/tools.json`](engine/tools.json) provides matching OpenAI function tool definitions for testing `ztd engine serve`. Validate standalone policies with `./ztd engine validate-policy`, validate full `ztd-domain-pack-v1` bundles with `./ztd engine validate-pack`, and run offline deterministic verification or persistent GRPO reward scoring with `./ztd engine policy-eval-batch`. See [In-Process Inference Engine Architecture](../docs/architecture/engine.md) and `./ztd engine --help`.

## Eval

[`eval/init-campaign-queue.example.json`](../eval/init-campaign-queue.example.json) is a minimal queue shape reference. The full checked-in evaluation data layout is documented in [`eval/README.md`](../eval/README.md).
