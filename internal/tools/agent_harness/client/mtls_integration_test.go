// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	govpkg "github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestHarnessClient_ReloadsCertificateOnNextHandshake(t *testing.T) {
	ca, caKey, err := generateCA()
	require.NoError(t, err)
	serving, servingKey, err := generateCert(ca, caKey, "server")
	require.NoError(t, err)
	first, firstKey, err := generateCert(ca, caKey, "before-renewal")
	require.NoError(t, err)
	second, secondKey, err := generateCert(ca, caKey, "after-renewal")
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	seen := make(chan string, 2)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.TLS.PeerCertificates[0].Subject.CommonName
		if got := r.Header.Get(constants.HeaderCLISessionID); got != "cli-session" {
			t.Errorf("CLI session header: got %q", got)
		}
		// Each request requires a fresh handshake.
		w.Header().Set("Connection", "close")
		_, _ = w.Write([]byte(`{}`))
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: certs.FIPSCurvePreferences(), ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
		Certificates: []tls.Certificate{{Certificate: [][]byte{serving.Raw}, PrivateKey: servingKey}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	caPath := filepath.Join(testutil.TempDir(t), "ca.pem")
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), constants.PermFilePublic))
	var current atomic.Pointer[tls.Certificate]
	current.Store(&tls.Certificate{Certificate: [][]byte{first.Raw}, PrivateKey: firstKey})
	identity := config.Auth{CABundle: caPath, GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return current.Load(), nil }}
	client, err := New(config.Config{Auth: identity, CLIAuth: identity, MTLSBaseURL: server.URL})
	require.NoError(t, err)
	t.Cleanup(client.http.CloseIdleConnections)
	for i, want := range []string{"before-renewal", "after-renewal"} {
		if i == 1 {
			current.Store(&tls.Certificate{Certificate: [][]byte{second.Raw}, PrivateKey: secondKey})
		}
		status, _, err := client.do(t.Context(), Persona{CLISessionID: "cli-session"}, http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, want, <-seen)
	}
}

func TestMTLSServerClient_Handshake(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	clientCert, clientPriv, err := generateCert(caCert, caPriv, "Test Client")
	if err != nil {
		t.Fatalf("generateCert for client failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	receivedEnvelope := false
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var env govpkg.GovernanceEnvelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Errorf("Failed to decode envelope: %v", err)
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}

		if env.ActionType != "TEST_ACTION" {
			t.Errorf("Expected ActionType 'TEST_ACTION', got '%s'", env.ActionType)
		}

		receivedEnvelope = true
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	clientTLSConfig := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		RootCAs:          caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{clientCert.Raw},
			PrivateKey:  clientPriv,
		}},
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: clientTLSConfig,
		},
		Timeout: 5 * time.Second,
	}

	env := &govpkg.GovernanceEnvelope{
		ProtocolVersion: govpkg.GovernanceProtocolVersionV1,
		OperatorId:      "test-operator",
		Timestamp:       timestamppb.Now(),
		ActionType:      "TEST_ACTION",
		TargetResource:  "localhost",
		Payload:         []byte("test payload"),
		Governance: &commonv1.GovernanceMetadata{
			L2: &commonv1.L2Metadata{
				Votes: []*commonv1.L2Vote{
					{
						SignerKeyId: "test-key",
					},
				},
			},
		},
	}

	id, err := govpkg.GenerateMessageID(env)
	if err != nil {
		t.Fatalf("Failed to generate MessageID: %v", err)
	}
	env.Id = id

	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("Failed to marshal envelope: %v", err)
	}

	resp, err := client.Post(server.URL, "application/json", bytes.NewBuffer(payload))
	if err != nil {
		t.Fatalf("Client POST failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Expected status 200, got %d: %s", resp.StatusCode, string(body))
	}

	if !receivedEnvelope {
		t.Error("Server did not receive the envelope")
	}
}

func TestMTLSServerClient_InvalidClientCert(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	clientTLSConfig := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		RootCAs:          caPool,
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: clientTLSConfig,
		},
		Timeout: 5 * time.Second,
	}

	resp, err := client.Get(server.URL)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Error("Expected TLS handshake error with no client certificate")
	}
}

