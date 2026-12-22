// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !llamaengine

package engine

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestEngineCLI_ServeStubReturnsNotBuilt(t *testing.T) {
	dir := testutil.TempDir(t)
	root := wrapWithJSONFlag(Cmd())
	root.SetArgs([]string{"engine", "serve", "--model", filepath.Join(dir, "model.gguf"), "--policy", filepath.Join(dir, "policy.yaml")})
	err := root.Execute()
	require.ErrorIs(t, err, constants.ErrInferenceEngineNotBuilt)
}
