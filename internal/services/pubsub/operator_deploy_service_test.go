// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pubsub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/internal/uuid"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestNewOperatorDeployService_Validation(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	logger := testutil.NewTestLogger()
	results := &mockResultsPublisher{}
	eventsStore := storagetest.NewTestEventsStore(t)

	files := deployTestFiles(t)

	_, err := NewOperatorDeployService(nil, logger, results, files, nil, nil, eventsStore)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	_, err = NewOperatorDeployService(cfg, nil, results, files, nil, nil, eventsStore)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	_, err = NewOperatorDeployService(cfg, logger, nil, files, nil, nil, eventsStore)
	require.ErrorIs(t, err, constants.ErrPubSubResultsPublisher)

	_, err = NewOperatorDeployService(cfg, logger, results, nil, nil, nil, eventsStore)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)

	_, err = NewOperatorDeployService(cfg, logger, results, files, nil, nil, nil)
	require.ErrorIs(t, err, constants.ErrLocalFirstEventsStoreRequired)
}

func TestOperatorDeployService_HandleDeployRequest_LocalOverridesAndDeterministicIDs(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "127.0.0.1"
	cfg.HTTPPort = 18080
	cfg.HTTPSPort = 18443
	cfg.TrustBundlePath = "/etc/ztd/ca.pem"

	type startCall struct {
		dir    string
		binary string
		args   []string
	}
	var mu sync.Mutex
	starts := make(map[string]startCall)

	hostADir := testutil.TempDir(t)
	hostBDir := testutil.TempDir(t)
	overrides := operatordeploy.LocalTargets{
		"host-a": {
			DestDir: hostADir,
			StartFunc: func(_ context.Context, dir, binary string, args []string) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				starts["host-a"] = startCall{dir: dir, binary: binary, args: append([]string(nil), args...)}
				writeTestDeploymentFingerprints(t, dir, operatordeploy.OperatorArgValue(args, "--deployment-id"))
				return 101, nil
			},
		},
		"host-b": {
			DestDir: hostBDir,
			StartFunc: func(_ context.Context, dir, binary string, args []string) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				starts["host-b"] = startCall{dir: dir, binary: binary, args: append([]string(nil), args...)}
				writeTestDeploymentFingerprints(t, dir, operatordeploy.OperatorArgValue(args, "--deployment-id"))
				return 102, nil
			},
		},
	}

	results := &mockResultsPublisher{}
	svc, err := NewOperatorDeployService(
		cfg,
		testutil.NewTestLogger(),
		results,
		deployTestFiles(t),
		overrides,
		nil,
		storagetest.NewTestEventsStore(t),
	)
	require.NoError(t, err)

	req := &operatorv1.OperatorDeployRequested{
		ExecutionId: "exec-deploy-42",
		Hostnames:   []string{"host-a", "host-b"},
	}
	msg := &PubSubCommandMessage{
		ID:                "tx-deploy-42",
		EventType:         constants.EventOperatorDeployRequested,
		OperatorSessionID: "sess-1",
		Payload:           mustMarshalProto(t, req),
	}

	summary, err := svc.HandleDeployRequest(t.Context(), msg)
	require.NoError(t, err)
	require.NotEmpty(t, summary)
	require.Len(t, results.operatorDeployResults, 1)

	pub := results.operatorDeployResults[0]
	assert.Equal(t, "exec-deploy-42", pub.GetExecutionId())
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, pub.GetStatus())
	require.Len(t, pub.GetDeployments(), 2)

	wantID0 := uuid.Format(uuid.NewSHA1(uuid.NameSpaceOID, []byte("exec-deploy-42:0")))
	wantID1 := uuid.Format(uuid.NewSHA1(uuid.NameSpaceOID, []byte("exec-deploy-42:1")))

	assert.Equal(t, "host-a", pub.Deployments[0].Hostname)
	assert.Equal(t, wantID0, pub.Deployments[0].DeploymentId)
	assert.Equal(t, string(models.OperatorDeploymentPhasePendingApproval), pub.Deployments[0].Phase)
	assert.True(t, pub.Deployments[0].Success)
	resolvedA, err := filepath.EvalSymlinks(hostADir)
	require.NoError(t, err)
	assert.Equal(t, resolvedA, pub.Deployments[0].WorkingDir)

	assert.Equal(t, "host-b", pub.Deployments[1].Hostname)
	assert.Equal(t, wantID1, pub.Deployments[1].DeploymentId)
	assert.Equal(t, string(models.OperatorDeploymentPhasePendingApproval), pub.Deployments[1].Phase)
	assert.True(t, pub.Deployments[1].Success)
	resolvedB, err := filepath.EvalSymlinks(hostBDir)
	require.NoError(t, err)
	assert.Equal(t, resolvedB, pub.Deployments[1].WorkingDir)

	assert.Contains(t, starts["host-a"].args, "--endpoint")
	assert.Contains(t, starts["host-a"].args, "127.0.0.1")
	assert.Contains(t, starts["host-a"].args, "--gateway-http-port=18080")
	assert.Contains(t, starts["host-a"].args, "--gateway-https-port=18443")
	assert.Contains(t, starts["host-a"].args, "--trust-bundle=/etc/ztd/ca.pem")
	assert.Contains(t, starts["host-a"].args, "--capabilities=data")
	assert.Contains(t, starts["host-a"].args, "--deployment-id="+wantID0)
	assert.Contains(t, starts["host-b"].args, "--deployment-id="+wantID1)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(summary), &decoded))
	assert.Equal(t, "exec-deploy-42", decoded["execution_id"])
}

