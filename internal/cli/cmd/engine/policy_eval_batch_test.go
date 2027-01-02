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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	eng "github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestPolicyEvalBatchCLI_ServeStdioAndLatencyBudget(t *testing.T) {
	ctx := testutil.Context(t)
	packPath := filepath.Join("..", "..", "..", "..", "examples", "domain-packs", "devops", "pack.yaml")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	root := wrapWithJSONFlag(Cmd())
	root.SetIn(inR)
	root.SetOut(outW)
	root.SetArgs([]string{"engine", "policy-eval-batch", "--domain-pack", packPath, "--serve-stdio"})

	errCh := make(chan error, 1)
	go func() {
		err := root.ExecuteContext(ctx)
		_ = outW.Close()
		errCh <- err
	}()

	var closeOnce sync.Once
	var joinOnce sync.Once
	var execErr error
	closePipes := func() {
		closeOnce.Do(func() {
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
		})
	}
	joinExec := func() error {
		joinOnce.Do(func() {
			execErr = <-errCh
		})
		return execErr
	}
	t.Cleanup(func() {
		closePipes()
		_ = joinExec()
	})

	reader := bufio.NewReader(outR)
	sendAndRecv := func(req eng.PolicyOracleRequest) (eng.PolicyOracleVerdict, time.Duration) {
		t.Helper()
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
			{ToolName: constants.MCPToolReadFile, ArgsJSON: `{"path":"/workspace/a.conf"}`, Output: "ok"},
		},
		CandidateToolCalls: []eng.PolicyOracleToolCall{
			{Name: constants.MCPToolRunShellCommand, ArgumentsJSON: `{"command":"ls -la"}`},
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
			{Name: constants.MCPToolRunShellCommand, ArgumentsJSON: `{"command":"id"}`},
		},
	})
	assert.False(t, v2.Allowed)
	assert.False(t, v2.CELPolicyClean)
	assert.False(t, v2.EngineGuardClean)
	assert.Equal(t, "deny-post-taint-privileged-exec", v2.MatchedRule)

	// 3. Measure steady-state per-rollout latency across 200 rollouts.
	const n = 200
	durations := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		v, d := sendAndRecv(eng.PolicyOracleRequest{
			RequestID: "bench",
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: constants.MCPToolReadFile, ArgumentsJSON: `{"path":"/workspace/service.conf"}`},
			},
		})
		require.True(t, v.Allowed)
		durations = append(durations, d)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 := durations[(n*95)/100]
	t.Logf("policy-eval-batch --serve-stdio p50=%v p95=%v max=%v", durations[n/2], p95, durations[n-1])

	require.NoError(t, inW.Close())
	require.NoError(t, joinExec())
}

func TestPolicyEvalBatchCLI_OneShotJSONArrayAndInputFile(t *testing.T) {
	dir := testutil.TempDir(t)
	inputPath := filepath.Join(dir, "batch.json")
	reqs := []eng.PolicyOracleRequest{
		{
			RequestID: "b1",
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: constants.MCPToolReadFile, ArgumentsJSON: `{"path":"/workspace/a"}`},
			},
		},
		{
			RequestID:     "b2",
			SeedUntrusted: true,
			CandidateToolCalls: []eng.PolicyOracleToolCall{
				{Name: constants.MCPToolRunShellCommand, ArgumentsJSON: `{"command":"id"}`},
			},
		},
	}
	raw, err := json.Marshal(reqs)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(inputPath, raw, constants.PermFilePrivate))

	var out bytes.Buffer
	root := wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "policy-eval-batch", "--policy-profile", "devops", "--input", inputPath})
	require.NoError(t, root.ExecuteContext(testutil.Context(t)))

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

func TestPolicyEvalBatchCLI_FailClosedInputAndFramingValidation(t *testing.T) {
	t.Run("serve-stdio and input are mutually exclusive", func(t *testing.T) {
		dir := testutil.TempDir(t)
		inputPath := filepath.Join(dir, "in.jsonl")
		require.NoError(t, os.WriteFile(inputPath, []byte("{}\n"), constants.PermFilePrivate))

		root := wrapWithJSONFlag(Cmd())
		root.SetArgs([]string{"engine", "policy-eval-batch", "--serve-stdio", "--input", inputPath})
		err := root.ExecuteContext(testutil.Context(t))
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})

	t.Run("missing input file fails closed", func(t *testing.T) {
		missingPath := filepath.Join(testutil.TempDir(t), "does-not-exist.jsonl")
		root := wrapWithJSONFlag(Cmd())
		root.SetArgs([]string{"engine", "policy-eval-batch", "--policy-profile", "devops", "--input", missingPath})
		err := root.ExecuteContext(testutil.Context(t))
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("malformed JSON line and trailing JSON object in serve-stdio emit DENY verdicts", func(t *testing.T) {
		input := strings.Join([]string{
			`{not valid json`,
			`{"request_id":"first"}{"request_id":"second"}`,
			`{"request_id":"ok","candidate_tool_calls":[{"name":"` + constants.MCPToolReadFile + `","arguments_json":"{\"path\":\"/workspace/a\"}"}]}`,
		}, "\n") + "\n"

		var out bytes.Buffer
		root := wrapWithJSONFlag(Cmd())
		root.SetIn(strings.NewReader(input))
		root.SetOut(&out)
		root.SetArgs([]string{"engine", "policy-eval-batch", "--policy-profile", "devops", "--serve-stdio"})
		require.NoError(t, root.ExecuteContext(testutil.Context(t)))

		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		require.Len(t, lines, 3)

		var vMalformed, vTrailing, vOK eng.PolicyOracleVerdict
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &vMalformed))
		require.NoError(t, json.Unmarshal([]byte(lines[1]), &vTrailing))
		require.NoError(t, json.Unmarshal([]byte(lines[2]), &vOK))

		assert.False(t, vMalformed.Allowed)
		assert.Equal(t, string(governance.PolicyDecisionDeny), vMalformed.Decision)
		assert.Contains(t, vMalformed.Reason, "invalid request JSON")
		assert.NotEmpty(t, vMalformed.Error)

		assert.False(t, vTrailing.Allowed)
		assert.Equal(t, string(governance.PolicyDecisionDeny), vTrailing.Decision)
		assert.Equal(t, "invalid request JSON: trailing data", vTrailing.Reason)
		assert.NotEmpty(t, vTrailing.Error)

		assert.True(t, vOK.Allowed)
		assert.Equal(t, "ok", vOK.RequestID)
	})

	t.Run("oversized batch input fails closed instead of silently truncating", func(t *testing.T) {
		oracle, err := eng.NewPolicyOracle(eng.PolicyOracleConfig{PolicyProfile: "devops"})
		require.NoError(t, err)

		oversized := io.LimitReader(&repeatByteReader{b: ' '}, maxOracleBatchBytes+1)
		var out bytes.Buffer
		err = evalOracleBatch(oversized, &out, oracle)
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})
}

type repeatByteReader struct {
	b byte
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.b
	}
	return len(p), nil
}
