// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package auth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/certs"
	cliauth "github.com/zerotrustdata/ztd/internal/cli/auth"
	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	ztdfs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

// linkKeyGateway is a real Gateway with a bootstrapped owner, reached only
// through its HTTPS listener.
type linkKeyGateway struct {
	fixture *fixtures.GatewayFixture
	owner   *fixtures.ClientIdentity
	url     string
}

func startLinkKeyGateway(t *testing.T) *linkKeyGateway {
	t.Helper()
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{TestName: t.Name(), Posture: constants.PostureDoctrine})
	f.WaitForReady(t)
	owner := fixtures.BootstrapCLIIdentity(t, f, "device-link-key-owner")
	return &linkKeyGateway{fixture: f, owner: owner, url: network.LocalhostHTTPSURL(f.Service.GetHTTPSPort())}
}

// mint issues one Device Link Key on the Gateway, as the Console or
// 'ztd operator link-key' would for the owner.
func (g *linkKeyGateway) mint(t *testing.T) string {
	t.Helper()
	issued, err := g.fixture.Service.GetDeviceLinkKeyService().Generate(t.Context(), g.owner.UserID, 0, 1)
	require.NoError(t, err)
	require.NotEmpty(t, issued.Key)
	return issued.Key
}

// approveApp records the owner decision for an app enrollment target.
func (g *linkKeyGateway) approveApp(ctx context.Context, target models.PlatformEnrollmentDecisionTarget) error {
	_, err := g.fixture.Service.GetPlatformEnrollmentService().DecideBatch(ctx, g.owner.UserID, models.PlatformEnrollmentBatchDecisionRequest{
		Requests: []models.PlatformEnrollmentDecisionTarget{target}, Decision: models.PlatformEnrollmentDecisionApprove,
	})
	return err
}

// newRemoteRuntime returns a client runtime that has never seen the Gateway:
// no trust bundle on disk and no CLI identity.
func newRemoteRuntime(t *testing.T, gatewayURL string) (ztdfs.RuntimeFileService, *cliconfig.Config) {
	t.Helper()
	fileSvc, err := ztdfs.NewRuntimeFileService(testutil.TempDir(t), testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))
	cfg := &cliconfig.Config{RuntimeDir: fileSvc.Resolve(""), Paths: &cliconfig.PathsConfig{Host: gatewayURL}, Keyring: keystoretest.NewMemoryKeyring()}
	_, err = cliauth.ReadTrustBundle(fileSvc, cfg)
	require.Error(t, err, "remote runtime must start without a trust bundle")
	return fileSvc, cfg
}

// requireSecretNotPersisted fails if the raw link key appears in any file
// under the runtime root.
func requireSecretNotPersisted(t *testing.T, root, linkKey string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		assert.Falsef(t, bytes.Contains(data, []byte(linkKey)), "raw device link key persisted in %s", path)
		return nil
	}))
}

func newAppClient(t *testing.T, gw *linkKeyGateway, appName, linkKey string, approver cliauth.AppEnrollmentApprover) (*cliauth.AppPlatformEnrollmentClient, ztdfs.RuntimeFileService, *cliconfig.Config) {
	t.Helper()
	fileSvc, cfg := newRemoteRuntime(t, gw.url)
	client, err := cliauth.NewAppPlatformEnrollmentClient(appName, fileSvc, cfg, testutil.NewTestLogger(), cliauth.AppEnrollmentOptions{
		GatewayURL: gw.url, DeviceLinkKey: linkKey, Approver: approver,
	})
	require.NoError(t, err)
	return client, fileSvc, cfg
}

