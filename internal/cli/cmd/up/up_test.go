// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package up

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/testutil"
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
		assert.Equal(t, "ztd-arbiter-e2b-v4-Q4_K_M", plan.ArbiterModelID)
		require.Len(t, plan.Operators, 3)
		assert.Equal(t, localStackOperatorRoleData, plan.Operators[0].Role)
		assert.Equal(t, localStackOperatorRoleEngine, plan.Operators[1].Role)
		assert.Equal(t, localStackOperatorRoleTribunal, plan.Operators[2].Role)
		tribJoined := strings.Join(plan.Operators[2].DeployArgs, " ")
		assert.Contains(t, tribJoined, "--decision-only=true")
		assert.Contains(t, tribJoined, "--inference-llamacpp-ctx-size 8192")
		assert.Equal(t, "https://localhost:8443/console/", plan.Endpoints.ConsoleURL)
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

	t.Run("ConsoleURL and listen-host validation", func(t *testing.T) {
		resolved, err := inference.SelectHardwareProfile(manifest, inference.HardwareInfo{EngineBuilt: true}, inference.LocalStackModeHybrid, inference.HardwareProfileLocalEdge)
		require.NoError(t, err)

		lanPlan, err := BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureDoctrine,
			ListenHost: "10.0.0.5",
			HTTPSPort:  9443,
			SkipModels: true,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.NoError(t, err)
		assert.Equal(t, "https://10.0.0.5:9443/console/", lanPlan.Endpoints.ConsoleURL)

		wildcardPlan, err := BuildLocalStackPlan(LocalStackOptions{
			Mode:       inference.LocalStackModeHybrid,
			Posture:    constants.PostureDoctrine,
			ListenHost: "0.0.0.0",
			HTTPSPort:  9443,
			SkipModels: true,
		}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
		require.NoError(t, err)
		assert.Equal(t, "https://localhost:9443/console/", wildcardPlan.Endpoints.ConsoleURL)

		for _, badHost := range []string{"127.0.0.1:8443", "gw.example:8443", "-evil", "bad host", "bad/host", "[::1]"} {
			_, err := BuildLocalStackPlan(LocalStackOptions{
				Mode:       inference.LocalStackModeHybrid,
				Posture:    constants.PostureDoctrine,
				ListenHost: badHost,
				HTTPSPort:  8443,
				SkipModels: true,
			}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
			require.ErrorIs(t, err, constants.ErrLocalStackInvalid, "listenHost=%q must be rejected", badHost)
		}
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
				policy := models.ConsensusPolicy{
					ID:       string(constants.DocIDConsensusBinding),
					Provider: string(constants.ConsensusProviderTribunal),
					Enabled:  true,
				}
				raw, _ := json.Marshal(policy)
				return string(raw), "", nil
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
			assert.Contains(t, joined, "--json")
			assert.Contains(t, joined, "--inference-operator op-tribunal-id")
			assert.Contains(t, joined, "--model ztd-arbiter-e2b-v4-Q4_K_M")
			assert.Contains(t, joined, "--vote-threshold 0.7")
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

func TestUp_OnlineBundleFailsClosedOnIntegrityErrors(t *testing.T) {
	t.Run("digest mismatch propagates without falling through to network", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		stageCalled := false
		deps := upDeps{
			newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
			loadManifest: inference.DefaultModelManifest,
			probeHardware: func(string) inference.HardwareInfo {
				return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 16 << 30, EngineBuilt: true}
			},
			importBundle: func(context.Context, fs.RuntimeFileService, *inference.ModelManifest, inference.ImportModelBundleOptions) ([]inference.StageModelResult, error) {
				return nil, fmt.Errorf("corrupt bundle: %w", constants.ErrModelDigestMismatch)
			},
			stageModels: func(context.Context, fs.RuntimeFileService, *inference.ModelManifest, inference.StageModelPackOptions) ([]inference.StageModelResult, error) {
				stageCalled = true
				return nil, nil
			},
		}
		cmd := upCmdWithDeps(deps)
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--bundle", "/fake/corrupt.tar.gz"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrModelDigestMismatch)
		assert.False(t, stageCalled, "corrupt bundle in online mode must never fall through to StageModelPack")
	})

	t.Run("partial bundle missing artifact falls through to StageModelPack", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		manifest, err := inference.DefaultModelManifest()
		require.NoError(t, err)
		artifacts, err := manifest.ArtifactsForProfile(inference.HardwareProfileLocalEdge, inference.LocalStackModeHybrid)
		require.NoError(t, err)

		stageCalled := false
		deps := upDeps{
			importBundle: func(context.Context, fs.RuntimeFileService, *inference.ModelManifest, inference.ImportModelBundleOptions) ([]inference.StageModelResult, error) {
				return nil, fmt.Errorf("missing second model: %w", constants.ErrModelOfflineMissing)
			},
			stageModels: func(_ context.Context, _ fs.RuntimeFileService, _ *inference.ModelManifest, opts inference.StageModelPackOptions) ([]inference.StageModelResult, error) {
				stageCalled = true
				return []inference.StageModelResult{{ArtifactID: opts.Artifacts[0].ID, SHA256: opts.Artifacts[0].SHA256}}, nil
			},
		}
		res, err := prepareLocalStackModels(context.Background(), fileSvc, manifest, deps, LocalStackOptions{BundlePath: "/fake/partial"}, artifacts, func(string, ...any) {})
		require.NoError(t, err)
		assert.True(t, stageCalled)
		assert.Len(t, res, 1)
	})
}

func TestParseTribunalEnrollOutput_TypedJSONDecoding(t *testing.T) {
	t.Run("L3 suspension decoded cleanly even with preceding enrollment lines", func(t *testing.T) {
		susp := models.PlatformEnrollmentL3SuspensionResponse{
			Status:      models.PlatformEnrollmentStatusL3Required,
			Posture:     constants.PostureNotary,
			TxHash:      "tx-123",
			ApprovalURL: "https://localhost:8443/approve/tx-123",
		}
		raw, err := json.MarshalIndent(susp, "", "  ")
		require.NoError(t, err)
		stdout := "Enrolling tribunal member 1...\n" + string(raw) + "\n"

		bound, gotSusp, err := parseTribunalEnrollOutput(stdout)
		require.NoError(t, err)
		assert.False(t, bound)
		require.NotNil(t, gotSusp)
		assert.Equal(t, susp.ApprovalURL, gotSusp.ApprovalURL)
		assert.Equal(t, susp.TxHash, gotSusp.TxHash)
	})

	t.Run("bound ConsensusPolicy decoded cleanly", func(t *testing.T) {
		policy := models.ConsensusPolicy{
			ID:       string(constants.DocIDConsensusBinding),
			Provider: string(constants.ConsensusProviderTribunal),
			Enabled:  true,
		}
		raw, err := json.Marshal(policy)
		require.NoError(t, err)

		bound, gotSusp, err := parseTribunalEnrollOutput(string(raw))
		require.NoError(t, err)
		assert.True(t, bound)
		assert.Nil(t, gotSusp)
	})

	t.Run("non-JSON or unrelated payload fails closed", func(t *testing.T) {
		_, _, err := parseTribunalEnrollOutput("Tribunal consensus bound")
		require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
	})
}

func TestExecuteDown_GraceValidationFailurePreservesStateAndEmptyStateClearedFalse(t *testing.T) {
	t.Run("negative grace rejected fail-closed", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		deps := upDeps{newFileSvc: cmdtest.FileSvcFactoryFor(fileSvc)}
		cmd := downCmdWithDeps(deps)
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--grace", "-1s"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrLocalStackInvalid)
	})

	t.Run("failed stop preserves local-stack.json and returns error", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		require.NoError(t, WriteLocalStackState(context.Background(), fileSvc, LocalStackState{
			SchemaVersion: localStackStateSchemaVersion,
			DialHost:      "127.0.0.1",
			HTTPSPort:     8443,
			Operators: []RunningOperatorState{
				{Role: localStackOperatorRoleData, OperatorID: "op-1", OperatorSessionID: "sess-1"},
			},
		}))
		deps := upDeps{
			newFileSvc: cmdtest.FileSvcFactoryFor(fileSvc),
			runZTD: func(_ context.Context, _ string, args ...string) (string, string, error) {
				if strings.Contains(strings.Join(args, " "), "operator stop") {
					return "", "stop failed", fmt.Errorf("stop failed")
				}
				return "ok", "", nil
			},
		}
		var out, errOut bytes.Buffer
		downCmd := downCmdWithDeps(deps)
		root := cmdtest.GlobalJSONRoot(t, downCmd)
		root.SilenceUsage = true
		root.SilenceErrors = true
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs([]string{"down"})
		err := root.Execute()
		require.Error(t, err)

		var res downOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &res))
		assert.False(t, res.StateCleared)
		assert.True(t, res.GatewayStopped)

		persisted, readErr := ReadLocalStackState(context.Background(), fileSvc)
		require.NoError(t, readErr)
		require.NotNil(t, persisted, "local-stack.json must remain on disk when a targeted stop fails")
	})

	t.Run("missing state reports StateCleared false when teardown succeeds", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		deps := upDeps{
			newFileSvc: cmdtest.FileSvcFactoryFor(fileSvc),
			runZTD: func(context.Context, string, ...string) (string, string, error) {
				return "ok", "", nil
			},
		}
		var out, errOut bytes.Buffer
		downCmd := downCmdWithDeps(deps)
		root := cmdtest.GlobalJSONRoot(t, downCmd)
		root.SilenceUsage = true
		root.SilenceErrors = true
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs([]string{"down"})
		require.NoError(t, root.Execute())

		var res downOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &res))
		assert.False(t, res.StateCleared)
		assert.True(t, res.GatewayStopped)
	})
}

