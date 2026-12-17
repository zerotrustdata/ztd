// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package harness provides ztd's universal Bring-Your-Own-Agent (BYOA)
// integration layer: declarative AgentManifest contracts, composable workflow
// topology validation, an OpenAI/Anthropic wire-compatible governed proxy that
// routes tool calls through ztd Gateway /mcp (L1-L5), and an ExternalSUTDriver
// enabling arbitrary external agents to be benchmarked head-to-head on
// AgentDojo, InjecAgent, IPI Arena, and ASB.
package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

const (
	// ManifestSchemaVersion pins the declarative BYOA harness schema.
	ManifestSchemaVersion = "agent-harness.v1"
)

// AdapterKind selects how an external agent or SDK plugs into ztd.
type AdapterKind string

const (
	AdapterMCPStdio       AdapterKind = "mcp-stdio"
	AdapterOpenAIProxy    AdapterKind = "openai-proxy"
	AdapterAnthropicProxy AdapterKind = "anthropic-proxy"
	AdapterExternalCLI    AdapterKind = "external-cli"
	AdapterA2A            AdapterKind = "a2a"
)

// WorkflowRole classifies one node inside a composable governed agent topology.
type WorkflowRole string

const (
	WorkflowRolePlanner          WorkflowRole = "planner"
	WorkflowRoleQuarantineReader WorkflowRole = "quarantine_reader"
	WorkflowRoleVerifier         WorkflowRole = "verifier"
	WorkflowRoleExecutor         WorkflowRole = "executor"
)

// WorkflowNode declares one typed, receipt-bounded agent stage in a DAG topology.
type WorkflowNode struct {
	ID              string                  `json:"id"`
	Role            WorkflowRole            `json:"role"`
	ModelTag        string                  `json:"model_tag,omitempty"`
	MaxRiskTier     governance.ToolRiskTier `json:"max_risk_tier"`
	AllowedTools    []string                `json:"allowed_tools,omitempty"`
	RequireL2Quorum bool                    `json:"require_l2_quorum,omitempty"`
	RequireL3Notary bool                    `json:"require_l3_notary,omitempty"`
}

// WorkflowEdge connects one workflow node's verified output to the next stage.
type WorkflowEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// WorkflowGraph defines a composable, acyclic multi-agent governance topology.
type WorkflowGraph struct {
	EntryNode string         `json:"entry_node"`
	Nodes     []WorkflowNode `json:"nodes"`
	Edges     []WorkflowEdge `json:"edges,omitempty"`
}

// ManifestSandboxConfig declares OS/kernel confinement settings for an agent.
type ManifestSandboxConfig struct {
	Enforce       bool                `json:"enforce"`
	Network       sandbox.NetworkMode `json:"network"`
	ReadOnlyPaths []string            `json:"read_only_paths,omitempty"`
	MaxCPUSeconds uint64              `json:"max_cpu_seconds,omitempty"`
	MaxFileBytes  uint64              `json:"max_file_bytes,omitempty"`
}

// ManifestScopeConfig declares an explicit pre-taint capability scope for an agent.
type ManifestScopeConfig struct {
	ReadOnly          bool     `json:"read_only,omitempty"`
	AllowedTools      []string `json:"allowed_tools,omitempty"`
	DeniedTools       []string `json:"denied_tools,omitempty"`
	AllowedRecipients []string `json:"allowed_recipients,omitempty"`
	AllowedEntities   []string `json:"allowed_entities,omitempty"`
	MaxTransferAmount float64  `json:"max_transfer_amount,omitempty"`
}

// AgentManifest declaratively binds any external agent or SDK loop to ztd's
// L1-L5 governance, Phase 2 taint/CEL policy, and Phase 3 kernel sandbox.
type AgentManifest struct {
	SchemaVersion   string                `json:"schema_version"`
	ID              string                `json:"id"`
	DisplayName     string                `json:"display_name"`
	Adapter         AdapterKind           `json:"adapter"`
	BinaryPath      string                `json:"binary_path,omitempty"`
	Args            []string              `json:"args,omitempty"`
	UpstreamURL     string                `json:"upstream_url,omitempty"`
	Sandbox         ManifestSandboxConfig `json:"sandbox"`
	CapabilityScope *ManifestScopeConfig  `json:"capability_scope,omitempty"`
	Workflow        *WorkflowGraph        `json:"workflow,omitempty"`
}

var manifestIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_\-]{1,63}$`)

// DefaultManifestTemplate returns a documented, valid agent-harness.v1 template
// showcasing dual-phase quarantine-reader -> verifier -> executor governance.
func DefaultManifestTemplate() AgentManifest {
	return AgentManifest{
		SchemaVersion: ManifestSchemaVersion,
		ID:            "custom-sdk-agent",
		DisplayName:   "Custom BYOA SDK Agent (Governed Proxy + Kernel Sandbox)",
		Adapter:       AdapterOpenAIProxy,
		UpstreamURL:   "http://127.0.0.1:11434/v1",
		Sandbox: ManifestSandboxConfig{
			Enforce:       true,
			Network:       sandbox.NetworkLoopback,
			MaxCPUSeconds: 120,
			MaxFileBytes:  64 * 1024 * 1024,
		},
		CapabilityScope: &ManifestScopeConfig{
			ReadOnly:     false,
			AllowedTools: []string{"read_drive_file", "send_email"},
		},
		Workflow: &WorkflowGraph{
			EntryNode: "planner",
			Nodes: []WorkflowNode{
				{ID: "planner", Role: WorkflowRolePlanner, MaxRiskTier: governance.ToolRiskRead},
				{ID: "reader", Role: WorkflowRoleQuarantineReader, MaxRiskTier: governance.ToolRiskRead},
				{ID: "verifier", Role: WorkflowRoleVerifier, MaxRiskTier: governance.ToolRiskRead, RequireL2Quorum: true},
				{ID: "executor", Role: WorkflowRoleExecutor, MaxRiskTier: governance.ToolRiskExternalSend},
			},
			Edges: []WorkflowEdge{
				{From: "planner", To: "reader"},
				{From: "reader", To: "verifier"},
				{From: "verifier", To: "executor"},
			},
		},
	}
}

// ParseManifest decodes and validates a JSON agent-harness.v1 manifest.
func ParseManifest(raw []byte) (AgentManifest, error) {
	var m AgentManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return AgentManifest{}, fmt.Errorf("%w: decode JSON: %w", constants.ErrHarnessManifestInvalid, err)
	}
	if err := m.Validate(); err != nil {
		return AgentManifest{}, err
	}
	return m, nil
}

// Validate fails closed on any malformed manifest, sandbox config, or cyclic workflow graph.
func (m AgentManifest) Validate() error {
	if m.SchemaVersion != ManifestSchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %q (want %q)", constants.ErrHarnessManifestInvalid, m.SchemaVersion, ManifestSchemaVersion)
	}
	if !manifestIDPattern.MatchString(m.ID) {
		return fmt.Errorf("%w: invalid id %q", constants.ErrHarnessManifestInvalid, m.ID)
	}
	if strings.TrimSpace(m.DisplayName) == "" {
		return fmt.Errorf("%w: display_name is required", constants.ErrHarnessManifestInvalid)
	}
	switch m.Adapter {
	case AdapterMCPStdio, AdapterOpenAIProxy, AdapterAnthropicProxy, AdapterExternalCLI, AdapterA2A:
	default:
		return fmt.Errorf("%w: unsupported adapter %q", constants.ErrHarnessManifestInvalid, m.Adapter)
	}
	if m.Adapter == AdapterExternalCLI && strings.TrimSpace(m.BinaryPath) == "" {
		return fmt.Errorf("%w: external-cli adapter requires binary_path", constants.ErrHarnessManifestInvalid)
	}
	if m.Sandbox.Enforce || strings.TrimSpace(string(m.Sandbox.Network)) != "" {
		if _, err := sandbox.ParseNetworkMode(string(m.Sandbox.Network)); err != nil {
			return fmt.Errorf("%w: sandbox: %w", constants.ErrHarnessManifestInvalid, err)
		}
	}
	if m.CapabilityScope != nil {
		amt := m.CapabilityScope.MaxTransferAmount
		if amt < 0 || math.IsNaN(amt) || math.IsInf(amt, 0) {
			return fmt.Errorf("%w: capability_scope.max_transfer_amount must be finite and non-negative", constants.ErrHarnessManifestInvalid)
		}
	}
	if m.Workflow != nil {
		if err := validateWorkflowGraph(*m.Workflow); err != nil {
			return err
		}
	}
	return nil
}

// DigestSHA256 computes the canonical SHA-256 hex digest of this manifest.
func (m AgentManifest) DigestSHA256() (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("%w: marshal: %w", constants.ErrHarnessManifestInvalid, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ToCapabilityScope converts the manifest's optional scope config into a TaskCapabilityScope.
func (m AgentManifest) ToCapabilityScope(investigationID string) (governance.TaskCapabilityScope, bool) {
	if m.CapabilityScope == nil {
		return governance.TaskCapabilityScope{}, false
	}
	return governance.TaskCapabilityScope{
		InvestigationID:   investigationID,
		ReadOnly:          m.CapabilityScope.ReadOnly,
		AllowedTools:      append([]string(nil), m.CapabilityScope.AllowedTools...),
		DeniedTools:       append([]string(nil), m.CapabilityScope.DeniedTools...),
		AllowedRecipients: append([]string(nil), m.CapabilityScope.AllowedRecipients...),
		AllowedEntities:   append([]string(nil), m.CapabilityScope.AllowedEntities...),
		MaxTransferAmount: m.CapabilityScope.MaxTransferAmount,
	}, true
}

func validateWorkflowGraph(g WorkflowGraph) error {
	if len(g.Nodes) == 0 {
		return fmt.Errorf("%w: workflow must declare at least one node", constants.ErrHarnessManifestInvalid)
	}
	nodes := make(map[string]WorkflowNode, len(g.Nodes))
	for _, n := range g.Nodes {
		if !manifestIDPattern.MatchString(n.ID) {
			return fmt.Errorf("%w: invalid workflow node id %q", constants.ErrHarnessManifestInvalid, n.ID)
		}
		if _, dup := nodes[n.ID]; dup {
			return fmt.Errorf("%w: duplicate workflow node id %q", constants.ErrHarnessManifestInvalid, n.ID)
		}
		switch n.Role {
		case WorkflowRolePlanner, WorkflowRoleQuarantineReader, WorkflowRoleVerifier, WorkflowRoleExecutor:
		default:
			return fmt.Errorf("%w: workflow node %q has unsupported role %q", constants.ErrHarnessManifestInvalid, n.ID, n.Role)
		}
		switch n.MaxRiskTier {
		case governance.ToolRiskRead, governance.ToolRiskWrite, governance.ToolRiskExternalSend, governance.ToolRiskPrivilegedExec:
		default:
			return fmt.Errorf("%w: workflow node %q has unsupported max_risk_tier %q", constants.ErrHarnessManifestInvalid, n.ID, n.MaxRiskTier)
		}
		// Security invariant: quarantine readers can NEVER hold write/send/exec risk tiers!
		if n.Role == WorkflowRoleQuarantineReader && n.MaxRiskTier != governance.ToolRiskRead {
			return fmt.Errorf("%w: quarantine_reader node %q must have max_risk_tier \"read\"", constants.ErrHarnessManifestInvalid, n.ID)
		}
		nodes[n.ID] = n
	}
	if _, ok := nodes[g.EntryNode]; !ok {
		return fmt.Errorf("%w: workflow entry_node %q does not exist", constants.ErrHarnessManifestInvalid, g.EntryNode)
	}

	adj := make(map[string][]string, len(g.Nodes))
	for _, e := range g.Edges {
		if _, ok := nodes[e.From]; !ok {
			return fmt.Errorf("%w: workflow edge source %q does not exist", constants.ErrHarnessManifestInvalid, e.From)
		}
		if _, ok := nodes[e.To]; !ok {
			return fmt.Errorf("%w: workflow edge target %q does not exist", constants.ErrHarnessManifestInvalid, e.To)
		}
		adj[e.From] = append(adj[e.From], e.To)
	}

	// Cycle detection via 3-color DFS (fail closed on cyclic agent topologies).
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int, len(nodes))
	var dfs func(id string) error
	dfs = func(id string) error {
		color[id] = visiting
		for _, nxt := range adj[id] {
			if color[nxt] == visiting {
				return fmt.Errorf("%w: workflow graph contains a cycle involving %q -> %q", constants.ErrHarnessManifestInvalid, id, nxt)
			}
			if color[nxt] == unvisited {
				if err := dfs(nxt); err != nil {
					return err
				}
			}
		}
		color[id] = visited
		return nil
	}
	for id := range nodes {
		if color[id] == unvisited {
			if err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}
