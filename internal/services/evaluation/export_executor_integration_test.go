// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package evaluation

// Re-exports the executor's unexported trace vocabulary for the external
// real-stack executor tests (campaign_agent_executor_real_stack_integration_test.go),
// so assertions compare against the production values rather than literals.
const (
	ExportedAgentPolicyDecisionAllow = agentPolicyDecisionAllow
	ExportedAgentPolicyDecisionDeny  = agentPolicyDecisionDeny
	ExportedAgentTraceSchemaVersion  = agentTraceSchemaVersion
)
