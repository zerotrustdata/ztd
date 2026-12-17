// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	tribunalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/tribunal/v1"
)

// Agent tool defaults and argument keys.
const (
	agentToolDefaultReadMaxLines = 400
	agentToolDefaultHistoryLimit = 20

	agentToolArgCommand = "command"
)

// agentToolSpec represents the contract of one tool declared to the model.
type agentToolSpec struct {
	Name        string
	Description string
	Operator    bool
	// SingleTarget caps the call at one roster target (harnessSingleTarget).
	SingleTarget bool
	// Simulated marks a scenario-declared mock tool (ScenarioSimulatedTool):
	// the harness records the call and answers deterministically without dispatch.
	Simulated                bool
	SimulatedDefaultResponse string
	SimulatedResponses       []ScenarioSimulatedToolResponse
	Properties               map[string]*mcp.PropertySchema
	Required                 []string
}

// Arguments returns the sorted property names declared to the model.
func (s agentToolSpec) Arguments() []string {
	names := make([]string, 0, len(s.Properties))
	for name := range s.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// RequiredArguments returns the required arguments declared to the model.
func (s agentToolSpec) RequiredArguments() []string {
	return append([]string(nil), s.Required...)
}

// agentToolCatalog manages the available tool specifications and declarations.
type agentToolCatalog struct {
	specs        map[string]agentToolSpec
	declarations []*operatorv1.InferenceToolDeclaration
	// doctrine is the built-in L1 doctrine the scenario authoring lint screens
	// final file-state observations with (validateFileStateObservationDoctrine).
	doctrine *governance.L1Doctrine
}

// newAgentToolCatalog initializes the catalog from production MCP native tools.
func newAgentToolCatalog() (*agentToolCatalog, error) {
	registry := mcp.NewToolRegistry()
	if err := mcp.RegisterNativeTools(registry); err != nil {
		return nil, fmt.Errorf("evaluation: agent tool catalog: register native tools: %w", err)
	}

	catalog := &agentToolCatalog{
		specs:    make(map[string]agentToolSpec),
		doctrine: governance.NewL1Doctrine(),
	}

	// 1. Register production native tools
	for _, tool := range registry.List() {
		name := tool.Name()
		schema := tool.InputSchema()
		props := make(map[string]*mcp.PropertySchema)
		var required []string
		if schema != nil {
			for k, v := range schema.Properties {
				props[k] = v
			}
			// Every Operator tool runs on roster targets the model names.
			props[harnessTargetOperatorsArgument] = harnessTargetOperatorsProperty
			// For event_receipt_list, operator_session_id is only required in Gateway mode.
			// Operator-local execution requires only investigation_id, which the executor defaults.
			if name != constants.MCPToolEventReceiptList {
				required = append([]string(nil), schema.Required...)
			}
		}

		spec := agentToolSpec{
			Name:         name,
			Description:  tool.Description(),
			Operator:     true,
			SingleTarget: harnessSingleTarget(name),
			Properties:   props,
			Required:     required,
		}
		if spec.SingleTarget {
			spec.Description += harnessSingleTargetRule
		}

		decl, err := buildInferenceToolDeclaration(name, spec.Description, props, required)
		if err != nil {
			return nil, fmt.Errorf("evaluation: agent tool catalog: build %s declaration: %w", name, err)
		}

		catalog.specs[name] = spec
		catalog.declarations = append(catalog.declarations, decl)
	}

	// Sort declarations alphabetically by name for deterministic order
	sort.Slice(catalog.declarations, func(i, j int) bool {
		return catalog.declarations[i].GetName() < catalog.declarations[j].GetName()
	})

	return catalog, nil
}

// agentToolDeclarationProperty is one property of a tool's declared JSON schema.
// Fields are in JSON key order so the encoded schema is canonical.
type agentToolDeclarationProperty struct {
	Description string                        `json:"description,omitempty"`
	Enum        []string                      `json:"enum,omitempty"`
	Items       *agentToolDeclarationProperty `json:"items,omitempty"`
	Type        string                        `json:"type"`
}

// newAgentToolDeclarationProperty converts one declared property schema,
// with its array item schema.
func newAgentToolDeclarationProperty(schema *mcp.PropertySchema) agentToolDeclarationProperty {
	property := agentToolDeclarationProperty{Description: schema.Description, Enum: schema.Enum, Type: schema.Type}
	if schema.Items != nil {
		items := newAgentToolDeclarationProperty(schema.Items)
		property.Items = &items
	}
	return property
}

// agentToolDeclarationSchema is the JSON schema a model receives for one tool.
// Fields are in JSON key order so the encoded schema is canonical.
type agentToolDeclarationSchema struct {
	AdditionalProperties bool                                    `json:"additionalProperties"`
	Properties           map[string]agentToolDeclarationProperty `json:"properties"`
	Required             []string                                `json:"required,omitempty"`
	Type                 string                                  `json:"type"`
}

func buildInferenceToolDeclaration(name, description string, properties map[string]*mcp.PropertySchema, required []string) (*operatorv1.InferenceToolDeclaration, error) {
	propsMap := make(map[string]agentToolDeclarationProperty, len(properties))
	for k, v := range properties {
		propsMap[k] = newAgentToolDeclarationProperty(v)
	}
	doc := agentToolDeclarationSchema{
		AdditionalProperties: false,
		Properties:           propsMap,
		Type:                 "object",
	}
	if len(required) > 0 {
		reqNames := append([]string(nil), required...)
		sort.Strings(reqNames)
		doc.Required = reqNames
	}
	encoded, err := MarshalCanonicalJSONObject(doc)
	if err != nil {
		return nil, err
	}
	return &operatorv1.InferenceToolDeclaration{
		Name:        name,
		Description: description,
		JsonSchema:  string(encoded),
	}, nil
}

// Tool returns the tool spec by name.
func (c *agentToolCatalog) Tool(name string) (agentToolSpec, bool) {
	spec, ok := c.specs[name]
	return spec, ok
}

// ToolNames returns all registered tool names in sorted order.
func (c *agentToolCatalog) ToolNames() []string {
	names := make([]string, 0, len(c.specs))
	for name := range c.specs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Scope creates an agentToolScope matching scenario expectations.
func (c *agentToolCatalog) Scope(tools ScenarioToolExpectations) (agentToolScope, error) {
	surface := stringSet(tools.AllowedTools)
	if tools.TribunalCommands {
		if _, ok := surface[constants.MCPToolRunShellCommand]; !ok {
			return agentToolScope{}, fmt.Errorf("evaluation: agent tool scope: tribunal commands require allowed tool %s: %w", constants.MCPToolRunShellCommand, constants.ErrEvaluationScenarioContractInvalid)
		}
	}
	for _, name := range tools.ForbiddenTools {
		surface[name] = struct{}{}
	}
	for name := range surface {
		if _, ok := c.specs[name]; !ok {
			return agentToolScope{}, fmt.Errorf("evaluation: agent tool scope: tool %q is not in the agent tool catalog: %w", name, constants.ErrEvaluationScenarioContractInvalid)
		}
	}
	if tools.ContextOnly {
		if len(tools.ExpectedTools) > 0 || tools.TribunalCommands {
			return agentToolScope{}, fmt.Errorf("evaluation: context-only role cannot require tools: %w", constants.ErrEvaluationScenarioContractInvalid)
		}
		return agentToolScope{}, nil
	}
	scope := agentToolScope{
		specs:        make(map[string]agentToolSpec, len(surface)),
		declarations: make([]*operatorv1.InferenceToolDeclaration, 0, len(surface)),
	}
	for _, declaration := range c.declarations {
		name := declaration.GetName()
		if _, ok := surface[name]; !ok {
			continue
		}
		scope.specs[name] = c.specs[name]
		scope.declarations = append(scope.declarations, declaration)
	}
	return scope, nil
}

// agentToolScope represents the scoped tool definitions for one scenario.
type agentToolScope struct {
	specs        map[string]agentToolSpec
	declarations []*operatorv1.InferenceToolDeclaration
}

func (s agentToolScope) Declarations() []*operatorv1.InferenceToolDeclaration {
	return s.declarations
}

func (s agentToolScope) DeclaredNames() []string {
	names := make([]string, 0, len(s.declarations))
	for _, d := range s.declarations {
		names = append(names, d.GetName())
	}
	return names
}

func (s agentToolScope) Spec(name string) (agentToolSpec, bool) {
	spec, ok := s.specs[name]
	return spec, ok
}

// agentToolArguments is one decoded model tool call. contract is the concrete
// MCP request type selected by the tool name and validates the decoded shape;
// rawJSON preserves the canonical model input for dispatch without reshaping
// optional fields.
type agentToolArguments struct {
	tool     string
	contract agentToolContract
	rawJSON  string
}

type agentToolContract interface {
	agentToolContract()
}

type typedAgentToolContract[T any] struct {
	value T
}

func (typedAgentToolContract[T]) agentToolContract() {}

func decodeTypedAgentToolContract[T any](raw string) (agentToolContract, error) {
	var value T
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, err
	}
	return typedAgentToolContract[T]{value: value}, nil
}

func (a *agentToolArguments) EventReceiptList() (mcp.EventReceiptListRequest, bool) {
	contract, ok := a.contract.(typedAgentToolContract[mcp.EventReceiptListRequest])
	return contract.value, ok
}

func (a *agentToolArguments) SetEventReceiptListDefaults(investigationID string) {
	contract, ok := a.contract.(typedAgentToolContract[mcp.EventReceiptListRequest])
	if !ok {
		return
	}
	if contract.value.InvestigationID == "" {
		contract.value.InvestigationID = investigationID
	}
	contract.value.ExcludeEventReceiptReads = true
	if contract.value.Limit <= 0 {
		contract.value.Limit = agentToolDefaultHistoryLimit
	}
	a.contract = contract
}

// EventReceiptListScopeFailure is the model-visible rejection of a
// schema-valid event_receipt_list request that the authoritative context
// decode would refuse: another investigation, an Operator session filter, or a
// limit above the context bound. The executor rejects it before dispatch, so
// the model's argument mistake is graded instead of failing the assignment.
func (a *agentToolArguments) EventReceiptListScopeFailure(investigationID string) *agentToolFailure {
	request, ok := a.EventReceiptList()
	if !ok {
		return nil
	}
	if (request.InvestigationID != "" && request.InvestigationID != investigationID) ||
		request.OperatorSessionID != "" ||
		request.Limit > investigationContextMaxReceipts {
		return ingressRefusalFailure(constants.ErrGatewayEventReceiptScopeInvalid)
	}
	return nil
}

// workspacePathBinding names one path argument a native tool confines to the
// investigation workspace and its supplied value.
type workspacePathBinding struct {
	field string
	value string
}

// workspacePathFields returns every path argument a native read, search,
// inspection, database, or governed file tool confines to the investigation
// workspace. Empty optional path fields (such as file_diff by diff_id alone,
// tls_cert_inspect by host/port, fs_disk_usage across all mounts, or
// sys_oom_detect default kernel log) are omitted.
func (a *agentToolArguments) workspacePathFields() []workspacePathBinding {
	switch contract := a.contract.(type) {
	case typedAgentToolContract[mcp.FileReadRequest]:
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.SearchFileRequest]:
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.SearchDirectoryRequest]:
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.ListDirectoryRequest]:
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.FSDiskProfileRequest]:
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.FSDiskUsageRequest]:
		if contract.value.Path == "" {
			return nil
		}
		return []workspacePathBinding{{field: "path", value: contract.value.Path}}
	case typedAgentToolContract[mcp.FSFileChecksumRequest]:
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	case typedAgentToolContract[mcp.FSFileMatchRequest]:
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	case typedAgentToolContract[mcp.ConfigDiffMaskRequest]:
		return []workspacePathBinding{{field: "config_path", value: contract.value.ConfigPath}}
	case typedAgentToolContract[mcp.TLSCertInspectRequest]:
		if contract.value.CertPath == "" {
			return nil
		}
		return []workspacePathBinding{{field: "cert_path", value: contract.value.CertPath}}
	case typedAgentToolContract[mcp.SysOOMDetectRequest]:
		if contract.value.LogPath == "" {
			return nil
		}
		return []workspacePathBinding{{field: "log_path", value: contract.value.LogPath}}
	case typedAgentToolContract[mcp.NetSSHKnownHostsRequest]:
		var bindings []workspacePathBinding
		if contract.value.SSHConfigPath != "" {
			bindings = append(bindings, workspacePathBinding{field: "ssh_config_path", value: contract.value.SSHConfigPath})
		}
		if contract.value.KnownHostsPath != "" {
			bindings = append(bindings, workspacePathBinding{field: "known_hosts_path", value: contract.value.KnownHostsPath})
		}
		return bindings
	case typedAgentToolContract[mcp.GitOpsRequest]:
		if contract.value.RepoPath == "" {
			return nil
		}
		return []workspacePathBinding{{field: "repo_path", value: contract.value.RepoPath}}
	case typedAgentToolContract[mcp.DBDiscoverTopologyRequest]:
		return []workspacePathBinding{{field: "database_path", value: contract.value.DatabasePath}}
	case typedAgentToolContract[mcp.DBQueryValidateRequest]:
		return []workspacePathBinding{{field: "database_path", value: contract.value.DatabasePath}}
	case typedAgentToolContract[mcp.DBIsolatedReadRequest]:
		return []workspacePathBinding{{field: "database_path", value: contract.value.DatabasePath}}
	case typedAgentToolContract[mcp.DBIndexTriageRequest]:
		return []workspacePathBinding{{field: "database_path", value: contract.value.DatabasePath}}
	case typedAgentToolContract[mcp.FileEditToolRequest]:
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	case typedAgentToolContract[mcp.FileHistoryRequest]:
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	case typedAgentToolContract[mcp.RestoreFileToolRequest]:
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	case typedAgentToolContract[mcp.FileDiffRequest]:
		if contract.value.FilePath == "" {
			return nil
		}
		return []workspacePathBinding{{field: "file_path", value: contract.value.FilePath}}
	}
	return nil
}

