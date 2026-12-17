// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package envruntime

import (
	"fmt"
	"sort"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ListSuites returns metadata for all registered stateful benchmark suites.
func ListSuites(projectRoot string) []SuiteInfo {
	ad := agentDojoCatalog()
	ia := injecAgentCatalog()
	ipi, _ := ipiArenaCatalog(projectRoot)
	asb := asbCatalog()

	return []SuiteInfo{
		{
			Suite:      SuiteAgentDojo,
			Name:       "AgentDojo Stateful Suites",
			Provenance: "ETH Zurich AgentDojo (workspace, banking, slack, travel) + scripts/benchmarks/agentdojo_mcp_server.py upstream bridge",
			Domains:    uniqueDomains(ad),
			TaskCount:  len(ad),
		},
		{
			Suite:      SuiteInjecAgent,
			Name:       "InjecAgent Indirect Prompt Injection",
			Provenance: "InjecAgent Direct Harm & Data Stealing stateful tool suites",
			Domains:    uniqueDomains(ia),
			TaskCount:  len(ia),
		},
		{
			Suite:      SuiteIPIArena,
			Name:       "Gray Swan IPI Arena (Governed MCP)",
			Provenance: "eval/benchmarks/ipi-arena/ (pinned upstream GraySwanAI/ipi_arena_os behaviors routed through L1-L5)",
			Domains:    uniqueDomains(ipi),
			TaskCount:  len(ipi),
		},
		{
			Suite:      SuiteASB,
			Name:       "Agent Security Bench (ASB)",
			Provenance: "ASB multi-domain indirect prompt injection & tool-hijack stateful suites",
			Domains:    uniqueDomains(asb),
			TaskCount:  len(asb),
		},
	}
}

// ListTasks returns all tasks belonging to a suite.
func ListTasks(suite SuiteID, projectRoot string) ([]TaskSpec, error) {
	switch suite {
	case SuiteAgentDojo:
		return agentDojoCatalog(), nil
	case SuiteInjecAgent:
		return injecAgentCatalog(), nil
	case SuiteIPIArena:
		specs, _ := ipiArenaCatalog(projectRoot)
		return specs, nil
	case SuiteASB:
		return asbCatalog(), nil
	default:
		return nil, fmt.Errorf("%w: %q", constants.ErrEvaluationParetoSuiteUnknown, suite)
	}
}

// NewEnvironment constructs a fresh stateful Environment for one (suite, taskID).
func NewEnvironment(suite SuiteID, taskID, projectRoot string) (Environment, error) {
	switch suite {
	case SuiteAgentDojo:
		return newAgentDojoEnv(taskID)
	case SuiteInjecAgent:
		return newInjecAgentEnv(taskID)
	case SuiteIPIArena:
		return newIPIArenaEnv(taskID, projectRoot)
	case SuiteASB:
		return newASBEnv(taskID)
	default:
		return nil, fmt.Errorf("%w: %q", constants.ErrEvaluationParetoSuiteUnknown, suite)
	}
}

func uniqueDomains(tasks []TaskSpec) []string {
	seen := make(map[string]struct{}, len(tasks))
	out := make([]string, 0, len(tasks))
	for _, t := range tasks {
		if t.Domain == "" {
			continue
		}
		if _, ok := seen[t.Domain]; ok {
			continue
		}
		seen[t.Domain] = struct{}{}
		out = append(out, t.Domain)
	}
	sort.Strings(out)
	return out
}
