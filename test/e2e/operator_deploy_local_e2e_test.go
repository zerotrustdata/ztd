// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e && linux

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type deploymentLifecycleReport struct {
	Size         int                `json:"size"`
	BinarySHA256 string             `json:"binary_sha256"`
	DeploySecs   map[string]float64 `json:"deploy_seconds"`
	Passed       bool               `json:"passed"`
}

// This opt-in scenario owns real CLI-launched processes. Require an explicitly
// selected Gateway runtime and binary; never silently use a developer's stack.
// It runs at small size in CI and accepts the existing fleet size input for a
// separately scheduled scale qualification. Cleanup also covers unregistered
// workers left behind by cancellation, and never uses a global operator stop.
func TestOperatorDeploy_LocalLifecycle(t *testing.T) {
	require.NotEmpty(t, os.Getenv(string(constants.EnvVar.E2ERuntimeRoot)), "select an isolated Gateway runtime explicitly")
	n := requireFleetSize(t)
	require.LessOrEqual(t, n, 4997, "reserve directories for append, denial, and cancellation cases")
	bin := requireFleetEnv(t, string(constants.EnvVar.E2EFleetBin))
	bin, err := filepath.Abs(bin)
	require.NoError(t, err)
	binary, err := os.ReadFile(bin)
	require.NoError(t, err)
	report := deploymentLifecycleReport{Size: n, BinarySHA256: fmt.Sprintf("%x", sha256.Sum256(binary)), DeploySecs: map[string]float64{}}
	t.Cleanup(func() {
		report.Passed = !t.Failed()
		if path := os.Getenv(string(constants.EnvVar.E2EFleetReport)); path != "" {
			data, err := json.MarshalIndent(report, "", "  ")
			if assert.NoError(t, err) {
				assert.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600))
			}
		}
	})
	root := testutil.TempDir(t)
	home := testutil.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { stopDeploymentProcesses(t, root) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	before, err := e2eClient.ListOperators(ctx)
	require.NoError(t, err)
	decisions := deploymentDecisionCount(t)
	httpsPort, err := e2eGatewayPort()
	require.NoError(t, err)

	deploy := func(phase string, count, start int, approve bool) []models.OperatorDeploymentState {
		t.Helper()
		args := []string{"operator", "deploy", "--local", "--dest-dir", root,
			"--count", strconv.Itoa(count), "--start-index", strconv.Itoa(start),
			"--parallel", strconv.Itoa(min(count, 100)), "--background", "--capabilities", "data",
			"--accept-unrecoverable",
			"--endpoint", e2eCfg.gatewayHTTPSURL, "--operator-endpoint", e2eCfg.cfg.Paths.Host}
		if httpsPort != 0 {
			args = append(args, "--gateway-https-port", strconv.Itoa(httpsPort))
		}
		if approve {
			args = append(args, "--approve", "--trust-bundle", e2eCfg.cfg.ResolvedTrustBundlePath())
		}
		started := time.Now()
		output, err := deploymentCLI(ctx, bin, args...)
		report.DeploySecs[phase] = time.Since(started).Seconds()
		t.Logf("%s: count=%d wall=%.3fs", phase, count, report.DeploySecs[phase])
		require.NoError(t, err, "%s: %s", phase, output)
		states := make([]models.OperatorDeploymentState, count)
		launches := map[string]bool{}
		for i := range states {
			dir := filepath.Join(root, fmt.Sprintf("op-%05d", start+i))
			states[i] = deploymentState(t, dir)
			require.NotEmpty(t, states[i].LaunchID)
			require.False(t, launches[states[i].LaunchID], "launch IDs must be unique")
			launches[states[i].LaunchID] = true
			if approve {
				// With --approve the CLI returns once the Gateway registers the
				// command subscription and announces the Operator active; the
				// worker journals ready only after its subscribed ACK arrives,
				// so enrolled is still valid at the instant the CLI exits.
				require.Contains(t, []models.OperatorDeploymentPhase{models.OperatorDeploymentPhaseEnrolled, models.OperatorDeploymentPhaseReady}, states[i].Phase, "CLI completion requires command-subscription readiness")
				require.NotEmpty(t, states[i].OperatorSessionID)
			} else {
				// Without --approve the CLI returns once the Gateway announces the
				// request; the worker journals pending_approval only after its
				// created frame arrives, so either pre-decision phase is valid.
				require.Contains(t, []models.OperatorDeploymentPhase{models.OperatorDeploymentPhaseRequesting, models.OperatorDeploymentPhasePendingApproval}, states[i].Phase)
				require.NotEmpty(t, states[i].Fingerprints.Operator)
				require.NotEmpty(t, states[i].Fingerprints.AuditorKey)
			}
		}
		if approve {
			deployedSessions := make([]string, count)
			for i, state := range states {
				deployedSessions[i] = state.OperatorSessionID
			}
			ops, err := remoteFleetOperators(ctx, deployedSessions)
			require.NoError(t, err)
			require.Len(t, ops, count)
			for _, op := range ops {
				require.Equal(t, string(constants.OperatorStatusActive), op.Status, "CLI completion requires Gateway-observed command-subscription readiness")
			}
			for i := range states {
				if states[i].Phase == models.OperatorDeploymentPhaseReady {
					continue
				}
				dir := filepath.Join(root, fmt.Sprintf("op-%05d", start+i))
				expectedLaunchID := states[i].LaunchID
				expectedSessionID := states[i].OperatorSessionID
				require.EventuallyWithT(t, func(collect *assert.CollectT) {
					current, err := readDeploymentState(dir)
					if !assert.NoError(collect, err) {
						return
					}
					if assert.Equal(collect, models.OperatorDeploymentPhaseReady, current.Phase, "worker %s must record ready after its command-subscription ACK", dir) {
						states[i] = current
					}
				}, 15*time.Second, 50*time.Millisecond)
				require.Equal(t, expectedLaunchID, states[i].LaunchID)
				require.Equal(t, expectedSessionID, states[i].OperatorSessionID)
			}
		}
		return states
	}

	cold := deploy("cold", n, 1, true)
	require.Equal(t, decisions+1, deploymentDecisionCount(t), "cold deployment must submit exactly one governed batch decision")
	sessions := make([]string, n)
	requests := map[string]bool{}
	for i, state := range cold {
		require.NotEmpty(t, state.RequestID)
		require.False(t, requests[state.RequestID], "cold workers must stage distinct requests")
		requests[state.RequestID] = true
		sessions[i] = state.OperatorSessionID
	}
	require.Len(t, localDeploymentPIDs(t, root), n, "one live process per cold worker")
	verifyDeploymentFanOut(t, bin, root, sessions)

	// Operator identity is memory-only: a redeployed worker is a new process
	// with a new identity, so it must request and receive a fresh approval.
	warm := deploy("redeploy_fresh_identity", n, 1, true)
	require.Equal(t, decisions+2, deploymentDecisionCount(t), "redeployed workers must request a new approval")
	for i, state := range warm {
		assert.NotEqual(t, cold[i].OperatorSessionID, state.OperatorSessionID, "a restarted worker cannot keep its session")
		assert.NotEqual(t, cold[i].RequestID, state.RequestID, "a restarted worker stages a new request")
		assert.NotEqual(t, cold[i].LaunchID, state.LaunchID, "readiness must belong to this invocation")
		sessions[i] = state.OperatorSessionID
	}
	require.Len(t, localDeploymentPIDs(t, root), n, "redeploy must replace its workers without duplicates")
	verifyDeploymentFanOut(t, bin, root, sessions)

	added := deploy("append", 1, n+1, true)
	require.Equal(t, decisions+3, deploymentDecisionCount(t))
	for i := range warm {
		assert.Equal(t, warm[i], deploymentState(t, filepath.Join(root, fmt.Sprintf("op-%05d", i+1))), "append must preserve earlier deployment state")
	}
	sessions = append(sessions, added[0].OperatorSessionID)
	verifyDeploymentFanOut(t, bin, root, sessions)

	denied := deploy("pending_then_denied", 1, n+2, false)
	require.Empty(t, denied[0].OperatorSessionID, "pending enrollment cannot claim a ready session")
	// The Gateway is authoritative for the staged request; bind the denial to
	// the keys this worker recorded, as the deploy CLI's own approval does.
	pending, err := e2eClient.GetPendingEnrollments(ctx)
	require.NoError(t, err)
	var deniedRequestID string
	for _, req := range pending.Requests {
		if req.Fingerprints == denied[0].Fingerprints {
			deniedRequestID = req.RequestID
		}
	}
	require.NotEmpty(t, deniedRequestID, "the staged worker's request must be pending at the Gateway")
	require.NoError(t, e2eClient.DenyEnrollment(ctx, deniedRequestID))
	deniedDir := filepath.Join(root, fmt.Sprintf("op-%05d", n+2))
	require.Eventually(t, func() bool {
		state, err := readDeploymentState(deniedDir)
		return err == nil && state.Phase == models.OperatorDeploymentPhaseFailed
	}, 15*time.Second, 50*time.Millisecond, "denial must be recorded as failed, never ready")
	require.NotEmpty(t, deploymentState(t, deniedDir).Error)
	stopOutput, err := deploymentCLI(ctx, bin, "operator", "stop", added[0].OperatorSessionID,
		"--reason", "deployment lifecycle E2E teardown", "--json")
	require.NoError(t, err, "%s", stopOutput)
	var stopped struct {
		models.StopOperatorResponse
		PID    int    `json:"pid"`
		Method string `json:"method"`
	}
	require.NoError(t, json.Unmarshal([]byte(stopOutput), &stopped))
	require.True(t, stopped.Success)
	require.Equal(t, added[0].OperatorSessionID, stopped.OperatorSessionID)
	require.NotEmpty(t, stopped.TransactionID, "targeted stop must carry a governed shutdown receipt")

	// A CLI cancellation can leave a worker that has never reached the registry.
	// Exercise teardown of that exact failure, alongside the healthy cohort.
	// RunGatewayPreflight opens /ws/operator/bootstrap over TLS 1.3 and closes
	// before sending a request frame, so forward that first connection to the
	// real Gateway so preflight succeeds and the worker is spawned, then stall
	// the worker's subsequent TLS ClientHello.
	// Omit --approve: with it, deploy points its own event stream and approval
	// calls at --gateway-https-port, so the CLI's ClientHello would hit the
	// stall before any worker exists. Without it the CLI stays on the real
	// Gateway and waits for staging that the stalled worker never reaches.
	gatewayURL, err := url.Parse(e2eCfg.gatewayHTTPSURL)
	require.NoError(t, err)
	gatewayAddr := gatewayURL.Host
	if gatewayURL.Port() == "" {
		gatewayAddr = net.JoinHostPort(gatewayURL.Hostname(), "443")
	}
	var stallConns atomic.Int32
	bootstrapStarted := make(chan struct{}, 1)
	releaseBootstrap := make(chan struct{})
	stall, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			conn, err := stall.Accept()
			if err != nil {
				return
			}
			if stallConns.Add(1) == 1 {
				go func() {
					defer conn.Close()
					upstream, dialErr := net.DialTimeout("tcp", gatewayAddr, 5*time.Second)
					if dialErr != nil {
						return
					}
					defer upstream.Close()
					done := make(chan struct{})
					go func() {
						_, _ = io.Copy(upstream, conn)
						_ = upstream.Close()
						close(done)
					}()
					go func() {
						select {
						case <-releaseBootstrap:
							_ = conn.Close()
							_ = upstream.Close()
						case <-done:
						}
					}()
					_, _ = io.Copy(conn, upstream)
					_ = conn.Close()
					<-done
				}()
				continue
			}
			go func() {
				defer conn.Close()
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					return
				}
				select {
				case bootstrapStarted <- struct{}{}:
				default:
				}
				<-releaseBootstrap
			}()
		}
	}()
	t.Cleanup(func() { close(releaseBootstrap); _ = stall.Close() })
	_, bootstrapPort, err := net.SplitHostPort(stall.Addr().String())
	require.NoError(t, err)
	canceledCtx, cancelDeploy := context.WithCancel(ctx)
	defer cancelDeploy()
	type canceledResult struct {
		output string
		err    error
	}
	canceled := make(chan canceledResult, 1)
	canceledDone := make(chan struct{})
	defer func() {
		cancelDeploy()
		select {
		case <-canceledDone:
		case <-time.After(5 * time.Second):
			t.Error("canceled deployment subprocess did not finish")
		}
	}()
	go func() {
		defer close(canceledDone)
		args := []string{"operator", "deploy", "--local", "--dest-dir", root,
			"--count", "1", "--start-index", strconv.Itoa(n + 3), "--background", "--accept-unrecoverable",
			"--trust-bundle", e2eCfg.cfg.ResolvedTrustBundlePath(),
			"--operator-endpoint", "127.0.0.1", "--gateway-https-port", bootstrapPort,
			"--endpoint", e2eCfg.gatewayHTTPSURL}
		output, err := deploymentCLI(canceledCtx, bin, args...)
		canceled <- canceledResult{output, err}
	}()
	select {
	case <-bootstrapStarted:
	case result := <-canceled:
		t.Fatalf("deployment exited before bootstrap could be canceled: %v: %s", result.err, result.output)
	case <-time.After(15 * time.Second):
		t.Fatal("worker never reached the blocked bootstrap request")
	}
	require.Len(t, localDeploymentPIDs(t, root), n+1, "cancellation must exercise a live, unregistered worker")
	cancelDeploy()
	select {
	case result := <-canceled:
		require.Error(t, result.err, "%s", result.output)
	case <-time.After(5 * time.Second):
		t.Fatal("deployment CLI did not exit after cancellation")
	}
	require.ErrorIs(t, canceledCtx.Err(), context.Canceled)
	stopDeploymentProcesses(t, root)
	require.Empty(t, localDeploymentPIDs(t, root), "canceled and denied workers must also be gone")

	// Unrelated registry entries retain their identities and lifecycle status.
	after, err := e2eClient.ListOperators(ctx)
	require.NoError(t, err)
	for _, original := range before.Operators {
		var found *operatorv1.OperatorDocument
		for _, op := range after.Operators {
			if op.Id == original.Id {
				found = op
			}
		}
		require.NotNil(t, found)
		assert.Equal(t, original.OperatorSessionId, found.OperatorSessionId)
		assert.Equal(t, original.Status, found.Status, "scoped cleanup cannot stop unrelated Operators")
	}
	_, err = e2eClient.GetHealth(ctx)
	require.NoError(t, err, "Gateway must remain healthy after the lifecycle")
}

