// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatordeploy

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestValidateHostnames(t *testing.T) {
	tests := []struct {
		name      string
		hostnames []string
		err       error
		reason    string
	}{
		{name: "plain host", hostnames: []string{"app-03"}},
		{name: "user at host", hostnames: []string{"deploy@app-03"}},
		{name: "host and port", hostnames: []string{"app-03:2222"}},
		{name: "bracketed IPv6", hostnames: []string{"[2001:db8::1]"}},
		{name: "bracketed IPv6 with user and port", hostnames: []string{"deploy@[2001:db8::1]:2222"}},
		{name: "several hosts", hostnames: []string{"app-01", "app-02", "localhost"}},
		{name: "empty list", hostnames: nil, err: constants.ErrMCPValidateHostnamesEmpty},
		{name: "empty hostname", hostnames: []string{""}, err: constants.ErrMCPValidateHostnameEmpty},
		{name: "leading space", hostnames: []string{" app"}, err: constants.ErrMCPValidateHostnameWhitespace},
		{name: "inner space", hostnames: []string{"app 03"}, err: constants.ErrMCPValidateHostnameWhitespace},
		{name: "newline", hostnames: []string{"app\n03"}, err: constants.ErrMCPValidateHostnameWhitespace},
		{name: "tab", hostnames: []string{"app\t03"}, err: constants.ErrMCPValidateHostnameWhitespace},
		{name: "control character", hostnames: []string{"app\x1b03"}, err: constants.ErrMCPValidateHostnameWhitespace},
		{name: "null byte", hostnames: []string{"app\x0003"}, err: constants.ErrMCPValidateHostnameNullBytes},
		{name: "leading dash", hostnames: []string{"-oProxyCommand=x"}, err: constants.ErrMCPValidateHostnameDangerousChar, reason: "must not start with '-'"},
		{name: "parent traversal", hostnames: []string{"app/../etc"}, err: constants.ErrMCPValidateHostnameDangerousChar, reason: "parent directory traversal"},
		{name: "semicolon", hostnames: []string{"app;id"}, err: constants.ErrMCPValidateHostnameDangerousChar, reason: `";"`},
		{name: "dollar", hostnames: []string{"$(id)"}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "backtick", hostnames: []string{"app`id`"}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "pipe", hostnames: []string{"app|id"}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "brace", hostnames: []string{"app{a,b}"}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "quote", hostnames: []string{`app"`}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "glob", hostnames: []string{"app*"}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "backslash", hostnames: []string{`app\x`}, err: constants.ErrMCPValidateHostnameDangerousChar},
		{name: "duplicate", hostnames: []string{"app-01", "app-01"}, err: constants.ErrOperatorDeployHostnameDuplicate},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateHostnames(test.hostnames)
			if test.err == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, test.err)
			if test.reason != "" {
				assert.Contains(t, err.Error(), test.reason)
			}
		})
	}
}

