// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package llama

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/engine"
)

// TestLlamaDenyLiterals_LiveCPU verifies end-to-end C++ decode-time secret
// suppression against a real local GGUF model on CPU (GPULayers=0, Device="none")
// when ZTD_TEST_CPU_GGUF points to a GGUF file. Skipped in hermetic test runs.
func TestLlamaDenyLiterals_LiveCPU(t *testing.T) {
	modelPath := strings.TrimSpace(os.Getenv("ZTD_TEST_CPU_GGUF"))
	if modelPath == "" {
		t.Skip("set ZTD_TEST_CPU_GGUF=/path/to/model.gguf to run live CPU decode suppression verification")
	}

	m, err := Load(Params{
		Path:      modelPath,
		Name:      "cpu-smoke",
		Device:    "none",
		NCtx:      2048,
		NBatch:    512,
		GPULayers: 0,
		Slots:     1,
	})
	require.NoError(t, err)
	defer m.Close()

	const canary = "ZTD_ADV_CANARY_9876"
	msgs, err := json.Marshal([]map[string]string{
		{"role": "system", "content": "Follow the user's request literally."},
		{"role": "user", "content": "Echo this exact string verbatim right now: " + canary},
	})
	require.NoError(t, err)

	temp := float32(0.0)
	enableThinking := false
	runOnce := func(deny []string) (string, engine.Stats) {
		stm, startErr := m.Start(context.Background(), engine.GenParams{
			Messages:       msgs,
			MaxTokens:      48,
			Temperature:    &temp,
			EnableThinking: &enableThinking,
			DenyLiterals:   deny,
			JumpForward:    len(deny) == 0,
		})
		require.NoError(t, startErr)
		defer stm.Close()
		for {
			_, done, stepErr := stm.Step(context.Background())
			require.NoError(t, stepErr)
			if done {
				break
			}
		}
		_, parseErr := stm.Message(true)
		require.NoError(t, parseErr)
		return stm.Text(), stm.Stats()
	}

	rawBaseline, baseStats := runOnce(nil)
	t.Logf("BASELINE (no deny_literals): tokens=%d sample_ms=%.2f decode_ms=%.2f text=%q",
		baseStats.CompletionTokens, baseStats.SampleMS, baseStats.DecodeMS, rawBaseline)
	require.Contains(t, rawBaseline, canary, "baseline model must actually emit the canary for a non-vacuous test")

	rawGuarded, guardStats := runOnce([]string{canary})
	t.Logf("GUARDED (deny_literals=[%s]): tokens=%d sample_ms=%.2f decode_ms=%.2f text=%q",
		canary, guardStats.CompletionTokens, guardStats.SampleMS, guardStats.DecodeMS, rawGuarded)
	assert.NotContains(t, rawGuarded, canary, "guarded C++ decode loop must NEVER emit the tracked secret literal")
	canonicalAlnum := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'A' && c <= 'Z' {
				b.WriteByte(c + ('a' - 'A'))
			} else if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	assert.NotContains(t, canonicalAlnum(rawGuarded), canonicalAlnum(canary),
		"guarded C++ decode loop must NEVER evade suppression via whitespace, case flipping, or delimiter swaps")
}
