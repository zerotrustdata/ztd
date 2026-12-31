// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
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
}
