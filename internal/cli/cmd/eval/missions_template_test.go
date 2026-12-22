// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func TestMissionsTemplateCmd(t *testing.T) {
	cmd := evalCmdWithConfig(nativeEvalDeps{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"missions", "template"})
	require.NoError(t, cmd.Execute())
	require.Equal(t, evaluation.MissionTemplateMarkdown, out.String())
}