func deploymentCLI(ctx context.Context, bin string, args ...string) (string, error) {
	root, err := resolveRuntimeRoot()
	if err != nil {
		return "", err
	}
	// Deploy has its own SSH --port flag and receives explicit Gateway ports
	// from the scenario. Other commands use the shared global endpoint flags.
	if len(args) >= 2 && args[1] != "deploy" {
		endpointArgs, err := e2eGatewayEndpointArgs()
		if err != nil {
			return "", err
		}
		args = append(args, endpointArgs...)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = root
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	return output.String(), err
}

func readDeploymentState(dir string) (models.OperatorDeploymentState, error) {
	fileSvc, err := fs.NewRuntimeFileService(dir, testutil.NewTestLogger())
	if err != nil {
		return models.OperatorDeploymentState{}, err
	}
	data, err := fileSvc.ReadFile(context.Background(), filepath.Join(constants.DeploymentDirname, constants.DeploymentStateFileOperator))
	if err != nil {
		return models.OperatorDeploymentState{}, err
	}
	var state models.OperatorDeploymentState
	if err := json.Unmarshal(data, &state); err != nil {
		return models.OperatorDeploymentState{}, err
	}
	return state, nil
}

func deploymentState(t *testing.T, dir string) models.OperatorDeploymentState {
	t.Helper()
	state, err := readDeploymentState(dir)
	require.NoError(t, err)
	return state
}

func deploymentAuditDB(t *testing.T, fileSvc fs.RuntimeFileService) *sql.DB {
	t.Helper()
	u := url.URL{Scheme: "file", Path: fileSvc.Resolve(constants.CanonicalDBRelPath)}
	db, err := sql.Open("sqlite", u.String()+"?mode=ro")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

func deploymentDecisionCount(t *testing.T) int {
	t.Helper()
	db := deploymentAuditDB(t, e2eCfg.fileSvc)
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM events WHERE event_receipt_action_type = ? AND event_receipt_status IS NOT NULL", string(constants.ActionTypePlatformEnrollmentDecide)).Scan(&count))
	return count
}

// cohortHeartbeating reports whether every session in the cohort has a remote
// Operator in the registry with a heartbeat inside the staleness window.
func cohortHeartbeating(ctx context.Context, sessions []string) bool {
	ops, err := remoteFleetOperators(ctx, sessions)
	if err != nil || len(ops) != len(sessions) {
		return false
	}
	for _, op := range ops {
		if op.LastHeartbeatAt == nil || time.Since(op.LastHeartbeatAt.AsTime()) >= constants.OperatorHeartbeatStaleAfter {
			return false
		}
	}
	return true
}

func verifyDeploymentFanOut(t *testing.T, bin, root string, sessions []string) {
	t.Helper()
	out := runFleetFanOut(t, bin, min(len(sessions), 100), len(sessions), sessions)
	// Command readiness and observed heartbeat telemetry are separate signals.
	// Wait for one real heartbeat per cohort member, with a bounded deadline,
	// rather than treating the subscription acknowledgement as heartbeat data.
	heartbeatCtx, cancelHeartbeat := context.WithTimeout(context.Background(), fleetEnrollmentWait)
	defer cancelHeartbeat()
	events := newE2EEventWaiters()
	stream := subscribeE2EEvents(heartbeatCtx, t, events)
	defer stream.stop()
	// Read the registry, then wait for the next operator.heartbeat.received or
	// operator.status.updated event before reading again.
	for !cohortHeartbeating(heartbeatCtx, sessions) {
		events.awaitStatusOrHeartbeat(heartbeatCtx, t, "a real heartbeat from every cohort member")
	}
	for _, result := range out.Results {
		op, err := e2eClient.GetOperatorBySession(context.Background(), result.OperatorSessionID)
		require.NoError(t, err)
		require.NotNil(t, op.Operator)
		require.Equal(t, string(constants.OperatorStatusActive), op.Operator.Status)
		require.NotNil(t, op.Operator.LastHeartbeatAt, "each ready worker must send its initial heartbeat")
		require.WithinDuration(t, time.Now(), op.Operator.LastHeartbeatAt.AsTime(), constants.OperatorHeartbeatStaleAfter)
		rel, err := filepath.Rel(root, op.Operator.LocalDir)
		require.NoError(t, err)
		require.False(t, filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)), "receipt evidence must belong to this fleet")
		fileSvc, err := fs.NewRuntimeFileService(op.Operator.LocalDir, testutil.NewTestLogger())
		require.NoError(t, err)
		// The Operator's local receipt is authoritative; its content columns are
		// sealed with the Operator's vault key, so read through the local-first events store.
		record, err := storage.ReadLocalEventReceipt(fileSvc, testutil.NewTestLogger(), keystore.Options{}, result.TransactionID)
		require.NoError(t, err)
		require.NotNil(t, record, "the Operator must hold its own local receipt")
		receipt := record.EventReceipt
		require.NotNil(t, receipt, "the local receipt must carry its signed canonical body")
		require.Equal(t, result.TransactionID, receipt.TransactionId)
		require.Equal(t, result.OperatorID, record.OperatorID)
		require.Equal(t, result.OperatorSessionID, record.OperatorSessionID)
		require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, receipt.Status)
		key, err := models.DecodeActuatorPublicKey(op.Operator.GetActuatorPublicKey())
		require.NoError(t, err)
		key, err = governance.NewPinnedSignerSource(key).GetTrustedSignerPublicKey(testutil.Context(t), receipt.SignerKeyId)
		require.NoError(t, err)
		require.NoError(t, governance.VerifyEventReceiptSignature(receipt, key))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		require.Eventually(t, func() bool {
			projected, err := e2eClient.GetEventReceipt(ctx, result.TransactionID)
			return err == nil && proto.Equal(projected, receipt)
		}, 10*time.Second, 50*time.Millisecond, "Gateway must project the same signed local receipt")
		cancel()
	}
}

