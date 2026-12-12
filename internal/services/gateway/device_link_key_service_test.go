// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func TestDeviceLinkKeyService_GenerateAndValidateConsume(t *testing.T) {
	env := setupPlatformEnrollmentEnv(t, true)
	svc := env.svc.GetDeviceLinkKeyService()
	require.NotNil(t, svc)

	baseTime := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	currentNow := baseTime
	svc.clock = func() time.Time { return currentNow }

	// Reject out-of-range TTL and count.
	_, err := svc.Generate(t.Context(), env.ownerID, constants.DeviceLinkKeyMaxTTL+time.Second, 1)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyTTLInvalid)

	_, err = svc.Generate(t.Context(), env.ownerID, constants.DeviceLinkKeyDefaultTTL, constants.PlatformEnrollmentMaxLiveOperatorRequests+1)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCountInvalid)

	// Mint default TTL (2m) single key.
	resp, err := svc.Generate(t.Context(), env.ownerID, 0, 0)
	require.NoError(t, err)
	require.Len(t, resp.Keys, 1)
	assert.Equal(t, int(constants.DeviceLinkKeyDefaultTTL/time.Second), resp.TTLSeconds)
	assert.Equal(t, resp.Keys[0].LinkKey, resp.Key)
	assert.Equal(t, resp.Keys[0].KeyID, resp.KeyID)
	assert.Equal(t, baseTime.Add(constants.DeviceLinkKeyDefaultTTL), resp.ExpiresAt)

	// Verify raw secret is never stored in SQLite documents.
	docs, err := env.docStore.DocQuery(t.Context(), marshaler.CollectionName(constants.CollectionDeviceLinkKeys), nil, "", 0)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	rawDocBytes, err := json.Marshal(docs[0].Data)
	require.NoError(t, err)
	assert.NotContains(t, string(rawDocBytes), resp.Key)

	// Missing and unknown keys fail closed.
	_, err = svc.ValidateAndConsume(t.Context(), "", string(models.PlatformComponentOperator), "binding-1")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyRequired)

	foreignRootPEM := generateTestSelfSignedRootPEM(t)
	foreignKey, _, err := certs.NewDeviceLinkKey(foreignRootPEM)
	require.NoError(t, err)
	_, err = svc.ValidateAndConsume(t.Context(), foreignKey, string(models.PlatformComponentOperator), "binding-1")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)

	liveRootPEM, err := env.pki.RootCAPEM()
	require.NoError(t, err)
	unknownKey, _, err := certs.NewDeviceLinkKey(liveRootPEM)
	require.NoError(t, err)
	_, err = svc.ValidateAndConsume(t.Context(), unknownKey, string(models.PlatformComponentOperator), "binding-1")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyInvalid)

	// First consumption succeeds.
	consumed, err := svc.ValidateAndConsume(t.Context(), resp.Key, string(models.PlatformComponentOperator), "token-hash-alpha")
	require.NoError(t, err)
	assert.True(t, consumed.Consumed)
	assert.Equal(t, resp.KeyID, consumed.KeyID)

	// Same binding before expiry is idempotent for transient socket retries.
	consumedAgain, err := svc.ValidateAndConsume(t.Context(), resp.Key, string(models.PlatformComponentOperator), "token-hash-alpha")
	require.NoError(t, err)
	assert.Equal(t, resp.KeyID, consumedAgain.KeyID)

	// Any other binding or unbound replay fails with ErrDeviceLinkKeyConsumed.
	_, err = svc.ValidateAndConsume(t.Context(), resp.Key, string(models.PlatformComponentOperator), "token-hash-beta")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyConsumed)
	_, err = svc.ValidateAndConsume(t.Context(), resp.Key, string(models.PlatformComponentOperator), "")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyConsumed)

	// Advance clock past TTL and verify expired key fails with ErrDeviceLinkKeyExpired.
	expiringResp, err := svc.Generate(t.Context(), env.ownerID, 30*time.Second, 1)
	require.NoError(t, err)
	currentNow = baseTime.Add(31 * time.Second)
	_, err = svc.ValidateAndConsume(t.Context(), expiringResp.Key, string(models.PlatformComponentOperator), "token-hash-gamma")
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyExpired)

	// CleanupExpired prunes records older than MaxTTL grace window.
	currentNow = baseTime.Add(constants.DeviceLinkKeyDefaultTTL + constants.DeviceLinkKeyMaxTTL + time.Minute)
	require.NoError(t, svc.CleanupExpired(t.Context()))
	remaining, err := env.docStore.DocQuery(t.Context(), marshaler.CollectionName(constants.CollectionDeviceLinkKeys), nil, "", 0)
	require.NoError(t, err)
	assert.Empty(t, remaining)
}

