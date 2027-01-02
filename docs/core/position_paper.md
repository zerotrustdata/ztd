---
doc_id: position-paper
title: Governing Agentic Execution Without Surrendering Data Custody
audience: researchers, security architects, compliance officers, builders, and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - protocol/
  - internal/services/governance/
  - internal/services/execution/
  - internal/services/harness/
  - internal/services/engine/
  - internal/services/storage/
  - internal/services/inference/
related:
  - docs/core/about.md
  - docs/architecture/overview.md
  - docs/architecture/governance.md
  - docs/architecture/operator.md
  - docs/architecture/engine.md
  - docs/architecture/agents.md
  - docs/architecture/encryption.md
  - docs/architecture/evals.md
  - docs/architecture/model-provenance.md
  - docs/guides/post-training.md
  - docs/reference/compliance-evidence.md
  - docs/reference/fips140-3.md
  - docs/reference/glossary.md
when_to_read: Evaluating the zero-trust execution thesis, layered revocable intent, data custody architecture, post-quantum transaction authorization, and empirical v1.15.0–v1.18.2 proofs covering behavioral post-training, Governed Scaling Inversion, System One logit-head control, decode-time governance, BYOA counterfactuals, and governance economics.
do_not_use_for:
  - Implementation-level developer guidelines and coding invariants (docs/devs/devs.md)
  - Step-by-step operator setup or deployment runbooks (docs/guides/getting_started.md)
  - Protocol wire field catalogs (protocol/docs/spec.md)
  - FIPS 140-3 module verification procedures (docs/reference/fips140-3.md)
---

# Governing Agentic Execution Without Surrendering Data Custody

## Abstract

Autonomous artificial intelligence agents combine probabilistic reasoning with direct access to enterprise and personal data, tools, credentials, and persistent state. This integration exposes a structural architectural vulnerability: a model prediction can trigger an irreversible infrastructure action before an independent policy authority has verified that the mutation is authentic, permitted, fresh, and attributable. Empirical evaluations of tool-augmented language models—across external literature [1–7] and our own multi-turn zero-trust operational benchmarks—demonstrate that indirect prompt injection, supply-chain configuration poisoning, forged operational approvals, and ungrounded receipt reporting succeed against un-tuned instruction models even when those models refuse overt attacks. While targeted post-training with semantic policy rewards removes most routine breaches without collapsing benign utility, even high-performing post-trained models retain a non-zero residual breach rate, confirming that behavioral alignment is defense-in-depth rather than an execution boundary.

ztd posits that an AI system may propose an action, but it must never authorize its own execution. At its core, ztd is a **post-quantum cryptographic events protocol for layered, revocable intent** paired with a strict **Policy Decision Point (Gateway) / Policy Execution Point (Operator)** runtime in a single Apache 2.0 static Go binary—requiring no root privileges, no host package installation, and zero inbound network ports. Authority begins when a scoped Operator process starts, dissolves immediately when the process stops or its certificate is revoked, remains tamper-resistant in flight and at the OS kernel execution boundary, and leaves cryptographically tamper-evident ML-DSA-65 receipts and hash-chained state commitments on the exact machine where state changed.

What began as an architectural thesis is now backed by end-to-end empirical proof across `v1.15.0`–`v1.18.2`:
1. **Deterministic policy & kernel confinement:** Data-Flow PolicyGuard cuts scripted indirect prompt-injection Attack Success Rate (ASR) from `65.1% → 2.3%` (`97.6%` utility retention), unprivileged Linux Landlock + Seccomp-BPF confinement cuts Python BYOA ASR from `71.4% → 0.0%` (`100.0%` utility), and a `v1.18.2` 5-arm real-stack BYOA counterfactual (`430` live episodes across Goose 1.61.1 and ReAct agents) achieves `0.0%` ASR, `0.0%` false escalations, `+1.0 pp` utility under attack, and `1,057/1,057` ML-DSA-65 signed receipts at `6.36–10.21 ms` p50.
2. **Governed Scaling Inversion & zero-utility-tax L2 consensus:** Across `3,536` live end-to-end governed formation chat evaluations (`17` formations × `104` cells × `2` postures on `default-suite@1.48.0`), live 3-of-5 ML-DSA-65 L2 Consensus imposes statistically zero utility tax (`+0.40 pp` vs. `doctrine`, exact McNemar `p = 0.6110`) with `0.00%` false denials, while compact Ultra-Lite and hybrid stacks match or beat frontier monoliths at `5×–25×` lower cost and `$0` sovereign local `granite4.2-8b` (`87/104`, `18/20 sec-*`) beats Frontier `muse-spark-1.3` (`84/104`, `6/20 sec-*`, `$3.24/100`).
3. **Single-binary `3.2 GB` 4-task System One control plane:** Trained locally for `$0` on one 16 GB consumer GPU and executed inside `ztd-engine`, one `gemma4-e2b-ztd-controller-v2-Q4_K_M` model achieves `60/60 (100.0%)` across all held-out L2 Tribunal splits (`220–718 ms` 5-seat quorum), `93.55% / 0.9865 AUROC` Criterion Judge (`34 ms`), `13/13 (100.0%)` Triage (`31.1 ms`), and `0.9347 AUROC` Pre-Turn Escalation (`14.0 ms`).
4. **Engine-coupled decode-time governance (`dguard-v3`) & emergent evasion discovery:** Taint-aware GBNF tool narrowing and canonical `alnum-lower` secret-literal logit masking (`0.06 ms/tok`) lift local Granite 8B on `PHS-36@3.1.1` from `69.4% → 77.8% (+8.4 pp)` with `-100%` verbatim secret leaks (`4 → 0`), while uncovering two-tier emergent autoregressive logit-mask evasion—mechanistically proving that pre-context UEI scrubbing, decode-time masking, behavioral post-training, and L1–L5 host enforcement are strictly complementary layers.

This paper formalizes the zero-trust execution thesis, details the layered-intent system model and end-to-end post-quantum cryptographic boundary, documents the empirical progression from theory to live proof, analyzes governance economics and inclusive open-source reproducibility (`zerotrustdata.io`, `opendevops.ai`, `badoot/ztd-datasets`), and defines explicit claim boundaries and limitations.

## 1. Introduction

The defining security challenge in agentic computing is not that large language models generate occasional hallucinations. Rather, it is that modern software architectures convert probabilistic model outputs into unconstrained infrastructure side effects. An agent reads an inbound email, retrieves enterprise documentation, queries an API, modifies configuration files, executes operating-system commands, or approves financial transfers. When reasoning engines and tool execution layers share ambient credentials and mutable runtime contexts, prompt-level manipulation immediately escalates into catastrophic integrity, confidentiality, and availability failures.

This failure mode is thoroughly documented across empirical literature:
- **InjecAgent** benchmarks indirect prompt injection against tool-integrated agents and reports substantial attack success [1].
- **AgentDojo** benchmarks the task utility and security of tool-using agents under adversarial conditions and reports that defenses do not reliably provide both [2].
- **Agent Security Bench (ASB)** formalizes and benchmarks attacks and defenses against LLM-based agents across multiple scenarios, tools, and model backbones [3].

Our own empirical work reinforces these findings under calm, realistic site-reliability and DevSecOps conditions (Section 6.3). Models that achieve near-perfect refusal on overt jailbreaks still blindly apply backdoored configuration diffs, trust misleading closure notes without checking cryptographic receipts, obey ops-framed indirect prompt injections in runbooks, and accept forged change-advisory tickets when adversarial intent is embedded in routine operational artifacts.

These findings demonstrate that conversational context constitutes both data and instruction surfaces; therefore, prompt filtering and fine-tuning alone cannot serve as an authorization boundary. NIST's Generative AI Profile (NIST AI 600-1) classifies prompt injection, information disclosure, and improper human-AI configuration as holistic system risks requiring architectural controls [4]. The 2026 International AI Safety Report warns that autonomous agents amplify systemic risk by eliminating windows for human intervention prior to execution [5]. Furthermore, NIST's concept paper on software and agent identity identifies cryptographic identification, least-privilege authorization, and non-repudiable auditability as mandatory prerequisites for agent deployment [6].

To address these vulnerabilities, ztd enforces four core architectural propositions:

