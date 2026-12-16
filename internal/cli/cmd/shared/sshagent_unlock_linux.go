// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package shared

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"

	"github.com/zerotrustdata/ztd/internal/constants"
	sshutil "github.com/zerotrustdata/ztd/internal/pkg/ssh"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
)

// SSHAgentUnlockOptions customizes the interactive Linux ssh-agent unlock
// guidance for a specific command (such as gw start, operator start, or any
// CLI command hitting a locked ssh-agent seal).
type SSHAgentUnlockOptions struct {
	Subject         string
	RecoveryCommand string
	ContinueMessage string
	AfterUnlockNote string
	RetryCommand    string
	Check           func() error
	FindKey         func(string) (string, error)
	LoadKey         func(context.Context, string) error
	Interactive     *bool
	AgentSocket     *string
}

type sshAgentUnlockHandledError struct {
	err error
}

func (e *sshAgentUnlockHandledError) Error() string { return e.err.Error() }
func (e *sshAgentUnlockHandledError) Unwrap() error { return e.err }

// IsSSHAgentUnlockHandled reports whether err was already surfaced through
// PrepareSSHAgentKeystore so the root command wrapper does not print duplicate
// unlock guidance.
func IsSSHAgentUnlockHandled(err error) bool {
	var handled *sshAgentUnlockHandledError
	return errors.As(err, &handled)
}

// MarkSSHAgentUnlockHandled marks err as already handled by a command-specific
// unlock preflight.
func MarkSSHAgentUnlockHandled(err error) error {
	if err == nil {
		return nil
	}
	return &sshAgentUnlockHandledError{err: err}
}

// PrepareSSHAgentKeystore checks an existing Linux ssh-agent seal while the
// invoking terminal is still available (before detaching or stopping a running
// service) and offers to load the matching ~/.ssh key into the active agent.
func PrepareSSHAgentKeystore(cmd *cobra.Command, files fs.RuntimeFileService, opts SSHAgentUnlockOptions) error {
	if err := CommandContext(cmd).Err(); err != nil {
		return err
	}
	check := opts.Check
	if check == nil {
		check = func() error { return keystore.CheckSSHAgentMasterKey(CommandContext(cmd), files) }
	}
	unlockErr := check()
	if unlockErr == nil {
		return nil
	}
	var required *keystore.SSHAgentUnlockError
	if !errors.As(unlockErr, &required) {
		return fmt.Errorf("%s: check master key: %w", unlockSubjectLabel(opts.Subject), unlockErr)
	}
	unlocked, err := promptSSHAgentUnlock(cmd, nil, unlockErr, required, check, opts)
	if err != nil {
		return MarkSSHAgentUnlockHandled(err)
	}
	if !unlocked {
		return MarkSSHAgentUnlockHandled(unlockErr)
	}
	return nil
}

// HandleSSHAgentUnlockError inspects a command error for a Linux
// keystore.SSHAgentUnlockError, prints matching-key hints and shell-quoted
// ssh-add commands, and — when stdin is a terminal with a reachable
// SSH_AUTH_SOCK — prompts to load the matching key and verifies unlock so the
// caller can retry the command once.
func HandleSSHAgentUnlockError(cmd *cobra.Command, args []string, cmdErr error, openFiles func() fs.RuntimeFileService) (bool, error) {
	if cmdErr == nil || IsSSHAgentUnlockHandled(cmdErr) {
		return false, cmdErr
	}
	var required *keystore.SSHAgentUnlockError
	if !errors.As(cmdErr, &required) {
		return false, cmdErr
	}
	verify := func() error {
		if openFiles == nil {
			return nil
		}
		files := openFiles()
		if files == nil {
			return nil
		}
		if err := keystore.CheckSSHAgentMasterKey(CommandContext(cmd), files); err != nil {
			return err
		}
		return keystore.CheckSSHAgentIdentityKey(CommandContext(cmd), files)
	}
	opts := SSHAgentUnlockOptions{
		Subject:         "keystore",
		RecoveryCommand: defaultRecoveryCommand(cmd),
		ContinueMessage: "[ztd] SSH key loaded into ssh-agent; retrying command.",
		AfterUnlockNote: "Enter the SSH key's passphrase if asked. The key expires from the agent after " + constants.KeyStoreSSHAgentKeyLifetime + ".",
	}
	unlocked, err := promptSSHAgentUnlock(cmd, args, cmdErr, required, verify, opts)
	if err != nil {
		return false, err
	}
	return unlocked, nil
}