func TestDeviceLinkKey_AppEnrollmentPinsTheGatewayRoot(t *testing.T) {
	gw := startLinkKeyGateway(t)

	t.Run("enrolls with no local trust bundle, then the key is spent", func(t *testing.T) {
		linkKey := gw.mint(t)
		client, fileSvc, _ := newAppClient(t, gw, "dlk-app", linkKey, gw.approveApp)
		_, err := client.Enroll(t.Context(), io.Discard)
		require.NoError(t, err)
		require.True(t, client.HasValidIdentity())
		requireSecretNotPersisted(t, fileSvc.Resolve(""), linkKey)

		replay, _, _ := newAppClient(t, gw, "dlk-app-replay", linkKey, gw.approveApp)
		_, err = replay.Enroll(t.Context(), io.Discard)
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyConsumed)
	})

	t.Run("fails closed when the key pins another root", func(t *testing.T) {
		var foreignRoot [sha256.Size]byte
		_, err := rand.Read(foreignRoot[:])
		require.NoError(t, err)
		var secret [constants.DeviceLinkKeySecretBytes]byte
		_, err = rand.Read(secret[:])
		require.NoError(t, err)
		foreignKey := certs.FormatDeviceLinkKey(foreignRoot, secret)

		client, _, _ := newAppClient(t, gw, "dlk-app-foreign", foreignKey, gw.approveApp)
		_, err = client.Enroll(t.Context(), io.Discard)
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
	})

	t.Run("resumes through the persisted root fingerprint without the key", func(t *testing.T) {
		linkKey := gw.mint(t)
		first, fileSvc, cfg := newAppClient(t, gw, "dlk-app-resume", linkKey, func(context.Context, models.PlatformEnrollmentDecisionTarget) error {
			return constants.ErrServiceUnavailable
		})
		_, err := first.Enroll(t.Context(), io.Discard)
		require.ErrorIs(t, err, constants.ErrServiceUnavailable)
		requireSecretNotPersisted(t, fileSvc.Resolve(""), linkKey)

		resumed, err := cliauth.NewAppPlatformEnrollmentClient("dlk-app-resume", fileSvc, cfg, testutil.NewTestLogger(), cliauth.AppEnrollmentOptions{
			GatewayURL: gw.url, Approver: gw.approveApp,
		})
		require.NoError(t, err)
		_, err = resumed.Enroll(t.Context(), io.Discard)
		require.NoError(t, err)
		require.True(t, resumed.HasValidIdentity())
		requireSecretNotPersisted(t, fileSvc.Resolve(""), linkKey)
	})
}

func TestDeviceLinkKey_CLIRecoveryPinsTheGatewayRoot(t *testing.T) {
	gw := startLinkKeyGateway(t)
	linkKey := gw.mint(t)
	parsed, err := certs.ParseDeviceLinkKey(linkKey)
	require.NoError(t, err)

	_, cfg := newRemoteRuntime(t, gw.url)
	fingerprint := func() (string, error) { return "device-link-key-recovery-host", nil }
	client := cliauth.NewEnrollmentClientWithTrust(nil, cfg, linkKey, fingerprint)

	csrPEM, cliKey, err := cliauth.GenerateCSR("ztd-cli-recovered")
	require.NoError(t, err)
	requestID, token, _, _, err := client.CreateRecoveryRequest(t.Context(), csrPEM, gw.url)
	require.NoError(t, err)

	state, err := client.RecoveryStatus(t.Context(), token, gw.url)
	require.NoError(t, err)
	require.Equal(t, models.CLIRecoveryStatePending, state)

	approveBody, err := json.Marshal(models.CLIRecoveryApproveRequest{Token: token, Approve: true})
	require.NoError(t, err)
	ownerClient := fixtures.CreateCLIMTLSClient(t, gw.fixture, gw.owner)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, gw.url+constants.APIPaths.AuthCLIRecoveryApproveCLI, bytes.NewReader(approveBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := ownerClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equalf(t, http.StatusOK, resp.StatusCode, "approve-cli: %s", body)

	state, err = client.RecoveryStatus(t.Context(), token, gw.url)
	require.NoError(t, err)
	require.Equal(t, models.CLIRecoveryStateApproved, state)

	artifacts, err := client.CompleteRecovery(t.Context(), requestID, token, csrPEM, cliKey, "", gw.url)
	require.NoError(t, err)
	require.Equal(t, gw.owner.UserID, artifacts.UserID)
	require.NotEmpty(t, artifacts.CLICertPEM)
	bundleRoot, err := certs.RootCAFingerprintFromPEM([]byte(artifacts.TrustBundlePEM))
	require.NoError(t, err)
	require.Equal(t, parsed.RootCAFingerprint, bundleRoot, "issued trust bundle must be the root the key pinned")

	replayCSR, _, err := cliauth.GenerateCSR("ztd-cli-replay")
	require.NoError(t, err)
	_, _, _, _, err = client.CreateRecoveryRequest(t.Context(), replayCSR, gw.url)
	require.ErrorIs(t, err, constants.ErrDeviceLinkKeyConsumed)
}
