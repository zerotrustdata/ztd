// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/uuid"
)

const (
	evalManageDefaultExecTimeout = 90 * time.Second
	evalManageMaxExecTimeout     = 5 * time.Minute
	evalManageMaxInlineFileBytes = 4 * 1024 * 1024 // 4 MiB per inline file
	evalManageMaxInlineFiles     = 8
	evalManageMaxRetainedTasks   = 100

	// evalManageMaxExecOutputBytes bounds each stream of a synchronous command,
	// held only until its response is written: a full run or campaign listing
	// must fit. evalManageMaxTaskOutputBytes bounds each stream of a background
	// task, held for every retained task.
	evalManageMaxExecOutputBytes = 16 * 1024 * 1024
	evalManageMaxTaskOutputBytes = 2 * 1024 * 1024

	// evalManageOutputNotifyInterval coalesces a running task's output into at
	// most one change announcement per interval.
	evalManageOutputNotifyInterval = time.Second
)

// EvalProcessHandle represents one started eval command execution.
type EvalProcessHandle interface {
	Wait() (exitCode int, err error)
	Interrupt() error
	Kill() error
}

// EvalCommandInvocation holds validated execution parameters for an eval run.
type EvalCommandInvocation struct {
	Binary  string
	WorkDir string
	Argv    []string
	Stdin   string
	Stdout  io.Writer
	Stderr  io.Writer
}

// EvalCommandRunner starts a validated `ztd eval` command execution.
type EvalCommandRunner interface {
	Start(ctx context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error)
}

type osEvalCommandRunner struct{}

type osEvalProcessHandle struct {
	cmd *exec.Cmd
}

func (osEvalCommandRunner) Start(ctx context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
	cmd := exec.CommandContext(ctx, inv.Binary, inv.Argv...)
	if inv.WorkDir != "" {
		cmd.Dir = inv.WorkDir
	}
	if inv.Stdin != "" {
		cmd.Stdin = strings.NewReader(inv.Stdin)
	}
	cmd.Stdout = inv.Stdout
	cmd.Stderr = inv.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("eval manage: start command: %w", err)
	}
	return &osEvalProcessHandle{cmd: cmd}, nil
}

func (h *osEvalProcessHandle) Wait() (int, error) {
	err := h.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

func (h *osEvalProcessHandle) Interrupt() error {
	if h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	return h.cmd.Process.Signal(os.Interrupt)
}

func (h *osEvalProcessHandle) Kill() error {
	if h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	return h.cmd.Process.Kill()
}

// cappedBuffer is a thread-safe bounded buffer used to capture stdout/stderr
// while streaming live output to task detail callers without unbounded growth.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
	onWrite   func()
}

func newCappedBuffer(limit int, onWrite func()) *cappedBuffer {
	return &cappedBuffer{limit: limit, onWrite: onWrite}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.onWrite != nil {
		defer b.onWrite()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return n, nil
	}
	if len(p) > remaining {
		b.buf.Write(p[:remaining])
		b.truncated = true
		return n, nil
	}
	b.buf.Write(p)
	return n, nil
}

func (b *cappedBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String(), b.truncated
}

type managedEvalTask struct {
	mu         sync.Mutex
	id         string
	commandKey string
	command    []string
	args       []string
	jsonOutput bool
	status     models.EvalTaskStatus
	exitCode   int
	startedAt  time.Time
	finishedAt time.Time
	errMsg     string
	data       json.RawMessage
	stdout     *cappedBuffer
	stderr     *cappedBuffer
	cancel     context.CancelFunc
	handle     EvalProcessHandle
	canceled   bool

	// outputNotify is the pending output announcement, nil when none is due.
	outputNotify *time.Timer
}

// scheduleOutputNotify arranges one announce call for the output written
// since the last one. It does nothing once the task finished, whose own
// announcement covers the remaining output.
func (t *managedEvalTask) scheduleOutputNotify(announce func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.outputNotify != nil || t.status != models.EvalTaskStatusRunning {
		return
	}
	t.outputNotify = time.AfterFunc(evalManageOutputNotifyInterval, func() {
		t.mu.Lock()
		t.outputNotify = nil
		running := t.status == models.EvalTaskStatusRunning
		t.mu.Unlock()
		if running {
			announce()
		}
	})
}