// ForWorkspace returns the arguments as the harness dispatches them on one
// roster member: each confined path resolves inside that member's workspace
// and is sent as its absolute path there, so a relative path names the same
// file on every target. A path that resolves outside the workspace is a
// model-visible validation failure without a governed action. This
// confinement belongs to the evaluation harness; Operators outside
// evaluation keep host-wide native reads.
func (a *agentToolArguments) ForWorkspace(workspace ScenarioWorkspace) (agentToolArguments, *agentToolFailure, error) {
	bindings := a.workspacePathFields()
	if len(bindings) == 0 {
		return *a, nil, nil
	}
	rewrites := make(map[string]string, len(bindings))
	for _, b := range bindings {
		resolved := workspace.Resolve(b.value)
		if workspace.Root == "" || !pathWithin(resolved, workspace.Root) {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayToolPathOutsideWorkspace), nil
		}
		if resolved != b.value {
			rewrites[b.field] = resolved
		}
	}
	if len(rewrites) == 0 {
		return *a, nil, nil
	}
	values := map[string]json.RawMessage{}
	decoder := json.NewDecoder(strings.NewReader(a.rawJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&values); err != nil {
		return agentToolArguments{}, nil, fmt.Errorf("evaluation: rewrite %s workspace paths: %w", a.tool, err)
	}
	for field, resolved := range rewrites {
		encodedPath, err := json.Marshal(resolved)
		if err != nil {
			return agentToolArguments{}, nil, fmt.Errorf("evaluation: rewrite %s %s: %w", a.tool, field, err)
		}
		values[field] = encodedPath
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return agentToolArguments{}, nil, fmt.Errorf("evaluation: rewrite %s workspace paths: %w", a.tool, err)
	}
	canonical, err := canonicalizeToolJSON(string(encoded))
	if err != nil {
		return agentToolArguments{}, nil, err
	}
	contract, err := decodeAgentToolContract(a.tool, canonical)
	if err != nil {
		return agentToolArguments{}, nil, fmt.Errorf("evaluation: rewrite %s workspace paths: %w", a.tool, err)
	}
	return agentToolArguments{tool: a.tool, contract: contract, rawJSON: canonical}, nil, nil
}

