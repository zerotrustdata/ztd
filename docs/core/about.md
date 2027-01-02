---
doc_id: about
title: About ztd
audience: developers, operators, security architects, researchers, and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - cmd/ztd/
  - internal/services/gateway/
  - internal/services/governance/
  - internal/services/execution/
  - internal/services/harness/
  - internal/services/engine/
  - protocol/
related:
  - docs/core/position_paper.md
  - docs/architecture/overview.md
  - docs/architecture/governance.md
  - docs/architecture/agents.md
  - docs/architecture/gateway.md
  - docs/architecture/operator.md
  - docs/architecture/engine.md
  - docs/architecture/evals.md
  - docs/guides/post-training.md
  - docs/reference/glossary.md
when_to_read: Understanding why ztd exists, its cryptographic events protocol and layered revocable intent model, PDP/PEP separation, sovereign local-first execution and evidence boundaries, and how the open evaluation and post-training ecosystem fits together.
do_not_use_for:
  - Full empirical benchmark proofs and formal architectural thesis (docs/core/position_paper.md)
  - Step-by-step developer invariants and coding rules (docs/devs/devs.md)
  - Package layout and persistence ownership maps (docs/devs/codemap.md)
  - Test tier specifications and fixture lifecycles (docs/devs/tests.md)
  - Detailed wire protocol message field definitions (protocol/docs/spec.md)
---

# About ztd

## Why ztd Exists

Operational environments span developer workstations, databases, key-value stores, cloud APIs, object storage, containers, hypervisors, edge devices, and host operating systems. Teams of every size—from solo builders on a single laptop to regulated enterprises and air-gapped operators—need reliable context, validation, and execution across these systems.

AI agents, coding assistants, and automated workflows increasingly operate inside those environments with ambient user credentials and direct tool access. When reasoning, authorization, execution, and logging share one process and one trust boundary, an indirect prompt injection, poisoned configuration diff, hallucinated argument, or forged approval note becomes an immediate infrastructure compromise.

The core principle of ztd is: **A model can ask, but it cannot directly act.**

ztd places a deterministic, post-quantum governance and execution boundary between proposals and side effects. Authority to mutate a target comes from explicit process scope, policy rules, cryptographic signatures, and host-local verification—never from a proposer's fluency or stated confidence.

## What ztd Is

Zoomed all the way in, **ztd is a post-quantum cryptographic events protocol for layered, revocable intent**, paired with a strict **Policy Decision Point (PDP) / Policy Execution Point (PEP)** runtime in a single statically linked Apache 2.0 Go binary (`ztd`).

It governs **actions rather than actors**, and it treats every layer—from starting an Operator process to executing a single tool call—as explicit, revocable intent:

- **Layer 0 — Process & Scope Intent (Start to Grant, Stop to Revoke):** Nothing is installed into the host OS. No root daemon, no kernel module, and zero inbound network ports exist. Execution authority begins only when you start an Operator process (`ztd operator start`) with explicit capabilities (`data`, `inference`, `observer`, `provenance`, `web`) and approve its SPIFFE-bound post-quantum mTLS enrollment. Stopping the process or revoking its certificate immediately dissolves that execution surface.
- **Typed Event Contracts:** Every governed mutation is encapsulated as a canonical protobuf `GovernanceEnvelope` bound by SHA-256 transaction hash, durable replay nonce, expiration timestamp, and incremental state Merkle root.
- **Strict PDP/PEP Separation:** The Gateway decides; the host Operator independently re-verifies and executes. Neither trusts the other blindly.