// stopOutputNotifyLocked drops a pending output announcement. The caller
// holds t.mu.
func (t *managedEvalTask) stopOutputNotifyLocked() {
	if t.outputNotify != nil {
		t.outputNotify.Stop()
		t.outputNotify = nil
	}
}

func (t *managedEvalTask) summary(now time.Time) models.EvalTaskSummary {
	t.mu.Lock()
	defer t.mu.Unlock()
	end := t.finishedAt
	if end.IsZero() {
		end = now
	}
	sum := models.EvalTaskSummary{
		ID:         t.id,
		CommandKey: t.commandKey,
		Command:    append([]string(nil), t.command...),
		Args:       append([]string(nil), t.args...),
		Status:     t.status,
		ExitCode:   t.exitCode,
		StartedAt:  t.startedAt.UTC().Format(time.RFC3339),
		DurationMS: end.Sub(t.startedAt).Milliseconds(),
		Error:      t.errMsg,
	}
	if !t.finishedAt.IsZero() {
		sum.FinishedAt = t.finishedAt.UTC().Format(time.RFC3339)
	}
	return sum
}

func (t *managedEvalTask) detail(now time.Time) models.EvalTaskDetail {
	sum := t.summary(now)
	stdout, stdoutTrunc := t.stdout.Snapshot()
	stderr, stderrTrunc := t.stderr.Snapshot()
	t.mu.Lock()
	defer t.mu.Unlock()
	var dataCopy json.RawMessage
	if len(t.data) > 0 {
		dataCopy = append(json.RawMessage(nil), t.data...)
	}
	return models.EvalTaskDetail{
		EvalTaskSummary: sum,
		JSONOutput:      t.jsonOutput,
		Data:            dataCopy,
		Stdout:          stdout,
		Stderr:          stderr,
		StdoutTruncated: stdoutTrunc,
		StderrTruncated: stderrTrunc,
	}
}

// EvalManageServiceDeps configures EvalManageService.
type EvalManageServiceDeps struct {
	Cfg        *config.Config
	FileSvc    fs.RuntimeFileService
	Logger     *slog.Logger
	BinaryPath string
	Runner     EvalCommandRunner
	Catalog    models.EvalCommandCatalog
	Now        func() time.Time
	NewID      func() (string, error)
	// TaskChanged is told when a background task starts, writes output,
	// finishes, or is removed. Nil announces nothing.
	TaskChanged func(ctx context.Context, taskID string)
}

// EvalManageService validates and executes allowlisted `ztd eval` commands for
// the Gateway web console and owner CLI, managing both synchronous queries and
// long-running background evaluation tasks.
type EvalManageService struct {
	cfg         *config.Config
	fileSvc     fs.RuntimeFileService
	logger      *slog.Logger
	binaryPath  string
	runner      EvalCommandRunner
	now         func() time.Time
	newID       func() (string, error)
	taskChanged func(ctx context.Context, taskID string)

	mu        sync.RWMutex
	catalog   models.EvalCommandCatalog
	byKey     map[string]models.EvalCommandSpec
	tasks     map[string]*managedEvalTask
	taskOrder []string
	stopped   bool

	wg sync.WaitGroup
}