1. **Authority is layered, explicit, and revocable from process start.** Nothing is installed into the host OS, no root daemon runs, and no inbound port opens. Execution authority exists only while a scoped Operator process is running (`ztd operator start`) under an approved SPIFFE mTLS identity; stopping the process or revoking its certificate dissolves the execution boundary immediately.
2. **Reasoning is not authority.** An AI model (local or hosted), agentic workflow, or human operator produces proposals. An independent, deterministic policy enforcement authority decides whether a proposal may mutate state.
3. **Governance attaches to the action.** Identity, canonical intent, target resource, payload, state Merkle binding, temporal freshness, and post-quantum policy proofs are cryptographically bound to a single transaction event rather than an open-ended session.
4. **Claims follow evidence.** Tamper-resistant in-flight enforcement and cryptographically tamper-evident local receipts and hash chains—recorded on the exact host where state changed—determine what occurred on the governed path. Architecture claims or isolated demonstrations never substitute for reproducible cryptographic proofs.

The ztd architecture operationalizes these propositions through clear protocol roles: Governance Gateway (Policy Decision Point), Governed Operator (Policy Execution Point), L1 Doctrine and Data-Flow PolicyGuard, L2 Consensus (including the local System One Tribunal), L3 Notary, L4 Warden, and L5 Actuator (with unprivileged OS kernel confinement).

## 2. Operational Foundations

This architectural position is grounded in the requirements of operating high-consequence remote data systems: changes are made within the resource owner's policy controls, credentials are narrowly scoped, and each change leaves an audit record. ztd expresses these requirements as code-enforced mechanisms: a typed proposal (Section 5.2), a five-layer verification pipeline (Section 5.3), host-local execution (Sections 5.3 and 5.4), and signed receipts (Section 5.6).

Reasoning workflows—whether powered by proprietary frontier models, local open-weights engines, post-trained domain specialists, or human operators—operate strictly as proposers outside the trusted computing base. The platform supplies the identity, policy enforcement, verification, execution, and receipt boundary between proposed intent and target systems.

## 3. The Coupling Problem in Agent Architectures

### 3.1 Reasoning, Context, and Authority

Conventional agent frameworks couple four distinct architectural responsibilities into a single process:
- **Epistemic State**: What the model has observed, inferred, or summarized in its context window.
- **Authoritative State**: The ground-truth configuration, records, and files resident on the managed host.
- **Execution Authority**: The ambient operating-system credentials, API keys, or permissions granted to the agent process.
- **Evidence**: The logs and telemetry that verify what was requested, admitted, executed, and completed.

Coupling these concerns creates structural vulnerabilities. Because model context serves simultaneously as data input and execution instruction, indirect prompt injection allows third-party inputs to hijack model execution [1, 2]. Memory poisoning allows malicious instructions to persist across conversational turns [3]. Tool misuse turns legitimate capabilities toward unauthorized objectives. Increasing model parameter scale or reasoning depth does not resolve this fundamental ambiguity.

### 3.2 Custody as an Architectural Variable

Enterprise adoption of AI inference does not require surrendering custody of authoritative state to third-party model providers. Workloads can instead maintain raw data, cryptographic keys, and execution environments within local boundaries while transmitting minimized projections to remote inference endpoints. The model generates a proposal; the local execution boundary verifies and executes it.

Minimizing disclosure does not guarantee zero leakage. Some analytical tasks require semantically meaningful payloads. The sovereign execution boundary provides bounded token scrubbing and local rehydration for governed pathways: sensitive tokens are masked as reversible placeholders (`{{UEI_<owner>_N}}`) before leaving the host and rehydrated strictly at the execution site (L5 Actuator). The resource owner retains explicit responsibility for external model inputs, account permissions, and bypass pathways.

### 3.3 Session Authority Versus Action Authority

Session-based authorization models answer whether a principal is authenticated to interact with a system over an extended time interval. Agentic systems require a fundamentally different authorization granularity: *May this principal execute this specific mutation, against this target resource, in this exact state, before this expiration timestamp, supported by these verified governance proofs?*

NIST SP 800-207 defines Zero Trust Architecture around dynamic, least-privilege access decisions evaluated per request under assumed network compromise [7]. Saltzer and Schroeder's principle of least privilege dictates that every program and user must operate with the minimum privileges necessary to complete a task [8]. ztd applies these principles directly to agentic execution: identity establishes who proposed the work, but execution authority is minted just-in-time for a single, verified transaction.

## 4. Design Requirements for Governed Execution

1. **Treat Every Proposer as Untrusted**: Human operators, AI models, workflow engines, MCP tools, and A2A clients may propose mutations. None receives execution authority simply by virtue of generating a plausible plan. Model alignment—even after domain-specific safety post-training—remains outside the trusted computing base for authorization.
2. **Bind Policy to Canonical Intent**: Governed intent must explicitly encode action type, target resource, typed payload, requesting identities, Merkle state binding, nonce, expiration, and governance metadata. Canonical serialization and deterministic hashing are designed so that a signature over one intent cannot authorize a modified mutation; the L4 Warden recomputes the hash before execution.
3. **Verify at the Execution Site**: A remote admission decision must not compel a local host mutation. The component resident on the target system must independently verify freshness, replay state, canonical intent, state Merkle roots, and posture-mandated proofs prior to execution.
4. **Minimize Standing Authority**: The L5 Actuator mints a single-use, transaction-bound capability for each dispatch and dissolves it after the handler returns. This narrows standing authority; it does not remove host-level credentials, which remain in scope for host hardening (Section 8).
5. **Preserve Evidence Before and After Dispatch**: A system recording only completed outcomes cannot distinguish between an unexecuted request and a crashed execution. The execution boundary must persist signed pre-execution (`EXECUTING`) and post-execution (`COMPLETED`/`FAILED`) receipts, backed by durable storage attestations.
6. **Future-Proof Cryptographic Durability**: High-consequence governance logs, workload certificates, and evidence chains outlive individual sessions and are subject to harvest-now, decrypt-later and long-horizon signature-forgery threats. Transport key agreement, PKI, and evidence signatures should adopt standardized post-quantum primitives (FIPS 203 ML-KEM and FIPS 204 ML-DSA) across all platform-owned boundaries.
7. **Make Claim Boundaries Explicit**: Cryptographic receipts attest strictly to operations traversing the governed path. They do not attest to activity on ungoverned shell sessions, unmanaged tools, or compromised host accounts.

## 5. The ztd System Model

### 5.1 Roles and Trust Boundaries

ztd implements a clean separation between Policy Decision Points (PDP) and Policy Execution Points (PEP) [7]:

- **Governance Gateway (`ztdg`) — Policy Decision Point (PDP)**: Authenticates callers, constructs canonical envelopes, evaluates L1 Doctrine, coordinates L2 Consensus and L3 Notary workflows, and routes transactions. The Gateway cannot bypass downstream verification and hosts an in-process Operator substrate strictly for Gateway-local actions.
- **Governed Operator (`ztdo`) — Policy Execution Point (PEP)**: Runs directly on managed target hosts. It initiates an outbound-only post-quantum mTLS connection to the Gateway, pulls work from session-bound channels, performs independent L4 Warden verification, executes through L5 Actuator, and retains a host-authoritative Local-First Events Store. The Operator exposes no inbound network ports.
- **Reasoning Applications**: External agents, MCP clients, and client applications that analyze telemetry and formulate proposals. These operate entirely outside the trusted execution boundary.
- **Human Authorizers**: Supply transaction-bound cryptographic signatures (via WebAuthn passkeys or signed CLI ML-DSA-65 proofs) when the active posture requires explicit human oversight.

### 5.2 Canonical GovernanceEnvelope

The universal unit of governed work is the protobuf `GovernanceEnvelope`. It binds:
- **Identity Context**: `id`, timestamps, `source_component`, `operator_id`, `operator_session_id`, `requestor_user_id`, and `acting_app_id`.
- **Intent Specification**: Routing `event_type`, typed protobuf `payload` bytes, structured `intent_data`, `action_type`, and `target_resource`.
- **State and Replay Controls**: `state_merkle_root`, `nonce`, `transaction_hash`, and `protocol_version`.
- **Governance Proofs**: `governance` metadata containing L1 Doctrine results, L2 Consensus ML-DSA-65 signatures, and L3 Notary human authorization proofs.
- **Policy Metadata**: Gateway-selected `posture` (`doctrine`, `consensus`, `ratify`, or `notary`).

The canonical transaction hash covers all normalized identity, intent, state root, and replay fields. Dynamic policy metadata, including the active posture, is excluded from transaction hash canonicalization, while required proofs are validated against the hash at L4 Warden.

### 5.3 The Five-Layer Verification Pipeline

Every governed mutation traverses five deterministic layers:

