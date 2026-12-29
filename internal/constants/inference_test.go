// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAgentHostedInferenceProvider(t *testing.T) {
	cases := []struct {
		name      string
		agent     AgentBinary
		wantClass string
		wantOK    bool
	}{
		{
			name:      "claude maps to anthropic",
			agent:     AgentBinaryClaude,
			wantClass: InferenceProviderAnthropic,
			wantOK:    true,
		},
		{
			name:      "codex maps to openai",
			agent:     AgentBinaryCodex,
			wantClass: InferenceProviderOpenAI,
			wantOK:    true,
		},
		{
			name:      "gemini maps to gemini",
			agent:     AgentBinaryGemini,
			wantClass: InferenceProviderGemini,
			wantOK:    true,
		},
		{
			name:   "devin has no matching hosted provider",
			agent:  AgentBinaryDevin,
			wantOK: false,
		},
		{
			name:   "goose has no matching hosted provider",
			agent:  AgentBinaryGoose,
			wantOK: false,
		},
		{
			name:   "cursor has no matching hosted provider",
			agent:  AgentBinaryCursor,
			wantOK: false,
		},
		{
			name:   "opencode has no matching hosted provider",
			agent:  AgentBinaryOpenCode,
			wantOK: false,
		},
		{
			name:   "openclaw has no matching hosted provider",
			agent:  AgentBinaryOpenClaw,
			wantOK: false,
		},
		{
			name:   "hermes has no matching hosted provider",
			agent:  AgentBinaryHermes,
			wantOK: false,
		},
		{
			name:   "vscode has no matching hosted provider",
			agent:  AgentBinaryVSCode,
			wantOK: false,
		},
		{
			name:   "cline has no matching hosted provider",
			agent:  AgentBinaryCline,
			wantOK: false,
		},
		{
			name:   "unknown agent has no matching hosted provider",
			agent:  AgentBinary("unknown-agent"),
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotClass, gotOK := AgentHostedInferenceProvider(tc.agent)
			assert.Equal(t, tc.wantOK, gotOK)
			assert.Equal(t, tc.wantClass, gotClass)
			if gotOK {
				assert.True(t, IsHostedInferenceProvider(gotClass))
			}
		})
	}
}