type fakeRemoteDeployClient struct {
	host       string
	dialErr    error
	startErr   error
	prepareErr error
	closed     bool
	mu         sync.Mutex
	startArgs  []string
	launchID   string
}

func writeTestDeploymentFingerprints(t *testing.T, dir, launchID string) {
	t.Helper()
	fileSvc, err := fs.NewRuntimeFileService(dir, testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(context.Background()))
	data, err := json.Marshal(models.OperatorDeploymentState{
		LaunchID:     launchID,
		Phase:        models.OperatorDeploymentPhaseRequesting,
		Fingerprints: models.PlatformEnrollmentCSRFingerprints{Operator: "op-fp-" + launchID, AuditorKey: "auditor-fp-" + launchID},
		UpdatedAt:    time.Now().UTC(),
	})
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), filepath.Join(constants.DeploymentDirname, constants.DeploymentStateFileOperator), data, constants.PermFilePrivate))
}

func (f *fakeRemoteDeployClient) IsWSL() bool { return false }

func (f *fakeRemoteDeployClient) UploadBinary(_ context.Context, _, remoteDir string) (string, error) {
	return remoteDir + "/.deploy-bin", nil
}

func (f *fakeRemoteDeployClient) ExecuteAgent(_ context.Context, req models.DeployHostRequest) (models.DeployHostResponse, error) {
	switch req.Action {
	case models.DeployHostActionPrepare:
		if f.prepareErr != nil {
			return models.DeployHostResponse{Success: false, Error: f.prepareErr.Error()}, f.prepareErr
		}
		return models.DeployHostResponse{Success: true, ResolvedDirs: []string{"/opt/ztd/op"}}, nil
	case models.DeployHostActionLink:
		return models.DeployHostResponse{Success: true}, nil
	case models.DeployHostActionStart:
		f.mu.Lock()
		f.startArgs = append([]string(nil), req.Args...)
		f.launchID = operatordeploy.OperatorArgValue(req.Args, "--deployment-id")
		f.mu.Unlock()
		if f.startErr != nil {
			return models.DeployHostResponse{Success: false, Error: f.startErr.Error()}, f.startErr
		}
		return models.DeployHostResponse{Success: true, PID: 4242}, nil
	case models.DeployHostActionState:
		f.mu.Lock()
		launchID := f.launchID
		f.mu.Unlock()
		return models.DeployHostResponse{
			Success: true,
			State: &models.OperatorDeploymentState{
				LaunchID:     launchID,
				Phase:        models.OperatorDeploymentPhaseRequesting,
				Fingerprints: models.PlatformEnrollmentCSRFingerprints{Operator: "remote-op-fp", AuditorKey: "remote-auditor-fp"},
				UpdatedAt:    time.Now().UTC(),
			},
		}, nil
	default:
		return models.DeployHostResponse{}, fmt.Errorf("unexpected action %s", req.Action)
	}
}

func (f *fakeRemoteDeployClient) Close() error {
	f.closed = true
	return nil
}