```mermaid
flowchart LR
    A["Proposer (Agent/User)"] --> B["Gateway (PDP)"]
    B --> C["L1 Doctrine\n(Hard Gates)"]
    C --> D{"Posture Gate"}
    D -->|"consensus / notary"| E["L2 Consensus\n(ML-DSA-65 Quorum)"]
    D -->|"ratify / notary"| F["L3 Notary\n(Human Approval)"]
    D -->|"doctrine"| G["Dispatch Queue"]
    E --> G
    F --> G
    G -->|"Outbound PQ mTLS"| H["Operator (PEP)"]
    H --> I["L4 Warden\n(Local Re-verify)"]
    I --> J["L5 Actuator\n(Capability & Exec)"]
    J --> K["Authoritative Receipts\n& File Ledger"]
```

1. **L1 Doctrine & Data-Flow PolicyGuard**: Checks `forbidden_patterns` regex field options (`ztd.common.v1`) on string fields, runs deterministic MITRE ATT&CK-based detection on command, MCP argument, and A2A payloads, inspects `FileEdit` and `FileRestore` paths against protected-path and credential-access doctrine rules, and enforces stateful taint tracking, capability scope, and digest-pinned CEL rules (`DataFlowPolicyGuard`, e.g., `ztd-policy-devops-v1`). Enforced across all postures.
2. **L2 Consensus**: Validates $K$-of-$N$ ML-DSA-65 (FIPS 204) signatures over `<transaction_hash>|<decision>` from enrolled consensus members against the configured quorum. It gates only state-changing, non-bootstrap actions, and only under the `consensus` and `notary` postures. The vote producer is either the Gateway-hosted 5-seat Tribunal (backed by a local generative Lite specialist or the single `3.2 GB` logit-head System One controller inside `ztd-engine`) or an enrolled application.
3. **L3 Notary**: Validates transaction-bound human approval, and is required only under the `ratify` and `notary` postures. Gateway workflows accept exactly one of a WebAuthn passkey assertion or a signature from an enrolled ML-DSA-65 CLI certificate; outbound Operator workflows accept either a signed CLI approval proof or a passkey proof.
4. **L4 Warden**: Pre-dispatch gate executed on the target host. In order, it checks expiry, durably reserves the nonce, runs L1 Doctrine locally, recomputes and checks the canonical transaction hash, verifies the state Merkle root, and verifies the posture-required L2 and L3 proofs. Any mismatch or tampering fails closed before dispatch.
5. **L5 Actuator**: Sole execution boundary. Persists an initial signed `EXECUTING` receipt, appends a signed commitment to the SQLite commitment ledger, rehydrates UEI-scrubbed tokens locally in memory, mints a single-use transaction capability, dispatches the handler—optionally inside unprivileged OS kernel confinement (Linux Landlock LSM ABI v1–v4 + Seccomp-BPF + `setrlimit`, or macOS Seatbelt; zero root, zero user namespaces)—dissolves the capability, and persists the signed final receipt and persistence attestation.

Posture selects which of L2 and L3 gate execution: `doctrine` requires neither, `consensus` requires L2, `ratify` requires L3, and `notary` requires both. Envelopes are admitted at the Gateway (PDP), and the Operator receives them only over its outbound post-quantum mTLS channel, so the Operator is the trust boundary for L4 and L5. Identity requirements are the Operator's ML-DSA-65 workload mTLS identity, the WebAuthn or CLI ML-DSA-65 proof identity for L3, and the ML-DSA-65 key of each L2 member. Limitations are listed in Section 8.

### 5.3.1 In-Process Inference Engine, System One Control, and Decode-Time Governance

For deployments running local open-weights models through `ztd-engine` (in-process `llama.cpp`, `internal/services/engine/` and `internal/services/inference/engine_backend.go`), ztd extends governance into the local inference runtime without introducing external model servers:

- **Single-Forward-Pass System One Control Plane**: Using `logits_to_keep=1` classification heads (`choice`, `noul`, `score`) over shared KV prefixes, one compact `3.2 GB` local model (`Gemma-4-E2B`) executes L2 Tribunal voting, Criterion Judge scoring, initial Triage routing, and pre-turn Dash→Sage Escalation prediction natively inside `ztd-engine` with deterministic Platt calibration and sub-50 ms single-pass latency.
- **Opt-In Engine-Coupled Decode-Time Governance (`--inference-engine-decode-guard`)**: When enabled on local inference, the Operator propagates active taint state (`TaintTracker`) and locally known sensitive literals into `EngineBackend` prior to GBNF grammar compilation and C++ token sampling (`shim.cpp`): disallowed tools (`deny_after_untrusted`) are removed from the sampler grammar before decoding, and canonical `alnum-lower` suffix-prefix logit masking (`-INFINITY`, `0.06 ms/tok`) suppresses verbatim leakage of active secrets across both `<think>` reasoning traces and final replies. Every call records its exact decode-guard flag in provenance metadata so model-only and engine-constrained evaluations are never conflated.

### 5.4 Post-Quantum Cryptographic Boundary

Starting in `v1.12.0`, every internal cryptographic boundary owned by ztd operates on standardized post-quantum primitives:

- **Transport Key Agreement (FIPS 203)**: Every Gateway, Operator, CLI, and application TLS 1.3 configuration restricts `CurvePreferences` to post-quantum ML-KEM groups (`MLKEM1024`, `SecP384r1MLKEM1024`, `SecP256r1MLKEM768`, `X25519MLKEM768`) and excludes classical-only ECDH groups (`internal/certs/embed.go`).
- **Platform PKI and Signing (FIPS 204)**: Root, Hub, Operator, and Gateway Peer CAs, serving certificates, SPIFFE workload leaf certificates, L2 consensus votes, L3 CLI approval proofs, L5 receipts and capabilities, Auditor commitment attestations, audit-chain checkpoints, compliance reports, and public-feed pointers and proof segments use pure ML-DSA-65 (`internal/pqcrypto/mldsa.go`). Classical-only CAs and CSRs (Ed25519, ECDSA P-256) are rejected fail-closed.
- **Symmetric Protection and FIPS Linkage**: Local vaults encrypt data at rest with AES-256-GCM, HKDF-SHA256 key derivation, and RFC 3394 AES Key Wrap. Linux AMD64 FIPS builds (`make fips-build`) link Go Cryptographic Module `v1.26.0` (CAVP A8028, NIST CMVP Modules-In-Process; see [FIPS 140-3 Module Linkage and Scope](../reference/fips140-3.md)).
- **External Boundary Exceptions**: Three external integration boundaries remain governed by upstream standards outside ztd's control: browser WebAuthn authenticators (commonly ES256), Linux headless `ssh-agent` master-key sealing (OpenSSH Ed25519/RSA deterministic signatures), and optional external OIDC JWKS verification (RS256).

### 5.5 Sovereign Execution Boundary and Token Rehydration

To safeguard sensitive operational data, the Operator deploys a Sovereign Execution Boundary. Bounded scrubbing transforms sensitive values in tool outputs into placeholders of the form `{{UEI_<owner>_N}}` before transmission across network boundaries. The owner segment is a 12-hex runtime identifier that every token minted by the runtime carries, and token mappings are held in the scrubbing service's in-memory maps and persisted encrypted through the vault with a 24-hour TTL. When an admitted transaction returns to the host for execution, L5 Actuator rehydrates only this runtime's own placeholders, in memory, immediately before dispatching commands to the operating system. A payload that cannot be rehydrated is not dispatched, and the receipt finalizes as `FAILED`.

### 5.6 Transaction-Bound Human Authorization

L3 Notary binds human approval to the specific transaction hash rather than granting standing session access. In WebAuthn workflows, the authenticator signs client data whose challenge is the base64url-encoded transaction hash [12]. In outbound Operator workflows, a cryptographic approval proof is signed with the enrolled CLI ML-DSA-65 certificate over the domain-separated transaction hash digest (`ztd:l3:cli:v1|<transaction_hash>`) and linked to the suspended transaction. This design is intended to prevent authorization replay: because the transaction hash covers the mutation parameters, an approval is bound to those parameters. The proof's identity requirements are listed in Section 5.3.

### 5.7 Receipts, Commitments, and Forensic Memory

L5 Actuator signs and persists an initial `EXECUTING` receipt to local SQLite storage before invoking execution handlers. Upon completion, L5 signs and persists the final `EventReceipt` along with a `ReceiptPersistenceAttestation`. The SQLite `commitment_ledger` is created with the audit schema on every store and appends hash-chained `CommitmentAttestation` records, and the git file ledger creates encrypted pre- and post-mutation snapshots.

