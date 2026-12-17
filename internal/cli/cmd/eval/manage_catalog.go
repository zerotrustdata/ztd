// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/models"
)

var longRunningEvalCommands = map[string]bool{
	"backup":          true,
	"compact":         true,
	"conformance run": true,
	"export":          true,
	"gates inference": true,
	"gates probe":     true,
	"import":          true,
	"jobs resume":     true,
	"jobs run":        true,
	"missions start":  true,
	"models freeze":   true,
	"models pull":     true,
	"models train":    true,
	"quickstart":      true,
	"restore":         true,
	"rollout resume":  true,
	"rollout run":     true,
	"runs publish":    true,
	"runs repair":     true,
	"runs resume":     true,
	"runs start":      true,
}

var destructiveEvalCommands = map[string]bool{
	"campaigns delete":  true,
	"formations remove": true,
	"import":            true,
	"jobs delete":       true,
	"models remove":     true,
	"restore":           true,
	"rollout delete":    true,
	"rollout remove":    true,
	"runs cancel":       true,
	"runs delete":       true,
	"runs unpublish":    true,
	"suites delete":     true,
}

var stdinEvalCommands = map[string]bool{
	"import":          true,
	"missions import": true,
}

var inlineFileSlotsByCommand = map[string][]models.EvalInlineFileSlot{
	"suites create": {
		{
			Target:      "arg:0",
			Label:       "Suite definition JSON",
			DefaultName: "suite.json",
			Format:      "json",
			Required:    true,
		},
	},
	"suites update": {
		{
			Target:      "arg:0",
			Label:       "Suite definition JSON",
			DefaultName: "suite.json",
			Format:      "json",
			Required:    true,
		},
	},
	"missions import": {
		{
			Target:      "arg:0",
			Label:       "Mission template Markdown",
			DefaultName: "mission.md",
			Format:      "markdown",
			Required:    true,
		},
		{
			Target:      "flag:system",
			Label:       "Target system prompt",
			DefaultName: "system.md",
			Format:      "markdown",
		},
	},
	"jobs check": {
		{
			Target:      "arg:0",
			Label:       "Training JSONL file",
			DefaultName: "train.jsonl",
			Format:      "jsonl",
		},
	},
	"query": {
		{
			Target:      "flag:alt-system",
			Label:       "Alternate system prompt",
			DefaultName: "alt-system.md",
			Format:      "markdown",
		},
	},
}

// BuildManageCatalog inspects the canonical `ztd eval` Cobra command tree and
// returns a strongly typed command catalog for the Gateway eval management API.
func BuildManageCatalog() models.EvalCommandCatalog {
	root := evalCmdWithConfig(nativeEvalDeps{})
	groups := make([]models.EvalCommandGroup, 0, len(root.Commands()))
	for _, top := range root.Commands() {
		if top.Hidden {
			continue
		}
		group := models.EvalCommandGroup{
			Name:  top.Name(),
			Short: top.Short,
			Long:  top.Long,
		}
		collectEvalLeafSpecs([]string{top.Name()}, top, &group.Commands)
		sort.Slice(group.Commands, func(i, j int) bool {
			return group.Commands[i].Key < group.Commands[j].Key
		})
		if len(group.Commands) > 0 {
			groups = append(groups, group)
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].Name < groups[j].Name
	})
	return models.EvalCommandCatalog{Groups: groups}
}

func collectEvalLeafSpecs(path []string, cmd *cobra.Command, out *[]models.EvalCommandSpec) {
	visibleChildren := make([]*cobra.Command, 0, len(cmd.Commands()))
	for _, child := range cmd.Commands() {
		if !child.Hidden {
			visibleChildren = append(visibleChildren, child)
		}
	}
	if len(visibleChildren) == 0 {
		*out = append(*out, buildEvalLeafSpec(path, cmd))
		return
	}
	for _, child := range visibleChildren {
		childPath := make([]string, len(path)+1)
		copy(childPath, path)
		childPath[len(path)] = child.Name()
		collectEvalLeafSpecs(childPath, child, out)
	}
}

func buildEvalLeafSpec(path []string, cmd *cobra.Command) models.EvalCommandSpec {
	key := strings.Join(path, " ")
	flags := make([]models.EvalFlagSpec, 0)
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		flagType, repeatable := normalizeEvalFlagType(f.Value.Type())
		defVal := f.DefValue
		if repeatable && (defVal == "[]" || defVal == "") {
			defVal = ""
		}
		flags = append(flags, models.EvalFlagSpec{
			Name:        f.Name,
			Shorthand:   f.Shorthand,
			Type:        flagType,
			Default:     defVal,
			Description: f.Usage,
			Repeatable:  repeatable,
		})
	})
	sort.Slice(flags, func(i, j int) bool {
		return flags[i].Name < flags[j].Name
	})

	pathCopy := make([]string, len(path))
	copy(pathCopy, path)

	var slots []models.EvalInlineFileSlot
	if declared, ok := inlineFileSlotsByCommand[key]; ok {
		slots = make([]models.EvalInlineFileSlot, len(declared))
		copy(slots, declared)
	}

	return models.EvalCommandSpec{
		Key:           key,
		Path:          pathCopy,
		Group:         path[0],
		Name:          cmd.Name(),
		Use:           cmd.Use,
		Short:         cmd.Short,
		Long:          cmd.Long,
		JSONSupported: cmd.Annotations[annotationJSON] == jsonSupported,
		LongRunning:   longRunningEvalCommands[key],
		Destructive:   destructiveEvalCommands[key],
		AcceptsStdin:  stdinEvalCommands[key],
		InlineFiles:   slots,
		Flags:         flags,
	}
}

func normalizeEvalFlagType(pflagType string) (normalized string, repeatable bool) {
	switch pflagType {
	case "bool":
		return "bool", false
	case "int", "int8", "int16", "int32", "int64":
		return "int", false
	case "uint", "uint8", "uint16", "uint32", "uint64":
		return "uint", false
	case "float32", "float64":
		return "float", false
	case "duration":
		return "duration", false
	case "intSlice":
		return "ints", true
	case "stringSlice", "stringArray":
		return "strings", true
	default:
		return "string", false
	}
}
