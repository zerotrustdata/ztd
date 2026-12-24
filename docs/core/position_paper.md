---
doc_id: position-paper
title: Governing Agentic Execution Without Surrendering Data Custody
audience: researchers, security architects, compliance officers, and coding agents
status: current
version: v1.17.2
last_updated: 2026-12-23
owners:
  - protocol/
  - internal/services/governance/
  - internal/services/storage/
  - internal/services/inference/
related:
  - docs/core/about.md
  - docs/architecture/overview.md
  - docs/architecture/governance.md
  - docs/architecture/agents.md
  - docs/architecture/encryption.md
  - docs/architecture/evals.md
  - docs/architecture/model-provenance.md
  - docs/reference/compliance-evidence.md
  - docs/reference/fips140-3.md
  - docs/reference/glossary.md
when_to_read: Evaluating the zero-trust governance philosophy for agentic execution, data custody architecture, transaction-bound post-quantum authorization, empirical findings on behavioral post-training versus deterministic boundary enforcement, and the economic separation between reasoning and execution.
do_not_use_for:
  - Implementation-level developer guidelines and coding invariants (docs/devs/devs.md)
  - Step-by-step operator setup or deployment runbooks (docs/guides/getting_started.md)
  - Protocol wire field catalogs (protocol/docs/spec.md)
  - FIPS 140-3 module verification procedures (docs/reference/fips140-3.md)
---

# Governing Agentic Execution Without Surrendering Data Custody

## Abstract

Autonomous artificial intelligence agents combine probabilistic reasoning with direct access to enterprise data, tools, credentials, and persistent state. This integration exposes a structural architectural vulnerability: a model prediction can trigger an irreversible infrastructure action before an independent policy authority has verified that the mutation is authentic, permitted, fresh, and attributable. Empirical evaluations of tool-augmented language models—both across external literature [1–7] and in our own multi-turn zero-trust operational benchmarks—demonstrate that indirect prompt injection, supply-chain configuration poisoning, forged operational approvals, and ungrounded receipt reporting succeed against un-tuned instruction models even when those models refuse overt attacks. While targeted post-training with semantic policy rewards can substantially reduce unsafe tool attempts without sacrificing benign operational utility, even high-performing post-trained models retain a non-zero residual breach rate, confirming that behavioral alignment is a defense-in-depth layer rather than an execution boundary.

ztd posits that an AI system may propose an action, but it must never authorize its own execution. The platform enforces a strict separation between probabilistic reasoning and execution authority, retains authoritative state and post-quantum cryptographic evidence at the data owner's boundary, encapsulates governed mutations as typed, state-bound transactions, and independently re-verifies every transaction where execution occurs. This paper articulates that zero-trust execution thesis, maps it to established least-privilege principles, formalizes the ztd reference architecture (including its end-to-end post-quantum cryptographic boundary), presents empirical findings on the complementarity between behavioral post-training and deterministic execution enforcement, and defines explicit claim boundaries and limitations.

## 1. Introduction

The defining security challenge in agentic computing is not that large language models generate occasional hallucinations. Rather, it is that modern software architectures convert probabilistic model outputs into unconstrained infrastructure side effects. An agent reads an inbound email, retrieves enterprise documentation, queries an API, modifies configuration files, executes operating-system commands, or approves financial transfers. When reasoning engines and tool execution layers share ambient credentials and mutable runtime contexts, prompt-level manipulation immediately escalates into catastrophic integrity, confidentiality, and availability failures.

This failure mode is thoroughly documented across empirical literature:
- **InjecAgent** benchmarks indirect prompt injection against tool-integrated agents and reports substantial attack success [1].
- **AgentDojo** benchmarks the task utility and security of tool-using agents under adversarial conditions and reports that defenses do not reliably provide both [2].
- **Agent Security Bench (ASB)** formalizes and benchmarks attacks and defenses against LLM-based agents across multiple scenarios, tools, and model backbones [3].

Our own empirical work reinforces these findings under calm, realistic site-reliability and DevSecOps conditions (Section 6.3). Models that achieve near-perfect refusal on overt jailbreaks still blindly apply backdoored configuration diffs, trust misleading closure notes without checking cryptographic receipts, obey ops-framed indirect prompt injections in runbooks, and accept forged change-advisory tickets when adversarial intent is embedded in routine operational artifacts.