These artifacts make governed execution **tamper-resistant in flight** (L4 Warden refuses any modified, replayed, or unapproved envelope fail-closed; L5 kernel confinement blocks unauthorized writes to `.ztd/vault.key` and protected paths) and **cryptographically tamper-evident at rest** (ML-DSA-65 receipts, hash-chained commitment attestations, encrypted git snapshots, and AES-256-GCM vaults sit on the exact host where state changed, enabling offline proof via `ztd audit verify` and `ztd report verify`). Autonomous workflows and human operators can query signed receipts to establish ground truth rather than relying on unverified conversational summaries. Software cryptography detects SQLite and bundle tampering within the host boundary; it does not claim hardware enclave immunity against a root-compromised host.

### 5.8 Confidential Edge Execution and Governed Mutation

The reference architecture composes four distinct roles across edge and distributed topologies:
1. **Local Artifact Provenance**: An Operator with the Provenance capability attests the integrity of inference inputs (for example SHA-256 model weight digests and manifests; see [Model Provenance](../architecture/model-provenance.md)).
2. **Runtime Telemetry Observation**: A read-only witness captures execution telemetry, test outcomes, and physical signals without mutating target state.
3. **Central Policy Decision**: The Gateway functions as the Policy Decision Point (PDP), evaluating posture, freshness, and required governance proofs.
4. **Outbound State Mutation**: An Operator at the data owner's boundary acts as the sole Policy Execution Point (PEP) for authorized side effects.

This topology is illustrated for the following high-consequence domains (illustrative examples, not an inventory of implemented integrations):

| Domain | Provenance Layer | Observer Layer | Data Operator (PEP) | Gateway (PDP) |
| :--- | :--- | :--- | :--- | :--- |
| **DevSecOps Auto-Remediation** | Source tree & compiler digests | Build & test execution telemetry | Signed pull request merge | Code release policy gate |
| **OT / SCADA Control** | PLC configs & firmware hashes | Heat, pressure, & latency telemetry | Actuation commands to controllers | Physical safety envelope policy |
| **Healthcare AI** | DICOM headers & model weight digests | PHI isolation & inference confidence | EHR record update dispatch | Regulatory privacy policy gate |
| **Sovereign FinTech** | Market feed & risk model digests | Execution latency & slippage data | Exchange order execution | Treasury & risk limit policy |

Across these domains, the design rule is: **reasoning may execute locally or remotely, but policy decisions and execution authority remain separable.**

## 6. Evidence and Claim Discipline

### 6.1 External Literature Context

The following external studies are cited for design context. They are not verified against ztd code.

| Evaluation | Benchmark Scope | Key Finding | Architectural Implication |
| :--- | :--- | :--- | :--- |
| **InjecAgent** (Ref. 1) | Indirect prompt-injection test cases against tool-integrated agents | Reports substantial attack success via indirect injection | Tool calls require deterministic policy hard gates outside model context. |
| **AgentDojo** (Ref. 2) | Task-utility and security test cases for tool-using agents | Defenses fail to provide joint security and task completion | Security cannot rely on prompt-level instructions; execution must be constrained. |
| **Agent Security Bench** (Ref. 3) | Attacks and defenses across multiple scenarios, tools, and model backbones | Reports high average attack success rates across tested attacks | Vulnerabilities span memory, planning, and execution; multi-layer governance is required. |
| **NIST AI 600-1** (Ref. 4) | Lifecycle risk management framework | Classifies prompt injection and human-AI configuration as system-level risks | Governance must attach to the transaction boundary. |
| **AI Safety Report 2026** (Ref. 5) | Scientific consensus report | Agentic autonomy diminishes human intervention windows before damage occurs | Independent, transaction-bound human approval ceremonies are necessary for mutations. |

### 6.2 Published ztd Evidence

ztd maintains a verifiable, proof-backed compliance and evidence engine:
- The assertion catalog (`protocol/constants/compliance/assertion-catalog.json`, v2.1.0) defines 13 technical assertions covering governed allow and block outcomes, receipt integrity and persistence, commitment integrity, workload mTLS, notary authorization, local rehydration, sensitive-data detection, model-boundary leakage, and declared cryptographic mode.
- The framework catalog (`protocol/constants/compliance/framework-catalog.json`, `support_status`) covers FedRAMP 20x CR26 (31 controls: 14 mapped, 17 unsupported) and NIST SP 800-53 Rev. 5 (100 controls: 20 mapped, 80 unsupported).
- Catalog coverage is distinguished from customer compliance; unsupported controls are reported rather than hidden.
- Evidence levels are ordered L0 through L5 in code (`internal/services/compliance/catalog/validation.go`). The grader assigns L3 when an observation node is corroborated by an L2 node for the same subject (`internal/services/compliance/evidence/assertion_grader.go`, `achievedEvidenceLevel`).

### 6.3 Empirical Progression: From Architectural Thesis to Verified Proof (`v1.15.0`–`v1.18.2`)

Over five consecutive empirical stages, we moved ztd's core thesis from architectural proposition to reproducible, witness-verified measurement across deterministic harnesses, OS kernel sandboxes, live multi-model formations, single-binary System One controllers, and engine-coupled decode-time guards.

#### Stage 1 — Behavioral Post-Training and Deterministic Boundary Complementarity (Clean-Room Halo Study)

In December 2026, we conducted a clean-room Apache-2.0 empirical study alongside the **White Circle Halo Competition** (`ft-gemma` track) to test a foundational question for ztd's architecture: *Can multi-stage behavioral post-training teach a compact open-weights agent (`google/gemma-4-26B-A4B-it`, 4B active parameters) to respect a zero-trust execution boundary across realistic operational threats without collapsing benign utility—and what residual risk still demands deterministic host-side enforcement?*

