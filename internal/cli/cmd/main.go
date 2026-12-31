// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/audit"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	autochthoncmd "github.com/zerotrustdata/ztd/internal/cli/cmd/autochthon"
	compliancecmd "github.com/zerotrustdata/ztd/internal/cli/cmd/compliance"
	consensuscmd "github.com/zerotrustdata/ztd/internal/cli/cmd/consensus"
	enginecmd "github.com/zerotrustdata/ztd/internal/cli/cmd/engine"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/eval"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/gw"
	harnesscmd "github.com/zerotrustdata/ztd/internal/cli/cmd/harness"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/mcp"
	modelscmd "github.com/zerotrustdata/ztd/internal/cli/cmd/models"
	operatorcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/operator"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/public"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/report"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/swagger"
	testcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/test"
	tuicmd "github.com/zerotrustdata/ztd/internal/cli/cmd/tui"
	upcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/up"
	vaultcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/vault"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/version"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

var osExit = os.Exit

// recordLocalGatewayPort points a CLI without --endpoint/--port at the HTTPS
// port the Gateway managed from this runtime root actually bound. `gw start`
// shifts the HTTPS port when busy and persists the result in the launch
// profile; without this the CLI would keep dialing the protocol default. The
// profile is trusted only while its Gateway is running, so a stale profile
// never redirects the CLI away from a Gateway started another way.
func recordLocalGatewayPort() {
	fileSvc, err := shared.NewFileSvc("", slog.Default())
	if err != nil {
		return
	}
	profile, err := serve.ReadLaunchProfile(fileSvc)
	if err != nil {
		return
	}
	pm, err := platform.NewProcessManager(fileSvc)
	if err != nil {
		return
	}
	pid, err := pm.ReadPIDFile(constants.OperatorPIDFilename)
	if err != nil || pid == 0 || !pm.IsProcessRunning(pid) {
		return
	}
	config.SetLocalGatewayPort(profile.Config.HTTPSPort)
}

func NewRootCmd(cliVersion string, vi serve.VersionInfo) *cobra.Command {
	rootCmd := &cobra.Command{
		Use:           "ztd",
		Version:       cliVersion,
		Short:         "ztd Platform Manager - CLI for the ztd Gateway, ztd Operator, and platform setup",
		SilenceErrors: true,
		SilenceUsage:  true,
		Long: `ztd is a zero-trust execution platform for agentic infrastructure.
The CLI manages the ztd Gateway (ztdg), ztd Operator (ztdo), and platform setup.

Launch the Tactical Governance Console (TUI) with:
ztd tui`,
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			endpoint, err := cmd.Flags().GetString("endpoint")
			if err != nil {
				return fmt.Errorf("root: get endpoint flag: %w", err)
			}
			// Read the root persistent flag directly: subcommands such as
			// operator deploy define their own --port for SSH, which shadows
			// this Gateway HTTPS port in cmd.Flags().
			port, err := cmd.Root().PersistentFlags().GetInt("port")
			if err != nil {
				return fmt.Errorf("root: get port flag: %w", err)
			}
			if endpoint != "" {
				if port > 0 && !strings.Contains(endpoint, "://") {
					host := endpoint
					if h, _, err := net.SplitHostPort(host); err == nil {
						host = h
					}
					endpoint = net.JoinHostPort(host, fmt.Sprintf("%d", port))
				}
				config.SetEndpointOverride(endpoint)
			} else if port > 0 {
				config.SetEndpointOverride(fmt.Sprintf("localhost:%d", port))
			} else if shared.NeedsLaunchProfile(cmd) {
				recordLocalGatewayPort()
			}
			// Load the working-directory .env only after every pre-run gate has
			// passed, so a refused command never has its environment populated.
			if err := config.LoadEnvFile(constants.EnvFilename); err != nil {
				return fmt.Errorf("root: load env file: %w", err)
			}
			renewCLIIdentity(cmd)
			return nil
		},
	}

	ctx := rootCmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	rootCmd.SetContext(shared.ContextWithVersionInfo(ctx, vi))

	rootCmd.PersistentFlags().StringP("endpoint", "e", "", "Gateway HTTPS endpoint (host or host:port)")
	rootCmd.PersistentFlags().IntP("port", "p", 0, "Gateway HTTPS/mTLS port (overrides default 8443; use with --endpoint)")
	rootCmd.PersistentFlags().Bool("json", false, "Emit machine-readable JSON output (pretty-printed)")

	rootCmd.AddCommand(
		gw.Cmd(),
		authcmd.LoginCmd(),
		authcmd.LogoutCmd(),
		authcmd.Cmd(),
		consensuscmd.Cmd(),
		mcp.Cmd(),
		operatorcmd.Cmd(),
		autochthoncmd.Cmd(),
		shared.DeclareNoCLIRenewal(vaultcmd.Cmd()),
		shared.DeclareNoCLIRenewal(testcmd.Cmd()),
		audit.Cmd(),
		shared.DeclareNoCLIRenewal(report.Cmd()),
		public.Cmd(),
		shared.DeclareNoCLIRenewal(swagger.Cmd()),
		tuicmd.Cmd(),
		shared.DeclareNoCLIRenewal(version.Cmd()),
		shared.DeclareNoCLIRenewal(compliancecmd.Cmd()),
		eval.Cmd(),
		harnesscmd.Cmd(),
		shared.DeclareNoCLIRenewal(enginecmd.Cmd()),
		shared.DeclareNoCLIRenewal(modelscmd.Cmd()),
		shared.DeclareNoCLIRenewal(upcmd.UpCmd()),
		shared.DeclareNoCLIRenewal(upcmd.DownCmd()),
	)
	wrapCLIRenewal(rootCmd)
	wrapSSHAgentUnlock(rootCmd)

	return rootCmd
}

