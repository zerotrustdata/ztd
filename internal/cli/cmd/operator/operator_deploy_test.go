// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatorcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// testWorkerFingerprints are the CSR fingerprints every mock worker records.
// A pending request the deploy approves must carry the same ones.
var testWorkerFingerprints = models.PlatformEnrollmentCSRFingerprints{Operator: "worker-operator-fp", AuditorKey: "worker-auditor-fp"}

// testTrustBundle is the Gateway CA path --approve requires. It is forwarded
// to the worker verbatim and never read by the deploying CLI.
const testTrustBundle = "/fleet/gateway-ca.pem"

type mockRemoteDeployClient struct {
	mu              sync.Mutex
	host            string
	port            int
	identityFile    string
	isWSL           bool
	wslError        error
	uploadErr       error
	preflightErr    error
	startErr        error
	launchIDs       map[string]string // working dir -> launch ID of the worker started there
	state           *models.OperatorDeploymentState
	recordPreflight bool
	remoteDir       string
	uploaded        []string
	requests        []models.DeployHostRequest
}

func (m *mockRemoteDeployClient) IsWSL() bool {
	return m.isWSL
}

func (m *mockRemoteDeployClient) Close() error {
	return nil
}

func (m *mockRemoteDeployClient) UploadBinary(ctx context.Context, sourceBinary, remoteDir string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.uploadErr != nil {
		return "", m.uploadErr
	}
	if m.isWSL && m.wslError != nil {
		return "", fmt.Errorf("%w: WSL bootstrap failed on %s: %w", constants.ErrWSLUnavailable, m.host, m.wslError)
	}
	m.remoteDir = remoteDir
	_ = os.MkdirAll(remoteDir, 0o755)
	m.uploaded = append(m.uploaded, remoteDir)
	return filepath.Join(remoteDir, ".deploy-bin"), nil
}

func (m *mockRemoteDeployClient) ExecuteAgent(ctx context.Context, req models.DeployHostRequest) (models.DeployHostResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.requests = append(m.requests, req)
	if m.isWSL && m.wslError != nil {
		return models.DeployHostResponse{}, fmt.Errorf("%w: %w", constants.ErrWSLUnavailable, m.wslError)
	}

	switch req.Action {
	case models.DeployHostActionPrepare:
		dirs := req.Dirs
		if len(dirs) == 0 && req.DestDir != "" {
			dirs = []string{req.DestDir}
		}
		for _, d := range dirs {
			_ = os.MkdirAll(d, 0o755)
		}
		return models.DeployHostResponse{Success: true, ResolvedDirs: dirs}, nil

	case models.DeployHostActionLink:
		if req.DestDir != "" {
			_ = os.MkdirAll(req.DestDir, 0o755)
			binName := req.Binary
			if binName == "" {
				binName = "ztd"
			}
			targetPath := filepath.Join(req.DestDir, binName)
			_ = os.WriteFile(targetPath, []byte("fake-operator-binary"), 0o755)
		}
		return models.DeployHostResponse{Success: true}, nil

	case models.DeployHostActionPreflight:
		if m.recordPreflight || m.preflightErr != nil {
			var lines []string
			lines = append(lines, "operator", "gateway-preflight")
			lines = append(lines, req.PreflightArgs...)
			preflightContent := strings.Join(lines, "\n") + "\n"
			if m.remoteDir != "" {
				_ = os.MkdirAll(m.remoteDir, 0o755)
				_ = os.WriteFile(filepath.Join(m.remoteDir, "preflight.txt"), []byte(preflightContent), 0o644)
			}
		}
		if m.preflightErr != nil {
			return models.DeployHostResponse{Success: false, Error: m.preflightErr.Error()}, m.preflightErr
		}
		return models.DeployHostResponse{Success: true}, nil

	case models.DeployHostActionStart:
		if m.startErr != nil {
			return models.DeployHostResponse{Success: false, Error: m.startErr.Error()}, m.startErr
		}
		for _, a := range req.Args {
			if strings.HasPrefix(a, "--deployment-id=") {
				if m.launchIDs == nil {
					m.launchIDs = make(map[string]string)
				}
				m.launchIDs[req.WorkingDir] = strings.TrimPrefix(a, "--deployment-id=")
			}
		}
		var lines []string
		lines = append(lines, "./ztd", "operator", "start")
		lines = append(lines, req.Args...)
		hasWorkingDir := false
		for _, a := range req.Args {
			if a == "--working-dir" || strings.HasPrefix(a, "--working-dir=") {
				hasWorkingDir = true
				break
			}
		}
		if !hasWorkingDir && req.WorkingDir != "" {
			lines = append(lines, "--working-dir", req.WorkingDir)
		}
		argsContent := strings.Join(lines, "\n") + "\n"
		if req.WorkingDir != "" {
			_ = os.MkdirAll(req.WorkingDir, 0o755)
			_ = os.WriteFile(filepath.Join(req.WorkingDir, "args.txt"), []byte(argsContent), 0o644)
		}
		return models.DeployHostResponse{Success: true, PID: 1234}, nil

	case models.DeployHostActionState:
		if m.state != nil {
			st := *m.state
			if st.LaunchID == "" {
				st.LaunchID = m.launchIDs[req.WorkingDir]
			}
			return models.DeployHostResponse{Success: true, State: &st}, nil
		}
		return models.DeployHostResponse{Success: true, State: &models.OperatorDeploymentState{
			Phase:             models.OperatorDeploymentPhasePendingApproval,
			RequestID:         "req-1",
			OperatorSessionID: "session-1",
			Fingerprints:      testWorkerFingerprints,
			LaunchID:          m.launchIDs[req.WorkingDir],
		}}, nil

	default:
		return models.DeployHostResponse{Success: true}, nil
	}
}

// deployTestRoot returns a --dest-dir for the mock remote host. SSH targets
// accept only POSIX paths, so on Windows the test runs from a temp working
// directory and passes the root relative to it.
func deployTestRoot(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return filepath.Join(testutil.TempDir(t), "fleet")
	}
	t.Chdir(testutil.TempDir(t))
	return "fleet"
}

func defaultTestRemoteFactory(t *testing.T, customMock ...*mockRemoteDeployClient) operatordeploy.RemoteDeployClientFactory {
	t.Helper()
	return func(ctx context.Context, host string, port int, identityFile string) (operatordeploy.RemoteDeployClient, error) {
		if len(customMock) > 0 && customMock[0] != nil {
			m := customMock[0]
			m.host = host
			m.port = port
			m.identityFile = identityFile
			return m, nil
		}
		return &mockRemoteDeployClient{
			host:         host,
			port:         port,
			identityFile: identityFile,
		}, nil
	}
}

