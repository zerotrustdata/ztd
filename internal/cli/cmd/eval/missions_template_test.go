// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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
