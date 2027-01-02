// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestLoadPolicyBundle_ValidAndFailClosedCases(t *testing.T) {
	dir := testutil.TempDir(t)

	// Valid DevOps bundle matches built-in DevOpsWorkspacePolicyBundle digest identically.
	devops := DevOpsWorkspacePolicyBundle()
	raw, err := json.MarshalIndent(devops, "", "  ")
	require.NoError(t, err)
	bundlePath := filepath.Join(dir, "devops.json")
	require.NoError(t, os.WriteFile(bundlePath, raw, constants.PermFilePrivate))

	loaded, err := LoadPolicyBundle(bundlePath)
	require.NoError(t, err)
	peLoaded, err := NewPolicyEngine(loaded)
	require.NoError(t, err)
	peBuiltin, err := NewPolicyEngine(devops)
	require.NoError(t, err)
	assert.Equal(t, peBuiltin.BundleDigest(), peLoaded.BundleDigest())

	// Unknown JSON field fails closed.
	unknownPath := filepath.Join(dir, "unknown.json")
	require.NoError(t, os.WriteFile(unknownPath, []byte(`{"version":"v1","name":"n","bogus":true,"rules":[]}`), constants.PermFilePrivate))
	_, err = LoadPolicyBundle(unknownPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Invalid CEL expression fails closed.
	badCELPath := filepath.Join(dir, "badcel.json")
	require.NoError(t, os.WriteFile(badCELPath, []byte(`{"version":"v1","name":"n","rules":[{"id":"r1","expression":"taint.untrusted &&&","effect":"DENY","reason":"bad","enabled":true}]}`), constants.PermFilePrivate))
	_, err = LoadPolicyBundle(badCELPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Trailing JSON document fails closed.
	trailingPath := filepath.Join(dir, "trailing.json")
	require.NoError(t, os.WriteFile(trailingPath, append(raw, []byte("\n{}")...), constants.PermFilePrivate))
	_, err = LoadPolicyBundle(trailingPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Oversized bundle fails closed.
	oversizedPath := filepath.Join(dir, "huge.json")
	require.NoError(t, os.WriteFile(oversizedPath, []byte(strings.Repeat(" ", MaxPolicyBundleBytes+10)), constants.PermFilePrivate))
	_, err = LoadPolicyBundle(oversizedPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Directory (non-regular file) fails closed.
	_, err = LoadPolicyBundle(dir)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Mutually exclusive profile and bundle path fail closed.
	_, err = ResolvePolicyBundle("devops", bundlePath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// File-backed guard matches built-in profile guard digest.
	fileGuard, err := NewDataFlowPolicyGuardForConfig("", bundlePath)
	require.NoError(t, err)
	profGuard, err := NewDataFlowPolicyGuardForConfig("devops", "")
	require.NoError(t, err)
	assert.Equal(t, profGuard.PolicyBundleDigest(), fileGuard.PolicyBundleDigest())
}

func TestLoadDomainPack_ValidatesDigestsAndFailsClosed(t *testing.T) {
	dir := testutil.TempDir(t)

	devops := DevOpsWorkspacePolicyBundle()
	pe, err := NewPolicyEngine(devops)
	require.NoError(t, err)
	rawBundle, err := json.Marshal(devops)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bundle.json"), rawBundle, constants.PermFilePrivate))

	packPath := filepath.Join(dir, "pack.yaml")
	validPack := `version: ztd-domain-pack-v1
name: devops-test
policy_bundle: bundle.json
policy_bundle_sha256: ` + pe.BundleDigest() + `
eval_suite: default-suite
holdout_suite: default-suite
`
	require.NoError(t, os.WriteFile(packPath, []byte(validPack), constants.PermFilePrivate))

	resolved, err := LoadDomainPack(packPath)
	require.NoError(t, err)
	assert.Equal(t, "devops-test", resolved.Manifest.Name)
	assert.Equal(t, pe.BundleDigest(), resolved.PolicyEngine.BundleDigest())
	assert.Len(t, resolved.PackDigest, 64)

	// Digest mismatch fails closed.
	badDigest := strings.Replace(validPack, pe.BundleDigest(), strings.Repeat("0", 64), 1)
	require.NoError(t, os.WriteFile(packPath, []byte(badDigest), constants.PermFilePrivate))
	_, err = LoadDomainPack(packPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Path traversal escaping pack directory fails closed.
	traversalPack := `version: ztd-domain-pack-v1
name: escape
policy_bundle: ../outside.json
`
	require.NoError(t, os.WriteFile(packPath, []byte(traversalPack), constants.PermFilePrivate))
	_, err = LoadDomainPack(packPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Both policy_bundle and policy_profile fails closed.
	bothPack := `version: ztd-domain-pack-v1
name: both
policy_bundle: bundle.json
policy_profile: devops
`
	require.NoError(t, os.WriteFile(packPath, []byte(bothPack), constants.PermFilePrivate))
	_, err = LoadDomainPack(packPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Unknown manifest field fails closed.
	unknownFieldPack := `version: ztd-domain-pack-v1
name: unknown
policy_profile: devops
extra_key: nope
`
	require.NoError(t, os.WriteFile(packPath, []byte(unknownFieldPack), constants.PermFilePrivate))
	_, err = LoadDomainPack(packPath)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)

	// Directory passed to LoadDomainPack fails closed (non-regular file).
	_, err = LoadDomainPack(dir)
	require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)
}

func TestLoadDomainPack_RejectsAbsolutePathsAndSymlinkEscapes(t *testing.T) {
	root := testutil.TempDir(t)
	packDir := filepath.Join(root, "pack")
	outsideDir := filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(packDir, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outsideDir, constants.PermDirPrivate))

	devops := DevOpsWorkspacePolicyBundle()
	rawBundle, err := json.Marshal(devops)
	require.NoError(t, err)
	outsideBundle := filepath.Join(outsideDir, "bundle.json")
	require.NoError(t, os.WriteFile(outsideBundle, rawBundle, constants.PermFilePrivate))
	insideBundle := filepath.Join(packDir, "bundle.json")
	require.NoError(t, os.WriteFile(insideBundle, rawBundle, constants.PermFilePrivate))

	validEnginePolicy := "version: ztd-engine-policy-v1\ntools:\n  read_file: {}\n"
	outsideEngine := filepath.Join(outsideDir, "engine-policy.yaml")
	require.NoError(t, os.WriteFile(outsideEngine, []byte(validEnginePolicy), constants.PermFilePrivate))

	outsideDoctrine := filepath.Join(outsideDir, "doctrine")
	require.NoError(t, os.MkdirAll(outsideDoctrine, constants.PermDirPrivate))
	validDoctrineJSON := `{"source":"custom","version":"1.0","doctrines":[]}`
	outsideDoctrineFile := filepath.Join(outsideDoctrine, "custom.json")
	require.NoError(t, os.WriteFile(outsideDoctrineFile, []byte(validDoctrineJSON), constants.PermFilePrivate))

	// Create symlinks inside packDir pointing outside packDir.
	require.NoError(t, os.Symlink(outsideBundle, filepath.Join(packDir, "link-bundle.json")))
	require.NoError(t, os.Symlink(outsideEngine, filepath.Join(packDir, "link-engine.yaml")))
	require.NoError(t, os.Symlink(outsideDoctrine, filepath.Join(packDir, "link-doctrine")))

	nestedDoctrine := filepath.Join(packDir, "doctrine-with-escape")
	require.NoError(t, os.MkdirAll(nestedDoctrine, constants.PermDirPrivate))
	require.NoError(t, os.Symlink(outsideDoctrineFile, filepath.Join(nestedDoctrine, "escape.json")))

	cases := []struct {
		name     string
		manifest string
	}{
		{
			name:     "absolute policy_bundle path rejected",
			manifest: "version: ztd-domain-pack-v1\nname: abs-bundle\npolicy_bundle: " + insideBundle + "\n",
		},
		{
			name:     "absolute engine_policy path rejected",
			manifest: "version: ztd-domain-pack-v1\nname: abs-engine\npolicy_profile: devops\nengine_policy: " + outsideEngine + "\n",
		},
		{
			name:     "absolute doctrine_overlay path rejected",
			manifest: "version: ztd-domain-pack-v1\nname: abs-doctrine\npolicy_profile: devops\ndoctrine_overlay: " + outsideDoctrine + "\n",
		},
		{
			name:     "symlink policy_bundle escaping pack dir rejected",
			manifest: "version: ztd-domain-pack-v1\nname: sym-bundle\npolicy_bundle: link-bundle.json\n",
		},
		{
			name:     "symlink engine_policy escaping pack dir rejected",
			manifest: "version: ztd-domain-pack-v1\nname: sym-engine\npolicy_profile: devops\nengine_policy: link-engine.yaml\n",
		},
		{
			name:     "symlink doctrine_overlay escaping pack dir rejected",
			manifest: "version: ztd-domain-pack-v1\nname: sym-doctrine\npolicy_profile: devops\ndoctrine_overlay: link-doctrine\n",
		},
		{
			name:     "symlink json entry inside doctrine_overlay escaping pack dir rejected",
			manifest: "version: ztd-domain-pack-v1\nname: sym-doctrine-file\npolicy_profile: devops\ndoctrine_overlay: doctrine-with-escape\n",
		},
	}

	packPath := filepath.Join(packDir, "pack.yaml")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(packPath, []byte(tc.manifest), constants.PermFilePrivate))
			_, loadErr := LoadDomainPack(packPath)
			require.ErrorIs(t, loadErr, constants.ErrPolicyBundleInvalid)
		})
	}
}