// NewEvalManageService constructs an EvalManageService.
func NewEvalManageService(deps EvalManageServiceDeps) (*EvalManageService, error) {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Runner == nil {
		deps.Runner = osEvalCommandRunner{}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.NewID == nil {
		deps.NewID = uuid.NewString
	}
	if deps.TaskChanged == nil {
		deps.TaskChanged = func(context.Context, string) {}
	}
	bin := strings.TrimSpace(deps.BinaryPath)
	if bin == "" {
		if exe, err := os.Executable(); err == nil {
			bin = exe
		}
	}
	s := &EvalManageService{
		cfg:         deps.Cfg,
		fileSvc:     deps.FileSvc,
		logger:      deps.Logger,
		binaryPath:  bin,
		runner:      deps.Runner,
		now:         deps.Now,
		newID:       deps.NewID,
		taskChanged: deps.TaskChanged,
		byKey:       make(map[string]models.EvalCommandSpec),
		tasks:       make(map[string]*managedEvalTask),
	}
	if len(deps.Catalog.Groups) > 0 {
		s.SetCatalog(deps.Catalog)
	}
	return s, nil
}

// SetCatalog replaces the active allowlisted `ztd eval` command catalog.
func (s *EvalManageService) SetCatalog(cat models.EvalCommandCatalog) {
	byKey := make(map[string]models.EvalCommandSpec)
	for _, g := range cat.Groups {
		for _, c := range g.Commands {
			byKey[c.Key] = c
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalog = cat
	s.byKey = byKey
}

// Catalog returns the active `ztd eval` command catalog.
func (s *EvalManageService) Catalog() models.EvalCommandCatalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalog
}

func (s *EvalManageService) lookupSpec(command []string) (models.EvalCommandSpec, error) {
	cleaned := make([]string, 0, len(command))
	for _, part := range command {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		return models.EvalCommandSpec{}, constants.ErrEvalManageCommandRequired
	}
	key := strings.Join(cleaned, " ")
	s.mu.RLock()
	spec, ok := s.byKey[key]
	s.mu.RUnlock()
	if !ok {
		return models.EvalCommandSpec{}, fmt.Errorf("%w: %s", constants.ErrEvalManageCommandUnknown, key)
	}
	return spec, nil
}

type stagedEvalWorkspace struct {
	relDir    string
	argFiles  map[int]string
	flagFiles map[string]string
}

func (s *EvalManageService) stageInlineFiles(ctx context.Context, spec models.EvalCommandSpec, files []models.EvalInlineFile) (*stagedEvalWorkspace, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) > evalManageMaxInlineFiles {
		return nil, fmt.Errorf("%w: too many inline files (max %d)", constants.ErrEvalManageInlineFileInvalid, evalManageMaxInlineFiles)
	}
	if s.fileSvc == nil {
		return nil, fmt.Errorf("%w: runtime file service unavailable for inline files", constants.ErrEvalManageUnavailable)
	}

	knownFlags := make(map[string]models.EvalFlagSpec, len(spec.Flags))
	for _, f := range spec.Flags {
		knownFlags[f.Name] = f
	}

	relDir, err := s.fileSvc.MkdirTemp(ctx, "eval-manage-*")
	if err != nil {
		return nil, fmt.Errorf("eval manage: create scratch directory: %w", err)
	}
	ws := &stagedEvalWorkspace{
		relDir:    relDir,
		argFiles:  make(map[int]string),
		flagFiles: make(map[string]string),
	}
	cleanup := func() {
		_ = s.fileSvc.RemoveAll(context.Background(), relDir)
	}

	for i, f := range files {
		if len(f.Content) > evalManageMaxInlineFileBytes {
			cleanup()
			return nil, fmt.Errorf("%w: inline file %d exceeds size limit", constants.ErrEvalManageInlineFileInvalid, i)
		}
		target := strings.TrimSpace(f.Target)
		if target == "" {
			cleanup()
			return nil, fmt.Errorf("%w: inline file target is required", constants.ErrEvalManageInlineFileInvalid)
		}

		fileName := sanitizeInlineFilename(f.Name, fmt.Sprintf("inline-%d.txt", i))
		relPath := path.Join(relDir, fmt.Sprintf("%02d-%s", i, fileName))
		if err := s.fileSvc.WriteFile(ctx, relPath, []byte(f.Content), constants.PermFilePrivate); err != nil {
			cleanup()
			return nil, fmt.Errorf("eval manage: write inline file: %w", err)
		}
		absPath := s.fileSvc.Resolve(relPath)

		switch {
		case strings.HasPrefix(target, "arg:"):
			idxStr := strings.TrimPrefix(target, "arg:")
			idx, parseErr := strconv.Atoi(idxStr)
			if parseErr != nil || idx < 0 || idx > 16 {
				cleanup()
				return nil, fmt.Errorf("%w: invalid arg target %q", constants.ErrEvalManageInlineFileInvalid, target)
			}
			ws.argFiles[idx] = absPath
		case strings.HasPrefix(target, "flag:"):
			flagName := strings.TrimPrefix(target, "flag:")
			flagSpec, ok := knownFlags[flagName]
			if !ok || (flagSpec.Type != "string" && flagSpec.Type != "strings") {
				cleanup()
				return nil, fmt.Errorf("%w: unsupported flag target %q", constants.ErrEvalManageInlineFileInvalid, target)
			}
			ws.flagFiles[flagName] = absPath
		default:
			cleanup()
			return nil, fmt.Errorf("%w: target must use an arg or flag prefix", constants.ErrEvalManageInlineFileInvalid)
		}
	}

	return ws, nil
}

func (s *EvalManageService) cleanupWorkspace(ws *stagedEvalWorkspace) {
	if ws == nil || s.fileSvc == nil || ws.relDir == "" {
		return
	}
	if err := s.fileSvc.RemoveAll(context.Background(), ws.relDir); err != nil {
		s.logger.Warn("eval manage: cleanup scratch directory failed", "error_kind", logging.ErrorKind(err))
	}
}

func sanitizeInlineFilename(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	base := filepath.Base(strings.ReplaceAll(trimmed, "\\", "/"))
	if base == "" || base == "." || base == ".." || strings.ContainsRune(base, 0) {
		return fallback
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return fallback
	}
	return out
}

func (s *EvalManageService) buildArgv(spec models.EvalCommandSpec, req models.EvalCommandRequest, ws *stagedEvalWorkspace) (argv []string, jsonOutput bool, err error) {
	workDir := s.workDir()
	argv = make([]string, 0, 8+len(spec.Path)+len(req.Flags)*2+len(req.Args))
	argv = append(argv, "eval")
	if workDir != "" {
		argv = append(argv, "--project-root="+workDir)
	}
	if s.cfg != nil && s.cfg.Gateway.HTTPSPort > 0 {
		argv = append(argv, "--port="+strconv.Itoa(s.cfg.Gateway.HTTPSPort))
	}

	wantJSON := spec.JSONSupported
	if req.JSONOutput != nil {
		wantJSON = *req.JSONOutput && spec.JSONSupported
	}
	if wantJSON {
		argv = append(argv, "--json")
	}

	argv = append(argv, spec.Path...)

	knownFlags := make(map[string]models.EvalFlagSpec, len(spec.Flags))
	for _, f := range spec.Flags {
		knownFlags[f.Name] = f
	}

	seenFlags := make(map[string]bool, len(req.Flags))
	for _, fi := range req.Flags {
		name := strings.TrimSpace(fi.Name)
		flagSpec, ok := knownFlags[name]
		if !ok {
			return nil, false, fmt.Errorf("%w: --%s", constants.ErrEvalManageFlagUnknown, name)
		}
		if seenFlags[name] && !flagSpec.Repeatable {
			return nil, false, fmt.Errorf("%w: duplicate non-repeatable flag --%s", constants.ErrEvalManageFlagInvalid, name)
		}
		// Inline file overrides this flag if staged.
		if ws != nil {
			if _, overridden := ws.flagFiles[name]; overridden {
				continue
			}
		}
		encoded, err := encodeEvalFlagArgs(flagSpec, fi)
		if err != nil {
			return nil, false, err
		}
		argv = append(argv, encoded...)
		seenFlags[name] = true
	}

	if ws != nil {
		for _, f := range spec.Flags {
			if stagedPath, ok := ws.flagFiles[f.Name]; ok && !seenFlags[f.Name] {
				argv = append(argv, "--"+f.Name+"="+stagedPath)
			}
		}
	}

	posArgs := make([]string, len(req.Args))
	copy(posArgs, req.Args)
	if ws != nil && len(ws.argFiles) > 0 {
		maxIdx := len(posArgs) - 1
		for idx := range ws.argFiles {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		if maxIdx >= len(posArgs) {
			grown := make([]string, maxIdx+1)
			copy(grown, posArgs)
			posArgs = grown
		}
		for idx, stagedPath := range ws.argFiles {
			posArgs[idx] = stagedPath
		}
	}

	for _, a := range posArgs {
		if strings.ContainsRune(a, 0) {
			return nil, false, fmt.Errorf("%w: NUL byte not allowed", constants.ErrEvalManageArgsInvalid)
		}
	}
	if len(posArgs) > 0 {
		argv = append(argv, "--")
		argv = append(argv, posArgs...)
	}

	return argv, wantJSON, nil
}

func encodeEvalFlagArgs(spec models.EvalFlagSpec, in models.EvalFlagInput) ([]string, error) {
	if strings.ContainsRune(in.Value, 0) {
		return nil, fmt.Errorf("%w: --%s contains NUL byte", constants.ErrEvalManageFlagInvalid, spec.Name)
	}
	for _, v := range in.Values {
		if strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("%w: --%s contains NUL byte", constants.ErrEvalManageFlagInvalid, spec.Name)
		}
	}

	switch spec.Type {
	case "bool":
		var b bool
		if in.Bool != nil {
			b = *in.Bool
		} else if strings.TrimSpace(in.Value) != "" {
			parsed, err := strconv.ParseBool(strings.TrimSpace(in.Value))
			if err != nil {
				return nil, fmt.Errorf("%w: --%s expects boolean", constants.ErrEvalManageFlagInvalid, spec.Name)
			}
			b = parsed
		} else {
			b = true
		}
		return []string{"--" + spec.Name + "=" + strconv.FormatBool(b)}, nil

	case "int":
		v := strings.TrimSpace(in.Value)
		if _, err := strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("%w: --%s expects integer", constants.ErrEvalManageFlagInvalid, spec.Name)
		}
		return []string{"--" + spec.Name + "=" + v}, nil

	case "uint":
		v := strings.TrimSpace(in.Value)
		if _, err := strconv.ParseUint(v, 10, 64); err != nil {
			return nil, fmt.Errorf("%w: --%s expects unsigned integer", constants.ErrEvalManageFlagInvalid, spec.Name)
		}
		return []string{"--" + spec.Name + "=" + v}, nil

	case "float":
		v := strings.TrimSpace(in.Value)
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return nil, fmt.Errorf("%w: --%s expects finite number", constants.ErrEvalManageFlagInvalid, spec.Name)
		}
		return []string{"--" + spec.Name + "=" + v}, nil

	case "duration":
		v := strings.TrimSpace(in.Value)
		if _, err := time.ParseDuration(v); err != nil {
			return nil, fmt.Errorf("%w: --%s expects duration (e.g. 5m, 30s)", constants.ErrEvalManageFlagInvalid, spec.Name)
		}
		return []string{"--" + spec.Name + "=" + v}, nil

	case "ints":
		rawVals := in.Values
		if len(rawVals) == 0 && strings.TrimSpace(in.Value) != "" {
			for _, part := range strings.Split(in.Value, ",") {
				p := strings.TrimSpace(part)
				if p != "" {
					rawVals = append(rawVals, p)
				}
			}
		}
		if len(rawVals) == 0 {
			return nil, nil
		}
		validated := make([]string, 0, len(rawVals))
		for _, item := range rawVals {
			item = strings.TrimSpace(item)
			if _, err := strconv.ParseInt(item, 10, 64); err != nil {
				return nil, fmt.Errorf("%w: --%s expects integer list", constants.ErrEvalManageFlagInvalid, spec.Name)
			}
			validated = append(validated, item)
		}
		return []string{"--" + spec.Name + "=" + strings.Join(validated, ",")}, nil

	case "strings":
		rawVals := in.Values
		if len(rawVals) == 0 && strings.TrimSpace(in.Value) != "" {
			rawVals = []string{in.Value}
		}
		out := make([]string, 0, len(rawVals))
		for _, item := range rawVals {
			if item == "" {
				continue
			}
			out = append(out, "--"+spec.Name+"="+item)
		}
		return out, nil

	default:
		return []string{"--" + spec.Name + "=" + in.Value}, nil
	}
}