func TestOperatorDeployService_HandleDeployRequest_RemoteAndFailure(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "gw.example.internal"
	cfg.HTTPPort = 8080
	cfg.HTTPSPort = 8443

	t.Run("remote success", func(t *testing.T) {
		client := &fakeRemoteDeployClient{host: "worker-1"}
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, host string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				assert.Equal(t, "worker-1", host)
				return client, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)

		msg := &PubSubCommandMessage{
			ID:                "tx-remote-1",
			EventType:         constants.EventOperatorDeployRequested,
			OperatorSessionID: "sess-1",
			Payload:           mustMarshalProto(t, &operatorv1.OperatorDeployRequested{ExecutionId: "exec-r1", Hostnames: []string{"worker-1"}}),
		}
		_, err = svc.HandleDeployRequest(t.Context(), msg)
		require.NoError(t, err)
		assert.True(t, client.closed, "remote deploy client must be closed by cleanup")
		require.Len(t, results.operatorDeployResults, 1)
		res := results.operatorDeployResults[0]
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, res.GetStatus())
		require.Len(t, res.GetDeployments(), 1)
		assert.Equal(t, "/opt/ztd/op", res.Deployments[0].WorkingDir)
		assert.Contains(t, client.startArgs, "--capabilities=data")
	})

	t.Run("remote partial failure publishes failed result and returns error", func(t *testing.T) {
		okClient := &fakeRemoteDeployClient{host: "worker-ok"}
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, host string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				if host == "worker-bad" {
					return nil, errors.New("ssh dial refused")
				}
				return okClient, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)

		msg := &PubSubCommandMessage{
			ID:                "tx-remote-2",
			EventType:         constants.EventOperatorDeployRequested,
			OperatorSessionID: "sess-1",
			Payload:           mustMarshalProto(t, &operatorv1.OperatorDeployRequested{ExecutionId: "exec-r2", Hostnames: []string{"worker-ok", "worker-bad"}}),
		}
		_, err = svc.HandleDeployRequest(t.Context(), msg)
		require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
		assert.True(t, okClient.closed)
		require.Len(t, results.operatorDeployResults, 1)
		res := results.operatorDeployResults[0]
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, res.GetStatus())
		require.Len(t, res.GetDeployments(), 2)
		assert.True(t, res.Deployments[0].Success)
		assert.Equal(t, string(models.OperatorDeploymentPhasePendingApproval), res.Deployments[0].Phase)
		assert.False(t, res.Deployments[1].Success)
		assert.Equal(t, string(models.OperatorDeploymentPhaseFailed), res.Deployments[1].Phase)
		assert.Contains(t, res.Deployments[1].Error, "ssh dial refused")
	})

	t.Run("invalid payload and invalid hostnames fail closed and publish failed result", func(t *testing.T) {
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			nil,
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)

		_, err = svc.HandleDeployRequest(t.Context(), &PubSubCommandMessage{ID: "bad-proto", Payload: []byte{0xff}})
		require.ErrorIs(t, err, proto.Error)

		_, err = svc.HandleDeployRequest(t.Context(), &PubSubCommandMessage{
			ID:      "empty-hosts",
			Payload: mustMarshalProto(t, &operatorv1.OperatorDeployRequested{ExecutionId: "e1"}),
		})
		require.ErrorIs(t, err, constants.ErrMCPValidateHostnamesEmpty)
		require.Len(t, results.operatorDeployResults, 2)
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, results.operatorDeployResults[0].GetStatus())
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, results.operatorDeployResults[1].GetStatus())
	})
}

// deployTestFiles is the executing runtime's file service for one test.
func deployTestFiles(t *testing.T) fs.RuntimeFileService {
	t.Helper()
	files, err := fs.NewRuntimeFileService(testutil.TempDir(t), testutil.NewTestLogger())
	require.NoError(t, err)
	return files
}

func deployRequestMessage(t *testing.T, executionID string, hostnames ...string) *PubSubCommandMessage {
	t.Helper()
	return &PubSubCommandMessage{
		ID:                "tx-" + executionID,
		EventType:         constants.EventOperatorDeployRequested,
		OperatorSessionID: "sess-1",
		Payload:           mustMarshalProto(t, &operatorv1.OperatorDeployRequested{ExecutionId: executionID, Hostnames: hostnames}),
	}
}

