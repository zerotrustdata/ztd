// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	sshlib "golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pkg/ssh"
)

// RunShellCommandTool runs one executable directly, without a shell.
// command is the executable name only; each argument is its own string in args.
// Description and the input-schema property descriptions are the usage
// contract models read from tools/list.
type RunShellCommandTool struct{}

// Name returns the tool identifier.
func (t *RunShellCommandTool) Name() string {
	return constants.MCPToolRunShellCommand
}

// Description is the usage contract models read from tools/list.
// command is one executable name; every argument belongs in args.
func (t *RunShellCommandTool) Description() string {
	return "Runs one executable directly with ordered argv, without a shell. " +
		"command is the executable name only, with no spaces and no arguments (for example, cat). " +
		"Every argument is its own string in args (for example, {\"command\":\"cat\",\"args\":[\"/var/log/app.log\"]}). " +
		"A command line in command is rejected. " +
		"Do not use pipes, chaining, redirects, shell globs, substitutions, or a shell with -c; a reviewed workspace script may be invoked with its interpreter. " +
		"Keep paths with spaces as one argument and preserve literal utility syntax (such as regex patterns or find -exec terminators). " +
		"Dangerous commands are denied, and the call stops at the timeout."
}

// InputSchema returns the JSON Schema for tool validation.
// Property descriptions are part of the same usage contract as Description.
func (t *RunShellCommandTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"command": {
				Type:        "string",
				Description: "The executable name only, with no spaces and no arguments (for example, cat). Put a path, flag, or any other argument in args. This field is not a shell command line.",
			},
			"args": {
				Type:        "array",
				Items:       &PropertySchema{Type: "string"},
				Description: "Each argument of the executable as its own string, in order, excluding argv[0]. For command cat, a file path is [\"/var/log/app.log\"]. Pipes, redirects, globs, and substitutions are not interpreted.",
			},
			"timeout": {
				Type:        "integer",
				Description: "Timeout in seconds (default: 30, max: 300)",
			},
			"working_dir": {
				Type:        "string",
				Description: "Working directory (optional, defaults to current directory)",
			},
			"hostnames": {
				Type:        "array",
				Items:       &PropertySchema{Type: "string"},
				Description: "List of hostnames to execute on (optional, defaults to localhost). Uses SSH config for remote hosts.",
			},
		},
		Required: []string{"command"},
	}
}

// Execute implements the tool logic.
func (t *RunShellCommandTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req models.RunShellCommandRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("run_shell_command: unmarshal arguments: %w", err)
	}

	if req.Command == "" {
		return CallToolResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandRequired)
	}

	// A denylisted command never ran: it is a handler failure, so L5 signs a FAILED receipt
	// rather than recording the refusal as a completed execution.
	if err := validateCommandSafety(req.Command, req.Args, req.WorkingDir); err != nil {
		return CallToolResult{}, fmt.Errorf("%w: %w", constants.ErrMCPRunShellCommandSafetyRejected, err)
	}

	// Determine target hostnames (default to localhost if not provided)
	hostnames := req.Hostnames
	if len(hostnames) == 0 {
		hostnames = []string{constants.LocalhostHostname}
	}

	// Set timeout limits
	timeout := time.Duration(constants.DefaultShellCommandTimeout) * time.Second
	if req.Timeout > 0 {
		if req.Timeout > constants.MaxShellCommandTimeout {
			return CallToolResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandTimeoutExceeded)
		}
		timeout = time.Duration(req.Timeout) * time.Second
	}

	// Execute on each host and collect results
	var results []RunShellCommandResult
	for _, hostname := range hostnames {
		result, err := runShellCommandOnHost(ctx, hostname, req.Command, req.Args, req.WorkingDir, timeout)
		if err != nil {
			result = RunShellCommandResult{
				ExitCode: -1,
				Stdout:   "",
				Stderr:   err.Error(),
				TimedOut: false,
				Error:    err.Error(),
				Hostname: hostname,
			}
		} else {
			result.Hostname = hostname
		}
		results = append(results, result)
	}

	// If only one host, return single result; otherwise return array
	var resultJSON []byte
	var err error
	if len(results) == 1 {
		resultJSON, err = json.Marshal(results[0])
	} else {
		resultJSON, err = json.Marshal(results)
	}
	if err != nil {
		return CallToolResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandMarshalResult)
	}

	return CallToolResult{
		Content: []TextContent{
			{
				Type: "text",
				Text: string(resultJSON),
			},
		},
	}, nil
}

// shellArgvHint is the argv form named in the not-executable rejection. Fields
// are ordered by JSON key so the encoded hint keeps its sorted-key bytes.
type shellArgvHint struct {
	Args    []string `json:"args"`
	Command string   `json:"command"`
}