func TestRenderUpBanner_HybridBYOSageVsSovereign(t *testing.T) {
	t.Run("hybrid default displays BYO-Sage guidance", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := UpCmd()
		cmd.SetOut(&buf)
		renderUpBanner(cmd, LocalStackState{
			Mode:      inference.LocalStackModeHybrid,
			Posture:   constants.PostureConsensus,
			ProfileID: inference.HardwareProfileLocalEdge,
			Endpoints: LocalStackEndpoints{
				GatewayURL: "https://localhost:8443",
				ConsoleURL: "https://localhost:8443/console/",
			},
		})
		out := buf.String()
		assert.Contains(t, out, "BYO Frontier or Ultra-Lite Primary")
		assert.Contains(t, out, "--mode sovereign")
	})

	t.Run("sovereign opt-in displays local air-gapped Sage", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := UpCmd()
		cmd.SetOut(&buf)
		renderUpBanner(cmd, LocalStackState{
			Mode:      inference.LocalStackModeSovereign,
			Posture:   constants.PostureConsensus,
			ProfileID: inference.HardwareProfileLocal16G,
		})
		out := buf.String()
		assert.Contains(t, out, "local air-gapped Sovereign Sage")
	})
}

func TestBuildLocalStackPlan_PolicyGuardOptions(t *testing.T) {
	manifest, err := inference.DefaultModelManifest()
	require.NoError(t, err)
	resolved, err := inference.SelectHardwareProfile(
		manifest,
		inference.HardwareInfo{EngineBuilt: true},
		inference.LocalStackModeHybrid,
		inference.HardwareProfileLocalEdge,
	)
	require.NoError(t, err)

	cases := []struct {
		name           string
		profile        string
		bundlePath     string
		wantErr        error
		wantArgs       []string
		wantAbsentArgs []string
	}{
		{
			name:           "neither profile nor bundle omits policy guard flags",
			wantAbsentArgs: []string{"--policy-guard", "--policy-guard-profile", "--policy-bundle"},
		},
		{
			name:           "strict profile emits policy-guard and profile flags",
			profile:        "strict",
			wantArgs:       []string{"--policy-guard", "--policy-guard-profile", "strict"},
			wantAbsentArgs: []string{"--policy-bundle"},
		},
		{
			name:           "devops profile emits policy-guard and profile flags",
			profile:        "devops",
			wantArgs:       []string{"--policy-guard", "--policy-guard-profile", "devops"},
			wantAbsentArgs: []string{"--policy-bundle"},
		},
		{
			name:           "policy bundle path emits policy-guard and bundle flags",
			bundlePath:     "/etc/ztd/custom-policy.json",
			wantArgs:       []string{"--policy-guard", "--policy-bundle", "/etc/ztd/custom-policy.json"},
			wantAbsentArgs: []string{"--policy-guard-profile"},
		},
		{
			name:       "profile and bundle path are mutually exclusive",
			profile:    "devops",
			bundlePath: "/etc/ztd/custom-policy.json",
			wantErr:    constants.ErrPolicyBundleInvalid,
		},
		{
			name:    "invalid profile name fails closed",
			profile: "nonexistent-profile",
			wantErr: constants.ErrPolicyBundleInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, planErr := BuildLocalStackPlan(LocalStackOptions{
				Mode:               inference.LocalStackModeHybrid,
				Posture:            constants.PostureDoctrine,
				ListenHost:         "127.0.0.1",
				HTTPSPort:          8443,
				SkipModels:         true,
				PolicyGuardProfile: tc.profile,
				PolicyBundlePath:   tc.bundlePath,
			}, resolved, "/runtime/.ztd/models", "/runtime/.ztd/operators")
			if tc.wantErr != nil {
				require.ErrorIs(t, planErr, tc.wantErr)
				return
			}
			require.NoError(t, planErr)
			if len(tc.wantArgs) > 0 {
				assert.Contains(t, strings.Join(plan.GatewayStartArgs, " "), strings.Join(tc.wantArgs, " "))
			}
			for _, absent := range tc.wantAbsentArgs {
				assert.NotContains(t, plan.GatewayStartArgs, absent)
			}
		})
	}
}

