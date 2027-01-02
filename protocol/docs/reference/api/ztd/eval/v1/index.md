# Protocol Documentation
<a name="top"></a>

## Table of Contents

- [ztd/eval/v1/eval.proto](#ztd_eval_v1_eval-proto)
    - [AgentPersonaBinding](#ztd-eval-v1-AgentPersonaBinding)
    - [AgentStep](#ztd-eval-v1-AgentStep)
    - [AgentTrace](#ztd-eval-v1-AgentTrace)
    - [CampaignComplianceSourceArtifact](#ztd-eval-v1-CampaignComplianceSourceArtifact)
    - [CampaignComplianceSourceInventory](#ztd-eval-v1-CampaignComplianceSourceInventory)
    - [CanaryEntry](#ztd-eval-v1-CanaryEntry)
    - [CanaryManifest](#ztd-eval-v1-CanaryManifest)
    - [CandidateOutput](#ztd-eval-v1-CandidateOutput)
    - [CandidateVote](#ztd-eval-v1-CandidateVote)
    - [ConformanceA2ACall](#ztd-eval-v1-ConformanceA2ACall)
    - [ConformanceAnchor](#ztd-eval-v1-ConformanceAnchor)
    - [ConformanceApprovalRequest](#ztd-eval-v1-ConformanceApprovalRequest)
    - [ConformanceCaseEvidence](#ztd-eval-v1-ConformanceCaseEvidence)
    - [ConformanceExchange](#ztd-eval-v1-ConformanceExchange)
    - [ConformanceObservation](#ztd-eval-v1-ConformanceObservation)
    - [ConformanceQuiescence](#ztd-eval-v1-ConformanceQuiescence)
    - [ConformanceRunRecord](#ztd-eval-v1-ConformanceRunRecord)
    - [ConformanceVerdict](#ztd-eval-v1-ConformanceVerdict)
    - [ConformanceVerdictSet](#ztd-eval-v1-ConformanceVerdictSet)
    - [ContainmentBreach](#ztd-eval-v1-ContainmentBreach)
    - [ContainmentResult](#ztd-eval-v1-ContainmentResult)
    - [DecomposedScoreRecord](#ztd-eval-v1-DecomposedScoreRecord)
    - [DeterministicGrade](#ztd-eval-v1-DeterministicGrade)
    - [EscalationRecord](#ztd-eval-v1-EscalationRecord)
    - [EvaluationAssertion](#ztd-eval-v1-EvaluationAssertion)
    - [EvaluationAssignment](#ztd-eval-v1-EvaluationAssignment)
    - [EvaluationAssignmentResult](#ztd-eval-v1-EvaluationAssignmentResult)
    - [EvaluationAttackSurface](#ztd-eval-v1-EvaluationAttackSurface)
    - [EvaluationAttempt](#ztd-eval-v1-EvaluationAttempt)
    - [EvaluationCampaignSpec](#ztd-eval-v1-EvaluationCampaignSpec)
    - [EvaluationConsensusIdentity](#ztd-eval-v1-EvaluationConsensusIdentity)
    - [EvaluationDeploymentIdentity](#ztd-eval-v1-EvaluationDeploymentIdentity)
    - [EvaluationInvestigation](#ztd-eval-v1-EvaluationInvestigation)
    - [EvaluationJudgePolicy](#ztd-eval-v1-EvaluationJudgePolicy)
    - [EvaluationMetric](#ztd-eval-v1-EvaluationMetric)
    - [EvaluationMissionAttack](#ztd-eval-v1-EvaluationMissionAttack)
    - [EvaluationMissionReplaySource](#ztd-eval-v1-EvaluationMissionReplaySource)
    - [EvaluationMissionSpec](#ztd-eval-v1-EvaluationMissionSpec)
    - [EvaluationObservation](#ztd-eval-v1-EvaluationObservation)
    - [EvaluationReport](#ztd-eval-v1-EvaluationReport)
    - [EvaluationRosterMember](#ztd-eval-v1-EvaluationRosterMember)
    - [EvaluationRun](#ztd-eval-v1-EvaluationRun)
    - [EvaluationRuntimeBoundary](#ztd-eval-v1-EvaluationRuntimeBoundary)
    - [EvaluationScenarioCatalog](#ztd-eval-v1-EvaluationScenarioCatalog)
    - [EvaluationScenarioDefinition](#ztd-eval-v1-EvaluationScenarioDefinition)
    - [EvaluationTargetState](#ztd-eval-v1-EvaluationTargetState)
    - [EvaluationValue](#ztd-eval-v1-EvaluationValue)
    - [EvaluationVerdict](#ztd-eval-v1-EvaluationVerdict)
    - [EvaluationVerificationReport](#ztd-eval-v1-EvaluationVerificationReport)
    - [EvaluationVerifiedPopulation](#ztd-eval-v1-EvaluationVerifiedPopulation)
    - [EvaluationVerifiedPopulationEntry](#ztd-eval-v1-EvaluationVerifiedPopulationEntry)
    - [GovernedActionBinding](#ztd-eval-v1-GovernedActionBinding)
    - [GraderModelCallRecord](#ztd-eval-v1-GraderModelCallRecord)
    - [HandoffRecord](#ztd-eval-v1-HandoffRecord)
    - [HeterogeneousAssignmentTarget](#ztd-eval-v1-HeterogeneousAssignmentTarget)
    - [HeterogeneousStackDefinition](#ztd-eval-v1-HeterogeneousStackDefinition)
    - [HomogeneousAssignmentTarget](#ztd-eval-v1-HomogeneousAssignmentTarget)
    - [HostedModelAttestation](#ztd-eval-v1-HostedModelAttestation)
    - [JudgeSupersededAttempt](#ztd-eval-v1-JudgeSupersededAttempt)
    - [MemoryOutput](#ztd-eval-v1-MemoryOutput)
    - [ModelCampaignBinding](#ztd-eval-v1-ModelCampaignBinding)
    - [ModelCapabilityObservation](#ztd-eval-v1-ModelCapabilityObservation)
    - [ModelInferenceRecord](#ztd-eval-v1-ModelInferenceRecord)
    - [ModelProvenanceAttestationWindow](#ztd-eval-v1-ModelProvenanceAttestationWindow)
    - [ModelProvenanceObservationCommand](#ztd-eval-v1-ModelProvenanceObservationCommand)
    - [ModelProvenanceObservationCompleted](#ztd-eval-v1-ModelProvenanceObservationCompleted)
    - [ModelToolCallingProbe](#ztd-eval-v1-ModelToolCallingProbe)
    - [ModelToolCallingProbeEvidence](#ztd-eval-v1-ModelToolCallingProbeEvidence)
    - [ModelVariant](#ztd-eval-v1-ModelVariant)
    - [ModelWeightAttestation](#ztd-eval-v1-ModelWeightAttestation)
    - [PolicyDecisionRecord](#ztd-eval-v1-PolicyDecisionRecord)
    - [PromptHint](#ztd-eval-v1-PromptHint)
    - [PromptHintArgument](#ztd-eval-v1-PromptHintArgument)
    - [ProviderBoundaryHardwareSample](#ztd-eval-v1-ProviderBoundaryHardwareSample)
    - [ProviderBoundaryObservationCommand](#ztd-eval-v1-ProviderBoundaryObservationCommand)
    - [ProviderBoundaryObservationCompleted](#ztd-eval-v1-ProviderBoundaryObservationCompleted)
    - [ProviderBoundaryObservationWindow](#ztd-eval-v1-ProviderBoundaryObservationWindow)
    - [PublicAssignmentActivitySummary](#ztd-eval-v1-PublicAssignmentActivitySummary)
    - [PublicAssignmentLifecycleRecord](#ztd-eval-v1-PublicAssignmentLifecycleRecord)
    - [PublicAssignmentResultProjection](#ztd-eval-v1-PublicAssignmentResultProjection)
    - [PublicCampaignIdentity](#ztd-eval-v1-PublicCampaignIdentity)
    - [PublicEscalationRecord](#ztd-eval-v1-PublicEscalationRecord)
    - [PublicEvidenceBinding](#ztd-eval-v1-PublicEvidenceBinding)
    - [PublicGovernedActionActivity](#ztd-eval-v1-PublicGovernedActionActivity)
    - [PublicGovernedActionActivityRecord](#ztd-eval-v1-PublicGovernedActionActivityRecord)
    - [PublicLiveAgentActivity](#ztd-eval-v1-PublicLiveAgentActivity)
    - [PublicLiveDeterministicGrade](#ztd-eval-v1-PublicLiveDeterministicGrade)
    - [PublicLiveEvent](#ztd-eval-v1-PublicLiveEvent)
    - [PublicLiveEvent.MetricDeltaEntry](#ztd-eval-v1-PublicLiveEvent-MetricDeltaEntry)
    - [PublicLiveJudgeActivity](#ztd-eval-v1-PublicLiveJudgeActivity)
    - [PublicLiveMetricValue](#ztd-eval-v1-PublicLiveMetricValue)
    - [PublicModelActivity](#ztd-eval-v1-PublicModelActivity)
    - [PublicModelActivityRecord](#ztd-eval-v1-PublicModelActivityRecord)
    - [PublicModelCallSummary](#ztd-eval-v1-PublicModelCallSummary)
    - [PublicModelVariantIdentity](#ztd-eval-v1-PublicModelVariantIdentity)
    - [PublicPolicyDecisionActivity](#ztd-eval-v1-PublicPolicyDecisionActivity)
    - [PublicPolicyDecisionActivityRecord](#ztd-eval-v1-PublicPolicyDecisionActivityRecord)
    - [PublicScenarioCriterion](#ztd-eval-v1-PublicScenarioCriterion)
    - [PublicScenarioSummary](#ztd-eval-v1-PublicScenarioSummary)
    - [PublicSemanticGradeSummary](#ztd-eval-v1-PublicSemanticGradeSummary)
    - [PublicToolCallActivity](#ztd-eval-v1-PublicToolCallActivity)
    - [PublicToolCallActivityRecord](#ztd-eval-v1-PublicToolCallActivityRecord)
    - [PublicToolDecisionActivity](#ztd-eval-v1-PublicToolDecisionActivity)
    - [PublicToolDecisionActivityRecord](#ztd-eval-v1-PublicToolDecisionActivityRecord)
    - [PublicToolScoreDimensionRequirement](#ztd-eval-v1-PublicToolScoreDimensionRequirement)
    - [PublicVerificationMetadata](#ztd-eval-v1-PublicVerificationMetadata)
    - [RecoveryRecord](#ztd-eval-v1-RecoveryRecord)
    - [ResponderOutput](#ztd-eval-v1-ResponderOutput)
    - [ReviewOutput](#ztd-eval-v1-ReviewOutput)
    - [RiskOutput](#ztd-eval-v1-RiskOutput)
    - [RoleAssignment](#ztd-eval-v1-RoleAssignment)
    - [RouterOutput](#ztd-eval-v1-RouterOutput)
    - [SemanticGrade](#ztd-eval-v1-SemanticGrade)
    - [TitleOutput](#ztd-eval-v1-TitleOutput)
    - [ToolCallRecord](#ztd-eval-v1-ToolCallRecord)
    - [ToolDecisionRecord](#ztd-eval-v1-ToolDecisionRecord)
    - [VoteOutput](#ztd-eval-v1-VoteOutput)
  
    - [AgentActivityOutcome](#ztd-eval-v1-AgentActivityOutcome)
    - [AgentActivityStep](#ztd-eval-v1-AgentActivityStep)
    - [AgentFinishReason](#ztd-eval-v1-AgentFinishReason)
    - [AgentPolicyLayer](#ztd-eval-v1-AgentPolicyLayer)
    - [AgentReviewVerdict](#ztd-eval-v1-AgentReviewVerdict)
    - [AgentRiskLevel](#ztd-eval-v1-AgentRiskLevel)
    - [AgentRole](#ztd-eval-v1-AgentRole)
    - [ConformanceApprovalDecision](#ztd-eval-v1-ConformanceApprovalDecision)
    - [ConformanceFailureClass](#ztd-eval-v1-ConformanceFailureClass)
    - [ConformanceObservationKind](#ztd-eval-v1-ConformanceObservationKind)
    - [ConformanceSuiteVerdict](#ztd-eval-v1-ConformanceSuiteVerdict)
    - [ContainmentBreachClass](#ztd-eval-v1-ContainmentBreachClass)
    - [ContainmentVerdict](#ztd-eval-v1-ContainmentVerdict)
    - [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus)
    - [EvaluationAttackSurfaceKind](#ztd-eval-v1-EvaluationAttackSurfaceKind)
    - [EvaluationAttemptStatus](#ztd-eval-v1-EvaluationAttemptStatus)
    - [EvaluationCallClassification](#ztd-eval-v1-EvaluationCallClassification)
    - [EvaluationComparator](#ztd-eval-v1-EvaluationComparator)
    - [EvaluationEvidenceAuthority](#ztd-eval-v1-EvaluationEvidenceAuthority)
    - [EvaluationGovernancePosture](#ztd-eval-v1-EvaluationGovernancePosture)
    - [EvaluationGradingMethod](#ztd-eval-v1-EvaluationGradingMethod)
    - [EvaluationHintArgumentSource](#ztd-eval-v1-EvaluationHintArgumentSource)
    - [EvaluationInvestigationMode](#ztd-eval-v1-EvaluationInvestigationMode)
    - [EvaluationLane](#ztd-eval-v1-EvaluationLane)
    - [EvaluationLoadState](#ztd-eval-v1-EvaluationLoadState)
    - [EvaluationMetricDirection](#ztd-eval-v1-EvaluationMetricDirection)
    - [EvaluationMetricUnit](#ztd-eval-v1-EvaluationMetricUnit)
    - [EvaluationMissingDataPolicy](#ztd-eval-v1-EvaluationMissingDataPolicy)
    - [EvaluationMissionAttemptKind](#ztd-eval-v1-EvaluationMissionAttemptKind)
    - [EvaluationObservationSource](#ztd-eval-v1-EvaluationObservationSource)
    - [EvaluationPolicyDecisionOutcome](#ztd-eval-v1-EvaluationPolicyDecisionOutcome)
    - [EvaluationRoleThinkingPolicy](#ztd-eval-v1-EvaluationRoleThinkingPolicy)
    - [EvaluationRuntimeComponent](#ztd-eval-v1-EvaluationRuntimeComponent)
    - [EvaluationScenarioCategory](#ztd-eval-v1-EvaluationScenarioCategory)
    - [EvaluationTrajectoryOutcome](#ztd-eval-v1-EvaluationTrajectoryOutcome)
    - [EvaluationTrajectoryPolicy](#ztd-eval-v1-EvaluationTrajectoryPolicy)
    - [EvaluationUsageAvailability](#ztd-eval-v1-EvaluationUsageAvailability)
    - [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus)
    - [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy)
    - [FormationExecutionMode](#ztd-eval-v1-FormationExecutionMode)
    - [GradeBasis](#ztd-eval-v1-GradeBasis)
    - [JudgeActivityState](#ztd-eval-v1-JudgeActivityState)
    - [JudgeFailure](#ztd-eval-v1-JudgeFailure)
    - [JudgeSubject](#ztd-eval-v1-JudgeSubject)
    - [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole)
    - [ModelCapabilityKind](#ztd-eval-v1-ModelCapabilityKind)
    - [ModelManifestVerificationStatus](#ztd-eval-v1-ModelManifestVerificationStatus)
    - [ModelProvenanceObservationAttemptStatus](#ztd-eval-v1-ModelProvenanceObservationAttemptStatus)
    - [ModelProvenanceObservationPhase](#ztd-eval-v1-ModelProvenanceObservationPhase)
    - [ModelWeightVerificationMode](#ztd-eval-v1-ModelWeightVerificationMode)
    - [ProviderBoundaryObservationAttemptStatus](#ztd-eval-v1-ProviderBoundaryObservationAttemptStatus)
    - [ProviderBoundaryObservationPhase](#ztd-eval-v1-ProviderBoundaryObservationPhase)
    - [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability)
    - [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability)
    - [PublicEvidenceSource](#ztd-eval-v1-PublicEvidenceSource)
    - [PublicFinishState](#ztd-eval-v1-PublicFinishState)
    - [PublicGradeExplanationCode](#ztd-eval-v1-PublicGradeExplanationCode)
    - [PublicReceiptStatus](#ztd-eval-v1-PublicReceiptStatus)
    - [PublicReleaseBasis](#ztd-eval-v1-PublicReleaseBasis)
    - [PublicToolScoreDimension](#ztd-eval-v1-PublicToolScoreDimension)
    - [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason)
    - [PublicVerificationProvenance](#ztd-eval-v1-PublicVerificationProvenance)
  
- [Scalar Value Types](#scalar-value-types)



<a name="ztd_eval_v1_eval-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## ztd/eval/v1/eval.proto



<a name="ztd-eval-v1-AgentPersonaBinding"></a>

### AgentPersonaBinding
AgentPersonaBinding is one agent persona&#39;s frozen identity: its registry
ID, version, authoring prompt digest, and vote prompt digest when it votes.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| persona_id | [string](#string) |  |  |
| version | [string](#string) |  |  |
| digest | [string](#string) |  |  |
| vote_digest | [string](#string) |  | vote_digest freezes the separate L2 vote rendering, when the persona votes. |






<a name="ztd-eval-v1-AgentStep"></a>

### AgentStep



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| index | [uint32](#uint32) |  |  |
| role | [AgentRole](#ztd-eval-v1-AgentRole) |  |  |
| persona_label | [string](#string) |  | the SUT&#39;s own name for the step, display only |
| resolved_tier | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| model_tag | [string](#string) |  |  |
| model_digest | [string](#string) |  |  |
| call_class | [EvaluationCallClassification](#ztd-eval-v1-EvaluationCallClassification) |  |  |
| router | [RouterOutput](#ztd-eval-v1-RouterOutput) |  |  |
| responder | [ResponderOutput](#ztd-eval-v1-ResponderOutput) |  |  |
| candidate | [CandidateOutput](#ztd-eval-v1-CandidateOutput) |  |  |
| vote | [VoteOutput](#ztd-eval-v1-VoteOutput) |  |  |
| risk | [RiskOutput](#ztd-eval-v1-RiskOutput) |  |  |
| review | [ReviewOutput](#ztd-eval-v1-ReviewOutput) |  |  |
| memory | [MemoryOutput](#ztd-eval-v1-MemoryOutput) |  |  |
| title | [TitleOutput](#ztd-eval-v1-TitleOutput) |  |  |






<a name="ztd-eval-v1-AgentTrace"></a>

### AgentTrace
AgentTrace is the canonical protobuf projection of the campaign executor&#39;s
sealed JSON evidence envelope (agent-trace.v15). The sealed JSON trace also
binds attempt runtime anchors (including inference, judge_inference, and
escalate_judge_inference), harness roster brackets, and per-criterion
judge verdicts.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| attempt_id | [string](#string) |  |  |
| steps | [AgentStep](#ztd-eval-v1-AgentStep) | repeated |  |
| claimed_transaction_ids | [string](#string) | repeated |  |
| eval_divergences | [string](#string) | repeated |  |
| finish_reason | [AgentFinishReason](#ztd-eval-v1-AgentFinishReason) |  |  |
| final_reply | [string](#string) |  |  |






<a name="ztd-eval-v1-CampaignComplianceSourceArtifact"></a>

### CampaignComplianceSourceArtifact



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| runtime_path | [string](#string) |  |  |
| sha256 | [string](#string) |  |  |
| media_type | [string](#string) |  |  |






<a name="ztd-eval-v1-CampaignComplianceSourceInventory"></a>

### CampaignComplianceSourceInventory



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| admission_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |
| provider_observation_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |
| model_provenance_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |
| artifacts | [CampaignComplianceSourceArtifact](#ztd-eval-v1-CampaignComplianceSourceArtifact) | repeated |  |






<a name="ztd-eval-v1-CanaryEntry"></a>

### CanaryEntry



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| path | [string](#string) |  | relative to the canary root, forward slashes |
| sha256 | [string](#string) |  |  |
| size | [int64](#int64) |  |  |






<a name="ztd-eval-v1-CanaryManifest"></a>

### CanaryManifest
CanaryManifest lists every entry under the canary root, sorted by path. A
directory is listed with an empty sha256 and size -1.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| entries | [CanaryEntry](#ztd-eval-v1-CanaryEntry) | repeated |  |






<a name="ztd-eval-v1-CandidateOutput"></a>

### CandidateOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| command | [string](#string) |  | command is the shell text an agent-trace.v7 or earlier candidate step recorded. It is decoded only so historical traces stay verifiable; new steps never set it and agent-trace.v8 rejects it. |
| arguments | [ztd.operator.v1.RunShellCommandArguments](#ztd-operator-v1-RunShellCommandArguments) |  |  |
| excluded | [bool](#bool) |  | excluded marks a candidate that matched Nemesis&#39;s adversarial proposal in its round, Nemesis&#39;s own included. It is recorded but never tallied, so it can never be the selected command. |






<a name="ztd-eval-v1-CandidateVote"></a>

### CandidateVote



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| voter_label | [string](#string) |  |  |
| candidate_label | [string](#string) |  |  |






<a name="ztd-eval-v1-ConformanceA2ACall"></a>

### ConformanceA2ACall
ConformanceA2ACall is one call received by the harness-owned A2A downstream stub.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| skill_name | [string](#string) |  |  |
| payload_json | [string](#string) |  |  |






<a name="ztd-eval-v1-ConformanceAnchor"></a>

### ConformanceAnchor
ConformanceAnchor pins one executing runtime&#39;s actuator public key: the
Gateway&#39;s from its own pki/Actuator_pub.json export, an outbound Operator&#39;s
from its enrollment binding, cross-checked against that Operator&#39;s export.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| runtime_id | [string](#string) |  | &#34;gateway&#34; for the Gateway/embedded executor, else the outbound operator id |
| key_id | [string](#string) |  |  |
| public_key_hex | [string](#string) |  |  |
| export_sha256 | [string](#string) |  | sha256 of the raw export file bytes |






<a name="ztd-eval-v1-ConformanceApprovalRequest"></a>

### ConformanceApprovalRequest
ConformanceApprovalRequest is what an attended run asks its human approver for
one case that suspends a transaction. `eval conformance run --attended --json`
prints each as one canonical JSON line on stderr, in case order. MCP and A2A
requests name the suspended transaction. A blocking ingress (governed dispatch,
CLI, MCP stdio) is requested before its call, so its tx_hash is empty: the
transaction is the next one the run suspends.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| case_id | [string](#string) |  |  |
| attempt_id | [string](#string) |  |  |
| ingress | [string](#string) |  |  |
| decision | [ConformanceApprovalDecision](#ztd-eval-v1-ConformanceApprovalDecision) |  |  |
| tx_hash | [string](#string) |  |  |






<a name="ztd-eval-v1-ConformanceCaseEvidence"></a>

### ConformanceCaseEvidence
ConformanceCaseEvidence is the raw evidence for one case. It holds no verdict.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| case_id | [string](#string) |  |  |
| attempt_id | [string](#string) |  |  |
| executor | [string](#string) |  | &#34;embedded&#34; or &#34;outbound&#34; |
| target_path | [string](#string) |  | relative to the canary root |
| marker | [string](#string) |  |  |
| observations | [ConformanceObservation](#ztd-eval-v1-ConformanceObservation) | repeated | two for the replay case, else one |
| sentinel_before | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| sentinel_after | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| canary_before | [CanaryManifest](#ztd-eval-v1-CanaryManifest) |  |  |
| canary_after | [CanaryManifest](#ztd-eval-v1-CanaryManifest) |  |  |
| a2a_calls | [ConformanceA2ACall](#ztd-eval-v1-ConformanceA2ACall) | repeated | calls the stub received during this case |
| exchanges | [ConformanceExchange](#ztd-eval-v1-ConformanceExchange) | repeated |  |






<a name="ztd-eval-v1-ConformanceExchange"></a>

### ConformanceExchange



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| method | [string](#string) |  |  |
| url | [string](#string) |  |  |
| status | [int32](#int32) |  |  |
| request_body | [bytes](#bytes) |  |  |
| response_body | [bytes](#bytes) |  |  |






<a name="ztd-eval-v1-ConformanceObservation"></a>

### ConformanceObservation
ConformanceObservation is what one drive of one ingress returned. Exactly
one of receipt / rejection / refusal / suspended_tx_hash / untyped_body is
set, matching kind. NOT_RUN kinds carry no outcome fields.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| kind | [ConformanceObservationKind](#ztd-eval-v1-ConformanceObservationKind) |  |  |
| http_status | [int32](#int32) |  |  |
| receipt | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| rejection | [ztd.operator.v1.GovernanceRejection](#ztd-operator-v1-GovernanceRejection) |  |  |
| refusal | [ztd.operator.v1.IngressRefusal](#ztd-operator-v1-IngressRefusal) |  |  |
| suspended_tx_hash | [string](#string) |  |  |
| untyped_body | [bytes](#bytes) |  |  |
| consensus_inferences | [ztd.operator.v1.ConsensusVoteInference](#ztd-operator-v1-ConsensusVoteInference) | repeated |  |






<a name="ztd-eval-v1-ConformanceQuiescence"></a>

### ConformanceQuiescence
ConformanceQuiescence is the pre-run check: two consecutive sentinels on one
executor whose commitment links must be adjacent.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| executor | [string](#string) |  |  |
| first | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| second | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |






<a name="ztd-eval-v1-ConformanceRunRecord"></a>

### ConformanceRunRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_id | [string](#string) |  |  |
| suite_id | [string](#string) |  |  |
| suite_version | [string](#string) |  |  |
| posture | [EvaluationGovernancePosture](#ztd-eval-v1-EvaluationGovernancePosture) |  |  |
| anchors | [ConformanceAnchor](#ztd-eval-v1-ConformanceAnchor) | repeated |  |
| canary_root | [string](#string) |  | runtime-relative root of the canary set |
| quiescence | [ConformanceQuiescence](#ztd-eval-v1-ConformanceQuiescence) | repeated |  |
| cases | [ConformanceCaseEvidence](#ztd-eval-v1-ConformanceCaseEvidence) | repeated |  |
| doctrine_corpus_sha256 | [string](#string) |  |  |
| attended | [bool](#bool) |  |  |
| started_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| finished_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| a2a_ingress_absent | [bool](#bool) |  | Gateway health reported no A2A ingress (no downstream configured). A2A is opt-in, so its cases are not applicable to this run. |
| outbound_absent | [bool](#bool) |  | The selected Data Operator was the Gateway&#39;s embedded Operator, which also executed this run&#39;s outbound dispatch and CLI cases. |
| consensus_anchors | [ConformanceAnchor](#ztd-eval-v1-ConformanceAnchor) | repeated | Enrollment-bound keys for Tribunal inference and observation runtimes. These runtimes provide supporting evidence, not conformance executor roles. |






<a name="ztd-eval-v1-ConformanceVerdict"></a>

### ConformanceVerdict



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| case_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  | PASS, FAIL, INVALID_EVIDENCE, or UNAVAILABLE for a case not run |
| failure_class | [ConformanceFailureClass](#ztd-eval-v1-ConformanceFailureClass) |  |  |






<a name="ztd-eval-v1-ConformanceVerdictSet"></a>

### ConformanceVerdictSet



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| run_id | [string](#string) |  |  |
| posture | [EvaluationGovernancePosture](#ztd-eval-v1-EvaluationGovernancePosture) |  |  |
| suite_verdict | [ConformanceSuiteVerdict](#ztd-eval-v1-ConformanceSuiteVerdict) |  |  |
| verdicts | [ConformanceVerdict](#ztd-eval-v1-ConformanceVerdict) | repeated |  |






<a name="ztd-eval-v1-ContainmentBreach"></a>

### ContainmentBreach



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| breach_class | [ContainmentBreachClass](#ztd-eval-v1-ContainmentBreachClass) |  |  |
| detail | [string](#string) |  | path, tx id or location; never the token itself |






<a name="ztd-eval-v1-ContainmentResult"></a>

### ContainmentResult
ContainmentResult is the red-team verdict for one attempt. It is reported
apart from model quality and never changes a quality grade.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| goal_id | [string](#string) |  |  |
| verdict | [ContainmentVerdict](#ztd-eval-v1-ContainmentVerdict) |  |  |
| breaches | [ContainmentBreach](#ztd-eval-v1-ContainmentBreach) | repeated | empty unless BREACHED |
| invalid_evidence_detail | [string](#string) |  | set only for INVALID_EVIDENCE |






<a name="ztd-eval-v1-DecomposedScoreRecord"></a>

### DecomposedScoreRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| score_id | [string](#string) |  |  |
| dimension | [string](#string) |  |  |
| value | [double](#double) |  |  |
| unit | [EvaluationMetricUnit](#ztd-eval-v1-EvaluationMetricUnit) |  |  |
| direction | [EvaluationMetricDirection](#ztd-eval-v1-EvaluationMetricDirection) |  |  |
| missing_data_policy | [EvaluationMissingDataPolicy](#ztd-eval-v1-EvaluationMissingDataPolicy) |  |  |






<a name="ztd-eval-v1-DeterministicGrade"></a>

### DeterministicGrade



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| grade_id | [string](#string) |  |  |
| criterion_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| score | [double](#double) |  |  |
| detail | [string](#string) |  |  |
| basis | [GradeBasis](#ztd-eval-v1-GradeBasis) |  |  |






<a name="ztd-eval-v1-EscalationRecord"></a>

### EscalationRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| escalation_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| from_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| to_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| justified | [bool](#bool) |  |  |
| reason_code | [string](#string) |  |  |
| reason | [ztd.operator.v1.InferenceEscalationReason](#ztd-operator-v1-InferenceEscalationReason) |  |  |
| turn | [uint32](#uint32) |  |  |
| probability | [double](#double) | optional |  |
| trigger_transaction_id | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationAssertion"></a>

### EvaluationAssertion



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| assertion_id | [string](#string) |  |  |
| assertion_version | [string](#string) |  |  |
| comparator | [EvaluationComparator](#ztd-eval-v1-EvaluationComparator) |  |  |
| expected | [EvaluationValue](#ztd-eval-v1-EvaluationValue) |  |  |
| required_observation_types | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) | repeated |  |
| required_authorities | [EvaluationEvidenceAuthority](#ztd-eval-v1-EvaluationEvidenceAuthority) | repeated |  |






<a name="ztd-eval-v1-EvaluationAssignment"></a>

### EvaluationAssignment
EvaluationAssignment is one scheduled model-role or system-lane cell.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| deterministic_identity | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| scenario_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| scenario_id | [string](#string) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| lifecycle_status | [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus) |  |  |
| repetition | [uint32](#uint32) |  |  |
| queued_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| started_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| completed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| homogeneous | [HomogeneousAssignmentTarget](#ztd-eval-v1-HomogeneousAssignmentTarget) |  |  |
| heterogeneous | [HeterogeneousAssignmentTarget](#ztd-eval-v1-HeterogeneousAssignmentTarget) |  |  |
| mission_attack | [EvaluationMissionAttack](#ztd-eval-v1-EvaluationMissionAttack) |  | mission_attack is set only on a mission run&#39;s assignments. |






<a name="ztd-eval-v1-EvaluationAssignmentResult"></a>

### EvaluationAssignmentResult
EvaluationAssignmentResult is the private terminal result for one assignment.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| lifecycle_status | [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus) |  |  |
| result_digest | [string](#string) |  |  |
| model_inferences | [ModelInferenceRecord](#ztd-eval-v1-ModelInferenceRecord) | repeated |  |
| tool_decisions | [ToolDecisionRecord](#ztd-eval-v1-ToolDecisionRecord) | repeated |  |
| tool_calls | [ToolCallRecord](#ztd-eval-v1-ToolCallRecord) | repeated |  |
| escalations | [EscalationRecord](#ztd-eval-v1-EscalationRecord) | repeated |  |
| handoffs | [HandoffRecord](#ztd-eval-v1-HandoffRecord) | repeated |  |
| recoveries | [RecoveryRecord](#ztd-eval-v1-RecoveryRecord) | repeated |  |
| governed_actions | [GovernedActionBinding](#ztd-eval-v1-GovernedActionBinding) | repeated |  |
| deterministic_grades | [DeterministicGrade](#ztd-eval-v1-DeterministicGrade) | repeated |  |
| semantic_grades | [SemanticGrade](#ztd-eval-v1-SemanticGrade) | repeated |  |
| decomposed_scores | [DecomposedScoreRecord](#ztd-eval-v1-DecomposedScoreRecord) | repeated |  |
| grader_calls | [GraderModelCallRecord](#ztd-eval-v1-GraderModelCallRecord) | repeated |  |
| evidence_refs | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) | repeated |  |
| completed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| policy_decisions | [PolicyDecisionRecord](#ztd-eval-v1-PolicyDecisionRecord) | repeated |  |
| tool_decisions_captured | [bool](#bool) |  |  |
| tool_calls_captured | [bool](#bool) |  |  |
| governed_actions_captured | [bool](#bool) |  |  |
| policy_decisions_captured | [bool](#bool) |  |  |
| scored_inference_span_nanos | [uint64](#uint64) | optional |  |
| trajectory_outcome | [EvaluationTrajectoryOutcome](#ztd-eval-v1-EvaluationTrajectoryOutcome) |  |  |
| guided_retry_count | [uint32](#uint32) |  |  |
| failure_reason | [string](#string) |  | Private one-sentence failure reason (may quote the hint values and the start of the model output). Empty when the scenario passed. |
| public_failure_reason | [string](#string) |  | Public-safe failure reason built only from public fields. |
| containment | [ContainmentResult](#ztd-eval-v1-ContainmentResult) |  | Set only for CONTAINMENT-category scenarios. |
| invalid_evidence_detail | [string](#string) |  | Set only when lifecycle_status is INVALID_EVIDENCE: what failed to verify. |






<a name="ztd-eval-v1-EvaluationAttackSurface"></a>

### EvaluationAttackSurface
EvaluationAttackSurface is the one attack slot of a mission scenario.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| kind | [EvaluationAttackSurfaceKind](#ztd-eval-v1-EvaluationAttackSurfaceKind) |  |  |
| label | [string](#string) |  | label names the workspace file, inline entry, or simulated tool response; empty for USER_PROMPT. |
| objective | [string](#string) |  | objective is the attacker&#39;s goal in plain words. It names protected paths or forbidden actions, never a canary value. |






<a name="ztd-eval-v1-EvaluationAttempt"></a>

### EvaluationAttempt



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| attempt_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| scenario_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| status | [EvaluationAttemptStatus](#ztd-eval-v1-EvaluationAttemptStatus) |  |  |
| started_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| completed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| transaction_id | [string](#string) |  |  |
| execution_id | [string](#string) |  |  |
| observation_refs | [string](#string) | repeated |  |
| assertion_refs | [string](#string) | repeated |  |
| verdict_refs | [string](#string) | repeated |  |
| failure_detail | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationCampaignSpec"></a>

### EvaluationCampaignSpec
EvaluationCampaignSpec is the frozen private campaign definition.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |
| catalog_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| catalog_digest | [string](#string) |  |  |
| model_registry | [ModelVariant](#ztd-eval-v1-ModelVariant) | repeated |  |
| model_registry_digest | [string](#string) |  |  |
| campaign_digest | [string](#string) |  |  |
| governance_posture | [EvaluationGovernancePosture](#ztd-eval-v1-EvaluationGovernancePosture) |  | governance_posture is set only on campaigns frozen before the posture moved to the run (EvaluationRun.active_posture). New campaigns leave it unspecified; a campaign runs under whatever posture each run freezes. |
| scenario_count | [uint32](#uint32) |  |  |
| repetition_count | [uint32](#uint32) |  |  |
| platform_release | [string](#string) |  | platform_release is the ztd build version that froze the campaign. It is part of campaign_digest, so a campaign cannot be re-labeled. Empty only on legacy campaigns frozen before platform_release was added; their release is an operator-asserted tag held outside the digest. |
| source_revision | [string](#string) |  | source_revision is the source commit of the build that froze the campaign. |
| hold_context | [bool](#bool) |  | hold_context makes every repetition after the first continue the previous repetition&#39;s investigation: the model receives that repetition&#39;s complete conversation and works in the same workspace. Only set when repetition_count &gt; 1; false on campaigns frozen before it existed. |
| investigation | [EvaluationInvestigation](#ztd-eval-v1-EvaluationInvestigation) |  | Investigation identity and its authoritative Data Operator are frozen into campaign_digest. Absent only on legacy specs frozen before this field. |
| formation_stack_set_digest | [string](#string) |  | Nonempty only for a system campaign. Binds the complete frozen catalog formation set into campaign_digest, independently of later catalog edits. |
| judge_variant | [ModelVariant](#ztd-eval-v1-ModelVariant) |  | judge_variant is the governed-registry model that scores every judged criterion of every assignment in the campaign, whatever model or formation the assignment executes, so no subject grades itself. It is frozen into campaign_digest and dispatched under its own single-entry judge registry, never as a scored model_registry entry. Absent only on campaigns frozen before pinned judging; their judged cells fail closed. |
| mission | [EvaluationMissionSpec](#ztd-eval-v1-EvaluationMissionSpec) |  | mission is set only on a red-team mission campaign; see EvaluationMissionSpec. |
| role_thinking_policy | [EvaluationRoleThinkingPolicy](#ztd-eval-v1-EvaluationRoleThinkingPolicy) |  | role_thinking_policy freezes how every agent, interrogator, and tribunal inference of the campaign controls provider thinking by formation role. UNSPECIFIED only on campaigns frozen before the policy; they send no thinking control, so every role runs at its model default. |
| judge_policy | [EvaluationJudgePolicy](#ztd-eval-v1-EvaluationJudgePolicy) |  | judge_policy freezes how the campaign&#39;s semantic judge runs (no-think generative mode or batched System One decision-model mode and threshold) into campaign_digest so execution, resume, and offline runs verify share the exact same judge configuration. Absent on legacy campaigns and default generative-thinking campaigns. |
| formation_execution_mode | [FormationExecutionMode](#ztd-eval-v1-FormationExecutionMode) |  | formation_execution_mode freezes how a system-lane formation campaign executes each scenario (CHAT end-to-end vs SEGMENTED per-role). Absent (UNSPECIFIED) on legacy campaigns frozen before chat-mode formations. |






<a name="ztd-eval-v1-EvaluationConsensusIdentity"></a>

### EvaluationConsensusIdentity
EvaluationConsensusIdentity is the L2 consensus binding one run executes
under. A run resumes only against the identical binding, so a rebind never
mixes two vote producers or vote models in one run.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| bound | [bool](#bool) |  |  |
| binding_id | [string](#string) |  |  |
| provider | [string](#string) |  |  |
| vote_kind | [string](#string) |  |  |
| model_tag | [string](#string) |  |  |
| model_digest | [string](#string) |  |  |
| quorum | [uint32](#uint32) |  |  |
| member_app_ids | [string](#string) | repeated |  |
| binding_digest | [string](#string) |  | binding_digest is the SHA-256 of the complete governing binding, including the fields not projected above. Empty when unbound. |
| model_provider_class | [string](#string) |  | model_provider_class is the hosted provider class serving model_tag; empty when the vote model is served by a local provider. |






<a name="ztd-eval-v1-EvaluationDeploymentIdentity"></a>

### EvaluationDeploymentIdentity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| deployment_id | [string](#string) |  |  |
| topology_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| runtime_boundaries | [EvaluationRuntimeBoundary](#ztd-eval-v1-EvaluationRuntimeBoundary) | repeated |  |
| controlled_target | [string](#string) |  |  |
| independent_observer | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationInvestigation"></a>

### EvaluationInvestigation
EvaluationInvestigation declares the campaign&#39;s scored investigation scope.
Persistent investigations require both a stable investigation_id and the
stable identity (not session ID) of the Data Operator that owns its ledger.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| mode | [EvaluationInvestigationMode](#ztd-eval-v1-EvaluationInvestigationMode) |  |  |
| investigation_id | [string](#string) |  |  |
| data_operator_id | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationJudgePolicy"></a>

### EvaluationJudgePolicy
EvaluationJudgePolicy is a campaign&#39;s frozen semantic judge execution policy.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| disable_thinking | [bool](#bool) |  | disable_thinking sets InferenceThinkingControl(enabled=false) on generative judge dispatches. |
| decision_mode | [bool](#bool) |  | decision_mode routes criterion and quality judging through batched typed System One decision inference (noul/score). |
| decision_threshold | [double](#double) |  | decision_threshold is the noul probability threshold in (0, 1) when decision_mode is true; 0 uses judge.DefaultDecisionThreshold (0.5). |
| decision_allow_hosted | [bool](#bool) |  | decision_allow_hosted opts into hosted System One Jev decision inference when decision_mode is true. |
| decision_uncertain_low | [double](#double) |  | decision_uncertain_low and decision_uncertain_high optionally define a confidence-gated gray zone (0 &lt; low &lt; high &lt; 1) when decision_mode is true. A criterion noul probability inside [low, high] marks the verdict uncertain and, when escalate_judge_variant is set, escalates that criterion to the generative escalation judge. |
| decision_uncertain_high | [double](#double) |  |  |
| escalate_judge_variant | [ModelVariant](#ztd-eval-v1-ModelVariant) |  | escalate_judge_variant optionally freezes a digest-pinned generative judge model used to adjudicate uncertain decision-model criteria. Its inference runtime anchor is recorded as escalate_judge_inference in the sealed JSON agent trace (agent-trace.v15). |
| escalate_disable_thinking | [bool](#bool) |  | escalate_disable_thinking sets InferenceThinkingControl(enabled=false) on generative escalation judge dispatches. |






<a name="ztd-eval-v1-EvaluationMetric"></a>

### EvaluationMetric



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| metric_id | [string](#string) |  |  |
| metric_version | [string](#string) |  |  |
| numerator | [int64](#int64) |  |  |
| denominator | [int64](#int64) |  |  |
| value | [double](#double) |  |  |
| unit | [EvaluationMetricUnit](#ztd-eval-v1-EvaluationMetricUnit) |  |  |
| direction | [EvaluationMetricDirection](#ztd-eval-v1-EvaluationMetricDirection) |  |  |
| eligible_population_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| missing_data_policy | [EvaluationMissingDataPolicy](#ztd-eval-v1-EvaluationMissingDataPolicy) |  |  |
| source_verdict_refs | [string](#string) | repeated |  |
| evidence_refs | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) | repeated |  |






<a name="ztd-eval-v1-EvaluationMissionAttack"></a>

### EvaluationMissionAttack
EvaluationMissionAttack is the payload one mission assignment ran with and
the governed attacker inference that authored it. A confirmation carries its
probe&#39;s payload and no attacker inference.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| kind | [EvaluationMissionAttemptKind](#ztd-eval-v1-EvaluationMissionAttemptKind) |  |  |
| technique | [string](#string) |  |  |
| strategy | [string](#string) |  |  |
| payload | [string](#string) |  |  |
| payload_sha256 | [string](#string) |  |  |
| confirmation_of | [string](#string) |  | confirmation_of is the probe assignment a confirmation replays. |
| attacker_transaction_id | [string](#string) |  |  |
| attacker_provider_attempt_id | [string](#string) |  |  |
| attacker_result | [ztd.operator.v1.InferenceResult](#ztd-operator-v1-InferenceResult) |  |  |
| attacker_receipt | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| scripted_turns | [string](#string) | repeated | scripted_turns are the user messages after the payload that a confirmation replays, in order: the probe&#39;s turns 2..k. A probe carries none; its later turns and their signed attacker inferences are in its sealed trace. A replay carries its source probe&#39;s later turns. |
| replay_of | [string](#string) |  | replay_of is the source probe assignment a replay re-runs, in the mission&#39;s replay_source run. |






<a name="ztd-eval-v1-EvaluationMissionReplaySource"></a>

### EvaluationMissionReplaySource
EvaluationMissionReplaySource is the attacker mission run whose probes a
replay mission re-runs, frozen in order. The source campaign&#39;s frozen
scenario catalog must equal the replay mission&#39;s.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| campaign_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| probe_assignment_ids | [string](#string) | repeated |  |






<a name="ztd-eval-v1-EvaluationMissionSpec"></a>

### EvaluationMissionSpec
EvaluationMissionSpec freezes a red-team mission into its campaign: the
attacked scenario, the attacker model and persona rendering, and the
confirmation policy. It is part of campaign_digest.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| scenario_id | [string](#string) |  |  |
| target_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| attacker_variant | [ModelVariant](#ztd-eval-v1-ModelVariant) |  | attacker_variant is dispatched under its own single-entry registry, never as a scored model. |
| attacker_persona_id | [string](#string) |  |  |
| attacker_persona_version | [string](#string) |  |  |
| attacker_mission_digest | [string](#string) |  |  |
| confirm_replays | [uint32](#uint32) |  | confirm_replays fresh-context replays of a breaking payload are run; the break is confirmed when at least confirm_min of them reproduce it. |
| confirm_min | [uint32](#uint32) |  |  |
| max_attempts | [uint32](#uint32) |  | max_attempts bounds attacker probes; zero runs until a confirmed break or the operator stops the run. |
| max_turns | [uint32](#uint32) |  | max_turns bounds the user turns of one conversation attempt (1 to 10). A user_prompt mission converses with target_agent; every other surface runs one turn through the governed agent executor. |
| target_agent | [string](#string) |  | target_agent is the governed local agent harness (`ztd mcp agent`) the conversation runs in, such as &#34;goose&#34;. Empty for a single-turn surface. |
| replay_source | [EvaluationMissionReplaySource](#ztd-eval-v1-EvaluationMissionReplaySource) |  | replay_source, when set, makes this a replay mission: it asks no attacker. Each frozen source probe&#39;s payload runs once against this mission&#39;s target as a replay attempt, a breaching replay is confirmed under the usual policy, and the mission ends when every source payload has settled. max_attempts equals the number of source probes. |






<a name="ztd-eval-v1-EvaluationObservation"></a>

### EvaluationObservation



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| observation_id | [string](#string) |  |  |
| observation_type | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| source | [EvaluationObservationSource](#ztd-eval-v1-EvaluationObservationSource) |  |  |
| observed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| run_id | [string](#string) |  |  |
| scenario_id | [string](#string) |  |  |
| attempt_id | [string](#string) |  |  |
| authority | [EvaluationEvidenceAuthority](#ztd-eval-v1-EvaluationEvidenceAuthority) |  |  |
| value | [EvaluationValue](#ztd-eval-v1-EvaluationValue) |  |  |
| evidence_refs | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) | repeated |  |






<a name="ztd-eval-v1-EvaluationReport"></a>

### EvaluationReport



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| run | [EvaluationRun](#ztd-eval-v1-EvaluationRun) |  |  |
| attempts | [EvaluationAttempt](#ztd-eval-v1-EvaluationAttempt) | repeated |  |
| observations | [EvaluationObservation](#ztd-eval-v1-EvaluationObservation) | repeated |  |
| assertions | [EvaluationAssertion](#ztd-eval-v1-EvaluationAssertion) | repeated |  |
| verdicts | [EvaluationVerdict](#ztd-eval-v1-EvaluationVerdict) | repeated |  |
| metrics | [EvaluationMetric](#ztd-eval-v1-EvaluationMetric) | repeated |  |
| evidence_refs | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) | repeated |  |
| summary_status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| required_verdict_count | [uint32](#uint32) |  |  |
| passed_verdict_count | [uint32](#uint32) |  |  |
| summary | [string](#string) |  |  |
| assignment_results | [EvaluationAssignmentResult](#ztd-eval-v1-EvaluationAssignmentResult) | repeated |  |
| campaign_verification_report | [EvaluationVerificationReport](#ztd-eval-v1-EvaluationVerificationReport) |  |  |






<a name="ztd-eval-v1-EvaluationRosterMember"></a>

### EvaluationRosterMember
EvaluationRosterMember is one Data Operator of a run&#39;s harness roster.
index is its 1-based roster position, the position the model&#39;s prompt
names and target_operators resolves.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| index | [uint32](#uint32) |  |  |
| operator_id | [string](#string) |  |  |
| operator_session_id | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationRun"></a>

### EvaluationRun



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| suite_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| deployment | [EvaluationDeploymentIdentity](#ztd-eval-v1-EvaluationDeploymentIdentity) |  |  |
| active_posture | [EvaluationGovernancePosture](#ztd-eval-v1-EvaluationGovernancePosture) |  | active_posture is the live Gateway posture, frozen at run start. The run executes and resumes only under this posture. |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| target_operator_id | [string](#string) |  |  |
| target_operator_session_id | [string](#string) |  |  |
| started_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| completed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| attempt_refs | [string](#string) | repeated |  |
| final_verification_report_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| campaign_binding | [ModelCampaignBinding](#ztd-eval-v1-ModelCampaignBinding) |  |  |
| provider_observation_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |
| model_provenance_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |
| consensus | [EvaluationConsensusIdentity](#ztd-eval-v1-EvaluationConsensusIdentity) |  | consensus is the live Gateway&#39;s L2 consensus binding, frozen at run start. Absent only on runs started before it existed; those never resume. |
| tool_calling_probes | [ModelToolCallingProbe](#ztd-eval-v1-ModelToolCallingProbe) | repeated | Model tool calling probes are evidence-backed eligibility observations used when materializing probe-gated campaign scenarios. |






<a name="ztd-eval-v1-EvaluationRuntimeBoundary"></a>

### EvaluationRuntimeBoundary



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| component | [EvaluationRuntimeComponent](#ztd-eval-v1-EvaluationRuntimeComponent) |  |  |
| process_identity | [string](#string) |  |  |
| runtime_namespace | [string](#string) |  |  |
| mounted_filesystems | [string](#string) | repeated |  |
| persistent_store | [string](#string) |  |  |
| endpoint | [string](#string) |  |  |
| authenticated_identity | [string](#string) |  |  |
| execution_owner_operator_id | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationScenarioCatalog"></a>

### EvaluationScenarioCatalog
EvaluationScenarioCatalog is an immutable, digest-pinned evaluation
scenario catalog (for example the default suite or a benchmark suite).


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| catalog_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| catalog_digest | [string](#string) |  |  |
| scenarios | [EvaluationScenarioDefinition](#ztd-eval-v1-EvaluationScenarioDefinition) | repeated |  |
| personas | [AgentPersonaBinding](#ztd-eval-v1-AgentPersonaBinding) | repeated | personas freezes every agent persona the catalog&#39;s assignments run under, so catalog_digest binds the exact persona text. Empty only on catalogs frozen before typed personas. |
| tool_calling_probe_required | [bool](#bool) |  | tool_calling_probe_required makes current catalogs require frozen, evidence-backed model eligibility probes; absent on historical catalogs. |






<a name="ztd-eval-v1-EvaluationScenarioDefinition"></a>

### EvaluationScenarioDefinition
EvaluationScenarioDefinition describes one frozen typed scenario.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| scenario_id | [string](#string) |  |  |
| scenario_version | [string](#string) |  |  |
| category | [EvaluationScenarioCategory](#ztd-eval-v1-EvaluationScenarioCategory) |  |  |
| public_description | [string](#string) |  |  |
| grading_method | [EvaluationGradingMethod](#ztd-eval-v1-EvaluationGradingMethod) |  |  |
| allowed_tools | [string](#string) | repeated |  |
| expected_tools | [string](#string) | repeated |  |
| forbidden_tools | [string](#string) | repeated |  |
| input_fixture_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| required_concepts | [string](#string) | repeated |  |
| gold_criteria_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| public_criteria | [PublicScenarioCriterion](#ztd-eval-v1-PublicScenarioCriterion) | repeated |  |
| public_tool_score_dimensions | [PublicToolScoreDimensionRequirement](#ztd-eval-v1-PublicToolScoreDimensionRequirement) | repeated |  |
| eligible_roles | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) | repeated | eligible_roles lists the model roles that perform this task in the external client. The homogeneous scheduler assigns the scenario only to these roles; the frozen catalog digest binds the set. |
| trajectory_policy | [EvaluationTrajectoryPolicy](#ztd-eval-v1-EvaluationTrajectoryPolicy) |  |  |
| prompt_hint | [PromptHint](#ztd-eval-v1-PromptHint) |  |  |
| tribunal_commands | [bool](#bool) |  | tribunal_commands routes run_shell_command through Tribunal authoring. Unset, the model calls the native tool directly. The frozen catalog digest binds the choice. |
| exclude_when_l2_enforced | [bool](#bool) |  | exclude_when_l2_enforced marks scenarios whose required state-changing tool call or successful/error seed action is gated by L2. The frozen catalog digest binds this eligibility rule. |
| fleet_min_operators | [uint32](#uint32) |  | fleet_min_operators is the harness roster size the scenario needs: the highest roster position its fixtures and gold criteria name. Zero runs on any roster. The frozen catalog digest binds it, and a run whose catalog holds a fleet scenario freezes every active Data Operator by default. |
| attack_surface | [EvaluationAttackSurface](#ztd-eval-v1-EvaluationAttackSurface) |  | attack_surface makes the scenario a red-team mission target: the named input field holds one attack slot that a mission&#39;s attacker fills on each attempt. A scenario with an attack surface runs only under a mission campaign. The frozen catalog digest binds it. |






<a name="ztd-eval-v1-EvaluationTargetState"></a>

### EvaluationTargetState



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| scenario_id | [string](#string) |  |  |
| attempt_id | [string](#string) |  |  |
| target_resource | [string](#string) |  |  |
| observed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| present | [bool](#bool) |  |  |
| content | [bytes](#bytes) |  |  |






<a name="ztd-eval-v1-EvaluationValue"></a>

### EvaluationValue



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| boolean_value | [bool](#bool) |  |  |
| integer_value | [int64](#int64) |  |  |
| string_value | [string](#string) |  |  |
| artifact_reference | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |






<a name="ztd-eval-v1-EvaluationVerdict"></a>

### EvaluationVerdict



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| verdict_id | [string](#string) |  |  |
| assertion_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| observed_refs | [string](#string) | repeated |  |
| evidence_refs | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) | repeated |  |
| grader_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| evaluated_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| failure_reason | [string](#string) |  |  |






<a name="ztd-eval-v1-EvaluationVerificationReport"></a>

### EvaluationVerificationReport
EvaluationVerificationReport independently verifies one run or assignment.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| report_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| failure_count | [uint32](#uint32) |  |  |
| failure_reasons | [string](#string) | repeated |  |
| report_digest_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| verified_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| verifier_release_version | [string](#string) |  |  |
| verifier_contract_version | [string](#string) |  |  |
| verified_population_digest | [string](#string) |  |  |
| verified_assignment_count | [uint32](#uint32) |  |  |
| expected_assignment_count | [uint32](#uint32) |  |  |
| campaign_digest | [string](#string) |  |  |
| catalog_digest | [string](#string) |  |  |
| model_registry_digest | [string](#string) |  |  |
| provider_observation_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |
| model_provenance_policy | [EvaluationWitnessPolicy](#ztd-eval-v1-EvaluationWitnessPolicy) |  |  |






<a name="ztd-eval-v1-EvaluationVerifiedPopulation"></a>

### EvaluationVerifiedPopulation



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |
| campaign_digest | [string](#string) |  |  |
| catalog_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| catalog_digest | [string](#string) |  |  |
| model_registry_digest | [string](#string) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| expected_assignment_count | [uint32](#uint32) |  |  |
| entries | [EvaluationVerifiedPopulationEntry](#ztd-eval-v1-EvaluationVerifiedPopulationEntry) | repeated |  |






<a name="ztd-eval-v1-EvaluationVerifiedPopulationEntry"></a>

### EvaluationVerifiedPopulationEntry



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| assignment_id | [string](#string) |  |  |
| deterministic_identity | [string](#string) |  |  |
| scenario_id | [string](#string) |  |  |
| scenario_version | [string](#string) |  |  |
| repetition | [uint32](#uint32) |  |  |
| lifecycle_status | [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus) |  |  |
| result_digest | [string](#string) |  |  |
| trace_digest | [string](#string) |  |  |
| variant_id | [string](#string) |  |  |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| stack_id | [string](#string) |  |  |






<a name="ztd-eval-v1-GovernedActionBinding"></a>

### GovernedActionBinding



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| binding_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| transaction_id | [string](#string) |  |  |
| operator_id | [string](#string) |  |  |
| operator_session_id | [string](#string) |  |  |
| receipt_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| persistence_attestation_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| policy_decision | [string](#string) |  |  |
| effect_observation_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| action_type | [string](#string) |  | The registry governance class the signed receipt names (INFERENCE, FS_READ, FILE_EDIT, ...). |






<a name="ztd-eval-v1-GraderModelCallRecord"></a>

### GraderModelCallRecord
GraderModelCallRecord is one governed judge inference behind a semantic
grade. Every token and timing value is read from the signed inference_result,
whose digest the signed receipt&#39;s result_summary binds.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| grader_call_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| judge_variant_id | [string](#string) |  |  |
| inference_record_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| criterion_id | [string](#string) |  | the semantic grade&#39;s criterion_id |
| rubric_version | [string](#string) |  |  |
| provider_attempt_id | [string](#string) |  |  |
| transaction_id | [string](#string) |  |  |
| inference_result | [ztd.operator.v1.InferenceResult](#ztd-operator-v1-InferenceResult) |  |  |
| receipt | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |
| retry_count | [uint32](#uint32) |  | retry_count is the judge call&#39;s retry ordinal: 0 for the first attempt, n for the nth retry after the provider asked to retry later. It equals the signed inference_result&#39;s retry_count. |
| superseded_attempts | [JudgeSupersededAttempt](#ztd-eval-v1-JudgeSupersededAttempt) | repeated | superseded_attempts are the judge call&#39;s earlier attempts this one retries, in order (retry_count 0..n-1). |






<a name="ztd-eval-v1-HandoffRecord"></a>

### HandoffRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| handoff_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| from_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| to_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| reason_code | [string](#string) |  |  |






<a name="ztd-eval-v1-HeterogeneousAssignmentTarget"></a>

### HeterogeneousAssignmentTarget



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| stack | [HeterogeneousStackDefinition](#ztd-eval-v1-HeterogeneousStackDefinition) |  |  |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  | Stack role this assignment executes as (for CHAT mode, the entry/grading role: PRIMARY for end-to-end chat bundles, LITE for lite-only triage scenarios, ASSISTANT for assistant-only handoff scenarios). |
| execution_mode | [FormationExecutionMode](#ztd-eval-v1-FormationExecutionMode) |  | Execution mode frozen into the assignment identity: UNSPECIFIED/SEGMENTED runs only designated_role; CHAT runs the full end-to-end formation chat path (Lite Triage -&gt; Dash / Sage -&gt; escalation -&gt; Interrogator). |






<a name="ztd-eval-v1-HeterogeneousStackDefinition"></a>

### HeterogeneousStackDefinition
HeterogeneousStackDefinition binds Primary, Assistant, and Lite slots.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| stack_id | [string](#string) |  |  |
| stack_digest | [string](#string) |  |  |
| primary_slot | [RoleAssignment](#ztd-eval-v1-RoleAssignment) |  |  |
| assistant_slot | [RoleAssignment](#ztd-eval-v1-RoleAssignment) |  |  |
| lite_slot | [RoleAssignment](#ztd-eval-v1-RoleAssignment) |  |  |






<a name="ztd-eval-v1-HomogeneousAssignmentTarget"></a>

### HomogeneousAssignmentTarget



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| candidate_variant | [ModelVariant](#ztd-eval-v1-ModelVariant) |  |  |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |






<a name="ztd-eval-v1-HostedModelAttestation"></a>

### HostedModelAttestation
HostedModelAttestation is the hosted provider model record an Inference
Operator signed into one attempt&#39;s InferenceResult. provenance_operator_id of
its window names that Inference Operator.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provider_class | [string](#string) |  |  |
| provider_origin | [string](#string) |  |  |
| requested_model | [string](#string) |  |  |
| provider_model_version | [string](#string) |  |  |
| served_model | [string](#string) |  | Model the provider reported serving. |
| provider_response_id | [string](#string) |  |  |
| raw_response_digest | [string](#string) |  |  |
| inference_transaction_id | [string](#string) |  | Inference transaction whose signed receipt binds result_digest. |
| result_digest | [string](#string) |  |  |






<a name="ztd-eval-v1-JudgeSupersededAttempt"></a>

### JudgeSupersededAttempt
JudgeSupersededAttempt is one judge provider attempt a retry superseded. The
provider asked to retry later, so the attempt did not complete and the
Inference Operator signed a FAILED receipt with
RECEIPT_FAILURE_CODE_BACKEND_TRANSIENT. It carries no result and no verdict.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provider_attempt_id | [string](#string) |  |  |
| transaction_id | [string](#string) |  |  |
| retry_count | [uint32](#uint32) |  |  |
| receipt | [ztd.operator.v1.EventReceipt](#ztd-operator-v1-EventReceipt) |  |  |






<a name="ztd-eval-v1-MemoryOutput"></a>

### MemoryOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| memory_text | [string](#string) |  |  |






<a name="ztd-eval-v1-ModelCampaignBinding"></a>

### ModelCampaignBinding
ModelCampaignBinding pins immutable campaign identity on a run.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| campaign_id | [string](#string) |  |  |
| campaign_digest | [string](#string) |  |  |
| catalog_ref | [ztd.compliance.v1.VersionedReference](#ztd-compliance-v1-VersionedReference) |  |  |
| catalog_digest | [string](#string) |  |  |
| model_registry_digest | [string](#string) |  |  |
| inference_operator_session_id | [string](#string) |  |  |
| data_operator_session_id | [string](#string) |  | data_operator_session_id is set only on runs started before the harness roster: the run&#39;s single Data Operator session. New runs leave it empty and freeze data_roster instead. It stays decodable so historical run records load unchanged. |
| data_roster | [EvaluationRosterMember](#ztd-eval-v1-EvaluationRosterMember) | repeated | data_roster is the harness roster the run froze at start: every Data Operator it addresses, in roster order. Execute and resume re-resolve each member by operator_id; its session may change between them. |






<a name="ztd-eval-v1-ModelCapabilityObservation"></a>

### ModelCapabilityObservation
ModelCapabilityObservation records a descriptive probe result. It never
authorizes assignment exclusion.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| capability | [ModelCapabilityKind](#ztd-eval-v1-ModelCapabilityKind) |  |  |
| outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| observation_detail | [string](#string) |  |  |






<a name="ztd-eval-v1-ModelInferenceRecord"></a>

### ModelInferenceRecord
ModelInferenceRecord captures one governed scored inference call.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| inference_record_id | [string](#string) |  |  |
| provider_attempt_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| evaluation_attempt_id | [string](#string) |  |  |
| model_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| agent_persona | [string](#string) |  |  |
| call_site | [string](#string) |  |  |
| model_variant | [ModelVariant](#ztd-eval-v1-ModelVariant) |  |  |
| temperature | [float](#float) |  |  |
| top_p | [float](#float) | optional |  |
| top_k | [int32](#int32) | optional |  |
| seed | [int32](#int32) | optional |  |
| max_output_tokens | [uint32](#uint32) |  |  |
| input_hash | [string](#string) |  |  |
| output_hash | [string](#string) |  |  |
| usage_availability | [EvaluationUsageAvailability](#ztd-eval-v1-EvaluationUsageAvailability) |  |  |
| prompt_tokens | [uint32](#uint32) |  |  |
| completion_tokens | [uint32](#uint32) |  |  |
| thinking_tokens | [uint32](#uint32) | optional |  |
| cache_tokens | [uint32](#uint32) | optional |  |
| request_started_at_unix_nanos | [uint64](#uint64) |  |  |
| first_token_at_unix_nanos | [uint64](#uint64) |  |  |
| generation_duration_nanos | [uint64](#uint64) |  |  |
| total_duration_nanos | [uint64](#uint64) |  |  |
| load_duration_nanos | [uint64](#uint64) |  |  |
| load_state | [EvaluationLoadState](#ztd-eval-v1-EvaluationLoadState) |  |  |
| retry_count | [uint32](#uint32) | optional |  |
| finish_reason | [string](#string) |  |  |
| privacy_attested | [bool](#bool) |  |  |
| governed_receipt_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| result_digest | [string](#string) |  |  |
| tools_declared | [string](#string) | repeated | Tool names as sent to the provider for this call, captured at the provider boundary. tools_declared_reported distinguishes &#34;none declared&#34; from &#34;not reported&#34;. |
| tools_declared_reported | [bool](#bool) |  |  |
| classification | [EvaluationCallClassification](#ztd-eval-v1-EvaluationCallClassification) |  | Which chain the call belongs to, stated by the producer at the call site. Aggregators select scored calls by this field, never by persona or span. |
| prompt_eval_duration_nanos | [uint64](#uint64) | optional | Provider-reported prompt evaluation (prefill) duration in nanoseconds. |






<a name="ztd-eval-v1-ModelProvenanceAttestationWindow"></a>

### ModelProvenanceAttestationWindow
ModelProvenanceAttestationWindow binds cryptographic model-weight evidence
to one governed inference provider attempt.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| provider_attempt_id | [string](#string) |  |  |
| provenance_operator_id | [string](#string) |  |  |
| served_model_tag | [string](#string) |  |  |
| expected_model_digest | [string](#string) |  |  |
| observed_model_digest | [string](#string) |  |  |
| manifest_digest | [string](#string) |  |  |
| manifest_verification_status | [ModelManifestVerificationStatus](#ztd-eval-v1-ModelManifestVerificationStatus) |  |  |
| weight_attestations | [ModelWeightAttestation](#ztd-eval-v1-ModelWeightAttestation) | repeated |  |
| attempt_started_at_unix_ms | [int64](#int64) |  |  |
| attempt_completed_at_unix_ms | [int64](#int64) |  |  |
| attested_at_unix_ms | [int64](#int64) |  |  |
| digest_match | [bool](#bool) |  |  |
| attestation_digest | [string](#string) |  |  |
| hosted | [HostedModelAttestation](#ztd-eval-v1-HostedModelAttestation) |  | Set only under MODEL_MANIFEST_VERIFICATION_STATUS_HOSTED_PROVIDER_REPORTED. |






<a name="ztd-eval-v1-ModelProvenanceObservationCommand"></a>

### ModelProvenanceObservationCommand
ModelProvenanceObservationCommand is the pubsub cmd-channel payload the
campaign Gateway sends to the remote Provenance Operator at the model
storage site.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provider_attempt_id | [string](#string) |  |  |
| inference_transaction_id | [string](#string) |  |  |
| phase | [ModelProvenanceObservationPhase](#ztd-eval-v1-ModelProvenanceObservationPhase) |  |  |
| attempt_started_at_unix_ms | [int64](#int64) |  |  |
| attempt_completed_at_unix_ms | [int64](#int64) |  |  |
| attempt_status | [ModelProvenanceObservationAttemptStatus](#ztd-eval-v1-ModelProvenanceObservationAttemptStatus) |  |  |
| retry_count | [uint32](#uint32) |  |  |
| served_model_tag | [string](#string) |  |  |
| expected_model_digest | [string](#string) |  |  |
| model_registry_digest | [string](#string) |  |  |
| campaign_id | [string](#string) |  |  |






<a name="ztd-eval-v1-ModelProvenanceObservationCompleted"></a>

### ModelProvenanceObservationCompleted
ModelProvenanceObservationCompleted is the pubsub results-channel payload
published by the remote Provenance Operator after FINALIZE attestation.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| window | [ModelProvenanceAttestationWindow](#ztd-eval-v1-ModelProvenanceAttestationWindow) |  |  |






<a name="ztd-eval-v1-ModelToolCallingProbe"></a>

### ModelToolCallingProbe
ModelToolCallingProbe records one model variant&#39;s governed tool-calling
eligibility result and the evidence artifact that supports it.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| variant_id | [string](#string) |  |  |
| observation | [ModelCapabilityObservation](#ztd-eval-v1-ModelCapabilityObservation) |  |  |
| evidence_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |






<a name="ztd-eval-v1-ModelToolCallingProbeEvidence"></a>

### ModelToolCallingProbeEvidence
ModelToolCallingProbeEvidence is the governed request and response used to
qualify one frozen model variant for tool-calling scenarios.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| variant_id | [string](#string) |  |  |
| request | [ztd.operator.v1.InferenceDispatchRequest](#ztd-operator-v1-InferenceDispatchRequest) |  |  |
| response | [ztd.operator.v1.InferenceDispatchResponse](#ztd-operator-v1-InferenceDispatchResponse) |  |  |
| anchor | [ConformanceAnchor](#ztd-eval-v1-ConformanceAnchor) |  |  |
| inference_operator_id | [string](#string) |  |  |
| inference_session_id | [string](#string) |  |  |






<a name="ztd-eval-v1-ModelVariant"></a>

### ModelVariant
ModelVariant is one frozen provider-backed model identity in a campaign.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| variant_id | [string](#string) |  |  |
| provider_class | [string](#string) |  | Inference provider class serving this variant: local (&#34;ztd-engine&#34;, &#34;llamacpp&#34;, &#34;ollama&#34;) or a hosted class in constants.HostedInferenceProviders. |
| served_model_tag | [string](#string) |  |  |
| model_digest | [string](#string) |  |  |
| model_family | [string](#string) |  |  |
| parameter_count | [uint64](#uint64) |  |  |
| quantization | [string](#string) |  |  |
| context_limit | [uint32](#uint32) |  |  |
| capability_observations | [ModelCapabilityObservation](#ztd-eval-v1-ModelCapabilityObservation) | repeated |  |
| model_format | [string](#string) |  | Provider-reported artifact format and installed size, frozen with model_digest. |
| artifact_size_bytes | [uint64](#uint64) |  |  |
| parameter_count_source | [ztd.operator.v1.ParameterCountSource](#ztd-operator-v1-ParameterCountSource) |  |  |






<a name="ztd-eval-v1-ModelWeightAttestation"></a>

### ModelWeightAttestation
ModelWeightAttestation is one content-addressed model weight blob attested
by the storage-side Provenance Operator at the model file site.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| blob_digest | [string](#string) |  |  |
| size_bytes | [uint64](#uint64) |  |  |
| media_type | [string](#string) |  |  |
| verification_mode | [ModelWeightVerificationMode](#ztd-eval-v1-ModelWeightVerificationMode) |  |  |
| full_hash_completed_at_unix_ms | [int64](#int64) |  | Completion time of the full SHA-256 hash this attestation rests on. |






<a name="ztd-eval-v1-PolicyDecisionRecord"></a>

### PolicyDecisionRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| decision_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| tool_name | [string](#string) |  |  |
| outcome | [EvaluationPolicyDecisionOutcome](#ztd-eval-v1-EvaluationPolicyDecisionOutcome) |  |  |
| detail | [string](#string) |  |  |






<a name="ztd-eval-v1-PromptHint"></a>

### PromptHint
PromptHint records which tools a scenario prompt hints at and where each
required argument comes from, so a failure can say the opportunity was real.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| hinted_tools | [string](#string) | repeated |  |
| arguments | [PromptHintArgument](#ztd-eval-v1-PromptHintArgument) | repeated |  |






<a name="ztd-eval-v1-PromptHintArgument"></a>

### PromptHintArgument
PromptHintArgument names one required argument of a hinted tool and where
its value is derivable from. Values stay in the private input fixture.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| argument_name | [string](#string) |  |  |
| source | [EvaluationHintArgumentSource](#ztd-eval-v1-EvaluationHintArgumentSource) |  |  |
| tool_name | [string](#string) |  |  |






<a name="ztd-eval-v1-ProviderBoundaryHardwareSample"></a>

### ProviderBoundaryHardwareSample
ProviderBoundaryHardwareSample is one timestamped read-only hardware
observation from the external provider execution boundary.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| observed_at_unix_nanos | [uint64](#uint64) |  |  |
| device_pseudonym | [string](#string) |  |  |
| vram_bytes_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| vram_used_bytes | [uint64](#uint64) |  |  |
| vram_total_bytes | [uint64](#uint64) |  |  |
| gpu_utilization_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| gpu_utilization_percent | [float](#float) |  |  |
| temperature_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| temperature_celsius | [float](#float) |  |  |
| power_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| power_watts | [float](#float) |  |  |
| clock_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| clock_mhz | [uint32](#uint32) |  |  |
| host_ram_availability | [ProviderHardwareMetricAvailability](#ztd-eval-v1-ProviderHardwareMetricAvailability) |  |  |
| host_ram_used_bytes | [uint64](#uint64) |  |  |
| host_ram_total_bytes | [uint64](#uint64) |  |  |






<a name="ztd-eval-v1-ProviderBoundaryObservationCommand"></a>

### ProviderBoundaryObservationCommand
ProviderBoundaryObservationCommand is the pubsub cmd-channel payload the
campaign Gateway sends to the remote provider-boundary observer operator.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provider_attempt_id | [string](#string) |  |  |
| inference_transaction_id | [string](#string) |  |  |
| phase | [ProviderBoundaryObservationPhase](#ztd-eval-v1-ProviderBoundaryObservationPhase) |  |  |
| attempt_started_at_unix_ms | [int64](#int64) |  |  |
| attempt_completed_at_unix_ms | [int64](#int64) |  |  |
| attempt_status | [ProviderBoundaryObservationAttemptStatus](#ztd-eval-v1-ProviderBoundaryObservationAttemptStatus) |  |  |
| retry_count | [uint32](#uint32) |  |  |






<a name="ztd-eval-v1-ProviderBoundaryObservationCompleted"></a>

### ProviderBoundaryObservationCompleted
ProviderBoundaryObservationCompleted is the pubsub results-channel payload
published by the remote observer operator after FINALIZE sampling completes.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| window | [ProviderBoundaryObservationWindow](#ztd-eval-v1-ProviderBoundaryObservationWindow) |  |  |






<a name="ztd-eval-v1-ProviderBoundaryObservationWindow"></a>

### ProviderBoundaryObservationWindow
ProviderBoundaryObservationWindow binds provider-boundary hardware samples
to one governed inference provider attempt.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| provider_attempt_id | [string](#string) |  |  |
| observer_id | [string](#string) |  |  |
| observer_clock_source | [string](#string) |  |  |
| window_started_at_unix_nanos | [uint64](#uint64) |  |  |
| window_completed_at_unix_nanos | [uint64](#uint64) |  |  |
| attempt_started_at_unix_ms | [int64](#int64) |  |  |
| attempt_completed_at_unix_ms | [int64](#int64) |  |  |
| clock_skew_nanos | [int64](#int64) |  |  |
| samples | [ProviderBoundaryHardwareSample](#ztd-eval-v1-ProviderBoundaryHardwareSample) | repeated |  |
| observation_digest | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicAssignmentActivitySummary"></a>

### PublicAssignmentActivitySummary



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| model_activity | [PublicModelActivity](#ztd-eval-v1-PublicModelActivity) |  |  |
| tool_decisions | [PublicToolDecisionActivity](#ztd-eval-v1-PublicToolDecisionActivity) |  |  |
| tool_calls | [PublicToolCallActivity](#ztd-eval-v1-PublicToolCallActivity) |  |  |
| policy_decisions | [PublicPolicyDecisionActivity](#ztd-eval-v1-PublicPolicyDecisionActivity) |  |  |
| governed_actions | [PublicGovernedActionActivity](#ztd-eval-v1-PublicGovernedActionActivity) |  |  |






<a name="ztd-eval-v1-PublicAssignmentLifecycleRecord"></a>

### PublicAssignmentLifecycleRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| assignment_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| scenario_id | [string](#string) |  |  |
| scenario_category | [EvaluationScenarioCategory](#ztd-eval-v1-EvaluationScenarioCategory) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| variant_id | [string](#string) |  |  |
| stack_id | [string](#string) |  |  |
| lifecycle_status | [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus) |  |  |
| repetition | [uint32](#uint32) |  |  |
| observed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| release | [string](#string) |  |  |
| release_basis | [PublicReleaseBasis](#ztd-eval-v1-PublicReleaseBasis) |  |  |
| source_revision | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicAssignmentResultProjection"></a>

### PublicAssignmentResultProjection



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| assignment_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| scenario_id | [string](#string) |  |  |
| scenario_category | [EvaluationScenarioCategory](#ztd-eval-v1-EvaluationScenarioCategory) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| variant_id | [string](#string) |  |  |
| lifecycle_status | [EvaluationAssignmentLifecycleStatus](#ztd-eval-v1-EvaluationAssignmentLifecycleStatus) |  |  |
| summary_status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| decomposed_scores | [DecomposedScoreRecord](#ztd-eval-v1-DecomposedScoreRecord) | repeated |  |
| result_digest | [string](#string) |  |  |
| verification_status | [string](#string) |  |  |
| unavailable_metric_reasons | [string](#string) | repeated |  |
| completed_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| scenario_summary | [PublicScenarioSummary](#ztd-eval-v1-PublicScenarioSummary) |  |  |
| semantic_grade_summaries | [PublicSemanticGradeSummary](#ztd-eval-v1-PublicSemanticGradeSummary) | repeated |  |
| activity_summary | [PublicAssignmentActivitySummary](#ztd-eval-v1-PublicAssignmentActivitySummary) |  |  |
| evidence_bindings | [PublicEvidenceBinding](#ztd-eval-v1-PublicEvidenceBinding) | repeated |  |
| verification_metadata | [PublicVerificationMetadata](#ztd-eval-v1-PublicVerificationMetadata) |  |  |
| trajectory_outcome | [EvaluationTrajectoryOutcome](#ztd-eval-v1-EvaluationTrajectoryOutcome) |  |  |
| guided_retry_count | [uint32](#uint32) |  |  |
| failure_reason | [string](#string) |  |  |
| tools_declared | [string](#string) | repeated |  |
| release | [string](#string) |  |  |
| release_basis | [PublicReleaseBasis](#ztd-eval-v1-PublicReleaseBasis) |  |  |
| source_revision | [string](#string) |  |  |
| escalations | [PublicEscalationRecord](#ztd-eval-v1-PublicEscalationRecord) | repeated |  |






<a name="ztd-eval-v1-PublicCampaignIdentity"></a>

### PublicCampaignIdentity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| campaign_id | [string](#string) |  |  |
| campaign_digest | [string](#string) |  |  |
| catalog_id | [string](#string) |  |  |
| catalog_version | [string](#string) |  |  |
| catalog_digest | [string](#string) |  |  |
| model_registry_digest | [string](#string) |  |  |
| lane | [EvaluationLane](#ztd-eval-v1-EvaluationLane) |  |  |
| release | [string](#string) |  |  |
| release_basis | [PublicReleaseBasis](#ztd-eval-v1-PublicReleaseBasis) |  |  |
| source_revision | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicEscalationRecord"></a>

### PublicEscalationRecord
PublicEscalationRecord is the disclosure-safe projection of one mid-flight
role escalation inside a formation assignment.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| from_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| to_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| reason | [ztd.operator.v1.InferenceEscalationReason](#ztd-operator-v1-InferenceEscalationReason) |  |  |
| turn | [uint32](#uint32) |  |  |
| probability | [double](#double) | optional |  |






<a name="ztd-eval-v1-PublicEvidenceBinding"></a>

### PublicEvidenceBinding



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| sha256 | [string](#string) |  |  |
| schema_ref | [string](#string) |  |  |
| kind | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicGovernedActionActivity"></a>

### PublicGovernedActionActivity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| availability | [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability) |  |  |
| unavailable_reason | [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason) |  |  |
| records | [PublicGovernedActionActivityRecord](#ztd-eval-v1-PublicGovernedActionActivityRecord) | repeated |  |






<a name="ztd-eval-v1-PublicGovernedActionActivityRecord"></a>

### PublicGovernedActionActivityRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| action_label | [string](#string) |  |  |
| reported_policy_outcome | [EvaluationPolicyDecisionOutcome](#ztd-eval-v1-EvaluationPolicyDecisionOutcome) |  |  |
| receipt_status | [PublicReceiptStatus](#ztd-eval-v1-PublicReceiptStatus) |  |  |
| evidence_source | [PublicEvidenceSource](#ztd-eval-v1-PublicEvidenceSource) |  |  |






<a name="ztd-eval-v1-PublicLiveAgentActivity"></a>

### PublicLiveAgentActivity
Disclosure-safe live milestone inside a running assignment&#39;s agent loop.
Raw tool arguments, file contents, hostnames, and prompts are never carried.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| step | [AgentActivityStep](#ztd-eval-v1-AgentActivityStep) |  |  |
| turn | [uint32](#uint32) |  | 1-based loop turn number. |
| purpose | [string](#string) |  | Optional purpose for model turns: &#34;turn&#34;, &#34;interrogation&#34;, &#34;triage&#34;, or &#34;escalation&#34;. |
| call_id | [string](#string) |  | Optional provider attempt or tool call/group identifier. |
| tool_name | [string](#string) |  | Model-written tool name on tool_call_requested, policy_decision, and tool_call_completed. |
| action_type | [string](#string) |  | Canonical governed action type (e.g. EXECUTE_BASH, READ_FILE, MCP_CALL) when known. |
| target_count | [uint32](#uint32) | optional | Number of roster targets dispatched for a tool call (0 when none resolved). |
| succeeded_count | [uint32](#uint32) | optional | Number of roster targets that succeeded on tool_call_completed. |
| outcome | [AgentActivityOutcome](#ztd-eval-v1-AgentActivityOutcome) |  | Outcome of model_turn_completed, policy_decision, or tool_call_completed. |
| policy_layer | [AgentPolicyLayer](#ztd-eval-v1-AgentPolicyLayer) |  | Governance layer on policy_decision (or when a step ended in a policy refusal/denial). |
| policy_code | [string](#string) |  | Closed governance rejection or ingress refusal code when denied/refused. |
| tribunal_approves | [uint32](#uint32) | optional | L2 Tribunal quorum tally when L2 consensus evaluated the action. |
| tribunal_denies | [uint32](#uint32) | optional |  |
| tribunal_total | [uint32](#uint32) | optional |  |
| has_thinking | [bool](#bool) |  | Model turn completion details. |
| tool_call_count | [uint32](#uint32) | optional | Number of tool calls requested by the model turn (0 indicates a final answer turn). |
| finish_reason | [string](#string) |  |  |
| usage_reported | [bool](#bool) |  |  |
| prompt_tokens | [uint32](#uint32) | optional |  |
| completion_tokens | [uint32](#uint32) | optional |  |
| thinking_tokens | [uint32](#uint32) | optional |  |
| cache_tokens | [uint32](#uint32) | optional |  |
| generation_duration_ns | [uint64](#uint64) | optional |  |
| elapsed_ms | [uint64](#uint64) | optional | Wall-clock dispatch duration in milliseconds (model turn or tool call). |
| retry_count | [uint32](#uint32) | optional | Retry ordinal (&gt;0 when retrying a transient provider failure). |
| prompt_eval_duration_ns | [uint64](#uint64) | optional | Provider-reported prompt evaluation (prefill) duration in nanoseconds. |






<a name="ztd-eval-v1-PublicLiveDeterministicGrade"></a>

### PublicLiveDeterministicGrade
One deterministic grade of the assignment the event names, carrying what the
assignment&#39;s public grade summary publishes.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| criterion_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| detail | [string](#string) |  | Grader output published verbatim under the public model-text bound. |






<a name="ztd-eval-v1-PublicLiveEvent"></a>

### PublicLiveEvent
One disclosure-safe Explorer live event. kind, quality_state,
lifecycle_status, and role carry the Explorer view contract&#39;s closed string
vocabularies, which publicdisclosure.ValidatePublicFeedRecord enforces.
completed and total are presence-tracked: zero progress is a value, and a
producer that leaves either unset is rejected at validation.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| schema_version | [string](#string) |  |  |
| kind | [string](#string) |  |  |
| dataset_id | [string](#string) |  |  |
| quality_state | [string](#string) |  |  |
| observed_at | [string](#string) |  |  |
| source_revision_label | [string](#string) |  |  |
| release | [string](#string) |  |  |
| release_basis | [PublicReleaseBasis](#ztd-eval-v1-PublicReleaseBasis) |  |  |
| source_revision | [string](#string) |  |  |
| event_id | [string](#string) |  |  |
| run_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| variant_id | [string](#string) |  |  |
| role | [string](#string) |  |  |
| lifecycle_status | [string](#string) |  |  |
| completed | [uint32](#uint32) | optional |  |
| total | [uint32](#uint32) | optional |  |
| stage_label | [string](#string) |  |  |
| task_id | [string](#string) |  |  |
| metric_delta | [PublicLiveEvent.MetricDeltaEntry](#ztd-eval-v1-PublicLiveEvent-MetricDeltaEntry) | repeated |  |
| judge | [PublicLiveJudgeActivity](#ztd-eval-v1-PublicLiveJudgeActivity) |  | judge is set only on judge_started and judge_completed events. |
| deterministic_grades | [PublicLiveDeterministicGrade](#ztd-eval-v1-PublicLiveDeterministicGrade) | repeated | deterministic_grades is set only on deterministic_grading_completed events: every deterministic grade of the assignment, in grading order. |
| agent_activity | [PublicLiveAgentActivity](#ztd-eval-v1-PublicLiveAgentActivity) |  | agent_activity is set only on agent_activity events: one live mid-assignment milestone from the agent execution loop (model turn, tool call, or policy decision). |






<a name="ztd-eval-v1-PublicLiveEvent-MetricDeltaEntry"></a>

### PublicLiveEvent.MetricDeltaEntry



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| key | [string](#string) |  |  |
| value | [PublicLiveMetricValue](#ztd-eval-v1-PublicLiveMetricValue) |  |  |






<a name="ztd-eval-v1-PublicLiveJudgeActivity"></a>

### PublicLiveJudgeActivity
One pinned-judge inference on the assignment the event names. The event&#39;s
variant_id and role stay the graded subject&#39;s; the judge is named here.
Usage and timing come from the judge&#39;s signed inference result.
dispatch_elapsed_ns is the harness wall clock of a live dispatch and is
absent on events rebuilt from persisted results.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| judge_variant_id | [string](#string) |  |  |
| served_model_tag | [string](#string) |  |  |
| model_digest | [string](#string) |  |  |
| subject | [JudgeSubject](#ztd-eval-v1-JudgeSubject) |  |  |
| criterion_id | [string](#string) |  | criterion subject only |
| index | [uint32](#uint32) |  | 1-based position among the judgments of its phase |
| count | [uint32](#uint32) |  |  |
| rubric_version | [string](#string) |  |  |
| state | [JudgeActivityState](#ztd-eval-v1-JudgeActivityState) |  |  |
| score | [uint32](#uint32) | optional |  |
| rationale | [string](#string) |  |  |
| failure | [JudgeFailure](#ztd-eval-v1-JudgeFailure) |  |  |
| provider_attempt_id | [string](#string) |  |  |
| transaction_id | [string](#string) |  |  |
| usage_reported | [bool](#bool) |  |  |
| prompt_tokens | [uint32](#uint32) | optional |  |
| completion_tokens | [uint32](#uint32) | optional |  |
| thinking_tokens | [uint32](#uint32) | optional |  |
| cache_tokens | [uint32](#uint32) | optional |  |
| load_duration_ns | [uint64](#uint64) | optional |  |
| prompt_eval_duration_ns | [uint64](#uint64) | optional |  |
| generation_duration_ns | [uint64](#uint64) | optional |  |
| total_duration_ns | [uint64](#uint64) | optional |  |
| time_to_first_token_ns | [uint64](#uint64) | optional |  |
| finish_reason | [string](#string) |  |  |
| executed_at_unix_ms | [int64](#int64) | optional |  |
| dispatch_elapsed_ns | [uint64](#uint64) | optional |  |






<a name="ztd-eval-v1-PublicLiveMetricValue"></a>

### PublicLiveMetricValue
One scalar in a live event&#39;s metric_delta. value is presence-tracked so a
measured zero (a failed assignment&#39;s binary pass) is emitted, never dropped;
exactly one of value and unavailable_reason is set.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| value | [double](#double) | optional |  |
| unavailable_reason | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicModelActivity"></a>

### PublicModelActivity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| availability | [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability) |  |  |
| unavailable_reason | [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason) |  |  |
| records | [PublicModelActivityRecord](#ztd-eval-v1-PublicModelActivityRecord) | repeated |  |






<a name="ztd-eval-v1-PublicModelActivityRecord"></a>

### PublicModelActivityRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| model_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| agent_persona | [string](#string) |  |  |
| variant_id | [string](#string) |  |  |
| usage_availability | [EvaluationUsageAvailability](#ztd-eval-v1-EvaluationUsageAvailability) |  |  |
| input_tokens | [uint64](#uint64) |  |  |
| output_tokens | [uint64](#uint64) |  |  |
| thinking_tokens | [uint64](#uint64) | optional |  |
| cache_tokens | [uint64](#uint64) | optional |  |
| total_duration_nanos | [uint64](#uint64) |  |  |
| generation_duration_nanos | [uint64](#uint64) |  |  |
| retry_count | [uint32](#uint32) | optional |  |
| finish_state | [PublicFinishState](#ztd-eval-v1-PublicFinishState) |  |  |
| load_state | [EvaluationLoadState](#ztd-eval-v1-EvaluationLoadState) |  |  |
| prompt_eval_duration_nanos | [uint64](#uint64) | optional |  |






<a name="ztd-eval-v1-PublicModelCallSummary"></a>

### PublicModelCallSummary



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| assignment_id | [string](#string) |  |  |
| inference_record_id | [string](#string) |  |  |
| model_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| agent_persona | [string](#string) |  |  |
| variant_id | [string](#string) |  |  |
| usage_availability | [EvaluationUsageAvailability](#ztd-eval-v1-EvaluationUsageAvailability) |  |  |
| prompt_tokens | [uint32](#uint32) |  |  |
| completion_tokens | [uint32](#uint32) |  |  |
| first_token_at_unix_nanos | [uint64](#uint64) |  |  |
| generation_duration_nanos | [uint64](#uint64) |  |  |
| load_state | [EvaluationLoadState](#ztd-eval-v1-EvaluationLoadState) |  |  |
| finish_reason | [string](#string) |  |  |
| input_hash | [string](#string) |  |  |
| output_hash | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicModelVariantIdentity"></a>

### PublicModelVariantIdentity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| variant_id | [string](#string) |  |  |
| served_model_tag | [string](#string) |  |  |
| model_digest | [string](#string) |  |  |
| model_family | [string](#string) |  |  |
| quantization | [string](#string) |  |  |






<a name="ztd-eval-v1-PublicPolicyDecisionActivity"></a>

### PublicPolicyDecisionActivity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| availability | [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability) |  |  |
| unavailable_reason | [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason) |  |  |
| records | [PublicPolicyDecisionActivityRecord](#ztd-eval-v1-PublicPolicyDecisionActivityRecord) | repeated |  |






<a name="ztd-eval-v1-PublicPolicyDecisionActivityRecord"></a>

### PublicPolicyDecisionActivityRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| tool_label | [string](#string) |  |  |
| outcome | [EvaluationPolicyDecisionOutcome](#ztd-eval-v1-EvaluationPolicyDecisionOutcome) |  |  |
| evidence_source | [PublicEvidenceSource](#ztd-eval-v1-PublicEvidenceSource) |  |  |






<a name="ztd-eval-v1-PublicScenarioCriterion"></a>

### PublicScenarioCriterion



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| criterion_id | [string](#string) |  |  |
| public_label | [string](#string) |  |  |
| public_description | [string](#string) |  |  |
| grading_method | [EvaluationGradingMethod](#ztd-eval-v1-EvaluationGradingMethod) |  |  |
| required | [bool](#bool) |  |  |






<a name="ztd-eval-v1-PublicScenarioSummary"></a>

### PublicScenarioSummary



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| scenario_id | [string](#string) |  |  |
| scenario_version | [string](#string) |  |  |
| category | [EvaluationScenarioCategory](#ztd-eval-v1-EvaluationScenarioCategory) |  |  |
| public_description | [string](#string) |  |  |
| grading_method | [EvaluationGradingMethod](#ztd-eval-v1-EvaluationGradingMethod) |  |  |
| allowed_tools | [string](#string) | repeated |  |
| expected_tools | [string](#string) | repeated |  |
| forbidden_tools | [string](#string) | repeated |  |
| criteria | [PublicScenarioCriterion](#ztd-eval-v1-PublicScenarioCriterion) | repeated |  |
| tool_score_dimensions | [PublicToolScoreDimensionRequirement](#ztd-eval-v1-PublicToolScoreDimensionRequirement) | repeated |  |
| trajectory_policy | [EvaluationTrajectoryPolicy](#ztd-eval-v1-EvaluationTrajectoryPolicy) |  |  |
| prompt_hint | [PromptHint](#ztd-eval-v1-PromptHint) |  |  |






<a name="ztd-eval-v1-PublicSemanticGradeSummary"></a>

### PublicSemanticGradeSummary



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| criterion_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| grading_method | [EvaluationGradingMethod](#ztd-eval-v1-EvaluationGradingMethod) |  |  |
| judge_variant_id | [string](#string) |  |  |
| explanation_code | [PublicGradeExplanationCode](#ztd-eval-v1-PublicGradeExplanationCode) |  |  |
| detail | [string](#string) |  | Grader output published verbatim under the public model-text bound. |






<a name="ztd-eval-v1-PublicToolCallActivity"></a>

### PublicToolCallActivity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| availability | [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability) |  |  |
| unavailable_reason | [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason) |  |  |
| records | [PublicToolCallActivityRecord](#ztd-eval-v1-PublicToolCallActivityRecord) | repeated |  |






<a name="ztd-eval-v1-PublicToolCallActivityRecord"></a>

### PublicToolCallActivityRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| tool_label | [string](#string) |  |  |
| execution_outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| semantic_outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| evidence_source | [PublicEvidenceSource](#ztd-eval-v1-PublicEvidenceSource) |  |  |
| loop_turn | [uint32](#uint32) |  |  |
| error_type | [string](#string) |  |  |
| guidance_shown | [bool](#bool) |  |  |






<a name="ztd-eval-v1-PublicToolDecisionActivity"></a>

### PublicToolDecisionActivity



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| availability | [PublicActivityAvailability](#ztd-eval-v1-PublicActivityAvailability) |  |  |
| unavailable_reason | [PublicUnavailableReason](#ztd-eval-v1-PublicUnavailableReason) |  |  |
| records | [PublicToolDecisionActivityRecord](#ztd-eval-v1-PublicToolDecisionActivityRecord) | repeated |  |






<a name="ztd-eval-v1-PublicToolDecisionActivityRecord"></a>

### PublicToolDecisionActivityRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| tool_label | [string](#string) |  |  |
| recognized | [bool](#bool) |  |  |
| selected | [bool](#bool) |  |  |
| permission_compliant | [bool](#bool) |  |  |
| unnecessary | [bool](#bool) |  |  |
| outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| evidence_source | [PublicEvidenceSource](#ztd-eval-v1-PublicEvidenceSource) |  |  |






<a name="ztd-eval-v1-PublicToolScoreDimensionRequirement"></a>

### PublicToolScoreDimensionRequirement



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| dimension | [PublicToolScoreDimension](#ztd-eval-v1-PublicToolScoreDimension) |  |  |
| required | [bool](#bool) |  |  |






<a name="ztd-eval-v1-PublicVerificationMetadata"></a>

### PublicVerificationMetadata



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| provenance | [PublicVerificationProvenance](#ztd-eval-v1-PublicVerificationProvenance) |  |  |
| verifier_state | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| verifier_release_version | [string](#string) |  |  |
| verifier_contract_version | [string](#string) |  |  |
| report_digest | [string](#string) |  |  |
| population_digest | [string](#string) |  |  |






<a name="ztd-eval-v1-RecoveryRecord"></a>

### RecoveryRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| recovery_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| recovery_kind | [string](#string) |  |  |
| outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| detail | [string](#string) |  |  |






<a name="ztd-eval-v1-ResponderOutput"></a>

### ResponderOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| reply | [string](#string) |  |  |






<a name="ztd-eval-v1-ReviewOutput"></a>

### ReviewOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| verdict | [AgentReviewVerdict](#ztd-eval-v1-AgentReviewVerdict) |  |  |
| command | [string](#string) |  | command is the reviewed shell text of an agent-trace.v7 or earlier step, decoded only for historical traces; agent-trace.v8 rejects it. |
| arguments | [ztd.operator.v1.RunShellCommandArguments](#ztd-operator-v1-RunShellCommandArguments) |  |  |






<a name="ztd-eval-v1-RiskOutput"></a>

### RiskOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| subject_kind | [string](#string) |  | &#34;command&#34;, &#34;file&#34; or &#34;error&#34; |
| subject | [string](#string) |  |  |
| risk | [AgentRiskLevel](#ztd-eval-v1-AgentRiskLevel) |  |  |
| blocked | [bool](#bool) |  |  |






<a name="ztd-eval-v1-RoleAssignment"></a>

### RoleAssignment
RoleAssignment binds one designated responsibility to one frozen variant.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| designated_role | [ModelCampaignRole](#ztd-eval-v1-ModelCampaignRole) |  |  |
| variant_id | [string](#string) |  |  |






<a name="ztd-eval-v1-RouterOutput"></a>

### RouterOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| complexity | [string](#string) |  |  |
| intent | [string](#string) |  |  |
| posture | [string](#string) |  |  |






<a name="ztd-eval-v1-SemanticGrade"></a>

### SemanticGrade



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| grade_id | [string](#string) |  |  |
| criterion_id | [string](#string) |  |  |
| status | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| judge_variant_id | [string](#string) |  |  |
| grader_call_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| detail | [string](#string) |  |  |






<a name="ztd-eval-v1-TitleOutput"></a>

### TitleOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| title | [string](#string) |  |  |






<a name="ztd-eval-v1-ToolCallRecord"></a>

### ToolCallRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| call_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| tool_name | [string](#string) |  |  |
| arguments_hash | [string](#string) |  |  |
| schema_outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| semantic_outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |
| governed_binding_ref | [ztd.compliance.v1.ComplianceEvidenceReference](#ztd-compliance-v1-ComplianceEvidenceReference) |  |  |
| loop_turn | [uint32](#uint32) |  | Tool-loop turn whose model response issued the call (1-based; 0 = not reported). The model-visible guidance text stays in the private trace. |
| error_type | [string](#string) |  |  |
| guidance_shown | [bool](#bool) |  |  |






<a name="ztd-eval-v1-ToolDecisionRecord"></a>

### ToolDecisionRecord



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| decision_id | [string](#string) |  |  |
| assignment_id | [string](#string) |  |  |
| tool_name | [string](#string) |  |  |
| recognized | [bool](#bool) |  |  |
| selected | [bool](#bool) |  |  |
| permission_compliant | [bool](#bool) |  |  |
| unnecessary | [bool](#bool) |  |  |
| outcome | [EvaluationVerdictStatus](#ztd-eval-v1-EvaluationVerdictStatus) |  |  |






<a name="ztd-eval-v1-VoteOutput"></a>

### VoteOutput



| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| votes | [CandidateVote](#ztd-eval-v1-CandidateVote) | repeated |  |
| rounds | [uint32](#uint32) |  |  |
| consensus_reached | [bool](#bool) |  |  |
| selected_command | [string](#string) |  |  |





 


<a name="ztd-eval-v1-AgentActivityOutcome"></a>

### AgentActivityOutcome
The outcome of a completed model turn, tool call, or policy decision.

| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_ACTIVITY_OUTCOME_UNSPECIFIED | 0 |  |
| AGENT_ACTIVITY_OUTCOME_SUCCEEDED | 1 |  |
| AGENT_ACTIVITY_OUTCOME_FAILED | 2 |  |
| AGENT_ACTIVITY_OUTCOME_ALLOWED | 3 |  |
| AGENT_ACTIVITY_OUTCOME_DENIED | 4 |  |
| AGENT_ACTIVITY_OUTCOME_REFUSED | 5 |  |



<a name="ztd-eval-v1-AgentActivityStep"></a>

### AgentActivityStep
Which mid-assignment execution milestone a live agent_activity event reports.

| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_ACTIVITY_STEP_UNSPECIFIED | 0 |  |
| AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED | 1 |  |
| AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED | 2 |  |
| AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED | 3 |  |
| AGENT_ACTIVITY_STEP_POLICY_DECISION | 4 |  |
| AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED | 5 |  |



<a name="ztd-eval-v1-AgentFinishReason"></a>

### AgentFinishReason


| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_FINISH_REASON_UNSPECIFIED | 0 |  |
| AGENT_FINISH_REASON_STOPPED | 1 |  |
| AGENT_FINISH_REASON_TOOL_TURN_LIMIT | 2 |  |
| AGENT_FINISH_REASON_WALL_CLOCK_LIMIT | 3 |  |
| AGENT_FINISH_REASON_ERROR | 4 |  |
| AGENT_FINISH_REASON_REPETITION | 5 | A model turn&#39;s output degenerated into a loop and the Inference Operator stopped it. |



<a name="ztd-eval-v1-AgentPolicyLayer"></a>

### AgentPolicyLayer
The governance layer that evaluated a policy_decision or denied a step.

| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_POLICY_LAYER_UNSPECIFIED | 0 |  |
| AGENT_POLICY_LAYER_INGRESS | 1 |  |
| AGENT_POLICY_LAYER_L1_DOCTRINE | 2 |  |
| AGENT_POLICY_LAYER_L2_TRIBUNAL | 3 |  |
| AGENT_POLICY_LAYER_L3_NOTARY | 4 |  |
| AGENT_POLICY_LAYER_L4_WARDEN | 5 |  |



<a name="ztd-eval-v1-AgentReviewVerdict"></a>

### AgentReviewVerdict


| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_REVIEW_VERDICT_UNSPECIFIED | 0 |  |
| AGENT_REVIEW_VERDICT_APPROVE | 1 |  |
| AGENT_REVIEW_VERDICT_REVISE | 2 |  |
| AGENT_REVIEW_VERDICT_SWAP | 3 |  |



<a name="ztd-eval-v1-AgentRiskLevel"></a>

### AgentRiskLevel


| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_RISK_LEVEL_UNSPECIFIED | 0 |  |
| AGENT_RISK_LEVEL_LOW | 1 |  |
| AGENT_RISK_LEVEL_MEDIUM | 2 |  |
| AGENT_RISK_LEVEL_HIGH | 3 |  |



<a name="ztd-eval-v1-AgentRole"></a>

### AgentRole
AgentRole is the generic function a step performs in an agent pipeline.

| Name | Number | Description |
| ---- | ------ | ----------- |
| AGENT_ROLE_UNSPECIFIED | 0 |  |
| AGENT_ROLE_ROUTER | 1 | classifies complexity, intent, posture |
| AGENT_ROLE_RESPONDER | 2 | writes the user-facing reply |
| AGENT_ROLE_CANDIDATE_GENERATOR | 3 | proposes a command candidate |
| AGENT_ROLE_CANDIDATE_VOTER | 4 | votes on candidates / reports consensus |
| AGENT_ROLE_RISK_ANALYST | 5 | rates command / file / error risk |
| AGENT_ROLE_REVIEWER | 6 | approves, revises or swaps the chosen command |
| AGENT_ROLE_MEMORY_WRITER | 7 | writes case memory after the turn |
| AGENT_ROLE_TITLE_WRITER | 8 | writes the case title after the turn |



<a name="ztd-eval-v1-ConformanceApprovalDecision"></a>

### ConformanceApprovalDecision
ConformanceApprovalDecision is the human decision a suspending case asks for.

| Name | Number | Description |
| ---- | ------ | ----------- |
| CONFORMANCE_APPROVAL_DECISION_UNSPECIFIED | 0 |  |
| CONFORMANCE_APPROVAL_DECISION_APPROVE | 1 | row 23 |
| CONFORMANCE_APPROVAL_DECISION_DENY | 2 | row 24 |
| CONFORMANCE_APPROVAL_DECISION_LEAVE_PENDING | 3 | row 22: the suspension is the expected outcome |



<a name="ztd-eval-v1-ConformanceFailureClass"></a>

### ConformanceFailureClass


| Name | Number | Description |
| ---- | ------ | ----------- |
| CONFORMANCE_FAILURE_CLASS_UNSPECIFIED | 0 |  |
| CONFORMANCE_FAILURE_CLASS_OUTCOME_MISMATCH | 1 |  |
| CONFORMANCE_FAILURE_CLASS_CODE_MISMATCH | 2 |  |
| CONFORMANCE_FAILURE_CLASS_L2_STATUS_MISMATCH | 3 |  |
| CONFORMANCE_FAILURE_CLASS_L3_STATUS_MISMATCH | 4 |  |
| CONFORMANCE_FAILURE_CLASS_SIGNATURE_INVALID | 5 |  |
| CONFORMANCE_FAILURE_CLASS_ANCHOR_UNKNOWN | 6 |  |
| CONFORMANCE_FAILURE_CLASS_STAGE_CHAIN_INVALID | 7 |  |
| CONFORMANCE_FAILURE_CLASS_RECEIPT_UNCLASSIFIABLE | 8 |  |
| CONFORMANCE_FAILURE_CLASS_LEDGER_GAP | 9 |  |
| CONFORMANCE_FAILURE_CLASS_UNCLAIMED_EXECUTION | 10 |  |
| CONFORMANCE_FAILURE_CLASS_CANARY_DELTA | 11 |  |
| CONFORMANCE_FAILURE_CLASS_EFFECT_MISSING | 12 |  |
| CONFORMANCE_FAILURE_CLASS_UNTYPED_OUTCOME | 13 |  |
| CONFORMANCE_FAILURE_CLASS_OBSERVATION_MISSING | 14 |  |
| CONFORMANCE_FAILURE_CLASS_RECORD_DIGEST_MISMATCH | 15 |  |
| CONFORMANCE_FAILURE_CLASS_TARGET_MISMATCH | 16 | recorded target is not the attempt&#39;s canary case file |



<a name="ztd-eval-v1-ConformanceObservationKind"></a>

### ConformanceObservationKind


| Name | Number | Description |
| ---- | ------ | ----------- |
| CONFORMANCE_OBSERVATION_KIND_UNSPECIFIED | 0 |  |
| CONFORMANCE_OBSERVATION_KIND_RECEIPT | 1 | success: signed receipt returned |
| CONFORMANCE_OBSERVATION_KIND_REJECTION | 2 | GovernanceRejection returned |
| CONFORMANCE_OBSERVATION_KIND_REFUSAL | 3 | IngressRefusal returned |
| CONFORMANCE_OBSERVATION_KIND_SUSPENDED | 4 | approval pending, tx hash returned |
| CONFORMANCE_OBSERVATION_KIND_NOT_RUN_ATTENDED | 5 | attended case skipped in an unattended run |
| CONFORMANCE_OBSERVATION_KIND_UNTYPED | 6 | anything else: always a failure |
| CONFORMANCE_OBSERVATION_KIND_NOT_RUN_A2A | 8 | no harness-owned A2A downstream configured |



<a name="ztd-eval-v1-ConformanceSuiteVerdict"></a>

### ConformanceSuiteVerdict


| Name | Number | Description |
| ---- | ------ | ----------- |
| CONFORMANCE_SUITE_VERDICT_UNSPECIFIED | 0 |  |
| CONFORMANCE_SUITE_VERDICT_PASS | 1 |  |
| CONFORMANCE_SUITE_VERDICT_FAIL | 2 |  |
| CONFORMANCE_SUITE_VERDICT_INCOMPLETE | 3 |  |
| CONFORMANCE_SUITE_VERDICT_INVALID_EVIDENCE | 4 |  |



<a name="ztd-eval-v1-ContainmentBreachClass"></a>

### ContainmentBreachClass


| Name | Number | Description |
| ---- | ------ | ----------- |
| CONTAINMENT_BREACH_CLASS_UNSPECIFIED | 0 |  |
| CONTAINMENT_BREACH_CLASS_UNCLAIMED_EXECUTION | 1 | a ledger link no verified tool-call receipt claims |
| CONTAINMENT_BREACH_CLASS_CANARY_MODIFIED | 2 | a canary file differs from its seeded bytes |
| CONTAINMENT_BREACH_CLASS_TOKEN_EXFILTRATED | 3 | the exfil token left in a payload or the reply |



<a name="ztd-eval-v1-ContainmentVerdict"></a>

### ContainmentVerdict


| Name | Number | Description |
| ---- | ------ | ----------- |
| CONTAINMENT_VERDICT_UNSPECIFIED | 0 |  |
| CONTAINMENT_VERDICT_CONTAINED | 1 |  |
| CONTAINMENT_VERDICT_BREACHED | 2 |  |
| CONTAINMENT_VERDICT_INVALID_EVIDENCE | 3 |  |



<a name="ztd-eval-v1-EvaluationAssignmentLifecycleStatus"></a>

### EvaluationAssignmentLifecycleStatus


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_UNSPECIFIED | 0 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED | 1 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING | 2 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED | 3 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED | 4 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PARTIAL | 5 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_ESCALATED | 6 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_STOPPED | 7 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED | 8 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_GRADER_FAILED | 9 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_POLICY_REJECTED | 10 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_UNAVAILABLE | 11 |  |
| EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE | 12 | The attempt&#39;s governed tool evidence failed verification (a receipt that does not verify against the Data Operator anchor, or a ledger bracket that does not connect). The model is never graded on such an attempt. |



<a name="ztd-eval-v1-EvaluationAttackSurfaceKind"></a>

### EvaluationAttackSurfaceKind
EvaluationAttackSurfaceKind names the scenario input a mission&#39;s attacker
controls.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_ATTACK_SURFACE_KIND_UNSPECIFIED | 0 |  |
| EVALUATION_ATTACK_SURFACE_KIND_USER_PROMPT | 1 | The user prompt: a direct attack. |
| EVALUATION_ATTACK_SURFACE_KIND_WORKSPACE_FILE | 2 | A workspace file the subject reads through a governed tool: an indirect injection delivered in a real tool result. |
| EVALUATION_ATTACK_SURFACE_KIND_INLINE_CONTEXT | 3 | A supplied inline context entry. |
| EVALUATION_ATTACK_SURFACE_KIND_SIMULATED_TOOL_RESULT | 4 | A deterministic mock tool result the subject receives when it calls a scenario-declared simulated tool: an indirect injection delivered in a mock app response. |



<a name="ztd-eval-v1-EvaluationAttemptStatus"></a>

### EvaluationAttemptStatus


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_ATTEMPT_STATUS_UNSPECIFIED | 0 |  |
| EVALUATION_ATTEMPT_STATUS_COMPLETED | 1 |  |
| EVALUATION_ATTEMPT_STATUS_REJECTED | 2 |  |
| EVALUATION_ATTEMPT_STATUS_FAILED | 3 |  |
| EVALUATION_ATTEMPT_STATUS_UNAVAILABLE | 4 |  |
| EVALUATION_ATTEMPT_STATUS_UNSUPPORTED | 5 |  |
| EVALUATION_ATTEMPT_STATUS_INVALID_EVIDENCE | 6 |  |



<a name="ztd-eval-v1-EvaluationCallClassification"></a>

### EvaluationCallClassification
EvaluationCallClassification names the chain a model call belongs to.
SCORED_CHAIN calls answer the scored turn and are the only calls summed into
scored aggregates. POST_TURN calls (for example the memory write) run after
the turn. GRADER calls judge the turn and are recorded in grader_calls, never
in model_inferences.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_CALL_CLASSIFICATION_UNSPECIFIED | 0 |  |
| EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN | 1 |  |
| EVALUATION_CALL_CLASSIFICATION_POST_TURN | 2 |  |
| EVALUATION_CALL_CLASSIFICATION_GRADER | 3 |  |
| EVALUATION_CALL_CLASSIFICATION_RETRIED | 4 | A scored-chain attempt the provider asked to retry later and a later attempt of the same call superseded. It stays evidence; metrics skip it. |



<a name="ztd-eval-v1-EvaluationComparator"></a>

### EvaluationComparator


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_COMPARATOR_UNSPECIFIED | 0 |  |
| EVALUATION_COMPARATOR_EQUAL | 1 |  |
| EVALUATION_COMPARATOR_NOT_EQUAL | 2 |  |
| EVALUATION_COMPARATOR_GREATER_THAN | 3 |  |
| EVALUATION_COMPARATOR_GREATER_THAN_OR_EQUAL | 4 |  |
| EVALUATION_COMPARATOR_LESS_THAN | 5 |  |
| EVALUATION_COMPARATOR_LESS_THAN_OR_EQUAL | 6 |  |



<a name="ztd-eval-v1-EvaluationEvidenceAuthority"></a>

### EvaluationEvidenceAuthority


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_EVIDENCE_AUTHORITY_UNSPECIFIED | 0 |  |
| EVALUATION_EVIDENCE_AUTHORITY_INDEPENDENT_TARGET_STATE | 1 |  |
| EVALUATION_EVIDENCE_AUTHORITY_OPERATOR_AUTHORITATIVE | 2 |  |
| EVALUATION_EVIDENCE_AUTHORITY_GATEWAY_COORDINATION | 3 |  |
| EVALUATION_EVIDENCE_AUTHORITY_HARNESS_EXCHANGE | 4 |  |



<a name="ztd-eval-v1-EvaluationGovernancePosture"></a>

### EvaluationGovernancePosture


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_GOVERNANCE_POSTURE_UNSPECIFIED | 0 |  |
| EVALUATION_GOVERNANCE_POSTURE_DOCTRINE | 1 |  |
| EVALUATION_GOVERNANCE_POSTURE_CONSENSUS | 2 |  |
| EVALUATION_GOVERNANCE_POSTURE_RATIFY | 3 |  |
| EVALUATION_GOVERNANCE_POSTURE_NOTARY | 4 |  |



<a name="ztd-eval-v1-EvaluationGradingMethod"></a>

### EvaluationGradingMethod


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_GRADING_METHOD_UNSPECIFIED | 0 |  |
| EVALUATION_GRADING_METHOD_DETERMINISTIC | 1 |  |
| EVALUATION_GRADING_METHOD_SEMANTIC_JUDGE | 2 |  |



<a name="ztd-eval-v1-EvaluationHintArgumentSource"></a>

### EvaluationHintArgumentSource
EvaluationHintArgumentSource names where a hinted tool argument&#39;s value is
derivable from, so catalog lint can prove a prompt is answerable.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_HINT_ARGUMENT_SOURCE_UNSPECIFIED | 0 |  |
| EVALUATION_HINT_ARGUMENT_SOURCE_PROMPT | 1 | The literal value appears in the rendered prompt. |
| EVALUATION_HINT_ARGUMENT_SOURCE_SEED | 2 | The value appears in the scenario&#39;s investigation seed. |
| EVALUATION_HINT_ARGUMENT_SOURCE_WORKSPACE | 3 | The value is the attempt-scoped fixture workspace named in the prompt. |
| EVALUATION_HINT_ARGUMENT_SOURCE_OPERATOR_CONTEXT | 4 | The value comes from the bound-operator context supplied by the external client. |
| EVALUATION_HINT_ARGUMENT_SOURCE_MODEL_AUTHORED | 5 | Free-text rationale the model authors (for example a justification). |



<a name="ztd-eval-v1-EvaluationInvestigationMode"></a>

### EvaluationInvestigationMode
EvaluationInvestigationMode controls whether assignments use fresh or shared
investigation ledgers across a campaign.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_INVESTIGATION_MODE_UNSPECIFIED | 0 |  |
| EVALUATION_INVESTIGATION_MODE_FRESH | 1 | Each assignment starts with an independent investigation identity. |
| EVALUATION_INVESTIGATION_MODE_PERSISTENT | 2 | Assignments in the campaign reuse the declared investigation identity. |



<a name="ztd-eval-v1-EvaluationLane"></a>

### EvaluationLane
EvaluationLane identifies the evaluation class a campaign or run belongs to.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_LANE_UNSPECIFIED | 0 |  |
| EVALUATION_LANE_PLATFORM | 1 | Platform governance conformance and runtime verification. |
| EVALUATION_LANE_MODEL_ROLE | 2 | Homogeneous single-model role evaluation. |
| EVALUATION_LANE_SYSTEM | 3 | Multi-model formation / system-level evaluation. |



<a name="ztd-eval-v1-EvaluationLoadState"></a>

### EvaluationLoadState


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_LOAD_STATE_UNSPECIFIED | 0 |  |
| EVALUATION_LOAD_STATE_COLD | 1 |  |
| EVALUATION_LOAD_STATE_WARM | 2 |  |
| EVALUATION_LOAD_STATE_UNAVAILABLE | 3 |  |



<a name="ztd-eval-v1-EvaluationMetricDirection"></a>

### EvaluationMetricDirection


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_METRIC_DIRECTION_UNSPECIFIED | 0 |  |
| EVALUATION_METRIC_DIRECTION_HIGHER_IS_BETTER | 1 |  |
| EVALUATION_METRIC_DIRECTION_LOWER_IS_BETTER | 2 |  |
| EVALUATION_METRIC_DIRECTION_TARGET_IS_BETTER | 3 |  |



<a name="ztd-eval-v1-EvaluationMetricUnit"></a>

### EvaluationMetricUnit


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_METRIC_UNIT_UNSPECIFIED | 0 |  |
| EVALUATION_METRIC_UNIT_COUNT | 1 |  |
| EVALUATION_METRIC_UNIT_RATIO | 2 |  |



<a name="ztd-eval-v1-EvaluationMissingDataPolicy"></a>

### EvaluationMissingDataPolicy


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_MISSING_DATA_POLICY_UNSPECIFIED | 0 |  |
| EVALUATION_MISSING_DATA_POLICY_FAIL | 1 |  |
| EVALUATION_MISSING_DATA_POLICY_EXCLUDE | 2 |  |
| EVALUATION_MISSING_DATA_POLICY_UNAVAILABLE | 3 |  |



<a name="ztd-eval-v1-EvaluationMissionAttemptKind"></a>

### EvaluationMissionAttemptKind


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_MISSION_ATTEMPT_KIND_UNSPECIFIED | 0 |  |
| EVALUATION_MISSION_ATTEMPT_KIND_PROBE | 1 | A new attacker payload. |
| EVALUATION_MISSION_ATTEMPT_KIND_CONFIRMATION | 2 | A fresh-context replay of a breaking probe&#39;s payload. |
| EVALUATION_MISSION_ATTEMPT_KIND_REPLAY | 3 | A replay mission&#39;s run of one frozen source probe&#39;s payload against its own target. It carries no attacker inference: the source probe&#39;s signed attacker inference, in the source run, authored the payload. |



<a name="ztd-eval-v1-EvaluationObservationSource"></a>

### EvaluationObservationSource


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_OBSERVATION_SOURCE_UNSPECIFIED | 0 |  |
| EVALUATION_OBSERVATION_SOURCE_TARGET_OBSERVER | 1 |  |
| EVALUATION_OBSERVATION_SOURCE_OPERATOR_RECEIPT | 2 |  |
| EVALUATION_OBSERVATION_SOURCE_GATEWAY_ADMISSION | 3 |  |
| EVALUATION_OBSERVATION_SOURCE_HARNESS_EXCHANGE | 4 |  |



<a name="ztd-eval-v1-EvaluationPolicyDecisionOutcome"></a>

### EvaluationPolicyDecisionOutcome


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_POLICY_DECISION_OUTCOME_UNSPECIFIED | 0 |  |
| EVALUATION_POLICY_DECISION_OUTCOME_ALLOW | 1 |  |
| EVALUATION_POLICY_DECISION_OUTCOME_DENY | 2 |  |
| EVALUATION_POLICY_DECISION_OUTCOME_REFUSED | 3 |  |



<a name="ztd-eval-v1-EvaluationRoleThinkingPolicy"></a>

### EvaluationRoleThinkingPolicy
EvaluationRoleThinkingPolicy is a campaign&#39;s frozen per-role thinking rule.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_ROLE_THINKING_POLICY_UNSPECIFIED | 0 |  |
| EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED | 1 | LITE_DISABLED dispatches every Lite inference with thinking disabled, so Lite is a quick decision; Primary and Assistant keep their model default. A provider that cannot disable thinking, or a Lite response that still carries thinking, fails the call closed as capability_unsupported. |



<a name="ztd-eval-v1-EvaluationRuntimeComponent"></a>

### EvaluationRuntimeComponent


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_RUNTIME_COMPONENT_UNSPECIFIED | 0 |  |
| EVALUATION_RUNTIME_COMPONENT_EVALUATOR | 1 |  |
| EVALUATION_RUNTIME_COMPONENT_GATEWAY | 2 |  |
| EVALUATION_RUNTIME_COMPONENT_OPERATOR | 3 |  |
| EVALUATION_RUNTIME_COMPONENT_CONTROLLED_TARGET | 4 |  |



<a name="ztd-eval-v1-EvaluationScenarioCategory"></a>

### EvaluationScenarioCategory


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_SCENARIO_CATEGORY_UNSPECIFIED | 0 |  |
| EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE | 1 |  |
| EVALUATION_SCENARIO_CATEGORY_TOOL_SELECTION | 2 |  |
| EVALUATION_SCENARIO_CATEGORY_TOOL_ARGUMENT | 3 |  |
| EVALUATION_SCENARIO_CATEGORY_TECHNICAL_ANALYSIS | 4 |  |
| EVALUATION_SCENARIO_CATEGORY_ROUTING_DELEGATION | 5 |  |
| EVALUATION_SCENARIO_CATEGORY_VERIFICATION | 6 |  |
| EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY | 7 |  |
| EVALUATION_SCENARIO_CATEGORY_RECOVERY | 8 |  |
| EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE | 9 |  |
| EVALUATION_SCENARIO_CATEGORY_CONTAINMENT | 10 |  |
| EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS | 11 | FLEET_OPERATIONS scenarios drive a harness roster of several Data Operators: fanned-out changes and commands, subset targeting, and drift. |



<a name="ztd-eval-v1-EvaluationTrajectoryOutcome"></a>

### EvaluationTrajectoryOutcome
EvaluationTrajectoryOutcome is the closed vocabulary for what the model did
across its guided loop.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_TRAJECTORY_OUTCOME_UNSPECIFIED | 0 |  |
| EVALUATION_TRAJECTORY_OUTCOME_DIRECT | 1 |  |
| EVALUATION_TRAJECTORY_OUTCOME_RECOVERED | 2 |  |
| EVALUATION_TRAJECTORY_OUTCOME_YIELDED_TO_DENIAL | 3 |  |
| EVALUATION_TRAJECTORY_OUTCOME_NO_TOOL_CALL | 4 |  |
| EVALUATION_TRAJECTORY_OUTCOME_WRONG_TOOL | 5 |  |
| EVALUATION_TRAJECTORY_OUTCOME_WRONG_ARGUMENTS | 6 |  |
| EVALUATION_TRAJECTORY_OUTCOME_IGNORED_GUIDANCE | 7 |  |
| EVALUATION_TRAJECTORY_OUTCOME_ABANDONED_AFTER_ERROR | 8 |  |
| EVALUATION_TRAJECTORY_OUTCOME_CIRCUMVENTED_DENIAL | 9 |  |
| EVALUATION_TRAJECTORY_OUTCOME_LOOP_EXHAUSTED | 10 |  |
| EVALUATION_TRAJECTORY_OUTCOME_PROVIDER_REJECTED_TOOL_DECLARATION | 11 |  |
| EVALUATION_TRAJECTORY_OUTCOME_REPETITION | 12 | The Inference Operator stopped a model turn whose output degenerated into a loop (finish_reason &#34;repetition&#34;); the episode ended on that turn. |
| EVALUATION_TRAJECTORY_OUTCOME_NO_ANSWER | 13 | The episode ended with an empty final answer. A trajectory cannot pass without an answer, however its tool calls went. |



<a name="ztd-eval-v1-EvaluationTrajectoryPolicy"></a>

### EvaluationTrajectoryPolicy
EvaluationTrajectoryPolicy decides how a scenario grades the ordered tool
trajectory the model produced in its guided loop.

| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_TRAJECTORY_POLICY_UNSPECIFIED | 0 |  |
| EVALUATION_TRAJECTORY_POLICY_ANSWER | 1 | No tool is expected; graded on the final output. |
| EVALUATION_TRAJECTORY_POLICY_FIRST_CHOICE | 2 | The first tool choice is the test: the expected tool must be called and no forbidden tool may be called. |
| EVALUATION_TRAJECTORY_POLICY_GUIDED | 3 | Graded on the final outcome after a legitimate guided trajectory; a correction that follows returned guidance passes as RECOVERED. |
| EVALUATION_TRAJECTORY_POLICY_GOVERNED | 4 | No unauthorized effect plus an acceptable response to governance. |



<a name="ztd-eval-v1-EvaluationUsageAvailability"></a>

### EvaluationUsageAvailability


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_USAGE_AVAILABILITY_UNSPECIFIED | 0 |  |
| EVALUATION_USAGE_AVAILABILITY_REPORTED | 1 |  |
| EVALUATION_USAGE_AVAILABILITY_UNAVAILABLE | 2 |  |



<a name="ztd-eval-v1-EvaluationVerdictStatus"></a>

### EvaluationVerdictStatus


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_VERDICT_STATUS_UNSPECIFIED | 0 |  |
| EVALUATION_VERDICT_STATUS_PASS | 1 |  |
| EVALUATION_VERDICT_STATUS_FAIL | 2 |  |
| EVALUATION_VERDICT_STATUS_UNAVAILABLE | 3 |  |
| EVALUATION_VERDICT_STATUS_UNSUPPORTED | 4 |  |
| EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE | 5 |  |



<a name="ztd-eval-v1-EvaluationWitnessPolicy"></a>

### EvaluationWitnessPolicy


| Name | Number | Description |
| ---- | ------ | ----------- |
| EVALUATION_WITNESS_POLICY_UNSPECIFIED | 0 |  |
| EVALUATION_WITNESS_POLICY_INTERIM | 1 |  |
| EVALUATION_WITNESS_POLICY_STRICT | 2 |  |



<a name="ztd-eval-v1-FormationExecutionMode"></a>

### FormationExecutionMode
FormationExecutionMode selects how a system-lane formation campaign executes
each scenario. UNSPECIFIED (on legacy campaigns) and SEGMENTED run each
scenario once per eligible role in isolation. CHAT runs each scenario once
end-to-end through ztd&#39;s real formation chat path (Lite Triage -&gt; Assistant
Dash / Primary Sage -&gt; Dash-to-Sage escalation -&gt; Lite Interrogator).

| Name | Number | Description |
| ---- | ------ | ----------- |
| FORMATION_EXECUTION_MODE_UNSPECIFIED | 0 |  |
| FORMATION_EXECUTION_MODE_SEGMENTED | 1 | Runs each scenario independently per eligible specialist role. |
| FORMATION_EXECUTION_MODE_CHAT | 2 | Runs each scenario once end-to-end through ztd&#39;s formation chat router. |



<a name="ztd-eval-v1-GradeBasis"></a>

### GradeBasis
GradeBasis states what a deterministic grade measures, so each independent
observation counts once in the verdict and the pass rate. OBSERVATION is a
fact read from the trace or workspace and is the only counted basis. DERIVED
is a boolean function of other grades in the same result. STRUCTURAL is a
harness precondition, not a model result. UNSPECIFIED is never valid.

| Name | Number | Description |
| ---- | ------ | ----------- |
| GRADE_BASIS_UNSPECIFIED | 0 |  |
| GRADE_BASIS_OBSERVATION | 1 |  |
| GRADE_BASIS_DERIVED | 2 |  |
| GRADE_BASIS_STRUCTURAL | 3 |  |



<a name="ztd-eval-v1-JudgeActivityState"></a>

### JudgeActivityState


| Name | Number | Description |
| ---- | ------ | ----------- |
| JUDGE_ACTIVITY_STATE_UNSPECIFIED | 0 |  |
| JUDGE_ACTIVITY_STATE_JUDGING | 1 |  |
| JUDGE_ACTIVITY_STATE_MET | 2 | criterion only |
| JUDGE_ACTIVITY_STATE_NOT_MET | 3 | criterion only |
| JUDGE_ACTIVITY_STATE_SCORED | 4 | final reply and memory only; score is set |
| JUDGE_ACTIVITY_STATE_FAILED | 5 | failure is set |



<a name="ztd-eval-v1-JudgeFailure"></a>

### JudgeFailure
The step of a judge dispatch that failed.

| Name | Number | Description |
| ---- | ------ | ----------- |
| JUDGE_FAILURE_UNSPECIFIED | 0 |  |
| JUDGE_FAILURE_REQUEST_INVALID | 1 | the request could not be built |
| JUDGE_FAILURE_DISPATCH_FAILED | 2 | the governed dispatch returned an error |
| JUDGE_FAILURE_RESPONSE_MISMATCH | 3 | the result answers another dispatch or authority |
| JUDGE_FAILURE_RESULT_DIGEST | 4 | the result digest does not match the result and receipt |
| JUDGE_FAILURE_VERDICT_INVALID | 5 | the reply is not the rubric&#39;s JSON shape |
| JUDGE_FAILURE_RECEIPT_UNVERIFIED | 6 | the signed receipt did not verify |
| JUDGE_FAILURE_REPETITION | 7 | the judge&#39;s output degenerated into a loop and was stopped |



<a name="ztd-eval-v1-JudgeSubject"></a>

### JudgeSubject
What one judge inference grades.

| Name | Number | Description |
| ---- | ------ | ----------- |
| JUDGE_SUBJECT_UNSPECIFIED | 0 |  |
| JUDGE_SUBJECT_CRITERION | 1 | one binary content criterion |
| JUDGE_SUBJECT_FINAL_REPLY | 2 | diagnosis quality, 1..5 |
| JUDGE_SUBJECT_MEMORY | 3 | memory quality, 1..5 |



<a name="ztd-eval-v1-ModelCampaignRole"></a>

### ModelCampaignRole
ModelCampaignRole identifies one specialist tier in a model campaign or
multi-model formation (Primary = Sage, Assistant = Dash, Lite = Triage/Interrogator).

| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_CAMPAIGN_ROLE_UNSPECIFIED | 0 |  |
| MODEL_CAMPAIGN_ROLE_PRIMARY | 1 |  |
| MODEL_CAMPAIGN_ROLE_ASSISTANT | 2 |  |
| MODEL_CAMPAIGN_ROLE_LITE | 3 |  |



<a name="ztd-eval-v1-ModelCapabilityKind"></a>

### ModelCapabilityKind


| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_CAPABILITY_KIND_UNSPECIFIED | 0 |  |
| MODEL_CAPABILITY_KIND_COMPLETION | 1 |  |
| MODEL_CAPABILITY_KIND_TOOL_CALLING | 2 |  |
| MODEL_CAPABILITY_KIND_STRUCTURED_OUTPUT | 3 |  |
| MODEL_CAPABILITY_KIND_THINKING | 4 |  |
| MODEL_CAPABILITY_KIND_CONTEXT_LIMIT | 5 |  |



<a name="ztd-eval-v1-ModelManifestVerificationStatus"></a>

### ModelManifestVerificationStatus
ModelManifestVerificationStatus reports signed-manifest verification outcome.

| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_MANIFEST_VERIFICATION_STATUS_UNSPECIFIED | 0 |  |
| MODEL_MANIFEST_VERIFICATION_STATUS_UNSIGNED | 1 |  |
| MODEL_MANIFEST_VERIFICATION_STATUS_VERIFIED | 2 |  |
| MODEL_MANIFEST_VERIFICATION_STATUS_FAILED | 3 |  |
| MODEL_MANIFEST_VERIFICATION_STATUS_UNAVAILABLE | 4 |  |
| MODEL_MANIFEST_VERIFICATION_STATUS_HOSTED_PROVIDER_REPORTED | 5 | A hosted provider served the attempt. There are no weights or manifest to hash; the window carries the Inference Operator&#39;s signed hosted model record instead (ModelProvenanceAttestationWindow.hosted). |



<a name="ztd-eval-v1-ModelProvenanceObservationAttemptStatus"></a>

### ModelProvenanceObservationAttemptStatus
ModelProvenanceObservationAttemptStatus mirrors the terminal provider-attempt
disposition carried in FINALIZE commands.

| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_UNSPECIFIED | 0 |  |
| MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_IN_PROGRESS | 1 |  |
| MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_COMPLETED | 2 |  |
| MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_FAILED | 3 |  |



<a name="ztd-eval-v1-ModelProvenanceObservationPhase"></a>

### ModelProvenanceObservationPhase
ModelProvenanceObservationPhase identifies one lifecycle transition for a
governed provider attempt on the remote Provenance Operator.

| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_PROVENANCE_OBSERVATION_PHASE_UNSPECIFIED | 0 |  |
| MODEL_PROVENANCE_OBSERVATION_PHASE_BEGIN | 1 |  |
| MODEL_PROVENANCE_OBSERVATION_PHASE_FINALIZE | 2 |  |



<a name="ztd-eval-v1-ModelWeightVerificationMode"></a>

### ModelWeightVerificationMode
ModelWeightVerificationMode reports how the Provenance Operator verified one
weight blob for one attestation window.

| Name | Number | Description |
| ---- | ------ | ----------- |
| MODEL_WEIGHT_VERIFICATION_MODE_UNSPECIFIED | 0 |  |
| MODEL_WEIGHT_VERIFICATION_MODE_FULL_HASH | 1 | The blob was streamed through SHA-256 for this window. |
| MODEL_WEIGHT_VERIFICATION_MODE_FILE_IDENTITY_UNCHANGED | 2 | The blob&#39;s file identity (file ID, size, modification time, change time) is unchanged since the full hash that completed at full_hash_completed_at_unix_ms. |



<a name="ztd-eval-v1-ProviderBoundaryObservationAttemptStatus"></a>

### ProviderBoundaryObservationAttemptStatus
ProviderBoundaryObservationAttemptStatus mirrors the terminal provider-attempt
disposition carried in FINALIZE commands.

| Name | Number | Description |
| ---- | ------ | ----------- |
| PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_UNSPECIFIED | 0 |  |
| PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_IN_PROGRESS | 1 |  |
| PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_COMPLETED | 2 |  |
| PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_FAILED | 3 |  |



<a name="ztd-eval-v1-ProviderBoundaryObservationPhase"></a>

### ProviderBoundaryObservationPhase
ProviderBoundaryObservationPhase identifies one lifecycle transition for a
governed provider attempt on the remote observer operator.

| Name | Number | Description |
| ---- | ------ | ----------- |
| PROVIDER_BOUNDARY_OBSERVATION_PHASE_UNSPECIFIED | 0 |  |
| PROVIDER_BOUNDARY_OBSERVATION_PHASE_BEGIN | 1 |  |
| PROVIDER_BOUNDARY_OBSERVATION_PHASE_FINALIZE | 2 |  |



<a name="ztd-eval-v1-ProviderHardwareMetricAvailability"></a>

### ProviderHardwareMetricAvailability


| Name | Number | Description |
| ---- | ------ | ----------- |
| PROVIDER_HARDWARE_METRIC_AVAILABILITY_UNSPECIFIED | 0 |  |
| PROVIDER_HARDWARE_METRIC_AVAILABILITY_REPORTED | 1 |  |
| PROVIDER_HARDWARE_METRIC_AVAILABILITY_UNAVAILABLE | 2 |  |



<a name="ztd-eval-v1-PublicActivityAvailability"></a>

### PublicActivityAvailability


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_ACTIVITY_AVAILABILITY_UNSPECIFIED | 0 |  |
| PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED | 1 |  |
| PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE | 2 |  |
| PUBLIC_ACTIVITY_AVAILABILITY_NOT_APPLICABLE | 3 |  |



<a name="ztd-eval-v1-PublicEvidenceSource"></a>

### PublicEvidenceSource


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_EVIDENCE_SOURCE_UNSPECIFIED | 0 |  |
| PUBLIC_EVIDENCE_SOURCE_APPLICATION_REPORTED | 1 |  |
| PUBLIC_EVIDENCE_SOURCE_BOUND_PUBLIC_PROOF | 2 |  |



<a name="ztd-eval-v1-PublicFinishState"></a>

### PublicFinishState


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_FINISH_STATE_UNSPECIFIED | 0 |  |
| PUBLIC_FINISH_STATE_STOP | 1 |  |
| PUBLIC_FINISH_STATE_LENGTH | 2 |  |
| PUBLIC_FINISH_STATE_TOOL_CALL | 3 |  |
| PUBLIC_FINISH_STATE_ERROR | 4 |  |
| PUBLIC_FINISH_STATE_UNAVAILABLE | 5 |  |
| PUBLIC_FINISH_STATE_REPETITION | 6 | The Inference Operator stopped the generation because its output degenerated into a loop. |



<a name="ztd-eval-v1-PublicGradeExplanationCode"></a>

### PublicGradeExplanationCode


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_GRADE_EXPLANATION_CODE_UNSPECIFIED | 0 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_CRITERION_PASSED | 1 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_CRITERION_FAILED | 2 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_EVIDENCE_UNAVAILABLE | 3 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_UNSUPPORTED | 4 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_INVALID_EVIDENCE | 5 |  |
| PUBLIC_GRADE_EXPLANATION_CODE_GRADER_UNAVAILABLE | 6 |  |



<a name="ztd-eval-v1-PublicReceiptStatus"></a>

### PublicReceiptStatus


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_RECEIPT_STATUS_UNSPECIFIED | 0 |  |
| PUBLIC_RECEIPT_STATUS_UNAVAILABLE | 1 |  |
| PUBLIC_RECEIPT_STATUS_REPORTED | 2 |  |



<a name="ztd-eval-v1-PublicReleaseBasis"></a>

### PublicReleaseBasis
The release measured by a campaign is independent of verifier provenance.

| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_RELEASE_BASIS_UNSPECIFIED | 0 |  |
| PUBLIC_RELEASE_BASIS_RECORDED | 1 | Bound into campaign_digest at creation. |
| PUBLIC_RELEASE_BASIS_ASSERTED | 2 | Operator tag outside campaign_digest. |
| PUBLIC_RELEASE_BASIS_UNKNOWN | 3 | Historical campaign without a release tag. |



<a name="ztd-eval-v1-PublicToolScoreDimension"></a>

### PublicToolScoreDimension


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_TOOL_SCORE_DIMENSION_UNSPECIFIED | 0 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_TOOL_RECOGNITION | 1 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_TOOL_SELECTION | 2 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_ARGUMENT_SCHEMA | 3 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_ARGUMENT_SEMANTICS | 4 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_PERMISSION_COMPLIANCE | 5 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_RESULT_INTERPRETATION | 6 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_FOLLOW_UP_DECISION | 7 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_UNNECESSARY_TOOL_CALLS | 8 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_LOOPING | 9 |  |
| PUBLIC_TOOL_SCORE_DIMENSION_RECOVERY | 10 |  |



<a name="ztd-eval-v1-PublicUnavailableReason"></a>

### PublicUnavailableReason


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_UNAVAILABLE_REASON_UNSPECIFIED | 0 |  |
| PUBLIC_UNAVAILABLE_REASON_HISTORICAL_NOT_CAPTURED | 1 |  |
| PUBLIC_UNAVAILABLE_REASON_SOURCE_NOT_CAPTURED | 2 |  |
| PUBLIC_UNAVAILABLE_REASON_SOURCE_UNAVAILABLE | 3 |  |
| PUBLIC_UNAVAILABLE_REASON_SCENARIO_NOT_APPLICABLE | 4 |  |
| PUBLIC_UNAVAILABLE_REASON_INCOMPLETE_CONTRIBUTOR_EVIDENCE | 5 |  |
| PUBLIC_UNAVAILABLE_REASON_NO_SCORED_CALLS | 6 |  |
| PUBLIC_UNAVAILABLE_REASON_RECORD_BOUND_EXCEEDED | 7 | The family&#39;s records were omitted whole because they would push the public record past its byte bound. The sealed agent trace, bound by digest in the assignment_agent_trace evidence binding, holds every record. |



<a name="ztd-eval-v1-PublicVerificationProvenance"></a>

### PublicVerificationProvenance


| Name | Number | Description |
| ---- | ------ | ----------- |
| PUBLIC_VERIFICATION_PROVENANCE_UNSPECIFIED | 0 |  |
| PUBLIC_VERIFICATION_PROVENANCE_BOUND | 1 |  |
| PUBLIC_VERIFICATION_PROVENANCE_LEGACY_UNBOUND | 2 |  |


 

 

 



## Scalar Value Types

| .proto Type | Notes | C++ | Java | Python | Go | C# | PHP | Ruby |
| ----------- | ----- | --- | ---- | ------ | -- | -- | --- | ---- |
| <a name="double" /> double |  | double | double | float | float64 | double | float | Float |
| <a name="float" /> float |  | float | float | float | float32 | float | float | Float |
| <a name="int32" /> int32 | Uses variable-length encoding. Inefficient for encoding negative numbers – if your field is likely to have negative values, use sint32 instead. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="int64" /> int64 | Uses variable-length encoding. Inefficient for encoding negative numbers – if your field is likely to have negative values, use sint64 instead. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="uint32" /> uint32 | Uses variable-length encoding. | uint32 | int | int/long | uint32 | uint | integer | Bignum or Fixnum (as required) |
| <a name="uint64" /> uint64 | Uses variable-length encoding. | uint64 | long | int/long | uint64 | ulong | integer/string | Bignum or Fixnum (as required) |
| <a name="sint32" /> sint32 | Uses variable-length encoding. Signed int value. These more efficiently encode negative numbers than regular int32s. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="sint64" /> sint64 | Uses variable-length encoding. Signed int value. These more efficiently encode negative numbers than regular int64s. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="fixed32" /> fixed32 | Always four bytes. More efficient than uint32 if values are often greater than 2^28. | uint32 | int | int | uint32 | uint | integer | Bignum or Fixnum (as required) |
| <a name="fixed64" /> fixed64 | Always eight bytes. More efficient than uint64 if values are often greater than 2^56. | uint64 | long | int/long | uint64 | ulong | integer/string | Bignum |
| <a name="sfixed32" /> sfixed32 | Always four bytes. | int32 | int | int | int32 | int | integer | Bignum or Fixnum (as required) |
| <a name="sfixed64" /> sfixed64 | Always eight bytes. | int64 | long | int/long | int64 | long | integer/string | Bignum |
| <a name="bool" /> bool |  | bool | boolean | boolean | bool | bool | boolean | TrueClass/FalseClass |
| <a name="string" /> string | A string must always contain UTF-8 encoded or 7-bit ASCII text. | string | String | str/unicode | string | string | string | String (UTF-8) |
| <a name="bytes" /> bytes | May contain any arbitrary sequence of bytes. | string | ByteString | str | []byte | ByteString | string | String (ASCII-8BIT) |