// validateCommandSafety checks if a command is safe to execute based on denylist.
func validateCommandSafety(command string, args []string, workingDir string) error {
	// Check base command
	cmdBase := command
	if idx := strings.Index(command, " "); idx >= 0 {
		cmdBase = command[:idx]
	}

	for _, dangerous := range constants.DangerousCommands {
		if cmdBase == dangerous {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandBlocked, dangerous)
		}
	}

	// Check for dangerous patterns across the command line L1 doctrine screens
	lowerCmd := strings.ToLower(models.RunShellCommandRequest{Command: command, Args: args}.CommandLine())
	for _, pattern := range constants.DangerousPatterns {
		if strings.Contains(lowerCmd, pattern) {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandDangerousPattern, pattern)
		}
	}

	// Check for shell injection attempts
	for _, pattern := range constants.ShellInjectionPatterns {
		if strings.Contains(lowerCmd, pattern) {
			return fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandShellInjection)
		}
	}

	// The command is exec'd without a shell, so a command line in command
	// can never resolve; name the argv form the caller must send instead.
	if fields := strings.Fields(command); len(fields) > 1 {
		argv, err := json.Marshal(shellArgvHint{Command: fields[0], Args: append(fields[1:], args...)})
		if err != nil {
			return fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandMarshalResult)
		}
		return fmt.Errorf("run_shell_command: %w: send %s", constants.ErrMCPRunShellCommandNotExecutable, argv)
	}

	// Validate working directory if specified
	if workingDir != "" {
		// Check for path traversal attempts BEFORE cleaning
		if strings.Contains(workingDir, "..") {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandPathTraversal, workingDir)
		}

		// Ensure the path is absolute
		if !filepath.IsAbs(workingDir) {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandAbsolutePathRequired, workingDir)
		}

		// Clean the path to resolve any redundant components
		cleanDir := filepath.Clean(workingDir)

		// Verify the directory exists and is accessible
		info, err := os.Stat(cleanDir)
		if err != nil {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandDirNotAccessible, workingDir)
		}

		// Ensure it's actually a directory
		if !info.IsDir() {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandNotDirectory, workingDir)
		}
	}

	return nil
}

// shellQuoteCommand builds a safely quoted shell command from command and args.
func shellQuoteCommand(command string, args []string) string {
	quotedCmd := ssh.QuoteArg(command)
	if len(args) == 0 {
		return quotedCmd
	}
	quotedArgs := make([]string, len(args))
	for i, arg := range args {
		quotedArgs[i] = ssh.QuoteArg(arg)
	}
	return fmt.Sprintf("%s %s", quotedCmd, strings.Join(quotedArgs, " "))
}

// validateForSSHExecution performs stricter validation for SSH execution
// since SSH session.Run() executes through a remote shell.
func validateForSSHExecution(command string, args []string, workingDir string) error {
	// Additional SSH-specific validation: ensure no shell metacharacters
	// can slip through even with quoting - check this FIRST before other validation

	// Check command for shell metacharacters
	for _, meta := range constants.ShellMetacharacters {
		if strings.Contains(command, meta) {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandShellMetacharacter, meta)
		}
	}

	// Check args for shell metacharacters
	for _, arg := range args {
		for _, meta := range constants.ShellMetacharacters {
			if strings.Contains(arg, meta) {
				return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandArgMetacharacter, meta)
			}
		}
	}

	// Check working directory for shell metacharacters
	if workingDir != "" {
		for _, meta := range constants.ShellMetacharacters {
			// On Windows, backslash is a legitimate path separator
			if meta == "\\" && runtime.GOOS == "windows" {
				continue
			}
			if strings.Contains(workingDir, meta) {
				return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandDirMetacharacter, meta)
			}
		}
	}

	// Run the standard safety validation but without workingDir
	// since SSH executes on remote hosts where we can't verify local directory existence
	if err := validateCommandSafety(command, args, ""); err != nil {
		return err
	}

	// For SSH, only validate working directory path structure (not existence)
	if workingDir != "" {
		// Clean the path to resolve any relative components
		cleanDir := filepath.Clean(workingDir)

		// Check for path traversal attempts
		if strings.Contains(cleanDir, "..") {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandPathTraversal, workingDir)
		}

		// Ensure the path is absolute
		if !filepath.IsAbs(cleanDir) {
			return fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandAbsolutePathRequired, workingDir)
		}
	}

	return nil
}

// runShellCommandOnHost executes a command on a specific host (localhost or remote via SSH).
func runShellCommandOnHost(ctx context.Context, hostname, command string, args []string, workingDir string, timeout time.Duration) (RunShellCommandResult, error) {
	// Local execution
	if hostname == constants.LocalhostHostname || hostname == constants.LocalhostIP {
		return runShellCommandLocally(ctx, command, args, workingDir, timeout)
	}

	// Remote execution via SSH
	return runShellCommandViaSSH(ctx, hostname, command, args, workingDir, timeout)
}

