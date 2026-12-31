// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package up

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
)

func TestBuildLocalStackPlan_ProfilesAndPostures(t *testing.T) {
	manifest, err := inference.DefaultModelManifest()
	require.NoError(t, err)

	t.Run("local-16g hybrid consensus spawns isolated tribunal operator", func(t *testing.T) {
		resolved, err := inference.SelectHardwareProfile(manifest, inference.HardwareInfo{
			OS: "linux", Arch: "amd64",
			GPUDetected: true, GPUTotalBytes: 16 << 30, GPUFreeBytes: 15 << 30,
			HostRAMTotalBytes: 32 << 30, EngineBuilt: true,
		}, inference.LocalStackModeHybrid, inference.HardwareProfileAuto)
		require.NoError(t, err)

		plan, err := BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureConsensus,
			ListenHost: "127.0.0.1",
			HTTPSPort:  8443,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.NoError(t, err)

		assert.Equal(t, "localhost", plan.CertMode)
		assert.Equal(t, "127.0.0.1", plan.DialHost)
		assert.True(t, plan.BindTribunal)
		assert.Equal(t, "ztd-arbiter-e2b-v3-Q4_K_M", plan.ArbiterModelID)
		require.Len(t, plan.Operators, 3)
		assert.Equal(t, localStackOperatorRoleData, plan.Operators[0].Role)
		assert.Equal(t, localStackOperatorRoleEngine, plan.Operators[1].Role)
		assert.Equal(t, localStackOperatorRoleTribunal, plan.Operators[2].Role)
		assert.Contains(t, plan.Operators[2].DeployArgs, "--decision-only=true")
	})

	t.Run("local-8g hybrid consensus shares single engine operator", func(t *testing.T) {
		resolved, err := inference.SelectHardwareProfile(manifest, inference.HardwareInfo{
			OS: "linux", Arch: "amd64",
			GPUDetected: true, GPUTotalBytes: 8 << 30, GPUFreeBytes: 7600 << 20,
			HostRAMTotalBytes: 16 << 30, EngineBuilt: true,
		}, inference.LocalStackModeHybrid, inference.HardwareProfileAuto)
		require.NoError(t, err)

		plan, err := BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureConsensus,
			ListenHost: "0.0.0.0",
			HTTPSPort:  9443,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.NoError(t, err)

		assert.Equal(t, "full", plan.CertMode)
		assert.Equal(t, "127.0.0.1", plan.DialHost)
		require.Len(t, plan.Operators, 2)
		assert.Equal(t, localStackOperatorRoleData, plan.Operators[0].Role)
		assert.Equal(t, localStackOperatorRoleEngine, plan.Operators[1].Role)
		assert.Contains(t, plan.Operators[1].DeployArgs, "--decision-model")
	})

	t.Run("local-edge isolates CPU operator from CUDA (INV-MOD-TOPO-03)", func(t *testing.T) {
		resolved, err := inference.SelectHardwareProfile(manifest, inference.HardwareInfo{
			OS: "linux", Arch: "amd64",
			GPUDetected: false, HostRAMTotalBytes: 16 << 30, EngineBuilt: true,
		}, inference.LocalStackModeHybrid, inference.HardwareProfileAuto)
		require.NoError(t, err)

		plan, err := BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureConsensus,
			ListenHost: "127.0.0.1",
			HTTPSPort:  8443,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.NoError(t, err)

		require.Len(t, plan.Operators, 2)
		args := strings.Join(plan.Operators[1].DeployArgs, " ")
		assert.Contains(t, args, "--inference-llamacpp-gpu-layers 0")
		assert.Contains(t, args, "--inference-llamacpp-device none")
	})

	t.Run("skip-models refuses consensus posture fail-closed", func(t *testing.T) {
		resolved, err := inference.SelectHardwareProfile(manifest, inference.HardwareInfo{EngineBuilt: true}, inference.LocalStackModeHybrid, inference.HardwareProfileLocalEdge)
		require.NoError(t, err)

		_, err = BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureConsensus,
			HTTPSPort:  8443,
			SkipModels: true,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.ErrorIs(t, err, constants.ErrLocalStackInvalid)
	})
}