func promptSSHAgentUnlock(
	cmd *cobra.Command,
	args []string,
	unlockErr error,
	required *keystore.SSHAgentUnlockError,
	verify func() error,
	opts SSHAgentUnlockOptions,
) (bool, error) {
	subject := unlockSubjectLabel(opts.Subject)
	retryCmd := opts.RetryCommand
	if retryCmd == "" {
		retryCmd = CommandRetryString(cmd, args)
	}
	findKey := opts.FindKey
	if findKey == nil {
		findKey = func(fingerprint string) (string, error) {
			homeDir, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("locate SSH public keys: %w", err)
			}
			return FindSSHSealingKey(filepath.Join(homeDir, constants.SshDirname), fingerprint)
		}
	}
	loadKey := opts.LoadKey
	if loadKey == nil {
		loadKey = func(ctx context.Context, keyPath string) error {
			// No shell, no private-key parsing, and no passphrase in ztd's
			// arguments, environment, or logs. OpenSSH owns the passphrase prompt.
			add := exec.CommandContext(ctx, "ssh-add", "-t", constants.KeyStoreSSHAgentKeyLifetime, keyPath)
			add.Stdin, add.Stdout, add.Stderr = cmd.InOrStdin(), cmd.ErrOrStderr(), cmd.ErrOrStderr()
			return add.Run()
		}
	}
	interactive := false
	if opts.Interactive != nil {
		interactive = *opts.Interactive
	} else if input, ok := cmd.InOrStdin().(*os.File); ok {
		_, err := unix.IoctlGetTermios(int(input.Fd()), unix.TCGETS)
		interactive = err == nil
	}
	var agentSocket string
	if opts.AgentSocket != nil {
		agentSocket = *opts.AgentSocket
	} else {
		agentSocket = os.Getenv(string(constants.EnvVar.SSHAuthSock))
	}

	cmd.PrintErrf("[ztd] The %s requires SSH key %s.\n", subject, required.Fingerprint)
	if errors.Is(unlockErr, constants.ErrKeyStoreSSHAgentKeyMissing) && opts.RecoveryCommand != "" {
		cmd.PrintErrln("[ztd] If that key is gone, install the recovery key saved at first start:")
		cmd.PrintErrln("  " + opts.RecoveryCommand)
	}
	keyPath, err := findKey(required.Fingerprint)
	if err != nil {
		return false, fmt.Errorf("recover master key: %w; %w", unlockErr, err)
	}
	if keyPath == "" {
		cmd.PrintErrln("[ztd] No matching local key pair was found under ~/.ssh. Compare these public fingerprints:")
		cmd.PrintErrln("  for ztd_pub in \"$HOME\"/.ssh/*.pub; do")
		cmd.PrintErrln("    [ -f \"$ztd_pub\" ] && ssh-keygen -lf \"$ztd_pub\"")
		cmd.PrintErrln("  done")
		cmd.PrintErrln("  ssh-add -l")
		cmd.PrintErrln("[ztd] Restore the original key pair, or reconnect with agent forwarding from the machine holding that key, then retry:")
		cmd.PrintErrln("  " + retryCmd)
		cmd.PrintErrln("[ztd] A new SSH key cannot unlock this vault. Keep the existing runtime and master-key seal.")
		return false, unlockErr
	}

	cmd.PrintErrf("[ztd] Matching key: %q\n", keyPath)
	cmd.PrintErrln("[ztd] Copy and paste in this same terminal:")
	if agentSocket == "" || errors.Is(unlockErr, constants.ErrKeyStoreSSHAgentUnavailable) {
		cmd.PrintErrln("  eval \"$(ssh-agent -s)\"")
	}
	cmd.PrintErrf("  ssh-add -t %s %s\n", constants.KeyStoreSSHAgentKeyLifetime, sshutil.QuoteArg(keyPath))
	cmd.PrintErrln("  ssh-add -l")
	cmd.PrintErrln("  " + retryCmd)
	if opts.AfterUnlockNote != "" {
		cmd.PrintErrf("[ztd] %s\n", opts.AfterUnlockNote)
	} else {
		cmd.PrintErrf("[ztd] Enter the SSH key's passphrase if asked. The key expires from the agent after %s.\n", constants.KeyStoreSSHAgentKeyLifetime)
	}

	// An unavailable agent requires a shell export, which a child cannot apply
	// to its parent. Never silently create another agent or change SSH_AUTH_SOCK.
	if !interactive || agentSocket == "" || !errors.Is(unlockErr, constants.ErrKeyStoreSSHAgentKeyMissing) {
		return false, unlockErr
	}
	previousOut := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	approved := AskYesNo(cmd, bufio.NewReader(cmd.InOrStdin()), "Load this key into the current ssh-agent for "+constants.KeyStoreSSHAgentKeyLifetime+" and continue?", false)
	cmd.SetOut(previousOut)
	if !approved {
		return false, unlockErr
	}
	if err := CommandContext(cmd).Err(); err != nil {
		return false, err
	}
	if err := loadKey(CommandContext(cmd), keyPath); err != nil {
		return false, fmt.Errorf("ssh-add: %w; %w", unlockErr, err)
	}
	if verify != nil {
		if err := verify(); err != nil {
			return false, fmt.Errorf("verify master key after ssh-add: %w", err)
		}
	}
	if opts.ContinueMessage != "" {
		cmd.PrintErrln(opts.ContinueMessage)
	}
	return true, nil
}

