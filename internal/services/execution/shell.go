// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package execution

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// shellFamily is the command language a shell executable interprets.
type shellFamily int

const (
	shellFamilyNone shellFamily = iota
	shellFamilyPOSIX
	shellFamilyPowerShell
)

// platformShellFamily is the shell family that interprets command lines on
// goos: PowerShell on Windows, a POSIX shell everywhere else. A Windows
// Operator never falls back to bash: bash.exe on a Windows PATH is usually
// the WSL launcher, which would run the command in a Linux distribution
// instead of on the Windows host.
func platformShellFamily(goos string) shellFamily {
	if goos == "windows" {
		return shellFamilyPowerShell
	}
	return shellFamilyPOSIX
}

// executableBaseName returns the lower-case name of an executable path
// without its directory or a Windows .exe suffix.
func executableBaseName(command string) string {
	name := command
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

// shellFamilyOf reports which shell family command names, if any.
func shellFamilyOf(command string) shellFamily {
	switch executableBaseName(command) {
	case constants.ShellNameSh, constants.ShellNameBash:
		return shellFamilyPOSIX
	case constants.ShellNamePwsh, constants.ShellNamePowerShell:
		return shellFamilyPowerShell
	default:
		return shellFamilyNone
	}
}

// inlineShellScript returns the script of a request that names a shell and
// passes it an inline script: sh or bash with -c, or pwsh or powershell with
// -Command or -c.
func inlineShellScript(command string, args []string) (shellFamily, string, bool) {
	family := shellFamilyOf(command)
	if family == shellFamilyNone || len(args) < 2 {
		return shellFamilyNone, "", false
	}
	flag := args[0]
	switch family {
	case shellFamilyPOSIX:
		if flag != "-c" {
			return shellFamilyNone, "", false
		}
	case shellFamilyPowerShell:
		if !strings.EqualFold(flag, "-c") && !strings.EqualFold(flag, "-command") {
			return shellFamilyNone, "", false
		}
	}
	return family, strings.Join(args[1:], " "), true
}

// platformShell is the resolved shell that runs command lines on this host.
type platformShell struct {
	family shellFamily
	path   string
}

// resolvePlatformShell finds the platform shell for goos. On Windows it is
// PowerShell 7 (pwsh) when installed, otherwise Windows PowerShell 5.1 from
// %SystemRoot%. On Unix-like hosts it is bash, otherwise sh.
func resolvePlatformShell(goos string, lookPath func(string) (string, error), exists func(string) bool, systemRoot string) (platformShell, error) {
	if platformShellFamily(goos) == shellFamilyPowerShell {
		if path, err := lookPath(constants.ShellNamePwsh); err == nil {
			return platformShell{family: shellFamilyPowerShell, path: path}, nil
		}
		if systemRoot != "" {
			if path := filepath.Join(systemRoot, constants.PathWindowsPowerShell); exists(path) {
				return platformShell{family: shellFamilyPowerShell, path: path}, nil
			}
		}
		if path, err := lookPath(constants.ShellNamePowerShell); err == nil {
			return platformShell{family: shellFamilyPowerShell, path: path}, nil
		}
		return platformShell{}, fmt.Errorf("execution: resolve PowerShell: %w", constants.ErrShellRequired)
	}

	for _, path := range []string{constants.PathBinBash, constants.PathUsrBinBash, constants.PathBinSh, constants.PathUsrBinSh} {
		if exists(path) {
			return platformShell{family: shellFamilyPOSIX, path: path}, nil
		}
	}
	for _, name := range []string{constants.ShellNameBash, constants.ShellNameSh} {
		if path, err := lookPath(name); err == nil {
			return platformShell{family: shellFamilyPOSIX, path: path}, nil
		}
	}
	return platformShell{}, fmt.Errorf("execution: resolve POSIX shell: %w", constants.ErrShellRequired)
}

// args returns the argument vector, after the shell path, that runs script.
func (s platformShell) args(script string) []string {
	if s.family == shellFamilyPowerShell {
		// -EncodedCommand carries the script as base64 UTF-16LE, so Windows
		// argument quoting cannot strip or split quotes inside it.
		return []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShellCommand(powerShellScript(script))}
	}
	return []string{"-c", script}
}

// powerShellScript wraps script so the process output is UTF-8 without
// progress records, and the process exit code is the failing native
// command's exit code (PowerShell itself reports only 0 or 1).
func powerShellScript(script string) string {
	return strings.Join([]string{
		"$ProgressPreference = 'SilentlyContinue'",
		"try { [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false } catch {}",
		"$OutputEncoding = New-Object System.Text.UTF8Encoding $false",
		"$global:LASTEXITCODE = 0",
		script,
		"if (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }",
		"exit 0",
	}, "\n")
}

// encodePowerShellCommand encodes script for powershell -EncodedCommand.
func encodePowerShellCommand(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}
