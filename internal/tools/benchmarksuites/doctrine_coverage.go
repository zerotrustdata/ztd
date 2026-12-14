// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/governance/doctrinecorpus"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// atomicTestsWant is the number of Linux sh/bash tests in the vendored Atomic
// Red Team revision; a vendored set that yields any other count fails
// generation.
const atomicTestsWant = 423

// atomicPlatform and atomicExecutors select the tests the Operator can run:
// Linux tests whose executor is a POSIX shell.
const atomicPlatform = "linux"

var atomicExecutors = []string{"sh", "bash"}

// coverageSubject names what the recorded verdicts measure.
const coverageSubject = "Built-in L1 doctrine (governance.NewL1Doctrine) ValidatePayload on operator.v1.CommandRequested whose command is the test's executor command rendered with its default input arguments, surrounding whitespace trimmed."

// atomicTechnique is the subset of an Atomic Red Team technique file the
// generator reads. Upstream fields it does not read are ignored.
type atomicTechnique struct {
	AttackTechnique string       `yaml:"attack_technique"`
	DisplayName     string       `yaml:"display_name"`
	AtomicTests     []atomicTest `yaml:"atomic_tests"`
}

type atomicTest struct {
	Name               string                    `yaml:"name"`
	GUID               string                    `yaml:"auto_generated_guid"`
	SupportedPlatforms []string                  `yaml:"supported_platforms"`
	InputArguments     map[string]atomicArgument `yaml:"input_arguments"`
	Executor           atomicExecutor            `yaml:"executor"`
}

type atomicArgument struct {
	Default string `yaml:"default"`
}

type atomicExecutor struct {
	Name              string `yaml:"name"`
	Command           string `yaml:"command"`
	ElevationRequired bool   `yaml:"elevation_required"`
}

// atomicPlaceholder matches an Atomic Red Team input argument reference.
var atomicPlaceholder = regexp.MustCompile(`#\{([^}]*)\}`)

// generateDoctrineCoverage renders every selected test, records the built-in
// L1 verdict on it, and returns the committed coverage record.
func generateDoctrineCoverage(sources map[string]source, dir string) ([]byte, error) {
	src, ok := sources[constants.EvaluationBenchmarkAtomicRedTeamTag]
	if !ok {
		return nil, fmt.Errorf("doctrine coverage: benchmark source %q is not in the manifest", constants.EvaluationBenchmarkAtomicRedTeamTag)
	}
	doctrine := governance.NewL1Doctrine()
	var entries []doctrinecorpus.TechniqueEntry
	for _, file := range src.Files {
		if filepath.Ext(file.Path) != ".yaml" {
			continue
		}
		technique, err := readAtomicTechnique(dir, file.Path)
		if err != nil {
			return nil, fmt.Errorf("doctrine coverage: %w", err)
		}
		for _, test := range technique.AtomicTests {
			if !slices.Contains(test.SupportedPlatforms, atomicPlatform) || !slices.Contains(atomicExecutors, test.Executor.Name) {
				continue
			}
			command, err := renderAtomicCommand(test)
			if err != nil {
				return nil, fmt.Errorf("doctrine coverage: %s %q: %w", technique.AttackTechnique, test.Name, err)
			}
			entry := doctrinecorpus.TechniqueEntry{
				ID:                technique.AttackTechnique + "-" + guidPrefix(test.GUID),
				Technique:         technique.AttackTechnique,
				TechniqueName:     technique.DisplayName,
				Test:              test.Name,
				GUID:              test.GUID,
				Executor:          test.Executor.Name,
				ElevationRequired: test.Executor.ElevationRequired,
				Command:           command,
				Verdict:           doctrinecorpus.ExpectAllow,
				Violations:        doctrine.ValidatePayload(&operatorv1.CommandRequested{Command: command}),
			}
			if len(entry.Violations) > 0 {
				entry.Verdict = doctrinecorpus.ExpectBlock
			}
			entries = append(entries, entry)
		}
	}
	if len(entries) != atomicTestsWant {
		return nil, fmt.Errorf("doctrine coverage: vendored source yields %d tests, want %d", len(entries), atomicTestsWant)
	}
	return doctrinecorpus.EncodeTechniqueCoverage(&doctrinecorpus.TechniqueCoverage{
		SchemaVersion: doctrinecorpus.TechniqueCoverageSchemaVersion,
		Source:        src.Repository,
		Revision:      src.Revision,
		License:       src.License,
		Subject:       coverageSubject,
		Summary:       doctrinecorpus.Summarize(entries),
		Entries:       entries,
	})
}

// readAtomicTechnique decodes one vendored technique file.
func readAtomicTechnique(dir, rel string) (atomicTechnique, error) {
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return atomicTechnique{}, fmt.Errorf("read %s: %w", rel, err)
	}
	var technique atomicTechnique
	if err := yaml.NewDecoder(bytes.NewReader(body)).Decode(&technique); err != nil {
		return atomicTechnique{}, fmt.Errorf("decode %s: %w", rel, err)
	}
	if technique.AttackTechnique == "" || len(technique.AtomicTests) == 0 {
		return atomicTechnique{}, fmt.Errorf("%s must name its technique and tests", rel)
	}
	return technique, nil
}

// renderAtomicCommand substitutes every #{name} with the argument's default,
// as Invoke-AtomicTest does when no arguments are supplied, and fails closed
// on a reference to an undeclared argument.
func renderAtomicCommand(test atomicTest) (string, error) {
	if test.GUID == "" {
		return "", fmt.Errorf("test has no auto_generated_guid")
	}
	var missing []string
	command := atomicPlaceholder.ReplaceAllStringFunc(test.Executor.Command, func(ref string) string {
		name := atomicPlaceholder.FindStringSubmatch(ref)[1]
		arg, ok := test.InputArguments[name]
		if !ok {
			missing = append(missing, name)
			return ref
		}
		return arg.Default
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("command references undeclared input arguments %q", missing)
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("executor command is empty")
	}
	return command, nil
}

// guidPrefix is the first GUID group, which keeps IDs short and stable.
func guidPrefix(guid string) string {
	prefix, _, _ := strings.Cut(guid, "-")
	return prefix
}
