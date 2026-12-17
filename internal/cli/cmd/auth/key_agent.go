// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package authcmd

import (
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
)

// keyAgentCmd is the hidden internal subcommand launched on headless Linux to
// hold the enrolled CLI private key strictly in memory and sign mTLS/approval
// challenges over an owner-only Unix domain socket.
func keyAgentCmd() *cobra.Command {
	var socketPath string
	cmd := &cobra.Command{
		Use:    "key-agent",
		Short:  "Run the in-memory CLI identity session key agent",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(shared.CommandContext(cmd), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return auth.ServeCLIKeyAgent(ctx, socketPath)
		},
	}
	cmd.Flags().StringVar(&socketPath, "socket", "", "Owner-only Unix socket path for the in-memory CLI key agent")
	_ = cmd.MarkFlagRequired("socket")
	return shared.DeclareNoLaunchProfile(shared.DeclareNoCLIRenewal(cmd))
}