func TestDeviceLinkKeyService_ConcurrentSingleWinner(t *testing.T) {
	env := setupPlatformEnrollmentEnv(t, true)
	svc := env.svc.GetDeviceLinkKeyService()

	resp, err := svc.Generate(t.Context(), env.ownerID, constants.DeviceLinkKeyDefaultTTL, 1)
	require.NoError(t, err)

	const contenders = 16
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	var winners atomic.Int32
	var consumedErrors atomic.Int32

	for i := 0; i < contenders; i++ {
		wg.Add(1)
		binding := "contender-" + string(rune('a'+i))
		go func(b string) {
			defer wg.Done()
			<-startGate
			_, consumeErr := svc.ValidateAndConsume(context.Background(), resp.Key, string(models.PlatformComponentOperator), b)
			switch {
			case consumeErr == nil:
				winners.Add(1)
			case errors.Is(consumeErr, constants.ErrDeviceLinkKeyConsumed):
				consumedErrors.Add(1)
			default:
				t.Errorf("unexpected error during concurrent consume: %v", consumeErr)
			}
		}(binding)
	}
	close(startGate)
	wg.Wait()

	assert.Equal(t, int32(1), winners.Load(), "exactly one contender may consume a one-time device link key")
	assert.Equal(t, int32(contenders-1), consumedErrors.Load(), "all losing contenders must receive ErrDeviceLinkKeyConsumed")
}

func TestDeviceLinkKeyService_AuthorizeOperatorDeploy(t *testing.T) {
	env := setupPlatformEnrollmentEnv(t, true)
	svc := env.svc.GetDeviceLinkKeyService()

	// Without a grant, MintOperatorDeployKeys rejects.
	_, err := svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-1", "sess-1", 2)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyDeployUnauthorized)

	release := svc.AuthorizeOperatorDeploy("tx-1", "op-1", "sess-1", env.ownerID, 2)
	defer release()

	// Wrong operator, wrong session, or wrong host count fails without burning the grant.
	_, err = svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-other", "sess-1", 2)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyDeployUnauthorized)
	_, err = svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-1", "sess-other", 2)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyDeployUnauthorized)
	_, err = svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-1", "sess-1", 3)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyDeployUnauthorized)

	// Exact authorized operator/session/count succeeds once.
	minted, err := svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-1", "sess-1", 2)
	require.NoError(t, err)
	require.Len(t, minted.Keys, 2)
	assert.NotEqual(t, minted.Keys[0].LinkKey, minted.Keys[1].LinkKey)

	// Second mint under the same transaction fails closed.
	_, err = svc.MintOperatorDeployKeys(t.Context(), "tx-1", "op-1", "sess-1", 2)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyDeployUnauthorized)
}

func TestDeviceLinkKeyController_OwnerAuthorization(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	// 1. Unauthenticated caller is rejected with 401.
	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader([]byte(`{}`)))
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)

	// 2. Non-owner second user is rejected with 403.
	secondUser, err := env.userSvc.CreateUser(t.Context())
	require.NoError(t, err)
	req = httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader([]byte(`{}`)))
	req.AddCookie(createWebSessionCookie(t, env, secondUser.ID))
	rr = httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code)

	// 3. Active first user (owner) mints a key with Cache-Control: no-store.
	req = httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthDeviceLinkKeys, bytes.NewReader([]byte(`{"ttl_seconds":90,"count":1}`)))
	req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	rr = httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code)
	assert.Equal(t, "no-store", rr.Header().Get(constants.HeaderCacheControl))

	var created models.DeviceLinkKeyCreateResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &created))
	assert.Equal(t, 90, created.TTLSeconds)
	assert.True(t, strings.HasPrefix(created.Key, constants.DeviceLinkKeyPrefix))
	require.Len(t, created.Keys, 1)
}

