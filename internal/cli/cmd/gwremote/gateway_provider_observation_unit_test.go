// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gwremote

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type sequencedGetClient struct {
	cmdtest.MockAPIClient
	outcomes []struct {
		body []byte
		err  error
	}
	calls int
}

func (s *sequencedGetClient) Get(_ string) ([]byte, error) {
	idx := s.calls
	s.calls++
	if idx >= len(s.outcomes) {
		idx = len(s.outcomes) - 1
	}
	return s.outcomes[idx].body, s.outcomes[idx].err
}

func TestRemoteProviderObservationClient_Load_RetriesTransientReadTimeout(t *testing.T) {
	t.Parallel()
	winJSON, err := evalv1.MarshalCanonical(&evalv1.ProviderBoundaryObservationWindow{
		ProviderAttemptId: "attempt-retry",
	})
	require.NoError(t, err)
	attJSON, err := protojson.Marshal(&operatorv1.InferenceProviderAttemptRecord{
		ProviderAttemptId: "attempt-retry",
	})
	require.NoError(t, err)
	respBody, err := json.Marshal(models.ProviderObservationResponse{
		Window:          winJSON,
		ProviderAttempt: attJSON,
	})
	require.NoError(t, err)

	mock := &sequencedGetClient{
		outcomes: []struct {
			body []byte
			err  error
		}{
			{err: fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, context.DeadlineExceeded)},
			{err: &httpclient.StatusError{StatusCode: http.StatusServiceUnavailable}},
			{body: respBody},
		},
	}
	client := &remoteProviderObservationClient{client: mock, retryDelay: time.Millisecond}

	window, attempt, err := client.Load(testutil.Context(t), "attempt-retry")
	require.NoError(t, err)
	assert.Equal(t, 3, mock.calls)
	assert.Equal(t, "attempt-retry", window.GetProviderAttemptId())
	assert.Equal(t, "attempt-retry", attempt.GetProviderAttemptId())
}

func TestRemoteProviderObservationClient_Load_DoesNotRetryNotFound(t *testing.T) {
	t.Parallel()
	mock := &sequencedGetClient{
		outcomes: []struct {
			body []byte
			err  error
		}{
			{err: &httpclient.StatusError{StatusCode: http.StatusNotFound}},
		},
	}
	client := &remoteProviderObservationClient{client: mock, retryDelay: time.Millisecond}

	_, _, err := client.Load(testutil.Context(t), "attempt-missing")
	var statusErr *httpclient.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusNotFound, statusErr.StatusCode)
	assert.Equal(t, 1, mock.calls)
}

func TestRemoteProviderObservationClient_Load_StopsOnCanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	mock := &sequencedGetClient{
		outcomes: []struct {
			body []byte
			err  error
		}{
			{err: fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, context.DeadlineExceeded)},
		},
	}
	client := &remoteProviderObservationClient{client: mock, retryDelay: time.Millisecond}

	_, _, err := client.Load(ctx, "attempt-cancel")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, mock.calls)
}

func TestRemoteProviderObservationClient_Load_RejectsMissingInputs(t *testing.T) {
	t.Parallel()
	_, _, err := (&remoteProviderObservationClient{}).Load(testutil.Context(t), "attempt-1")
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrNotFound)

	client := &remoteProviderObservationClient{client: &cmdtest.MockAPIClient{}}
	_, _, err = client.Load(testutil.Context(t), "")
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrNotFound)
}

func TestNewProviderObservationRemote_ReturnsClient(t *testing.T) {
	cfg, _, fileSvc := cmdtest.SetupApproveSSETestEnv(t)

	remote, err := NewProviderObservationRemote(fileSvc, cfg)
	require.NoError(t, err)
	require.NotNil(t, remote)
}

func TestNewCampaignWitnessCapture_ReturnsGatewayNotReachableWhenUnhealthy(t *testing.T) {
	cfg, _, fileSvc := cmdtest.SetupApproveSSETestEnv(t)
	cfg.Paths.Host = "http://127.0.0.1:1"

	capture, err := NewCampaignWitnessCapture(fileSvc, evaluation.NewStore(fileSvc), cfg)
	require.ErrorIs(t, err, constants.ErrGatewayNotReachable)
	assert.Nil(t, capture)
}

func TestNewCampaignWitnessCapture_WiresRemotesWhenHealthy(t *testing.T) {
	cfg, _, fileSvc := cmdtest.SetupApproveSSETestEnv(t)
	WithConfiguredGatewayHealthCheck(t, true)

	capture, err := NewCampaignWitnessCapture(fileSvc, evaluation.NewStore(fileSvc), cfg)
	require.NoError(t, err)
	require.NotNil(t, capture)
}
