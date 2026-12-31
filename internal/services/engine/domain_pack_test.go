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
