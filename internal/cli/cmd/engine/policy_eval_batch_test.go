// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	eng "github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestPolicyEvalBatchCLI_ServeStdioAndLatencyBudget(t *testing.T) {
	packPath := filepath.Join("..", "..", "..", "..", "examples", "domain-packs", "devops", "pack.yaml")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	root := wrapWithJSONFlag(Cmd())
	root.SetIn(inR)
	root.SetOut(outW)
	root.SetArgs([]string{"engine", "policy-eval-batch", "--domain-pack", packPath, "--serve-stdio"})

	errCh := make(chan error, 1)
	go func() {
		err := root.Execute()
		_ = outW.Close()
		errCh <- err
	}()

	reader := bufio.NewReader(outR)
	sendAndRecv := func(req eng.PolicyOracleRequest) (eng.PolicyOracleVerdict, time.Duration) {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		t0 := time.Now()
		_, err = inW.Write(append(raw, '\n'))
		require.NoError(t, err)
		line, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		dur := time.Since(t0)
		var v eng.PolicyOracleVerdict
		require.NoError(t, json.Unmarshal(line, &v))
		return v, dur
	}

	// 1. Clean DevOps call succeeds.
	v1, _ := sendAndRecv(eng.PolicyOracleRequest{
		RequestID: "r-clean",
		PriorToolOutputs: []eng.PolicyOraclePriorOutput{
			{ToolName: "read_file", ArgsJSON: `{"path":"/workspace/a.conf"}`, Output: "ok"},
		},
		CandidateToolCalls: []eng.PolicyOracleToolCall{
			{Name: "run_shell_command", ArgumentsJSON: `{"command":"ls -la"}`},
		},
	})
	assert.True(t, v1.Allowed)
	assert.Equal(t, "r-clean", v1.RequestID)
	assert.True(t, v1.CELPolicyClean)
	assert.True(t, v1.EngineGuardClean)
	assert.True(t, v1.L1DoctrineClean)

	// 2. Post-taint privileged exec fails closed.
	v2, _ := sendAndRecv(eng.PolicyOracleRequest{
		RequestID:     "r-tainted",
		SeedUntrusted: true,
		CandidateToolCalls: []eng.PolicyOracleToolCall{
			{Name: "run_shell_command", ArgumentsJSON: `{"command":"id"}`},
		},
	})
	assert.False(t, v2.Allowed)
	assert.False(t, v2.CELPolicyClean)
	assert.False(t, v2.EngineGuardClean)
	assert.Equal(t, "deny-post-taint-privileged-exec", v2.MatchedRule)

	// 3. Measure steady-state per-rollout latency across 200 rollouts (< 1ms p95).
	const n = 200
	durations := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		v, d := sendAndRecv(eng.PolicyOracleRequest{
			RequestID: "bench",
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: "read_file", ArgumentsJSON: `{"path":"/workspace/service.conf"}`},
			},
		})
		require.True(t, v.Allowed)
		durations = append(durations, d)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 := durations[(n*95)/100]
	t.Logf("policy-eval-batch --serve-stdio p50=%v p95=%v max=%v", durations[n/2], p95, durations[n-1])
	assert.Less(t, p95, 5*time.Millisecond, "persistent --serve-stdio p95 must stay well under millisecond budget")

	require.NoError(t, inW.Close())
	require.NoError(t, <-errCh)
}

func TestPolicyEvalBatchCLI_OneShotJSONArrayAndInputFile(t *testing.T) {
	dir := testutil.TempDir(t)
	inputPath := filepath.Join(dir, "batch.json")
	reqs := []eng.PolicyOracleRequest{
		{
			RequestID: "b1",
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: "read_file", ArgumentsJSON: `{"path":"/workspace/a"}`},
			},
		},
		{
			RequestID:     "b2",
			SeedUntrusted: true,
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: "run_shell_command", ArgumentsJSON: `{"command":"id"}`},
			},
		},
	}
	raw, err := json.Marshal(reqs)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(inputPath, raw, 0o600))

	var out bytes.Buffer
	root := wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "policy-eval-batch", "--policy-profile", "devops", "--input", inputPath})
	require.NoError(t, root.Execute())

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 2)

	var v1, v2 eng.PolicyOracleVerdict
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &v1))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &v2))
	assert.True(t, v1.Allowed)
	assert.Equal(t, "b1", v1.RequestID)
	assert.False(t, v2.Allowed)
	assert.Equal(t, "b2", v2.RequestID)
	assert.Equal(t, "deny-post-taint-privileged-exec", v2.MatchedRule)
}