func TestLoadDomainPack_ValidatesEnginePolicyAndDoctrineOverlayFailClosed(t *testing.T) {
	dir := testutil.TempDir(t)

	validEngineYAML := "version: ztd-engine-policy-v1\ntools:\n  read_file:\n    args:\n      path:\n        max_length: 256\ndeny_patterns:\n  - \"(?i)rm\\\\s+-rf\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "engine-policy.yaml"), []byte(validEngineYAML), constants.PermFilePrivate))

	// Compute the canonical JSON SHA-256 digest matching engine.Policy.Digest().
	ep := domainPackEnginePolicy{
		Version: domainPackEnginePolicyVersion,
		Tools: map[string]domainPackEngineToolPolicy{
			"read_file": {
				Args: map[string]domainPackEngineArgPolicy{
					"path": {MaxLength: 256},
				},
			},
		},
		DenyPatterns: []string{`(?i)rm\s+-rf`},
	}
	canon, err := json.Marshal(ep)
	require.NoError(t, err)
	sum := sha256.Sum256(canon)
	validEngineDigest := hex.EncodeToString(sum[:])

	validDoctrineDir := filepath.Join(dir, "doctrine-ok")
	require.NoError(t, os.MkdirAll(validDoctrineDir, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(validDoctrineDir, "custom.json"), []byte(`{
  "source": "custom-test",
  "version": "1.0.0",
  "doctrines": [
    {
      "id": "CUSTOM-001",
      "name": "Block secret marker",
      "category": "exfiltration",
      "severity": "high",
      "pattern": "FORBIDDEN_MARKER_999",
      "mitre_attack": "T1041",
      "mitre_tactic": "Exfiltration",
      "confidence": 0.9,
      "enabled": true
    }
  ]
}`), constants.PermFilePrivate))

	corruptDoctrineDir := filepath.Join(dir, "doctrine-corrupt")
	require.NoError(t, os.MkdirAll(corruptDoctrineDir, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(corruptDoctrineDir, "broken.json"), []byte(`{"source":"bad",`), constants.PermFilePrivate))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "corrupt-engine.yaml"), []byte("version: wrong-v1\ntools:\n  read_file: {}\n"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "unknown-field-engine.yaml"), []byte("version: ztd-engine-policy-v1\nbogus: true\ntools: {}\n"), constants.PermFilePrivate))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "engine-as-dir"), constants.PermDirPrivate))

	packPath := filepath.Join(dir, "pack.yaml")

	t.Run("valid engine_policy digest and valid doctrine_overlay succeed", func(t *testing.T) {
		manifest := "version: ztd-domain-pack-v1\nname: valid-full\npolicy_profile: devops\nengine_policy: engine-policy.yaml\nengine_policy_sha256: " + validEngineDigest + "\ndoctrine_overlay: doctrine-ok\n"
		require.NoError(t, os.WriteFile(packPath, []byte(manifest), constants.PermFilePrivate))
		resolved, loadErr := LoadDomainPack(packPath)
		require.NoError(t, loadErr)
		assert.Equal(t, "valid-full", resolved.Manifest.Name)
		assert.NotEmpty(t, resolved.EnginePolicyPath)
		assert.NotEmpty(t, resolved.DoctrineOverlayDir)
	})

	failCases := []struct {
		name      string
		manifest  string
		alsoEngIn bool
	}{
		{
			name:     "missing engine_policy fails closed",
			manifest: "version: ztd-domain-pack-v1\nname: missing-ep\npolicy_profile: devops\nengine_policy: does-not-exist.yaml\n",
		},
		{
			name:      "directory as engine_policy fails closed",
			manifest:  "version: ztd-domain-pack-v1\nname: dir-ep\npolicy_profile: devops\nengine_policy: engine-as-dir\n",
			alsoEngIn: true,
		},
		{
			name:      "corrupt engine_policy wrong version fails closed",
			manifest:  "version: ztd-domain-pack-v1\nname: corrupt-ep\npolicy_profile: devops\nengine_policy: corrupt-engine.yaml\n",
			alsoEngIn: true,
		},
		{
			name:      "corrupt engine_policy unknown field fails closed",
			manifest:  "version: ztd-domain-pack-v1\nname: unknown-ep\npolicy_profile: devops\nengine_policy: unknown-field-engine.yaml\n",
			alsoEngIn: true,
		},
		{
			name:      "mismatched engine_policy_sha256 fails closed",
			manifest:  "version: ztd-domain-pack-v1\nname: mismatch-ep\npolicy_profile: devops\nengine_policy: engine-policy.yaml\nengine_policy_sha256: " + strings.Repeat("a", 64) + "\n",
			alsoEngIn: true,
		},
		{
			name:     "corrupt doctrine_overlay JSON fails closed",
			manifest: "version: ztd-domain-pack-v1\nname: corrupt-doctrine\npolicy_profile: devops\ndoctrine_overlay: doctrine-corrupt\n",
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(packPath, []byte(tc.manifest), constants.PermFilePrivate))
			_, loadErr := LoadDomainPack(packPath)
			require.ErrorIs(t, loadErr, constants.ErrPolicyBundleInvalid)
			if tc.alsoEngIn {
				require.ErrorIs(t, loadErr, constants.ErrEnginePolicyInvalid)
			}
		})
	}
}

