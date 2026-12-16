// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package shared

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
)

func TestPromptSSHAgentUnlock_ReconstructsArbitraryCommandAndRetries(t *testing.T) {
	const fingerprint = "SHA256:test-eval-sealing-key"
	const keyPath = "/home/example/.ssh/test_ed25519"

	root := &cobra.Command{Use: "ztd"}
	evalCmd := &cobra.Command{Use: "eval"}
	rolloutCmd := &cobra.Command{Use: "rollout"}
	resumeCmd := &cobra.Command{Use: "resume"}
	resumeCmd.Flags().Bool("dry-run", false, "dry run")
	root.AddCommand(evalCmd)
	evalCmd.AddCommand(rolloutCmd)
	rolloutCmd.AddCommand(resumeCmd)
	require.NoError(t, resumeCmd.Flags().Set("dry-run", "true"))

	var stdout, stderr bytes.Buffer
	resumeCmd.SetOut(&stdout)
	resumeCmd.SetErr(&stderr)
	resumeCmd.SetIn(strings.NewReader("y\n"))

	interactive := true
	socket := "/tmp/agent.sock"
	loaded := 0
	verified := 0
	unlockErr := &keystore.SSHAgentUnlockError{
		Fingerprint: fingerprint,
		Err:         fmt.Errorf("%w: %s", constants.ErrKeyStoreSSHAgentKeyMissing, fingerprint),
	}

	unlocked, err := promptSSHAgentUnlock(
		resumeCmd,
		[]string{"v1140-llamacpp-default-suite_judge_halo-v2"},
		fmt.Errorf("evaluation: load rollout: %w", unlockErr),
		unlockErr,
		func() error {
			verified++
			return nil
		},
		SSHAgentUnlockOptions{
			Subject:         "keystore",
			RecoveryCommand: "./ztd gw recover",
			ContinueMessage: "[ztd] SSH key loaded into ssh-agent; retrying command.",
			FindKey: func(got string) (string, error) {
				assert.Equal(t, fingerprint, got)
				return keyPath, nil
			},
			LoadKey: func(_ context.Context, got string) error {
				loaded++
				assert.Equal(t, keyPath, got)
				return nil
			},
			Interactive: &interactive,
			AgentSocket: &socket,
		},
	)

	require.NoError(t, err)
	assert.True(t, unlocked)
	assert.Equal(t, 1, loaded)
	assert.Equal(t, 1, verified)
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), fingerprint)
	assert.Contains(t, stderr.String(), `ssh-add -t 24h '/home/example/.ssh/test_ed25519'`)
	assert.Contains(t, stderr.String(), "eval rollout resume --dry-run='true' 'v1140-llamacpp-default-suite_judge_halo-v2'")
	assert.Contains(t, stderr.String(), "retrying command")
}

func TestHandleSSHAgentUnlockError_SkipsAlreadyHandledError(t *testing.T) {
	cmd := &cobra.Command{Use: "start"}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)

	unlockErr := &keystore.SSHAgentUnlockError{
		Fingerprint: "SHA256:already-handled",
		Err:         constants.ErrKeyStoreSSHAgentKeyMissing,
	}
	marked := MarkSSHAgentUnlockHandled(unlockErr)

	unlocked, err := HandleSSHAgentUnlockError(cmd, nil, marked, nil)
	assert.False(t, unlocked)
	require.ErrorIs(t, err, constants.ErrKeyStoreSSHAgentKeyMissing)
	assert.Empty(t, stderr.String(), "already-handled errors must not print duplicate unlock guidance")
}
