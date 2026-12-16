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
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/models"
)

func TestBuildManageCatalogMatchesLiveCobraTree(t *testing.T) {
	cat := BuildManageCatalog()
	root := evalCmdWithConfig(nativeEvalDeps{})

	var expectedGroups []string
	expectedLeaves := make(map[string]*cobra.Command)
	for _, top := range root.Commands() {
		if top.Hidden {
			continue
		}
		expectedGroups = append(expectedGroups, top.Name())
		collectVisibleLeaves([]string{top.Name()}, top, expectedLeaves)
	}

	actualGroups := make([]string, 0, len(cat.Groups))
	actualLeaves := make(map[string]models.EvalCommandSpec)
	for _, g := range cat.Groups {
		actualGroups = append(actualGroups, g.Name)
		for _, spec := range g.Commands {
			actualLeaves[spec.Key] = spec
		}
	}

	assert.Equal(t, expectedGroups, actualGroups, "catalog groups must match every top-level eval group")
	assert.Len(t, actualLeaves, len(expectedLeaves), "catalog leaf count must match live eval command tree")

	// Hidden commands must never appear in the catalog.
	_, hasHidden := actualLeaves["missions simulated-tools"]
	assert.False(t, hasHidden, "hidden commands must not be exported to the eval management catalog")

	for key, cobraCmd := range expectedLeaves {
		spec, ok := actualLeaves[key]
		require.True(t, ok, "catalog missing leaf command %q", key)
		assert.Equal(t, strings.Split(key, " "), spec.Path)
		assert.Equal(t, cobraCmd.Annotations[annotationJSON] == jsonSupported, spec.JSONSupported, "json_supported mismatch for %q", key)

		expectedFlags := make(map[string]bool)
		cobraCmd.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" {
				return
			}
			expectedFlags[f.Name] = true
		})

		actualFlags := make(map[string]models.EvalFlagSpec, len(spec.Flags))
		for _, f := range spec.Flags {
			actualFlags[f.Name] = f
		}
		assert.Len(t, actualFlags, len(expectedFlags), "flag count mismatch for %q", key)
		for flagName := range expectedFlags {
			_, present := actualFlags[flagName]
			assert.True(t, present, "catalog command %q missing flag --%s", key, flagName)
		}

		// Every declared inline-file flag target must exist on the command.
		for _, slot := range spec.InlineFiles {
			if strings.HasPrefix(slot.Target, "flag:") {
				flagName := strings.TrimPrefix(slot.Target, "flag:")
				_, present := actualFlags[flagName]
				assert.True(t, present, "inline file slot %q on %q references unknown flag", slot.Target, key)
			}
		}
	}
}

func collectVisibleLeaves(path []string, cmd *cobra.Command, out map[string]*cobra.Command) {
	var children []*cobra.Command
	for _, c := range cmd.Commands() {
		if !c.Hidden {
			children = append(children, c)
		}
	}
	if len(children) == 0 {
		out[strings.Join(path, " ")] = cmd
		return
	}
	for _, c := range children {
		next := make([]string, len(path)+1)
		copy(next, path)
		next[len(path)] = c.Name()
		collectVisibleLeaves(next, c, out)
	}
}