// FindSSHSealingKey reads public sidecars only under keyDir and returns the
// matching regular private-key path when its public sidecar matches fingerprint.
// OpenSSH reads the private key after user consent; ztd never parses it.
func FindSSHSealingKey(keyDir, fingerprint string) (string, error) {
	entries, err := os.ReadDir(keyDir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("list SSH public keys: %w", err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}
		publicPath := filepath.Join(keyDir, entry.Name())
		data, err := os.ReadFile(publicPath)
		if err != nil {
			return "", fmt.Errorf("read SSH public key %q: %w", publicPath, err)
		}
		publicKey, _, _, _, err := ssh.ParseAuthorizedKey(data)
		if err != nil || ssh.FingerprintSHA256(publicKey) != fingerprint {
			continue
		}
		privatePath := strings.TrimSuffix(publicPath, ".pub")
		info, err := os.Stat(privatePath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("stat SSH key %q: %w", privatePath, err)
		}
		if info.Mode().IsRegular() {
			return privatePath, nil
		}
	}
	return "", nil
}

// CommandRetryString formats a shell-quoted retry invocation preserving the
// full subcommand path, explicit flags, and positional arguments.
func CommandRetryString(cmd *cobra.Command, args []string) string {
	bin := "./ztd"
	if len(os.Args) > 0 && strings.TrimSpace(os.Args[0]) != "" {
		bin = os.Args[0]
	}
	path := strings.Fields(cmd.CommandPath())
	parts := []string{bin}
	if len(path) > 1 {
		parts = append(parts, path[1:]...)
	} else if len(path) == 1 && path[0] != "ztd" {
		parts = append(parts, path[0])
	}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		values := []string{flag.Value.String()}
		if slice, ok := flag.Value.(pflag.SliceValue); ok {
			values = slice.GetSlice()
		}
		for _, value := range values {
			parts = append(parts, "--"+flag.Name+"="+sshutil.QuoteArg(value))
		}
	})
	for _, arg := range args {
		parts = append(parts, sshutil.QuoteArg(arg))
	}
	return strings.Join(parts, " ")
}

func unlockSubjectLabel(subject string) string {
	if strings.TrimSpace(subject) == "" {
		return "vault"
	}
	return subject
}

func defaultRecoveryCommand(cmd *cobra.Command) string {
	path := cmd.CommandPath()
	switch {
	case strings.Contains(path, " operator "):
		return "./ztd operator recover"
	default:
		return "./ztd gw recover"
	}
}