// runShellCommandLocally executes a command on the local machine.
func runShellCommandLocally(ctx context.Context, command string, args []string, workingDir string, timeout time.Duration) (RunShellCommandResult, error) {
	// Create command context with timeout
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Build command with safe argument passing
	// Use command as the executable name and args as separate arguments
	// This prevents shell injection by avoiding shell interpretation
	// The sh fallback covers shebang scripts and is Unix-only: Windows has no
	// shebang scripts, and an sh on a Windows PATH is Git's or WSL's, not the
	// host's.
	var cmd *exec.Cmd
	useShell := false
	resolvedPath, errLook := exec.LookPath(command)
	switch {
	case runtime.GOOS == "windows":
		// Direct execution only; a missing executable fails at Output.
	case errLook != nil:
		useShell = true
	default:
		// Read first 2 bytes to check for shebang (shell script)
		if file, err := os.Open(resolvedPath); err == nil {
			buf := make([]byte, 2)
			if n, err := file.Read(buf); err == nil && n == 2 {
				if string(buf) == "#!" {
					useShell = true
				}
			}
			file.Close()
		}
	}

	if useShell {
		// Invoke via sh to ensure proper script execution
		shArgs := append([]string{"-c", `exec "$0" "$@"`, command}, args...)
		cmd = exec.CommandContext(cmdCtx, "sh", shArgs...)
	} else {
		cmd = exec.CommandContext(cmdCtx, command, args...)
	}
	if workingDir != "" {
		// workingDir is validated by validateFilePath to satisfy CodeQL command-injection rule.
		cmd.Dir = workingDir
	}

	// Execute command with separate stdout and stderr
	stdout, err := cmd.Output()
	timedOut := ctx.Err() == context.DeadlineExceeded

	var stderr []byte
	if exitError, ok := err.(*exec.ExitError); ok {
		stderr = exitError.Stderr
	}

	exitCode := 0
	if err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			exitCode = exitError.ExitCode()
		} else {
			exitCode = -1
		}
	}

	result := RunShellCommandResult{
		ExitCode: exitCode,
		Stdout:   string(stdout),
		Stderr:   string(stderr),
		TimedOut: timedOut,
	}

	if timedOut {
		result.Error = constants.ErrMCPRunShellCommandTimedOut.Error()
	} else if err != nil {
		result.Error = err.Error()
	}

	return result, nil
}

// runShellCommandViaSSH executes a command on a remote host via SSH.
func runShellCommandViaSSH(ctx context.Context, hostname, command string, args []string, workingDir string, timeout time.Duration) (RunShellCommandResult, error) {
	// Validate command and args for SSH execution to prevent shell injection
	// SSH session.Run() executes through a remote shell, so we must be stricter
	if err := validateForSSHExecution(command, args, workingDir); err != nil {
		return RunShellCommandResult{}, err
	}

	// Resolve SSH connection parameters
	r, err := ssh.ResolveHost(hostname, "", "", "", "")
	if err != nil {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandResolveHost)
	}
	if r.Hostname == "" {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandHostnameResolveFailed, hostname)
	}

	// Build auth methods
	authMethods, err := ssh.BuildAuthMethods(r, "", "")
	if err != nil {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandBuildAuth)
	}
	if len(authMethods) == 0 {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w: %s", constants.ErrMCPRunShellCommandNoAuth, hostname)
	}

	// Build host key callback
	hostKeyCallback, err := ssh.BuildHostKeyCallback("")
	if err != nil {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandHostKeyVerification)
	}

	// Create SSH client config
	clientConfig := &sshlib.ClientConfig{
		User:            r.User,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}

	// Connect to SSH server
	addr := net.JoinHostPort(r.Hostname, r.Port)
	client, err := sshlib.Dial("tcp", addr, clientConfig)
	if err != nil {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandSSHDial)
	}
	defer client.Close()

	// Create session
	session, err := client.NewSession()
	if err != nil {
		return RunShellCommandResult{}, fmt.Errorf("run_shell_command: %w", constants.ErrMCPRunShellCommandSSHSession)
	}
	defer session.Close()

	// Build full command with args using proper shell quoting
	// This prevents shell injection by properly escaping each argument
	fullCmd := shellQuoteCommand(command, args)

	// Add working directory if specified (properly quoted to prevent injection)
	if workingDir != "" {
		quotedDir := ssh.QuoteArg(workingDir)
		fullCmd = fmt.Sprintf("cd %s && %s", quotedDir, fullCmd)
	}

	// Execute command with timeout and separate stdout/stderr
	var stdoutBuf, stderrBuf bytes.Buffer
	session.Stdout = &stdoutBuf
	session.Stderr = &stderrBuf
	err = session.Run(fullCmd)
	timedOut := ctx.Err() == context.DeadlineExceeded

	exitCode := 0
	if err != nil {
		if exitError, ok := err.(*sshlib.ExitError); ok {
			exitCode = exitError.ExitStatus()
		} else {
			exitCode = -1
		}
	}

	result := RunShellCommandResult{
		ExitCode: exitCode,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		TimedOut: timedOut,
	}

	if timedOut {
		result.Error = constants.ErrMCPRunShellCommandTimedOut.Error()
	} else if err != nil {
		result.Error = err.Error()
	}

	return result, nil
}