// runOperatorDeploy runs deploy against a Gateway that announces every worker
// as staged and ready.
func runOperatorDeploy(t *testing.T, client authcmd.APIClient, args ...string) (string, error) {
	t.Helper()
	return runOperatorDeployWith(t, client, scriptedConnector(true, constants.OperatorStatusActive), args...)
}

func runOperatorDeployWith(t *testing.T, client authcmd.APIClient, connect deploymentEventsConnector, args ...string) (string, error) {
	t.Helper()
	return runOperatorDeployWithFactory(t, client, connect, defaultTestRemoteFactory(t), args...)
}

func runOperatorDeployWithFactory(t *testing.T, client authcmd.APIClient, connect deploymentEventsConnector, remoteFactory operatordeploy.RemoteDeployClientFactory, args ...string) (string, error) {
	t.Helper()
	return runOperatorDeployWithEnrollTimeout(t, client, connect, remoteFactory, constants.OperatorDeployEnrollTimeout, args...)
}

// deployLinkKeyShimClient answers POST /api/v1/auth/device-link-keys with
// unique one-time keys so existing deploy tests can assert directly on the
// underlying client's approval GetCalls/PostCalls without scripting link keys.
type deployLinkKeyShimClient struct {
	authcmd.APIClient
	mu     sync.Mutex
	minted []string
}

func wrapDeployTestClient(client authcmd.APIClient) *deployLinkKeyShimClient {
	if shim, ok := client.(*deployLinkKeyShimClient); ok {
		return shim
	}
	return &deployLinkKeyShimClient{APIClient: client}
}

func (s *deployLinkKeyShimClient) Post(path string, body interface{}) ([]byte, error) {
	if path == constants.APIPaths.AuthDeviceLinkKeys {
		req, _ := body.(models.DeviceLinkKeyCreateRequest)
		count := req.Count
		if count <= 0 {
			count = 1
		}
		s.mu.Lock()
		keys := make([]models.DeviceLinkKeyIssued, 0, count)
		exp := time.Now().Add(constants.DeviceLinkKeyDefaultTTL).UTC()
		for range count {
			n := len(s.minted) + 1
			key := fmt.Sprintf("ztd_dlk_mock_%04d", n)
			s.minted = append(s.minted, key)
			keys = append(keys, models.DeviceLinkKeyIssued{
				KeyID:     fmt.Sprintf("keyid%011d", n),
				LinkKey:   key,
				ExpiresAt: exp,
			})
		}
		s.mu.Unlock()
		return json.Marshal(models.DeviceLinkKeyCreateResponse{
			Key:        keys[0].LinkKey,
			KeyID:      keys[0].KeyID,
			ExpiresAt:  exp,
			TTLSeconds: int(constants.DeviceLinkKeyDefaultTTL / time.Second),
			Keys:       keys,
		})
	}
	return s.APIClient.Post(path, body)
}

func runOperatorDeployWithEnrollTimeout(t *testing.T, client authcmd.APIClient, connect deploymentEventsConnector, remoteFactory operatordeploy.RemoteDeployClientFactory, enrollTimeout time.Duration, args ...string) (string, error) {
	t.Helper()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	saveTestCredentials(t, fileSvc, cfg, "user-001")
	wrapped := wrapDeployTestClient(client)

	cmd := operatorDeployCmdWithConfig(
		func(string) (*config.Config, error) { return cfg, nil },
		func(fs.RuntimeFileService, *config.Config) (authcmd.APIClient, error) { return wrapped, nil },
		cmdtest.FileSvcFactoryFor(fileSvc),
		connect,
		enrollTimeout,
		remoteFactory,
	)
	cmd.Flags().StringP("endpoint", "e", "", "")
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(append([]string{"--parallel", "1"}, args...))

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

func TestOperatorDeployDirs(t *testing.T) {
	tests := []struct {
		name      string
		remoteDir string
		count     int
		want      []string
	}{
		{"one operator uses the remote directory itself", "~/ztd", 1, []string{"~/ztd"}},
		{"several operators get numbered subdirectories", "/opt/fleet", 3, []string{"/opt/fleet/op-00001", "/opt/fleet/op-00002", "/opt/fleet/op-00003"}},
		{"trailing slash does not double up", "/opt/fleet/", 2, []string{"/opt/fleet/op-00001", "/opt/fleet/op-00002"}},
		{"home directory", "~", 2, []string{"~/op-00001", "~/op-00002"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, operatordeploy.OperatorDeployDirs(tt.remoteDir, tt.count))
		})
	}
}

func TestOperatorDeployRejectsInvalidFlagCombinations(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"approve requires background", []string{"--hosts", "h", "--approve"}},
		{"count must be positive", []string{"--hosts", "h", "--count", "0"}},
		{"background requires endpoint", []string{"--hosts", "h", "--background"}},
		{"hosts are required", []string{"--count", "2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, tt.args...)
			require.Error(t, err)
			assert.ErrorIs(t, err, constants.ErrMissingRequiredField)
		})
	}
}

func TestOperatorDeployInstallsBinaryWithoutStartingIt(t *testing.T) {
	remoteDir := deployTestRoot(t)

	out, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, "--hosts", "localhost", "--remote-dir", remoteDir)
	require.NoError(t, err, out)

	// localhost deploys locally, which installs ztd.exe on Windows.
	binary := "ztd"
	if runtime.GOOS == "windows" {
		binary = "ztd.exe"
	}
	info, err := os.Stat(filepath.Join(remoteDir, binary))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.NotZero(t, info.Mode()&0o111, "installed binary must be executable")
	}
	assert.NoFileExists(t, filepath.Join(remoteDir, "ztd.new"), "staging file must be renamed into place")
	assert.NoFileExists(t, filepath.Join(remoteDir, constants.DeployStartLogFilename))
}