func TestUpAndDown_OrchestratesFullLifecycleAndPersistsState(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	var calls [][]string

	deps := upDeps{
		newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
		loadManifest: inference.DefaultModelManifest,
		probeHardware: func(string) inference.HardwareInfo {
			return inference.HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 16 << 30, GPUFreeBytes: 15 << 30,
				HostRAMTotalBytes: 32 << 30, EngineBuilt: true,
			}
		},
		stageModels: func(_ context.Context, _ fs.RuntimeFileService, _ *inference.ModelManifest, opts inference.StageModelPackOptions) ([]inference.StageModelResult, error) {
			out := make([]inference.StageModelResult, 0, len(opts.Artifacts))
			for _, a := range opts.Artifacts {
				out = append(out, inference.StageModelResult{
					ArtifactID: a.ID,
					RelPath:    inference.LocalModelRelPath(a),
					SizeBytes:  a.SizeBytes,
					SHA256:     a.SHA256,
					Skipped:    true,
					Source:     "local-store",
				})
			}
			return out, nil
		},
		readOpDeployState: func(_ context.Context, opDir string) (*models.OperatorDeploymentState, error) {
			switch {
			case strings.HasSuffix(opDir, localDataOperatorDirname):
				return &models.OperatorDeploymentState{OperatorSessionID: "sess-data"}, nil
			case strings.HasSuffix(opDir, localEngineOperatorDirname):
				return &models.OperatorDeploymentState{OperatorSessionID: "sess-engine"}, nil
			case strings.HasSuffix(opDir, localTribunalOperatorDirname):
				return &models.OperatorDeploymentState{OperatorSessionID: "sess-tribunal"}, nil
			default:
				return nil, fmt.Errorf("unexpected op dir %s", opDir)
			}
		},
		runZTD: func(_ context.Context, _ string, args ...string) (string, string, error) {
			calls = append(calls, append([]string(nil), args...))
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "operator list") {
				return `{"operators":[` +
					`{"operator_id":"op-data-id","operator_session_id":"sess-data","status":"active"},` +
					`{"operator_id":"op-engine-id","operator_session_id":"sess-engine","status":"active"},` +
					`{"operator_id":"op-tribunal-id","operator_session_id":"sess-tribunal","status":"active"}` +
					`]}`, "", nil
			}
			if strings.Contains(joined, "consensus enroll tribunal") {
				return "Tribunal consensus bound", "", nil
			}
			return "ok", "", nil
		},
		now: func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
	}

	// Execute `ztd --json up --https-port 18443`
	var out bytes.Buffer
	upCmd := upCmdWithDeps(deps)
	root := cmdtest.GlobalJSONRoot(t, upCmd)
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"up", "--https-port", "18443"})
	require.NoError(t, root.Execute())

	var state LocalStackState
	require.NoError(t, json.Unmarshal(out.Bytes(), &state))
	assert.Equal(t, inference.HardwareProfileLocal16G, state.ProfileID)
	assert.Equal(t, constants.PostureConsensus, state.Posture)
	assert.Equal(t, 18443, state.HTTPSPort)
	assert.True(t, state.TribunalBound)
	assert.Equal(t, "op-tribunal-id", state.TribunalOperator)
	assert.Len(t, state.Operators, 3)

	// Verify Tribunal enrolled against the isolated op-tribunal-id (not engine).
	var sawFreeze, sawTribunal bool
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if strings.Contains(joined, "eval models freeze") {
			sawFreeze = true
			assert.Contains(t, joined, "--inference-session sess-engine")
		}
		if strings.Contains(joined, "consensus enroll tribunal") {
			sawTribunal = true
			assert.Contains(t, joined, "--inference-operator op-tribunal-id")
			assert.Contains(t, joined, "--model ztd-arbiter-e2b-v3-Q4_K_M")
		}
	}
	assert.True(t, sawFreeze)
	assert.True(t, sawTribunal)

	// Verify state persisted via RuntimeFileService.
	persisted, err := ReadLocalStackState(context.Background(), fileSvc)
	require.NoError(t, err)
	require.NotNil(t, persisted)
	assert.Equal(t, state.HTTPSPort, persisted.HTTPSPort)

	// Execute `ztd --json down` and verify reverse teardown order + state removal.
	calls = nil
	out.Reset()
	downCmd := downCmdWithDeps(deps)
	downRoot := cmdtest.GlobalJSONRoot(t, downCmd)
	downRoot.SetOut(&out)
	downRoot.SetErr(&out)
	downRoot.SetArgs([]string{"down"})
	require.NoError(t, downRoot.Execute())

	var downRes downOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &downRes))
	assert.Equal(t, []string{"sess-tribunal", "sess-engine", "sess-data"}, downRes.StoppedOperators)
	assert.True(t, downRes.GatewayStopped)
	assert.True(t, downRes.StateCleared)

	afterDown, err := ReadLocalStackState(context.Background(), fileSvc)
	require.NoError(t, err)
	assert.Nil(t, afterDown)
}

