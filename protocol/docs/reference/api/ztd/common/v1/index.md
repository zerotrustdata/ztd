# Protocol Documentation
<a name="top"></a>

## Table of Contents

- [ztd/common/v1/common.proto](#ztd_common_v1_common-proto)
    - [CommandIntent](#ztd-common-v1-CommandIntent)
    - [ConsensusDecisionThreshold](#ztd-common-v1-ConsensusDecisionThreshold)
    - [GovernanceEnvelope](#ztd-common-v1-GovernanceEnvelope)
    - [GovernanceMetadata](#ztd-common-v1-GovernanceMetadata)
    - [L1Metadata](#ztd-common-v1-L1Metadata)
    - [L2Metadata](#ztd-common-v1-L2Metadata)
    - [L2Vote](#ztd-common-v1-L2Vote)
    - [L3Metadata](#ztd-common-v1-L3Metadata)
    - [L3Proof](#ztd-common-v1-L3Proof)
    - [PasskeyVerificationContext](#ztd-common-v1-PasskeyVerificationContext)
    - [PlatformEnrollmentCompletionTranscript](#ztd-common-v1-PlatformEnrollmentCompletionTranscript)
    - [PlatformEnrollmentDecisionTarget](#ztd-common-v1-PlatformEnrollmentDecisionTarget)
    - [PlatformEnrollmentFingerprints](#ztd-common-v1-PlatformEnrollmentFingerprints)
    - [PlatformEnrollmentGovernancePayload](#ztd-common-v1-PlatformEnrollmentGovernancePayload)
  
    - [Component](#ztd-common-v1-Component)
    - [PlatformComponentKind](#ztd-common-v1-PlatformComponentKind)
    - [PlatformEnrollmentDecision](#ztd-common-v1-PlatformEnrollmentDecision)
  
    - [File-level Extensions](#ztd_common_v1_common-proto-extensions)
  
- [Scalar Value Types](#scalar-value-types)



<a name="ztd_common_v1_common-proto"></a>
<p align="right"><a href="#top">Top</a></p>

## ztd/common/v1/common.proto



<a name="ztd-common-v1-CommandIntent"></a>

### CommandIntent
CommandIntent is deprecated. New callers must use the Gateway HTTP protocol
and submit a semantic request event; the Gateway derives the governed action
from the event registry. Retained for legacy wire compatibility only.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| operator_id | [string](#string) |  | Identity &amp; routing |
| operator_session_id | [string](#string) |  |  |
| requestor_user_id | [string](#string) |  |  |
| event_type | [string](#string) |  | Intent classification |
| action_type | [string](#string) |  |  |
| target_resource | [string](#string) |  |  |
| payload | [bytes](#bytes) |  | Payload: serialized operator protobuf bytes (e.g., CommandRequested, FileEditRequested) |
| case_id | [string](#string) |  | Application context |
| investigation_id | [string](#string) |  |  |
| task_id | [string](#string) |  |  |
| web_session_id | [string](#string) |  |  |
| cli_session_id | [string](#string) |  |  |






<a name="ztd-common-v1-ConsensusDecisionThreshold"></a>

### ConsensusDecisionThreshold
Frozen per-member approval probability threshold for decision voting.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| member_app_id | [string](#string) |  |  |
| threshold | [double](#double) |  |  |






<a name="ztd-common-v1-GovernanceEnvelope"></a>

### GovernanceEnvelope
GovernanceEnvelope is the single canonical container for all ztd mutations.
It binds identity, intent, state, and governance proofs into one transaction.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| id | [string](#string) |  | Identity &amp; Metadata |
| timestamp | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| expires_at | [google.protobuf.Timestamp](#google-protobuf-Timestamp) |  |  |
| source_component | [Component](#ztd-common-v1-Component) |  |  |
| operator_id | [string](#string) |  |  |
| operator_session_id | [string](#string) |  |  |
| web_session_id | [string](#string) |  |  |
| cli_session_id | [string](#string) |  |  |
| requestor_user_id | [string](#string) |  | The human user who authorized the action (delegator) |
| acting_app_id | [string](#string) |  | The app/tool acting on behalf of the user (delegate) |
| event_type | [string](#string) |  | Intent &amp; Payload event_type is the canonical pub/sub routing key from protocol/constants/events.json (e.g., &#34;ztd.v1.operator.command.requested&#34;, &#34;ztd.v1.operator.heartbeat.sent&#34;). Distinct from action_type: event_type routes the message, action_type classifies the intent. |
| payload | [bytes](#bytes) |  | Raw protobuf payload |
| intent_data | [google.protobuf.Struct](#google-protobuf-Struct) |  | Structured JSON-first view |
| action_type | [string](#string) |  | action_type is the registry-derived governance action classification (e.g., EXECUTE_BASH, FILE_EDIT, MCP_CALL). Included in the transaction hash canonicalization. |
| target_resource | [string](#string) |  | Target resource for the governed action (e.g., file path, shell command, MCP tool name, or A2A skill name). |
| state_merkle_root | [string](#string) |  | State &amp; Replay Protection |
| nonce | [string](#string) |  |  |
| transaction_hash | [string](#string) |  |  |
| protocol_version | [string](#string) |  | Governance envelope protocol version (&#34;2&#34; for all current ingress; &#34;1.0&#34; is retained only for verifying historical records). |
| governance | [GovernanceMetadata](#ztd-common-v1-GovernanceMetadata) |  | Governance Proofs |
| case_id | [string](#string) |  | Application Context |
| investigation_id | [string](#string) |  |  |
| task_id | [string](#string) |  |  |
| system_fingerprint | [string](#string) |  |  |
| tenant_id | [string](#string) |  |  |
| binding_persona | [string](#string) |  |  |
| evaluation_run_id | [string](#string) |  | Optional evaluation display correlation, independent of investigation/task scope. Both fields are required to associate public activity with an assignment. Like other application context, these are not authorization. |
| evaluation_assignment_id | [string](#string) |  |  |
| evaluation_withheld | [bool](#bool) |  | evaluation_withheld marks evaluation activity that must never reach the public feed (red-team mission runs). Like the correlation fields above it is application context, not authorization, and is outside the transaction hash. |
| posture | [string](#string) |  | Gateway governance posture at envelope construction time (doctrine, consensus, ratify, notary). Set by the gateway; the operator reads it here at L4 verification time instead of from out-of-band config. Not included in the transaction hash — it is policy metadata, not intent. |






<a name="ztd-common-v1-GovernanceMetadata"></a>

### GovernanceMetadata
Unified Governance Metadata


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| l1 | [L1Metadata](#ztd-common-v1-L1Metadata) |  |  |
| l2 | [L2Metadata](#ztd-common-v1-L2Metadata) |  |  |
| l3 | [L3Metadata](#ztd-common-v1-L3Metadata) |  |  |






<a name="ztd-common-v1-L1Metadata"></a>

### L1Metadata
Doctrine (L1) Governance metadata: static forbidden-pattern, MITRE ATT&amp;CK,
and data-flow policy guard validation results.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| validated | [bool](#bool) |  | True when L1 doctrine validation completed with no violations. |
| violations | [string](#string) | repeated | Policy violations or forbidden-pattern matches detected during L1 checks. |






<a name="ztd-common-v1-L2Metadata"></a>

### L2Metadata
Consensus (L2) Governance: a vote set from an enrolled consensus set.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| consensus_set_id | [string](#string) |  | ID of the consensus set that produced this vote set |
| votes | [L2Vote](#ztd-common-v1-L2Vote) | repeated | independent member votes |






<a name="ztd-common-v1-L2Vote"></a>

### L2Vote
Consensus (L2) Governance: a vote from a single L2 consensus member.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| signer_key_id | [string](#string) |  | member appID == TrustedSigner.ID |
| consensus_signature | [string](#string) |  | ML-DSA-65 over &#34;&lt;transaction_hash&gt;|&lt;decision&gt;&#34; |
| decision | [bool](#bool) |  | member&#39;s safe (true) / unsafe (false) vote |






<a name="ztd-common-v1-L3Metadata"></a>

### L3Metadata
Notary (L3) Governance metadata carrying human authorization proof or denial.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| proof | [L3Proof](#ztd-common-v1-L3Proof) |  | WebAuthn or CLI/mTLS proof |
| denied | [bool](#bool) |  | The human declined the suspended transaction. L4 rejects a denied envelope with GOVERNANCE_REJECTION_CODE_L3_DENIED in every posture, so the deny is an Operator-signed rejection receipt. A deny can only stop execution, so it needs no proof. |
| pending_dispatch | [bool](#bool) |  | Gateway-owned suspension provenance. A waiting dispatch must receive the decision in-process; after restart/cancellation it must never resume alone. |






<a name="ztd-common-v1-L3Proof"></a>

### L3Proof
Notary (L3Notary) Governance: Authorization (Human-in-the-loop)
L3Proof is a union: fields 1-4 are populated for WebAuthn (web sessions),
fields 5-7 for CLI approvals. Exactly one proof type
should be populated per instance.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| client_data_json | [string](#string) |  | WebAuthn: client data JSON from the authenticator assertion |
| authenticator_data | [string](#string) |  | WebAuthn: authenticator data bytes (base64) |
| signature | [string](#string) |  | WebAuthn: signature over the authenticator assertion |
| credential_id | [string](#string) |  | WebAuthn: credential ID used for the assertion |
| mtls_cert_fingerprint | [string](#string) |  | CLI/mTLS: SHA-256 fingerprint of the CLI certificate used for authentication |
| cli_signature | [string](#string) |  | CLI approval: ML-DSA-65 signature over the domain-separated transaction hash |
| cli_certificate_der | [bytes](#bytes) |  | CLI approval: DER-encoded enrolled CLI leaf certificate (not a trust chain) |
| passkey_context | [PasskeyVerificationContext](#ztd-common-v1-PasskeyVerificationContext) |  | Gateway-sourced registration context for independent outbound verification. Context is trusted only on the authenticated Gateway command channel. |
| cli_intermediates_der | [bytes](#bytes) | repeated | Untrusted chain-building hints; only the Operator&#39;s pinned CA pool is trusted. |






<a name="ztd-common-v1-PasskeyVerificationContext"></a>

### PasskeyVerificationContext
PasskeyVerificationContext transfers registration facts, never an approval.
The assertion must still verify for this user, credential and transaction.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| user_id | [string](#string) |  | Enrolled user ID owning the passkey credential. |
| credential_id | [string](#string) |  | WebAuthn credential identifier. |
| public_key_cose | [bytes](#bytes) |  | COSE-encoded authenticator public key bytes. |
| rp_id | [string](#string) |  | Relying Party identifier bound to the credential. |
| allowed_origins | [string](#string) | repeated | Allowed WebAuthn origins permitted to produce assertions. |






<a name="ztd-common-v1-PlatformEnrollmentCompletionTranscript"></a>

### PlatformEnrollmentCompletionTranscript
PlatformEnrollmentCompletionTranscript is the canonical transcript signed
during enrollment completion to prove possession of enrolled keys.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| protocol_version | [string](#string) |  |  |
| request_id | [string](#string) |  |  |
| token_hash | [string](#string) |  |  |
| component_kind | [PlatformComponentKind](#ztd-common-v1-PlatformComponentKind) |  |  |
| instance_id | [string](#string) |  |  |
| fingerprints | [PlatformEnrollmentFingerprints](#ztd-common-v1-PlatformEnrollmentFingerprints) |  |  |






<a name="ztd-common-v1-PlatformEnrollmentDecisionTarget"></a>

### PlatformEnrollmentDecisionTarget
PlatformEnrollmentDecisionTarget binds one pending enrollment request ID to
its committed key fingerprints inside an atomic batch decision cohort.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| request_id | [string](#string) |  |  |
| fingerprints | [PlatformEnrollmentFingerprints](#ztd-common-v1-PlatformEnrollmentFingerprints) |  |  |






<a name="ztd-common-v1-PlatformEnrollmentFingerprints"></a>

### PlatformEnrollmentFingerprints
PlatformEnrollmentFingerprints binds the SHA-256 public key fingerprints
committed during platform enrollment.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| app | [string](#string) |  | SHA-256 fingerprint of the application transport CSR public key. |
| operator | [string](#string) |  | SHA-256 fingerprint of the Operator transport CSR / Actuator public key. |
| cli | [string](#string) |  | SHA-256 fingerprint of the CLI client certificate public key. |
| signing_key | [string](#string) |  | SHA-256 of the optional raw ML-DSA-65 application signing public key. |
| auditor_key | [string](#string) |  | SHA-256 of the Operator&#39;s ML-DSA-65 Auditor public key. |






<a name="ztd-common-v1-PlatformEnrollmentGovernancePayload"></a>

### PlatformEnrollmentGovernancePayload
PlatformEnrollmentGovernancePayload is the typed governance payload for
platform enrollment, revocation, and L2 consensus binding actions.


| Field | Type | Label | Description |
| ----- | ---- | ----- | ----------- |
| action | [string](#string) |  |  |
| intent | [string](#string) |  |  |
| request_id | [string](#string) |  |  |
| component_kind | [PlatformComponentKind](#ztd-common-v1-PlatformComponentKind) |  |  |
| instance_id | [string](#string) |  |  |
| actor_user_id | [string](#string) |  |  |
| decision | [PlatformEnrollmentDecision](#ztd-common-v1-PlatformEnrollmentDecision) |  |  |
| fingerprints | [PlatformEnrollmentFingerprints](#ztd-common-v1-PlatformEnrollmentFingerprints) |  |  |
| target_collection | [string](#string) |  |  |
| target_document_id | [string](#string) |  |  |
| operator_id | [string](#string) |  | Public identifiers and attribution metadata carried forward between handlers. These are all public values (no credentials, token hashes, CSR PEM, or private keys); placing them in the audited payload keeps the handlers stateless with respect to each other. |
| operator_session_id | [string](#string) |  |  |
| cli_session_id | [string](#string) |  |  |
| policy_id | [string](#string) |  |  |
| certificate_serial | [string](#string) |  |  |
| certificate_fingerprint | [string](#string) |  |  |
| owner_user_id | [string](#string) |  |  |
| reason | [string](#string) |  |  |
| decision_targets | [PlatformEnrollmentDecisionTarget](#ztd-common-v1-PlatformEnrollmentDecisionTarget) | repeated | A fixed, bounded decision cohort. Every member is fingerprint-bound and committed atomically by the existing PLATFORM_ENROLLMENT_DECIDE action. |
| issuance_lease_owner | [string](#string) |  | The issuance lease the ISSUE submitter holds. The handler signs and writes only while the stored lease still names this owner, so a holder whose lease was reclaimed cannot complete or roll back the request. |
| consensus_endpoint_url | [string](#string) |  | HTTPS deliberation endpoint for a bound consensus application. |
| consensus_member_app_ids | [string](#string) | repeated | Ordered set of enrolled signing applications participating in L2. |
| consensus_quorum | [uint32](#uint32) |  | Affirmative distinct signatures required from consensus_member_app_ids. |
| consensus_provider | [string](#string) |  | Vote producer for the binding: &#34;application&#34; (empty) or &#34;tribunal&#34;. |
| consensus_model_tag | [string](#string) |  | Pinned model tag the Tribunal provider&#39;s members vote with. |
| consensus_model_digest | [string](#string) |  | Pinned content digest of consensus_model_tag. |
| consensus_vote_kind | [string](#string) |  | Tribunal vote mode (for example generative or decision). |
| consensus_inference_operator_id | [string](#string) |  | Optional pinned Inference Operator ID serving Tribunal votes. |
| consensus_vote_thresholds | [ConsensusDecisionThreshold](#ztd-common-v1-ConsensusDecisionThreshold) | repeated | Frozen per-member approval probability thresholds for decision voting. |
| consensus_allow_hosted | [bool](#bool) |  | Explicit consent to hosted inference egress for Tribunal decision voting. |
| consensus_model_provider_class | [string](#string) |  | Hosted inference provider class serving consensus_model_tag for generative Tribunal votes; empty selects the Inference Operator&#39;s local provider (built-in ztd-engine, llama.cpp, or Ollama). |





 


<a name="ztd-common-v1-Component"></a>

### Component
Source component identifier for a GovernanceEnvelope.

| Name | Number | Description |
| ---- | ------ | ----------- |
| COMPONENT_UNSPECIFIED | 0 |  |
| COMPONENT_AGENT | 1 | Originating AI agent or orchestrated model loop. |
| COMPONENT_ZTDO | 2 | Originating ztd Operator runtime. |
| COMPONENT_CLIENT | 3 | Originating human CLI, browser console, or application client. |



<a name="ztd-common-v1-PlatformComponentKind"></a>

### PlatformComponentKind
PlatformComponentKind identifies the workload component class undergoing
platform enrollment.

| Name | Number | Description |
| ---- | ------ | ----------- |
| PLATFORM_COMPONENT_KIND_UNSPECIFIED | 0 |  |
| PLATFORM_COMPONENT_KIND_DASHBOARD | 1 |  |
| PLATFORM_COMPONENT_KIND_OPERATOR | 3 |  |
| PLATFORM_COMPONENT_KIND_APPLICATION | 4 |  |



<a name="ztd-common-v1-PlatformEnrollmentDecision"></a>

### PlatformEnrollmentDecision
PlatformEnrollmentDecision records an owner&#39;s approval or denial of one or
more pending platform enrollment requests.

| Name | Number | Description |
| ---- | ------ | ----------- |
| PLATFORM_ENROLLMENT_DECISION_UNSPECIFIED | 0 |  |
| PLATFORM_ENROLLMENT_DECISION_APPROVE | 1 |  |
| PLATFORM_ENROLLMENT_DECISION_DENY | 2 |  |


 


<a name="ztd_common_v1_common-proto-extensions"></a>

### File-level Extensions
| Extension | Type | Base | Number | Description |
| --------- | ---- | ---- | ------ | ----------- |
| forbidden_patterns | string | .google.protobuf.FieldOptions | 50001 | Comma-separated list of forbidden regex patterns evaluated against the field value at L1 Doctrine verification time. |

 

 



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

