// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/inference/provider_observer"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestProviderObservationControllerHandleProviderObservation_RejectsNonGet(t *testing.T) {
	logger := testutil.NewTestLogger()
	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
	})

	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.InferenceProviderObservations+"attempt-1", nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
}

func TestProviderObservationControllerHandleProviderObservation_NotFound(t *testing.T) {
	logger := testutil.NewTestLogger()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	windows, err := provider_observer.NewWindowStore(fileSvc)
	require.NoError(t, err)
	attempts, err := inference.NewAttemptStore(fileSvc)
	require.NoError(t, err)

	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Windows:   windows,
		Attempts:  attempts,
	})

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.InferenceProviderObservations+"missing-attempt", nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestProviderObservationControllerHandleProviderObservation_SynthesizesAttemptFromWindow(t *testing.T) {
	ctx := context.Background()
	logger := testutil.NewTestLogger()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	windows, err := provider_observer.NewWindowStore(fileSvc)
	require.NoError(t, err)
	attempts, err := inference.NewAttemptStore(fileSvc)
	require.NoError(t, err)

	started := time.Unix(1_700_000_000, 0).UnixMilli()
	completed := time.Unix(1_700_000_010, 0).UnixMilli()
	window := &evalv1.ProviderBoundaryObservationWindow{
		SchemaVersion:              provider_observer.SchemaVersion,
		ProviderAttemptId:          "attempt-window-only",
		ObserverId:                 "observer-test",
		ObserverClockSource:        provider_observer.DefaultObserverClockSource,
		WindowStartedAtUnixNanos:   uint64(time.Unix(1_700_000_000, 0).UnixNano()),
		WindowCompletedAtUnixNanos: uint64(time.Unix(1_700_000_010, 0).UnixNano()),
		AttemptStartedAtUnixMs:     started,
		AttemptCompletedAtUnixMs:   completed,
		Samples: []*evalv1.ProviderBoundaryHardwareSample{{
			ObservedAtUnixNanos: uint64(time.Unix(1_700_000_001, 0).UnixNano()),
			HostRamAvailability: evalv1.ProviderHardwareMetricAvailability_PROVIDER_HARDWARE_METRIC_AVAILABILITY_REPORTED,
			HostRamUsedBytes:    1,
			HostRamTotalBytes:   2,
		}},
	}
	digest, err := provider_observer.ComputeObservationDigest(window)
	require.NoError(t, err)
	window.ObservationDigest = digest
	require.NoError(t, windows.Save(ctx, window))

	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Windows:   windows,
		Attempts:  attempts,
	})

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.InferenceProviderObservations+"attempt-window-only", nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	var resp models.ProviderObservationResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	loadedAttempt := &operatorv1.InferenceProviderAttemptRecord{}
	require.NoError(t, protojson.Unmarshal(resp.ProviderAttempt, loadedAttempt))
	assert.Equal(t, "attempt-window-only", loadedAttempt.GetProviderAttemptId())
	assert.Equal(t, started, loadedAttempt.GetStartedAtUnixMs())
	assert.Equal(t, completed, loadedAttempt.GetCompletedAtUnixMs())
}

func TestProviderObservationControllerHandleProviderObservation_ReturnsBundle(t *testing.T) {
	ctx := context.Background()
	logger := testutil.NewTestLogger()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	windows, err := provider_observer.NewWindowStore(fileSvc)
	require.NoError(t, err)
	attempts, err := inference.NewAttemptStore(fileSvc)
	require.NoError(t, err)

	attempt := &operatorv1.InferenceProviderAttemptRecord{
		ProviderAttemptId: "attempt-1",
		Status:            operatorv1.InferenceProviderAttemptStatus_INFERENCE_PROVIDER_ATTEMPT_STATUS_COMPLETED,
		StartedAtUnixMs:   time.Unix(1_700_000_000, 0).UnixMilli(),
		CompletedAtUnixMs: time.Unix(1_700_000_010, 0).UnixMilli(),
	}
	require.NoError(t, writeProviderAttemptRecord(ctx, fileSvc, attempt))

	window := &evalv1.ProviderBoundaryObservationWindow{
		SchemaVersion:              provider_observer.SchemaVersion,
		ProviderAttemptId:          "attempt-1",
		ObserverId:                 "observer-test",
		ObserverClockSource:        provider_observer.DefaultObserverClockSource,
		WindowStartedAtUnixNanos:   uint64(time.Unix(1_700_000_000, 0).UnixNano()),
		WindowCompletedAtUnixNanos: uint64(time.Unix(1_700_000_010, 0).UnixNano()),
		AttemptStartedAtUnixMs:     attempt.GetStartedAtUnixMs(),
		AttemptCompletedAtUnixMs:   attempt.GetCompletedAtUnixMs(),
		Samples: []*evalv1.ProviderBoundaryHardwareSample{{
			ObservedAtUnixNanos:        uint64(time.Unix(1_700_000_001, 0).UnixNano()),
			VramBytesAvailability:      evalv1.ProviderHardwareMetricAvailability_PROVIDER_HARDWARE_METRIC_AVAILABILITY_REPORTED,
			VramUsedBytes:              1000,
			GpuUtilizationAvailability: evalv1.ProviderHardwareMetricAvailability_PROVIDER_HARDWARE_METRIC_AVAILABILITY_REPORTED,
			GpuUtilizationPercent:      42,
		}},
	}
	digest, err := provider_observer.ComputeObservationDigest(window)
	require.NoError(t, err)
	window.ObservationDigest = digest
	require.NoError(t, windows.Save(ctx, window))

	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Windows:   windows,
		Attempts:  attempts,
	})

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.InferenceProviderObservations+"attempt-1", nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	var resp models.ProviderObservationResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Window)
	require.NotEmpty(t, resp.ProviderAttempt)

	loadedWindow := &evalv1.ProviderBoundaryObservationWindow{}
	require.NoError(t, evalv1.UnmarshalCanonical(resp.Window, loadedWindow))
	assert.Equal(t, "attempt-1", loadedWindow.GetProviderAttemptId())

	loadedAttempt := &operatorv1.InferenceProviderAttemptRecord{}
	require.NoError(t, protojson.Unmarshal(resp.ProviderAttempt, loadedAttempt))
	assert.Equal(t, "attempt-1", loadedAttempt.GetProviderAttemptId())
}