func TestOperatorDeployStagesFleetBeforeOneApprovalAndReportsSessions(t *testing.T) {
	remoteDir := deployTestRoot(t)
	dirs := operatordeploy.OperatorDeployDirs(remoteDir, 2)

	pending := models.PlatformEnrollmentPendingResponse{}
	response := models.PlatformEnrollmentBatchDecisionResponse{ReceiptID: "batch-receipt"}
	for i := range dirs {
		id := fmt.Sprintf("req-%d", i+1)
		pending.Requests = append(pending.Requests, models.PlatformEnrollmentPendingRequest{RequestID: id, Fingerprints: testWorkerFingerprints})
		response.Requests = append(response.Requests, models.PlatformEnrollmentDecisionResponse{RequestID: id, State: models.PlatformEnrollmentStateApproved})
	}
	listBody, err := json.Marshal(pending)
	require.NoError(t, err)
	decisionBody, err := json.Marshal(response)
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{GetResp: listBody, PostResp: decisionBody}

	out, err := runOperatorDeploy(t, client, "--hosts", "host", "--dest-dir", remoteDir,
		"--count", "2", "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle, "--log", "error")
	require.NoError(t, err, out)

	assert.Equal(t, []string{constants.APIPaths.AuthPlatformEnrollmentPending}, client.GetCalls)
	require.Len(t, client.PostCalls, 1)
	require.Equal(t, constants.APIPaths.AuthPlatformEnrollmentBatchDecision, client.PostCalls[0].Path)
	decision := client.PostCalls[0].Body.(models.PlatformEnrollmentBatchDecisionRequest)
	require.Len(t, decision.Requests, len(dirs))
	for i := range dirs {
		assert.Equal(t, fmt.Sprintf("req-%d", i+1), decision.Requests[i].RequestID)
		assert.Contains(t, out, fmt.Sprintf("session %s", fmt.Sprintf("session-%d", i+1)))
	}
}

func TestOperatorDeployFailsClosedWhenAWorkerIsReadyWithoutARequest(t *testing.T) {
	remoteDir := deployTestRoot(t)

	client := &cmdtest.MockAPIClient{}

	start := time.Now()
	out, err := runOperatorDeployWith(t, client, scriptedConnector(false, constants.OperatorStatusActive),
		"--hosts", "host", "--dest-dir", remoteDir, "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed, out)

	assert.Less(t, time.Since(start), constants.OperatorDeployEnrollTimeout, "must not wait out the enrollment timeout")
	assert.Contains(t, err.Error()+out, "without an enrollment request")
	assert.Empty(t, client.PostCalls, "nothing is approved without a request")
}

func TestOperatorDeployFailsWhenAWorkerIsNeverAnnouncedAndNamesItsOwnFailure(t *testing.T) {
	remoteDir := deployTestRoot(t)
	client := &cmdtest.MockAPIClient{}

	mock := &mockRemoteDeployClient{
		state: &models.OperatorDeploymentState{
			Phase: models.OperatorDeploymentPhaseFailed,
			Error: "HTTP 429",
		},
	}

	out, err := runOperatorDeployWithEnrollTimeout(t, client, scriptedConnector(false, ""),
		defaultTestRemoteFactory(t, mock), 200*time.Millisecond,
		"--hosts", "host", "--dest-dir", remoteDir, "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle)
	require.Error(t, err, out)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
	assert.Contains(t, err.Error()+out, "HTTP 429", "the worker's own failure is surfaced")
	assert.Empty(t, client.PostCalls, "nothing is approved without a request ID")
}

func TestOperatorDeployDoesNotCallASubscriptionOnAStoppedOperatorReady(t *testing.T) {
	remoteDir := deployTestRoot(t)
	listBody, err := json.Marshal(models.PlatformEnrollmentPendingResponse{
		Requests: []models.PlatformEnrollmentPendingRequest{{RequestID: "req-1", Fingerprints: testWorkerFingerprints}},
	})
	require.NoError(t, err)
	decisionBody, err := json.Marshal(models.PlatformEnrollmentBatchDecisionResponse{
		ReceiptID: "batch-receipt",
		Requests:  []models.PlatformEnrollmentDecisionResponse{{RequestID: "req-1", State: models.PlatformEnrollmentStateApproved}},
	})
	require.NoError(t, err)

	out, err := runOperatorDeployWith(t, &cmdtest.MockAPIClient{GetResp: listBody, PostResp: decisionBody},
		scriptedConnector(true, constants.OperatorStatusStopped),
		"--hosts", "host", "--dest-dir", remoteDir, "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed, out)
	assert.Contains(t, err.Error(), "stopped")
}

// The launch ID is not a secret: another process that announces it first must
// not have its request approved in place of the worker's.
func TestOperatorDeployRefusesARequestThatDoesNotCarryTheWorkersKeys(t *testing.T) {
	remoteDir := deployTestRoot(t)
	listBody, err := json.Marshal(models.PlatformEnrollmentPendingResponse{
		Requests: []models.PlatformEnrollmentPendingRequest{{RequestID: "req-1", Fingerprints: models.PlatformEnrollmentCSRFingerprints{Operator: "intruder-operator-fp", AuditorKey: "intruder-auditor-fp"}}},
	})
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{GetResp: listBody}

	out, err := runOperatorDeploy(t, client, "--hosts", "host", "--dest-dir", remoteDir,
		"--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed, out)
	assert.Contains(t, err.Error(), "req-1")
	assert.Empty(t, client.PostCalls, "no decision may be posted for a request the worker did not create")
}

func TestOperatorDeployRefusesApprovalWhenTheWorkerRecordedNoKeys(t *testing.T) {
	remoteDir := deployTestRoot(t)
	listBody, err := json.Marshal(models.PlatformEnrollmentPendingResponse{
		Requests: []models.PlatformEnrollmentPendingRequest{{RequestID: "req-1", Fingerprints: testWorkerFingerprints}},
	})
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{GetResp: listBody}
	mock := &mockRemoteDeployClient{state: &models.OperatorDeploymentState{
		Phase:     models.OperatorDeploymentPhasePendingApproval,
		RequestID: "req-1",
	}}

	out, err := runOperatorDeployWithFactory(t, client, scriptedConnector(true, constants.OperatorStatusActive),
		defaultTestRemoteFactory(t, mock),
		"--hosts", "host", "--dest-dir", remoteDir, "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve", "--trust-bundle", testTrustBundle)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed, out)
	assert.Empty(t, client.PostCalls, "approval is bound to the keys the worker recorded")
}

func TestOperatorDeployLocalBatchSharesBinaryAndPreservesEarlierBatch(t *testing.T) {
	root := deployTestRoot(t)
	client := &cmdtest.MockAPIClient{}
	out, err := runOperatorDeploy(t, client, "--local", "--dest-dir", root, "--count", "10", "--parallel", "4")
	require.NoError(t, err, out)
	binaryName := "ztd"
	if runtime.GOOS == "windows" {
		binaryName = "ztd.exe"
	}
	first, err := os.Stat(filepath.Join(root, "op-00001", binaryName))
	require.NoError(t, err)
	for _, dir := range operatordeploy.OperatorDeployDirs(root, 10) {
		info, err := os.Stat(filepath.Join(dir, binaryName))
		require.NoError(t, err)
		assert.True(t, os.SameFile(first, info), "binaries must share one inode")
	}
	out, err = runOperatorDeploy(t, client, "--local", "--dest-dir", root, "--count", "2", "--start-index", "11", "--parallel", "2")
	require.NoError(t, err, out)
	unchanged, err := os.Stat(filepath.Join(root, "op-00001", binaryName))
	require.NoError(t, err)
	assert.True(t, os.SameFile(first, unchanged), "appending a batch must preserve existing deployments")
	require.FileExists(t, filepath.Join(root, "op-00012", binaryName))
	// Explicit start-index with count=1 must still use a numbered directory.
	out, err = runOperatorDeploy(t, client, "--local", "--dest-dir", root, "--start-index", "5000")
	require.NoError(t, err, out)
	require.FileExists(t, filepath.Join(root, "op-05000", binaryName))
	dirs := operatordeploy.OperatorDeployDirs(root, 5000)
	require.Len(t, dirs, 5000)
	assert.Equal(t, filepath.ToSlash(filepath.Join(root, "op-05000")), filepath.ToSlash(dirs[4999]))
}

func TestOperatorDeployLocalDefaultsToProjectOperatorsDir(t *testing.T) {
	out, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, "--local")
	require.NoError(t, err, out)
	assert.Contains(t, filepath.ToSlash(out), "/"+constants.RuntimeDirname+"/"+constants.OperatorsDirname+"/op-00001",
		"--local without --dest-dir stages under the project runtime tree")
	assert.NotContains(t, out, "~")
}

func TestOperatorDeployRejectsUnsafeBatchesAndRoles(t *testing.T) {
	for _, flags := range [][]string{
		{"--count", "5001"}, {"--count", "2", "--start-index", "5000"},
		{"--start-index", "0"}, {"--parallel", "0"}, {"--parallel", strconv.Itoa(constants.PlatformEnrollmentMaxLiveOperatorRequests + 1)},
		{"--capabilities", "unknown"},

		{"--local"}, {"--hosts", "a,,b"}, {"--hosts", "a,a"}, {"--hosts", "-oProxyCommand=bad"},
	} {
		_, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, append([]string{"--hosts", "host"}, flags...)...)
		require.Error(t, err, flags)
	}
}

func TestOperatorDeployRoleFlagsReachWorkerWithoutShellExpansion(t *testing.T) {
	root := deployTestRoot(t)
	payload := "http://provider:11434/path?q='$(touch INJECTED)'"
	client := &cmdtest.MockAPIClient{}
	out, err := runOperatorDeploy(t, client, "--hosts", "host", "--dest-dir", root,
		"--capabilities", "inference", "--inference-ollama-endpoint", payload, "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50")
	require.NoError(t, err, out)
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(root, "args.txt"))
		return err == nil && bytes.Contains(data, []byte("--working-dir"))
	}, time.Second, 10*time.Millisecond)
	data, err := os.ReadFile(filepath.Join(root, "args.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "--capabilities=inference\n")
	assert.Contains(t, string(data), "--inference-ollama-endpoint="+payload+"\n")
	assert.NotContains(t, string(data), "--provenance-operator-id")
	assert.NoFileExists(t, filepath.Join(root, "INJECTED"))
}

func TestOperatorDeployRoleIdentities(t *testing.T) {
	args := []string{"--capabilities=provenance", "--model-storage-root={dir}/models"}
	argsFor := func(args []string, dir string) []string {
		t.Helper()
		expanded, err := operatordeploy.OperatorDeployArgsForDir(args, "host", dir)
		require.NoError(t, err)
		return expanded
	}
	first := argsFor(args, "/fleet/op-00001")
	again := argsFor(args, "/fleet/op-00001")
	other := argsFor(args, "/fleet/op-00002")
	assert.Equal(t, first, again)
	assert.NotEqual(t, first[len(first)-1], other[len(other)-1])
	assert.Contains(t, first, "--model-storage-root=/fleet/op-00001/models")
	explicit := argsFor(append(args, "--provenance-operator-id={host}-{name}"), "/fleet/op-00001")
	assert.Contains(t, explicit, "--provenance-operator-id=host-op-00001")
	assert.Len(t, explicit, 3)
}

func TestOperatorDeploySeparatesOwnerAndWorkerEndpoints(t *testing.T) {
	root := deployTestRoot(t)
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	saveTestCredentials(t, fileSvc, cfg, "user-001")
	var ownerURL string
	cmd := operatorDeployCmdWithConfig(
		func(string) (*config.Config, error) { return cfg, nil },
		func(_ fs.RuntimeFileService, got *config.Config) (authcmd.APIClient, error) {
			ownerURL = got.OperatorPublicURL()
			return wrapDeployTestClient(&cmdtest.MockAPIClient{}), nil
		},
		cmdtest.FileSvcFactoryFor(fileSvc),
		scriptedConnector(true, constants.OperatorStatusActive),
		constants.OperatorDeployEnrollTimeout,
		defaultTestRemoteFactory(t),
	)
	cmd.Flags().StringP("endpoint", "e", "", "")
	cmd.SetArgs([]string{"--hosts", "host", "--dest-dir", root, "--background", "--approve", "--trust-bundle", testTrustBundle, "--endpoint", "localhost", "--operator-endpoint", "192.168.1.2"})
	// The mock API has no pending list, so approval fails after proving both
	// independently resolved addresses.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_ = cmd.ExecuteContext(ctx)
	var data []byte
	require.Eventually(t, func() bool {
		var err error
		data, err = os.ReadFile(filepath.Join(root, "args.txt"))
		return err == nil && len(data) > 0
	}, 5*time.Second, 20*time.Millisecond)
	assert.Contains(t, string(data), "--endpoint\n192.168.1.2\n")
	assert.NotContains(t, string(data), "--endpoint\nlocalhost\n")
	assert.Contains(t, ownerURL, "localhost")
}

func TestOperatorDeployForwardsGatewayPortsToTheWorker(t *testing.T) {
	root := deployTestRoot(t)
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	saveTestCredentials(t, fileSvc, cfg, "user-001")
	shim := wrapDeployTestClient(&cmdtest.MockAPIClient{})
	cmd := operatorDeployCmdWithConfig(
		func(string) (*config.Config, error) { return cfg, nil },
		func(fs.RuntimeFileService, *config.Config) (authcmd.APIClient, error) {
			return shim, nil
		},
		cmdtest.FileSvcFactoryFor(fileSvc),
		scriptedConnector(true, constants.OperatorStatusActive),
		constants.OperatorDeployEnrollTimeout,
		defaultTestRemoteFactory(t),
	)
	cmd.Flags().StringP("endpoint", "e", "", "")
	cmd.SetArgs([]string{"--hosts", "host", "--dest-dir", root, "--background", "--endpoint", "gateway", "--operator-endpoint", "192.168.1.50", "--gateway-https-port", "9443"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_ = cmd.ExecuteContext(ctx)
	var data []byte
	require.Eventually(t, func() bool {
		var err error
		data, err = os.ReadFile(filepath.Join(root, "args.txt"))
		return err == nil && len(data) > 0
	}, 5*time.Second, 20*time.Millisecond)
	assert.Contains(t, string(data), "--gateway-https-port=9443\n")
	assert.Contains(t, string(data), "--link-key=ztd_dlk_mock_0001\n")
}

func TestOperatorDeployBackgroundMintsUniqueDeviceLinkKeyPerWorkerWithoutTrustBundle(t *testing.T) {
	remoteDir := deployTestRoot(t)
	dirs := operatordeploy.OperatorDeployDirs(remoteDir, 2)

	pending := models.PlatformEnrollmentPendingResponse{}
	response := models.PlatformEnrollmentBatchDecisionResponse{ReceiptID: "batch-receipt"}
	for i := range dirs {
		id := fmt.Sprintf("req-%d", i+1)
		pending.Requests = append(pending.Requests, models.PlatformEnrollmentPendingRequest{RequestID: id, Fingerprints: testWorkerFingerprints})
		response.Requests = append(response.Requests, models.PlatformEnrollmentDecisionResponse{RequestID: id, State: models.PlatformEnrollmentStateApproved})
	}
	listBody, err := json.Marshal(pending)
	require.NoError(t, err)
	decisionBody, err := json.Marshal(response)
	require.NoError(t, err)
	rawClient := &cmdtest.MockAPIClient{GetResp: listBody, PostResp: decisionBody}
	shim := wrapDeployTestClient(rawClient)

	out, err := runOperatorDeploy(t, shim, "--hosts", "host", "--dest-dir", remoteDir,
		"--count", "2", "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50", "--approve")
	require.NoError(t, err, out)
	require.Equal(t, []string{"ztd_dlk_mock_0001", "ztd_dlk_mock_0002"}, shim.minted)
	for i, dir := range dirs {
		data, readErr := os.ReadFile(filepath.Join(dir, "args.txt"))
		require.NoError(t, readErr)
		assert.Contains(t, string(data), "--link-key="+shim.minted[i]+"\n")
		assert.NotContains(t, string(data), "--trust-bundle")
	}
}

func TestOperatorDeployApprovalClientDialsTheWorkerGatewayPorts(t *testing.T) {
	t.Cleanup(func() { config.SetEndpointOverride("") })
	cfg := &config.Config{}
	tests := []struct {
		name      string
		args      []string
		wantHTTPS string
	}{
		{"defaults untouched", []string{"--endpoint", "localhost"}, "https://localhost:8443"},
		{"endpoint host with https port", []string{"--endpoint", "localhost", "--gateway-https-port", "18443"}, "https://localhost:18443"},
		{"endpoint port replaced", []string{"--endpoint", "gw.example:9080", "--gateway-https-port", "9443"}, "https://gw.example:9443"},
		{"no owner endpoint", []string{"--gateway-https-port", "9443"}, "https://localhost:9443"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.SetEndpointOverride("")
			cmd := operatorDeployCmdWithConfig(nil, nil, nil, nil, constants.OperatorDeployEnrollTimeout)
			cmd.Flags().StringP("endpoint", "e", "", "")
			require.NoError(t, cmd.ParseFlags(tt.args))
			if endpoint, _ := cmd.Flags().GetString("endpoint"); endpoint != "" {
				config.SetEndpointOverride(endpoint) // as the root PersistentPreRunE does without -p
			}
			useDeployGatewayPorts(cmd)
			assert.Equal(t, tt.wantHTTPS, cfg.OperatorPublicURL())
		})
	}
}

func TestOperatorDeployStopsBeforeStartingWorkersWhenTheGatewayIsUnreachable(t *testing.T) {
	root := deployTestRoot(t)
	mock := &mockRemoteDeployClient{
		preflightErr:    errors.New("connection refused"),
		recordPreflight: true,
	}
	out, err := runOperatorDeployWithFactory(t, &cmdtest.MockAPIClient{},
		scriptedConnector(true, constants.OperatorStatusActive),
		defaultTestRemoteFactory(t, mock),
		"--hosts", "host", "--dest-dir", root,
		"--background", "--endpoint", "192.168.1.2", "--operator-endpoint", "192.168.1.2", "--gateway-https-port", "9443")
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed, out)
	assert.Contains(t, err.Error(), "--listen-host 0.0.0.0")
	data, readErr := os.ReadFile(filepath.Join(root, "preflight.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "operator\ngateway-preflight\n192.168.1.2\n--gateway-https-port=9443\n", string(data))
	assert.NoFileExists(t, filepath.Join(root, constants.DeployStartLogFilename), "no worker may start")
}

func TestOperatorDeployRejectsGatewayPortsOutOfRange(t *testing.T) {
	for _, port := range []string{"-1", "65536"} {
		_, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, "--hosts", "host", "--background", "--endpoint", "gateway", "--operator-endpoint", "192.168.1.50", "--gateway-https-port", port)
		require.ErrorIs(t, err, constants.ErrOperatorGatewayPortInvalid, "--gateway-https-port "+port)
	}
}

func TestOperatorDeployRejectsInvalidWorkerEndpoints(t *testing.T) {
	for _, endpoint := range []string{"http://gateway", "gateway:8080", "", "gateway name"} {
		args := []string{"--hosts", "host", "--background", "--operator-endpoint", endpoint}
		_, err := runOperatorDeploy(t, &cmdtest.MockAPIClient{}, args...)
		require.Error(t, err, endpoint)
	}
}

func TestOperatorDeployParallelEnrollmentApprovesOnlyOwnRequests(t *testing.T) {
	root := deployTestRoot(t)
	const workers = 12
	expected := make(map[string]bool, workers)
	pending := models.PlatformEnrollmentPendingResponse{Requests: []models.PlatformEnrollmentPendingRequest{{RequestID: "unrelated"}}}
	for i := 1; i <= workers; i++ {
		id := fmt.Sprintf("req-%d", i)
		expected[id] = true
		pending.Requests = append(pending.Requests, models.PlatformEnrollmentPendingRequest{RequestID: id, Fingerprints: testWorkerFingerprints})
	}
	body, err := json.Marshal(pending)
	require.NoError(t, err)
	// Parallel staging finishes in any order, and the cohort is approved in
	// staging order, so the decision is echoed rather than scripted.
	client := &cmdtest.MockAPIClient{GetResp: body}

	out, err := runOperatorDeploy(t, echoingGateway{client}, "--hosts", "host", "--dest-dir", root,
		"--count", "12", "--parallel", "4", "--background", "--approve", "--trust-bundle", testTrustBundle, "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50")
	require.NoError(t, err, out)
	assert.Equal(t, []string{constants.APIPaths.AuthPlatformEnrollmentPending}, client.GetCalls)
	require.Len(t, client.PostCalls, 1)
	for _, decision := range client.PostCalls[0].Body.(models.PlatformEnrollmentBatchDecisionRequest).Requests {
		require.True(t, expected[decision.RequestID], "only this cohort may be approved")
		delete(expected, decision.RequestID)
	}
	assert.Empty(t, expected)
	for i := 1; i <= workers; i++ {
		assert.Contains(t, out, fmt.Sprintf("session-%d", i))
	}
}

// windowedGateway answers the pending snapshot and each batch decision like
// the Gateway, then announces readiness for every approved worker on its own
// goroutine, as the event stream would. It records how many approved workers
// had not yet been announced when each decision arrived.
type windowedGateway struct {
	*cmdtest.MockAPIClient
	pending  []byte
	watches  map[string]*operatordeploy.DeploymentWatch
	mu       sync.Mutex
	inFlight int
	peak     int
	waves    [][]string
}

func (g *windowedGateway) Get(string) ([]byte, error) { return g.pending, nil }

func (g *windowedGateway) Post(_ string, body interface{}) ([]byte, error) {
	req := body.(models.PlatformEnrollmentBatchDecisionRequest)
	wave := make([]string, 0, len(req.Requests))
	for _, target := range req.Requests {
		wave = append(wave, target.RequestID)
	}
	g.mu.Lock()
	g.waves = append(g.waves, wave)
	g.inFlight += len(wave)
	g.peak = max(g.peak, g.inFlight)
	g.mu.Unlock()
	for _, id := range wave {
		go func() {
			g.mu.Lock()
			g.inFlight--
			g.mu.Unlock()
			g.watches[id].SetReadiness("session-"+id, constants.OperatorStatusActive)
		}()
	}
	return approvedDecision(req)
}

// echoingGateway records each decision on the embedded mock and approves
// exactly the requests it names, in the order it names them, as the Gateway does.
type echoingGateway struct{ *cmdtest.MockAPIClient }

func (g echoingGateway) Post(path string, body interface{}) ([]byte, error) {
	if _, err := g.MockAPIClient.Post(path, body); err != nil {
		return nil, err
	}
	return approvedDecision(body.(models.PlatformEnrollmentBatchDecisionRequest))
}

func approvedDecision(req models.PlatformEnrollmentBatchDecisionRequest) ([]byte, error) {
	resp := models.PlatformEnrollmentBatchDecisionResponse{ReceiptID: "batch-receipt"}
	for _, target := range req.Requests {
		resp.Requests = append(resp.Requests, models.PlatformEnrollmentDecisionResponse{RequestID: target.RequestID, State: models.PlatformEnrollmentStateApproved})
	}
	return json.Marshal(resp)
}

func TestEnrollDeployedOperatorsApprovesThroughAReadinessDrivenWindow(t *testing.T) {
	const workers, window = 10, 4
	events := operatordeploy.NewDeploymentEvents()
	gateway := &windowedGateway{MockAPIClient: &cmdtest.MockAPIClient{}, watches: make(map[string]*operatordeploy.DeploymentWatch)}
	var pending models.PlatformEnrollmentPendingResponse
	var ops []operatordeploy.DeployedOperator
	var staged []string
	for i := 1; i <= workers; i++ {
		id := fmt.Sprintf("req-%d", i)
		watch := events.Watch(id)
		gateway.watches[id] = watch
		staged = append(staged, id)
		pending.Requests = append(pending.Requests, models.PlatformEnrollmentPendingRequest{RequestID: id, Fingerprints: testWorkerFingerprints})
		ops = append(ops, operatordeploy.DeployedOperator{Target: operatordeploy.HostTransport{Local: true}, Dir: id, RequestID: id, Fingerprints: testWorkerFingerprints, Watch: watch})
	}
	var err error
	gateway.pending, err = json.Marshal(pending)
	require.NoError(t, err)

	require.NoError(t, enrollDeployedOperators(context.Background(), gateway, ops, window, io.Discard))

	require.LessOrEqual(t, gateway.peak, window, "never more approved workers awaiting readiness than the window")
	require.Greater(t, len(gateway.waves), 1, "the cohort is not approved in one burst")
	require.Len(t, gateway.waves[0], window)
	for _, wave := range gateway.waves[1 : len(gateway.waves)-1] {
		require.GreaterOrEqual(t, len(wave), window/2, "a refill short of the queue's end waits for half the window")
	}
	var approved []string
	for _, wave := range gateway.waves {
		approved = append(approved, wave...)
	}
	require.Equal(t, staged, approved, "every staged request is approved once, in staging order")
	for _, op := range ops {
		require.Equal(t, "session-"+op.Dir, op.SessionID)
	}
}

// l3SuspendingGateway answers every batch decision with an L3 suspension, as a
// notary-posture Gateway does, and approves nothing on its own.
type l3SuspendingGateway struct {
	*cmdtest.MockAPIClient
	pending []byte
	posts   int
}

func (g *l3SuspendingGateway) Get(string) ([]byte, error) { return g.pending, nil }

func (g *l3SuspendingGateway) Post(string, interface{}) ([]byte, error) {
	g.posts++
	return json.Marshal(models.PlatformEnrollmentL3SuspensionResponse{
		Status:      models.PlatformEnrollmentStatusL3Required,
		Posture:     constants.PostureNotary,
		TxHash:      "tx-l3",
		ApprovalURL: "https://gateway.test/approve/tx-l3",
		ExpiresAt:   time.Now().Add(time.Hour).UTC(),
		Message:     "human approval required",
	})
}

func TestEnrollDeployedOperatorsSurfacesL3SuspensionWithoutCountingItApproved(t *testing.T) {
	events := operatordeploy.NewDeploymentEvents()
	var pending models.PlatformEnrollmentPendingResponse
	var ops []operatordeploy.DeployedOperator
	for _, id := range []string{"req-1", "req-2"} {
		pending.Requests = append(pending.Requests, models.PlatformEnrollmentPendingRequest{RequestID: id, Fingerprints: testWorkerFingerprints})
		ops = append(ops, operatordeploy.DeployedOperator{Target: operatordeploy.HostTransport{Local: true}, Dir: testutil.TempDir(t), RequestID: id, Fingerprints: testWorkerFingerprints, Watch: events.Watch(id)})
	}
	body, err := json.Marshal(pending)
	require.NoError(t, err)
	gateway := &l3SuspendingGateway{MockAPIClient: &cmdtest.MockAPIClient{}, pending: body}

	// No human approves and no worker comes online, so the wait must fail at the
	// deadline rather than report readiness for a wave that was never approved.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	err = enrollDeployedOperators(ctx, gateway, ops, 1, &out)
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
	require.Equal(t, 1, gateway.posts, "no further wave is submitted while the first awaits L3 approval")
	require.Contains(t, out.String(), "https://gateway.test/approve/tx-l3", "the approval URL reaches the operator")
	require.Contains(t, out.String(), "tx-l3")
	for _, op := range ops {
		require.Empty(t, op.SessionID, "a suspended worker is not reported as online")
	}
}

func TestOperatorDeploy_HasNoMasterKeyFileFlag(t *testing.T) {
	cmd := operatorDeployCmd()
	assert.Nil(t, cmd.Flags().Lookup("master-key-file"), "deployed Operators seal under the target's OS keyring or ssh-agent")
	args, err := operatorDeployStartArgs(cmd)
	require.NoError(t, err)
	for _, arg := range args {
		assert.NotContains(t, arg, "master-key-file")
	}
}

// Resolution of --inference-llamacpp-server-bin happens on the target host,
// so deploy forwards the raw value, relative paths included.
func TestOperatorDeploy_ForwardsManagedLlamaCppFlagsVerbatim(t *testing.T) {
	cmd := operatorDeployCmd()
	require.NoError(t, cmd.ParseFlags([]string{
		"--inference-llamacpp-managed",
		"--inference-llamacpp-server-bin", "bin/llama-server",
		"--inference-llamacpp-port", "18080",
		"--inference-llamacpp-ctx-size", "65536",
		"--inference-llamacpp-gpu-layers", "all",
		"--inference-llamacpp-parallel", "1",
		"--inference-llamacpp-device", "CUDA0",
	}))
	args, err := operatorDeployStartArgs(cmd)
	require.NoError(t, err)
	assert.Contains(t, args, "--inference-llamacpp-managed=true")
	assert.Contains(t, args, "--inference-llamacpp-server-bin=bin/llama-server")
	assert.Contains(t, args, "--inference-llamacpp-port=18080")
	assert.Contains(t, args, "--inference-llamacpp-ctx-size=65536")
	assert.Contains(t, args, "--inference-llamacpp-gpu-layers=all")
	assert.Contains(t, args, "--inference-llamacpp-parallel=1")
	assert.Contains(t, args, "--inference-llamacpp-device=CUDA0")
}

func TestOperatorDeploy_ForwardsDecisionModelSliceWithoutBrackets(t *testing.T) {
	cmd := operatorDeployCmd()
	require.NoError(t, cmd.ParseFlags([]string{
		"--decision-only",
		"--decision-model", "tev1-4b,tev1-0.8b",
	}))
	args, err := operatorDeployStartArgs(cmd)
	require.NoError(t, err)
	assert.Contains(t, args, "--decision-only=true")
	assert.Contains(t, args, "--decision-model=tev1-4b")
	assert.Contains(t, args, "--decision-model=tev1-0.8b")
	for _, arg := range args {
		assert.NotContains(t, arg, "[", "pflag SliceValue.String() brackets must not be forwarded literally")
	}
}

func TestIsWindowsPath_WSLDetection(t *testing.T) {
	windowsPaths := []string{
		`C:\Users\admin`,
		`c:\fleet`,
		`C:/Users/admin`,
		`/C:/fleet`,
		`/c:/Users/admin/app`,
		`D:\data`,
		`\\wsl$\Ubuntu\home`,
		`path\with\backslashes`,
	}
	for _, p := range windowsPaths {
		assert.True(t, operatordeploy.IsWindowsPath(p), "expected %q to be recognized as Windows path", p)
	}

	posixPaths := []string{
		"/home/user",
		"/var/log",
		"/tmp/fleet",
		"relative/posix/path",
		"",
		" ",
	}
	for _, p := range posixPaths {
		assert.False(t, operatordeploy.IsWindowsPath(p), "expected %q NOT to be recognized as Windows path", p)
	}

	assert.Equal(t, "C:/fleet", operatordeploy.ToWindowsFilePath("/C:/fleet"))
	assert.Equal(t, "c:/Users/admin/app", operatordeploy.ToWindowsFilePath("/c:/Users/admin/app"))
	assert.Equal(t, "C:\\Users", operatordeploy.ToWindowsFilePath("C:\\Users"))
	assert.Equal(t, "/home/user", operatordeploy.ToWindowsFilePath("/home/user"))
}

func TestValidateOperatorDeployFlags_TargetResolution(t *testing.T) {
	t.Run("local only with dest-dir", func(t *testing.T) {
		cmd := operatorDeployCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--dest-dir", "/tmp/fleet"}))
		hosts, workerEndpoint, err := validateOperatorDeployFlags(cmd, true, "", "/tmp/fleet", 1, 1, 1, false, "", false)
		require.NoError(t, err)
		assert.Equal(t, "local", hosts)
		assert.Empty(t, workerEndpoint)
	})

	t.Run("local with hosts without dest-dir fails", func(t *testing.T) {
		cmd := operatorDeployCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--hosts", "remote1"}))
		_, _, err := validateOperatorDeployFlags(cmd, true, "remote1", "~", 1, 1, 1, false, "", false)
		require.Error(t, err)
		assert.ErrorIs(t, err, constants.ErrMissingRequiredField)
	})

	t.Run("local with remote-dir alias succeeds", func(t *testing.T) {
		cmd := operatorDeployCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--remote-dir", "/tmp/fleet"}))
		hosts, _, err := validateOperatorDeployFlags(cmd, true, "", "/tmp/fleet", 1, 1, 1, false, "", false)
		require.NoError(t, err)
		assert.Equal(t, "local", hosts)
	})

	t.Run("combine local and hosts", func(t *testing.T) {
		cmd := operatorDeployCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--hosts", "remote1,remote2", "--dest-dir", "/tmp/fleet"}))
		hosts, _, err := validateOperatorDeployFlags(cmd, true, "remote1,remote2", "/tmp/fleet", 1, 1, 1, false, "", false)
		require.NoError(t, err)
		assert.Equal(t, "local,remote1,remote2", hosts)
	})

	t.Run("rejects duplicate targets", func(t *testing.T) {
		cmd := operatorDeployCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--hosts", "remote1,local", "--dest-dir", "/tmp/fleet"}))
		_, _, err := validateOperatorDeployFlags(cmd, true, "remote1,local", "/tmp/fleet", 1, 1, 1, false, "", false)
		require.Error(t, err)
		assert.ErrorIs(t, err, constants.ErrOperatorDeployHostnameDuplicate)
	})

	t.Run("host validation is the shared deploy hostname rules", func(t *testing.T) {
		for hosts, want := range map[string]error{
			"remote1,,remote2": constants.ErrMCPValidateHostnameEmpty,
			"-oProxyCommand=x": constants.ErrMCPValidateHostnameDangerousChar,
			"remote1;id":       constants.ErrMCPValidateHostnameDangerousChar,
			"remote 1":         constants.ErrMCPValidateHostnameWhitespace,
		} {
			cmd := operatorDeployCmd()
			_, _, err := validateOperatorDeployFlags(cmd, false, hosts, "/tmp/fleet", 1, 1, 1, false, "", false)
			require.ErrorIs(t, err, want, hosts)
		}
		cmd := operatorDeployCmd()
		hosts, _, err := validateOperatorDeployFlags(cmd, false, "deploy@remote1, remote2:2222,[2001:db8::1]", "/tmp/fleet", 1, 1, 1, false, "", false)
		require.NoError(t, err)
		assert.Equal(t, "deploy@remote1,remote2:2222,[2001:db8::1]", hosts, "SSH target forms are accepted and entries are trimmed")
	})

	t.Run("localhost and 127.0.0.1 recognized as local targets", func(t *testing.T) {
		assert.True(t, operatordeploy.IsLocalTarget("local"))
		assert.True(t, operatordeploy.IsLocalTarget("localhost"))
		assert.True(t, operatordeploy.IsLocalTarget("127.0.0.1"))
		assert.False(t, operatordeploy.IsLocalTarget("remote.example.com"))
		assert.False(t, operatordeploy.IsLocalTarget("192.168.1.100"))
		assert.False(t, operatordeploy.IsRemoteTarget("localhost"))
		assert.True(t, operatordeploy.IsRemoteTarget("remote.example.com"))
	})
}

func TestValidateOperatorDeployFlags_RemoteOperatorEndpoint(t *testing.T) {
	t.Run("remote target background requires non-empty operator-endpoint", func(t *testing.T) {
		cmd := operatorDeployCmd()
		cmd.Flags().StringP("endpoint", "e", "", "")
		require.NoError(t, cmd.ParseFlags([]string{"--hosts", "remote1", "--dest-dir", "/tmp/fleet", "--background", "--endpoint", "192.168.1.50"}))
		_, _, err := validateOperatorDeployFlags(cmd, false, "remote1", "/tmp/fleet", 1, 1, 1, true, "", false)
		require.Error(t, err)
		require.ErrorIs(t, err, constants.ErrMissingRequiredField)
		assert.ErrorIs(t, err, constants.ErrOperatorEndpointInvalid)
	})

	t.Run("remote target background rejects loopback operator-endpoint", func(t *testing.T) {
		for _, loopback := range []string{"localhost", "127.0.0.1", "127.0.0.2", "::1", "http://localhost:8080"} {
			cmd := operatorDeployCmd()
			cmd.Flags().StringP("endpoint", "e", "", "")
			require.NoError(t, cmd.ParseFlags([]string{"--hosts", "remote1", "--dest-dir", "/tmp/fleet", "--background", "--endpoint", "gateway", "--operator-endpoint", loopback}))
			_, _, err := validateOperatorDeployFlags(cmd, false, "remote1", "/tmp/fleet", 1, 1, 1, true, loopback, false)
			require.Error(t, err, loopback)
			assert.ErrorIs(t, err, constants.ErrOperatorEndpointInvalid, loopback)
		}
	})

	t.Run("remote target background accepts valid non-loopback endpoint", func(t *testing.T) {
		cmd := operatorDeployCmd()
		cmd.Flags().StringP("endpoint", "e", "", "")
		require.NoError(t, cmd.ParseFlags([]string{"--hosts", "remote1", "--dest-dir", "/tmp/fleet", "--background", "--endpoint", "localhost", "--operator-endpoint", "192.168.1.50"}))
		hosts, workerEndpoint, err := validateOperatorDeployFlags(cmd, false, "remote1", "/tmp/fleet", 1, 1, 1, true, "192.168.1.50", false)
		require.NoError(t, err)
		assert.Equal(t, "remote1", hosts)
		assert.Equal(t, "192.168.1.50", workerEndpoint)
	})

	t.Run("local-only target background permits loopback and defaults to endpoint", func(t *testing.T) {
		cmd := operatorDeployCmd()
		cmd.Flags().StringP("endpoint", "e", "", "")
		require.NoError(t, cmd.ParseFlags([]string{"--local", "--dest-dir", "/tmp/fleet", "--background", "--endpoint", "localhost"}))
		hosts, workerEndpoint, err := validateOperatorDeployFlags(cmd, true, "", "/tmp/fleet", 1, 1, 1, true, "", false)
		require.NoError(t, err)
		assert.Equal(t, "local", hosts)
		assert.Equal(t, "localhost", workerEndpoint)
	})
}

// The SSH client itself is covered by
// TestSSHRemoteDeployClient_WSLAgentFailureKeepsTheSSHCause (operatordeploy, Tier 2).
func TestRemoteDeployClient_WSLUnavailable(t *testing.T) {
	t.Run("operator deploy command surfaces ErrWSLUnavailable on WSL bootstrap failure", func(t *testing.T) {
		root := deployTestRoot(t)
		mock := &mockRemoteDeployClient{
			host:     "wsl-host",
			isWSL:    true,
			wslError: errors.New("wsl.exe: distribution not found"),
		}
		_, err := runOperatorDeployWithFactory(
			t,
			&cmdtest.MockAPIClient{},
			scriptedConnector(true, constants.OperatorStatusActive),
			defaultTestRemoteFactory(t, mock),
			"--hosts", "wsl-host",
			"--dest-dir", root,
		)
		require.Error(t, err)
		assert.ErrorIs(t, err, constants.ErrWSLUnavailable)
	})
}