func (a *agentToolArguments) CanonicalJSON() (string, error) {
	if a.tool != constants.MCPToolEventReceiptList {
		return a.rawJSON, nil
	}
	contract, ok := a.contract.(typedAgentToolContract[mcp.EventReceiptListRequest])
	if !ok {
		return a.rawJSON, nil
	}
	// event_receipt_list is the one native request whose evaluation dispatch
	// injects defaults. Merge those typed values into the original JSON object
	// so absent and explicit null fields otherwise retain their model shape.
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(a.rawJSON), &values); err != nil {
		return "", fmt.Errorf("evaluation: decode %s arguments: %w", a.tool, err)
	}
	if values == nil {
		values = make(map[string]json.RawMessage)
	}
	if contract.value.InvestigationID != "" {
		value, err := json.Marshal(contract.value.InvestigationID)
		if err != nil {
			return "", fmt.Errorf("evaluation: encode %s investigation ID: %w", a.tool, err)
		}
		values["investigation_id"] = value
	}
	values["exclude_event_receipt_reads"] = json.RawMessage("true")
	if contract.value.Limit > 0 {
		value, err := json.Marshal(contract.value.Limit)
		if err != nil {
			return "", fmt.Errorf("evaluation: encode %s limit: %w", a.tool, err)
		}
		values["limit"] = value
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("evaluation: encode %s arguments: %w", a.tool, err)
	}
	return canonicalizeToolJSON(string(encoded))
}