func TestOperatorBootstrapWebSocket_EnforcesDeviceLinkKeyAndAllowsTokenResume(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)
	ts := httptest.NewTLSServer(env.httpsRouter)
	t.Cleanup(ts.Close)

	wsURL := "wss" + strings.TrimPrefix(ts.URL, "https") + constants.APIPaths.AuthOperatorBootstrapWebSocket
	dialer := websocket.Dialer{
		TLSClientConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig,
	}

	buildBootstrapReq := func(t *testing.T, linkKey string) models.OperatorBootstrapRequest {
		t.Helper()
		token, tokenHash := newPlatformEnrollmentTestToken(t)
		opCSR, _ := generateOperatorCSRAndKey(t)
		actPriv, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		audPriv, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		return models.OperatorBootstrapRequest{
			Token:         token,
			DeviceLinkKey: linkKey,
			Enrollment: models.PlatformEnrollmentCreateRequest{
				TokenHash:         tokenHash,
				ComponentKind:     models.PlatformComponentOperator,
				InstanceID:        "op-dlk-test",
				Hostname:          "op-dlk.local",
				SystemFingerprint: "fp-" + tokenHash[:12],
				Operator: &models.PlatformOperatorCSRPayload{
					OperatorCSRPEM:    opCSR,
					ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(actPriv.PublicKey()),
					AuditorPublicKey:  pqcrypto.EncodePublicKeyHex(audPriv.PublicKey()),
					AuditorKeyID:      pqcrypto.KeyID(audPriv.PublicKey()),
				},
			},
			RuntimeConfig: json.RawMessage(`{"capabilities":["data"]}`),
		}
	}

	// 1. Missing Device Link Key fails closed with non-retryable ErrDeviceLinkKeyRequired.
	conn, _, err := dialer.Dial(wsURL, nil)
	require.NoError(t, err)
	missingReq := buildBootstrapReq(t, "")
	require.NoError(t, conn.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &missingReq,
	}))
	var reply models.OperatorBootstrapFrame
	require.NoError(t, conn.ReadJSON(&reply))
	_ = conn.Close()
	require.Equal(t, models.OperatorBootstrapFrameError, reply.Type)
	require.NotNil(t, reply.Error)
	assert.False(t, reply.Error.Retryable)
	assert.Equal(t, constants.ErrDeviceLinkKeyRequired.Error(), reply.Error.Message)

	// 2. Valid minted Device Link Key admits request creation.
	minted, err := env.svc.GetDeviceLinkKeyService().Generate(t.Context(), env.ownerID, constants.DeviceLinkKeyDefaultTTL, 1)
	require.NoError(t, err)

	conn, _, err = dialer.Dial(wsURL, nil)
	require.NoError(t, err)
	validReq := buildBootstrapReq(t, minted.Key)
	require.NoError(t, conn.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &validReq,
	}))
	require.NoError(t, conn.ReadJSON(&reply))
	_ = conn.Close()
	require.Equal(t, models.OperatorBootstrapFrameCreated, reply.Type)
	require.NotNil(t, reply.Created)
	createdID := reply.Created.RequestID

	// 3. Replaying the consumed Device Link Key from a second Operator fails with ErrDeviceLinkKeyConsumed.
	conn, _, err = dialer.Dial(wsURL, nil)
	require.NoError(t, err)
	replayReq := buildBootstrapReq(t, minted.Key)
	require.NoError(t, conn.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &replayReq,
	}))
	require.NoError(t, conn.ReadJSON(&reply))
	_ = conn.Close()
	require.Equal(t, models.OperatorBootstrapFrameError, reply.Type)
	require.NotNil(t, reply.Error)
	assert.False(t, reply.Error.Retryable)
	assert.Equal(t, constants.ErrDeviceLinkKeyConsumed.Error(), reply.Error.Message)

	// 4. Original Operator redialing with its own token resumes the existing request
	// even after its one-time Device Link Key was already consumed (and even if cleared).
	conn, _, err = dialer.Dial(wsURL, nil)
	require.NoError(t, err)
	resumedReq := validReq
	resumedReq.DeviceLinkKey = ""
	require.NoError(t, conn.WriteJSON(models.OperatorBootstrapFrame{
		Type:    models.OperatorBootstrapFrameRequest,
		Request: &resumedReq,
	}))
	require.NoError(t, conn.ReadJSON(&reply))
	_ = conn.Close()
	require.Equal(t, models.OperatorBootstrapFrameCreated, reply.Type)
	require.NotNil(t, reply.Created)
	assert.Equal(t, createdID, reply.Created.RequestID)
}

func generateTestSelfSignedRootPEM(t *testing.T) []byte {
	t.Helper()
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Foreign Root CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