type stubProviderObservationPreflight struct {
	err      error
	sessions *[]string
}

func (s stubProviderObservationPreflight) PreflightCommandDelivery(_ context.Context, inferenceSessionIDs []string) error {
	if s.sessions != nil {
		*s.sessions = append([]string(nil), inferenceSessionIDs...)
	}
	return s.err
}

func providerObservationPreflightURL(sessionIDs ...string) string {
	query := url.Values{}
	for _, sessionID := range sessionIDs {
		query.Add(constants.InferenceSessionIDQueryParam, sessionID)
	}
	target := constants.APIPaths.InferenceProviderObservations + constants.InferenceProviderObservationsPreflightSuffix
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return target
}

func TestProviderObservationControllerHandleProviderObservationPreflight_Ready(t *testing.T) {
	logger := testutil.NewTestLogger()
	var sessions []string
	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:                 logger,
		Responder:              response.NewWriter(logger),
		ObservationCoordinator: stubProviderObservationPreflight{sessions: &sessions},
	})

	req := httptest.NewRequest(http.MethodGet, providerObservationPreflightURL("session-a", " ", " session-b "), nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, "ready", resp["status"])
	assert.Equal(t, []string{"session-a", "session-b"}, sessions)
}

func TestProviderObservationControllerHandleProviderObservationPreflight_RequiresInferenceSession(t *testing.T) {
	logger := testutil.NewTestLogger()
	called := []string{"not-called"}
	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:                 logger,
		Responder:              response.NewWriter(logger),
		ObservationCoordinator: stubProviderObservationPreflight{sessions: &called},
	})

	for _, target := range []string{providerObservationPreflightURL(), providerObservationPreflightURL(" ")} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rr := httptest.NewRecorder()
		controller.handleProviderObservation(rr, req)
		assert.Equal(t, http.StatusBadRequest, rr.Code, target)
	}
	assert.Equal(t, []string{"not-called"}, called)
}

func TestProviderObservationControllerHandleProviderObservationPreflight_MapsErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "missing field", err: constants.ErrMissingRequiredField, want: http.StatusBadRequest},
		{name: "coordinator unavailable", err: constants.ErrServiceUnavailable, want: http.StatusServiceUnavailable},
		{name: "no subscriber", err: constants.ErrEvaluationObservationUnavailable, want: http.StatusServiceUnavailable},
		{name: "no observer", err: constants.ErrProviderBoundaryObserverNotFound, want: http.StatusServiceUnavailable},
		{name: "ambiguous observer", err: constants.ErrProviderBoundaryObserverAmbiguous, want: http.StatusServiceUnavailable},
		{name: "list failure", err: constants.ErrInternal, want: http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger := testutil.NewTestLogger()
			controller := newProviderObservationController(ProviderObservationControllerDeps{
				Logger:                 logger,
				Responder:              response.NewWriter(logger),
				ObservationCoordinator: stubProviderObservationPreflight{err: tc.err},
			})

			req := httptest.NewRequest(http.MethodGet, providerObservationPreflightURL("session-a"), nil)
			rr := httptest.NewRecorder()
			controller.handleProviderObservation(rr, req)

			assert.Equal(t, tc.want, rr.Code)
		})
	}
}

func TestProviderObservationControllerHandleProviderObservationPreflight_UnavailableWithoutCoordinator(t *testing.T) {
	logger := testutil.NewTestLogger()
	controller := newProviderObservationController(ProviderObservationControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
	})

	req := httptest.NewRequest(http.MethodGet, providerObservationPreflightURL("session-a"), nil)
	rr := httptest.NewRecorder()
	controller.handleProviderObservation(rr, req)

	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
}

func writeProviderAttemptRecord(ctx context.Context, fileSvc fs.RuntimeFileService, record *operatorv1.InferenceProviderAttemptRecord) error {
	dir := filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceAttemptsDirname)
	if err := fileSvc.MkdirAll(ctx, dir, constants.PermDirStandard); err != nil {
		return err
	}
	body, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(record)
	if err != nil {
		return err
	}
	return fileSvc.WriteFile(ctx, filepath.Join(dir, record.GetProviderAttemptId()+constants.FileExtJSON), body, constants.PermFilePrivate)
}