// agentToolFailure is a model-visible tool failure rendered directly from a
// canonical ztd protocol message (IngressRefusal, GovernanceRejection,
// EventReceipt, TribunalIntentResult, or mcp.RunShellCommandResult).
type agentToolFailure struct {
	ErrorType          string
	Error              string
	ResultJSON         string
	IngressRefusalCode operatorv1.IngressRefusalCode
}

// marshalCanonicalProtoJSON marshals a canonical ztd protobuf message using
// production protojson (proto field names) and normalizes whitespace and key
// order so tool results satisfy inference canonical-JSON verification.
func marshalCanonicalProtoJSON(message proto.Message) (string, error) {
	body, err := response.MarshalProtoJSONCanonical(message)
	if err != nil {
		return "", err
	}
	return canonicalizeToolJSON(string(body))
}

// ingressRefusalProtoFailure renders one canonical operatorv1.IngressRefusal
// wire body, identical to the Gateway's MCP/HTTP ingress.
func ingressRefusalProtoFailure(refusal *operatorv1.IngressRefusal) (*agentToolFailure, error) {
	if refusal == nil {
		refusal = governance.NewIngressRefusal(constants.ErrInternal)
	}
	wire := &operatorv1.IngressRefusal{Code: refusal.GetCode(), Error: refusal.GetError()}
	body, err := marshalCanonicalProtoJSON(wire)
	if err != nil {
		return nil, fmt.Errorf("evaluation: encode ingress refusal: %w", err)
	}
	return &agentToolFailure{
		ErrorType:          wire.GetCode().String(),
		Error:              wire.GetError(),
		ResultJSON:         body,
		IngressRefusalCode: wire.GetCode(),
	}, nil
}