func TestLocalOperatorsDir(t *testing.T) {
	root := testutil.TempDir(t)
	files, err := fs.NewRuntimeFileService(root, testutil.NewTestLogger())
	require.NoError(t, err)

	dir, err := LocalOperatorsDir(t.Context(), files)
	require.NoError(t, err)
	assert.Equal(t, files.Resolve(constants.OperatorsDirname), dir)
	assert.True(t, strings.HasPrefix(dir, root), "the base directory is under the runtime root, never the home directory")
	info, err := files.Stat(t.Context(), constants.OperatorsDirname)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestDeployDeadline(t *testing.T) {
	assert.Equal(t, constants.OperatorDeployHostTimeout, DeployDeadline(1))
	assert.Equal(t, 3*constants.OperatorDeployHostTimeout, DeployDeadline(3))
}

func TestAwaitStagedRequiresATimeout(t *testing.T) {
	_, err := AwaitStaged(t.Context(), &DeploymentWatch{}, HostTransport{Local: true}, "/srv/op", 0)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestOperatorDeployArgsForDirReturnsCapabilityErrors(t *testing.T) {
	_, err := OperatorDeployArgsForDir([]string{"--capabilities=bogus"}, "host", "/srv/op")
	require.Error(t, err)

	args, err := OperatorDeployArgsForDir([]string{"--capabilities=data,observer", "--name={name}"}, "host", "/srv/op-1")
	require.NoError(t, err)
	assert.Contains(t, args, "--name=op-1")
	assert.True(t, slicesHasPrefix(args, "--provider-boundary-observer-id=operator-"))
}

func slicesHasPrefix(values []string, prefix string) bool {
	for _, value := range values {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func TestExecuteDeployRejectsLaunchesMisalignedWithHosts(t *testing.T) {
	for name, launches := range map[string][]HostLaunch{
		"fewer launches than hosts": {{BaseDir: "~", Dir: "~", LaunchID: "id-0"}},
		"missing launch ID":         {{BaseDir: "~", Dir: "~", LaunchID: "id-0"}, {BaseDir: "~", Dir: "~"}},
		"missing directory":         {{BaseDir: "~", Dir: "~", LaunchID: "id-0"}, {BaseDir: "~", LaunchID: "id-1"}},
	} {
		t.Run(name, func(t *testing.T) {
			dialed := false
			_, cleanup, err := ExecuteDeploy(t.Context(), DeployRequest{
				HostList: []string{"app-01", "app-02"},
				Launches: launches,
				RemoteFactory: func(context.Context, string, int, string) (RemoteDeployClient, error) {
					dialed = true
					return nil, assert.AnError
				},
			})
			if cleanup != nil {
				cleanup()
			}
			require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
			assert.False(t, dialed, "a misaligned request reaches no host")
		})
	}
}

func TestExplainDeployWaitUsesTheCallersContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	err := ExplainDeployWait(ctx, HostTransport{Local: true}, filepath.Join(testutil.TempDir(t), "missing"), assert.AnError)
	require.ErrorIs(t, err, assert.AnError)
	assert.Less(t, time.Since(start), DiagnoseTimeout)
}

func TestDeployOperatorBatchStreamsEachLaunchAsItCompletes(t *testing.T) {
	root := testutil.TempDir(t)
	host := HostTransport{Host: "local", Local: true, LocalStartFunc: func(context.Context, string, string, []string) (int, error) { return 1, nil }}
	launches := []OperatorLaunch{
		{Dir: filepath.Join(root, "op-00001"), LaunchID: "launch-1"},
		{Dir: filepath.Join(root, "op-00002"), LaunchID: "launch-2"},
		{Dir: filepath.Join(root, "op-00003"), LaunchID: "launch-3"},
	}
	var reported []DeployOperatorResult
	results := DeployOperatorBatch(t.Context(), host, "", launches, StageOptions{}, 2, func(result DeployOperatorResult) {
		reported = append(reported, result)
	})
	require.Len(t, results, len(launches))
	require.Len(t, reported, len(launches), "each launch is reported once, as it completes")
	for i, result := range results {
		require.NoError(t, result.Err)
		assert.Equal(t, launches[i].Dir, result.Dir, "results keep launch order")
		assert.Equal(t, launches[i].LaunchID, result.Op.LaunchID)
		assert.Contains(t, result.Output, "op-0000")
	}
	for _, result := range reported {
		assert.Contains(t, result.Output, filepath.Base(result.Dir), "each report carries its own directory's output")
	}
}

func TestDeployOperatorBatchStopsLaunchingWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	host := HostTransport{Host: "local", Local: true}
	results := DeployOperatorBatch(ctx, host, "", []OperatorLaunch{{Dir: "/nonexistent/op-1", LaunchID: "launch-1"}}, StageOptions{}, 1, func(DeployOperatorResult) {})
	require.Len(t, results, 1)
	require.ErrorIs(t, results[0].Err, context.Canceled)
}
