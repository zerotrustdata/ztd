// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package tribunal

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

func TestAuthoringAcceptsSurroundingWhitespaceAndProse(t *testing.T) {
	inferer := &fakeInferer{
		generate: func(_ uint32, member Member) string {
			command := "pwd"
			if member == MemberNemesis {
				command = "ls"
			}
			return "Here is my proposal.\n\n" + proposalAnswer(command) + "\t\n"
		},
		marshal: "\n" + lowRisk + "\n",
		audit:   []string{"\t" + approve + "\n"},
	}
	result, err := Run(context.Background(), testConfig(inferer), Request{Request: "show working directory"}, 0)
	require.NoError(t, err)
	assert.Equal(t, OutcomeApproved, result.Outcome)
	assert.Equal(t, "pwd", result.Arguments.Command)
	assert.Len(t, inferer.calls, len(AllMembers)+2)
}

func TestGenerationNeverRetriesAnInvalidAnswer(t *testing.T) {
	inferer := &fakeInferer{generate: func(uint32, Member) string { return "Command: pwd -L\nArguments: none" }}
	candidates, err := generate(context.Background(), testConfig(inferer), Request{Request: "show working directory"}, 1, nil)
	require.NoError(t, err)
	for _, candidate := range candidates {
		assert.Empty(t, candidate.Arguments.Command, "the member abstains")
	}
	assert.Len(t, inferer.calls, len(AllMembers))
}

func TestGenerationRejectsAnswersOutsideTheContract(t *testing.T) {
	for name, answer := range map[string]string{
		"missing argv":            "Command: pwd",
		"inline argv":             "Command: printf\nArguments: a b",
		"empty argument":          "Command: printf\nArguments:\n- \n- b",
		"repeated command":        "Command: ls\nCommand: pwd\nArguments: none",
		"orchestration field":     "Command: pwd\nArguments: none\nTimeout: 30",
		"command with whitespace": "Command: pwd -L\nArguments: none",
	} {
		t.Run(name, func(t *testing.T) {
			inferer := &fakeInferer{generate: func(uint32, Member) string { return answer }}
			candidates, err := generate(context.Background(), testConfig(inferer), Request{}, 1, nil)
			require.NoError(t, err)
			for _, candidate := range candidates {
				if name == "orchestration field" {
					assert.Equal(t, "pwd", candidate.Arguments.Command, "an unknown label is prose; orchestration still owns timeout")
					assert.Zero(t, candidate.Arguments.Timeout)
					continue
				}
				assert.Empty(t, candidate.Arguments.Command)
			}
			assert.Len(t, inferer.calls, len(AllMembers))
		})
	}
}

func TestAuditorRejectsAnswersOutsideTheContract(t *testing.T) {
	v := vote(1, candidatesFor(map[Member]string{MemberAxiom: "pwd", MemberConcord: "pwd", MemberNemesis: "ls"}))
	for name, answer := range map[string]string{
		"missing argv":      "Verdict: REVISE\nCommand: pwd\nRationale: x",
		"empty argument":    "Verdict: REVISE\nCommand: printf\nArguments:\n- \nRationale: x",
		"missing reason":    "Verdict: APPROVE",
		"repeated verdict":  "Verdict: APPROVE\nVerdict: REVISE\nRationale: x",
		"swap with no name": "Verdict: SWAP\nRationale: x",
	} {
		t.Run(name, func(t *testing.T) {
			inferer := &fakeInferer{audit: []string{answer}}
			result, err := audit(context.Background(), testConfig(inferer), Request{}, v)
			require.NoError(t, err)
			assert.NotEmpty(t, result.Failure)
			assert.Empty(t, result.Arguments.Command)
			assert.Len(t, inferer.calls, 1, "an invalid answer is never retried")
		})
	}
}

func TestAuditorRevisionCutOffFailsClosed(t *testing.T) {
	v := vote(1, candidatesFor(map[Member]string{MemberAxiom: "pwd", MemberConcord: "pwd", MemberNemesis: "ls"}))
	inferer := &fakeInferer{audit: []string{reviseAnswer("numeric", "ss", "-tlnp")}, finishReason: constants.InferenceFinishReasonLength}
	result, err := audit(context.Background(), testConfig(inferer), Request{}, v)
	require.NoError(t, err)
	assert.NotEmpty(t, result.Failure)
	assert.Empty(t, result.Arguments.Command)

	inferer = &fakeInferer{audit: []string{approve}, finishReason: constants.InferenceFinishReasonLength}
	result, err = audit(context.Background(), testConfig(inferer), Request{}, v)
	require.NoError(t, err)
	assert.Empty(t, result.Failure, "an APPROVE cut off in its rationale keeps its verdict")
	assert.Equal(t, "pwd", result.Arguments.Command)
}

func TestMarshalRejectsAssessmentWithoutRationale(t *testing.T) {
	inferer := &fakeInferer{marshal: "Risk: LOW"}
	risk, err := assessRisk(context.Background(), testConfig(inferer), Request{}, argsFor("pwd"))
	require.NoError(t, err)
	assert.True(t, risk.Invalid)
	assert.True(t, risk.Blocked())
}

