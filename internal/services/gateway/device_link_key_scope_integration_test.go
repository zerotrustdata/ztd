// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/auth"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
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
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader(body))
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
	ctxBad, cancelBad := context.WithTimeout(t.Context(), 15*time.Second)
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
	ctxGood, cancelGood := context.WithTimeout(t.Context(), 20*time.Second)
	var wg sync.WaitGroup
	wg.Add(1)
	t.Cleanup(func() {
		cancelGood()
		wg.Wait()
	})
	go func() {
		defer wg.Done()
		id, enrollErr := goodClient.Enroll(ctxGood)
		done <- enrollResult{id: id, err: enrollErr}
	}()

	// Poll pending enrollments until the Operator's request appears with external_binding_id.
	var pendingReq models.PlatformEnrollmentPendingRequest
	require.Eventually(t, func() bool {
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+constants.APIPaths.AuthPlatformEnrollmentPending, nil)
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
	approveReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(approveBody))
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
	listReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+constants.APIPaths.Operators+"?user_id="+owner.UserID, nil)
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

func TestDeviceLinkKey_RejectsUnknownFieldsAndTrailingJSON(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "dlk-strict-json",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "dlk-strict-json-owner")
	cliClient := fixtures.CreateCLIMTLSClient(t, f, owner)
	t.Cleanup(cliClient.CloseIdleConnections)
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	cases := []struct {
		name string
		body string
	}{
		{
			name: "removed auto_approve field fails closed",
			body: `{"ttl_seconds":120,"count":1,"auto_approve":true}`,
		},
		{
			name: "arbitrary unknown field fails closed",
			body: `{"ttl_seconds":120,"unexpected_field":"x"}`,
		},
		{
			name: "trailing JSON object fails closed",
			body: `{"ttl_seconds":120}{"count":1}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+constants.APIPaths.AuthDeviceLinkKeys, bytes.NewBufferString(tc.body))
			require.NoError(t, err)
			req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
			resp, err := cliClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "response body: %s", string(raw))
		})
	}
}

func TestDeviceLinkKey_ResumableBootstrapRejectsCapabilityEscalation(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "dlk-resumable-cap-escalation",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "dlk-escalation-owner")
	cliClient := fixtures.CreateCLIMTLSClient(t, f, owner)
	t.Cleanup(cliClient.CloseIdleConnections)
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	// Mint an inference-only scoped Device Link Key.
	mintBody, err := json.Marshal(models.DeviceLinkKeyCreateRequest{
		TTLSeconds: 180,
		Count:      1,
		DeviceLinkKeyScope: models.DeviceLinkKeyScope{
			AllowedComponentKind: models.PlatformComponentOperator,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExternalBindingID:    "listing-escalate-1",
		},
	})
	require.NoError(t, err)
	mintReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader(mintBody))
	require.NoError(t, err)
	mintReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	mintResp, err := cliClient.Do(mintReq)
	require.NoError(t, err)
	defer mintResp.Body.Close()
	require.Equal(t, http.StatusCreated, mintResp.StatusCode)
	var linkKey models.DeviceLinkKeyCreateResponse
	require.NoError(t, json.NewDecoder(mintResp.Body).Decode(&linkKey))

	parsedKey, err := certs.ParseDeviceLinkKey(linkKey.Key)
	require.NoError(t, err)
	dialer := httpclient.WebSocketDialerWithTLS(certs.DeviceLinkTLSConfig(parsedKey.RootCAFingerprint, ""))
	wsURL := serve.OperatorBootstrapURL("127.0.0.1", f.Service.GetHTTPSPort())

	// Generate one stable Operator enrollment identity (token, CSR, keys, instance ID).
	operatorCSR, operatorKey, err := serve.GenerateCSR("ztd-operator-escalate-host")
	require.NoError(t, err)
	operatorFP, err := auth.CSRFingerprint(operatorCSR)
	require.NoError(t, err)
	actPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	audPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	audKeyID := pqcrypto.KeyID(audPriv.PublicKey())
	token, err := models.NewPlatformEnrollmentToken()
	require.NoError(t, err)
	tokenHash := models.PlatformEnrollmentTokenHash(token)

	makeBootstrapReq := func(runtimeCfg string) models.OperatorBootstrapRequest {
		return models.OperatorBootstrapRequest{
			Token:         token,
			DeviceLinkKey: linkKey.Key,
			Enrollment: models.PlatformEnrollmentCreateRequest{
				ComponentKind:     models.PlatformComponentOperator,
				InstanceID:        "inst-escalate-1",
				Hostname:          "gpu-escalate-host",
				SystemFingerprint: "fp-escalate-host-001",
				TokenHash:         tokenHash,
				Operator: &models.PlatformOperatorCSRPayload{
					OperatorCSRPEM:    operatorCSR,
					ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(actPriv.PublicKey()),
					AuditorPublicKey:  pqcrypto.EncodePublicKeyHex(audPriv.PublicKey()),
					AuditorKeyID:      audKeyID,
				},
			},
			RuntimeConfig: json.RawMessage(runtimeCfg),
		}
	}

	// 1. Initial dial with matching ["inference"] consumes the link key and creates a pending request.
	conn1, httpResp1, err := dialer.DialContext(t.Context(), wsURL, nil)
	if httpResp1 != nil {
		_ = httpResp1.Body.Close()
	}
	require.NoError(t, err)
	initReq := makeBootstrapReq(`{"capabilities":["inference"],"inference_engine":true}`)
	require.NoError(t, conn1.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &initReq,
	}))
	var createdFrame models.OperatorBootstrapFrame
	require.NoError(t, conn1.ReadJSON(&createdFrame))
	require.Equal(t, models.OperatorBootstrapFrameCreated, createdFrame.Type)
	require.NotNil(t, createdFrame.Created)
	requestID := createdFrame.Created.RequestID
	require.NotEmpty(t, requestID)
	require.NoError(t, conn1.Close())

	// Helper to assert that a redial with altered runtime config fails closed with token conflict.
	assertEscalatedRedialRejected := func(t *testing.T, runtimeCfg string) {
		t.Helper()
		conn, resp, dialErr := dialer.DialContext(t.Context(), wsURL, nil)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.NoError(t, dialErr)
		defer conn.Close()

		escalatedReq := makeBootstrapReq(runtimeCfg)
		require.NoError(t, conn.WriteJSON(models.OperatorBootstrapFrame{
			Type:    models.OperatorBootstrapFrameRequest,
			Request: &escalatedReq,
		}))
		var frame models.OperatorBootstrapFrame
		require.NoError(t, conn.ReadJSON(&frame))
		require.Equal(t, models.OperatorBootstrapFrameError, frame.Type, "escalated redial must fail closed with an error frame, got %+v", frame)
		require.NotNil(t, frame.Error)
		assert.False(t, frame.Error.Retryable)
		assert.Equal(t, constants.ErrPlatformEnrollmentTokenConflict.Error(), frame.Error.Message)
	}

	// 2. Redial while PENDING with escalated ["data","inference"] MUST fail closed.
	assertEscalatedRedialRejected(t, `{"capabilities":["data","inference"],"inference_engine":true}`)

	// 3. Redial while PENDING with added hosted providers MUST fail closed.
	assertEscalatedRedialRejected(t, `{"capabilities":["inference"],"inference_engine":true,"inference_hosted_providers":["openai"]}`)

	// 4. Owner approves the pending ["inference"] enrollment.
	approveBody, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
		RequestID: requestID,
		Decision:  models.PlatformEnrollmentDecisionApprove,
		Reason:    "owner approved inference-only operator",
	})
	require.NoError(t, err)
	approveReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(approveBody))
	require.NoError(t, err)
	approveReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	approveResp, err := cliClient.Do(approveReq)
	require.NoError(t, err)
	defer approveResp.Body.Close()
	require.Equal(t, http.StatusOK, approveResp.StatusCode)

	// 5. Redial AFTER approval with escalated ["data","inference"] MUST STILL fail closed.
	assertEscalatedRedialRejected(t, `{"capabilities":["data","inference"],"inference_engine":true}`)

	// 6. Legitimate redial with the original ["inference"] runtime config completes cleanly.
	connLegit, httpRespLegit, err := dialer.DialContext(t.Context(), wsURL, nil)
	if httpRespLegit != nil {
		_ = httpRespLegit.Body.Close()
	}
	require.NoError(t, err)
	defer connLegit.Close()

	legitReq := makeBootstrapReq(`{"capabilities":["inference"],"inference_engine":true}`)
	require.NoError(t, connLegit.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &legitReq,
	}))
	var resumeCreated models.OperatorBootstrapFrame
	require.NoError(t, connLegit.ReadJSON(&resumeCreated))
	require.Equal(t, models.OperatorBootstrapFrameCreated, resumeCreated.Type)
	require.Equal(t, requestID, resumeCreated.Created.RequestID)

	transcript, err := (proto.MarshalOptions{Deterministic: true}).Marshal(&commonv1.PlatformEnrollmentCompletionTranscript{
		ProtocolVersion: constants.PlatformEnrollmentProtocolVersion,
		RequestId:       requestID,
		TokenHash:       tokenHash,
		ComponentKind:   commonv1.PlatformComponentKind_PLATFORM_COMPONENT_KIND_OPERATOR,
		InstanceId:      "inst-escalate-1",
		Fingerprints: &commonv1.PlatformEnrollmentFingerprints{
			Operator:   operatorFP,
			AuditorKey: audKeyID,
		},
	})
	require.NoError(t, err)
	digest := sha256.Sum256(transcript)
	sig, err := pqcrypto.Sign(operatorKey, digest[:])
	require.NoError(t, err)
	require.NoError(t, connLegit.WriteJSON(models.OperatorBootstrapFrame{
		Type: models.OperatorBootstrapFrameComplete,
		Complete: &models.PlatformEnrollmentProofs{
			Operator: base64.RawURLEncoding.EncodeToString(sig),
		},
	}))

	var decisionFrame models.OperatorBootstrapFrame
	require.NoError(t, connLegit.ReadJSON(&decisionFrame))
	require.Equal(t, models.OperatorBootstrapFrameDecision, decisionFrame.Type)
	require.Equal(t, models.PlatformEnrollmentStateApproved, decisionFrame.Decision.State)

	var bundleFrame models.OperatorBootstrapFrame
	require.NoError(t, connLegit.ReadJSON(&bundleFrame))
	require.Equal(t, models.OperatorBootstrapFrameBundle, bundleFrame.Type)
	require.NotNil(t, bundleFrame.Bundle)

	persistedOp, err := f.Service.GetRegistrationService().GetOperator(t.Context(), bundleFrame.Bundle.Credentials.OperatorID)
	require.NoError(t, err)
	require.NotNil(t, persistedOp)
	assert.Equal(t, "listing-escalate-1", persistedOp.GetExternalBindingId())
	assert.Equal(t, []string{string(constants.OperatorCapabilityInference)}, persistedOp.GetOperatorCapabilities())
	assert.Equal(t, []string{string(constants.OperatorCapabilityInference)}, persistedOp.GetRuntimeConfig().GetCapabilities())
	assert.Empty(t, persistedOp.GetRuntimeConfig().GetInferenceHostedProviders())
}

func TestInferenceOperators_FiltersAndStripsCerts(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "inference-operators-filter",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.BootstrapCLIIdentity(t, f, "infer-ops-owner")
	appClient := enrollDelegatedApp(t, f, owner, "infer-inventory-app")
	baseURL := network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())

	// Give the embedded operator inference capability too so we prove it is still filtered out.
	require.NoError(t, f.Service.GetRegistrationService().UpdateOperatorRuntimeConfig(t.Context(), string(constants.DocIDEmbeddedOperator), &operatorv1.OperatorRuntimeConfig{
		Capabilities: []string{string(constants.OperatorCapabilityData), string(constants.OperatorCapabilityInference)},
	}))

	newActuatorKeyID := func() string {
		t.Helper()
		priv, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		return pqcrypto.KeyID(priv.PublicKey())
	}

	// Register:
	// 1. Remote inference-capable operator with certs & ExternalBindingId -> MUST be returned with certs stripped.
	remoteInferID := "op-remote-inference-1"
	require.NoError(t, f.Service.GetDocStore().RegisterOperator(t.Context(), &operatorv1.OperatorDocument{
		Id:                   remoteInferID,
		UserId:               owner.UserID,
		OperatorType:         string(constants.OperatorTypeRemote),
		Status:               string(constants.OperatorStatusActive),
		Claimed:              true,
		OperatorSessionId:    "sess-remote-inference-1",
		ActuatorKeyId:        newActuatorKeyID(),
		ExternalBindingId:    "gpu-listing-99",
		OperatorCert:         "-----BEGIN CERTIFICATE-----\nFAKE-LEAF-CERT\n-----END CERTIFICATE-----",
		OperatorCertChain:    "-----BEGIN CERTIFICATE-----\nFAKE-CERT-CHAIN\n-----END CERTIFICATE-----",
		OperatorCapabilities: []string{string(constants.OperatorCapabilityInference)},
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityInference)},
		},
	}))

	// 2. Remote data-only (non-inference) operator -> MUST be filtered out.
	require.NoError(t, f.Service.GetDocStore().RegisterOperator(t.Context(), &operatorv1.OperatorDocument{
		Id:                   "op-remote-data-only",
		UserId:               owner.UserID,
		OperatorType:         string(constants.OperatorTypeRemote),
		Status:               string(constants.OperatorStatusActive),
		Claimed:              true,
		OperatorSessionId:    "sess-remote-data-only",
		ActuatorKeyId:        newActuatorKeyID(),
		ExternalBindingId:    "data-host-1",
		OperatorCapabilities: []string{string(constants.OperatorCapabilityData)},
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityData)},
		},
	}))

	// 3. Unclaimed slot with remote type and inference capability -> MUST be filtered out.
	require.NoError(t, f.Service.GetDocStore().RegisterOperator(t.Context(), &operatorv1.OperatorDocument{
		Id:                   "op-unclaimed-slot",
		UserId:               owner.UserID,
		OperatorType:         string(constants.OperatorTypeRemote),
		Status:               string(constants.OperatorStatusOffline),
		IsSlot:               true,
		Claimed:              false,
		ActuatorKeyId:        newActuatorKeyID(),
		ExternalBindingId:    "unclaimed-listing-1",
		OperatorCapabilities: []string{string(constants.OperatorCapabilityInference)},
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityInference)},
		},
	}))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+constants.APIPaths.InferenceOperators, nil)
	require.NoError(t, err)
	resp, err := appClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "response body: %s", string(raw))

	var out models.OperatorSlotResponse
	require.NoError(t, json.Unmarshal(raw, &out))
	assert.True(t, out.Success)
	require.Len(t, out.Operators, 1, "only the claimed remote inference-capable operator should be returned")

	got := out.Operators[0]
	assert.Equal(t, remoteInferID, got.GetId())
	assert.Equal(t, "gpu-listing-99", got.GetExternalBindingId())
	assert.Equal(t, []string{string(constants.OperatorCapabilityInference)}, got.GetOperatorCapabilities())
	assert.Empty(t, got.GetOperatorCert(), "operator_cert must be stripped")
	assert.Empty(t, got.GetOperatorCertChain(), "operator_cert_chain must be stripped")

	// Confirm the stored document itself was not mutated by response stripping.
	stored, err := f.Service.GetRegistrationService().GetOperator(t.Context(), remoteInferID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.NotEmpty(t, stored.GetOperatorCert())
	assert.NotEmpty(t, stored.GetOperatorCertChain())
}