// workDir is the Gateway's project root: the parent of the Gateway runtime
// directory, where the Gateway host's CLI identity, vault, and evaluation
// registry live. cfg.WorkDir is not used first because on the Gateway it is the
// embedded Operator's isolated execution directory (paths.EmbeddedOperatorWorkDir),
// which holds none of that state and which eval refuses as a project root that
// overlaps the bound Data Operator's working directory.
func (s *EvalManageService) workDir() string {
	if s.fileSvc != nil {
		if root := strings.TrimSpace(s.fileSvc.Resolve("")); root != "" {
			return filepath.Dir(root)
		}
	}
	if s.cfg != nil {
		if wd := strings.TrimSpace(s.cfg.WorkDir); wd != "" {
			return wd
		}
	}
	return ""
}

// Exec runs an allowlisted `ztd eval` command synchronously with a bounded timeout.
func (s *EvalManageService) Exec(ctx context.Context, req models.EvalCommandRequest) (*models.EvalExecResponse, error) {
	if s.binaryPath == "" {
		return nil, constants.ErrEvalManageUnavailable
	}
	spec, err := s.lookupSpec(req.Command)
	if err != nil {
		return nil, err
	}
	ws, err := s.stageInlineFiles(ctx, spec, req.InlineFiles)
	if err != nil {
		return nil, err
	}
	defer s.cleanupWorkspace(ws)

	argv, wantJSON, err := s.buildArgv(spec, req, ws)
	if err != nil {
		return nil, err
	}

	timeout := evalManageDefaultExecTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
		if timeout > evalManageMaxExecTimeout {
			timeout = evalManageMaxExecTimeout
		}
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := newCappedBuffer(evalManageMaxExecOutputBytes, nil)
	stderr := newCappedBuffer(evalManageMaxExecOutputBytes, nil)
	start := s.now()

	handle, err := s.runner.Start(execCtx, EvalCommandInvocation{
		Binary:  s.binaryPath,
		WorkDir: s.workDir(),
		Argv:    argv,
		Stdin:   req.Stdin,
		Stdout:  stdout,
		Stderr:  stderr,
	})
	if err != nil {
		return nil, err
	}
	exitCode, waitErr := handle.Wait()
	dur := s.now().Sub(start)

	outStr, outTrunc := stdout.Snapshot()
	errStr, errTrunc := stderr.Snapshot()
	resp := &models.EvalExecResponse{
		CommandKey:      spec.Key,
		Command:         append([]string(nil), spec.Path...),
		OK:              waitErr == nil && exitCode == 0,
		ExitCode:        exitCode,
		JSONOutput:      wantJSON,
		Stdout:          outStr,
		Stderr:          errStr,
		StdoutTruncated: outTrunc,
		StderrTruncated: errTrunc,
		DurationMS:      dur.Milliseconds(),
	}

	if wantJSON && !outTrunc {
		trimmed := bytes.TrimSpace([]byte(outStr))
		if len(trimmed) > 0 && json.Valid(trimmed) {
			resp.Data = json.RawMessage(trimmed)
		}
	}
	if waitErr != nil {
		resp.Error = waitErr.Error()
	} else if exitCode != 0 {
		resp.Error = firstNonEmptyLine(errStr, fmt.Sprintf("command exited with status %d", exitCode))
	}

	s.logger.Info("eval manage: exec finished",
		"command_key", spec.Key,
		"exit_code", exitCode,
		"duration_ms", resp.DurationMS,
	)
	return resp, nil
}

