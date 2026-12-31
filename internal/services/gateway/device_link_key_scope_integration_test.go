// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

func TestDeviceLinkKey_ScopedEnforcementAndManualApproval(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "scoped-device-link-key",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "scoped-dlk-owner")
	cliClient := fixtures.CreateCLIMTLSClient(t, f, owner)
	t.Cleanup(cliClient.CloseIdleConnections)
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	mintScopedKey := func(bindingID string, caps constants.OperatorCapabilities) models.DeviceLinkKeyCreateResponse {
		t.Helper()
		body, err := json.Marshal(models.DeviceLinkKeyCreateRequest{
			TTLSeconds: 180,
			Count:      1,
			DeviceLinkKeyScope: models.DeviceLinkKeyScope{
				AllowedComponentKind: models.PlatformComponentOperator,
				AllowedCapabilities:  caps,
				ExternalBindingID:    bindingID,
			},
		})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
		resp, err := cliClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		rawResp, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, resp.StatusCode, "response body: %s", string(rawResp))
		var out models.DeviceLinkKeyCreateResponse
		require.NoError(t, json.Unmarshal(rawResp, &out))
		return out
	}

	// 1. Operator declaring a capability outside the link key's scope MUST fail closed.
	key1 := mintScopedKey("listing-bad-cap", constants.OperatorCapabilities{constants.OperatorCapabilityInference})
	actPriv1, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	audPriv1, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	depFS1, err := fs.NewRuntimeFileService(testutil.TempDir(t), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	dep1, err := serve.NewOperatorDeploymentRecorder(depFS1, "")
	require.NoError(t, err)
	badClient, err := serve.NewOperatorBootstrapClient(serve.OperatorBootstrapClientConfig{
		URL:               serve.OperatorBootstrapURL("127.0.0.1", f.Service.GetHTTPSPort()),
		InstanceID:        "inst-bad-cap",
		Hostname:          "gpu-host-bad",
		RuntimeConfig:     json.RawMessage(`{"capabilities":["data"]}`),
		ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(actPriv1.PublicKey()),
		AuditorPublicKey:  pqcrypto.EncodePublicKeyHex(audPriv1.PublicKey()),
		DeviceLinkKey:     key1.Key,
		Deployment:        dep1,
		Logger:            slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelBad()
	_, badErr := badClient.Enroll(ctxBad)
	require.Error(t, badErr)
	assert.Contains(t, badErr.Error(), constants.ErrDeviceLinkKeyScopeViolation.Error())

	// 2. Operator declaring matching capabilities creates a PENDING enrollment with
	//    external_binding_id stamped server-side and MUST wait for explicit owner approval.
	key2 := mintScopedKey("listing-42", constants.OperatorCapabilities{constants.OperatorCapabilityInference})
	actPriv2, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	audPriv2, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	depFS2, err := fs.NewRuntimeFileService(testutil.TempDir(t), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	dep2, err := serve.NewOperatorDeploymentRecorder(depFS2, "")
	require.NoError(t, err)
	goodClient, err := serve.NewOperatorBootstrapClient(serve.OperatorBootstrapClientConfig{
		URL:               serve.OperatorBootstrapURL("127.0.0.1", f.Service.GetHTTPSPort()),
		InstanceID:        "inst-gpu-42",
		Hostname:          "ubuntu",
		RuntimeConfig:     json.RawMessage(`{"capabilities":["inference"],"inference_engine":true}`),
		ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(actPriv2.PublicKey()),
		AuditorPublicKey:  pqcrypto.EncodePublicKeyHex(audPriv2.PublicKey()),
		DeviceLinkKey:     key2.Key,
		Deployment:        dep2,
		Logger:            slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)

	type enrollResult struct {
		id  *serve.OperatorIdentity
		err error
	}
	done := make(chan enrollResult, 1)
	ctxGood, cancelGood := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelGood()
	go func() {
		id, enrollErr := goodClient.Enroll(ctxGood)
		done <- enrollResult{id: id, err: enrollErr}
	}()

	// Poll pending enrollments until the Operator's request appears with external_binding_id.
	var pendingReq models.PlatformEnrollmentPendingRequest
	require.Eventually(t, func() bool {
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		if reqErr != nil {
			return false
		}
		resp, doErr := cliClient.Do(req)
		if doErr != nil {
			return false
		}
		defer resp.Body.Close()
		var list models.PlatformEnrollmentPendingResponse
		if json.NewDecoder(resp.Body).Decode(&list) != nil {
			return false
		}
		for _, item := range list.Requests {
			if item.ExternalBindingID == "listing-42" {
				pendingReq = item
				return true
			}
		}
		return false
	}, 10*time.Second, 100*time.Millisecond, "scoped link-key enrollment must wait in pending state with external_binding_id")

	assert.Equal(t, models.PlatformComponentOperator, pendingReq.ComponentKind)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, pendingReq.Capabilities)

	// Confirm enrollment did NOT auto-complete before owner approval.
	select {
	case res := <-done:
		t.Fatalf("enrollment completed without manual owner approval: id=%+v err=%v", res.id, res.err)
	default:
	}

	// Owner approves via the standard decision endpoint.
	approveBody, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
		RequestID: pendingReq.RequestID,
		Decision:  models.PlatformEnrollmentDecisionApprove,
		Reason:    "owner approved test listing-42",
	})
	require.NoError(t, err)
	approveReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(approveBody))
	require.NoError(t, err)
	approveReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	approveResp, err := cliClient.Do(approveReq)
	require.NoError(t, err)
	defer approveResp.Body.Close()
	require.Equal(t, http.StatusOK, approveResp.StatusCode)

	res := <-done
	require.NoError(t, res.err)
	require.NotNil(t, res.id)
	require.NotEmpty(t, res.id.OperatorID)
	require.NotEmpty(t, res.id.OperatorSessionID)

	// Verify the persisted OperatorDocument carries external_binding_id="listing-42".
	listReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+constants.APIPaths.Operators+"?user_id="+owner.UserID, nil)
	require.NoError(t, err)
	listResp, err := cliClient.Do(listReq)
	require.NoError(t, err)
	defer listResp.Body.Close()
	require.Equal(t, http.StatusOK, listResp.StatusCode)

	var slots models.OperatorSlotResponse
	require.NoError(t, json.NewDecoder(listResp.Body).Decode(&slots))
	var found bool
	for _, op := range slots.Operators {
		if op.GetId() == res.id.OperatorID {
			found = true
			assert.Equal(t, "listing-42", op.GetExternalBindingId())
			assert.Equal(t, []string{string(constants.OperatorCapabilityInference)}, op.GetOperatorCapabilities())
		}
	}
	assert.True(t, found, "approved operator must carry external_binding_id from its link key")
}