func TestGetEventReceipt_Success(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	clientCert, clientPriv, err := generateCert(caCert, caPriv, "Test Client")
	if err != nil {
		t.Fatalf("generateCert for client failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	transactionID := "test-tx-123"
	expectedReceipt := &operatorv1.EventReceipt{
		TransactionId:   transactionID,
		TransactionHash: "hash-abc123",
		ActionType:      "EXECUTE_BASH",
		Status:          operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		StateRootBefore: "root-before",
		StateRootAfter:  "root-after",
		Signature:       "sig-def456",
	}
	expectedBody, err := protojson.Marshal(expectedReceipt)
	if err != nil {
		t.Fatalf("failed to marshal expected receipt: %v", err)
	}

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if r.URL.Query().Get("tx_id") != transactionID {
			http.Error(w, "Transaction ID mismatch", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Write(expectedBody)
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	tempDir := testutil.TempDir(t)
	clientCertPath := filepath.Join(tempDir, "client.crt")
	clientKeyPath := filepath.Join(tempDir, "client.key")
	caBundlePath := filepath.Join(tempDir, "ca.pem")

	if err := os.WriteFile(clientCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write client cert: %v", err)
	}
	clientKeyBytes, err := x509.MarshalPKCS8PrivateKey(clientPriv)
	if err != nil {
		t.Fatalf("failed to marshal client key: %v", err)
	}
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: clientKeyBytes}), 0600); err != nil {
		t.Fatalf("failed to write client key: %v", err)
	}
	if err := os.WriteFile(caBundlePath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write CA bundle: %v", err)
	}

	cfg := config.Config{
		MTLSBaseURL: server.URL,
		Auth: config.Auth{
			ClientCert: clientCertPath,
			ClientKey:  clientKeyPath,
			CABundle:   caBundlePath,
		},
	}

	testClient, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ctx := context.Background()
	receipt, body, err := testClient.GetEventReceipt(ctx, transactionID)

	if err != nil {
		t.Fatalf("GetEventReceipt failed: %v", err)
	}

	if receipt == nil {
		t.Fatal("Expected non-nil receipt")
	}

	if receipt.GetTransactionId() != transactionID {
		t.Errorf("Expected TransactionId %s, got %s", transactionID, receipt.GetTransactionId())
	}

	if receipt.GetTransactionHash() != "hash-abc123" {
		t.Errorf("Expected TransactionHash hash-abc123, got %s", receipt.GetTransactionHash())
	}

	if receipt.GetActionType() != "EXECUTE_BASH" {
		t.Errorf("Expected ActionType EXECUTE_BASH, got %s", receipt.GetActionType())
	}

	if receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		t.Errorf("Expected status EXECUTION_STATUS_COMPLETED, got %s", receipt.GetStatus())
	}

	if receipt.GetSignature() != "sig-def456" {
		t.Errorf("Expected signature sig-def456, got %s", receipt.GetSignature())
	}

	if len(body) == 0 {
		t.Error("Expected non-empty response body")
	}
}

func TestGetEventReceipt_NotFound(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	clientCert, clientPriv, err := generateCert(caCert, caPriv, "Test Client")
	if err != nil {
		t.Fatalf("generateCert for client failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	tempDir := testutil.TempDir(t)
	clientCertPath := filepath.Join(tempDir, "client.crt")
	clientKeyPath := filepath.Join(tempDir, "client.key")
	caBundlePath := filepath.Join(tempDir, "ca.pem")

	if err := os.WriteFile(clientCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write client cert: %v", err)
	}
	clientKeyBytes, err := x509.MarshalPKCS8PrivateKey(clientPriv)
	if err != nil {
		t.Fatalf("failed to marshal client key: %v", err)
	}
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: clientKeyBytes}), 0600); err != nil {
		t.Fatalf("failed to write client key: %v", err)
	}
	if err := os.WriteFile(caBundlePath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write CA bundle: %v", err)
	}

	cfg := config.Config{
		MTLSBaseURL: server.URL,
		Auth: config.Auth{
			ClientCert: clientCertPath,
			ClientKey:  clientKeyPath,
			CABundle:   caBundlePath,
		},
	}

	testClient, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ctx := context.Background()
	receipt, _, err := testClient.GetEventReceipt(ctx, "nonexistent-tx")

	if err != nil {
		t.Fatalf("GetEventReceipt should not return error for 404: %v", err)
	}

	if receipt != nil {
		t.Error("Expected nil receipt for 404")
	}
}