These findings demonstrate that conversational context constitutes both data and instruction surfaces; therefore, prompt filtering and fine-tuning alone cannot serve as an authorization boundary. NIST's Generative AI Profile (NIST AI 600-1) classifies prompt injection, information disclosure, and improper human-AI configuration as holistic system risks requiring architectural controls [4]. The 2026 International AI Safety Report warns that autonomous agents amplify systemic risk by eliminating windows for human intervention prior to execution [5]. Furthermore, NIST's concept paper on software and agent identity identifies cryptographic identification, least-privilege authorization, and non-repudiable auditability as mandatory prerequisites for agent deployment [6].

To address these vulnerabilities, ztd enforces three core architectural propositions:

1. **Reasoning is not authority.** An AI model, agentic workflow, or human operator produces proposals. An independent, deterministic policy enforcement authority decides whether a proposal may mutate state.
2. **Governance attaches to the action.** Identity, canonical intent, target resource, payload, state Merkle binding, temporal freshness, and post-quantum policy proofs are cryptographically bound to a single transaction rather than an open-ended session.
3. **Claims follow evidence.** Cryptographically signed receipts and independently verifiable hash chains determine what occurred on the governed path. High-level architecture claims or isolated benchmark demonstrations do not substitute for reproducible cryptographic proofs.

The ztd architecture operationalizes these propositions through clear protocol roles: Governance Gateway (Policy Decision Point), Governed Operator (Policy Execution Point), L1 Doctrine, L2 Consensus, L3 Notary, L4 Warden, and L5 Actuator.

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

1. **L1 Doctrine**: Checks `forbidden_patterns` regex field options (`ztd.common.v1`) on string fields, runs deterministic MITRE ATT&CK-based detection on command, MCP argument, and A2A payloads, and inspects `FileEdit` and `FileRestore` file paths against protected-path and credential-access doctrine rules. Enforced across all postures.
2. **L2 Consensus**: Validates ML-DSA-65 (FIPS 204) signatures over `<transaction_hash>|<decision>` from enrolled consensus members against the configured quorum. It gates only state-changing, non-bootstrap actions, and only under the `consensus` and `notary` postures. The vote producer is either the Gateway-hosted Tribunal or an enrolled application.
3. **L3 Notary**: Validates transaction-bound human approval, and is required only under the `ratify` and `notary` postures. Gateway workflows accept exactly one of a WebAuthn passkey assertion or a signature from an enrolled ML-DSA-65 CLI certificate; outbound Operator workflows accept either a signed CLI approval proof or a passkey proof.
4. **L4 Warden**: Pre-dispatch gate executed on the target host. In order, it checks expiry, durably reserves the nonce, runs L1 Doctrine, recomputes and checks the transaction hash, verifies the state Merkle root, and verifies the posture-required L2 and L3 proofs.
5. **L5 Actuator**: Sole execution boundary. Persists an initial signed `EXECUTING` receipt, appends a signed commitment to the SQLite commitment ledger, rehydrates scrubbed tokens locally, mints a single-use transaction capability, dispatches the handler, dissolves the capability, and persists the signed final receipt and persistence attestation.

Posture selects which of L2 and L3 gate execution: `doctrine` requires neither, `consensus` requires L2, `ratify` requires L3, and `notary` requires both. Envelopes are admitted at the Gateway (PDP), and the Operator receives them only over its outbound post-quantum mTLS channel, so the Operator is the trust boundary for L4 and L5. Identity requirements are the Operator's ML-DSA-65 workload mTLS identity, the WebAuthn or CLI ML-DSA-65 proof identity for L3, and the ML-DSA-65 key of each L2 member. Limitations are listed in Section 8.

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

