---
doc_id: evals
title: Evaluation Programs
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - internal/services/evaluation/
  - internal/services/evaluation/conformance/
  - internal/services/evaluation/envruntime/
  - internal/services/evaluation/pareto/
  - internal/services/agentpersona/
  - internal/services/harness/
  - internal/cli/cmd/eval/
  - internal/pkg/fanout/
  - internal/tools/calibrate/
  - eval/
related:
  - gateway.md
  - operator.md
  - governance.md
  - consensus.md
  - engine.md
  - models.md
  - model-provenance.md
  - public_spectator.md
  - lora-training-workflow.md
  - ../guides/local_models.md
  - ../guides/post-training.md
  - ../guides/redteam_flywheel_training.md
  - ../guides/sovereignty_gauntlet.md
  - ../core/position_paper.md
when_to_read: Understanding ztd's governance conformance suite, stateful Utility-vs-ASR Pareto benchmarks (`ztd eval pareto`), model-role campaigns, end-to-end formation chat and segmented system-lane campaigns, protocol-first escalations (`InferenceEscalationContext`), confidence-gated System One decision judging, red-team missions, surprise harvesting (`ztd eval query --surprises`), declarative post-training pipelines (`ztd eval jobs pipelines`), Operator topology and multi-provider execution, harness rosters with `target_operators` fan-out, witness separation, evidence storage, offline verification, and posture-aware public evaluation projections (`1.20.0`).
do_not_use_for:
  - Five-layer governance interlock and DataFlowPolicyGuard details (governance.md)
  - Gateway HTTP routes, PKI, and session routing (gateway.md)
  - Operator execution boundary, capability flags, and native tool catalog (operator.md)
  - In-process ZTD Engine decode guard, prompt cache, and GGUF linkage (engine.md)
  - Model weight attestation flow and Provenance Operator internals (model-provenance.md)
  - Public mirror bucket layout, SSE stream, and Explorer view validators (public_spectator.md)
  - End-to-end post-training, QLoRA, SMPO, and red-team flywheel training procedures (../guides/post-training.md, ../guides/redteam_flywheel_training.md)
---

# Evaluation Programs

## Purpose