func TestOperatorDeployService_LaunchIDsFollowHostPosition(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "gw.example.internal"
	clients := map[string]*fakeRemoteDeployClient{
		"worker-0": {host: "worker-0", prepareErr: errors.New("disk full")},
		"worker-1": {host: "worker-1"},
		"worker-2": {host: "worker-2"},
	}
	results := &mockResultsPublisher{}
	svc, err := NewOperatorDeployService(cfg, testutil.NewTestLogger(), results, deployTestFiles(t), nil,
		func(_ context.Context, host string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
			return clients[host], nil
		}, storagetest.NewTestEventsStore(t))
	require.NoError(t, err)

	_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-ids", "worker-0", "worker-1", "worker-2"))
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
	require.Len(t, results.operatorDeployResults, 1)
	deployments := results.operatorDeployResults[0].GetDeployments()
	require.Len(t, deployments, 3)
	assert.False(t, deployments[0].GetSuccess())
	seen := map[string]bool{}
	for i, deployment := range deployments {
		want := operatordeploy.DeploymentIDForExecution("exec-ids", i)
		assert.Equal(t, want, deployment.GetDeploymentId(), "host %d reports its own position's ID", i)
		assert.False(t, seen[deployment.GetDeploymentId()], "no two hosts share a deployment ID")
		seen[deployment.GetDeploymentId()] = true
	}
	assert.Contains(t, clients["worker-1"].startArgs, "--deployment-id="+operatordeploy.DeploymentIDForExecution("exec-ids", 1))
	assert.Contains(t, clients["worker-2"].startArgs, "--deployment-id="+operatordeploy.DeploymentIDForExecution("exec-ids", 2))
}

func TestOperatorDeployService_BoundsTheRunByHostCount(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "gw.example.internal"
	var deadlines []time.Time
	svc, err := NewOperatorDeployService(cfg, testutil.NewTestLogger(), &mockResultsPublisher{}, deployTestFiles(t), nil,
		func(ctx context.Context, host string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
			deadline, ok := ctx.Deadline()
			require.True(t, ok, "the deploy run has a deadline")
			deadlines = append(deadlines, deadline)
			return &fakeRemoteDeployClient{host: host}, nil
		}, storagetest.NewTestEventsStore(t))
	require.NoError(t, err)

	start := time.Now()
	_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-deadline", "worker-a", "worker-b"))
	require.NoError(t, err)
	require.Len(t, deadlines, 2)
	want := start.Add(2 * constants.OperatorDeployHostTimeout)
	assert.WithinDuration(t, want, deadlines[0], 5*time.Second)
	assert.Equal(t, deadlines[0], deadlines[1], "one deadline bounds the whole run")
}

func TestOperatorDeployService_LocalhostStagesUnderTheRuntimeOperatorsDir(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "127.0.0.1"
	files := deployTestFiles(t)
	var startedIn string
	results := &mockResultsPublisher{}
	svc, err := NewOperatorDeployService(cfg, testutil.NewTestLogger(), results, files, operatordeploy.LocalTargets{
		constants.LocalhostHostname: {StartFunc: func(_ context.Context, dir, _ string, args []string) (int, error) {
			startedIn = dir
			writeTestDeploymentFingerprints(t, dir, operatordeploy.OperatorArgValue(args, "--deployment-id"))
			return 101, nil
		}},
	}, nil, storagetest.NewTestEventsStore(t))
	require.NoError(t, err)

	_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-local", constants.LocalhostHostname))
	require.NoError(t, err)
	require.Len(t, results.operatorDeployResults, 1)
	deployments := results.operatorDeployResults[0].GetDeployments()
	require.Len(t, deployments, 1)
	id := operatordeploy.DeploymentIDForExecution("exec-local", 0)
	want, err := filepath.EvalSymlinks(files.Resolve(filepath.Join(constants.OperatorsDirname, id)))
	require.NoError(t, err)
	assert.Equal(t, want, deployments[0].GetWorkingDir(), "a governed localhost deploy runs in .ztd/operators/<deployment ID>")
	assert.Equal(t, want, startedIn)
	require.NotNil(t, deployments[0].GetFingerprints())
	assert.Equal(t, "op-fp-"+id, deployments[0].GetFingerprints().GetOperator())
	assert.Equal(t, "auditor-fp-"+id, deployments[0].GetFingerprints().GetAuditorKey())
}

func TestOperatorDeployService_DeployStartArgs_IncludesAcceptUnrecoverable(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	cfg.Endpoint = "127.0.0.1"
	svc, err := NewOperatorDeployService(cfg, testutil.NewTestLogger(), &mockResultsPublisher{}, deployTestFiles(t), nil, nil, storagetest.NewTestEventsStore(t))
	require.NoError(t, err)

	assert.Contains(t, svc.deployStartArgs(), "--"+constants.Flag.AcceptUnrecoverable)
}