// StartTask validates and launches a `ztd eval` command asynchronously.
func (s *EvalManageService) StartTask(ctx context.Context, req models.EvalCommandRequest) (*models.EvalTaskSummary, error) {
	if s.binaryPath == "" {
		return nil, constants.ErrEvalManageUnavailable
	}
	spec, err := s.lookupSpec(req.Command)
	if err != nil {
		return nil, err
	}
	ws, err := s.stageInlineFiles(ctx, spec, req.InlineFiles)
	if err != nil {
		return nil, err
	}
	argv, wantJSON, err := s.buildArgv(spec, req, ws)
	if err != nil {
		s.cleanupWorkspace(ws)
		return nil, err
	}

	rawID, err := s.newID()
	if err != nil {
		s.cleanupWorkspace(ws)
		return nil, fmt.Errorf("eval manage: allocate task id: %w", err)
	}
	taskID := "eval-" + rawID

	taskCtx, cancel := context.WithCancel(context.Background())
	now := s.now()
	task := &managedEvalTask{
		id:         taskID,
		commandKey: spec.Key,
		command:    append([]string(nil), spec.Path...),
		args:       append([]string(nil), req.Args...),
		jsonOutput: wantJSON,
		status:     models.EvalTaskStatusRunning,
		startedAt:  now,
		cancel:     cancel,
	}
	// Announcements outlive the request that started the task.
	announce := func() { s.taskChanged(context.WithoutCancel(ctx), taskID) }
	onOutput := func() { task.scheduleOutputNotify(announce) }
	task.stdout = newCappedBuffer(evalManageMaxTaskOutputBytes, onOutput)
	task.stderr = newCappedBuffer(evalManageMaxTaskOutputBytes, onOutput)

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		cancel()
		s.cleanupWorkspace(ws)
		return nil, constants.ErrEvalManageUnavailable
	}
	handle, startErr := s.runner.Start(taskCtx, EvalCommandInvocation{
		Binary:  s.binaryPath,
		WorkDir: s.workDir(),
		Argv:    argv,
		Stdin:   req.Stdin,
		Stdout:  task.stdout,
		Stderr:  task.stderr,
	})
	if startErr != nil {
		s.mu.Unlock()
		cancel()
		s.cleanupWorkspace(ws)
		return nil, startErr
	}
	task.handle = handle
	s.tasks[taskID] = task
	s.taskOrder = append(s.taskOrder, taskID)
	s.pruneCompletedTasksLocked()
	s.wg.Add(1)
	s.mu.Unlock()

	s.logger.Info("eval manage: task started", "task_id", taskID, "command_key", spec.Key)

	go func() {
		defer s.wg.Done()
		defer cancel()
		defer s.cleanupWorkspace(ws)

		exitCode, waitErr := handle.Wait()
		finished := s.now()
		outStr, outTrunc := task.stdout.Snapshot()
		errStr, _ := task.stderr.Snapshot()

		task.mu.Lock()
		task.exitCode = exitCode
		task.finishedAt = finished
		if wantJSON && !outTrunc {
			trimmed := bytes.TrimSpace([]byte(outStr))
			if len(trimmed) > 0 && json.Valid(trimmed) {
				task.data = json.RawMessage(trimmed)
			}
		}
		switch {
		case task.canceled:
			task.status = models.EvalTaskStatusCanceled
			if exitCode != 0 {
				task.errMsg = firstNonEmptyLine(errStr, "task canceled")
			}
		case waitErr == nil && exitCode == 0:
			task.status = models.EvalTaskStatusCompleted
		default:
			task.status = models.EvalTaskStatusFailed
			if waitErr != nil {
				task.errMsg = waitErr.Error()
			} else {
				task.errMsg = firstNonEmptyLine(errStr, fmt.Sprintf("command exited with status %d", exitCode))
			}
		}
		status := task.status
		task.stopOutputNotifyLocked()
		task.mu.Unlock()

		s.logger.Info("eval manage: task finished",
			"task_id", taskID,
			"command_key", spec.Key,
			"status", status,
			"exit_code", exitCode,
			"duration_ms", finished.Sub(task.startedAt).Milliseconds(),
		)
		announce()
	}()

	announce()
	sum := task.summary(now)
	return &sum, nil
}