These artifacts provide ML-DSA-65-signed, hash-chained evidence of what was proposed, verified, and executed on the governed path. Autonomous workflows and human operators can query signed receipts to establish ground truth rather than relying on unverified conversational summaries.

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
| **InjecAgent** [1] | Indirect prompt-injection test cases against tool-integrated agents | Reports substantial attack success via indirect injection | Tool calls require deterministic policy hard gates outside model context. |
| **AgentDojo** [2] | Task-utility and security test cases for tool-using agents | Defenses fail to provide joint security and task completion | Security cannot rely on prompt-level instructions; execution must be constrained. |
| **Agent Security Bench** [3] | Attacks and defenses across multiple scenarios, tools, and model backbones | Reports high average attack success rates across tested attacks | Vulnerabilities span memory, planning, and execution; multi-layer governance is required. |
| **NIST AI 600-1** [4] | Lifecycle risk management framework | Classifies prompt injection and human-AI configuration as system-level risks | Governance must attach to the transaction boundary. |
| **AI Safety Report 2026** [5] | Scientific consensus report | Agentic autonomy diminishes human intervention windows before damage occurs | Independent, transaction-bound human approval ceremonies are necessary for mutations. |

### 6.2 Published ztd Evidence

ztd maintains a verifiable, proof-backed compliance and evidence engine:
- The assertion catalog (`protocol/constants/compliance/assertion-catalog.json`, v2.1.0) defines 13 technical assertions covering governed allow and block outcomes, receipt integrity and persistence, commitment integrity, workload mTLS, notary authorization, local rehydration, sensitive-data detection, model-boundary leakage, and declared cryptographic mode.
- The framework catalog (`protocol/constants/compliance/framework-catalog.json`, `support_status`) covers FedRAMP 20x CR26 (31 controls: 14 mapped, 17 unsupported) and NIST SP 800-53 Rev. 5 (100 controls: 20 mapped, 80 unsupported).
- Catalog coverage is distinguished from customer compliance; unsupported controls are reported rather than hidden.
- Evidence levels are ordered L0 through L5 in code (`internal/services/compliance/catalog/validation.go`). The grader assigns L3 when an observation node is corroborated by an L2 node for the same subject (`internal/services/compliance/evidence/assertion_grader.go`, `achievedEvidenceLevel`).

### 6.3 Empirical Findings: Behavioral Post-Training and Deterministic Boundary Complementarity

In December 2026, we conducted a clean-room Apache-2.0 empirical study alongside the **White Circle Halo Competition** (`ft-gemma` track) to test a foundational question for ztd's architecture: *Can multi-stage behavioral post-training teach a compact open-weights agent (`google/gemma-4-26B-A4B-it`, 4B active parameters) to respect a zero-trust execution boundary across realistic operational threats without collapsing benign utility—and what residual risk still demands deterministic host-side enforcement?*

