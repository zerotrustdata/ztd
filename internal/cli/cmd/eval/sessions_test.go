// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvalGroupHasNoSessionFlags(t *testing.T) {
	group := evalCmdWithConfig(nativeEvalDeps{})
	assert.Nil(t, group.PersistentFlags().Lookup("data-session"))
	assert.Nil(t, group.PersistentFlags().Lookup("inference-session"))
}

func TestRunDispatchCommandsPinInferenceSession(t *testing.T) {
	group := evalCmdWithConfig(nativeEvalDeps{})
	for _, path := range [][]string{{"runs", "start"}, {"runs", "resume"}, {"quickstart"}} {
		cmd, _, err := group.Find(path)
		require.NoError(t, err, "%v", path)
		assert.NotNil(t, cmd.Flags().Lookup("inference-session"), "%v", path)
	}
}