// ListTasks returns task summaries ordered newest first.
func (s *EvalManageService) ListTasks() []models.EvalTaskSummary {
	s.mu.RLock()
	order := append([]string(nil), s.taskOrder...)
	tasks := make([]*managedEvalTask, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		if t, ok := s.tasks[order[i]]; ok {
			tasks = append(tasks, t)
		}
	}
	s.mu.RUnlock()

	now := s.now()
	out := make([]models.EvalTaskSummary, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, t.summary(now))
	}
	return out
}

// GetTask returns full task detail including live stdout/stderr.
func (s *EvalManageService) GetTask(taskID string) (*models.EvalTaskDetail, error) {
	s.mu.RLock()
	task, ok := s.tasks[strings.TrimSpace(taskID)]
	s.mu.RUnlock()
	if !ok {
		return nil, constants.ErrEvalManageTaskNotFound
	}
	detail := task.detail(s.now())
	return &detail, nil
}

// CancelTask requests graceful interrupt (SIGINT) or forced kill of a running task.
func (s *EvalManageService) CancelTask(taskID string, force bool) (*models.EvalTaskSummary, error) {
	s.mu.RLock()
	task, ok := s.tasks[strings.TrimSpace(taskID)]
	s.mu.RUnlock()
	if !ok {
		return nil, constants.ErrEvalManageTaskNotFound
	}

	task.mu.Lock()
	if task.status != models.EvalTaskStatusRunning {
		task.mu.Unlock()
		return nil, constants.ErrEvalManageTaskNotRunning
	}
	task.canceled = true
	handle := task.handle
	cancel := task.cancel
	task.mu.Unlock()

	if force {
		if cancel != nil {
			cancel()
		}
		if handle != nil {
			_ = handle.Kill()
		}
	} else if handle != nil {
		if err := handle.Interrupt(); err != nil && cancel != nil {
			cancel()
		}
	} else if cancel != nil {
		cancel()
	}

	s.logger.Info("eval manage: task cancel requested", "task_id", task.id, "force", force)
	sum := task.summary(s.now())
	return &sum, nil
}

