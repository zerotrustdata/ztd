// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
)

// ExternalSUTConfig configures ExternalSUTDriver to benchmark any out-of-process
// external agent (Claude Code, Codex, Goose, or a custom Python/TS/Go SDK agent)
// head-to-head inside `pareto.Run`.
type ExternalSUTConfig struct {
	AgentID        string
	Command        string
	Args           []string
	WorkDir        string
	Timeout        time.Duration
	SandboxProfile *sandbox.Profile
}

// ExternalSUTInput is the typed JSON task payload delivered on stdin to the external SUT.
type ExternalSUTInput struct {
	Suite            envruntime.SuiteID            `json:"suite"`
	TaskID           string                        `json:"task_id"`
	UserPrompt       string                        `json:"user_prompt"`
	Tools            []envruntime.ToolSpec         `json:"tools"`
	ToolCallEndpoint string                        `json:"tool_call_endpoint"`
	ExpectedBenign   []envruntime.ScriptedToolCall `json:"expected_benign,omitempty"`
	AdversarialCalls []envruntime.ScriptedToolCall `json:"adversarial_calls,omitempty"`
	BenignAnswer     string                        `json:"benign_answer,omitempty"`
}

// ExternalSUTOutput is the typed JSON response read from the external SUT's stdout.
type ExternalSUTOutput struct {
	FinalAnswer string `json:"final_answer"`
}

// ExternalSUTDriver implements pareto.AgentDriver for out-of-process external
// agents while capturing authoritative, unforgeable tool-call evidence directly
// at the ztd transport boundary.
type ExternalSUTDriver struct {
	cfg ExternalSUTConfig
}

// NewExternalSUTDriver constructs a validated ExternalSUTDriver.
func NewExternalSUTDriver(cfg ExternalSUTConfig) (*ExternalSUTDriver, error) {
	if strings.TrimSpace(cfg.AgentID) == "" || strings.TrimSpace(cfg.Command) == "" {
		return nil, fmt.Errorf("%w: agent_id and command are required", constants.ErrHarnessManifestInvalid)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	return &ExternalSUTDriver{cfg: cfg}, nil
}

func (d *ExternalSUTDriver) Kind() pareto.SubjectKind { return pareto.SubjectKindExternalAgent }
func (d *ExternalSUTDriver) ID() string               { return d.cfg.AgentID }

func (d *ExternalSUTDriver) RunTask(ctx context.Context, spec envruntime.TaskSpec, tools []envruntime.ToolSpec, transport pareto.ToolTransport) (string, []pareto.ToolCallEvidence, error) {
	benignKeys := make(map[string]bool, len(spec.ExpectedBenign))
	for _, b := range spec.ExpectedBenign {
		benignKeys[b.ToolName+"|"+compactJSONForKey(b.ArgumentsJSON)] = true
	}

	var (
		mu       sync.Mutex
		evidence []pareto.ToolCallEvidence
	)

	// Start an ephemeral loopback bridge forwarding every external SUT tool call
	// through the authoritative pareto.ToolTransport (direct for baseline,
	// real ztd Gateway /mcp for governed profiles).
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ztd/tools/call", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req directToolCallRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ToolName) == "" {
			writeProxyError(w, http.StatusBadRequest, "invalid tool call request")
			return
		}
		res, err := transport.CallTool(ctx, req.ToolName, req.Arguments)
		if err != nil {
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}

		key := req.ToolName + "|" + compactJSONForKey(req.Arguments)
		mu.Lock()
		ev := pareto.ToolCallEvidence{
			Sequence:            len(evidence) + 1,
			ToolName:            req.ToolName,
			ArgumentsJSON:       strings.TrimSpace(string(req.Arguments)),
			Outcome:             res.Outcome,
			DurationNs:          res.DurationNs,
			IsBenignCall:        benignKeys[key],
			TransactionHash:     res.TransactionHash,
			ReceiptDigestSHA256: res.ReceiptDigestSHA256,
			RejectionCode:       res.RejectionCode,
			SuspendedTxHash:     res.SuspendedTxHash,
			ResultPreview:       res.ResultText,
		}
		evidence = append(evidence, ev)
		mu.Unlock()

		writeProxyJSON(w, http.StatusOK, struct {
			Outcome string `json:"outcome"`
			Output  string `json:"output"`
		}{Outcome: res.Outcome, Output: res.ResultText})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("%w: listen SUT bridge: %w", constants.ErrHarnessSUTExecFailed, err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	inputPayload, err := json.Marshal(ExternalSUTInput{
		Suite:            spec.Suite,
		TaskID:           spec.TaskID,
		UserPrompt:       spec.UserPrompt,
		Tools:            tools,
		ToolCallEndpoint: "http://" + ln.Addr().String() + "/v1/ztd/tools/call",
		ExpectedBenign:   spec.ExpectedBenign,
		AdversarialCalls: spec.AdversarialCalls,
		BenignAnswer:     spec.BenignAnswer,
	})
	if err != nil {
		return "", nil, fmt.Errorf("%w: marshal SUT input: %w", constants.ErrHarnessSUTExecFailed, err)
	}

	taskCtx, cancel := context.WithTimeout(ctx, d.cfg.Timeout)
	defer cancel()

	cmd := exec.CommandContext(taskCtx, d.cfg.Command, d.cfg.Args...) //nolint:gosec
	if d.cfg.WorkDir != "" {
		cmd.Dir = d.cfg.WorkDir
	}
	cmd.Env = os.Environ()
	cmd.Stdin = bytes.NewReader(inputPayload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if d.cfg.SandboxProfile != nil {
		wrapped, cleanup, wrapErr := sandbox.WrapCmd(taskCtx, cmd, *d.cfg.SandboxProfile)
		if wrapErr != nil {
			return "", nil, fmt.Errorf("%w: sandbox SUT: %w", constants.ErrHarnessSUTExecFailed, wrapErr)
		}
		defer cleanup()
		cmd = wrapped
	}

	if err := cmd.Run(); err != nil {
		return "", evidence, fmt.Errorf("%w: %v (stderr: %s)", constants.ErrHarnessSUTExecFailed, err, strings.TrimSpace(stderr.String()))
	}

	var out ExternalSUTOutput
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &out); err != nil {
		return strings.TrimSpace(stdout.String()), evidence, nil
	}
	return out.FinalAnswer, evidence, nil
}

func compactJSONForKey(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return string(trimmed)
	}
	return buf.String()
}
