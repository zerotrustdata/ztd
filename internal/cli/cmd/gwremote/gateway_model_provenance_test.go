// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gwremote

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestRemoteModelProvenanceClient_Load_RetriesTransientReadTimeout(t *testing.T) {
	t.Parallel()
	winJSON, err := evalv1.MarshalCanonical(&evalv1.ModelProvenanceAttestationWindow{
		ProviderAttemptId: "attempt-prov-retry",
	})
	require.NoError(t, err)
	respBody, err := json.Marshal(models.ModelProvenanceResponse{Window: winJSON})
	require.NoError(t, err)

	mock := &sequencedGetClient{
		outcomes: []struct {
			body []byte
			err  error
		}{
			{err: fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, context.DeadlineExceeded)},
			{body: respBody},
		},
	}
	client := &remoteModelProvenanceClient{client: mock, retryDelay: time.Millisecond}

	window, err := client.Load(testutil.Context(t), "attempt-prov-retry")
	require.NoError(t, err)
	assert.Equal(t, 2, mock.calls)
	assert.Equal(t, "attempt-prov-retry", window.GetProviderAttemptId())
}

func TestRemoteModelProvenanceClient_Load_RejectsMissingInputs(t *testing.T) {
	t.Parallel()
	_, err := (&remoteModelProvenanceClient{}).Load(testutil.Context(t), "attempt-1")
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrNotFound)

	client := &remoteModelProvenanceClient{client: &cmdtest.MockAPIClient{}}
	_, err = client.Load(testutil.Context(t), "")
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrNotFound)
}

func TestNewModelProvenanceRemote_ReturnsClient(t *testing.T) {
	cfg, _, fileSvc := cmdtest.SetupApproveSSETestEnv(t)

	remote, err := newModelProvenanceRemote(fileSvc, cfg)
	require.NoError(t, err)
	require.NotNil(t, remote)
}