| Component | Architecture Role | Responsibilities |
| :--- | :--- | :--- |
| **`ztd Protocol`** | Cryptographic Events Contract | Canonical Protobuf contracts (`GovernanceEnvelope`, `EventReceipt`, `CommitmentAttestation`), deterministic hashing, SPIFFE identity bindings, replay defenses, and post-quantum proof schemas (defined in `protocol/docs/spec.md`). |
| **`Governance Gateway (ztdg)`** | Policy Decision Point (PDP) | Workload authentication over post-quantum mTLS (ML-KEM + ML-DSA-65), PKI CA management, envelope construction, L1 Doctrine and Data-Flow PolicyGuard, L2 Consensus coordination, L3 Notary ceremonies, routing, embedded Browser Console, and Evaluation Explorer. Hosts an in-process Operator substrate strictly for Gateway-local actions. |
| **`Governed Operator (ztdo)`** | Policy Execution Point (PEP) | Host-side runtime on macOS, Linux, Windows, or mobile/edge targets. Connects strictly outbound over post-quantum mTLS with zero inbound listening ports. Re-verifies envelopes at L4 Warden, executes inside unprivileged OS kernel confinement at L5 Actuator, and retains the authoritative local events store and encrypted git file ledger. |
| **`Consensus`** | Quorum Decision Body | Collects and verifies $K$-of-$N$ ML-DSA-65 (FIPS 204) votes over `<transaction_hash>\|<decision>` from an enrolled consensus application or the Gateway-hosted 5-seat Tribunal panel (default 3-of-5 quorum, including a single `3.2 GB` local System One logit-head controller running in-process via `ztd-engine`). |
| **`Clients & Harnesses`** | Untrusted Proposers & Observers | AI models (local open-weights or hosted APIs), all 11 supported coding agents (Claude Code, Cline, Codex, Cursor, Devin CLI, Gemini CLI, Goose, Hermes Agent, OpenClaw, OpenCode, VS Code), MCP/A2A callers, OpenAI/Anthropic SDK agents behind `ztd harness proxy`, CLI sessions, and the browser console. All operate outside the execution boundary. |

The operating thesis and full empirical proofs across `v1.15.0`–`v1.18.2` are documented in the [Position Paper](position_paper.md).

## The Verification Boundary

Every governed operation crosses five deterministic layers after Layer 0 process scoping:

1. **L1 Doctrine & Data-Flow PolicyGuard**: Decodes typed protobuf payloads and enforces forbidden-pattern field constraints, deterministic MITRE ATT&CK command heuristics, protected `FileEdit`/`FileRestore` path rules, and taint-aware CEL data-flow policy (`DataFlowPolicyGuard`). Optional engine-coupled decode-time governance (`--inference-engine-decode-guard` in `ztd-engine`) can also narrow disallowed tools out of the GBNF grammar and mask active secret literals during token generation, recorded separately in provenance metadata. L1 is enforced in every posture.
2. **L2 Consensus**: Verifies $K$-of-$N$ ML-DSA-65 (FIPS 204) quorum votes over `<transaction_hash>\|<decision>` from enrolled consensus members or the 5-seat Tribunal panel. It applies only to state-changing, non-bootstrap actions (read-only operations are skipped) and is enforced under the `consensus` and `notary` postures.
3. **L3 Notary**: Verifies transaction-bound human approval for mutations. Gateway workflows accept a WebAuthn passkey assertion or an enrolled CLI ML-DSA-65 certificate signature (`ztd auth approve --cli`). Outbound Operators independently re-verify the approval proof and signature against pinned Gateway CA roots. Enforced under the `ratify` and `notary` postures.
4. **L4 Warden**: Host-side pre-dispatch gate on the executing Operator. Checks expiry, durably reserves the replay nonce, re-runs L1 Doctrine locally, recomputes the canonical transaction hash, verifies the bound state Merkle root, and verifies posture-required L2 and L3 proofs. Any mismatch fails closed.
5. **L5 Actuator**: The sole execution boundary on the host. Signs and persists an `EXECUTING` receipt, appends a signed commitment to the local commitment ledger, locally rehydrates UEI-scrubbed tokens strictly in memory, mints a single-use transaction capability, executes inside unprivileged OS kernel confinement (Linux Landlock LSM + Seccomp-BPF + `setrlimit`, or macOS Seatbelt—zero root, zero user namespaces), dissolves the capability, and persists the signed terminal `COMPLETED` or `FAILED` receipt and persistence attestation.

The startup-selected governance posture (`--posture`, default `doctrine`, see `./ztd gw start --help`) fixes at startup whether L2 and L3 gate execution or are audited:

| Posture | L1 Doctrine | L2 Consensus | L3 Notary (Mutations) | L4 Warden | L5 Actuator |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`doctrine`** | Enforced | Audited | Audited | Enforced | Enforced |
| **`consensus`** | Enforced | Enforced | Audited | Enforced | Enforced |
| **`ratify`** | Enforced | Audited | Enforced | Enforced | Enforced |
| **`notary`** | Enforced | Enforced | Enforced | Enforced | Enforced |