// DeleteTask removes a non-running task from retained history.
func (s *EvalManageService) DeleteTask(ctx context.Context, taskID string) error {
	id := strings.TrimSpace(taskID)
	if err := s.removeFinishedTask(id); err != nil {
		return err
	}
	s.taskChanged(ctx, id)
	return nil
}

func (s *EvalManageService) removeFinishedTask(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	if !ok {
		return constants.ErrEvalManageTaskNotFound
	}
	task.mu.Lock()
	running := task.status == models.EvalTaskStatusRunning
	task.mu.Unlock()
	if running {
		return constants.ErrEvalManageTaskRunning
	}
	delete(s.tasks, id)
	for i, existing := range s.taskOrder {
		if existing == id {
			s.taskOrder = append(s.taskOrder[:i], s.taskOrder[i+1:]...)
			break
		}
	}
	return nil
}

// Stop cancels all active eval tasks and waits for them to exit before ctx expires.
func (s *EvalManageService) Stop(ctx context.Context) {
	s.mu.Lock()
	s.stopped = true
	running := make([]*managedEvalTask, 0)
	for _, t := range s.tasks {
		t.mu.Lock()
		if t.status == models.EvalTaskStatusRunning {
			t.canceled = true
			running = append(running, t)
		}
		t.mu.Unlock()
	}
	s.mu.Unlock()

	for _, t := range running {
		t.mu.Lock()
		handle := t.handle
		cancel := t.cancel
		t.mu.Unlock()
		if handle != nil {
			_ = handle.Interrupt()
		}
		if cancel != nil {
			cancel()
		}
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *EvalManageService) pruneCompletedTasksLocked() {
	if len(s.taskOrder) <= evalManageMaxRetainedTasks {
		return
	}
	excess := len(s.taskOrder) - evalManageMaxRetainedTasks
	kept := make([]string, 0, len(s.taskOrder))
	for _, id := range s.taskOrder {
		t := s.tasks[id]
		if excess > 0 && t != nil {
			t.mu.Lock()
			isRunning := t.status == models.EvalTaskStatusRunning
			t.mu.Unlock()
			if !isRunning {
				delete(s.tasks, id)
				excess--
				continue
			}
		}
		kept = append(kept, id)
	}
	s.taskOrder = kept
}

func firstNonEmptyLine(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return fallback
}
