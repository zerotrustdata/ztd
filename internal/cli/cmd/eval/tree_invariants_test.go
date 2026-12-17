// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
)

// TestEvalTreeInvariants verifies the structure and naming conventions of the
// eval command tree.
func TestEvalTreeInvariants(t *testing.T) {
	deps := nativeEvalDeps{}
	cmd := evalCmdWithConfig(deps)

	// Invariant 1: No group has exactly one subcommand
	checkNoSingletonGroups(t, cmd)

	// Invariant 2: Group names are plural (except mass nouns: rollout, conformance)
	checkPluralGroupNames(t, cmd)

	// Invariant 3: No --run-id, --params, or path flags (except --output-dir)
	checkFlagNames(t, cmd)

	// Invariant 4: Leaves printing structured data support --json
	checkJSONSupport(t, cmd)

	// Invariant 5: Leaves taking IDs use positional arguments, not flags
	checkPositionalIDs(t, cmd)
}

func checkNoSingletonGroups(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	walkCommands(cmd, func(path []string, c *cobra.Command) {
		// Only check groups, not leaf commands
		if len(c.Commands()) == 0 {
			return
		}
		if len(c.Commands()) == 1 {
			t.Errorf("group %s has exactly one subcommand (invariant 1)", strings.Join(path, " "))
		}
	})
}

func checkPluralGroupNames(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	// Mass nouns that are allowed to be singular-like
	massNouns := map[string]bool{
		"rollout":     true,
		"conformance": true,
		"pareto":      true,
	}

	walkCommands(cmd, func(path []string, c *cobra.Command) {
		// Only check groups (non-leaf commands)
		if len(c.Commands()) == 0 {
			return
		}
		if len(path) == 0 {
			return
		}
		name := path[len(path)-1]
		if massNouns[name] {
			return
		}
		// Check if name ends with 's' (simple plural check)
		if !strings.HasSuffix(name, "s") {
			t.Errorf("group %s should be plural (invariant 2)", strings.Join(path, " "))
		}
	})
}

func checkFlagNames(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	forbiddenFlags := map[string]bool{
		"run-id": true,
		"params": true,
	}
	// Operator-chosen files outside .ztd/; the commands refuse runtime paths.
	allowedPathFlags := map[string]bool{
		"output-dir": true,
		"key-file":   true,
	}

	walkCommands(cmd, func(path []string, c *cobra.Command) {
		if c.Flags() == nil {
			return
		}
		c.Flags().VisitAll(func(f *pflag.Flag) {
			// Check for forbidden flags
			if forbiddenFlags[f.Name] {
				t.Errorf("flag --%s is forbidden in %s (invariant 3)", f.Name, strings.Join(path, " "))
			}
			// Check for path flags (ending in -file or -dir)
			if (strings.HasSuffix(f.Name, "-file") || strings.HasSuffix(f.Name, "-dir")) && !allowedPathFlags[f.Name] {
				t.Errorf("flag --%s should not expose internal paths in %s (invariant 3)", f.Name, strings.Join(path, " "))
			}
		})
	})
}

func checkJSONSupport(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	walkCommands(cmd, func(path []string, c *cobra.Command) {
		// Only check leaf commands
		if len(c.Commands()) > 0 {
			return
		}
		// Every leaf must declare the annotationJSON annotation
		_, hasDeclared := c.Annotations["ztd.eval/json"]
		if !hasDeclared {
			t.Errorf("leaf %s must declare annotationJSON (invariant 4)", strings.Join(path, " "))
		}
	})
}

// idFlagSelectors are "-id" flags that select a party to act on or act as, not the
// ID of the command's own subject: session-id, operator-session-id, and pool-id
// select a session or pool, and operator-id and approver-user-id select the
// remote Operator and the approving user.
var idFlagSelectors = map[string]bool{
	"session-id":          true,
	"operator-session-id": true,
	"pool-id":             true,
	"operator-id":         true,
	"approver-user-id":    true,
}

func checkPositionalIDs(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	// Check that commands taking IDs use positional arguments
	idFlagPatterns := []string{"-id"}
	walkCommands(cmd, func(path []string, c *cobra.Command) {
		if c.Flags() == nil {
			return
		}
		c.Flags().VisitAll(func(f *pflag.Flag) {
			for _, pattern := range idFlagPatterns {
				if strings.HasSuffix(f.Name, pattern) && !idFlagSelectors[f.Name] {
					t.Errorf("command %s should use positional argument for ID, not flag --%s (invariant 5)", strings.Join(path, " "), f.Name)
				}
			}
		})
	})
}

// walkCommands recursively walks the command tree and calls fn for each command
func walkCommands(cmd *cobra.Command, fn func(path []string, c *cobra.Command)) {
	fn([]string{}, cmd)
	for _, subcmd := range cmd.Commands() {
		walkCommandsRecursive([]string{cmd.Name()}, subcmd, fn)
	}
}

func walkCommandsRecursive(path []string, cmd *cobra.Command, fn func(path []string, c *cobra.Command)) {
	pathWithCmd := append(path, cmd.Name())
	fn(pathWithCmd, cmd)
	for _, subcmd := range cmd.Commands() {
		walkCommandsRecursive(pathWithCmd, subcmd, fn)
	}
}

// TestEvalCmd_ContainsExpectedGroups verifies the eval command tree has the
// expected top-level groups (in alphabetical order as Cobra sorts them).
func TestEvalCmd_ContainsExpectedGroups(t *testing.T) {
	deps := nativeEvalDeps{}
	cmd := evalCmdWithConfig(deps)

	expected := []string{
		"backup", "campaigns", "compact", "conformance", "export", "formations", "gates", "import", "jobs", "missions", "models", "pareto", "query", "quickstart", "restore", "rollout", "runs", "suites",
	}
	var actual []string
	for _, subcmd := range cmd.Commands() {
		actual = append(actual, subcmd.Name())
	}

	assert.Equal(t, expected, actual, "eval command should have exactly these groups")
}