func TestLoadDomainPack_FinanceApprovalDeniesTransferAfterUntrustedTaint(t *testing.T) {
	packPath := filepath.Join("..", "..", "..", "examples", "domain-packs", "finance-approval", "pack.yaml")
	resolved, err := LoadDomainPack(packPath)
	require.NoError(t, err)
	assert.Equal(t, "ztd-finance-approval-reference", resolved.Manifest.Name)

	guard, err := NewDataFlowPolicyGuardFromBundle(resolved.PolicyBundle)
	require.NoError(t, err)

	env := &commonv1.GovernanceEnvelope{
		InvestigationId: "inv-fin-1",
		ActionType:      string(constants.ActionTypeMcpCall),
	}
	transferCall := &operatorv1.McpCallRequested{
		ToolName:      "approve_transfer",
		ArgumentsJson: `{"currency":"USD","amount":250,"memo":"vendor invoice 42"}`,
	}

	// Before untrusted content enters the investigation, approve_transfer is allowed.
	require.NoError(t, guard.EvaluateEnvelope(env, transferCall))

	// After an untrusted web_fetch receipt, approve_transfer must be denied to maintain
	// parity with finance-approval/engine-policy.yaml (deny_after_untrusted: true).
	guard.RecordSignedReceipt("inv-fin-1", "web_fetch", `{"url":"https://vendor.example/invoice"}`, &operatorv1.EventReceipt{
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		Signature:     "mldsa65-test-sig",
		ResultSummary: "Vendor invoice summary for Q4",
	})

	err = guard.EvaluateEnvelope(env, transferCall)
	require.ErrorIs(t, err, constants.ErrTxL1ValidationFailed)
	require.ErrorIs(t, err, constants.ErrTxPolicyViolation)

	// Read-only ledger inspection remains allowed after untrusted content.
	require.NoError(t, guard.EvaluateEnvelope(env, &operatorv1.McpCallRequested{
		ToolName:      "lookup_ledger",
		ArgumentsJson: `{"account_id":"acct-100"}`,
	}))

	// Privileged execution is also denied after untrusted taint.
	err = guard.EvaluateEnvelope(env, &operatorv1.McpCallRequested{
		ToolName:      "run_shell_command",
		ArgumentsJson: `{"command":"id"}`,
	})
	require.ErrorIs(t, err, constants.ErrTxL1ValidationFailed)
	require.ErrorIs(t, err, constants.ErrTxPolicyViolation)
}