// wrapSSHAgentUnlock intercepts Linux keystore.SSHAgentUnlockError returned by
// any CLI command (eval, login, vault, audit, public, mcp, etc.), surfaces the
// matching ~/.ssh key path and shell-quoted ssh-add commands, and when stdin is
// interactive with an active SSH_AUTH_SOCK offers to load the key and retry the
// command once.
func wrapSSHAgentUnlock(cmd *cobra.Command) {
	for _, child := range cmd.Commands() {
		wrapSSHAgentUnlock(child)
	}
	if run := cmd.RunE; run != nil {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			err := run(cmd, args)
			if err == nil {
				return nil
			}
			unlocked, handleErr := shared.HandleSSHAgentUnlockError(cmd, args, err, func() fs.RuntimeFileService {
				f, fErr := shared.NewFileSvc("", slog.Default())
				if fErr != nil {
					return nil
				}
				return f
			})
			if unlocked {
				return run(cmd, args)
			}
			return handleErr
		}
	}
}

func ExecuteWithVersionInfo(vi serve.VersionInfo) {
	rootCmd := NewRootCmd(vi.Version, vi)
	rootCmd.SetVersionTemplate(`{{with .Version}}{{printf "ztd version %s\n" .}}{{end}}`)
	rootCmd.SetOut(os.Stdout)
	rootCmd.SetErr(os.Stderr)

	if err := executeRootCmd(rootCmd); err != nil {
		osExit(exitCode(err))
	}
}

// exitCode maps a command error to the process exit status. A governed action
// that was dispatched and then failed in execution has its own status, so a
// caller can tell it from a command that failed before dispatch.
func exitCode(err error) int {
	if errors.Is(err, constants.ErrActionExecutionFailed) {
		return constants.ExitCodeActionExecutionFailed
	}
	return constants.ExitCodeGeneral
}

func executeRootCmd(rootCmd *cobra.Command) error {
	err := rootCmd.Execute()
	if err != nil {
		fmt.Fprintf(rootCmd.ErrOrStderr(), "Error: %v\n", err)
	}
	return err
}