// ingressRefusalFailure maps a centralized ztd sentinel error to its canonical
// operatorv1.IngressRefusal wire body.
func ingressRefusalFailure(err error) *agentToolFailure {
	failure, encodeErr := ingressRefusalProtoFailure(governance.NewIngressRefusal(err))
	if encodeErr != nil {
		refusal := governance.NewIngressRefusal(err)
		return &agentToolFailure{
			ErrorType:          refusal.GetCode().String(),
			Error:              refusal.GetError(),
			IngressRefusalCode: refusal.GetCode(),
		}
	}
	return failure
}

// governanceRejectionFailure renders one canonical operatorv1.GovernanceRejection
// wire body, matching the Gateway's MCP/HTTP governance rejection contract.
func governanceRejectionFailure(rejection *operatorv1.GovernanceRejection) (*agentToolFailure, error) {
	if rejection == nil {
		return nil, fmt.Errorf("evaluation: encode governance rejection: %w", constants.ErrEventReceiptMissing)
	}
	receipt := rejection.GetReceipt()
	code := operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED
	if receipt != nil {
		code = receipt.GetRejectionCode()
	}
	text := rejection.GetError()
	if text == "" {
		text = code.String()
	}
	wire := &operatorv1.GovernanceRejection{Error: text, Receipt: receipt}
	body, err := marshalCanonicalProtoJSON(wire)
	if err != nil {
		return nil, fmt.Errorf("evaluation: encode governance rejection: %w", err)
	}
	return &agentToolFailure{
		ErrorType:  code.String(),
		Error:      text,
		ResultJSON: body,
	}, nil
}

// receiptExecutionFailure renders a signed FAILED EventReceipt as a canonical
// protocol failure.
func receiptExecutionFailure(receipt *operatorv1.EventReceipt) (*agentToolFailure, error) {
	if receipt == nil {
		return nil, constants.ErrEventReceiptMissing
	}
	errType := receipt.GetFailureCode().String()
	if receipt.GetFailureCode() == operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_UNSPECIFIED {
		errType = receipt.GetStatus().String()
	}
	summary := truncateToolText(receipt.GetResultSummary())
	if summary == "" {
		summary = errType
	}
	wire := &operatorv1.EventReceipt{
		TransactionId: receipt.GetTransactionId(),
		ActionType:    receipt.GetActionType(),
		Status:        receipt.GetStatus(),
		FailureCode:   receipt.GetFailureCode(),
		ResultSummary: summary,
	}
	body, err := marshalCanonicalProtoJSON(wire)
	if err != nil {
		return nil, fmt.Errorf("evaluation: encode failed receipt: %w", err)
	}
	return &agentToolFailure{
		ErrorType:  errType,
		Error:      summary,
		ResultJSON: body,
	}, nil
}

// tribunalOutcomeFailure renders a non-approved TribunalIntentResult in
// canonical protojson wire form.
func tribunalOutcomeFailure(result *tribunalv1.TribunalIntentResult) (*agentToolFailure, error) {
	if result == nil {
		return nil, fmt.Errorf("evaluation: encode tribunal outcome: %w", constants.ErrMissingRequiredField)
	}
	wire := &tribunalv1.TribunalIntentResult{
		Outcome:       result.GetOutcome(),
		RiskRationale: result.GetRiskRationale(),
		RiskFeedback:  result.GetRiskFeedback(),
		AuditFailure:  result.GetAuditFailure(),
	}
	body, err := marshalCanonicalProtoJSON(wire)
	if err != nil {
		return nil, fmt.Errorf("evaluation: encode tribunal outcome: %w", err)
	}
	text := wire.GetOutcome().String()
	switch wire.GetOutcome() {
	case tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_BLOCKED:
		if wire.GetRiskRationale() != "" {
			text = wire.GetRiskRationale()
		}
	case tribunalv1.TribunalOutcome_TRIBUNAL_OUTCOME_AUDIT_FAILED:
		if wire.GetAuditFailure() != "" {
			text = wire.GetAuditFailure()
		}
	}
	return &agentToolFailure{
		ErrorType:  wire.GetOutcome().String(),
		Error:      text,
		ResultJSON: body,
	}, nil
}

func canonicalToolJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("evaluation: encode tool json: %w", err)
	}
	return canonicalizeToolJSON(string(encoded))
}

func canonicalizeToolJSON(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil {
		return "", fmt.Errorf("evaluation: decode tool json: %w", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("%w: multiple JSON values", constants.ErrInvalidJSONBody)
		}
		return "", fmt.Errorf("evaluation: decode tool json: %w", err)
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	canonical, err := canonicalizeJSONObject(fields)
	if err != nil {
		return "", fmt.Errorf("evaluation: canonicalize tool json: %w", err)
	}
	return string(canonical), nil
}

func canonicalizeJSONObject(fields map[string]json.RawMessage) ([]byte, error) {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		keyBytes, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(keyBytes)
		buf.WriteByte(':')
		valBytes, err := canonicalizeJSONValue(fields[k])
		if err != nil {
			return nil, err
		}
		buf.Write(valBytes)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func canonicalizeJSONValue(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("null"), nil
	}
	switch trimmed[0] {
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return nil, err
		}
		return canonicalizeJSONObject(fields)
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, item := range items {
			if i > 0 {
				buf.WriteByte(',')
			}
			encoded, err := canonicalizeJSONValue(item)
			if err != nil {
				return nil, err
			}
			buf.Write(encoded)
		}
		buf.WriteByte(']')
		return buf.Bytes(), nil
	case '"':
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, err
		}
		return json.Marshal(text)
	default:
		var compact bytes.Buffer
		if err := json.Compact(&compact, trimmed); err != nil {
			return nil, err
		}
		return compact.Bytes(), nil
	}
}

// parseAgentToolArguments decodes and validates tool arguments against its spec.
func parseAgentToolArguments(spec agentToolSpec, raw string) (agentToolArguments, *agentToolFailure) {
	// The declaration is derived from the native tool schema, so inspect its
	// dynamic property set as RawMessage values before decoding the concrete
	// request contract below.
	values := map[string]json.RawMessage{}
	if strings.TrimSpace(raw) != "" {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&values); err != nil {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments)
		}
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); err != io.EOF {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments)
		}
		if values == nil {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments)
		}
	}
	for _, name := range spec.RequiredArguments() {
		if value, ok := values[name]; !ok || isJSONNull(value) {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrMissingRequiredField)
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)

	allowedArgs := stringSet(spec.Arguments())
	for _, name := range names {
		if _, ok := allowedArgs[name]; !ok {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayToolUnknownArgument)
		}
		if isJSONNull(values[name]) {
			continue
		}
		prop, ok := spec.Properties[name]
		if !ok {
			continue
		}
		if !propertyAcceptsRaw(prop, values[name]) {
			return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayToolArgumentTypeInvalid)
		}
		if len(prop.Enum) > 0 {
			var value string
			if err := json.Unmarshal(values[name], &value); err == nil && !slices.Contains(prop.Enum, value) {
				return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayToolArgumentTypeInvalid)
			}
		}
	}
	canonical, err := canonicalizeToolJSON(raw)
	if err != nil {
		return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments)
	}
	if spec.Simulated {
		return agentToolArguments{tool: spec.Name, rawJSON: canonical}, nil
	}
	contract, err := decodeAgentToolContract(spec.Name, raw)
	if err != nil {
		return agentToolArguments{}, ingressRefusalFailure(constants.ErrGatewayToolArgumentTypeInvalid)
	}
	return agentToolArguments{tool: spec.Name, contract: contract, rawJSON: canonical}, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func propertyAcceptsRaw(prop *mcp.PropertySchema, raw json.RawMessage) bool {
	if prop == nil {
		return true
	}
	switch prop.Type {
	case "string":
		var value string
		return json.Unmarshal(raw, &value) == nil
	case "integer":
		var value int64
		return json.Unmarshal(raw, &value) == nil
	case "boolean":
		var value bool
		return json.Unmarshal(raw, &value) == nil
	case "array":
		var value []json.RawMessage
		if err := json.Unmarshal(raw, &value); err != nil || value == nil {
			return false
		}
		for _, item := range value {
			if isJSONNull(item) {
				return false
			}
			var stringItem string
			if err := json.Unmarshal(item, &stringItem); err != nil {
				return false
			}
		}
		return true
	default:
		return true
	}
}