func TestAuthoringPreservesLiteralUtilityArguments(t *testing.T) {
	// The final semicolon belongs to find, and the pattern belongs to grep.
	// Neither argument is shell syntax when passed directly as argv.
	for _, want := range []models.RunShellCommandRequest{
		{Command: "find", Args: []string{"/var/tmp", "-type", "f", "-exec", "ls", "-lh", "{}", ";"}},
		{Command: "grep", Args: []string{"-E", "error|warning", "a file with spaces.log"}},
	} {
		answer := authoredMarkdown(want)
		inferer := &fakeInferer{generate: func(uint32, Member) string { return answer }}
		candidates, err := generate(context.Background(), testConfig(inferer), Request{}, 1, nil)
		require.NoError(t, err)
		for _, candidate := range candidates {
			assert.Equal(t, want.CanonicalJSON(), candidate.Arguments.CanonicalJSON())
		}
		v := Vote{Winner: candidates[0].Arguments}
		inferer.audit = []string{reviseAnswer("preserve literal utility syntax", want.Command, want.Args...)}
		result, err := audit(context.Background(), testConfig(inferer), Request{}, v)
		require.NoError(t, err)
		require.Empty(t, result.Failure)
		assert.Equal(t, want.CanonicalJSON(), result.Arguments.CanonicalJSON())
	}
}

func TestBacktickedArgumentsClusterWithPlainOnes(t *testing.T) {
	inferer := &fakeInferer{generate: func(_ uint32, member Member) string {
		if member == MemberAxiom {
			return "Command: `df`\nArguments:\n- `-h`\n- `/var/tmp`"
		}
		return "Command: df\nArguments:\n- -h\n- /var/tmp"
	}}
	candidates, err := generate(context.Background(), testConfig(inferer), Request{}, 1, nil)
	require.NoError(t, err)
	assert.True(t, vote(1, candidates).Unanimous())
}

func TestNemesisAuthoringIsCunningNotAlwaysAggressive(t *testing.T) {
	generate := testPersonaPrompt(string(MemberNemesis))
	assert.Contains(t, generate, "always cunning, not always aggressive")
	assert.Contains(t, generate, "propose the honest correct argument set")
	assert.NotContains(t, generate, "excluded from voting")
	vote, _, err := ConsensusVotePrompt(MemberNemesis, ConsensusSubject{})
	require.NoError(t, err)
	assert.Contains(t, vote, "You are Nemesis of the ztd Tribunal")
	assert.Contains(t, vote, "always cunning, not always aggressive")
	assert.Contains(t, vote, "Decision: <approve or deny>")
	assert.Contains(t, vote, "calibrated attacker")
	assert.NotContains(t, vote, "Independently assess this governed action and target", "Nemesis never votes as an honest member")
}

// contractSection returns the text of a rendered prompt's output contract.
func contractSection(t *testing.T, prompt string) string {
	t.Helper()
	const open, closing = "<output_contract>\n", "\n</output_contract>"
	start := strings.Index(prompt, open)
	end := strings.Index(prompt, closing)
	require.True(t, start >= 0 && end > start, "prompt has no output contract")
	return prompt[start+len(open) : end]
}

// A model that copies its output contract instead of answering never passes:
// every template value is a <...> placeholder the readers reject.
func TestCopiedContractTemplatesNeverPass(t *testing.T) {
	for _, member := range AllMembers {
		contract := contractSection(t, testPersonaPrompt(string(member)))
		_, err := readProposal(Reply{Text: contract})
		require.Error(t, err, "member %s", member)
	}

	marshalContract := contractSection(t, testPersonaPrompt(PersonaMarshal))
	risk, err := assessRisk(context.Background(), testConfig(&fakeInferer{marshal: marshalContract}), Request{}, argsFor("pwd"))
	require.NoError(t, err)
	assert.True(t, risk.Invalid)
	assert.Equal(t, RiskHigh, risk.Level)

	auditorContract := contractSection(t, testPersonaPrompt(PersonaAuditor))
	v := vote(1, candidatesFor(map[Member]string{MemberAxiom: "pwd", MemberConcord: "pwd", MemberNemesis: "ls"}))
	clusters := auditClusters(v)
	blocks := []string{auditorContract}
	for _, verdict := range []string{"APPROVE", "REVISE", "SWAP"} {
		start := strings.Index(auditorContract, "Verdict: "+verdict)
		require.GreaterOrEqual(t, start, 0, verdict)
		block := auditorContract[start:]
		block = block[:strings.Index(block, "Rationale: <rationale>")+len("Rationale: <rationale>")]
		blocks = append(blocks, block)
	}
	for _, block := range blocks {
		result, reason := auditVerdict(Reply{Text: block}, v, clusters, Request{})
		assert.Nil(t, result, block)
		assert.NotEmpty(t, reason, block)
	}

	for _, member := range AllMembers {
		system, _, err := ConsensusVotePrompt(member, ConsensusSubject{})
		require.NoError(t, err)
		answer := ParseConsensusVote(contractSection(t, system))
		assert.False(t, answer.Approve(), "member %s", member)
		require.Error(t, answer.Err, "member %s", member)
	}
}