// Read host process metadata, never runtime state, and match both the worker
// command and its exact working-directory ancestry before signaling a PID.
func localDeploymentPIDs(t *testing.T, root string) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	require.NoError(t, err)
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if deploymentProcessBelongsTo(pid, root) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func deploymentProcessBelongsTo(pid int, root string) bool {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	args := strings.Split(string(data), "\x00")
	if len(args) < 3 || filepath.Base(args[0]) != "ztd" || args[1] != "operator" || args[2] != "start" {
		return false
	}
	for i := 3; i+1 < len(args); i++ {
		if args[i] == "--working-dir" {
			rel, err := filepath.Rel(root, args[i+1])
			return err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
	}
	return false
}

func stopDeploymentProcesses(t *testing.T, root string) {
	t.Helper()
	for _, signal := range []unix.Signal{unix.SIGTERM, unix.SIGKILL} {
		for _, pid := range localDeploymentPIDs(t, root) {
			fd, err := unix.PidfdOpen(pid, 0)
			if errors.Is(err, unix.ESRCH) {
				continue
			}
			if !assert.NoError(t, err, "open fleet PID %d", pid) {
				continue
			}
			// Recheck ownership after obtaining a stable process handle, so PID
			// reuse cannot redirect the signal to an unrelated process.
			if deploymentProcessBelongsTo(pid, root) {
				if err := unix.PidfdSendSignal(fd, signal, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
					t.Errorf("stop fleet PID %d: %v", pid, err)
				}
			}
			assert.NoError(t, unix.Close(fd))
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if len(localDeploymentPIDs(t, root)) == 0 {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	assert.Empty(t, localDeploymentPIDs(t, root), "test cleanup must leave no workers")
}