func TestUp_PolicyBundleCanonicalizesAndValidatesBeforeModelStaging(t *testing.T) {
	bundleDir := testutil.TempDir(t)
	workDir := testutil.TempDir(t)

	rawBundle, err := json.Marshal(governance.DevOpsWorkspacePolicyBundle())
	require.NoError(t, err)
	validBundleAbs := filepath.Join(bundleDir, "policy.json")
	require.NoError(t, os.WriteFile(validBundleAbs, rawBundle, constants.PermFilePrivate))

	corruptBundleAbs := filepath.Join(bundleDir, "corrupt.json")
	require.NoError(t, os.WriteFile(corruptBundleAbs, []byte(`{"version":"v1","name":"n","bogus":true}`), constants.PermFilePrivate))

	t.Run("relative policy-bundle is canonicalized before invoking gw start under --working-dir", func(t *testing.T) {
		fileSvc, _ := cmdtest.NewCmdTestEnv(t)
		var capturedGWArgs []string
		deps := upDeps{
			newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
			loadManifest: inference.DefaultModelManifest,
			probeHardware: func(string) inference.HardwareInfo {
				return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 16 << 30, EngineBuilt: true}
			},
			readOpDeployState: func(context.Context, string) (*models.OperatorDeploymentState, error) {
				return &models.OperatorDeploymentState{OperatorSessionID: "sess-data"}, nil
			},
			runZTD: func(_ context.Context, _ string, args ...string) (string, string, error) {
				joined := strings.Join(args, " ")
				if strings.HasPrefix(joined, "gw start") {
					capturedGWArgs = append([]string(nil), args...)
				}
				if strings.Contains(joined, "operator list") {
					return `{"operators":[{"operator_id":"op-data","operator_session_id":"sess-data","status":"active"}]}`, "", nil
				}
				return "ok", "", nil
			},
			now: time.Now,
		}

		t.Chdir(bundleDir)
		cmd := upCmdWithDeps(deps)
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{
			"--posture", "doctrine",
			"--skip-models",
			"--working-dir", workDir,
			"--policy-bundle", "policy.json",
		})
		require.NoError(t, cmd.Execute())
		assert.Contains(t, strings.Join(capturedGWArgs, " "), "--policy-guard --policy-bundle "+validBundleAbs)
	})

	failCases := []struct {
		name string
		args []string
	}{
		{
			name: "missing policy-bundle fails before model staging",
			args: []string{"--policy-bundle", filepath.Join(bundleDir, "missing.json")},
		},
		{
			name: "corrupt policy-bundle fails before model staging",
			args: []string{"--policy-bundle", corruptBundleAbs},
		},
		{
			name: "invalid policy-guard-profile fails before model staging",
			args: []string{"--policy-guard-profile", "unknown"},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			fileSvc, _ := cmdtest.NewCmdTestEnv(t)
			stageCalled := false
			ztdCalled := false
			deps := upDeps{
				newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
				loadManifest: inference.DefaultModelManifest,
				probeHardware: func(string) inference.HardwareInfo {
					return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 16 << 30, EngineBuilt: true}
				},
				stageModels: func(context.Context, fs.RuntimeFileService, *inference.ModelManifest, inference.StageModelPackOptions) ([]inference.StageModelResult, error) {
					stageCalled = true
					return nil, nil
				},
				runZTD: func(context.Context, string, ...string) (string, string, error) {
					ztdCalled = true
					return "", "", nil
				},
			}
			cmd := upCmdWithDeps(deps)
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)
			assert.False(t, stageCalled, "model staging must not run when policy guard config is invalid")
			assert.False(t, ztdCalled, "gateway must not start when policy guard config is invalid")
		})
	}
}
