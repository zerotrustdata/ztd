// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package gw

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
	sshutil "github.com/zerotrustdata/ztd/internal/pkg/ssh"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

type gatewayKeystoreRecovery struct {
	check       func() error
	findKey     func(string) (string, error)
	loadKey     func(context.Context, string) error
	interactive bool
	agentSocket string
}

// prepareGatewayKeystore runs while the invoking terminal is still available,
// before network detection, detaching a child, or stopping a healthy Gateway.
func prepareGatewayKeystore(cmd *cobra.Command, files fs.RuntimeFileService) error {
	err := shared.PrepareSSHAgentKeystore(cmd, files, shared.SSHAgentUnlockOptions{
		Subject:         "vault",
		RecoveryCommand: getBinaryName() + " gw recover",
		ContinueMessage: "[ztd] Master key unlocked; continuing Gateway startup.",
		AfterUnlockNote: fmt.Sprintf("Enter the SSH key's passphrase if asked. The key expires from the agent after %s; the running Gateway keeps its unlocked key until it stops.", constants.KeyStoreSSHAgentKeyLifetime),
		RetryCommand:    gatewayKeystoreRetryCommand(cmd),
	})
	if err != nil {
		return shared.MarkSSHAgentUnlockHandled(fmt.Errorf("gateway: %w", err))
	}
	return nil
}

func recoverGatewayKeystore(cmd *cobra.Command, recovery gatewayKeystoreRecovery) error {
	interactive := recovery.interactive
	agentSocket := recovery.agentSocket
	err := shared.PrepareSSHAgentKeystore(cmd, nil, shared.SSHAgentUnlockOptions{
		Subject:         "vault",
		RecoveryCommand: getBinaryName() + " gw recover",
		ContinueMessage: "[ztd] Master key unlocked; continuing Gateway startup.",
		AfterUnlockNote: fmt.Sprintf("Enter the SSH key's passphrase if asked. The key expires from the agent after %s; the running Gateway keeps its unlocked key until it stops.", constants.KeyStoreSSHAgentKeyLifetime),
		RetryCommand:    gatewayKeystoreRetryCommand(cmd),
		Check:           recovery.check,
		FindKey:         recovery.findKey,
		LoadKey:         recovery.loadKey,
		Interactive:     &interactive,
		AgentSocket:     &agentSocket,
	})
	if err != nil {
		return shared.MarkSSHAgentUnlockHandled(fmt.Errorf("gateway: %w", err))
	}
	return nil
}

func findGatewaySealingKey(keyDir, fingerprint string) (string, error) {
	return shared.FindSSHSealingKey(keyDir, fingerprint)
}

func gatewayKeystoreRetryCommand(cmd *cobra.Command) string {
	parts := []string{getBinaryName(), "gw", cmd.Name()}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		values := []string{flag.Value.String()}
		if slice, ok := flag.Value.(pflag.SliceValue); ok {
			values = slice.GetSlice()
		}
		for _, value := range values {
			parts = append(parts, "--"+flag.Name+"="+sshutil.QuoteArg(value))
		}
	})
	return strings.Join(parts, " ")
}
