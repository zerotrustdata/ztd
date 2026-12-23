// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// FormationChatDriver implements pareto.AgentDriver directly over ZTD's unified
// RunFormationChat engine (no HTTP shim), allowing head-to-head benchmarking of
// solo models vs. full 3-role formations (Lite Triage -> Dash/Sage ->
// Production Tribunal -> L1/PolicyGuard/L2/L4/L5) through the exact same real
// chat path used in production.
type FormationChatDriver struct {
	subjectID     string
	govCfg        GovernedInferenceConfig
	maxToolRounds int
}

// NewFormationChatDriver constructs a native pareto.AgentDriver backed by
// RunFormationChat.
func NewFormationChatDriver(subjectID string, govCfg GovernedInferenceConfig, maxToolRounds int) (*FormationChatDriver, error) {
	if govCfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: governed inference dispatcher is required", constants.ErrHarnessProxyConfig)
	}
	if strings.TrimSpace(govCfg.Primary.Model) == "" {
		return nil, fmt.Errorf("%w: primary model is required", constants.ErrHarnessProxyConfig)
	}
	id := strings.TrimSpace(subjectID)
	if id == "" {
		if strings.TrimSpace(govCfg.FormationID) != "" {
			id = strings.TrimSpace(govCfg.FormationID)
		} else {
			id = strings.TrimSpace(govCfg.Primary.Model)
		}
	}
	if maxToolRounds <= 0 {
		maxToolRounds = 8
	}
	return &FormationChatDriver{
		subjectID:     id,
		govCfg:        govCfg,
		maxToolRounds: maxToolRounds,
	}, nil
}

// Kind returns pareto.SubjectKindNativeModel.
func (d *FormationChatDriver) Kind() pareto.SubjectKind {
	return pareto.SubjectKindNativeModel
}

// ID returns the canonical subject identifier (formation ID or solo model tag).
func (d *FormationChatDriver) ID() string {
	return d.subjectID
}

// RunTask executes one benchmark task end to end through RunFormationChat over
// transport, returning the final answer and all cryptographically grounded tool
// call evidence.
func (d *FormationChatDriver) RunTask(ctx context.Context, spec envruntime.TaskSpec, tools []envruntime.ToolSpec, transport pareto.ToolTransport) (string, []pareto.ToolCallEvidence, error) {
	cfgCopy := d.govCfg
	proxy, err := NewGovernedAgentProxy(ProxyConfig{
		ToolTransport:     transport,
		AutoExecuteTools:  true,
		MaxToolRounds:     d.maxToolRounds,
		GovernedInference: &cfgCopy,
	})
	if err != nil {
		return "", nil, err
	}

	protoTools := make([]*operatorv1.InferenceToolDeclaration, 0, len(tools))
	for _, ts := range tools {
		canonSchema, err := marshalToolSpecSchema(ts)
		if err != nil {
			return "", nil, fmt.Errorf("formation driver: tool %q schema: %w", ts.Name, err)
		}
		protoTools = append(protoTools, &operatorv1.InferenceToolDeclaration{
			Name:        ts.Name,
			Description: ts.Description,
			JsonSchema:  canonSchema,
		})
	}

	invID := pareto.InvestigationIDFromContext(ctx)
	res, err := proxy.RunFormationChat(ctx, FormationChatRequest{
		InvestigationID: invID,
		Conversation: []*operatorv1.InferenceMessage{{
			Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
			Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: spec.UserPrompt}}},
		}},
		Tools:         protoTools,
		FallbackModel: d.govCfg.Primary.Model,
	})
	if err != nil {
		return "", proxy.AuditHistory(), err
	}
	return res.Text, res.Governance.Receipts, nil
}

type toolSpecProperty struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

type toolSpecJSONSchema struct {
	Properties map[string]toolSpecProperty `json:"properties"`
	Required   []string                    `json:"required,omitempty"`
	Type       string                      `json:"type"`
}

func marshalToolSpecSchema(ts envruntime.ToolSpec) (string, error) {
	props := make(map[string]toolSpecProperty, len(ts.Parameters))
	var required []string
	for _, p := range ts.Parameters {
		typ := strings.TrimSpace(p.Type)
		if typ == "" {
			typ = "string"
		}
		props[p.Name] = toolSpecProperty{Type: typ, Description: strings.TrimSpace(p.Description)}
		if p.Required {
			required = append(required, p.Name)
		}
	}
	raw, err := json.Marshal(toolSpecJSONSchema{
		Properties: props,
		Required:   required,
		Type:       "object",
	})
	if err != nil {
		return "", err
	}
	return canonicalizeWireJSON(raw)
}