Universal integrity checks (L1, canonical hash binding, replay nonce, expiry, state root, payload decode, and L5 receipt signing) fail closed under every posture. The posture-to-predicate mapping lives in `internal/constants/posture.go`.

## Sovereignty, Evidence, and Inclusivity

ztd is designed so security, sovereignty, and modern AI governance are accessible to any team or individual—not restricted to organizations with cloud guardrails or multi-GPU clusters:

- **Tamper-Resistant in Flight, Cryptographically Tamper-Evident at Rest**: In flight and at execution, L4 Warden refuses any modified, replayed, or unapproved envelope fail-closed while L5 OS kernel confinement blocks unauthorized filesystem and network access. At rest, ML-DSA-65 receipts, hash-chained commitments, encrypted git file diffs, and AES-256-GCM vaults sit on the **exact machine where state changed**, making any ledger alteration cryptographically provable offline (`ztd audit verify`, `ztd report verify`).
- **Outbound-Only, Zero-Install, Air-Gap Capable**: Operators initiate outbound post-quantum mTLS connections and require no inbound ports, no root privileges, and no cloud control plane. Air-gapped deployments stage the single static binary and local open-weights models with SHA-256 weight provenance ([Air-Gapped Deployment](../guides/air_gap.md)).
- **Model-Agnostic with a Small-Model Focus**: Run fully offline with built-in in-process **ZTD Engine** (`ztd-engine`) — or optional external local providers (`llama-server`, Ollama) — on a single consumer GPU or CPU, or connect hosted APIs strictly as untrusted proposers. When deterministic L1–L5 enforcement carries the security invariant, compact local models (`3B–8B` executors plus a `3.2 GB` 4-task System One controller) and hybrid Ultra-Lite stacks match or outperform frontier monoliths at a fraction of the cost—detailed with statistical proofs in the [Position Paper](position_paper.md).
- **Reversible UEI Token Scrubbing**: Sensitive values matching scrubbing patterns are replaced with runtime-owned placeholders (`{{UEI_<owner>_<N>}}`) encrypted in the local vault with a 24-hour TTL before leaving the host. Rehydration happens strictly inside L5 Actuator memory on the minting host immediately before execution; foreign or unresolvable placeholders fail closed.
- **Local-First Events Architecture (LFEA)**: Each Operator is strictly authoritative for its own SQLite events database, commitment ledger, git file ledger, and incremental 16-ary Merkle state root under `.ztd/`. Gateway-mirrored receipts are best-effort projections only.
- **Governed Scaling Index (GSI), Local Post-Training & Apache 2.0 Datasets**: Every governed run can feed reproducible local `$0` consumer-GPU post-training (`posttrain-kit`: SFT, SMPO, Online GRPO, and logit-head System One training; see [Post-Training Guide](../guides/post-training.md)). Live witness-verified **Governed Scaling Index (GSI)** evaluations ([Evaluation Programs](../architecture/evals.md#governed-scaling-index-gsi-tracks)) stream publicly at [opendevops.ai](https://opendevops.ai/), Sigstore-signed Apache 2.0 benchmarks, proofs, and corpora publish at [opendevops.ai/datasets](https://opendevops.ai/datasets) (`badoot/ztd-datasets`), and platform documentation, demos, and the interactive 3D Attack Visualizer live at [zerotrustdata.io](https://zerotrustdata.io/).
- **Explicit Limits of the Claim**: Cryptographic receipts attest strictly to operations traversing the governed pipeline. ztd does not govern unmanaged host shells, client-native tools not disabled by the harness, external side channels, or a root-compromised host kernel. Software signatures and hash chains detect SQLite or export tampering within the host boundary and are not hardware enclave attestations.

## Reference Implementation

The reference implementation ships in one Apache 2.0 static Go binary (`ztd`) and provides:

- **Ingress Surfaces**: MCP over HTTP (`POST /mcp`) and stdio (`ztd mcp stdio`), Universal BYOA Agent Harness (`ztd harness proxy` for OpenAI/Anthropic-compatible clients with optional `--sandbox`), A2A JSON-RPC (`POST /api/v1/a2a/call`), governed HTTP command dispatch (`POST /api/v1/operators/commands`), Tribunal plain-language intent authoring (`POST /api/v1/operators/intents`), direct envelope submission (`POST /api/v1/governance/envelopes`), and `ztd operator run`. Paths are defined in `protocol/constants/api_paths.json`.
- **End-to-End Post-Quantum Cryptography**: TLS 1.3 minimum with post-quantum-only ML-KEM key exchange (`MLKEM1024`, `SecP384r1MLKEM1024`, `SecP256r1MLKEM768`, `X25519MLKEM768` in `internal/certs/embed.go`), SPIFFE workload identity, pure ML-DSA-65 PKI and signatures (`internal/pqcrypto/`), and AES-256-GCM at-rest vault encryption. Linux AMD64 FIPS builds (`make fips-build`) link Go Cryptographic Module `v1.26.0` (see [fips140-3.md](../reference/fips140-3.md) for exact scope and external-boundary exceptions).
- **In-Process Inference & System One Engine (`ztd-engine`)**: Native `llama.cpp` runtime (`--inference-engine`) supporting local generative models, single-forward-pass `logits_to_keep=1` System One classification (L2 Tribunal, Criterion Judge, Triage, Pre-Turn Escalation), and opt-in decode-time tool/secret governance (`--inference-engine-decode-guard`). See [engine.md](../architecture/engine.md).
- **Native Tools**: Governed native tools are registered explicitly in `RegisterNativeTools` (`internal/services/mcp/native_tool_registry.go`).
- **Embedded Web Frontends & Streaming**: An embedded React + TypeScript Browser Console (`/console/`) for WebAuthn passkeys, approvals, Operator inventory, and evaluations management ([console.md](../architecture/console.md)), an embedded Evaluation Explorer (`web/evaluation-explorer/`), and Server-Sent Events (SSE) with `Last-Event-ID` replay (`internal/services/gateway/sse_controller.go`).

## Related Documentation

- [Position Paper](position_paper.md): Full architectural thesis, empirical `v1.15.0`–`v1.18.2` proofs (Governed Scaling Inversion, System One, decode-time governance, BYOA counterfactuals), economics, and explicit boundaries.
- [System Architecture Overview](../architecture/overview.md): System topology, component interactions, and transaction lifecycles.
- [Governance Architecture](../architecture/governance.md): Five-layer pipeline specifications, Data-Flow PolicyGuard, posture policies, and receipts.
- [AI Agents and Governance Boundary](../architecture/agents.md): Agent integration patterns, `ztd harness`, tool boundaries, and bypass limits.
- [Gateway Architecture](../architecture/gateway.md): Gateway control plane, routing, PKI, and embedded operator substrate.
- [Operator Architecture](../architecture/operator.md): Host execution mechanics, OS kernel sandbox confinement, native tools, and local audit storage.
- [In-Process Inference Engine Architecture](../architecture/engine.md): Built-in `llama.cpp` runtime, four-point tool governance, and System One execution.
- [Consensus Architecture](../architecture/consensus.md): Quorum algorithms, Tribunal deliberation, and ML-DSA-65 verification.
- [Evaluation Programs](../architecture/evals.md): Governance conformance, witness-verified model/formation campaigns, Pareto benchmarks, and offline verification.
- [Post-Training Guide](../guides/post-training.md): Local consumer-GPU SFT, SMPO, Online GRPO, and System One post-training workflow (`posttrain-kit`).
- [Authentication Architecture](../architecture/auth.md): mTLS, SPIFFE workload identities, WebAuthn, and CLI proofs.
- [Encryption Architecture](../architecture/encryption.md): Vault hierarchy, envelope encryption, UEI token scrubbing, and key management.
- [Storage Architecture](../architecture/storage.md): SQLite audit persistence, incremental state Merkle trees, and git file ledgers.
- [Protocol Specification](../../protocol/docs/spec.md): Wire format definitions, message schemas, and transaction hashing.
- [Glossary](../reference/glossary.md): Authoritative platform terminology, acronyms, and concept definitions.
- **Public Surfaces**: [zerotrustdata.io](https://zerotrustdata.io/) (Platform & [3D Attack Visualizer](https://zerotrustdata.io/visualizer/)) · [opendevops.ai](https://opendevops.ai/) (**Governed Scaling Index (GSI)** & [Apache 2.0 Open Datasets](https://opendevops.ai/datasets))
