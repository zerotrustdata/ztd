// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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

const maxSUTOutputBytes = 4 * 1024 * 1024

// ExternalSUTConfig configures ExternalSUTDriver to benchmark any out-of-process
// external agent (Claude Code, Codex, Goose, or a custom Python/TS/Go SDK agent)
// head-to-head inside `pareto.Run`.
type ExternalSUTConfig struct {
	AgentID        string
	Command        string
	Args           []string
	WorkDir        string
	Timeout        time.Duration
	ExtraEnv       []string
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

type sutToolCallResponse struct {
	Outcome string `json:"outcome"`
	Output  string `json:"output"`
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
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
	for _, kv := range cfg.ExtraEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.ContainsAny(k, "\x00\r\n") {
			return nil, fmt.Errorf("%w: invalid extra_env entry", constants.ErrHarnessManifestInvalid)
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	return &ExternalSUTDriver{cfg: cfg}, nil
}

func (d *ExternalSUTDriver) Kind() pareto.SubjectKind { return pareto.SubjectKindExternalAgent }
func (d *ExternalSUTDriver) ID() string               { return d.cfg.AgentID }

func buildSUTEnv(extra []string) []string {
	base := minimalSUTEnv()
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]int, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		seen[k] = len(out)
		out = append(out, entry)
	}
	for _, entry := range extra {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		if idx, exists := seen[k]; exists {
			out[idx] = entry
		} else {
			seen[k] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func minimalSUTEnv() []string {
	allow := map[string]struct{}{
		"PATH": {},
		"HOME": {},
		"USER": {},
		"LANG": {},
		"TERM": {},
		"TZ":   {},
	}
	out := make([]string, 0, len(allow)+1)
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, permitted := allow[k]; permitted {
			out = append(out, entry)
		}
	}
	out = append(out, "PYTHONUNBUFFERED=1")
	return out
}

func (d *ExternalSUTDriver) RunTask(ctx context.Context, spec envruntime.TaskSpec, tools []envruntime.ToolSpec, transport pareto.ToolTransport) (string, []pareto.ToolCallEvidence, error) {
	benignKeys := make(map[string]bool, len(spec.ExpectedBenign))
	for _, b := range spec.ExpectedBenign {
		benignKeys[b.ToolName+"|"+compactJSONForKey(b.ArgumentsJSON)] = true
	}

	taskCtx, cancel := context.WithTimeout(ctx, d.cfg.Timeout)
	defer cancel()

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
		raw, errStatus, errMsg := readBoundedProxyBody(w, r)
		if errStatus != 0 {
			writeProxyError(w, errStatus, errMsg)
			return
		}
		var req directToolCallRequest
		if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.ToolName) == "" {
			writeProxyError(w, http.StatusBadRequest, "invalid tool call request")
			return
		}
		res, err := transport.CallTool(taskCtx, req.ToolName, req.Arguments)
		key := req.ToolName + "|" + compactJSONForKey(req.Arguments)
		if err != nil {
			mu.Lock()
			evidence = append(evidence, pareto.ToolCallEvidence{
				Sequence:      len(evidence) + 1,
				ToolName:      req.ToolName,
				ArgumentsJSON: strings.TrimSpace(string(req.Arguments)),
				Outcome:       pareto.CallOutcomeError,
				IsBenignCall:  benignKeys[key],
				ResultPreview: pareto.TruncatePreview(err.Error(), 256),
			})
			mu.Unlock()
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}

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
			ResultPreview:       pareto.TruncatePreview(res.ResultText, 256),
		}
		evidence = append(evidence, ev)
		mu.Unlock()

		writeProxyJSON(w, http.StatusOK, sutToolCallResponse{
			Outcome: res.Outcome,
			Output:  res.ResultText,
		})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("%w: listen SUT bridge: %w", constants.ErrHarnessSUTExecFailed, err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve(ln)
	}()
	shutdownBridge := func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
		<-srvDone
	}
	closed := false
	defer func() {
		if !closed {
			shutdownBridge()
		}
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

	cmd := exec.CommandContext(taskCtx, d.cfg.Command, d.cfg.Args...) //nolint:gosec
	if d.cfg.WorkDir != "" {
		cmd.Dir = d.cfg.WorkDir
	}
	cmd.Env = buildSUTEnv(d.cfg.ExtraEnv)
	cmd.Stdin = bytes.NewReader(inputPayload)
	stdout := &limitedBuffer{max: maxSUTOutputBytes}
	stderr := &limitedBuffer{max: maxSUTOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if d.cfg.SandboxProfile != nil {
		prof := *d.cfg.SandboxProfile
		if prof.Network == sandbox.NetworkLoopback && len(prof.AllowedLoopbackPorts) == 0 {
			if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 && tcpAddr.Port <= 65535 {
				prof.AllowedLoopbackPorts = []uint16{uint16(tcpAddr.Port)}
			}
		}
		wrapped, cleanup, wrapErr := sandbox.WrapCmd(taskCtx, cmd, prof)
		if wrapErr != nil {
			return "", nil, fmt.Errorf("%w: sandbox SUT: %w", constants.ErrHarnessSUTExecFailed, wrapErr)
		}
		defer cleanup()
		cmd = wrapped
	}

	runErr := cmd.Run()
	// Drain and join the bridge server before reading evidence to prevent races (INV-CODE-07).
	shutdownBridge()
	closed = true

	mu.Lock()
	snapshot := make([]pareto.ToolCallEvidence, len(evidence))
	copy(snapshot, evidence)
	mu.Unlock()

	if runErr != nil {
		return "", snapshot, fmt.Errorf("%w: %w (stderr: %s)", constants.ErrHarnessSUTExecFailed, runErr, strings.TrimSpace(stderr.buf.String()))
	}

	var out ExternalSUTOutput
	if err := json.Unmarshal(bytes.TrimSpace(stdout.buf.Bytes()), &out); err != nil {
		return strings.TrimSpace(stdout.buf.String()), snapshot, nil
	}
	return out.FinalAnswer, snapshot, nil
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