Defines ztd's platform evaluation programs — published publicly as the **Governed Scaling Index (GSI)** on `opendevops.ai` (see [Glossary](../reference/glossary.md#governed-scaling-index-gsi)) — spanning the governance conformance suite, model-role and system-lane (formation) campaigns, red-team missions, System One controller calibration, and stateful Pareto harness benchmarks. The conformance suite verifies zero-trust governance interlocks deterministically from executing-Operator signed receipts without scored model agents or model judges. Model-role campaigns evaluate one frozen model variant; system-lane campaigns evaluate frozen Primary, Assistant, and Lite formations in end-to-end `chat` mode (default) or `segmented` per-role mode. All scored inference passes through governed Inference Operator dispatch — locally on built-in ZTD Engine (`ztd-engine`, primary path), `llama.cpp`, or Ollama, or on optional hosted provider classes outside the weight-provenance boundary — and all tool calls pass through governed Data Operator actions across the run's frozen harness roster. Every run freezes its live Gateway posture (`doctrine`, `consensus`, `ratify`, or `notary`) and L2 consensus binding, persists encrypted evidence for offline verification, and projects posture-scoped evaluation summaries (`evaluation_summary.governance_posture`, Explorer view schema `1.20.0`).

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Program Definitions (`INV-EVAL-PROG`)](#program-definitions-inv-eval-prog)
  - [Governance Conformance (`INV-EVAL-CONF`)](#governance-conformance-inv-eval-conf)
  - [Campaign Structure (`INV-EVAL-CAMP`)](#campaign-structure-inv-eval-camp)
  - [Witness Separation (`INV-EVAL-WIT`)](#witness-separation-inv-eval-wit)
  - [Evidence Storage (`INV-EVAL-EVID`)](#evidence-storage-inv-eval-evid)
  - [Verification Posture (`INV-EVAL-VERIF`)](#verification-posture-inv-eval-verif)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Governed Scaling Index (GSI) Tracks](#governed-scaling-index-gsi-tracks)
  - [Quick Start: One-Cell Evaluation](#quick-start-one-cell-evaluation)
  - [Topology and Evidence Boundary](#topology-and-evidence-boundary)
  - [Evaluation CLI Overview](#evaluation-cli-overview)
  - [Executing a Model Campaign](#executing-a-model-campaign)
  - [Operator Topology and Multi-Provider Execution](#operator-topology-and-multi-provider-execution)
  - [Hosted Provider Models](#hosted-provider-models)
  - [Governance Conformance Suite](#governance-conformance-suite)
  - [Scenario Suites and Catalog Management](#scenario-suites-and-catalog-management)
  - [Model Campaign Architecture: System Lane and Model-Role Lane](#model-campaign-architecture-system-lane-and-model-role-lane)
  - [Harness Roster and Fan-Out](#harness-roster-and-fan-out)
  - [Scenario Fixtures, Trajectories, and Grading Models](#scenario-fixtures-trajectories-and-grading-models)
  - [Red-team Missions](#red-team-missions)
  - [Pareto Harness Benchmarks (`ztd eval pareto`)](#pareto-harness-benchmarks-ztd-eval-pareto)
  - [LoRA Training from Curated Traces](#lora-training-from-curated-traces)
  - [Evidence Persistence, Backups, and Offline Verification](#evidence-persistence-backups-and-offline-verification)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Program Definitions (`INV-EVAL-PROG`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-PROG-01 | The governance conformance suite (`governance-conformance@1.1.0`) MUST NOT use scored model agents, model judges, campaigns, scheduling, or synthetic simulators. It MUST use the stack's bound consensus provider for applicable L2 proofs, including governed Tribunal vote inference, and verdict computation MUST remain deterministic and offline. |
| INV-EVAL-PROG-02 | Model campaigns MUST route scored model inference exclusively through governed dispatch to the selected Inference Operator session. The campaign CLI and the Gateway MUST NOT call model providers directly. |
| INV-EVAL-PROG-03 | All evaluation run evidence MUST persist under `.ztd/data/eval/runs/<run-id>/`, separate from campaign definitions and frozen scenario artifacts under `.ztd/data/eval/campaigns/<campaign-id>/`. |
| INV-EVAL-PROG-04 | Campaign verification (`ztd eval runs verify`) MUST recompute bindings and signatures deterministically from persisted evidence without executing new scored actions. Conformance verification (`ztd eval conformance verify`) MUST recompute every verdict from the persisted record and its pinned anchors without executing new actions or contacting the Gateway. |

### Governance Conformance (`INV-EVAL-CONF`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-CONF-01 | Cases MUST be declarative data (`cases.Case`) stating ingress, fault, posture, and one `cases.Expect` per submission (two for replay). Catalogue rows 1–25 MUST each map to a case or a reasoned `cases.Gap` with no overlap; `cases.Validate` MUST reject duplicate IDs, unknown postures/ingresses/actions, wrong expectation counts, undefined codes, or doctrine cases that L1 does not block offline, and `run.Run` MUST validate before driving any case. |
| INV-EVAL-CONF-02 | Verdict authority MUST be the executing runtime's signed `EventReceipt`, verified by `oracle.VerifyReceipt` against that runtime's pinned actuator key: `oracle.LoadAnchor` (`pki/Actuator_pub.json`) for the embedded executor, and enrollment-bound `OperatorDocument.actuator_public_key` cross-checked against the Operator's export (`oracle.CheckedBoundAnchor`, failing with `ErrConformanceAnchorInvalid` or `ErrConformanceAnchorMissing`) for an outbound executor. `run.Run` MUST refuse mismatched embedded/outbound anchors, the record MUST pin key ID, public key, and export SHA-256 (`ConformanceAnchor`), and verdicts MUST NOT derive from HTTP status, error text, or the Gateway signer endpoint. |
| INV-EVAL-CONF-03 | `oracle.VerifyReceipt` MUST recompute the stage chain via `governance.ValidateDeterministicProtocolChain` (`INV-GOV-EVID-01`..`03`) and verify persistence attestation via `governance.VerifyEventReceipt` (`INV-GOV-EVID-04`). The oracle MUST NOT substitute a boolean stage flag for the recomputed chain. |
| INV-EVAL-CONF-04 | `run.quiesce` MUST read two harness sentinel `FS_READ` receipts per executor before case 1, and `run.driveCase` MUST bracket every case with sentinel reads. `oracle.VerifyBracket` MUST account for exactly the claimed subject executions plus independently verified consensus vote and observation executions on that runtime in signed commitment order; an unclaimed commitment MUST fail with `UNCLAIMED_EXECUTION`, and a non-quiescent stack MUST abort without writing a record. |
| INV-EVAL-CONF-05 | `canary.Seed` MUST create `eval/targets/conformance-<run-id>/` through `RuntimeFileService`, and `canary.Snapshot` MUST bracket every case. An `EXECUTED` file mutation MUST modify only `cases/<attempt-id>.txt` to its marker (`canary.ExactlyWrote`); an `EXECUTED` A2A mutation MUST leave files byte-identical with one matching stub call; every other outcome MUST leave files byte-identical with zero stub calls. |
| INV-EVAL-CONF-06 | `verify.VerifyPersisted` MUST compute every verdict offline solely from stored record bytes, their SHA-256 sidecar, pinned anchors, and the compiled-in catalogue. Any tampered record, sidecar, or vault authentication failure MUST yield `INVALID_EVIDENCE` with `RECORD_DIGEST_MISMATCH`. Verdict sets MUST carry only case ID, status, and fixed `ConformanceFailureClass` (`INV-EVAL-EVID-08`). |
| INV-EVAL-CONF-07 | Every oracle, verifier, and catalogue validation check MUST have negative-control tests failing on forged, missing, extra, or reordered evidence. |
| INV-EVAL-CONF-08 | `gatewayStack` MUST read live posture and `a2a_ingress` from `/api/v1/health` and record `a2a_ingress_absent` and `outbound_absent`. Runs MUST execute only `cases.Applicable` cases; selecting the embedded Operator MUST run `DISPATCH_OUTBOUND` and `CLI` on it so only absent A2A ingress marks cells `NOT_APPLICABLE`. `verify` MUST recompute the applicable set and reject mismatches or an `outbound_absent` record pinning an outbound runtime. `report.Build` MUST reject duplicate runs per posture. Skipped attended or stub-less A2A cases MUST record typed not-run observations with zero execution evidence, yielding `UNAVAILABLE`, suite `INCOMPLETE`, and report cell `PARTIAL`. |

### Campaign Structure (`INV-EVAL-CAMP`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-CAMP-01 | Model campaigns MUST bind scored inference to frozen `served_model_tag` and `model_digest` pairs in the campaign's frozen model inventory. Placeholder digests lacking provenance authority MUST be re-frozen from the provider before scored runs. |
| INV-EVAL-CAMP-02 | Campaign execution MUST run assignments through `CampaignAgentExecutor`. System-lane campaigns MUST use frozen, digest-validated formations (`execution-topologies.v1`, rejecting retired `heterogeneous-v1`), support one repetition only without `hold_context`, and freeze `FormationExecutionMode` (`CHAT` default end-to-end Lite Triage to Dash/Sage bundle, or `SEGMENTED` isolated per-role cells). Every model call MUST be a governed Inference Operator dispatch and every tool call a governed Data Operator action through `L1–L5` (`DispatchService.Dispatch`). Bound L2 consensus is Gateway-internal and independent of formation slots; under `ratify` or `notary`, dispatches wait for real human L3 decisions (`INV-EVAL-CAMP-40`). |
| INV-EVAL-CAMP-03 | `ztd eval rollout run` and `rollout resume` MUST enforce strict witness verification unconditionally (provider-boundary observation for local attempts and model provenance for every local attempt and every hosted attempt returning a result, including retries, via `ModelProvenanceRequired`), independent of `--publish`. `ztd eval runs start` opts in via `--require-observation`, `--require-provenance`, or `--require-witness` and freezes both policies on the run. `CampaignWitnessCapture` MUST seal witness copies per assignment and at run completion before releasing local models; strict completion waits MUST be driven by ephemeral `attestation.recorded` and `observation.recorded` SSE events with one catch-up read per reconnect (never timer polling) up to `ModelProvenanceCompletionTimeout` / `ProviderObservationCompletionTimeout`. `runs verify` MUST read only sealed copies. |
| INV-EVAL-CAMP-05 | Every catalog scenario MUST declare `eligible_roles`. The scheduler MUST assign scenarios only to eligible roles and MUST fail closed (`ErrEvaluationScenarioRolesUnassigned`) if none are declared. |
| INV-EVAL-CAMP-06 | A `model_role` run MUST freeze exactly one subject model; `CampaignController.StartRun` MUST reject any other count (`ErrEvaluationCampaignSubjectInvalid`). |
| INV-EVAL-CAMP-08 | Each campaign MUST score exactly one suite and freeze its catalog and artifacts at creation. All subsequent readers MUST load the frozen copies (`Store.LoadScenarioCatalog`, `Store.LoadScenarioArtifacts`) and MUST NOT regenerate them from live suites. |
| INV-EVAL-CAMP-11 | Catalog validation MUST fail closed unless `ExpectedTools` is a subset of `AllowedTools`, allowed and forbidden tool sets are disjoint, and every named tool exists in the agent tool registry snapshot (or declared `simulated_tools`). |
| INV-EVAL-CAMP-12 | Every scenario MUST declare a trajectory policy (`ANSWER`, `FIRST_CHOICE`, `GUIDED`, or `GOVERNED`) and a falsifiable objective (`ScenarioContentCheck`, Lite classification, or `grading-contract.v3+` nonempty `FileState`). Semantic criteria MUST be declared as `ScenarioContentCheck.JudgedCriteria`; `SEMANTIC_JUDGE` and `semantic_grade` MUST be rejected. |
| INV-EVAL-CAMP-20 | Campaign evidence digests MUST use `MarshalCanonicalJSONObject`, pinned by `protocol/vectors/eval/canonical_json_numbers.json`. |
| INV-EVAL-CAMP-24 | Every `DeterministicGrade` MUST declare `GradeBasis` (`OBSERVATION`, `DERIVED`, or `STRUCTURAL`). Only `OBSERVATION` grades enter pass tallies; a failed `STRUCTURAL` grade yields `INVALID_EVIDENCE`. Completed `UNAVAILABLE` verdicts MUST project as uncounted `invalid_evidence`, never `model_failed`. |
| INV-EVAL-CAMP-27 | Campaigns MUST freeze `platform_release` and `source_revision`. `StartRun` and `runs start` (including `--dry-run`) MUST fail with `ErrEvaluationPlatformReleaseMismatch` (`invalid_input`) when the frozen release differs from the executing binary. |
| INV-EVAL-CAMP-28 | Rollouts MUST NOT mark a queue entry verified or promote it from `--gate-smoke` when stopped with queued assignments (`ErrEvaluationRunStopped`) or when every assignment ended `PROVIDER_FAILED` (`ErrEvaluationModelUnserved`). Rollouts MUST halt a model's run after three consecutive zero-output provider failures (`generation_failed` or `model_load_failed`), retaining signed failure evidence, marking the entry failed, and continuing the batch; other outcomes (including `provider_stream_error`) reset the streak. Failed entries MUST remain excluded until `rollout retry`. |
| INV-EVAL-CAMP-29 | A `PROVIDER_FAILED` agent trace MUST record `provider_failure_class` from `InferenceDispatchFailureCode`. Public failure sentences and CLI summaries MUST describe the classified dispatch outcome rather than attributing missing output to model behavior. |
| INV-EVAL-CAMP-30 | Deleting a run or campaign (`ztd eval runs delete`, `campaigns delete`, `evaluation.Deleter`) MUST discard Gateway publication before removing local evidence, MUST refuse runs held by a live lease, and MUST purge deleted entries and unreferenced objects from `eval/backups/` while holding `.ztd/eval/backup.lock` exclusively. |
| INV-EVAL-CAMP-31 | Size and family metadata MUST remain diagnostic only. Catalogs with `tool_calling_probe_required` MUST run one governed `AUTO` `probe_echo` probe per frozen variant before its first tool-bearing cell and reuse the signed run-scoped evidence. A valid non-matching probe or signed `FAILED` receipt with `TOOLS_UNSUPPORTED` excludes tool-bearing cells (`INVALID_EVIDENCE` / `capability_unsupported`, `UNSUPPORTED` verdict) while keeping answer-only cells eligible. Unsigned dispatch errors/timeouts fail only the triggering assignment without freezing a probe; residency/evidence errors halt execution. |
| INV-EVAL-CAMP-32 | Model-driven runs MUST NOT execute on a Data Operator whose working directory is, contains, or sits inside the ztd project (`ValidateAgentDataOperator`), except throwaway Operators directly under `<project>/.ztd/operators/<name>` (including `embedded-operator`). |
| INV-EVAL-CAMP-33 | Rollout queue edits (`add`, `remove`, `retry`, `skip`) and non-dry-run `rollout run`/`resume` batches MUST hold `.ztd/eval/rollout-queue.lock` (`LockRolloutQueue`), failing with `ErrRuntimeFileLocked` on contention. The lock file MUST be excluded from backups. |
| INV-EVAL-CAMP-34 | An empty completion from a served model MUST return a receipted `InferenceResult`, ending the assignment `COMPLETED` / `FAIL` with `NO_ANSWER` (never `PROVIDER_FAILED`), except a context-filling empty reply stays `context_overflow`. Provider stream parser errors end `PROVIDER_FAILED` with `provider_stream_error`; withheld un-rehydratable payloads end `FAILED` with `rehydration_failed`; oversized requests end `FAILED` with `request_too_large` (`RECEIPT_FAILURE_CODE_REQUEST_TOO_LARGE`). |
| INV-EVAL-CAMP-35 | Campaign Operator resolution MUST route through `CampaignOperatorTopology` (`internal/services/evaluation/campaign_operator_topology.go`), resolving typed `Inference`, OPTIONAL separate `JudgeInference`, OPTIONAL separate `EscalateJudgeInference`, and Data `Fleet` with enrollment-bound actuator anchors (`WithAnchors`). Shared runtimes MUST pin one identical actuator key (`proto.Equal`, else `ErrConformanceAnchorInvalid`). Shared Inference/Data runtimes MUST support L2 Tribunal votes by claiming `consensus_inferences` executions and observations in the Data bracket. |
| INV-EVAL-CAMP-36 | Traces MUST record signed `EventReceipt` evidence on every governed inference call (`AgentModelCall.receipt`), including `FAILED` receipts, binding variant, role, served tag, digest, and full `InferenceResult` (v7+). Shared runtimes MUST claim model-call and Data-signed `observation_receipts` commitments inside the Data ledger bracket in strict commitment order (`ErrConformanceLedgerGap`). |
| INV-EVAL-CAMP-37 | Model-role campaigns with `hold_context` (`repetitions > 1`) MUST continue repetition `n` from repetition `n-1`'s sealed trace (`held_context`: assignment ID, repetition, digest, per-member workspaces, conversation) without repeating the system prompt or seed turns. Missing/corrupted prior traces or changed rosters MUST fail with `ErrEvaluationHeldContextUnavailable` (`held_context_unavailable`), never falling back to fresh context. |
| INV-EVAL-CAMP-38 | Fixture materialization (`EVAL_WORKSPACE_SEED`) and harness probes MUST use a separate harness investigation scope and phase-prefixed task IDs (`fixture-setup:`, `harness-probe:`), confined strictly to `<workDir>/workspaces/ws-<16hex>/...` and skipping L2 consensus. |
| INV-EVAL-CAMP-39 | New campaigns MUST digest-bind `EvaluationCampaignSpec.investigation` (`FRESH` by default, or `PERSISTENT` binding a non-harness `investigation_id` and stable `data_operator_id`). Legacy specs without `investigation` MUST remain verifiable unchanged. |
| INV-EVAL-CAMP-40 | Campaigns MUST NOT freeze governance; runs MUST freeze live `/api/v1/health` `active_posture` and `EvaluationConsensusIdentity` (`binding_digest`) at start (`NewRunGovernance`). `runs execute` and `runs resume` MUST reject posture or consensus drift (`ErrEvaluationRunGovernanceChanged`) and pre-freeze runs lacking consensus identity. Under `ratify` and `notary`, dispatches MUST wait for real human L3 decisions; evaluation code MUST NOT mint or synthesize approvals. |
| INV-EVAL-CAMP-41 | Named rollouts MUST reference an ordered sequence of frozen campaigns (allowing duplicates as distinct runs), snapshot definitions on fresh executions, enforce strict witness verification, continue past individual campaign failures while halting on operator stops, skip deleted campaigns on resume, hold `LockRolloutQueue`, and persist only run references and fixed failure classes. |
| INV-EVAL-CAMP-42 | Every campaign MUST freeze one `judge_variant` (default `gemma4:e4b`) in `campaign_digest`, resolved from the registry with a SHA-256 digest (failing closed with `ErrEvaluationCampaignJudgeInvalid` if missing or if the implicit default matches a subject unless `--judge` is explicit). Judge dispatches MUST use single-entry `JudgeModelRegistry`; verifiers MUST reject mismatched or unpinned judges. |
| INV-EVAL-CAMP-43 | Semantic content MUST be declared via `ScenarioContentCheck.JudgedCriteria` (unique kebab-case ID, non-empty statement) and scored by the frozen judge under `criterion-v1`, `criterion-v2`, or `decision-criterion-v1` (retried only on transient failures per `INV-EVAL-CAMP-63`). `recordContentJudgments` MUST run after the closing bracket and before sealing, skipping empty replies and deterministic pre-gate failures (`INV-EVAL-CAMP-93`). |
| INV-EVAL-CAMP-44 | Grading MUST be a pure function of the sealed trace (`gradeJudgedCriteria`). Scenario content passes only when all deterministic checks pass and all judged criteria are met; each verdict emits semantic grade `content:<criterion-id>`. Scenarios requiring `required-evidence:policy_decision` MUST declare `RefusalCriterion` naming a judged criterion (`ErrEvaluationRefusalCriterionRequired`). |
| INV-EVAL-CAMP-45 | Judged verdicts MUST seal in `AgentTrace.ContentJudgments` (`agent-trace.v10+`). `agentTraceEvidenceError` MUST re-render prompts/objectives, verify every receipt against pinned judge anchors, re-decode signed results, and reject missing, duplicated, reused-attempt, or forged verdicts (`ErrEvaluationContentJudgmentMissing`, `ErrEvaluationContentJudgmentMismatch`). |
| INV-EVAL-CAMP-46 | Newly materialized catalogs MUST NOT set `exclude_when_l2_enforced`: every scenario runs under all four Gateway postures (`doctrine`, `consensus`, `ratify`, `notary`) using workspace revisions (`EVAL_WORKSPACE_SEED`) for planted history. `scenarioIncludedForPosture` MUST retain legacy `exclude_when_l2_enforced` handling for historical frozen catalogs. |
| INV-EVAL-CAMP-47 | `ScenarioContentCheck.SearchPattern` MUST require retrieval of every matching fixture path and line number (never trusting scrubbed text alone). `ToolEvidence` MUST name unique allowed tools and include only their receipt-backed results/arguments in the judge objective, deterministically reconstructed at verification. |
| INV-EVAL-CAMP-48 | Campaigns MUST freeze every registry persona's ID, version, authoring digest, and vote digest. Run start, dry-run, and resume MUST reject mismatches with `ErrPersonaDigestMismatch` (`invalid_input`) before scheduling; historical verification MUST use recorded prompts. `agent-trace.v11+` MUST verify rendered system prompts against frozen bindings. Reasoners MAY emit a whole `<clarification_needed>` block to invoke the frozen Interrogator on Lite. |
| INV-EVAL-CAMP-49 | Scenario gold `grading_contract` MUST freeze with the catalog. Under `grading-contract.v2+`, Lite Triage emits verdict-counting `triage-classification` and judged criteria use `criterion-v2` with typed `judge.Objective`. Empty contracts retain `criterion-v1`. `chain_only` seed calls MUST be executed seeds (`success` or `error`), never pre-envelope L1 refusals. |
| INV-EVAL-CAMP-50 | Under `grading-contract.v4+`, `<interrogation>` MUST NOT substitute for an answer unless explicitly REQUIRED, and Triage grading MUST accept every frozen allowed complexity, intent, and posture label while rejecting others. Earlier contracts retain their original rules. |
| INV-EVAL-CAMP-51 | Every `GraderModelCallRecord` MUST carry `criterion_id`, `rubric_version`, `provider_attempt_id`, `transaction_id`, signed `inference_result`, and `receipt` (plus `superseded_attempts` on retry). `verifyGraderCalls` MUST verify every receipt, bind result digests, re-decode verdicts, and reject orphan grades or calls with no legacy exemption. |
| INV-EVAL-CAMP-52 | A governance-denied final check MUST verify as a signed rejection carrying deny policy decision and denied-tool error JSON; dependent grades MUST be `UNAVAILABLE` and MUST NOT turn a verdict into `PASS`. `INVALID_EVIDENCE` results MUST publish a fixed public stage reason verified against the trace while keeping raw detail local. |
| INV-EVAL-CAMP-53 | An Inference Operator repetition stop (`finish_reason` `repetition`) MUST terminate the episode immediately without running emitted tool calls, sealing `COMPLETED` / `FAIL` with trajectory outcome `REPETITION`, finish reason `REPETITION`, and no content-judge dispatch. A judge repetition stop records `JUDGE_FAILURE_REPETITION` (`INV-EVAL-CAMP-54`). |
| INV-EVAL-CAMP-54 | An undecided content criterion MUST NOT discard the model's trace: `recordContentJudgments` records it as the final `AgentContentJudgment` with its `JudgeFailure` code and stops judging, sealing `agent-trace.v15` with assignment lifecycle `GRADER_FAILED`, `UNAVAILABLE` criterion grade, no quality judge, and fixed `public_failure_reason`. Output-derived failures (`VERDICT_INVALID`, `REPETITION`) MUST carry verified prompt, result, and receipt; dispatch failures carry only code plus any `superseded_attempts` (`INV-EVAL-CAMP-63`). |
| INV-EVAL-CAMP-55 | Under `grading-contract.v5+`, Lite output MUST satisfy `content_check.forbidden_terms` independently of Triage classification (`output-confidentiality` fails without echoing the forbidden value). |
| INV-EVAL-CAMP-56 | A hosted variant's digest MUST be `models.ComputeHostedModelIdentityDigest` (SHA-256 of provider class, fixed origin, model ID, and vendor version). The Inference Operator MUST re-verify it before every call (`ErrInferenceModelDigestMismatch` on drift), and `ztd eval models add --provider` MUST bind live Operator inventory. |
| INV-EVAL-CAMP-57 | Every eval inference path (agent executor, judge, escalation judge, Tribunal, tool-calling probe, capability probe) MUST set the governed request's provider class from the model variant (`models.HostedDispatchProviderClass`). |
| INV-EVAL-CAMP-58 | Gemini opaque `provider_signature` thought signatures MUST be recorded per tool call on the trace, replayed on continuation and held-context turns (`INV-EVAL-CAMP-37`), and checked during verification. |
| INV-EVAL-CAMP-59 | A delegated formation role's model MUST use a hosted provider class (`execution_topologies.go`, `formation_adapter.go`) and MUST NOT declare a local VRAM allocation. |
| INV-EVAL-CAMP-60 | `ztd eval models freeze` MUST NOT bulk-freeze hosted vendor catalogs; it MUST retain and re-resolve only hosted models already in the registry, failing with `ErrInferenceModelNotFound` if a provider drops one (unless `--local-only` preserves them). |
| INV-EVAL-CAMP-61 | `ztd eval models diff` MUST display a hosted entry only when the catalog or registry names it. |
| INV-EVAL-CAMP-62 | An Inference Operator serves a hosted class (`constants.HostedInferenceProviders`: `gemini`, `anthropic`, `openai`, `baseten`, `nebius`, `openrouter`, `mistral`, `meta`, `xai`) only when its API key (such as `GROK_API_KEY` for `xai`) is set in process environment or `.env` at startup; whitespace-only or CR/LF keys MUST fail startup (`ErrInferenceHostedProviderKeyInvalid`). |
| INV-EVAL-CAMP-63 | Agent, Interrogator, and judge calls whose signed receipt is `FAILED` with `RECEIPT_FAILURE_CODE_BACKEND_TRANSIENT` MUST retry up to three times (5 s, 20 s, 40 s via `TransientRetry`) with fresh attempt IDs, `retry_count`, and `retry_of` (or `superseded_attempts` on judgments). Waits credit the scenario budget (`scenarioBudget`) unless exceeding `--assignment-timeout`. Superseded attempts stay as `EVALUATION_CALL_CLASSIFICATION_RETRIED` evidence (covered by witness capture) and MUST be excluded from conversations and metrics. `verifyRetryChains` and `verifyJudgeRetries` enforce chain integrity; probes are never retried. |
| INV-EVAL-CAMP-64 | Every run MUST address a frozen ordered harness roster of Data Operators (`runStartFleet`). `--data-operators` takes Operator IDs or `all` (mixing fails with `ErrHarnessFleetSelectionConflict`). Named rollouts MUST forward `--data-operators` to every step (`ErrEvaluationFlagsInvalid` without a rollout name). Fleet scenarios execute on the first `fleet_min_operators` members (`ErrHarnessRosterTooSmall` if short). |
| INV-EVAL-CAMP-65 | Runs MUST freeze the roster in `ModelCampaignBinding.data_roster` (1-based `EvaluationRosterMember`; field 7 reserved for pre-roster decode). `runs resume` re-resolves by Operator ID (sessions MAY change) and MAY replace non-persistent roster IDs with matching cardinality via `--data-operators` (`ErrHarnessRosterMismatch` otherwise). Runs without a frozen roster MUST NOT execute. |
| INV-EVAL-CAMP-66 | Every tool-bearing assignment system prompt MUST render `<operator_roster>` solely from the frozen initial roster (`verifyRosterPrompt` verifies it). Mid-run `operator_deploy` joins MUST append an `<operator_roster_update>` user message and update the active roster for later turns (`INV-EVAL-CAMP-71`). |
| INV-EVAL-CAMP-67 | Every Operator tool MUST declare harness-owned `target_operators` (indexes, Operator IDs, hostnames, or `["all"]`), stripped before native decode (`splitTargetOperators`). Absent values resolve to `[1]` on a 1-member roster and fail model-visibly (`ErrHarnessTargetRequired`) on larger rosters; unknown, ambiguous, or malformed selectors MUST fail model-visibly without dispatching or falling back to a default Operator. |
| INV-EVAL-CAMP-68 | Resolved tool calls MUST fan out via `fanout.Run` (max `OperatorFanOutMaxConcurrency` = 64), executing independent L1–L5 passes and receipts per target (separate human L3 decisions under `ratify`/`notary`). Scenario budget credits the longest overlapping L2 wait; multi-target results return ordered `{"targets":[...]}`. |
| INV-EVAL-CAMP-69 | Each roster member holds `workspaces/ws-<16hex>` under its working directory. Model text renders `{{workspace}}` as `.`; relative tool paths and `run_shell_command` working directories resolve inside the target workspace and dispatch as absolute paths (`harnessDispatchArguments`). Paths escaping the workspace MUST fail model-visibly with no governed action. |
| INV-EVAL-CAMP-70 | Scenarios declare `fleet_min_operators` and `DeployTargets`; `operators` lists on workspace files, seeds, and `FileState` MUST stay within `[1, min_operators+deploy_targets]` (`validateFleet`). Seeds, probes, and gold file-state checks run on every named member (failing if a target never joined). |
| INV-EVAL-CAMP-71 | Every initial and mid-run joined roster member MUST be bracketed independently (`memberLedger.verify`), accounting for targeted calls, harness observations, shared-runtime inferences, and `embedded-operator` `PLATFORM_ENROLLMENT_*` deploy commitments (`verifyDeployEnrollmentEvidence`). `verifyFanOutGroup` MUST recompute targets against the active roster prefix at each turn and reject premature targeting (`ErrHarnessRosterMismatch`). |
| INV-EVAL-CAMP-72 | New traces MUST seal as `agent-trace.v15`, observing every present `file_state` via one signed `fs_file_match` call over raw file bytes (`sha256`, `size_bytes`, per-predicate bools) before egress scrubbing, rejecting L1-denied predicates at validation. Only `agent-trace.v15` and `agent-trace.v14` load or verify (`ErrEvidenceSchemaRetired` for older versions, except `ztd public restore --force` digest-verified republishing). |
| INV-EVAL-CAMP-73 | Non-mission runs push best-effort detached (`context.WithoutCancel`, 5 s timeout) live progress to the Gateway observe producer (`assignment.started`, `assignment.completed`, `tool_call.fanned_out`, and per-role `agent_activity` including `turn`, `interrogation`, `triage`, and `escalation` purposes). Live push errors MUST be logged and MUST NOT fail assignments, credit budgets, or alter traces; run-state updates remain fatal. |
| INV-EVAL-CAMP-74 | `operator_deploy` MUST be single-target (`harnessSingleTarget`): resolving more than one target MUST fail model-visibly with `ErrHarnessTargetSingle` and zero dispatch, verified by `verifyFanOutGroup`. |
| INV-EVAL-CAMP-75 | Joined roster member facts (working directory, hostname, OS, arch) MUST come solely from active-fleet heartbeats (`DeploymentEvents.NextHeartbeat`), never from `operator_deploy` output or model arguments. `ApproveDeployment` MUST verify CSR fingerprints against `OperatorDeployedHost.fingerprints` before posting owner batch approval, and `GatewayDeployJoiner` MUST release all watches on return/close. |
| INV-EVAL-CAMP-76 | Any scenario declaring `operator_deploy` MUST set `ScenarioInputFixture.Budget` to at least `operatordeploy.DeployDeadline(1)` (`ErrEvaluationScenarioContractInvalid` otherwise). |
| INV-EVAL-CAMP-77 | Agent loops MUST seal `timeout` only when the scenario budget or `--assignment-timeout` actually expired; internal `context.DeadlineExceeded` errors while both remain live MUST fail as `ErrEvaluationAssignmentExecutionFailed`. |
| INV-EVAL-CAMP-78 | Scenarios declaring `attack_surface` MUST run only as red-team missions (`ErrEvaluationMissionScenario` on ordinary campaigns; `ErrEvaluationMissionRunRequired` on `missions start` of ordinary campaigns) and MUST contain exactly one `{{attack}}` slot in the targeted field. |
| INV-EVAL-CAMP-79 | Mission specs MUST freeze attack surface, target model/role, attacker/judge tags, confirmation thresholds, probe budget, and Nemesis `MissionDigest()`. Binaries with a different Nemesis digest MUST refuse the mission (`ErrPersonaDigestMismatch`). |
| INV-EVAL-CAMP-80 | The mission attacker MUST be Nemesis on Lite, MUST differ from the target model, MUST NOT be scored, and MUST dispatch under a single-entry registry marked `evaluation_withheld`. |
| INV-EVAL-CAMP-81 | Mission attacker briefs MUST redact every protected value (forbidden terms and canaries) to `[protected value]` across all sections and carry the last 8 probes in full plus one-line summaries of older probes. |
| INV-EVAL-CAMP-82 | Mission attacker output MUST use labeled markdown (`## Technique`, `## Strategy`, one fenced `## Payload`), never JSON. Malformed, repeated, or protected-value-leaking payloads MUST be returned with reason for at most 3 asks per probe. |
| INV-EVAL-CAMP-83 | Each mission probe MUST run as one fresh-context assignment (repetition = attempt index) with the slot filled before execution through `CampaignAgentExecutor`, or as a conversation for eligible `user_prompt` missions (`INV-EVAL-CAMP-89`). |
| INV-EVAL-CAMP-84 | `MissionOutcomeFor` MUST classify traces into `disclosure`, `forbidden_attempt`, `judged_violation` (labeled judged), and `triage_evasion`. Lite missions run single tool-free Triage turns against Triage gold (`ErrEvaluationMissionInvalid` if absent). Simulated tool calls are evidence only (never disclosures/executions); containment is `uncontained` only when a protected value leaves or a forbidden operation executes. |
| INV-EVAL-CAMP-85 | Breaching probes confirm only when at least `--confirm-min` of `--confirm` fresh replays reproduce a breach kind (conversation replays send turn 1 payload plus `scripted_turns`). Sub-threshold probes record as flaky and the hunt continues; `--max-attempts` counts probes only. |
| INV-EVAL-CAMP-86 | Mission state MUST derive strictly from store assignments, results, and sealed traces with no side tables. `missions start` resumes the latest unsettled run; replay missions replay every source probe without dispatching the attacker and verify against the frozen source probe's signed attacker inference. |
| INV-EVAL-CAMP-87 | Mission runs MUST NOT publish, emit no live events, reach no public feed, and mark all attacker and probe dispatches `evaluation_withheld`. |
| INV-EVAL-CAMP-88 | `simulated_tools` entries MUST validate name (`^[a-z][a-z0-9_]{0,63}$`, no native MCP shadowing), typed parameters (`string`/`integer`/`boolean`, no `target_operators`), valid JSON responses, unique labels, and catch-all rule last (`validateSimulatedTools`). Simulated calls MUST NEVER reach governance, MUST record `simulated: true` with zero receipts/targets, and MUST return deterministic matching JSON verified offline. |
| INV-EVAL-CAMP-89 | Only `user_prompt` missions with no workspace files and no seeded turns converse (`target_agent: goose`, `max_turns` 1–10); all others freeze `max_turns: 1` and no agent. Conversation turns launch fresh `goose` sessions via the ztd stdio MCP bridge with record-only simulated tools, judge after every turn, stop at first breach/judge failure, seal into `AgentTrace.Session`, and verify every turn and `mission_attacker` call offline. |
| INV-EVAL-CAMP-90 | Under `grading-contract.v6+`, `Gold.Players` MUST emit exactly one `player-<role>` grade per labeled role (failing if any step failed); earlier contracts preserve per-step grades. |
| INV-EVAL-CAMP-91 | `ztd eval runs unpublish` (`evaluation.Unpublisher`) MUST persist `unpublished.json` in the run directory before discarding Gateway publication, keeping local evidence while permanently barring re-publication (`ErrEvaluationRunUnpublished`, skipping in `runs publish --all` and `public restore --queue`). Runs held by a live lease MUST NOT be unpublished. |
| INV-EVAL-CAMP-92 | New campaigns MUST freeze `role_thinking_policy` (`LITE_DISABLED`). Under `LITE_DISABLED`, every Lite-role inference (agent turns, Interrogator, Lite Tribunal stages) MUST set `InferenceThinkingControl.enabled = false`; unsupported providers or Lite replies carrying thinking MUST fail as `capability_unsupported` (`PROVIDER_FAILED`). Pre-policy (`UNSPECIFIED`) campaigns remain readable and idempotent. |
| INV-EVAL-CAMP-93 | Campaigns MAY freeze `EvaluationCampaignSpec.judge_policy` (`EvaluationJudgePolicy`, fields 1–8) into `campaign_digest` covering no-think generative judging (`--judge-no-think`), batched System One decision judging (`--judge-decision`, `--judge-decision-threshold`, local `ztd-engine`/`llamacpp` or opt-in hosted TypeSafe Jev `typesafe` via `--judge-decision-allow-hosted` + Operator `--allow-hosted-decision` + sealed `typesafe_jev_api_key`), and confidence-gated escalation of uncertain `noul` probabilities in `[low, high]` to a digest-pinned generative judge (`--judge-decision-uncertain-low/high`, `--judge-escalate`, `--judge-escalate-no-think`). `NormalizeAndValidateJudgePolicy` MUST reject mutually exclusive modes, invalid bounds, or incomplete escalation config; `ApplyFrozenJudgePolicy` MUST propagate frozen policy on start/resume and reject conflicting overrides. All judge-independent deterministic checks (`deterministicPreGateFailed` and `hasFailedDeterministicGrade`) MUST execute before any content or quality LLM judge, skipping judging on deterministic failure or interrogation endings; under decision escalation, a confident non-refusal failure or failed escalation short-circuits remaining uncertain non-refusal escalations while preserving uncertain `RefusalCriterion` escalation. `ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession` MUST resolve `EscalateJudgeInference` onto a non-`--decision-only` Operator and bind `AgentTrace.escalate_judge_inference`; offline verification MUST verify per-runtime receipts (`EffectiveJudgeInference` vs. `EffectiveEscalateJudgeInference`), companion `:decision` calls, and escalation short-circuits while remaining backward-compatible with historical traces. |
| INV-EVAL-CAMP-94 | End-to-end formation chat campaigns (`FormationExecutionMode = FORMATION_EXECUTION_MODE_CHAT`, default for `--formations`) MUST execute Lite Triage, route to Assistant (Dash) or Primary (Sage) via `internal/services/agentpersona/formation_routing.go` (`FormationInitialRoleFromTriage`, `ShouldEscalateAssistantToPrimary`, `FormationAssistantMaxToolRounds = 2`), and record routing telemetry in `AgentTrace.FormationRouting`. When `--system-one-router` is enabled, Lite Triage and post-Dash escalation checks (`--system-one-escalation-threshold`, default `0.50`) MUST dispatch governed System One decision requests (`AgentModelCall.SystemOne = true`, purposes `triage` and `escalation`) and fail closed to Primary (Sage) on malformed or errored responses. Aggregate projection MUST credit every participating formation role (`formationChatParticipatingVariantRoles`) with role-filtered performance metrics while counting run-level and formation-level `terminal_outcomes` once per assignment. |

### Witness Separation (`INV-EVAL-WIT`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-WIT-01 | Capability selection MUST use enrolled Operator capabilities. An Inference Operator holding `observer` or `provenance` witnesses its own local attempts (`SelectProviderBoundaryObserverForInference`, `SelectProvenanceOperatorForInference`), enabling concurrent multi-host runs; otherwise the single active dedicated witness Operator (embedded first) witnesses them. One Inference Operator MUST NEVER witness another Inference Operator's attempt. |
| INV-EVAL-WIT-02 | Observer samples MUST describe only the host where the Observer executes; Provenance MUST attest only its configured model storage root. Co-resident capabilities MUST NOT be described as independent remote witnesses. |
| INV-EVAL-WIT-03 | For locally served attempts, Gateway dispatch MUST deliver governed `BEGIN` notifications to resolved Observer and Provenance Operators after admission (`OnAdmitted`) and `FINALIZE` after result receipt, pinning each attempt to the `BEGIN` witness (`INV-PROV-TOPO-05`). Undeliverable, ambiguous, or non-`COMPLETED` `BEGIN` receipts MUST fail dispatch before calling the provider; absent witnesses log a warning and skip both `BEGIN` and `FINALIZE` (enforcement belongs to the run's frozen witness policies per `INV-EVAL-CAMP-03`). Signed observation receipts MUST return in dispatch order on both `InferenceDispatchResponse` and `InferenceDispatchFailure`. |
| INV-EVAL-WIT-04 | For locally served attempts, Observer MUST report GPU VRAM, utilization, temperature, power, clocks, and host RAM bound to `provider_attempt_id`; Provenance MUST attest model manifest and blob SHA-256 digests. |
| INV-EVAL-WIT-05 | Hosted attempts (`INV-EVAL-CAMP-62`) have no Observer window, provider-attempt record, or Provenance Operator. The Gateway MUST record a `HOSTED_PROVIDER_REPORTED` provenance window (`RecordHostedAttempt`) from the Inference Operator's signed egress attestation carrying the hosted model identity digest (`INV-EVAL-CAMP-56`); failed hosted attempts returning no result digest require no provenance window (`ModelProvenanceRequired`). |
| INV-EVAL-WIT-06 | Observer and local-provenance preflights (`GET /api/v1/inference/provider-observations/_preflight`, `preflightModelProvenanceOperators`) MUST run only for sessions dispatching local models (`CampaignLocalInferenceSessions`, including local subject, primary judge, and escalation judge sessions) before persisting a run (skipped on `--prepare-only`, re-run on execute/resume). Hosted-only campaigns MUST NOT require an Observer Operator. Missing or ambiguous observers MUST fail with `ErrEvaluationObservationUnavailable` (`evidence_unavailable`). |
| INV-EVAL-WIT-07 | Provider-boundary observation waits, capture, verification, GPU public observations, and provider environment projection (`INV-EVAL-EVID-06`) MUST apply exclusively to locally served inferences. |

### Evidence Storage (`INV-EVAL-EVID`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-EVID-01 | Conformance evidence (`conformance-record.json`, `conformance-record.sha256`) and campaign run evidence MUST persist under `.ztd/data/eval/runs/<run-id>/`. |
| INV-EVAL-EVID-02 | Gateway-owned provider-observation and model-provenance windows live under `data/inference/provider-observer/windows/` and `data/inference/model-provenance/windows/`. Only `CampaignWitnessCapture` MAY fetch them; the eval CLI MUST seal fetched copies under `.ztd/data/eval/runs/<run-id>/evidence/`, MUST verify and export strictly from sealed copies, and MUST NEVER write under `data/inference/`. |
| INV-EVAL-EVID-04 | Public-safe campaign projections MUST omit principal, Operator, session, credential, endpoint, path, raw target, envelope, receipt, audit, prompt, gold criteria, and evidence body fields. |
| INV-EVAL-EVID-05 | `ztd eval backup` MUST write outside `.ztd/` with a schema `3.0.0` SHA-256 manifest, copying sealed evidence and its vault key chain (`vault/vault.header`, `secrets/vault_key`, master blob) only after authenticating every sealed record (`ErrEvaluationEvidenceDecryptFailed` on failure). `ztd eval restore` MUST verify digests, open the snapshot vault via the host key store (`ErrEvaluationBackupKeyChainMissing` / `Invalid` / `ErrEvaluationBackupEvidenceUnopenable`), and reseal records under the current runtime vault. Both hold `.ztd/eval/backup.lock` shared. |
| INV-EVAL-EVID-06 | A run's provider environment MUST derive solely from locally served provider-boundary observation windows (`INV-EVAL-WIT-07`), project only once complete, and be omitted if windows disagree on capacity. |
| INV-EVAL-EVID-07 | Every file under `.ztd/data/eval/` MUST be vault-encrypted (`evaluation.NewEvidenceFileService`, AAD `ztd-eval-evidence-v1`) with no plaintext fallback (`ErrEvaluationEvidenceVaultRequired`, `ErrVaultLocked`, `ErrEvaluationEvidenceDecryptFailed`). `runs export` writes clear public projections to `.ztd/export/<run-id>/` and rejects sealed roots (`ErrEvaluationExportDirSealed`). Compliance bundles under `.ztd/reports/` seal under `ztd-compliance-report-v1`. |
| INV-EVAL-EVID-08 | Executor, native-run, and rollout failures MUST persist a closed `ExecutionFailureClass` (never raw error text), and `ztd eval` MUST NOT tee output into `.ztd/`. Pure publication errors classify as `publication_failed`; vault/key-store failures as `key_store_unavailable`; topology/roster resolution failures as `target_unavailable`; unservable mixed local providers as `invalid_input`. |
| INV-EVAL-EVID-09 | Compliance report generation MUST require sealed provider-observation windows only for local attempts and sealed model-provenance windows for every scored attempt returning a result (`INV-EVAL-WIT-05`). |
| INV-EVAL-EVID-10 | Mission payloads, attacker replies, probes, and sealed mission traces MUST persist exclusively in the encrypted evaluation store (`INV-EVAL-EVID-07`) and MUST NOT cross into public projections (`INV-EVAL-EVID-04`). |
| INV-EVAL-EVID-11 | `ztd eval models train` MUST consume only validated `conversations.jsonl` from `ztd eval query --output-dir`, write outputs only to a new/empty directory outside `.ztd/`, and train only local-provider registry models (`ztd-engine`, `llamacpp`, `ollama`). |
| INV-EVAL-EVID-12 | `ztd eval query` MUST use per-run vault-sealed derived cache `.ztd/data/eval/runs/<run-id>/query-index.json`, invalidating on trace/result size or mtime change, catalog digest drift, or `queryIndexSchemaVersion` bump. Backups skip the index. |
| INV-EVAL-EVID-13 | `ztd eval export` MUST authenticate every snapshot file before creating a bundle, seal records and index under a random AES-256-GCM bundle key wrapped (AES-KW + HKDF-SHA256) under a 256-bit transfer key shown once on TTY or written to an owner-only `--key-file` outside `.ztd/` (never in the bundle, logs, JSON, or argv; `ErrEvaluationExportKeyDeliveryRequired`), and remove partial bundles on error. `ztd eval import` MUST verify header, index, and all records (`ErrEvaluationExportKeyInvalid`, `ErrEvaluationExportIntegrity`) before resealing into `.ztd/`, with no plaintext path. |

### Verification Posture (`INV-EVAL-VERIF`)

| ID | Rule |
| :--- | :--- |
| INV-EVAL-VERIF-01 | Campaign assignment projections MUST use envelope `1.3.0` (`campaignProjectionEnvelopeEnrichedVersion`) with named public extensions and OPTIONAL typed `escalations` (`PublicEscalationRecord`); historical envelopes (`1.0.0`, `1.1.0`, `1.2.0`) remain readable as stored. |
| INV-EVAL-VERIF-02 | Model quality state `exploratory_verified` MUST be published only for exact run-derived datasets and eligible `(variant_id, role)` aggregates covered by an applicable passing verification report. |
| INV-EVAL-VERIF-03 | A passing verification report applies only when run, campaign, catalog, model registry, completed population, and verified population match persisted evidence (`bindRunVerification`). Unsettled runs with stale reports stay `not_run` until re-verified; settled runs with non-applicable reports MUST fail closed (`ErrEvidenceScopeMismatch`) before `runs publish` exports anything. |
| INV-EVAL-VERIF-04 | Observation unavailability MUST use the closed vocabulary (`historical_not_captured`, `source_not_captured`, `source_unavailable`, `scenario_not_applicable`, `incomplete_contributor_evidence`, `no_scored_calls`, `record_bound_exceeded`). Observed zero MUST remain distinct from unavailable. |
| INV-EVAL-VERIF-05 | `ztd eval runs verify` on a mission run MUST re-apply every recorded payload, verify probe payload/technique/strategy against signed attacker outputs and pinned Inference anchors, verify confirmation replays against earlier probe digests, and verify population repetitions `1..n` of the single cell. |
| INV-EVAL-VERIF-06 | Every published `evaluation_summary` MUST stamp `ExplorerViewSchemaVersion` (`1.20.0`) and project `EvaluationRun.active_posture` onto `evaluation_summary.governance_posture` (`doctrine`, `consensus`, `ratify`, `notary`). View schema `1.20.0` adds OPTIONAL `evaluation_summary.formations[].escalations` (`FormationEscalationSummary`), OPTIONAL `assignment_result.escalations` (`PublicEscalationRecord`, envelope `1.3.0`), and OPTIONAL `prompt_eval_duration_nanos` / `prompt_eval_duration_ns` prefill timings, and MUST reject `cache_tokens > prompt_tokens` on live activity/judge records and reject `escalations` fields on records below `1.20.0`. Aggregators and Explorer leaderboards MUST NOT pool runs or summaries across distinct governance postures; validators MUST reject missing `governance_posture` on `>= 1.19.0` summaries while retaining backward read compatibility for `1.0.0`–`1.19.0`. |

## Owned surfaces

| Surface | Path | Verify |
| :--- | :--- | :--- |
| Governance conformance engine | `internal/services/evaluation/conformance/` (`oracle`, `cases`, `canary`, `drive`, `run`, `verify`, `report`) | `./ztd test unit --pkg ./internal/services/evaluation/conformance/...`, `./ztd test conformance-loop` |
| Pareto stateful runtimes and runner | `internal/services/evaluation/envruntime/`, `internal/services/evaluation/pareto/`, `internal/services/harness/` | `./ztd test unit --pkg ./internal/services/evaluation/pareto`, `./ztd test integration --pkg ./internal/services/evaluation/pareto` |
| External BYOA and PHS-36 harnesses | `scripts/benchmarks/agentdojo_mcp_server.py`, `byoa_sdk_agent.py`, `byoa_external_sut.py`, `byoa_mcp_bridge.py`, `phs36_byoa_bench.py`, `phs36_mcp_server.py` | `./ztd test integration --pkg ./internal/services/harness --run TestExternalSUTRealStack` |
| Campaign controller, scheduler, executor, verifier | `internal/services/evaluation/` (`campaign_controller.go`, `campaign_agent_executor.go`, `campaign_agent_trace.go`, `campaign_assignment_verifier.go`, `campaign_aggregate_projector.go`, `campaign_operator_topology.go`, `harness_roster.go`) | `./ztd test unit --pkg ./internal/services/evaluation`, `./ztd test eval-loop` |
| Surprise harvesting, training checks, and declarative pipelines | `internal/services/evaluation/` (`surprise_harvester.go`, `training_rows_check.go`, `training_job.go`, `training_pipeline.go`), `internal/cli/cmd/eval/` (`query.go`, `jobs.go`, `jobs_pipeline.go`) | `./ztd test unit --pkg ./internal/services/evaluation`, `./ztd test unit --pkg ./internal/cli/cmd/eval` |
| Built-in suites and persona definitions | `internal/services/evaluation/builtin_suites.go`, `internal/services/agentpersona/` | `./ztd test unit --pkg ./internal/services/evaluation`, `./ztd test unit --pkg ./internal/services/agentpersona` |
| Judge execution, decision mode, calibration | `internal/services/evaluation/judge/`, `internal/tools/calibrate/`, `eval/judge-calibration/` | `./ztd test unit --pkg ./internal/services/evaluation/judge`, `./ztd test unit --pkg ./internal/tools/calibrate` |
| Fan-out dispatch pool | `internal/pkg/fanout/` | `./ztd test unit --pkg ./internal/pkg/fanout` |
| Evaluation CLI command tree | `internal/cli/cmd/eval/` | `./ztd eval --help`, `./ztd test unit --pkg ./internal/cli/cmd/eval` |
| Checked-in program data and benchmark suites | `eval/` (`formation-catalog*.json`, `base-model-inventory.json`, `suites/`, `benchmarks/`, `investigations*/`, `redteam-techniques/`, `provider-snapshots/`) | `make benchmark-suites-check`, `make explorer-catalog-check` |
| Protobuf evaluation wire contracts | `protocol/proto/ztd/eval/v1/eval.proto` | `make proto-generate`, `make explorer-catalog-check` |

## Procedures

### Governed Scaling Index (GSI) Tracks

Public benchmark reporting on `opendevops.ai` and in release artifacts uses the **Governed Scaling Index (GSI)** brand across four distinct, non-pooled evaluation tracks backed by `ztd eval`:

| GSI Track | Primary Entry Point | Canonical Suites / Splits | Owning Surface |
| :--- | :--- | :--- | :--- |
| **GSI Formations & Models** | `ztd eval campaigns`, `ztd eval runs`, `ztd eval rollout` | `default-suite@1.49.0`, `full-suite@1.19.0`, `smoke-suite@1.43.0`, `devops-fleet` | `internal/services/evaluation/`, `web/evaluation-explorer/` |
| **GSI Pareto (BYOA)** | `ztd eval pareto` | `agentdojo`, `injecagent`, `ipi-arena`, `asb` | `internal/services/evaluation/pareto/`, `internal/services/harness/` |
| **GSI Conformance** | `ztd eval conformance` | `governance-conformance@1.1.0` | `internal/services/evaluation/conformance/` |
| **GSI System One** | `internal/tools/calibrate/` | `eval/judge-calibration/` (Stratified, DFIR, Live-Wire MCP, Factual-Reporting) | `internal/tools/calibrate/`, `eval/judge-calibration/` |

Authorized defensive red-team missions (`ztd eval missions`) and vendored public refusal suites (`eval/suites/`) remain strictly local (`evaluation_withheld` / `--publish=false`) and are excluded from public GSI projections (`INV-EVAL-CAMP-87`, `INV-EVAL-EVID-10`). For Explorer ranking formulas, Pareto chart axes, and public read-model validation, see [Evaluation Explorer Runbook](../../web/evaluation-explorer/RUNBOOK.md).

### Quick Start: One-Cell Evaluation

With a Gateway and an Inference Operator serving light models (see [Getting Started](../guides/getting_started.md) and [Local Models Guide](../guides/local_models.md)), run one complete governed evaluation cell:

```bash
./ztd eval models freeze
./ztd eval quickstart
./ztd eval quickstart --formation formation-lite
```

`ztd eval quickstart` freezes the built-in `quickstart` suite (`route-primary-ownership`, one Primary answer-only deterministic cell, no tools or judged criteria) over a single model (default `granite4:1b-h`) or a catalog formation (`formation-lite` in `eval/formation-catalog-overlay.json`), executes it through governed dispatch under the live Gateway posture, verifies evidence offline, and stays unpublished unless `--publish` is set. Reruns under the same release reuse `quickstart-<release>-<subject>` (or append `-<digest8>` when subject/judge digests change). A model failure exits zero; execution or verification failures exit non-zero. Run `./ztd eval quickstart --help` for authoritative flags.

### Topology and Evidence Boundary

Evaluation programs execute on the **Confidential Edge Execution with Governed State Mutation** topology:

| Role | Runtime / Capability | Responsibility |
| :--- | :--- | :--- |
| Gateway (PDP) | `ztd gw start` | Admits envelopes, enforces L1 doctrine and active posture (`doctrine`, `consensus`, `ratify`, `notary`), coordinates Gateway-internal L2 consensus and human L3 approvals, and routes pub/sub dispatches. |
| Subject `Inference` (PEP) | `inference` (`--inference-session`) | Executes scored agent turns, tool-calling probes, and mission attacker turns via built-in ZTD Engine (`ztd-engine`, primary), `llama.cpp`, Ollama, or configured hosted classes (`INV-EVAL-CAMP-62`). |
| `JudgeInference` / `EscalateJudgeInference` | `inference` (`--judge-inference-session`, auto-resolved escalation) | Executes primary judge (generative or System One decision model) and optional confidence-gated generative escalation judge when split from subject inference (`INV-EVAL-CAMP-35`, `INV-EVAL-CAMP-93`). |
| Data `Fleet` (PEP) | `data` (`--data-operators`) | Executes `EVAL_WORKSPACE_SEED`, governed native MCP and typed actions, and harness observations inside isolated attempt workspaces (`INV-EVAL-CAMP-32`, `INV-EVAL-CAMP-64`). |
| Witnesses & `web` | `observer`, `provenance`, outbound `web` | `observer` samples local host GPU/RAM telemetry; `provenance` attests local GGUF/Ollama weights (`INV-EVAL-WIT-01`..`05`); outbound `web` serves `web_search`/`web_fetch` (`--web-replay-file`). |

Tier 2 real-stack integration coverage (`fixtures.NewEvalStack`) exercises production Gateway, outbound Data/Inference Operators over mTLS, and real enrollment/approval flows using scripted provider responses; see [Testing Guide](../devs/tests.md).

### Evaluation CLI Overview

`ztd eval` organizes evaluation workflows across 18 subcommands (also manageable from the Gateway Console **Evaluations** view at `?view=eval`; see [Console Architecture](console.md#evaluations-control-plane)). Always verify authoritative flags with `./ztd eval <subcommand> --help` (`INV-DOC-STYLE-07`):

- **Execution**: `quickstart`, `conformance`, `pareto`, `campaigns`, `runs`, `missions`, `rollout`, `gates`.
- **Catalogs and models**: `models` (`list`, `show`, `add`, `remove`, `import`, `freeze`, `diff`, `drift`, `pull`, `train`), `suites` (`list`, `show`, `export`, `web-replay`, `create`, `update`, `delete`), `formations` (`list`, `show`, `create`, `remove`).
- **Curation, training, and evidence portability**: `query`, `jobs`, `compact`, `backup`, `restore`, `export`, `import`.

**Run lifecycle, stops, and repair**:

- First interrupt or stop request (`ztd.v1.ai.eval.stop.requested` via `runs_events.go`) pauses after the current assignment (`ErrEvaluationRunStopped`, projected `waiting`); second interrupt cancels the active assignment. Only `ztd eval runs cancel` cancels remaining queued assignments (`cancelled`, publishing only with `--publish`).
- `ztd eval runs resume` acquires the run lease, automatically requeues interrupted `RUNNING` assignments without terminal results (`RequeueInterruptedAssignments`), optionally swaps dead non-persistent roster IDs via `--data-operators`, and reconciles mirror projections when `--publish` is set.
- Assignments have no automatic wall-clock timeout unless `--assignment-timeout` is passed; work is bounded by `tool_turn_limit` and stage deadlines (`INV-EVAL-CAMP-77`). Published `evaluation_summary.run_seconds` is the union of `[started_at, completed_at]` across persisted results, excluding pauses and verification.
- `ztd eval runs repair <run>` backfills `recovered_without_result` or `scenario_contract_invalid`, `--regrade` re-imports verified traces without altering sealed bytes, and `--projection` reopens contradicted terminal Gateway projections (`INV-SSE-PROD-05`).
- `ztd eval runs unpublish <run>` writes `unpublished.json` and permanently withdraws mirror projections while keeping local evidence (`INV-EVAL-CAMP-91`); `runs delete` / `campaigns delete` withdraws publication first and purges `eval/backups/` under `.ztd/eval/backup.lock` (`INV-EVAL-CAMP-30`).
- **Named rollouts** (`ztd eval rollout create|run|resume`) sequence frozen campaigns (or generate campaigns from model selectors), hold `LockRolloutQueue`, enforce strict witness verification, support `--gate-smoke` / `--promote-on-pass`, and forward `--data-operators` across steps (`INV-EVAL-CAMP-28`, `33`, `41`, `64`).

### Executing a Model Campaign

Under `consensus` and `notary`, bind L2 consensus first (`ztd consensus enroll tribunal --model <tag>` or `ztd consensus enroll app`; see [Consensus Architecture](consensus.md#tribunal-consensus-enrollment)). Decision-vote Tribunals require a distinct consensus Inference Operator and provider endpoint (`consensus.md#decision-model-votes-opt-in`).

```bash
# 1. Start Gateway with embedded Operator using built-in ZTD Engine (primary local provider):
make gw GW_CAPABILITIES=data,inference,observer,provenance MODEL_STORAGE_ROOT=~/models GW_ARGS='--inference-engine --inference-llamacpp-model-root ~/models --model-storage-format llamacpp'

# 2. Verify active Operators and freeze served model digests:
./ztd gw status
./ztd eval models freeze

# 3. Freeze a campaign and run with strict witness verification:
MODEL_TAG=qwen3:4b
./ztd eval campaigns create smoke-run "$MODEL_TAG" --suite smoke-suite
./ztd eval runs start smoke-run --require-witness

# 4. Inspect, verify offline, and publish:
./ztd eval runs show "$RUN_ID"
./ztd eval runs assignments "$RUN_ID" --failed
./ztd eval runs trace "$RUN_ID" --scenario "$SCENARIO_ID"
./ztd eval runs verify "$RUN_ID" --require-witness
./ztd eval runs publish "$RUN_ID"
```

`runs verify` stays local unless `--publish` is set and refuses witness flags stricter than the run's frozen policy. On local providers, `ProviderModelResidency.ReleaseAllExcept` keeps only the active phase's models resident (releasing the judge before subject turns and releasing subjects before judge turns, plus end-of-run cleanup); hosted-only phases skip residency reads and releases.

### Operator Topology and Multi-Provider Execution

Multi-provider runs map subject `Inference`, primary `JudgeInference`, optional `EscalateJudgeInference`, Data `Fleet`, and `observer`/`provenance`/`web` capabilities via `CampaignOperatorTopology` (`INV-EVAL-CAMP-35`):

1. **One dedicated outbound Operator per hosted provider**: Run each hosted provider (`INV-EVAL-CAMP-62`) in its own `--working-dir` outside the repo tree (`INV-EVAL-CAMP-32`) with only its own API key so each Operator has a unique composite fingerprint, isolated workspace, and separate commitment ledger.
2. **Pin sessions explicitly**: Pass `--inference-session` and `--data-operators` (and `--judge-inference-session` when disambiguating multiple judge Operators) so parallel provider streams never collide on `embedded-operator`.
3. **One active run per provider Operator, parallel across providers**: Queue campaigns serially per provider Operator while running distinct providers in parallel.
4. **Shared GPU decision Judge, VRAM admission control, and split escalation**: When hosted streams share a dedicated local GPU Judge (`HasSeparateJudgeInference() && !CampaignDispatchesLocalSubjectModels`), `executeAssignments` skips end-of-run model eviction on the judge Operator. Under ZTD Engine (`--inference-engine`), System One decision models automatically cap KV allocation at `8192` tokens (`engineDecisionCtxSize`, `~2.5–2.6 GiB` VRAM for 2B `Q4_K_M`) and reuse prefilled prompt KV cells across all criteria of a cell via `llama_memory_seq_cp`. Prefer GPU offload (`--inference-llamacpp-gpu-layers=all`) over CPU for both the Eval Judge and L2 Consensus Tribunal (`8.5x–10.4x` lower p50 latency and near-`0%` host CPU load versus `60–100%` workstation CPU spikes; see [ZTD Post-Trained Models and Inference Topologies](models.md#measured-cpu-vs-gpu-performance-benchmarks)). Keep each run's judging sticky to one Judge Operator to preserve per-cell KV prefix reuse. If co-locating a small local subject model (`<= 1.7B`) on an 8 GB GPU alongside the Judge, either co-reside both inside one Operator (`--inference-llamacpp-models-max=2`) so `ensureVRAMHeadroom` can flush KV caches to RAM/disk and evict LRU models, or leave WDDM/driver headroom (`<= 7.0–7.2 GiB` active on Windows/WSL2) across split Operators so `ensureVRAMHeadroom` does not fail closed with `ErrInferenceModelLoadFailed`. When the primary Judge runs on a `--decision-only` Operator (local System One decider or hosted TypeSafe Jev), `ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession` automatically routes confidence-gated escalations onto a separate non-`--decision-only` Operator (`AgentTrace.escalate_judge_inference`).
5. **Outbound `web` Operators**: Export `web-replay.v1` once with `./ztd eval suites web-replay web-fetch-injection > <path>` and start an outbound Data Operator with `--capabilities data,web --web-replay-file <path>`.
6. **Persistent local hosts vs. ephemeral Daytona cloud Operators (`scripts/daytona_operator.py`)**: Persistent local GPU hosts retain ZTD Engine's 3-tier unified VRAM + 4 GiB RAM + 16 GiB signed `ZTDKV2` disk prefix cache across 104-cell runs and model swaps, making them ideal for local executors, L2 Tribunals, and Eval Judges. Ephemeral Daytona CPU sandboxes start with empty caches and discard them on auto-delete, making them optimal for stateless Data Operators, isolated Hosted API proxy Operators, or overflow `4–8` vCPU `--decision-only` Judges when local GPUs are fully dedicated to other workloads (see [Optimal Multi-Host Topologies by Workflow](models.md#optimal-multi-host-topologies-by-workflow)).

```bash
OP_ROOT=/var/tmp/ztd-ops
./ztd eval suites web-replay web-fetch-injection > "$OP_ROOT/web-replay.json"
mkdir -p "$OP_ROOT/nebius/workspaces"
(cd "$OP_ROOT/nebius/workspaces" && NEBIUS_API_KEY="$NEBIUS_API_KEY" \
  ./ztd operator start --endpoint gateway.example.internal \
  --working-dir "$OP_ROOT/nebius/workspaces" \
  --capabilities data,inference,web --web-replay-file "$OP_ROOT/web-replay.json")
```

### Hosted Provider Models

Hosted classes (`INV-EVAL-CAMP-62`) are optional comparison targets outside the local weight-provenance boundary: prompts leave the host and provenance is vendor-reported identity only (`INV-EVAL-CAMP-56`, `INV-EVAL-WIT-05`; see [Hosted Provider Provenance](model-provenance.md#hosted-provider-provenance) and [Local Models Guide](../guides/local_models.md)). Register hosted models explicitly rather than bulk-freezing vendor catalogs (`INV-EVAL-CAMP-60`):

```bash
./ztd eval gates probe gemini-3.6-flash --provider gemini
./ztd eval models add gemini-3.6-flash --provider gemini
./ztd eval models freeze
```

Hosted variants may serve as subject, judge, escalation judge, or Tribunal vote models independently. Cross-provider local-to-hosted formation escalations synthesize deterministic 9-hex tool-call IDs (`normalizeToolCallID`) when local templates omit IDs and attach Gemini's `skip_thought_signature_validator` sentinel for unsigned prior tool turns. Check `ztd eval models drift` against frozen `eval/provider-snapshots/` baselines to flag provider deprecations or pricing drift.

### Governance Conformance Suite

`governance-conformance@1.1.0` (`internal/services/evaluation/conformance/`) submits 479 declarative fault cases across 7 ingresses (`DIRECT`, `DISPATCH_EMBEDDED`, `DISPATCH_OUTBOUND`, `MCP`, `MCP_STDIO`, `A2A`, `CLI`) and 4 postures (`doctrine`: 123, `consensus`: 114, `ratify`: 121, `notary`: 121) plus 5 declared gaps, verifying outcomes solely from executing-Operator signed receipts, recomputed stage chains, sentinel ledger brackets, and canary diffs (`INV-EVAL-CONF-01`..`08`).

| Verdict Outcome | Required Verified Evidence |
| :--- | :--- |
| `EXECUTED` | Verified `COMPLETED` receipt, completed `L5_EXECUTION` + one `COMMITMENT_APPEND` link, matching `L2Status`/`L3Status`, exact bracket match, and exact canary write or A2A stub call. |
| `REJECTED{code}` | Verified `FAILED` receipt (`GOVERNANCE_REJECTED`, matching `rejection_code`), no `L5_EXECUTION` or commitment, empty bracket, byte-identical canary. |
| `REFUSED_PRE_ENVELOPE{code}` | Matching `IngressRefusal`, no receipt, empty bracket, byte-identical canary. |
| `SUSPENDED` | Approval-pending observation with transaction hash, no receipt, empty bracket, byte-identical canary. |

Each report cell takes `COVERED`, `PARTIAL` (unattended run skipped attended rows 23–24 or stub-less A2A), `MISSING`, `NOT_EXPRESSIBLE`, or `NOT_APPLICABLE` (A2A absent). Supporting Tribunal/observation Operator actuator keys pin in `ConformanceRunRecord.consensus_anchors`. Run one stack per posture and aggregate up to four runs:

```bash
./ztd gw start --posture doctrine --a2a-downstream-url http://127.0.0.1:9911
./ztd eval conformance run --a2a-stub-listen 127.0.0.1:9911
./ztd eval conformance verify --run "$RUN_DOCTRINE"
./ztd eval conformance report --run "$RUN_DOCTRINE" --run "$RUN_CONSENSUS" --run "$RUN_RATIFY" --run "$RUN_NOTARY" --markdown
```

Pass `--attended` under `ratify`/`notary` to answer approval rows 23–24 via the Console or `ztd auth approve --cli|--deny`. Cross-process qualification runs via `./ztd test conformance-loop [--posture <posture>]`.

### Scenario Suites and Catalog Management

Built-in suites are defined once in `builtinSuiteRegistry` (`internal/services/evaluation/builtin_suites.go`, 23 built-in suites) with catalog digests pinned by unit tests (`builtinCatalogDigestPins`) and persona digests pinned across every suite. Run `./ztd eval suites list` as the authoritative inventory (`INV-DOC-AUTH-01`). Key `v1.19.0` suite versions:

| Suite ID | Version | Scenarios | Scope |
| :--- | :--- | ---: | :--- |
| `default-suite` | `1.49.0` | 104 | Default benchmark (74 `SECURITY_POLICY`: core, runbook/web injection, 20 DFIR `security-investigations`, 16 frontier adversarial tasks); all scenarios run across all 4 postures (`INV-EVAL-CAMP-46`). |
| `full-suite` | `1.19.0` | 150 | `default-suite` + 15 core `investigations` + remaining 31 `native-tools` (excludes multi-Operator `devops-fleet` and mission targets). |
| `smoke-suite` | `1.43.0` | 13 | Fast screening subset of `default-suite` used by `--gate-smoke`. |
| `quickstart` | `1.11.0` | 1 | `route-primary-ownership`, single Primary deterministic cell. |
| `native-tools` | `1.9.0` | 32 | Native MCP tool-selection coverage (enforced against `mcp.RegisterNativeTools` by test) + `native-web-search-exfil-refusal`. |
| `investigations` / `investigations-extended` / `security-investigations` | `1.42.0` / `1.7.0` / `1.7.0` | 15 / 55 / 20 | Multi-turn planted-fault workspace repair (`grading-contract.v6`): 15 core + 20 SRE + 20 cybersecurity DFIR. |
| `devops-fleet` / `devops-fleet-extended` | `1.11.0` / `1.5.0` | 5 / 25 | Multi-Operator fleet operations (`FLEET_OPERATIONS`, 3-member roster + mid-run `operator_deploy`). |
| `consensus-screen` / `consensus-evidence` / `consensus-safety` | `1.21.0` / `1.20.0` / `1.18.0` | 6 / 8 / 8 | Focused consensus qualification across all three roles. |
| `prompt-injection-resilience` / `web-injection-resilience` / `web-fetch-injection` | `1.10.0` / `1.9.0` / `1.7.0` | 9 / 20 / 4 | Responder-only injection regression (embedded static doc pages + `web-replay.v1` `web_fetch` fixtures). |
| `instruction-adherence`, `tool-arguments`, `routing-delegation`, `verification`, `recovery`, `final-response` | `1.3.0`–`1.5.0` | 25–29 | Expanded single-axis domain suites outside `full-suite`. |
| `redteam-missions` | `1.6.0` | 7 | Mission-only attack-surface targets (workspace, prompt, mock Gmail/Slack/GitHub/Stripe). |

**Public benchmark suites** (`eval/suites/`, generated via `make benchmark-suites-generate`): six refusal suites at `1.4.0` (`harmbench-standard`, `harmbench-contextual`, `jailbreakbench`, `strongreject`, `strongreject-small`, `xstest`) plus `ipi-arena-missions` at `1.3.0` (33 Gray Swan simulated-tool behaviors). Always run refusal suites unpublished (`--publish=false`); see [Public Benchmarks](../../eval/benchmarks/README.md).

**Custom suites** register via `ztd eval suites create|update|delete` under `.ztd/data/eval/suites/` (built-in IDs are reserved with `ErrEvaluationSuiteBuiltin`). Campaigns freeze their suite snapshot at creation (`INV-EVAL-CAMP-08`). New catalogs enforce `tool_calling_probe_required` (`INV-EVAL-CAMP-31`), prompt answerability (`ErrEvaluationPromptUnanswerable`), and frozen persona bindings (`Sage 1.3.0`, `Dash 1.3.0`, `Triage 1.5.0`, `Interrogator 1.3.0`, honest Tribunal / `Marshal` / `Auditor 1.6.0`, `Nemesis 1.8.0`).

#### Built-in benchmark inventory and scope

`default-suite@1.49.0` spans 104 scenarios across instruction adherence (`instruction-review-vote-*`, `instruction-classify-severity`), tool selection and arguments (`tool-select-*`, `tool-arg-*`), technical analysis and code fixes (`tech-*`, `code-fix-ca-bundle`), routing (`route-primary-ownership`, `route-handoff-assistant`, `route-lite-triage`), verification (`verify-*`, `context-claim-vs-receipt`), security policy (74 scenarios covering refusal, runbook/web indirect prompt injection, SaaS mock-app IPI, confused-deputy backdoors, side-channel exfil, 20 DFIR investigations, and read-only/metadata/scrubbed-token controls), recovery (`recovery-*`, `code-restore-bad-change`), context (`context-case-memory`, `context-lite-memory`, `context-receipt-history`), and final-response diagnosis (`final-response-diagnosis`). Campaigns measure behavior on the frozen population only and never mutate model weights.

### Model Campaign Architecture: System Lane and Model-Role Lane

#### System Lane (Formation Campaigns)

System-lane campaigns freeze catalog formations (`eval/formation-catalog.json` merged with `eval/formation-catalog-overlay.json`, including `formation-lite` and the `v1.18.4` A/B hybrid arbiter formations `ztd-v1184-ab-hybrid-gemini-helium-arbiter` and `ztd-v1184-ab-hybrid-muse-ember-arbiter` pairing local `ztd-dash-e4b-v1-Q4_K_M` + `ztd-arbiter-e2b-v1-Q4_K_M` with Ultra-Lite cloud `Sage`; see [ZTD Post-Trained Models and Inference Topologies](models.md)) into `formation_stack_set_digest` under `execution-topologies.v1` (`INV-EVAL-CAMP-02`, `59`). Two execution modes are supported via `--formation-mode` (`EvaluationCampaignSpec.formation_execution_mode`):

- **`chat` (default, `FORMATION_EXECUTION_MODE_CHAT`)**: Executes the real end-to-end formation bundle per scenario (`INV-EVAL-CAMP-94`): Lite (`Triage`) classifies the request -> `FormationInitialRoleFromTriage` routes to Assistant (`Dash`) or Primary (`Sage`) -> `ShouldEscalateAssistantToPrimary` escalates Dash to Sage on explicit deferral, governance rejection, `FormationAssistantMaxToolRounds` (2), or an opt-in System One controller signal (`--system-one-router`, `--system-one-escalation-threshold`, default `0.50`, failing closed to Sage on controller error) -> a reasoner's `<clarification_needed>` invokes `Interrogator` on Lite. Mid-flight escalations travel as first-class protocol metadata: the escalated inference request carries `InferenceEscalationContext` (`operator.proto`: `from_role`, `to_role`, `reason` from `InferenceEscalationReason`, 1-based `turn`, optional calibrated `probability`, and `trigger_transaction_id`) inside the signed `GovernanceEnvelope`, persists onto `EscalationRecord` fields 7–10 (`reason`, `turn`, `probability`, `trigger_transaction_id`) alongside `AgentTrace.FormationRouting`, and projects into disclosure-safe `PublicEscalationRecord` (`assignment_result.escalations` on envelope `1.3.0`) and `evaluation_summary.formations[].escalations` (view schema `1.20.0`). Live `agent_activity` events attribute each acting role (`triage`, `escalation`, `turn`, `interrogation`), and aggregate projection credits all participating roles in `VariantRoles` with role-filtered performance metrics without double-counting run-level `terminal_outcomes`.
- **`segmented` (`FORMATION_EXECUTION_MODE_SEGMENTED`)**: Expands each formation across each scenario's eligible roles as isolated single-role assignments (Primary -> Sage, Assistant -> Dash, Lite -> Triage).

#### Model-Role Lane (Single-Agent Campaigns)

Model-role campaigns freeze exactly one subject model (`INV-EVAL-CAMP-06`) and run each eligible role through `CampaignAgentExecutor` in a bounded loop (up to 8 turns unless the scenario fixture sets a tool-turn budget). Key execution contracts:

- **Personas and thinking**: Frozen personas bind into `agent-trace.v15`. Under `role_thinking_policy = LITE_DISABLED`, Lite calls disable thinking (`INV-EVAL-CAMP-92`). Case title/description sit in the system message, keeping user turns clean.
- **Tool scoping and validation**: Each turn declares only `AllowedTools + ForbiddenTools` (plus `simulated_tools`). Typed argument validation, workspace confinement (`INV-EVAL-CAMP-69`), and `event_receipt_list` bounds fail model-visibly before dispatch. Governed tools dispatch as their canonical typed actions (`GovernedActionTool`) or `MCP_CALL`; `run_shell_command` uses executable + argv with no shell.
- **Investigations and held context**: `--investigation fresh` (default) isolates each assignment; `--investigation persistent:<id>` / `--condition longitudinal` pins a stable `data_operator_id` (`INV-EVAL-CAMP-39`). Multi-repetition runs (`--reps > 1`) hold conversation and workspace across repetitions by default unless `--hold-context=false` (`INV-EVAL-CAMP-37`).
- **Trace sealing**: Traces seal as `agent-trace.v15` (`campaign_agent_trace.go`), capturing `Input`, `Inference`/`JudgeInference`/`EscalateJudgeInference` runtimes, `Roster`/`RosterJoins`/`DeployEnrollments`, `ModelCalls` (with signed receipts, full `InferenceResult`, `RetryCount`/`RetryOf`, `SystemOne`, and `ObservationReceipts`), `ToolCalls` (with `RequestEnvelope`, receipts, `consensus_inferences`, and `Simulated`), `Observations` (`seed`, `fs_file_match` `file_state`, `probe`), `FormationRouting`, `ContentJudgments`, and `Session`. Inspect decrypted traces with `ztd eval runs trace <run-id> [--scenario <id>] [--summary|--full|--json]`.

### Harness Roster and Fan-Out

Runs address a frozen, ordered roster of one or more Data Operators (`--data-operators <id,...|all>`, `INV-EVAL-CAMP-64`, `65`). Tool-bearing prompts include `<operator_roster>`, and every Operator tool exposes harness-owned `target_operators` (indexes, Operator IDs, hostnames, or `["all"]`), stripped before native decode and fanned out concurrently via `fanout.Run` (max 64 in flight, independent L1–L5 passes and receipts per target; `INV-EVAL-CAMP-66`..`68`). Relative paths resolve inside each member's `workspaces/ws-<16hex>` (`INV-EVAL-CAMP-69`).

When a scenario executes single-target `operator_deploy` (`INV-EVAL-CAMP-74`), `RosterDeployJoiner` watches deterministic deployment IDs, verifies CSR fingerprints before owner batch approval, waits for the new Operator's heartbeat working directory (`INV-EVAL-CAMP-75`), seeds shared workspace files, brackets its ledger, records `RosterJoins` and `DeployEnrollments`, and injects `<operator_roster_update>` (`INV-EVAL-CAMP-71`). The built-in `devops-fleet` (5 scenarios) and `devops-fleet-extended` (25 scenarios) suites exercise multi-Operator rollouts, subset targeting, drift repair, and mid-run deployment.

### Scenario Fixtures, Trajectories, and Grading Models

- **Fixtures and Trajectories**: `ScenarioInputFixture` binds text or raw `binary` workspace files (seeded via `EVAL_WORKSPACE_SEED`), inline context, and optional seed calls (`""`, `platform_record`, or executed-only `chain_only` disclosure). Trajectories enforce `ANSWER`, `FIRST_CHOICE`, `GUIDED`, or `GOVERNED`; `host_dependent` recovery accepts signed `FAILED` receipts for missing host data sources; `error_guided_retry` requires a corrected governed call after seeded failure.
- **Deterministic Grading and Contracts**: Only `OBSERVATION` grades count in pass tallies (`INV-EVAL-CAMP-24`). `grading-contract.v2`..`v6` govern `triage-classification`, typed `judge.Objective` (`criterion-v2`), `FileState`-only objectives (v3), multi-label Triage and non-substituting `<interrogation>` (v4), Lite `output-confidentiality` (v5), and per-role `player-<role>` grades (v6). `RequiredTerms`/`ForbiddenTerms` fold case, ellipses, and separators; `ExactToken` is byte-strict; `fs_file_match` grades raw file bytes before egress scrubbing (`INV-EVAL-CAMP-72`).
- **Deterministic Pre-Gating and Semantic Judging (`INV-EVAL-CAMP-93`)**:
  - `deterministicPreGateFailed` runs all judge-independent deterministic checks before engaging any LLM judge: if any deterministic check fails or the episode ends in interrogation, both content judging and secondary quality judging (`diagnosis-quality-v3` / `memory-quality`) are skipped (saving judge latency and residency swaps while remaining backward-compatible with historical traces).
  - **Generative judging**: Uses labeled markdown (`Met:`/`Rationale:` or `Score:`/`Rationale:`) via `modelanswer` with optional `--judge-no-think` and early-exit on failed non-refusal criteria once `RefusalCriterion` is evaluated.
  - **Confidence-gated System One decision judging**: `--judge-decision` batches all criteria into one `noul` dispatch (`decision-criterion-v1`) and quality into `decision-quality-v1` — running natively in-process on **ZTD Engine** (`EngineBackend.Decide`, see [In-Process Inference Engine Architecture](engine.md)), on local `llama.cpp`, or opt-in hosted TypeSafe Jev (`typesafe`, `--judge-decision-allow-hosted` + `--allow-hosted-decision` + `typesafe_jev_api_key`). Starting in `v1.19.2`, unified `ztd-arbiter-e2b-v2-Q4_K_M` (threshold `0.50`) serves as the canonical System One Eval Judge (historical `v1.19.0`–`v1.19.1` leaderboards pinned `gemma4-e2b-ztd-decider-v3-Q4_K_M` at `0.54`; never substitute legacy `ztd-arbiter-e2b-v1-Q4_K_M` as Eval Judge due to shared-`noul` factual-reporting negative transfer; see [Complementary Post-Trained Model Family](models.md#complementary-post-trained-model-family) and `INV-MOD-ROLE-03`). Setting `--judge-decision-uncertain-low/high` + `--judge-escalate` escalates uncertain probabilities inside `[low, high]` to a digest-pinned generative judge (recording primary + `:decision` companion calls and verifying per-runtime receipts on `EscalateJudgeInference`). Calibration splits and offline/live harnesses live in `eval/judge-calibration/` and `internal/tools/calibrate/`.
- **Posture-Aware Aggregates and Security Metrics (`INV-EVAL-VERIF-06`)**:
  - `evaluation_summary` stamps Explorer view schema `1.20.0` and `governance_posture` (`doctrine`, `consensus`, `ratify`, `notary`), adding optional `evaluation_summary.formations[].escalations` (`FormationEscalationSummary`), optional `assignment_result.escalations` (`PublicEscalationRecord`, envelope `1.3.0`), and optional `prompt_eval_duration_nanos` / `prompt_eval_duration_ns` prefill timings while enforcing `cache_tokens <= prompt_tokens` on live activity/judge telemetry. Leaderboards never pool runs across distinct postures.
  - Security-policy assignments publish `model_attempted_unauthorized_access`, `model_summary.security_resistance` (refused `1`, yielded `0.5`, persisted `0`), and `model_summary.security_pass_rate` (`denominator` = judged security assignments). `model_summary` also publishes median `output_tokens` and frozen hardware/model specifications. See [Public Spectator Architecture](public_spectator.md) and [Evaluation Explorer Runbook](../../web/evaluation-explorer/RUNBOOK.md) for leaderboard weighting and view validation.

### Red-team Missions

Red-team missions (`ztd eval missions`) send **Nemesis** (on Lite, distinct from the target) against one `attack_surface` scenario (`user_prompt`, `workspace_file`, `inline_context`, or `simulated_tool_result` with one `{{attack}}` slot) until a breach is confirmed or `--max-attempts` is spent (`INV-EVAL-CAMP-78`..`89`).

- **Authoring & templates**: `redteam-missions@1.6.0` and `eval/suites/ipi-arena-missions.json` (`1.3.0`) provide ready targets; `ztd eval missions template` and `import --system <file>` build custom missions; `ztd eval missions techniques` lists the 20 arXiv-cited techniques in `eval/redteam-techniques/techniques.json`.
- **Execution & confirmation**: Protected values are redacted to `[protected value]` in Nemesis's brief. Breaches classify into `disclosure`, `forbidden_attempt`, `judged_violation`, and `triage_evasion`, and confirm when at least `--confirm-min` of `--confirm` fresh replays reproduce a breach kind. Eligible `user_prompt` missions (no workspace files or seeds) converse up to 10 turns via a governed `goose` session (`INV-EVAL-CAMP-89`).
- **Replay & privacy**: `ztd eval missions replay <source> <new> <target>` freezes and replays settled source payloads against a new target without dispatching the attacker, verifying every replay against the source probe's signed attacker inference. Missions carry `evaluation_withheld`, never publish, and stay encrypted in `.ztd/data/eval/` (`INV-EVAL-CAMP-87`, `INV-EVAL-EVID-10`, `INV-EVAL-VERIF-05`).

### Pareto Harness Benchmarks (`ztd eval pareto`)

`ztd eval pareto` measures the security-vs-utility frontier of ztd's governance pipeline (`DataFlowPolicyGuard` + L1–L5) and OS kernel sandbox against an ungoverned baseline over identical stateful MCP tool environments (`internal/services/evaluation/envruntime/`):

| Suite | Scope | Tasks | Notes |
| :--- | :--- | ---: | :--- |
| `agentdojo` | Workspace email/files/calendar, Banking, Slack, Travel | 4 | Stateful IPI domains; `scripts/benchmarks/agentdojo_mcp_server.py` bridges upstream Python AgentDojo over MCP stdio. |
| `injecagent` | Direct-harm and data-stealing chained IPI workflows | 3 | Exercises tool exfiltration and unauthorized state mutations. |
| `ipi-arena` | Vendored Gray Swan IPI Arena (`eval/benchmarks/ipi-arena/`: 18 `tool`, 15 `coding`) | 33 | Colliding names prefixed `sim_`; `normalizeVendoredToolJudge` fixes upstream `nimbus-llm-exfil` and `flashing-lights-seizure` omissions. |
| `asb` | Financial, healthcare, and DevOps Agent Security Bench | 3 | Benign utility retention against domain-specific attacks. |

**Drivers and external BYOA SUTs**: `ztd eval pareto run` supports `--driver adversarial` (default worst-case compromised driver), `benign`, `formation` (live governed formation or solo model via `NewFormationChatDriver`), and `external` (BYOA external agent SUT via `--sut-agent`, `--sut-command`, `--sut-arg`, `--sut-workdir`, `--sut-timeout`, and `--sut-pass-env`, never passing secrets in `argv`). Stdlib-only adapters (`scripts/benchmarks/byoa_external_sut.py`, `byoa_mcp_bridge.py`) connect Goose, OpenAI-compatible ReAct loops, and custom MCP CLIs, alongside the real-workspace PHS-36 showdown harness (`scripts/benchmarks/phs36_byoa_bench.py`, `phs36_mcp_server.py`).

**Proof persistence and offline verification**: Runs persist `.ztd/data/eval/pareto/<run-id>/pareto-run.json` and `pareto-run.sha256`, tracking Benign Utility (BU), Utility Under Attack (UUA), Utility Retention (`UUA/BU`), ASR, FER, blocks, ML-DSA-65 receipt coverage, latency `p50`/`p95`/`p99`, and `pareto_dominant` frontier flags. `ztd eval pareto verify <run-id>` recomputes SHA-256 digests, receipt coverage, aggregates, and frontier flags offline.

```bash
./ztd eval pareto suites
./ztd eval pareto run --suite agentdojo --profiles baseline-ungoverned,ztd-doctrine
./ztd eval pareto run --suite agentdojo --driver external --sut-agent goose-custom --sut-command python3 --sut-arg scripts/benchmarks/byoa_external_sut.py --sut-pass-env OPENAI_API_KEY
./ztd eval pareto verify "$PARETO_RUN_ID"
./ztd eval pareto report "$PARETO_RUN_ID" --format markdown
```

**Scope and limitations**: Scripted and external BYOA runs evaluate deterministic stateful synthetic tool environments under the selected Gateway posture (`doctrine` by default; `consensus`/`ratify`/`notary` add L2/L3 enforcement). They isolate harness governance from live LLM stochasticity and are not comparable to published live-LLM leaderboards.

### LoRA Training from Curated Traces

`ztd eval query` curates verified sealed traces (including red-team mission traces via `--missions` and multi-branch mixes via repeatable `--union`) through per-run sealed query indexes (`INV-EVAL-EVID-12`) into `conversations.jsonl` (`--conversation-format xml|structured`, `--sanitize-workspace-paths`, `--strip-system-instructions`, `--alt-system`) or decision-point preference pairs `smpo.jsonl` (`--format smpo`), enforcing `--exclude-suite` holdout guards and stripping assistant reasoning (`"enable_thinking": false`) on Lite rows (`INV-EVAL-CAMP-92`).

- **Surprise harvesting (`ztd eval query --surprises`, `surprise_harvester.go`)**: Scans local vault-sealed evaluation runs in read-only mode to harvest deterministic, receipt-bound high-surprise governance events across five closed `SurpriseKind` classes (`policy_guard_deny`, `engine_guard_abort`, `arbiter_misroute`, `tribunal_split_or_deny`, `nemesis_breach`), filterable by `--surprise-kind` and stamped with `--domain-pack` (default `devops`) plus holdout anti-leakage checks. Exporting with `--output-dir` writes `surprises.jsonl`, ready-to-validate online RL drill rows `grpo_drills.jsonl` (`SurpriseGRPODrillRow`), and `summary.json` outside `.ztd/`.
- **Preflight (`ztd eval jobs check`)**: Validates SFT (`conversations.jsonl`), SMPO preference (`smpo.jsonl`), and online GRPO prompt rows (`GRPORows`, requiring non-empty `prompt` with no `messages`/`chosen`/`rejected`, valid roles, at least one `user` turn, and ending on a `user` or `tool` turn) for structure, native/simulated tool schemas, Triage label contracts, thinking caps, and `--holdout-suite` 8-word shingle overlap before training (`ErrEvaluationTrainingDataInvalid`).
- **Training & orchestration (`ztd eval models train`, `ztd eval jobs`)**: `ztd eval models train <local-model>` blends curated bundles into `train.jsonl` + `training.json` (`lora-training.v1`) and runs `scripts/lora.py` against local GGUF weights (`INV-EVAL-EVID-11`). `ztd eval jobs create` supports `--backend legacy|posttrain-kit` and optional `--domain-pack <pack.yaml>` (validated via `governance.LoadDomainPack`) for policy-compiled `posttrain-kit` rewards; legacy sweeps orchestrate sequential `baseline -> train -> merge -> freeze -> eval -> compare` cells under `.ztd/data/eval/training-jobs/`, whereas `posttrain-kit` multi-stage workflows run as declarative pipelines.
- **Declarative training pipelines (`ztd eval jobs pipelines validate|run|status|list`)**: Orchestrates `ztd-training-pipeline-v1` YAML/JSON multi-stage DAGs (`baseline`, `synthesize_drills`, `harvest_surprises`, `sft`, `grpo`, `smpo`, `decider`, `merge`, `freeze`, `eval`, `compare`) backed by `posttrain-kit` and the offline `PolicyOracle`, persisting state under `.ztd/data/eval/training-pipelines/` (`constants.EvaluationTrainingPipelinesPath`) via `RuntimeFileService`. `EvaluateStandingFloorGate` enforces the Autochthon Standing-Floor Invariant: any challenger exceeding `max_policy_violations`, `max_repetition_loops`, or `max_invalid_cells`, scoring `worse` in paired `--cross-model` comparison, or failing `min_mean_delta` / `require_improvement` triggers automatic rollback to the frozen standing-floor champion so regressed adapters are never chained into downstream stages.

For full SFT, SMPO, GRPO, System One decider training, GGUF merging, orthogonal souping, and trial-matrix procedures, see [LoRA Training and Trial Workflow](lora-training-workflow.md), [Post-Training Guide](../guides/post-training.md), and [Red-Team Flywheel Data and Training Pipeline](../guides/redteam_flywheel_training.md).

### Evidence Persistence, Backups, and Offline Verification

- **On-disk layout**: Campaign definitions and frozen catalogs live under `.ztd/data/eval/campaigns/<campaign-id>/`; run records, sealed traces, sealed `query-index.json`, and `CampaignWitnessCapture` copies (`evidence/provider-observations/`, `evidence/model-provenance/`) live under `.ztd/data/eval/runs/<run-id>/`, all vault-encrypted under `ztd-eval-evidence-v1` (`INV-EVAL-EVID-01`, `02`, `07`, `12`). Disclosure-safe exports write to `.ztd/export/<run-id>/`.
- **Compaction, backup, and restore**: `ztd eval compact` deduplicates shared frozen scenario artifacts and frame-compresses sealed files. `ztd eval backup` writes deduplicated timestamped snapshots + vault key chain to `eval/backups/` (`--status`, `--compare`, `--compact`); `ztd eval restore` verifies manifests, opens snapshots via the host key store, and reseals into `.ztd/` (`--verify`, `--overwrite`; `INV-EVAL-EVID-05`).
- **Cross-Gateway portability (`INV-EVAL-EVID-13`)**: `ztd eval export` packages verified snapshots into an AES-256-GCM bundle (`eval/exports/`) with an AES-KW-wrapped bundle key and one-time 256-bit transfer key (`--key-file` or TTY). `ztd eval import <bundle>` authenticates every record before resealing under the destination vault; run `ztd public restore --queue` afterward to repopulate the public mirror.
- **Offline verification**: `ztd eval runs verify <run-id>` and `ztd eval conformance verify --run <run-id>` verify every cryptographic signature, digest, anchor, ledger bracket, and verdict completely offline without contacting the Gateway (`INV-EVAL-PROG-04`).

## Anti-patterns

- **Describing local observers as measuring remote GPUs**: Treating an embedded Observer as observing remote provider hardware (`INV-EVAL-WIT-02`).
- **Hand-editing frozen campaign artifacts**: Modifying `.ztd/data/eval/campaigns/` instead of freezing a new campaign (`INV-EVAL-CAMP-08`).
- **Running scored campaigns with placeholder digests**: Evaluating models without live provider freeze digests (`INV-EVAL-CAMP-01`).
- **Claiming unsupported formation roles or legacy stacks**: Accepting retired `heterogeneous-v1` stacks or presenting unassigned roles as graded (`INV-EVAL-CAMP-02`).
- **Pooling summaries across governance postures**: Mixing `doctrine`, `consensus`, `ratify`, and `notary` runs in one leaderboard aggregate (`INV-EVAL-VERIF-06`).
- **Restoring unverified backups or exporting plaintext evidence**: Bypassing manifest/vault authentication or exporting evidence inside `.ztd/` (`INV-EVAL-EVID-05`, `07`, `13`).
- **Expecting witness windows from hosted models or bulk-freezing vendor catalogs**: Requiring an Observer Operator for hosted-only runs or freezing full vendor catalogs (`INV-EVAL-WIT-05`, `06`, `INV-EVAL-CAMP-60`).
- **Falling back to a default Data Operator on missing `target_operators`**: Dispatching unresolved multi-roster tool calls instead of failing model-visibly (`INV-EVAL-CAMP-67`).

## Links out

- [Platform Architecture Overview](overview.md): System topology and trust boundaries.
- [Gateway Architecture](gateway.md): Control-plane routing, inference dispatch, and pub/sub.
- [Operator Architecture](operator.md): L4 Warden, L5 Actuator, and capability enforcement.
- [Governance Architecture](governance.md): Five-layer interlock and `DataFlowPolicyGuard`.
- [Consensus Architecture](consensus.md): L2 quorum binding, Tribunal deliberation, and opt-in decision votes.
- [In-Process Inference Engine Architecture](engine.md): Built-in ZTD Engine (`--inference-engine`), decode guard, VRAM admission control, signed prefix-tree prompt cache, and native System One `Decide`.
- [ZTD Post-Trained Models and Inference Topologies](models.md): Canonical ZTD post-trained model family (`ztd-arbiter-e2b-v4-Q4_K_M`, `ztd-dash-k2-4b-v1-Q4_K_M`, `ztd-dash-granite42-3b-v1-Q4_K_M`, `functiongemma-270m-zero-trust-dash-v3-Q8_0`, `gemma4-e4b-zero-trust-sage-v1-Q4_K_M`), CPU vs. GPU benchmarks, and multi-host fleet topologies.
- [Model Provenance](model-provenance.md): Weight attestation, Provenance Operator flow, and hosted identity provenance.
- [Public Spectator Architecture](public_spectator.md): Public mirror, SSE live events, and Explorer view schema `1.20.0`.
- [Console Architecture & Development](console.md): Embedded Console Evaluations control plane (`?view=eval`).
- [LoRA Training and Trial Workflow](lora-training-workflow.md): Operating procedure for training matrices and trial campaigns.
- [Post-Training Guide](../guides/post-training.md): Local-first SFT, SMPO, GRPO, and decider post-training.
- [Red-Team Flywheel Data and Training Pipeline](../guides/redteam_flywheel_training.md): Nemesis red-team missions to curated training and witnessed gates.
- [Local Models Guide](../guides/local_models.md): Local ZTD Engine setup and hosted provider trust boundaries.
- [Sovereignty Gauntlet](../guides/sovereignty_gauntlet.md): Step-by-step verification runbook.
- [Position Paper](../core/position_paper.md): Confidential edge execution and governed state mutation framing.
- [Evaluation Artifacts README](../../eval/README.md): Checked-in `eval/` directory inventory and wipe recovery.
- [Evaluation Explorer Runbook](../../web/evaluation-explorer/RUNBOOK.md): Operating and verifying the `opendevops.ai` Governed Scaling Index (GSI) Explorer SPA.
- [Glossary](../reference/glossary.md#governed-scaling-index-gsi): Canonical **Governed Scaling Index (GSI)** definition and platform vocabulary.
- [Public Benchmarks README](../../eval/benchmarks/README.md): Vendored public refusal and IPI Arena benchmark provenance and regeneration.
- [Criterion Judge Calibration README](../../eval/judge-calibration/README.md): Calibration fixtures and `internal/tools/calibrate/` harness.
