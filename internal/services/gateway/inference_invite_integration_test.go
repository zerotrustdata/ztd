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

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

func TestInferenceInvites_ScopedAutoAdmitAndSingleIdentityListing(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "inference-invites",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "inference-invite-owner")
	appClient := enrollDelegatedApp(t, f, owner, "ztd-exchange")
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	mintInvite := func(bindingID string, autoApprove bool) models.InferenceInviteCreateResponse {
		t.Helper()
		body, err := json.Marshal(models.InferenceInviteCreateRequest{
			TTLSeconds:        180,
			ExternalBindingID: bindingID,
			AutoApprove:       autoApprove,
		})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+constants.APIPaths.InferenceInvites, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
		resp, err := appClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		rawResp, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, resp.StatusCode, "response body: %s", string(rawResp))
		var out models.InferenceInviteCreateResponse
		require.NoError(t, json.Unmarshal(rawResp, &out))
		return out
	}

	// 1. Mint an inference-only auto-approve invite and verify token contents.
	inv1 := mintInvite("exchange-node-bad-cap", true)
	parsedInv1, err := certs.ParseOperatorInvite(inv1.InviteToken)
	require.NoError(t, err)
	assert.Equal(t, inv1.LinkKey, parsedInv1.LinkKey)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, parsedInv1.Capabilities)
	assert.Contains(t, inv1.JoinCommand, "operator join "+inv1.InviteToken)

	// 2. Operator presenting an inference-only invite while requesting "data" MUST fail closed.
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
		DeviceLinkKey:     inv1.LinkKey,
		Deployment:        dep1,
		Logger:            slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelBad()
	_, badErr := badClient.Enroll(ctxBad)
	require.Error(t, badErr)
	assert.Contains(t, badErr.Error(), constants.ErrDeviceLinkKeyScopeViolation.Error())

	// 3. Operator presenting an inference-only auto-approve invite with capabilities=["inference"]
	//    MUST auto-admit end-to-end through L1-L5 with ZERO manual owner approval calls.
	inv2 := mintInvite("exchange-node-42", true)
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
		DeviceLinkKey:     inv2.LinkKey,
		Deployment:        dep2,
		Logger:            slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	ctxGood, cancelGood := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelGood()
	enrolledID, err := goodClient.Enroll(ctxGood)
	require.NoError(t, err)
	require.NotEmpty(t, enrolledID.OperatorID)
	require.NotEmpty(t, enrolledID.OperatorSessionID)

	// 4. Enrolled app calls GET /api/v1/inference/operators (single identity, zero CLI creds)
	//    and sees the newly auto-admitted Operator matched by external_binding_id, with certs stripped.
	listReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+constants.APIPaths.InferenceOperators, nil)
	require.NoError(t, err)
	listResp, err := appClient.Do(listReq)
	require.NoError(t, err)
	defer listResp.Body.Close()
	require.Equal(t, http.StatusOK, listResp.StatusCode)

	var slots models.OperatorSlotResponse
	require.NoError(t, json.NewDecoder(listResp.Body).Decode(&slots))
	require.True(t, slots.Success)

	var found bool
	for _, op := range slots.Operators {
		assert.Empty(t, op.GetOperatorCert(), "app operator listing must strip cert PEM")
		assert.Empty(t, op.GetOperatorCertChain(), "app operator listing must strip cert chain")
		assert.Equal(t, string(constants.OperatorTypeRemote), op.GetOperatorType())
		if op.GetId() == enrolledID.OperatorID {
			found = true
			assert.Equal(t, "exchange-node-42", op.GetExternalBindingId())
			assert.Equal(t, []string{string(constants.OperatorCapabilityInference)}, op.GetOperatorCapabilities())
		}
	}
	assert.True(t, found, "auto-admitted inference operator must appear in GET /api/v1/inference/operators")
}

func TestInferenceInvites_NotaryPostureRejectsAutoApprove(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "inference-invites-notary",
		Posture:  constants.PostureNotary,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "inference-invite-notary-owner")
	appClient := enrollDelegatedApp(t, f, owner, "ztd-exchange-notary")
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	body, err := json.Marshal(models.InferenceInviteCreateRequest{
		TTLSeconds:        180,
		ExternalBindingID: "node-notary-1",
		AutoApprove:       true,
	})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+constants.APIPaths.InferenceInvites, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	resp, err := appClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "notary posture must reject auto-approve: %s", string(rawResp))
	assert.Contains(t, string(rawResp), constants.ErrDeviceLinkKeyAutoApproveForbidden.Error())
}