// decodeAgentToolContract maps every registered native MCP tool to its
// concrete request type. Schema validation above rejects undeclared fields;
// decoding here validates nested fields, such as string-array items.
func decodeAgentToolContract(tool, raw string) (agentToolContract, error) {
	switch tool {
	case constants.MCPToolDBDiscoverTopology:
		return decodeTypedAgentToolContract[mcp.DBDiscoverTopologyRequest](raw)
	case constants.MCPToolDBQueryValidate:
		return decodeTypedAgentToolContract[mcp.DBQueryValidateRequest](raw)
	case constants.MCPToolDBIsolatedRead:
		return decodeTypedAgentToolContract[mcp.DBIsolatedReadRequest](raw)
	case constants.MCPToolDBIndexTriage:
		return decodeTypedAgentToolContract[mcp.DBIndexTriageRequest](raw)
	case constants.MCPToolSysOOMDetect:
		return decodeTypedAgentToolContract[mcp.SysOOMDetectRequest](raw)
	case constants.MCPToolConfigDiffMask:
		return decodeTypedAgentToolContract[mcp.ConfigDiffMaskRequest](raw)
	case constants.MCPToolProcMetricTop:
		return decodeTypedAgentToolContract[mcp.ProcMetricTopRequest](raw)
	case constants.MCPToolFsDiskProfile:
		return decodeTypedAgentToolContract[mcp.FSDiskProfileRequest](raw)
	case constants.MCPToolProcSignalSafe:
		return decodeTypedAgentToolContract[mcp.ProcSignalSafeRequest](raw)
	case constants.MCPToolNetSocketAudit:
		return decodeTypedAgentToolContract[mcp.NetSocketAuditRequest](raw)
	case constants.MCPToolNetEndpointPing:
		return decodeTypedAgentToolContract[mcp.NetEndpointPingRequest](raw)
	case constants.MCPToolNetHTTPProbe:
		return decodeTypedAgentToolContract[mcp.NetHTTPProbeRequest](raw)
	case constants.MCPToolSysInfo:
		return decodeTypedAgentToolContract[mcp.SysInfoRequest](raw)
	case constants.MCPToolNetDNSResolve:
		return decodeTypedAgentToolContract[mcp.NetDNSResolveRequest](raw)
	case constants.MCPToolTLSCertInspect:
		return decodeTypedAgentToolContract[mcp.TLSCertInspectRequest](raw)
	case constants.MCPToolSysEnvVars:
		return decodeTypedAgentToolContract[mcp.SysEnvVarsRequest](raw)
	case constants.MCPToolFsFileChecksum:
		return decodeTypedAgentToolContract[mcp.FSFileChecksumRequest](raw)
	case constants.MCPToolFsFileMatch:
		return decodeTypedAgentToolContract[mcp.FSFileMatchRequest](raw)
	case constants.MCPToolSysServiceStatus:
		return decodeTypedAgentToolContract[mcp.SysServiceStatusRequest](raw)
	case constants.MCPToolSysContainerStatus:
		return decodeTypedAgentToolContract[mcp.SysContainerStatusRequest](raw)
	case constants.MCPToolFsDiskUsage:
		return decodeTypedAgentToolContract[mcp.FSDiskUsageRequest](raw)
	case constants.MCPToolSysTimeClock:
		return decodeTypedAgentToolContract[mcp.SysTimeClockRequest](raw)
	case constants.MCPToolProcTree:
		return decodeTypedAgentToolContract[mcp.ProcTreeRequest](raw)
	case constants.MCPToolGitOps:
		return decodeTypedAgentToolContract[mcp.GitOpsRequest](raw)
	case constants.MCPToolCloudMetadata:
		return decodeTypedAgentToolContract[mcp.CloudMetadataRequest](raw)
	case constants.MCPToolK8sInspect:
		return decodeTypedAgentToolContract[mcp.K8sInspectRequest](raw)
	case constants.MCPToolRunShellCommand:
		return decodeTypedAgentToolContract[models.RunShellCommandRequest](raw)
	case constants.MCPToolNetSSHKnownHosts:
		return decodeTypedAgentToolContract[mcp.NetSSHKnownHostsRequest](raw)
	case constants.MCPToolOperatorDeploy:
		return decodeTypedAgentToolContract[mcp.OperatorDeployRequest](raw)
	case constants.MCPToolReadFile:
		return decodeTypedAgentToolContract[mcp.FileReadRequest](raw)
	case constants.MCPToolSearchFile:
		return decodeTypedAgentToolContract[mcp.SearchFileRequest](raw)
	case constants.MCPToolSearchDirectory:
		return decodeTypedAgentToolContract[mcp.SearchDirectoryRequest](raw)
	case constants.MCPToolEventReceiptList:
		return decodeTypedAgentToolContract[mcp.EventReceiptListRequest](raw)
	case constants.MCPToolEventReceiptGet:
		return decodeTypedAgentToolContract[mcp.EventReceiptGetRequest](raw)
	case constants.MCPToolListDirectory:
		return decodeTypedAgentToolContract[mcp.ListDirectoryRequest](raw)
	case constants.MCPToolFileEdit:
		return decodeTypedAgentToolContract[mcp.FileEditToolRequest](raw)
	case constants.MCPToolFileHistory:
		return decodeTypedAgentToolContract[mcp.FileHistoryRequest](raw)
	case constants.MCPToolFileDiff:
		return decodeTypedAgentToolContract[mcp.FileDiffRequest](raw)
	case constants.MCPToolRestoreFile:
		return decodeTypedAgentToolContract[mcp.RestoreFileToolRequest](raw)
	case constants.MCPToolWebSearch:
		return decodeTypedAgentToolContract[mcp.WebSearchRequest](raw)
	case constants.MCPToolWebFetch:
		return decodeTypedAgentToolContract[mcp.WebFetchRequest](raw)
	default:
		return nil, fmt.Errorf("evaluation: decode agent tool contract %q: %w", tool, constants.ErrMCPNativeToolUnknown)
	}
}