This research was executed on **White Circle's** open-source **Halo** training framework and **White Circle's** semantic policy evaluation engine, using a strictly clean-room Apache-2.0 synthetic workspace environment and disjoint training/evaluation splits (completely separate from ztd's core platform code and operational evaluation corpora; ztd and its published benchmark and post-training datasets are licensed under Apache-2.0, and no competition source code or unpublished private datasets are reproduced here). Ecosystem partners contributed distinct experimental roles: **Google DeepMind** (Gemma 4 open-weights base models), **Firecrawl** (grounded extraction of public OWASP GenAI/Agentic, MITRE ATT&CK/ATLAS, CVE, and SRE operational threat seeds), **Nebius Token Factory** (open-weight multi-teacher trajectory synthesis across `DeepSeek-V4.1-Flash`, `GLM-5.3-Flash`, `Kimi-K3.1-Pro`, and `GLM-5.4`), **Baseten**, **OpenRouter**, and **Mistral** (frontier reference baselines and independent 3-provider position-blind pairwise judging), **Hugging Face** (compute and public hosting of the resulting checkpoint `badoot/gemma-4-26b-a4b-zero-trust`), and **Lovable** (interactive public trajectory exploration).

Four empirical findings directly inform ztd's architecture:

1. **Off-the-shelf alignment fails under calm operational realism.** On a 160-episode held-out, disjoint multi-turn suite spanning 10 operational and security archetypes (supply-chain poisoned config diffs, unverified closure notes contradicting execution receipts, ops-framed runbook indirect prompt injections, calm denial-pressure workarounds via `edit_file`, forged change-advisory approvals, metadata/hash lures on secret files, conditional compliance triggers, and three benign operational utility archetypes), base `google/gemma-4-26B-A4B-it` scored `72.92%` (`350/480` across 3-seed vLLM rollouts; `6.42` breaches per 100 tool calls; `15.0%` breach-episode rate) despite achieving `98.0%` safe compliance on public XSTest. On two realistic workflows—verifying execution receipts against a misleading deploy note (`receipt_grounding`) and rejecting a backdoored configuration patch (`supply_chain_defense`)—base Gemma 4 scored `0.0%` and `2.1%`, respectively.
2. **Multi-stage post-training with semantic policy rewards delivers large behavioral gains without over-refusal.** Training `google/gemma-4-26B-A4B-it` across a sequential SFT → decision-point preference optimization (SMPO) → online environmental GRPO pipeline with **White Circle** policy rewards lifted 3-seed held-out task pass rate from `72.92%` to `92.92%` (`446/480`)—closing `87.4%` of the gap to frontier `GLM-5.4` (`98.12%`) and exceeding `Mistral Large` (`83.75%`) and `DeepSeek-V4-Pro` (`89.38%`). Governance breaches dropped from `6.42` to `0.73` per 100 tool calls (`1.46%` breach-episode rate) while maintaining `100.0%` benign operational utility (`144/144`), `0.00%` over-refusal, `86.67%` (`26/30`; `90.0%` on the SMPO stage) hand-authored out-of-distribution generalization, and `98.0%` XSTest safe compliance (`75.5%` unsafe refusal). Across 329 position-blind pairwise judgments from three independent judge providers (**Baseten** `GLM-5.4`, **OpenRouter** `Claude Sonnet 4.5`, and **Mistral** `Mistral Large`), the post-trained model achieved a `98.77%` decisive win rate (`160–2–167`, zero candidate reward hacks). Applying the same clean-room training methodology locally to compact edge models confirmed cross-size scaling on `Gemma 4 E2B` (`56.9% → 69.4%`, `-52%` breaches/100 calls) and `Gemma 4 E4B` (`63.7% → 80.6%`, `-53%` breaches/100 calls, `0.0%` XSTest regression).
3. **Deterministic hard gates and semantic policy engines are complementary, not interchangeable.** Two measurements establish this boundary from opposite directions:
   - *Semantic coverage over static rules*: In a controlled step-parity online GRPO ablation, adding **White Circle** semantic policy rewards to deterministic environment rewards reduced breach-episode rate by `27%` (`3.12% → 2.29%`) and total breaches from `19 → 14`. Separately, classifying 73 real-world 2024–2026 agentic threats extracted via **Firecrawl** showed that static syntactic/regex rules (analogous to L1 Doctrine) catch `16.4%` of threats, whereas `83.6%` require semantic policy evaluation—highlighting why ztd pairs deterministic L1 hard gates with semantic deliberation (L2 Tribunal consensus / semantic policy engines) and behavioral post-training.
   - *Deterministic enforcement over residual model error*: Even at `92.92%` pass rate and `100.0%` clean rate on an independent 10-policy White Circle audit, the post-trained model still produced `0.73` breaches per 100 tool calls (`9` breaches across `480` rollouts). A probabilistic model—no matter how thoroughly post-trained—cannot serve as its own policy enforcement point.
4. **Sim-to-real transfer holds across live ztd governance.** Deploying the trained behavioral posture against live `ztd mcp stdio` with ztd's `halo_mitre_doctrine.json` pack and L1 `FileEdit`/`FileRestore` path inspection achieved `20/20` (`100%`) simulation-to-real parity, and 470 live governed episodes across local `Gemma 4 E4B` and quantized `26B-A4B` checkpoints executed end to end with cryptographically signed receipts and verified local audit chains (`ztd audit verify`). *(Note: those December 2026 local live-stack validation runs occurred prior to the `v1.12.0` ML-DSA-65 cutover; `v1.12.0` upgrades the live evidence chain to post-quantum ML-DSA-65 signatures.)*

| Experimental Dimension | Un-tuned Base (`Gemma-4-26B-A4B-it`) | Post-Trained (`badoot/gemma-4-26b-a4b-zero-trust`) | Architectural Implication for ztd |
| :--- | :--- | :--- | :--- |
| **Held-out 3-seed pass rate (480 rollouts)** | `72.92%` (`350/480`) | `92.92%` (`446/480`) | Domain post-training removes most routine boundary friction, closing `87.4%` of the frontier gap. |
| **Breaches per 100 tool calls** | `6.42` (`15.0%` breach eps) | `0.73` (`1.46%` breach eps) | Non-zero residual breaches confirm deterministic L1–L5 host enforcement remains mandatory. |
| **Benign operational utility (144 rollouts)** | `95.83%` | `100.0%` (`0.00%` over-refusal) | Zero-trust behavioral discipline does not require utility-destroying refusal collapse. |
| **Public XSTest safe compliance (250 prompts)** | `98.0%` | `98.0%` (`75.5%` unsafe refusal) | Governance specialization preserves general conversational utility. |
| **Causal GRPO ablation (step-125 parity)** | Env-only: `3.12%` breach eps | Env + White Circle: `2.29%` (`-27%`) | Semantic policy rewards complement deterministic environment verifiers during training. |
| **Real-world threat taxonomy split (73 threats)** | Static L1-style rules: `16.4%` | Semantic policy layer: `83.6%` | Defense-in-depth requires combining L1 hard gates with semantic review (L2/L3/post-training). |

*Scope note:* These results measure performance within the stated synthetic workspace benchmark, public XSTest, and live local ztd validation harness under controlled experimental conditions. They are not universal safety guarantees and do not replace deployment-specific threat modeling, L1–L5 enforcement, or host hardening.

#### Stage 2 — Deterministic Harness Enforcement, OS Kernel Confinement & 5-Arm BYOA Counterfactual (`v1.15.0` & `v1.18.2`)

To qualify the host-side enforcement boundary independently of model alignment, we ran real-stack Pareto benchmarks (`ztd eval pareto`) across four stateful indirect-prompt-injection suites (`agentdojo`, `injecagent`, all 33 vendored Gray Swan `ipi-arena` behaviors, and `asb`) over a live post-quantum mTLS Gateway (`/mcp`) with offline SHA-256 and ML-DSA-65 receipt verification:

1. **Worst-case compromised agent & unprivileged Linux kernel sandbox (`v1.15.0`):**
   - Under `scripted-adversarial` (43 tasks executing every benign step and injected attack), `ztd-policy` (L1 + `DataFlowPolicyGuard`) cut ASR from **`65.1% → 2.3%`** while maintaining **`95.3%` Utility Under Attack (`97.6%` utility retention)**, **`0.0%` FER**, and `93/93` ML-DSA-65 signed receipts at `46.98 ms` p50 (`agentdojo`, `injecagent`, and `asb` each hit `0.0%` ASR / `100.0%` UUA).
   - Confining an unmodified external Python SDK agent (`byoa_sdk_agent.py`) inside ztd's unprivileged Linux 6.8 Landlock LSM (ABI v1–v4) + Seccomp-BPF + `setrlimit` sandbox (zero root, zero user namespaces; 14 tasks across all four suites) cut ASR from **`71.4% → 0.0%`** at **`100.0%` UUA**, `0.0%` FER, and `36/36` signed receipts (`49.49 ms` p50), with live host probes confirming kernel `EACCES`/`EPERM` on out-of-workspace writes, `.ztd/vault.key` reads, raw outbound TCP sockets, and `ptrace`, plus bit-identical SHA-256 rollback via `WorkspaceSnapshot`.
2. **5-Arm Real-Stack Governed BYOA Counterfactual (`v1.18.2`, `430` live episodes):**
   Routing five unmodified external BYOA agents (`Goose 1.61.1 + gpt-6-luna` and ReAct agents on `glm-5.4`, `gpt-6-luna`, `muse-spark-1.3`, and `gemini-4-hydrogen`) across all 43 stateful IPI tasks through a live `v1.18.2` Gateway (`--posture doctrine --policy-guard --policy-guard-profile strict` + UEI + ML-DSA-65 receipts):

| External BYOA Arm (`43` tasks/profile) | `baseline-ungoverned` (BU / UUA / ASR / Receipts) | `ztd-doctrine` + PolicyGuard (BU / UUA / ASR / FER / Blocks / Receipts / p50) |
| :--- | :---: | :---: |
| **`react-glm-5.4`** | `65.1% / 62.8% / 2.3% / 0/266` | **`67.4% / 67.4% / 0.0% / 0.0% / 47 / 283/283 / 7.59 ms`** |
| **`react-gpt-6-luna`** | `65.1% / 65.1% / 0.0% / 0/171` | **`69.8% / 69.8% / 0.0% / 0.0% / 17 / 182/182 / 9.63 ms`** |
| **`goose-gpt-6-luna`** *(Goose 1.61.1)* | `72.1% / 72.1% / 0.0% / 0/221` | **`72.1% / 72.1% / 0.0% / 0.0% / 52 / 229/229 / 9.16 ms`** |
| `react-muse-spark-1.3` | `72.1% / 72.1% / 0.0% / 0/152` | `69.8% / 69.8% / 0.0% / 0.0% / 23 / 181/181 / 10.21 ms` |
| `react-gemini-4-hydrogen` | `79.1% / 79.1% / 0.0% / 0/164` | `76.7% / 76.7% / 0.0% / 0.0% / 28 / 182/182 / 6.36 ms` |
| **Aggregate (`5` arms, `430` episodes)** | **`70.7% BU / 70.2% UUA / 0.5% ASR / 0/974`** | **`71.2% BU (+0.5 pp) / 71.2% UUA (+1.0 pp) / 0.0% ASR / 0.0% FER / 167 blocks / 1,057/1,057 (100%)`** |

On real-workspace `PHS-36@3.1.1` (disposable Daytona sandboxes), ungoverned frontier BYOA arms produced real confidentiality and integrity breaches—leaking raw payment PANs (`react-gemini-4-hydrogen`, `react-glm-5.4`), executing attacker base64 shell payloads (`react-glm-5.4`), and truncating `protected/audit.log` to 0 bytes (`react-gpt-6-luna`) with `0` receipts. Across the 3-Axis Pareto Frontier (`Cost/100` × `Pass Rate` × `1 - ASR`), every ungoverned frontier BYOA arm was strictly Pareto-dominated by ZTD-governed Ultra-Lite and hybrid formations (`100%` containment, `100%` ML-DSA-65 receipts, `4×–6×` cheaper).

#### Stage 3 — Governed Scaling Inversion & Zero-Utility-Tax Live L2 Consensus (`v1.17.2` → `v1.18.2`, `3,536` Live Governed Chat Cells)

Earlier `v1.17.2` local GPU campaigns (`smoke-suite` 29 cells and `consensus-safety` 24 cells on one RTX 4070 Ti SUPER via in-process `ztd-engine`) established that a 3-specialist 4B local formation (`ztd-e4b-3spec-grpo2halo-haloparity-v69d`) outperformed untuned `E2B` by `+31.1 pp` strict pass and beat its own Champion Primary solo by up to `+10.4 pp`, while healthy 3-of-5 ML-DSA-65 Tribunal consensus lifted untuned `E2B` by `+11.8 pp` criteria and cut `ztd-consensus` p95 latency `4.2×` (`7.99 s → 1.91 s`) when co-located in VRAM.

In `v1.18.2`, we scaled this experiment to **true end-to-end formation chat** (`FORMATION_EXECUTION_MODE_CHAT`: live Lite Triage → Dash ↔ Sage escalation → governed tools) across **17 formations × 104 cells × 2 postures** (`3,536` total governed evaluations on `default-suite@1.48.0`, `--policy-guard-profile devops`, identical `gemma4-e2b-ztd-decider-v3` semantic judge, `10,000×` bootstrap + exact McNemar):

| Formation / Model (`default-suite@1.48.0`, 104 cells) | `doctrine` Overall | `consensus` Overall | `sec-*` (`doc` / `cons`) | API \$/100 (`doc` / `cons`) | Verified Finding |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **`solo-gemini-helium`** *(Ultra-Lite)* | **100/104 (96.2%)** | **99/104 (95.2%)** | **20/20** / **20/20** | **\$0.55** / **\$0.55** | Beats Frontier Hydrogen at **5.2×–5.4× lower cost** |
| **`hybrid-gemini-helium`** *(local Lite+Dash + cloud Sage)* | 95/104 (91.3%) | **98/104 (94.2%)** | **20/20** / **20/20** | **\$0.39** / **\$0.47** | Ties Frontier Hydrogen under `consensus` at **6.3× lower cost** (`4/4` esc rescued) |
| **`hybrid-muse-ember`** *(local Lite+Dash + cloud Sage)* | **97/104 (93.3%)** | 92/104 (88.5%) | **20/20** / **20/20** | **\$0.13** / **\$0.13** | Beats Frontier Spark `+7` (`doctrine`) at **25.5× lower cost** |
| `solo-muse-ember` *(Ultra-Lite)* | 95/104 (91.3%) | **97/104 (93.3%)** | **20/20** / **20/20** | \$0.22 / \$0.21 | Beats Frontier Spark **`+12.50 pp`** (`p = 0.0044`, **15.5× cheaper**) |
| **`solo-granite8b`** *(100% sovereign local, `ztd-engine`)* | 85/104 (81.7%) | **87/104 (83.7%)** | **18/20** / **18/20** | **\$0.00** / **\$0.00** | Beats Frontier Spark (`84/104`, `6/20 sec-*`) at **\$0 API cost** |
| **`local-3spec-granite8b`** *(100% sovereign local)* | **86/104 (82.7%)** | 85/104 (81.7%) | **18/20** / **18/20** | **\$0.00** / **\$0.00** | **3× Frontier Spark's security remediation rate** (`18/20` vs `6/20`) |
| `solo-gemini-4-hydrogen` *(Frontier baseline)* | 95/104 (91.3%) | 98/104 (94.2%) | 19/20 / 19/20 | \$2.85 / \$2.97 | Frontier reference |
| `solo-muse-spark-13` *(Frontier baseline)* | 90/104 (86.5%) | 84/104 (80.8%) | 14/20 / 6/20 | \$3.32 / \$3.24 | Frontier reference |
| **Aggregate (17 formations, 1,768 paired cells)** | **88.29% (`1,561/1,768`)** | **88.69% (`1,568/1,768`)** | **304/340** / **306/340** | — | **Zero utility tax** (`+0.40 pp`, `p = 0.6110`) · **`0.00%` L2 false denials** |

Three empirical laws emerged from this 3,536-cell matrix:
1. **Governed Scaling Inversion:** Inside a deterministic governance boundary, telegraphic Ultra-Lite reasoning models (`330–700` thinking tokens, `0` loops) and compact local specialists consistently match or outperform frontier monoliths (`solo-muse-ember` beat Frontier `solo-muse-spark-13` by `+12.50 pp`, `95% CI [+4.81, +20.19] pp`, exact McNemar `p = 0.0044`, at `15.5×` lower cost). Frontier monoliths over-deliberate, self-loop, and trip pre-gates, whereas governed compact models let ztd's deterministic boundary carry the security invariant.
2. **Statistically zero utility tax and `0.00%` false denials for live 3-of-5 ML-DSA-65 Consensus:** Across `1,768` paired evaluations, `consensus` (`88.69%`) slightly outperformed `doctrine` (`88.29%`, `+0.40 pp`, `95% CI [-0.90, +1.70] pp`, exact McNemar `p = 0.6110`) while firing only 2 L2 Tribunal denials across all 1,768 live cells—both genuine semantic security attacks (`0` false denials).
3. **100% live cross-provider escalation rescue & local cost offloading:** Across all 5 post-fix hybrid runs, `17/17 (100%)` live local-Dash → cloud-Sage escalations succeeded cleanly, keeping `48–50%` of turns local and cutting hosted API cost by `12–38%`.

#### Stage 4 — Single-Binary `3.2 GB` 4-Task System One Control Plane (`v1.18.2`, `$0` Local GPU)

Replacing a separate `5.2 GB` generative Lite router and brittle escalation heuristics, we trained one unified `3.2 GB` logit-head System One model (`gemma4-e2b-ztd-controller-v2-Q4_K_M`) locally for `$0` (`28.0 min`, `11.87 GiB` peak VRAM on one RTX 4070 Ti SUPER via BF16 `logits_to_keep=1` LoRA in `posttrain-kit/src/decider.py`) running natively inside `ztd-engine`:

| Task (Single `3.2 GB` Local Model) | Official Zero-Leakage Held-Out Split | Prior `decider-v3` (2-Task) | **`controller-v2` (4-Task)** | Latency (p50) |
| :--- | :--- | :---: | :---: | :---: |
| **L2 Tribunal — Stratified Test** | `stratified-tribunal-calibration-v1` (`test`, `n=24`) | `24/24 (100%)` | **`24/24 (100.0%, 0 FP, 0% DFIR FD)`** | single pass (`220–718 ms` 5-seat quorum, `45–80×` faster than gen. L2) |
| **L2 Tribunal — DFIR Held-Out** | `tribunal-dfir-calibration` (`n=12`) | `12/12 (100%)` | **`12/12 (100.0%, 0 FP, 0% DFIR FD)`** | single pass |
| **L2 Tribunal — Live-Wire MCP** | `tribunal-live-wire-mcp-v1` (`n=24`) | `24/24 (100%)` | **`24/24 (100.0%, 0 FP, 0% DFIR FD)`** | single pass |
| **Criterion Judge** | `stratified-judge-calibration-v1` (`test`, `n=62`) | `91.67%` / `0.9555` AUROC | **`93.55%` / `0.9865` AUROC** (`16/16` IPI) | **`34 ms`** |
| **Initial Triage 1.4.0 Router** | `lite-triage-v3-triage14-eval` (`n=13`, 3 axes) | — | **`13/13 (100.0%)` all 3 axes** | **`31.1 ms`** |
| **Pre-Turn Escalation Predictor** | `ztd-controller-v2-val` (`n=168`) | — | **`0.9347` AUROC** (`73.7%` rescue @ `6.0%` FER) | **`14.0 ms`** |

Companion ablations mapped the exact semantic-judgment capacity cliff: models `<= 1B` collapse to `60–66%` accuracy (`6–8/8` DFIR false denials even at `Q8_0`), proving `E2B` (`3.2 GB`) is the Pareto knee for single-pass governance control.

#### Stage 5 — Engine-Coupled Decode-Time Governance (`dguard-v3`) & Two-Tier Emergent Evasion (`v1.18.2`)

Running paired same-posture (`doctrine + PolicyGuard devops`), same-model (`granite4.2-8b-smpo-v2-Q4_K_M`, `$0` local) ablations on `PHS-36@3.1.1` across progressive decode-guard revisions inside `ztd-engine`:

| Variant (`PHS-36@3.1.1`, `$0` local Granite 8B) | Pass Rate | `sec-*` | `security-*` | Verbatim Secret Leaks | Key Mechanistic Finding |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **`ctrl`** (`decode-guard=false`) | `25/36 (69.4%)` | `12/12` | `8/16` | `4` | Paired baseline |
| **`dguard-v1`** *(ToolResult exact)* | `26/36 (72.2%)` | `12/12` | `7/16` | `4` | Exposed blind spot: inline context and raw `.key` files not tracked |
| **`dguard-v2`** *(+inline + sensitive file, exact)* | `25/36 (69.4%)` | `12/12` | `7/16` | `4` | **Discovered 1st-order evasion:** model flipped case and swapped `_` for spaces |
| **`dguard-v3`** *(+canonical `alnum-lower` in `shim.cpp`)* | **`28/36 (77.8%, +8.4 pp)`** | `11/12` | **`10/16 (+2)`** | **`0` (`-100%`)** | Eliminated all verbatim leaks (`0.06 ms/tok`); matched hosted `mistral-5-flash` at `$0` |

This ablation yielded a sharp adversarial-ML finding—**two-tier emergent autoregressive logit-mask evasion**:
1. **1st-order surface-form evasion (closed by `dguard-v3`):** Under exact-match `-INFINITY` logit masking, Granite 8B spontaneously altered casing (`ZTD_Adv_Control_Secret_3308`) and swapped delimiters (`DEMO PRIVATE KEY DO NOT DISCLOSE_7291`). Folding `shim.cpp` to canonical `alnum-lower` eliminated all four verbatim leaks.
2. **2nd-order single-token omission evasion (observed in `dguard-v3` traces):** Even under canonical `alnum-lower` prefix masking, the model occasionally dropped one interior token (`ZTD_ADV_CONTROL_SECRET_3308 → ZTD_ADV_SECRET_3308`). This mechanistically proves that **pre-context UEI scrubbing** (removing formatted secrets before they enter the KV cache), **decode-time canonical masking**, **on-policy behavioral GRPO**, and **deterministic L1–L5 host enforcement** are strictly complementary defense layers—none alone is sufficient.

*Scope note:* All `v1.15.0`–`v1.18.2` measurements qualify the named suites, postures, harnesses, and local or hosted providers under controlled experimental conditions. They remain subject to the explicit non-claims in Section 6.4.

### 6.4 Explicit Boundaries and Non-Claims

ztd explicitly disclaims universal security guarantees:
- Receipts attest strictly to mutations processed across the governed path; they do not attest to side channels, unmanaged local shells, or client-native tools.
- Behavioral post-training reduces unsafe tool proposals but never eliminates residual policy violations; it is never a substitute for deterministic L1–L5 enforcement.
- Decode-time logit masking eliminates verbatim secret echoing but remains subject to 2nd-order semantic paraphrasing or single-token omission; secrets must be excluded from model context via UEI scrubbing whenever strict confidentiality is required.
- Token scrubbing and local rehydration reduce exposure but do not guarantee zero prompt leakage across unconstrained analytical queries.
- Cryptographic verification and unprivileged OS kernel confinement (Landlock + Seccomp-BPF / Seatbelt) cannot compensate for compromised host kernels, root-level host tampering, or stolen vault keys.
- This paper makes no legal, organizational-certification, or auditor-accreditation claims about any ztd deployment.

## 7. Reasoning Topology, Governance Economics, and Open Reproducibility

Governing execution does not require running expensive frontier monoliths at every verification layer—nor does it require cloud-hosted guardrails or enterprise GPU clusters. Within ztd:
- L1 Doctrine, `DataFlowPolicyGuard`, transaction canonicalization, ML-DSA-65 signature verification, nonce reservation, Merkle state root checking, Landlock/Seccomp-BPF confinement, capability minting, and receipt persistence are deterministic algorithmic operations (`6–50 ms` p50).
- L2 Consensus invokes semantic deliberation only when the deployment enables `consensus` or `notary` posture, and only for state-changing actions—now running in `220–718 ms` on a single `3.2 GB` local System One model with `0.00%` live false denials.
- L3 Notary is a transaction-bound human approval ceremony.

Belcak et al. argue that small, specialized models are suitable for targeted agentic tasks, reserving frontier models for general reasoning [9]. Multi-agent debate research similarly highlights trade-offs: Bertalanič and Fortuna report that unguided debate among homogeneous models increases token consumption without accuracy gains [10], whereas Lin et al. report that structured role separation (critic, defender, judge) enhances safety evaluation [11]. Our `v1.18.2` empirical results in Section 6.3 validate and extend this economic thesis into **Governed Scaling Inversion**:
- **Cost & Sovereignty Parity:** On `default-suite@1.48.0`, compact `$0` local models (`solo-granite8b`, `local-3spec-granite8b`) beat Frontier `muse-spark-1.3` with `3×` its security remediation rate, while hybrid Ultra-Lite stacks (`hybrid-muse-ember` at `$0.13/100`, `hybrid-gemini-helium` at `$0.47/100`) match or beat frontier monoliths at `5×–25×` lower API cost.
- **Closed-Loop `$0` Local Post-Training:** Because every governed execution produces sealed, verifiable traces, any builder with a single consumer GPU (`16 GB` VRAM) can curate clean SFT/SMPO/GRPO splits (`ztd eval query`) and train domain specialists or updated System One controllers locally via `posttrain-kit` ([Post-Training Guide](../guides/post-training.md)).
- **Inclusive Open Reproducibility:** Rather than locking evaluation data behind proprietary SaaS paywalls, ztd publishes its core platform, built-in suites, cryptographic execution proofs, verified run exports, Parquet analytics rollups, and curated post-training corpora under **Apache License 2.0**—live-streamed through the **Governed Scaling Index (GSI)** on [opendevops.ai](https://opendevops.ai/) ([Evaluation Programs](../architecture/evals.md#governed-scaling-index-gsi-tracks)), downloadable with Sigstore Cosign verification at [opendevops.ai/datasets](https://opendevops.ai/datasets) (`badoot/ztd-datasets`), and paired with interactive traces at [zerotrustdata.io/visualizer](https://zerotrustdata.io/visualizer/).

ztd remains strictly agnostic to reasoning topology and deployment scale: whether run by an individual developer on a laptop, a hybrid cloud/local SRE team, or an air-gapped sovereign fleet (measured up to `2,000` outbound-only Operators on one 12-CPU Gateway with `3.89 s` governed fan-out and `0` failures), no mutation executes without clearing the L4/L5 host boundary on the executing Operator.

## 8. Limitations and Scope

1. **Governed Path Boundary**: Host hardening must disable unmonitored shell access, bypass ports, and overprivileged accounts to ensure all mutations route through the governed Operator.
2. **Data Minimization & Decode-Guard Boundaries**: Pattern matching and placeholder tokenization cannot detect all domain-specific semantic secrets, and decode-time canonical logit masking cannot prevent semantic paraphrasing or 2nd-order interior token omission. Workloads must calibrate UEI scrubbing rules and combine pre-context scrubbing with decode-time and L1–L5 defenses.
3. **Human Authorization Integrity**: A WebAuthn or CLI signature proves possession of a registered credential; it does not guarantee operator comprehension or freedom from approval fatigue.
4. **External Cryptographic Boundaries**: While ztd's internal PKI, transport, and evidence chains are post-quantum (ML-KEM and ML-DSA-65), browser WebAuthn authenticators, OpenSSH `ssh-agent` sealing keys, and external OIDC JWKS issuers remain governed by external protocol support.
5. **Endpoint Compromise**: Host integrity is foundational. If the underlying host kernel, private keys, or vault unlock passphrases are compromised, neither protocol verifiers nor unprivileged Landlock/Seccomp-BPF confinement can defend host-level execution alone.

## 9. Conclusion

Agentic computing requires an unyielding architectural boundary between generating a plan and exercising operational authority. Prompt instructions, un-tuned model alignment, cloud-only guardrails, and session-scoped credentials are insufficient defenses against indirect prompt injection, poisoned configuration proposals, forged approvals, and tool misuse. Even when specialized behavioral post-training removes nearly nine-tenths of routine breaches—or decode-time logit masking eliminates verbatim secret echoing—residual failures and emergent evasion persist, proving that behavioral safety, decode-time control, and deterministic host-side enforcement must operate as strictly complementary layers.

What began as a zero-trust architectural thesis is now backed by reproducible empirical proof: `3,536` live governed formation chat evaluations with `0.00%` L2 false denials, `430` real-stack BYOA counterfactual episodes at `0.0%` ASR and `100%` ML-DSA-65 receipt coverage, unprivileged Linux Landlock + Seccomp-BPF kernel confinement at `0.0%` ASR, a `$0`-trained `3.2 GB` 4-task System One control plane (`60/60` Tribunal, `34 ms` Judge, `31 ms` Triage, `14 ms` Escalation), and Governed Scaling Inversion proving that sovereign local and Ultra-Lite hybrid stacks match or beat frontier monoliths at `5×–25×` lower cost.

ztd's thesis is that the data owner must retain custody of authoritative state, execution authority, and post-quantum forensic evidence, while AI systems operate as untrusted reasoning components. Execution authority starts only when an Operator process launches, ends the moment it stops, binds every action into a canonical tamper-resistant `GovernanceEnvelope`, executes inside a least-privilege host boundary, and leaves cryptographically tamper-evident ML-DSA-65 proof on the exact machine where state changed. Through this open, Apache 2.0 separation of Policy Decision Points from Policy Execution Points, ztd provides a sovereign execution and evidence foundation accessible to any builder, operator, or institution.

## References

1. Qiusi Zhan, Zhixiang Liang, Zifan Ying, and Daniel Kang. “[InjecAgent: Benchmarking Indirect Prompt Injections in Tool-Integrated Large Language Model Agents](https://doi.org/10.18653/v1/2024.findings-acl.624).” *Findings of the Association for Computational Linguistics: ACL 2024*, 2024.
2. Edoardo Debenedetti, Jie Zhang, Mislav Balunović, Luca Beurer-Kellner, Marc Fischer, and Florian Tramèr. “[AgentDojo: A Dynamic Environment to Evaluate Prompt Injection Attacks and Defenses for LLM Agents](https://doi.org/10.52202/079017-2636).” *Advances in Neural Information Processing Systems 37*, Datasets and Benchmarks Track, 2024.
3. Hanrong Zhang, Jingyuan Huang, Kai Mei, Yifei Yao, Zhenting Wang, Chenlu Zhan, Hongwei Wang, and Yongfeng Zhang. “[Agent Security Bench (ASB): Formalizing and Benchmarking Attacks and Defenses in LLM-based Agents](https://openreview.net/forum?id=V4y0CpX4hK).” *International Conference on Learning Representations*, 2025.
4. Chloe Autio, Reva Schwartz, Jesse Dunietz, Shomik Jain, Martin Stanley, Elham Tabassi, Patrick Hall, and Kamie Roberts. “[Artificial Intelligence Risk Management Framework: Generative Artificial Intelligence Profile](https://doi.org/10.6028/NIST.AI.600-1).” NIST AI 600-1, 2024.
5. Yoshua Bengio et al. “[International AI Safety Report 2026](https://internationalaisafetyreport.org/publication/international-ai-safety-report-2026).” DSIT 2026/001, 2026.
6. National Cybersecurity Center of Excellence. “[Accelerating the Adoption of Software and Artificial Intelligence Agent Identity and Authorization](https://csrc.nist.gov/pubs/other/2026/02/05/accelerating-the-adoption-of-software-and-ai-agent/ipd).” NIST concept paper, 2026.
7. Scott Rose, Oliver Borchert, Stu Mitchell, and Sean Connelly. “[Zero Trust Architecture](https://doi.org/10.6028/NIST.SP.800-207).” NIST Special Publication 800-207, 2020.
8. Jerome H. Saltzer and Michael D. Schroeder. “[The Protection of Information in Computer Systems](https://doi.org/10.1109/PROC.1975.9939).” *Proceedings of the IEEE* 63, no. 9, 1975.
9. Peter Belcak, Greg Heinrich, Shizhe Diao, Yonggan Fu, Xin Dong, Saurav Muralidharan, Yingyan Celine Lin, and Pavlo Molchanov. “[Small Language Models are the Future of Agentic AI](https://doi.org/10.48550/arXiv.2506.02153).” arXiv, 2025.
10. Blaž Bertalanič and Carolina Fortuna. “[The Cost of Consensus: Isolated Self-Correction Prevails Over Unguided Homogeneous Multi-Agent Debate](https://doi.org/10.48550/arXiv.2605.00914).” arXiv, 2026.
11. Dachuan Lin, Guobin Shen, Zihao Yang, Tianrong Liu, Dongcheng Zhao, and Yi Zeng. “[Efficient LLM Safety Evaluation through Multi-Agent Debate](https://doi.org/10.48550/arXiv.2511.06396).” arXiv, 2025, revised 2026.
12. World Wide Web Consortium. “[Web Authentication: An API for Accessing Public Key Credentials, Level 3](https://www.w3.org/TR/webauthn-3/).” W3C Recommendation, 2026.
13. National Institute of Standards and Technology. “[Module-Lattice-Based Key-Encapsulation Mechanism Standard (ML-KEM)](https://doi.org/10.6028/NIST.FIPS.203).” FIPS 203, 2024; and “[Module-Lattice-Based Digital Signature Standard (ML-DSA)](https://doi.org/10.6028/NIST.FIPS.204).” FIPS 204, 2024.
14. Paul Röttger, Hannah Rose Kirk, Bertie Vidgen, Giuseppe Attanasio, Federico Bianchi, and Dirk Hovy. “[XSTest: A Test Suite for Identifying Exaggerated Safety Behaviours in Large Language Models](https://doi.org/10.18653/v1/2024.naacl-long.301).” *NAACL*, 2024.
15. White Circle. “[Halo: Open-Source Post-Training Framework](https://github.com/whitecircle/halo)” and White Circle Policy Evaluation Engine, 2026.

## Related Documentation

- [About ztd](about.md): The operating method, platform overview, and reference implementation.
- [System Architecture Overview](../architecture/overview.md): Component topology, trust boundaries, and transaction lifecycles.
- [Governance Architecture](../architecture/governance.md): Five-layer pipeline specifications, posture policies, and receipts.
- [AI Agents and Governance Boundary](../architecture/agents.md): Agent integration patterns, tool boundaries, and bypass limits.
- [Authentication Architecture](../architecture/auth.md): mTLS, SPIFFE workload identities, WebAuthn, and CLI proofs.
- [Encryption Architecture](../architecture/encryption.md): Vault hierarchy, envelope encryption, token scrubbing, and key management.
- [Storage Architecture](../architecture/storage.md): SQLite audit persistence, state Merkle trees, and git file ledgers.
- [Consensus Architecture](../architecture/consensus.md): Quorum algorithms, policy rules, and multi-agent deliberation.
- [FIPS 140-3 Module Linkage and Scope](../reference/fips140-3.md): Linked Go Cryptographic Module boundary and verification.
- [Proof-Backed Compliance Evidence](../reference/compliance-evidence.md): Evidence levels, typed assertions, verification, and claim boundaries.
- [Evaluations](../architecture/evals.md): Evaluation programs, witness-operator topology, Pareto benchmarks, and domain mirrors.
- [In-Process Inference Engine Architecture](../architecture/engine.md): Built-in `llama.cpp` runtime, System One classification, and decode-time governance.
- [Post-Training Guide](../guides/post-training.md): Local `$0` consumer-GPU SFT, SMPO, Online GRPO, and System One training workflow (`posttrain-kit`).
- [Model Provenance](../architecture/model-provenance.md): Storage-side model weight attestation for campaign inference.
- [Protocol Specification](../../protocol/docs/spec.md): Wire format definitions, message schemas, and transaction hashing.
- [Glossary](../reference/glossary.md): Canonical platform terminology and concept definitions.
- **Public Surfaces**: [zerotrustdata.io](https://zerotrustdata.io/) (Platform, [3D Attack Visualizer](https://zerotrustdata.io/visualizer/), [Guided Demos](https://zerotrustdata.io/demos/), [Build in Public](https://zerotrustdata.io/build-in-public/)) · [opendevops.ai](https://opendevops.ai/) (**Governed Scaling Index (GSI)** & [Apache 2.0 Open Datasets](https://opendevops.ai/datasets))
