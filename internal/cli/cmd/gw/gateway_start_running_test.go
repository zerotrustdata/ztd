// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gw

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// markGatewayRunning points the Gateway PID file at the live test process so
// OperatorStatus reports a running Gateway.
func markGatewayRunning(t *testing.T, fileSvc fs.RuntimeFileService) string {
	t.Helper()
	pid := strconv.Itoa(os.Getpid())
	pidRelPath := filepath.Join(constants.PidDirname, constants.OperatorPIDFilename)
	require.NoError(t, fileSvc.WriteFile(context.Background(), pidRelPath, []byte(pid), constants.PermFilePrivate))
	return pid
}

func runGatewayStart(t *testing.T, fileSvc fs.RuntimeFileService, cfg *cliconfig.Config, args ...string) (string, error) {
	t.Helper()
	cmd := gatewayStartCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), cmdtest.FileSvcFactoryFor(fileSvc), nil)
	cmd.SetArgs(args)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.Execute()
	return buf.String(), err
}

func writeRunningProfile(t *testing.T, fileSvc fs.RuntimeFileService, capabilities constants.OperatorCapabilities) {
	t.Helper()
	require.NoError(t, serve.WriteLaunchProfile(fileSvc, serve.GatewayConfig{
		OperatorCapabilities: capabilities,
		Posture:              constants.PostureDoctrine,
		HTTPSPort:            constants.Ports.OperatorHttps,
		ListenHost:           constants.LocalhostIP,
		LogLevel:             "info",
	}))
}

func TestGatewayStart_RunningWithoutExplicitFlagsReusesGateway(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	markGatewayRunning(t, fileSvc)
	writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

	out, err := runGatewayStart(t, fileSvc, cfg)
	require.NoError(t, err)
	assert.Contains(t, out, "already running")
	assert.NotContains(t, out, "Detected network identity")
}

func TestGatewayStart_RunningWithMatchingFlagsReusesGateway(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	markGatewayRunning(t, fileSvc)
	writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference})

	// Capability order does not count as a difference.
	out, err := runGatewayStart(t, fileSvc, cfg, "--capabilities", "inference,data", "--posture", "doctrine", "--listen-host", constants.LocalhostIP)
	require.NoError(t, err)
	assert.Contains(t, out, "already running")
}

func TestGatewayStart_RunningWithDifferentCapabilitiesFails(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	pid := markGatewayRunning(t, fileSvc)
	writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

	out, err := runGatewayStart(t, fileSvc, cfg, "--capabilities", "data,inference,observer")
	require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
	assert.Contains(t, out, "--capabilities")
	assert.Contains(t, out, "current:  data")
	assert.Contains(t, out, "proposed: data,inference,observer")
	assert.Contains(t, out, "gw stop")

	// The running Gateway is left untouched.
	pidData, readErr := fileSvc.ReadFile(context.Background(), filepath.Join(constants.PidDirname, constants.OperatorPIDFilename))
	require.NoError(t, readErr)
	assert.Equal(t, pid, string(pidData))
}

func TestGatewayStart_RunningWithDifferentListenHostFails(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	markGatewayRunning(t, fileSvc)
	writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

	out, err := runGatewayStart(t, fileSvc, cfg, "--listen-host", "0.0.0.0")
	require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
	assert.Contains(t, out, "--listen-host")
}

func TestGatewayStart_RunningWithoutProfileRejectsExplicitFlags(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	markGatewayRunning(t, fileSvc)

	out, err := runGatewayStart(t, fileSvc, cfg, "--cors-origin", "https://new-origin.lovable.app")
	require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
	require.ErrorIs(t, err, constants.ErrLaunchProfileMissing)
	assert.Contains(t, out, "--cors-origin")
}

func TestGatewayStart_RunningWithDifferentEnvOllamaEndpointFails(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	markGatewayRunning(t, fileSvc)
	writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

	// ZTD_OLLAMA_ENDPOINT (exported or loaded from .env) supplies the flag, so
	// a changed value is a requested difference even with no flag on the line.
	t.Setenv(string(constants.EnvVar.OllamaEndpoint), "http://192.0.2.10:11434")
	out, err := runGatewayStart(t, fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
	assert.Contains(t, out, "--inference-ollama-endpoint")
	assert.Contains(t, out, "proposed: http://192.0.2.10:11434")
}

// The managed router's tuning is fixed at startup, so a running Gateway is
// never silently reused with different llama.cpp tuning.
func TestGatewayStart_RunningWithDifferentLlamaCppTuningFails(t *testing.T) {
	for _, flag := range [][]string{
		{"--inference-llamacpp-ctx-size", "65536"},
		{"--inference-llamacpp-gpu-layers", "all"},
		{"--inference-llamacpp-parallel", "1"},
		{"--inference-llamacpp-device", "CUDA0"},
	} {
		fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
		markGatewayRunning(t, fileSvc)
		writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

		out, err := runGatewayStart(t, fileSvc, cfg, flag...)
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning, flag[0])
		assert.Contains(t, out, flag[0])
		assert.Contains(t, out, "proposed: "+flag[1])
	}
}

func writeTestPolicyBundle(t *testing.T, dir, name string, bundle governance.PolicyBundle) string {
	t.Helper()
	raw, err := json.Marshal(bundle)
	require.NoError(t, err)
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, raw, constants.PermFilePrivate))
	return p
}