func TestGetEventReceipt_ServerError(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	clientCert, clientPriv, err := generateCert(caCert, caPriv, "Test Client")
	if err != nil {
		t.Fatalf("generateCert for client failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal server error"))
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	tempDir := testutil.TempDir(t)
	clientCertPath := filepath.Join(tempDir, "client.crt")
	clientKeyPath := filepath.Join(tempDir, "client.key")
	caBundlePath := filepath.Join(tempDir, "ca.pem")

	if err := os.WriteFile(clientCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write client cert: %v", err)
	}
	clientKeyBytes, err := x509.MarshalPKCS8PrivateKey(clientPriv)
	if err != nil {
		t.Fatalf("failed to marshal client key: %v", err)
	}
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: clientKeyBytes}), 0600); err != nil {
		t.Fatalf("failed to write client key: %v", err)
	}
	if err := os.WriteFile(caBundlePath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write CA bundle: %v", err)
	}

	cfg := config.Config{
		MTLSBaseURL: server.URL,
		Auth: config.Auth{
			ClientCert: clientCertPath,
			ClientKey:  clientKeyPath,
			CABundle:   caBundlePath,
		},
	}

	testClient, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ctx := context.Background()
	receipt, body, err := testClient.GetEventReceipt(ctx, "test-tx")

	if err == nil {
		t.Fatal("Expected error for server error")
	}

	if receipt != nil {
		t.Error("Expected nil receipt for server error")
	}

	if string(body) != "internal server error" {
		t.Errorf("Expected error body 'internal server error', got %s", string(body))
	}
}

func TestGetEventReceipt_InvalidJSON(t *testing.T) {
	caCert, caPriv, err := generateCA()
	if err != nil {
		t.Fatalf("generateCA failed: %v", err)
	}

	serverCert, serverPriv, err := generateCert(caCert, caPriv, "Test Server")
	if err != nil {
		t.Fatalf("generateCert for server failed: %v", err)
	}

	clientCert, clientPriv, err := generateCert(caCert, caPriv, "Test Client")
	if err != nil {
		t.Fatalf("generateCert for client failed: %v", err)
	}

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("invalid json {{{"))
	}))

	server.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{serverCert.Raw},
			PrivateKey:  serverPriv,
		}},
	}

	server.StartTLS()
	defer server.Close()

	tempDir := testutil.TempDir(t)
	clientCertPath := filepath.Join(tempDir, "client.crt")
	clientKeyPath := filepath.Join(tempDir, "client.key")
	caBundlePath := filepath.Join(tempDir, "ca.pem")

	if err := os.WriteFile(clientCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write client cert: %v", err)
	}
	clientKeyBytes, err := x509.MarshalPKCS8PrivateKey(clientPriv)
	if err != nil {
		t.Fatalf("failed to marshal client key: %v", err)
	}
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: clientKeyBytes}), 0600); err != nil {
		t.Fatalf("failed to write client key: %v", err)
	}
	if err := os.WriteFile(caBundlePath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0600); err != nil {
		t.Fatalf("failed to write CA bundle: %v", err)
	}

	cfg := config.Config{
		MTLSBaseURL: server.URL,
		Auth: config.Auth{
			ClientCert: clientCertPath,
			ClientKey:  clientKeyPath,
			CABundle:   caBundlePath,
		},
	}

	testClient, err := New(cfg)
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ctx := context.Background()
	receipt, body, err := testClient.GetEventReceipt(ctx, "test-tx")

	if err == nil {
		t.Fatal("Expected error for invalid JSON")
	}

	if receipt != nil {
		t.Error("Expected nil receipt for invalid JSON")
	}

	if len(body) == 0 {
		t.Error("Expected non-empty response body for invalid JSON")
	}
}