func TestOperatorDeployService_RemoteEndpointResolution(t *testing.T) {
	t.Run("remote target with localhost endpoint resolves via PublicBaseURL", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = constants.DefaultEndpoint
		cfg.Gateway.PublicBaseURL = "https://gw.public.example:8443"
		client := &fakeRemoteDeployClient{host: "worker-1"}
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, _ string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				return client, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return "10.20.30.40" }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-puburl", "worker-1"))
		require.NoError(t, err)
		assert.Contains(t, client.startArgs, "--endpoint")
		assert.Contains(t, client.startArgs, "gw.public.example")
		assert.Contains(t, client.startArgs, "--"+constants.Flag.AcceptUnrecoverable)
	})

	t.Run("remote target with localhost endpoint resolves via externalIP", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = constants.DefaultEndpoint
		cfg.Gateway.PublicBaseURL = ""
		client := &fakeRemoteDeployClient{host: "worker-1"}
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, _ string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				return client, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return "10.20.30.40" }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-extip", "worker-1"))
		require.NoError(t, err)
		assert.Contains(t, client.startArgs, "--endpoint")
		assert.Contains(t, client.startArgs, "10.20.30.40")
	})

	t.Run("remote target with empty endpoint and wildcard listen host resolves via externalIP", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = ""
		cfg.Gateway.ListenHost = "0.0.0.0"
		client := &fakeRemoteDeployClient{host: "worker-1"}
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, _ string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				return client, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return "10.20.30.40" }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-wildcard", "worker-1"))
		require.NoError(t, err)
		assert.Contains(t, client.startArgs, "--endpoint")
		assert.Contains(t, client.startArgs, "10.20.30.40")
		assert.NotContains(t, client.startArgs, constants.DefaultEndpoint)
	})

	t.Run("remote target with empty endpoint and loopback listen host fails closed", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = ""
		cfg.Gateway.ListenHost = "127.0.0.1"
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, _ string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				t.Fatal("remote client must not be dialed when gateway listen host is loopback")
				return nil, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return "10.20.30.40" }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-loopback-listen", "worker-1"))
		require.ErrorIs(t, err, constants.ErrOperatorEndpointInvalid)
		require.Len(t, results.operatorDeployResults, 1)
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, results.operatorDeployResults[0].GetStatus())
	})

	t.Run("remote target with localhost endpoint and loopback-only externalIP fails closed", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = constants.DefaultEndpoint
		cfg.Gateway.PublicBaseURL = ""
		results := &mockResultsPublisher{}
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			results,
			deployTestFiles(t),
			nil,
			func(_ context.Context, _ string, _ int, _ string) (operatordeploy.RemoteDeployClient, error) {
				t.Fatal("remote client must not be dialed when only loopback endpoint is available")
				return nil, nil
			},
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return constants.DefaultEndpoint }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-loopback-extip", "worker-1"))
		require.ErrorIs(t, err, constants.ErrOperatorEndpointInvalid)
		require.Len(t, results.operatorDeployResults, 1)
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, results.operatorDeployResults[0].GetStatus())
	})

	t.Run("local target preserves 127.0.0.1", func(t *testing.T) {
		cfg := testutil.NewTestConfig(t)
		cfg.Endpoint = "127.0.0.1"
		var startArgs []string
		svc, err := NewOperatorDeployService(
			cfg,
			testutil.NewTestLogger(),
			&mockResultsPublisher{},
			deployTestFiles(t),
			operatordeploy.LocalTargets{
				constants.LocalhostHostname: {StartFunc: func(_ context.Context, dir, _ string, args []string) (int, error) {
					startArgs = append([]string(nil), args...)
					writeTestDeploymentFingerprints(t, dir, operatordeploy.OperatorArgValue(args, "--deployment-id"))
					return 101, nil
				}},
			},
			nil,
			storagetest.NewTestEventsStore(t),
		)
		require.NoError(t, err)
		svc.externalIP = func() string { return "10.20.30.40" }

		_, err = svc.HandleDeployRequest(t.Context(), deployRequestMessage(t, "exec-local-preserve", constants.LocalhostHostname))
		require.NoError(t, err)
		assert.Contains(t, startArgs, "--endpoint")
		assert.Contains(t, startArgs, "127.0.0.1")
		assert.Contains(t, startArgs, "--"+constants.Flag.AcceptUnrecoverable)
	})
}