func TestGatewayStart_RunningWithDoctrineAndPolicyGuardSettings(t *testing.T) {
	bundleDir := testutil.TempDir(t)
	bundleA := writeTestPolicyBundle(t, bundleDir, "bundle-a.json", governance.DefaultZeroTrustIPIPolicyBundle())
	bundleB := writeTestPolicyBundle(t, bundleDir, "bundle-b.json", governance.DevOpsWorkspacePolicyBundle())

	t.Run("doctrine-dir matching reuses and mismatch fails closed", func(t *testing.T) {
		fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
		markGatewayRunning(t, fileSvc)
		require.NoError(t, serve.WriteLaunchProfile(fileSvc, serve.GatewayConfig{
			OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityData},
			Posture:              constants.PostureDoctrine,
			HTTPSPort:            constants.Ports.OperatorHttps,
			ListenHost:           constants.LocalhostIP,
			LogLevel:             "info",
			DoctrineDir:          "/etc/ztd/doctrine-a",
		}))

		out, err := runGatewayStart(t, fileSvc, cfg, "--doctrine-dir", "/etc/ztd/doctrine-a")
		require.NoError(t, err)
		assert.Contains(t, out, "already running")

		out, err = runGatewayStart(t, fileSvc, cfg, "--doctrine-dir", "/etc/ztd/doctrine-b")
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--doctrine-dir")
	})

	t.Run("policy-guard default strict profile normalizes cleanly and detects mismatches", func(t *testing.T) {
		fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
		markGatewayRunning(t, fileSvc)
		require.NoError(t, serve.WriteLaunchProfile(fileSvc, serve.GatewayConfig{
			OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityData},
			Posture:              constants.PostureDoctrine,
			HTTPSPort:            constants.Ports.OperatorHttps,
			ListenHost:           constants.LocalhostIP,
			LogLevel:             "info",
			PolicyGuardEnabled:   true,
			PolicyGuardProfile:   "", // implicit strict default
		}))

		// Implicit default matches explicit strict profile.
		out, err := runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-guard-profile", "strict")
		require.NoError(t, err)
		assert.Contains(t, out, "already running")

		// Switching profile to devops fails closed.
		out, err = runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-guard-profile", "devops")
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-guard-profile")
		assert.Contains(t, out, "current:  strict")
		assert.Contains(t, out, "proposed: devops")

		// Switching from profile to file-backed bundle fails closed.
		out, err = runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-bundle", bundleA)
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-bundle")

		// Disabling policy-guard fails closed.
		out, err = runGatewayStart(t, fileSvc, cfg, "--policy-guard=false")
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-guard")
	})

	t.Run("policy-guard disabled running rejects enabling policy-guard", func(t *testing.T) {
		fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
		markGatewayRunning(t, fileSvc)
		writeRunningProfile(t, fileSvc, constants.OperatorCapabilities{constants.OperatorCapabilityData})

		out, err := runGatewayStart(t, fileSvc, cfg, "--policy-guard")
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-guard")
	})

	t.Run("policy-bundle matching reuses and different bundle or profile fails closed", func(t *testing.T) {
		fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
		markGatewayRunning(t, fileSvc)
		require.NoError(t, serve.WriteLaunchProfile(fileSvc, serve.GatewayConfig{
			OperatorCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityData},
			Posture:               constants.PostureDoctrine,
			HTTPSPort:             constants.Ports.OperatorHttps,
			ListenHost:            constants.LocalhostIP,
			LogLevel:              "info",
			PolicyGuardEnabled:    true,
			PolicyGuardBundlePath: bundleA,
		}))

		out, err := runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-bundle", bundleA)
		require.NoError(t, err)
		assert.Contains(t, out, "already running")

		out, err = runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-bundle", bundleB)
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-bundle")

		// Running with a file-backed bundle must NOT falsely match --policy-guard-profile strict.
		out, err = runGatewayStart(t, fileSvc, cfg, "--policy-guard", "--policy-guard-profile", "strict")
		require.ErrorIs(t, err, constants.ErrGatewayAlreadyRunning)
		assert.Contains(t, out, "--policy-guard-profile")
	})
}

func TestGatewayStart_PolicyGuardValidationFailsClosed(t *testing.T) {
	bundleDir := testutil.TempDir(t)
	validBundle := writeTestPolicyBundle(t, bundleDir, "valid.json", governance.DevOpsWorkspacePolicyBundle())

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "profile without policy-guard fails closed",
			args: []string{"--policy-guard-profile", "devops"},
		},
		{
			name: "bundle without policy-guard fails closed",
			args: []string{"--policy-bundle", validBundle},
		},
		{
			name: "both profile and bundle fail closed",
			args: []string{"--policy-guard", "--policy-guard-profile", "devops", "--policy-bundle", validBundle},
		},
		{
			name: "unknown profile fails closed",
			args: []string{"--policy-guard", "--policy-guard-profile", "nonexistent"},
		},
		{
			name: "missing bundle file fails closed",
			args: []string{"--policy-guard", "--policy-bundle", filepath.Join(bundleDir, "missing.json")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
			_, err := runGatewayStart(t, fileSvc, cfg, tc.args...)
			require.ErrorIs(t, err, constants.ErrPolicyBundleInvalid)
		})
	}
}
