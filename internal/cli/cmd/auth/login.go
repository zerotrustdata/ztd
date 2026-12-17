// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package authcmd

import (
	"log/slog"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// LoginCmd returns the top-level 'login' command.
func LoginCmd() *cobra.Command {
	return loginCmdWithConfig(shared.LoadConfig, shared.NewFileSvc, auth.CheckOperatorRunning, NewDefaultEnrollmentCoordinator)
}

// loginCmdWithConfig builds 'login' with injectable collaborators. Every form
// runs the same EnrollmentCoordinator as 'auth enroll user'; they differ only
// in the options passed. Bare 'login' and 'login cli' are identical and are
// always headless.
func loginCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	checkOperatorRunning func(*config.Config) error,
	enrollerFactory EnrollerFactory,
) *cobra.Command {
	deps := userEnrollmentDeps{
		configLoader:         configLoader,
		fileSvcFactory:       fileSvcFactory,
		checkOperatorRunning: checkOperatorRunning,
		enrollerFactory:      enrollerFactory,
	}

	cmd := newCLILoginCmd("login", deps)
	cmd.Short = "Log in to the Gateway (headless CLI by default; 'login web' for browser passkey)"
	cmd.Long = `Log in to the running Gateway. Bare 'login' and 'login cli' sign in without a
browser: passkey registration and OS trust installation are skipped. The resulting
identity is mTLS-only and cannot authenticate to the Console. A CLI certificate
that expired within the last 7 days is reinstated for its session by proving
possession of its keystore-sealed key, with no approval. Otherwise, on a
bootstrapped Gateway, recovery is approved from an already-enrolled CLI with:
ztd auth approve-recovery <token>

  cli (headless)   Headless CLI-only login (the default). Same as bare login.
  web              Browser login: enroll a CLI session, install the gateway root CA
                   into the OS trust store, and register or confirm a passkey.
                   The resulting identity can use both the CLI and the Console.

The coordinator inspects the local CLI identity and chooses bootstrap, recovery,
rotation, or reuse exactly as auth enroll user does. The Gateway must already be
running. Start it with:
./ztd gw start
To sign out, run this command:
ztd logout`
	cmd.AddCommand(
		newWebLoginCmd("web", deps),
		newCLILoginCmd("cli", deps),
	)
	return cmd
}

// newWebLoginCmd builds the browser login form under the given name.
func newWebLoginCmd(use string, deps userEnrollmentDeps) *cobra.Command {
	var (
		noSystemTrust bool
		rotateCLI     bool
		linkKey       string
		persistCLIKey bool
	)
	cmd := &cobra.Command{
		Use:   use,
		Short: "Log in through the browser with a passkey",
		Long: `Log in through the browser: enroll a CLI session, install the gateway root CA into
the OS trust store, and register or confirm a passkey.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUserEnrollment(cmd, deps, auth.EnrollmentOptions{
				NoSystemTrust: noSystemTrust,
				RotateCLI:     rotateCLI,
				DeviceLinkKey: strings.TrimSpace(linkKey),
				PersistCLIKey: persistCLIKey,
			})
		},
	}
	cmd.Flags().BoolVar(&noSystemTrust, "no-system-trust", false,
		"Skip OS trust installation (administrator must have pre-installed the gateway root CA). The passkey ceremony still runs.")
	cmd.Flags().BoolVar(&rotateCLI, "rotate-cli", false,
		"Rotate the CLI certificate and CLI session over mTLS; the previous session is ended and its certificates revoked.")
	cmd.Flags().StringVar(&linkKey, constants.Flag.LinkKey, "",
		"One-time Device Link Key minted on the Gateway for remote TLS 1.3 handshake pinning and recovery without a pre-installed CA bundle.")
	cmd.Flags().BoolVar(&persistCLIKey, constants.Flag.PersistCLIKey, false,
		"Persist the CLI private key sealed under the isolated identity keystore on headless hosts without an OS keyring (default uses an in-memory session agent).")
	return cmd
}

// newCLILoginCmd builds the headless login form under the given name.
func newCLILoginCmd(use string, deps userEnrollmentDeps) *cobra.Command {
	var (
		rotateCLI     bool
		linkKey       string
		persistCLIKey bool
	)
	cmd := &cobra.Command{
		Use:   use,
		Short: "Log in headless, without a browser (CLI-only identity)",
		Long: `Log in without a browser. Enrolls a CLI-only identity: passkey registration and OS
trust installation are skipped, and recovery approval is delegated to an
already-enrolled CLI via ztd auth approve-recovery <token>. The resulting
identity is mTLS-only and cannot authenticate to the Console.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := auth.CLILoginOptions(rotateCLI)
			opts.DeviceLinkKey = strings.TrimSpace(linkKey)
			opts.PersistCLIKey = persistCLIKey
			return runUserEnrollment(cmd, deps, opts)
		},
	}
	cmd.Flags().BoolVar(&rotateCLI, "rotate-cli", false,
		"Rotate the CLI certificate and CLI session over mTLS; the previous session is ended and its certificates revoked.")
	cmd.Flags().StringVar(&linkKey, constants.Flag.LinkKey, "",
		"One-time Device Link Key minted on the Gateway for remote TLS 1.3 handshake pinning and recovery without a pre-installed CA bundle.")
	cmd.Flags().BoolVar(&persistCLIKey, constants.Flag.PersistCLIKey, false,
		"Persist the CLI private key sealed under the isolated identity keystore on headless hosts without an OS keyring (default uses an in-memory session agent).")
	if use == "cli" {
		cmd.Aliases = []string{"headless"}
	}
	return cmd
}