func TestUp_OfflineMissingModelsFailsClosedAndRollbackStopsStartedResources(t *testing.T) {
	t.Run("offline missing models never starts gateway", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		ztdCalled := false
		deps := upDeps{
			newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
			loadManifest: inference.DefaultModelManifest,
			probeHardware: func(string) inference.HardwareInfo {
				return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 16 << 30, EngineBuilt: true}
			},
			verifyModels: inference.VerifyLocalModels,
			runZTD: func(context.Context, string, ...string) (string, string, error) {
				ztdCalled = true
				return "", "", nil
			},
		}
		cmd := upCmdWithDeps(deps)
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--offline"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrModelOfflineMissing)
		assert.False(t, ztdCalled, "gateway must not start when offline models are missing")
	})

	t.Run("mid-boot failure rolls back operators and gateway", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		var rolledBack []string
		deps := upDeps{
			newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
			loadManifest: inference.DefaultModelManifest,
			probeHardware: func(string) inference.HardwareInfo {
				return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 16 << 30, EngineBuilt: true}
			},
			stageModels: func(_ context.Context, _ fs.RuntimeFileService, _ *inference.ModelManifest, opts inference.StageModelPackOptions) ([]inference.StageModelResult, error) {
				return []inference.StageModelResult{{ArtifactID: opts.Artifacts[0].ID, SHA256: opts.Artifacts[0].SHA256}}, nil
			},
			readOpDeployState: func(_ context.Context, opDir string) (*models.OperatorDeploymentState, error) {
				if strings.HasSuffix(opDir, localDataOperatorDirname) {
					return &models.OperatorDeploymentState{OperatorSessionID: "sess-data"}, nil
				}
				return &models.OperatorDeploymentState{OperatorSessionID: "sess-engine"}, nil
			},
			runZTD: func(_ context.Context, _ string, args ...string) (string, string, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "operator list"):
					return `{"operators":[{"operator_id":"op-data","operator_session_id":"sess-data"},{"operator_id":"op-engine","operator_session_id":"sess-engine"}]}`, "", nil
				case strings.Contains(joined, "consensus enroll tribunal"):
					return "", "tribunal boom", fmt.Errorf("tribunal boom")
				case strings.Contains(joined, "operator stop") || strings.Contains(joined, "gw stop"):
					rolledBack = append(rolledBack, joined)
					return "stopped", "", nil
				default:
					return "ok", "", nil
				}
			},
			now: time.Now,
		}
		cmd := upCmdWithDeps(deps)
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		err := cmd.Execute()
		require.Error(t, err)
		require.Len(t, rolledBack, 3, "expected rollback of engine, data, and gateway: %v", rolledBack)
		assert.Contains(t, rolledBack[0], "operator stop sess-engine")
		assert.Contains(t, rolledBack[1], "operator stop sess-data")
		assert.Contains(t, rolledBack[2], "gw stop")
	})
}
