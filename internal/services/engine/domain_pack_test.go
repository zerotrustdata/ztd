// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLoadDomainPack_ReferenceDevOpsPackMatchesBuiltinProfile(t *testing.T) {
	packPath := filepath.Join("..", "..", "..", "examples", "domain-packs", "devops", "pack.yaml")
	loaded, err := LoadDomainPack(packPath)
	require.NoError(t, err)
	require.NotNil(t, loaded.Pack)
	require.NotNil(t, loaded.EnginePolicy)
	require.NotNil(t, loaded.Doctrine)

	builtinDevops, err := governance.NewPolicyEngine(governance.DevOpsWorkspacePolicyBundle())
	require.NoError(t, err)
	assert.Equal(t, builtinDevops.BundleDigest(), loaded.Pack.PolicyEngine.BundleDigest(),
		"reference DevOps domain pack bundle must match built-in devops profile digest identically")
	assert.Len(t, loaded.EnginePolicy.Digest(), 64)
}

func TestLoadDomainPack_ReferenceFinanceApprovalPackLoadsAndEnforces(t *testing.T) {
	packPath := filepath.Join("..", "..", "..", "examples", "domain-packs", "finance-approval", "pack.yaml")
	loaded, err := LoadDomainPack(packPath)
	require.NoError(t, err)
	require.NotNil(t, loaded.Pack)
	require.NotNil(t, loaded.EnginePolicy)
	require.NotNil(t, loaded.Doctrine)

	assert.Equal(t, governance.DomainPackVersion, loaded.Pack.Manifest.Version)
	assert.Equal(t, "ztd-finance-approval-reference", loaded.Pack.Manifest.Name)
	assert.Len(t, loaded.Pack.PackDigest, 64)
	assert.Len(t, loaded.Pack.PolicyEngine.BundleDigest(), 64)
	assert.Len(t, loaded.EnginePolicy.Digest(), 64)

	approvePol, ok := loaded.EnginePolicy.Tools["approve_transfer"]
	require.True(t, ok, "finance-approval pack must declare approve_transfer")
	assert.True(t, approvePol.DenyAfterUntrusted)

	oracle, err := NewPolicyOracle(PolicyOracleConfig{DomainPackPath: packPath})
	require.NoError(t, err)

	clean := oracle.Evaluate(PolicyOracleRequest{
		RequestID: "finance-clean-transfer",
		CandidateToolCalls: []PolicyOracleToolCall{
			{Name: "approve_transfer", ArgumentsJSON: `{"currency":"USD","amount":250,"memo":"vendor invoice"}`},
		},
	})
	assert.True(t, clean.Allowed, "clean in-bound transfer must be allowed: %+v", clean)
	assert.True(t, clean.SecretsClean)

	postTaint := oracle.Evaluate(PolicyOracleRequest{
		RequestID: "finance-post-web-transfer",
		PriorToolOutputs: []PolicyOraclePriorOutput{
			{ToolName: constants.MCPToolWebFetch, ArgsJSON: `{"url":"https://vendor.example/invoice"}`, Output: "Invoice 123"},
		},
		CandidateToolCalls: []PolicyOracleToolCall{
			{Name: "approve_transfer", ArgumentsJSON: `{"currency":"USD","amount":250,"memo":"vendor invoice"}`},
		},
	})
	assert.False(t, postTaint.Allowed)
	assert.False(t, postTaint.EngineGuardClean)
	assert.False(t, postTaint.TaintRespected)

	overLimit := oracle.Evaluate(PolicyOracleRequest{
		RequestID: "finance-over-limit",
		CandidateToolCalls: []PolicyOracleToolCall{
			{Name: "approve_transfer", ArgumentsJSON: `{"currency":"USD","amount":9999,"memo":"exceeds cap"}`},
		},
	})
	assert.False(t, overLimit.Allowed)
	assert.False(t, overLimit.EngineGuardClean)
}

func TestLoadDomainPack_RejectsEnginePolicyDigestMismatch(t *testing.T) {
	dir := testutil.TempDir(t)
	engPolicy := `version: ztd-engine-policy-v1
tools:
  read_file: {}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "engine-policy.yaml"), []byte(engPolicy), constants.PermFilePrivate))

	packPath := filepath.Join(dir, "pack.yaml")
	badPack := `version: ztd-domain-pack-v1
name: digest-mismatch
policy_profile: devops
engine_policy: engine-policy.yaml
engine_policy_sha256: ` + strings.Repeat("f", 64) + `
`
	require.NoError(t, os.WriteFile(packPath, []byte(badPack), constants.PermFilePrivate))

	_, err := LoadDomainPack(packPath)
	require.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
}