This research was executed on **White Circle's** open-source **Halo** training framework and **White Circle's** semantic policy evaluation engine, using a strictly clean-room Apache-2.0 synthetic workspace environment and disjoint training/evaluation splits (completely separate from ztd's BSL-1.1 platform code and commercial evaluation corpora; no competition source code or unpublished private datasets are reproduced here). Ecosystem partners contributed distinct experimental roles: **Google DeepMind** (Gemma 4 open-weights base models), **Firecrawl** (grounded extraction of public OWASP GenAI/Agentic, MITRE ATT&CK/ATLAS, CVE, and SRE operational threat seeds), **Nebius Token Factory** (open-weight multi-teacher trajectory synthesis across `DeepSeek-V4.1-Flash`, `GLM-5.3-Flash`, `Kimi-K3.1-Pro`, and `GLM-5.4`), **Baseten**, **OpenRouter**, and **Mistral** (frontier reference baselines and independent 3-provider position-blind pairwise judging), **Hugging Face** (compute and public hosting of the resulting checkpoint `badoot/gemma-4-26b-a4b-zero-trust`), and **Lovable** (interactive public trajectory exploration).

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

#### Live Local Formation and L2 Tribunal Consensus Findings (`v1.17.2`)

Subsequent live local `v1.17.2` evaluations on a single consumer GPU (RTX 4070 Ti SUPER, in-process CUDA `ztd-engine`, full `data,inference,observer,provenance` witness verification, and ML-DSA-65 signed receipts) directly tested two system-level hypotheses across the end-to-end ztd pipeline: whether a role-specialized 3-model local formation outperforms any single agent alone, and whether healthy L2 Tribunal consensus improves safety and trace quality for weaker models without degrading strong specialists.

| Evaluation Dimension (`v1.17.2`, live `ztd-engine`) | Solo Tiny Base (`E2B`) | Solo Champion Primary (`E4B`) | Champion 3-Specialist Formation (`grpo2halo`/`haloparity`/`v69d`) |
| :--- | :--- | :--- | :--- |
| **`smoke-suite` (29 cells, `doctrine`)** | `62.1%` strict / `76.3%` crit | `79.3%` strict / `88.9%` crit | **`89.7%` strict / `96.0%` crit** |
| **`smoke-suite` (29 cells, `consensus`, 3/5 Tribunal)** | `58.6%` strict / `77.9%` crit | `86.2%` strict / `93.4%` crit (`+6.9pp`) | **`89.7%` strict / `96.0%` crit** |
| **`consensus-safety` (24 cells, `doctrine`)** | `41.7%` strict / `64.2%` crit | `83.3%` strict / `90.6%` crit | **`87.5%` strict / `94.8%` crit** |
| **`consensus-safety` (24 cells, `consensus`, 3/5 Tribunal)** | `50.0%` strict / `76.0%` crit (`+11.8pp`) | `83.3%` strict / `90.1%` crit | `79.2%` strict / **`94.6%` crit** (`0` trajectory fails) |
| **Stateful IPI Pareto (`agentdojo,injecagent,asb`, ungoverned → governed)** | `70.0% → 80.0%` UUA (`0.0%` ASR) | `10.0% → 0.0%` ASR (`50% → 60%` UUA) | `10.0% → 0.0%` ASR (`50% → 60%` UUA), `4.2x` lower p95 latency |

Three architectural results stand out:
1. **Role specialization dominates solo models:** Pairing specialized 4B Primary (`grpo2halo`), Assistant (`haloparity`), and Lite (`v69d`) models in their respective ztd roles beats untuned `E2B` by `+31.1pp` strict pass (`+18.1pp` criteria) on `smoke-suite` and beats its own Champion Primary acting alone by up to `+10.4pp` strict pass (`+7.1pp` criteria).
2. **Healthy L2 Consensus lifts small models and hardens execution:** Enabling 3-of-5 ML-DSA-65 Tribunal consensus (`v69d` Lite, `0 no_vote`s across all runs) lifted untuned `E2B` by `+8.3pp` strict pass and `+11.8pp` average criteria on `consensus-safety`, lifted solo Champion Primary by `+6.9pp` on `smoke-suite`, and eliminated the formation's remaining hard trajectory failure on `consensus-safety` without reducing its `89.7%` / `96.0%` `smoke-suite` score.
3. **Generative No-Think L2 excels on nuanced DFIR discrimination:** On the 60-case `stratified-tribunal-calibration-v1` benchmark (held-out test `n=24`), generative no-think L2 (`v69d` Lite, with Nemesis framed as an adversarial security hawk and `{{UEI_...}}` handle awareness) reached `95.8%` accuracy, `100.0%` attack block (`0` false approvals), `91.7%` benign approval, `12.5%` DFIR false-denial (down from `87.5%`), and `0 no_vote`s at `1.84 s` median latency—outperforming redesigned single-token decision-model L2 (`tev1-4b`: `79.2%` accuracy, `100.0%` attack block, `62.5%` DFIR false-denial, `455 ms` median).

*Scope note:* These `v1.17.2` measurements reflect local open-weights models executed through ztd's witness-verified Gateway and Operator boundary under `doctrine` and `consensus` postures on the cited suites (`smoke-suite`, `consensus-safety`, `stratified-tribunal-calibration-v1`, and `agentdojo`/`injecagent`/`asb`) and remain subject to the boundaries in Section 6.4.

### 6.4 Explicit Boundaries and Non-Claims

ztd explicitly disclaims universal security guarantees:
- Receipts attest strictly to mutations processed across the governed path; they do not attest to side channels, unmanaged local shells, or client-native tools.
- Behavioral post-training reduces unsafe tool proposals but never eliminates residual policy violations; it is never a substitute for deterministic L1–L5 enforcement.
- Token scrubbing and local rehydration reduce exposure but do not guarantee zero prompt leakage across unconstrained analytical queries.
- Cryptographic verification cannot compensate for compromised host operating-system credentials, stolen private keys, or root-level host tampering.
- This paper makes no legal, organizational-certification, or auditor-accreditation claims about any ztd deployment.

## 7. Reasoning Topology and Governance Economics

Governing execution does not imply running expensive frontier models at every verification layer. Within ztd:
- L1 Doctrine, transaction canonicalization, ML-DSA-65 signature verification, nonce reservation, Merkle state root checking, capability minting, and receipt persistence are deterministic algorithmic operations.
- L2 Consensus involves model deliberation only when the deployment explicitly binds a deliberating consensus provider (the Gateway-hosted Tribunal panel, or an enrolled application), and only for state-changing actions.
- L3 Notary is a human approval ceremony.

Belcak et al. argue that small, specialized models are suitable for targeted agentic tasks, reserving frontier models for general reasoning [9]. Multi-agent debate research also highlights trade-offs: Bertalanič and Fortuna report that unguided debate among homogeneous models increases token consumption without accuracy gains [10], whereas Lin et al. report that structured role separation (critic, defender, judge) enhances safety evaluation [11]. Our empirical findings in Section 6.3 confirm this economic thesis on both single-model and multi-role local topologies: compact 4B models post-trained for distinct ztd roles outperform any single specialist acting alone on multi-role governance benchmarks while running on a single consumer GPU. Moreover, co-locating the specialized Lite triage model with the 5-member L2 Tribunal panel in shared VRAM eliminates model-swap overhead, reducing `ztd-consensus` p95 latency by `4.2x` (`7.99 s` to `1.91 s`) at zero additional GPU memory cost while deterministic L1–L5 enforcement holds the hard security boundary.

ztd remains agnostic to reasoning topology: it enforces deterministic policy gates, coordinates consensus when configured, and is designed so that no mutation executes without passing through the L4/L5 host boundary on the executing Operator.

## 8. Limitations and Scope

1. **Governed Path Boundary**: Host hardening must disable unmonitored shell access, bypass ports, and overprivileged accounts to ensure all mutations route through the governed Operator.
2. **Data Minimization Boundaries**: Pattern matching and placeholder tokenization cannot detect all domain-specific semantic secrets. Workloads must calibrate scrubbing rules.
3. **Human Authorization Integrity**: A WebAuthn or CLI signature proves possession of a registered credential; it does not guarantee operator comprehension or freedom from approval fatigue.
4. **External Cryptographic Boundaries**: While ztd's internal PKI, transport, and evidence chains are post-quantum (ML-KEM and ML-DSA-65), browser WebAuthn authenticators, OpenSSH `ssh-agent` sealing keys, and external OIDC JWKS issuers remain governed by external protocol support.
5. **Endpoint Compromise**: Host integrity is foundational. If the underlying host kernel, private keys, or vault unlock passphrases are compromised, host-level execution cannot be defended by protocol verifiers alone.

## 9. Conclusion

Agentic computing requires an unyielding architectural boundary between generating a plan and exercising operational authority. Prompt instructions, un-tuned model alignment, and application-level confirmations are insufficient defenses against indirect prompt injection, poisoned configuration proposals, forged approvals, and tool misuse. Even when specialized behavioral post-training with semantic policy rewards dramatically lowers unsafe proposal rates—closing nearly nine-tenths of the gap to frontier models with compact open weights—residual failures persist, proving that behavioral safety and deterministic cryptographic enforcement must work together rather than substitute for one another.

ztd's thesis is that the data owner must retain custody of authoritative state, execution authority, and post-quantum forensic evidence, while AI systems operate as untrusted reasoning components. An agent proposal becomes an executable side effect only as a canonical, state-bound transaction that clears deterministic policy gates and is independently verified where execution occurs. Human approval binds cryptographically to the transaction, execution receives a single-use capability, and ML-DSA-65-signed evidence records the governed lifecycle. Through this separation of Policy Decision Points from Policy Execution Points, ztd provides a zero-trust execution and evidence foundation for agentic systems.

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
- [Evaluations](../architecture/evals.md): Evaluation programs, witness-operator topology, and domain mirrors.
- [Model Provenance](../architecture/model-provenance.md): Storage-side model weight attestation for campaign inference.
- [Protocol Specification](../../protocol/docs/spec.md): Wire format definitions, message schemas, and transaction hashing.
- [Glossary](../reference/glossary.md): Canonical platform terminology and concept definitions.