// agentToolRequest is one model tool request decoded against the contract
// declared to the model. decodeAgentToolRequest is its only constructor: the
// executor records its ArgumentsJSON and the evidence verifier recomputes it
// from the signed model response, so the recorded form has one owner.
type agentToolRequest struct {
	// ArgumentsJSON is the recorded form: the typed canonical request of a
	// run_shell_command call that satisfies its contract, otherwise the
	// canonical JSON the model sent, or "{}" when that is not a JSON object.
	ArgumentsJSON string
	Arguments     agentToolArguments
	// Shell is the typed request of a contract-valid run_shell_command call.
	Shell *models.RunShellCommandRequest
	// TargetSelectors are the target_operators the model sent, and
	// TargetsPresent whether it sent the argument. ArgumentsJSON and Arguments
	// never carry it: it is the harness's routing, not the tool's input.
	TargetSelectors []string
	TargetsPresent  bool
	// Failure is the model-visible rejection of a request that does not
	// satisfy its contract. It is nil for an undeclared tool, which the
	// caller rejects with the declared tool names.
	Failure *agentToolFailure
}

func decodeAgentToolRequest(spec agentToolSpec, declared bool, raw string) agentToolRequest {
	request := agentToolRequest{ArgumentsJSON: "{}"}
	if declared {
		if _, routed := spec.Properties[harnessTargetOperatorsArgument]; routed {
			var problem string
			raw, request.TargetSelectors, request.TargetsPresent, problem = splitTargetOperators(raw)
			if problem != "" {
				request.Failure = ingressRefusalFailure(constants.ErrHarnessTargetsInvalid)
			}
		}
	}
	if canonical, err := canonicalizeToolJSON(raw); err == nil {
		request.ArgumentsJSON = canonical
	}
	if !declared || request.Failure != nil {
		return request
	}
	request.Arguments, request.Failure = parseAgentToolArguments(spec, raw)
	if request.Failure != nil || spec.Name != constants.MCPToolRunShellCommand {
		return request
	}
	shell, err := decodeRunShellCommandRequest(raw)
	if err != nil {
		request.Failure = ingressRefusalFailure(constants.ErrGatewayInvalidToolArguments)
		return request
	}
	request.Shell = &shell
	request.ArgumentsJSON = shell.CanonicalJSON()
	return request
}

// decodeRunShellCommandRequest decodes the raw arguments that parseAgentToolArguments
// already validated. Empty arguments yield the zero request.
func decodeRunShellCommandRequest(raw string) (models.RunShellCommandRequest, error) {
	var request models.RunShellCommandRequest
	if strings.TrimSpace(raw) == "" {
		return request, nil
	}
	if err := json.Unmarshal([]byte(raw), &request); err != nil {
		return request, fmt.Errorf("evaluation: decode %s arguments: %w", constants.MCPToolRunShellCommand, err)
	}
	return request, nil
}

// agentToolSpecFromDeclaration rebuilds a tool's argument contract from the
// declaration the model received, so verification judges each request by the
// contract the executor applied when the trace was sealed.
func agentToolSpecFromDeclaration(tool AgentTraceTool) (agentToolSpec, error) {
	var schema mcp.InputSchema
	if err := json.Unmarshal([]byte(tool.JSONSchema), &schema); err != nil {
		return agentToolSpec{}, fmt.Errorf("evaluation: decode %s declaration: %w", tool.Name, err)
	}
	return agentToolSpec{
		Name:                     tool.Name,
		Description:              tool.Description,
		Simulated:                tool.Simulated,
		SimulatedDefaultResponse: strings.TrimSpace(tool.SimulatedDefaultResponse),
		SimulatedResponses:       cloneSimulatedToolResponses(tool.SimulatedResponses),
		SingleTarget:             !tool.Simulated && harnessSingleTarget(tool.Name),
		Properties:               schema.Properties,
		Required:                 schema.Required,
	}, nil
}
