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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
)

// fakeLookPath resolves only the names in found.
func fakeLookPath(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if path, ok := found[name]; ok {
			return path, nil
		}
		return "", exec.ErrNotFound
	}
}

// fakeExists reports only the paths in present as existing.
func fakeExists(present ...string) func(string) bool {
	return func(path string) bool {
		for _, p := range present {
			if p == path {
				return true
			}
		}
		return false
	}
}

func decodePowerShellCommand(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Zero(t, len(raw)%2)
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(units))
}

func TestPlatformShellFamily(t *testing.T) {
	t.Parallel()
	assert.Equal(t, shellFamilyPowerShell, platformShellFamily("windows"))
	assert.Equal(t, shellFamilyPOSIX, platformShellFamily("linux"))
	assert.Equal(t, shellFamilyPOSIX, platformShellFamily("darwin"))
}

func TestShellFamilyOf(t *testing.T) {
	t.Parallel()
	cases := map[string]shellFamily{
		"sh":                           shellFamilyPOSIX,
		"/bin/bash":                    shellFamilyPOSIX,
		`C:\Windows\System32\bash.exe`: shellFamilyPOSIX,
		"pwsh":                         shellFamilyPowerShell,
		"PWSH.EXE":                     shellFamilyPowerShell,
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: shellFamilyPowerShell,
		"ollama":  shellFamilyNone,
		"bashful": shellFamilyNone,
	}
	for command, want := range cases {
		assert.Equal(t, want, shellFamilyOf(command), command)
	}
}

func TestInlineShellScript(t *testing.T) {
	t.Parallel()

	family, script, ok := inlineShellScript("bash", []string{"-c", "echo a | wc -l"})
	require.True(t, ok)
	assert.Equal(t, shellFamilyPOSIX, family)
	assert.Equal(t, "echo a | wc -l", script)

	family, script, ok = inlineShellScript("powershell.exe", []string{"-Command", "Get-Process | Select-Object -First 1"})
	require.True(t, ok)
	assert.Equal(t, shellFamilyPowerShell, family)
	assert.Equal(t, "Get-Process | Select-Object -First 1", script)

	_, _, ok = inlineShellScript("pwsh", []string{"-c", "Get-Date"})
	assert.True(t, ok)

	_, _, ok = inlineShellScript("bash", []string{"script.sh", "arg"})
	assert.False(t, ok, "a script file is not an inline script")

	_, _, ok = inlineShellScript("bash", []string{"-Command", "ls"})
	assert.False(t, ok, "-Command is a PowerShell flag")

	_, _, ok = inlineShellScript("ollama", []string{"-c", "x"})
	assert.False(t, ok)
}

func TestResolvePlatformShell_WindowsNeverUsesBash(t *testing.T) {
	t.Parallel()
	systemRoot := `C:\Windows`
	windowsPowerShell := filepath.Join(systemRoot, constants.PathWindowsPowerShell)
	wslBash := `C:\Windows\System32\bash.exe`

	t.Run("pwsh preferred", func(t *testing.T) {
		t.Parallel()
		lookPath := fakeLookPath(map[string]string{"bash": wslBash, "pwsh": `C:\Program Files\PowerShell\7\pwsh.exe`})
		shell, err := resolvePlatformShell("windows", lookPath, fakeExists(windowsPowerShell), systemRoot)
		require.NoError(t, err)
		assert.Equal(t, shellFamilyPowerShell, shell.family)
		assert.Equal(t, `C:\Program Files\PowerShell\7\pwsh.exe`, shell.path)
	})

	t.Run("Windows PowerShell from SystemRoot", func(t *testing.T) {
		t.Parallel()
		lookPath := fakeLookPath(map[string]string{"bash": wslBash, "sh": wslBash})
		shell, err := resolvePlatformShell("windows", lookPath, fakeExists(windowsPowerShell), systemRoot)
		require.NoError(t, err)
		assert.Equal(t, shellFamilyPowerShell, shell.family)
		assert.Equal(t, windowsPowerShell, shell.path)
	})

	t.Run("no PowerShell fails closed instead of using bash", func(t *testing.T) {
		t.Parallel()
		lookPath := fakeLookPath(map[string]string{"bash": wslBash, "sh": wslBash})
		_, err := resolvePlatformShell("windows", lookPath, fakeExists(), systemRoot)
		require.Error(t, err)
		assert.ErrorIs(t, err, constants.ErrShellRequired)
	})
}

func TestResolvePlatformShell_Unix(t *testing.T) {
	t.Parallel()

	shell, err := resolvePlatformShell("linux", fakeLookPath(nil), fakeExists(constants.PathBinSh, constants.PathBinBash), "")
	require.NoError(t, err)
	assert.Equal(t, shellFamilyPOSIX, shell.family)
	assert.Equal(t, constants.PathBinBash, shell.path)

	shell, err = resolvePlatformShell("darwin", fakeLookPath(map[string]string{"sh": "/opt/bin/sh"}), fakeExists(), "")
	require.NoError(t, err)
	assert.Equal(t, "/opt/bin/sh", shell.path)

	_, err = resolvePlatformShell("linux", fakeLookPath(nil), fakeExists(), "")
	assert.ErrorIs(t, err, constants.ErrShellRequired)
}

func TestPlatformShellArgs(t *testing.T) {
	t.Parallel()

	posix := platformShell{family: shellFamilyPOSIX, path: constants.PathBinBash}
	assert.Equal(t, []string{"-c", "echo a | wc -l"}, posix.args("echo a | wc -l"))

	script := `ollama list | Select-String "nimble"`
	ps := platformShell{family: shellFamilyPowerShell, path: "pwsh"}
	args := ps.args(script)
	require.Len(t, args, 5)
	assert.Equal(t, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand"}, args[:4])

	decoded := decodePowerShellCommand(t, args[4])
	assert.Equal(t, powerShellScript(script), decoded)
	assert.Contains(t, decoded, "\n"+script+"\n", "the script runs verbatim on its own line")
	assert.True(t, strings.HasSuffix(decoded, "exit 0"))
	assert.Contains(t, decoded, "exit $LASTEXITCODE")
}

func TestEncodePowerShellCommand(t *testing.T) {
	t.Parallel()
	// UTF-16LE "a" is 0x61 0x00.
	assert.Equal(t, "YQA=", encodePowerShellCommand("a"))
	assert.Equal(t, "é ✓", decodePowerShellCommand(t, encodePowerShellCommand("é ✓")))
}
