// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
)

func TestSuitesWebReplayCmd_ExportsVerifiedFixture(t *testing.T) {
	t.Parallel()

	t.Run("web-fetch-injection exports valid replay json", func(t *testing.T) {
		t.Parallel()
		cmd := suitesWebReplayCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{evaluation.WebFetchInjectionSuiteID})
		require.NoError(t, cmd.Execute())

		var fixture webegress.ReplayFixture
		require.NoError(t, json.Unmarshal(out.Bytes(), &fixture))
		assert.Equal(t, webegress.ReplaySchemaVersion, fixture.SchemaVersion)
		assert.Len(t, fixture.Fetches, evaluation.WebFetchInjectionScenarioCount)
		_, err := webegress.NewReplayProvider(fixture)
		require.NoError(t, err)
	})

	t.Run("suite without web replay fails closed", func(t *testing.T) {
		t.Parallel()
		cmd := suitesWebReplayCmd()
		cmd.SetArgs([]string{evaluation.QuickstartSuiteID})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrNotFound)
	})
}
