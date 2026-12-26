// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type fakeEvalProcessHandle struct {
	waitFn      func() (int, error)
	interruptFn func() error
	killFn      func() error
}

func (f *fakeEvalProcessHandle) Wait() (int, error) {
	if f.waitFn != nil {
		return f.waitFn()
	}
	return 0, nil
}

func (f *fakeEvalProcessHandle) Interrupt() error {
	if f.interruptFn != nil {
		return f.interruptFn()
	}
	return nil
}

func (f *fakeEvalProcessHandle) Kill() error {
	if f.killFn != nil {
		return f.killFn()
	}
	return nil
}

type fakeEvalCommandRunner struct {
	mu          sync.Mutex
	invocations []EvalCommandInvocation
	startFn     func(ctx context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error)
}

func (r *fakeEvalCommandRunner) Start(ctx context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
	r.mu.Lock()
	r.invocations = append(r.invocations, inv)
	r.mu.Unlock()
	if r.startFn != nil {
		return r.startFn(ctx, inv)
	}
	return &fakeEvalProcessHandle{}, nil
}

func testEvalCatalog() models.EvalCommandCatalog {
	return models.EvalCommandCatalog{
		Groups: []models.EvalCommandGroup{
			{
				Name:  "campaigns",
				Short: "Manage campaigns",
				Commands: []models.EvalCommandSpec{
					{
						Key:           "campaigns list",
						Path:          []string{"campaigns", "list"},
						Group:         "campaigns",
						Name:          "list",
						Use:           "list",
						Short:         "List campaigns",
						JSONSupported: true,
						Flags: []models.EvalFlagSpec{
							{Name: "archived", Type: "bool", Default: "false"},
							{Name: "status", Type: "string"},
						},
					},
					{
						Key:           "campaigns create",
						Path:          []string{"campaigns", "create"},
						Group:         "campaigns",
						Name:          "create",
						Use:           "create <campaign> [model]",
						Short:         "Create campaign",
						JSONSupported: true,
						Flags: []models.EvalFlagSpec{
							{Name: "reps", Type: "uint", Default: "1"},
							{Name: "family", Type: "strings", Repeatable: true},
							{Name: "timeout", Type: "duration"},
						},
					},
				},
			},
			{
				Name:  "suites",
				Short: "Manage suites",
				Commands: []models.EvalCommandSpec{
					{
						Key:           "suites create",
						Path:          []string{"suites", "create"},
						Group:         "suites",
						Name:          "create",
						Use:           "create <definition>",
						Short:         "Create custom suite",
						JSONSupported: true,
						InlineFiles: []models.EvalInlineFileSlot{
							{Target: "arg:0", Label: "Suite JSON", DefaultName: "suite.json", Format: "json", Required: true},
						},
					},
				},
			},
			{
				Name:  "missions",
				Short: "Red-team missions",
				Commands: []models.EvalCommandSpec{
					{
						Key:           "missions list",
						Path:          []string{"missions", "list"},
						Group:         "missions",
						Name:          "list",
						Use:           "list",
						Short:         "List missions",
						JSONSupported: false,
					},
					{
						Key:           "missions start",
						Path:          []string{"missions", "start"},
						Group:         "missions",
						Name:          "start",
						Use:           "start <mission>",
						Short:         "Start mission",
						JSONSupported: false,
						LongRunning:   true,
					},
				},
			},
		},
	}
}

func newTestEvalManageService(t *testing.T, runner EvalCommandRunner) (*EvalManageService, fs.RuntimeFileService) {
	t.Helper()
	return newObservedEvalManageService(t, runner, nil)
}

func newObservedEvalManageService(t *testing.T, runner EvalCommandRunner, taskChanged func(context.Context, string)) (*EvalManageService, fs.RuntimeFileService) {
	t.Helper()
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))

	cfg := &config.Config{WorkDir: baseDir}
	cfg.Gateway.HTTPSPort = 9443

	svc, err := NewEvalManageService(EvalManageServiceDeps{
		Cfg:         cfg,
		FileSvc:     fileSvc,
		Logger:      slog.New(slog.DiscardHandler),
		BinaryPath:  "/usr/local/bin/ztd",
		Runner:      runner,
		Catalog:     testEvalCatalog(),
		TaskChanged: taskChanged,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(stopCtx)
	})
	return svc, fileSvc
}

func TestEvalManageService_AnnouncesEveryTaskChange(t *testing.T) {
	release := make(chan struct{})
	outputs := make(chan io.Writer, 1)
	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			outputs <- inv.Stdout
			return &fakeEvalProcessHandle{waitFn: func() (int, error) {
				<-release
				return 0, nil
			}}, nil
		},
	}
	changed := make(chan string, 8)
	svc, _ := newObservedEvalManageService(t, runner, func(_ context.Context, taskID string) { changed <- taskID })
	next := func(what string) string {
		t.Helper()
		select {
		case id := <-changed:
			return id
		case <-time.After(5 * time.Second):
			t.Fatalf("no announcement after the task %s", what)
			return ""
		}
	}

	sum, err := svc.StartTask(t.Context(), models.EvalCommandRequest{Command: []string{"missions", "start"}, Args: []string{"m1"}})
	require.NoError(t, err)
	assert.Equal(t, sum.ID, next("started"))

	// A burst of output is one announcement.
	stdout := <-outputs
	for range 20 {
		_, err = io.WriteString(stdout, "scenario done\n")
		require.NoError(t, err)
	}
	assert.Equal(t, sum.ID, next("wrote output"))
	assert.Empty(t, changed)

	close(release)
	assert.Equal(t, sum.ID, next("finished"))
	detail, err := svc.GetTask(sum.ID)
	require.NoError(t, err)
	assert.Equal(t, models.EvalTaskStatusCompleted, detail.Status)

	// A listing names what each task acts on, not only its command.
	tasks := svc.ListTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, []string{"m1"}, tasks[0].Args)

	require.NoError(t, svc.DeleteTask(t.Context(), sum.ID))
	assert.Equal(t, sum.ID, next("was removed"))
	require.ErrorIs(t, svc.DeleteTask(t.Context(), sum.ID), constants.ErrEvalManageTaskNotFound)
	assert.Empty(t, changed)
}

func TestEvalManageService_ExecValidationAndArgvBuilding(t *testing.T) {
	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			_, _ = io.WriteString(inv.Stdout, `{"campaigns":[{"campaign_id":"c1"}]}`)
			return &fakeEvalProcessHandle{}, nil
		},
	}
	svc, _ := newTestEvalManageService(t, runner)

	t.Run("rejects empty command", func(t *testing.T) {
		_, err := svc.Exec(t.Context(), models.EvalCommandRequest{})
		require.ErrorIs(t, err, constants.ErrEvalManageCommandRequired)
	})

	t.Run("rejects unknown command", func(t *testing.T) {
		_, err := svc.Exec(t.Context(), models.EvalCommandRequest{Command: []string{"shell", "exec"}})
		require.ErrorIs(t, err, constants.ErrEvalManageCommandUnknown)
	})

	t.Run("rejects unknown flag", func(t *testing.T) {
		_, err := svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"campaigns", "list"},
			Flags:   []models.EvalFlagInput{{Name: "evil-flag", Value: "1"}},
		})
		require.ErrorIs(t, err, constants.ErrEvalManageFlagUnknown)
	})

	t.Run("rejects invalid typed flag values", func(t *testing.T) {
		_, err := svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"campaigns", "create"},
			Flags:   []models.EvalFlagInput{{Name: "reps", Value: "-3"}},
		})
		require.ErrorIs(t, err, constants.ErrEvalManageFlagInvalid)

		_, err = svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"campaigns", "create"},
			Flags:   []models.EvalFlagInput{{Name: "timeout", Value: "not-a-duration"}},
		})
		require.ErrorIs(t, err, constants.ErrEvalManageFlagInvalid)
	})

	t.Run("builds validated argv with flag delimiter and parses JSON output", func(t *testing.T) {
		archived := true
		resp, err := svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"campaigns", "create"},
			Args:    []string{"my-camp", "-tricky-selector"},
			Flags: []models.EvalFlagInput{
				{Name: "reps", Value: "3"},
				{Name: "family", Values: []string{"gemma4", "qwen3"}},
				{Name: "timeout", Value: "2m"},
			},
		})
		require.NoError(t, err)
		assert.True(t, resp.OK)
		assert.Equal(t, 0, resp.ExitCode)
		assert.True(t, resp.JSONOutput)
		assert.JSONEq(t, `{"campaigns":[{"campaign_id":"c1"}]}`, string(resp.Data))

		runner.mu.Lock()
		inv := runner.invocations[len(runner.invocations)-1]
		runner.mu.Unlock()
		assert.Equal(t, "/usr/local/bin/ztd", inv.Binary)
		assert.Contains(t, inv.Argv, "--port=9443")
		assert.Contains(t, inv.Argv, "--json")
		assert.Contains(t, inv.Argv, "--reps=3")
		assert.Contains(t, inv.Argv, "--family=gemma4")
		assert.Contains(t, inv.Argv, "--family=qwen3")
		assert.Contains(t, inv.Argv, "--timeout=2m")
		// Positional args must follow "--" so leading dashes cannot smuggle flags.
		sepIdx := -1
		for i, a := range inv.Argv {
			if a == "--" {
				sepIdx = i
				break
			}
		}
		require.NotEqual(t, -1, sepIdx)
		assert.Equal(t, []string{"my-camp", "-tricky-selector"}, inv.Argv[sepIdx+1:])

		// Boolean flag test on campaigns list.
		resp, err = svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"campaigns", "list"},
			Flags:   []models.EvalFlagInput{{Name: "archived", Bool: &archived}},
		})
		require.NoError(t, err)
		assert.True(t, resp.OK)
		runner.mu.Lock()
		inv = runner.invocations[len(runner.invocations)-1]
		runner.mu.Unlock()
		assert.Contains(t, inv.Argv, "--archived=true")
	})

	t.Run("omits --json for noJSON commands", func(t *testing.T) {
		resp, err := svc.Exec(t.Context(), models.EvalCommandRequest{
			Command: []string{"missions", "list"},
		})
		require.NoError(t, err)
		assert.False(t, resp.JSONOutput)
		runner.mu.Lock()
		inv := runner.invocations[len(runner.invocations)-1]
		runner.mu.Unlock()
		assert.NotContains(t, inv.Argv, "--json")
	})
}

func TestEvalManageService_ExecReturnsAListingLargerThanATaskMayRetain(t *testing.T) {
	listing := `{"campaigns":["` + strings.Repeat("c", evalManageMaxTaskOutputBytes) + `"]}`
	svc, _ := newTestEvalManageService(t, &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			_, _ = io.WriteString(inv.Stdout, listing)
			return &fakeEvalProcessHandle{}, nil
		},
	})

	resp, err := svc.Exec(t.Context(), models.EvalCommandRequest{Command: []string{"campaigns", "list"}})

	require.NoError(t, err)
	assert.False(t, resp.StdoutTruncated)
	assert.Len(t, resp.Data, len(listing))
}

func TestEvalManageService_InlineFilesStageUnderRuntimeTmpAndCleanUp(t *testing.T) {
	var observedPath string
	var observedContent string
	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			observedPath = inv.Argv[len(inv.Argv)-1]
			b, err := os.ReadFile(observedPath)
			if err == nil {
				observedContent = string(b)
			}
			_, _ = io.WriteString(inv.Stdout, `{"id":"custom-suite"}`)
			return &fakeEvalProcessHandle{}, nil
		},
	}
	svc, fileSvc := newTestEvalManageService(t, runner)

	resp, err := svc.Exec(t.Context(), models.EvalCommandRequest{
		Command: []string{"suites", "create"},
		InlineFiles: []models.EvalInlineFile{
			{Target: "arg:0", Name: "../../escape/my-suite.json", Content: `{"id":"custom-suite"}`},
		},
	})
	require.NoError(t, err)
	assert.True(t, resp.OK)
	assert.JSONEq(t, `{"id":"custom-suite"}`, observedContent)
	assert.True(t, strings.HasPrefix(observedPath, fileSvc.Resolve(constants.TmpDirname)),
		"inline file %q must be staged inside .ztd/tmp (INV-FS-11)", observedPath)

	// Scratch directory must be cleaned up once Exec returns.
	_, statErr := os.Stat(filepath.Dir(observedPath))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestEvalManageService_AsyncTaskLifecycleAndCancellation(t *testing.T) {
	releaseCh := make(chan struct{})
	interrupted := make(chan struct{}, 1)
	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			_, _ = io.WriteString(inv.Stdout, "starting mission\n")
			return &fakeEvalProcessHandle{
				interruptFn: func() error {
					select {
					case interrupted <- struct{}{}:
					default:
					}
					close(releaseCh)
					return nil
				},
				waitFn: func() (int, error) {
					<-releaseCh
					_, _ = io.WriteString(inv.Stderr, "interrupted cleanly\n")
					return 130, nil
				},
			}, nil
		},
	}
	svc, _ := newTestEvalManageService(t, runner)

	sum, err := svc.StartTask(t.Context(), models.EvalCommandRequest{
		Command: []string{"missions", "start"},
		Args:    []string{"m1"},
	})
	require.NoError(t, err)
	assert.Equal(t, models.EvalTaskStatusRunning, sum.Status)
	assert.Equal(t, "missions start", sum.CommandKey)

	// Deleting a running task fails with ErrEvalManageTaskRunning.
	err = svc.DeleteTask(t.Context(), sum.ID)
	require.ErrorIs(t, err, constants.ErrEvalManageTaskRunning)

	// Live stdout is observable while running.
	detail, err := svc.GetTask(sum.ID)
	require.NoError(t, err)
	assert.Contains(t, detail.Stdout, "starting mission")

	// Cancel sends graceful interrupt.
	_, err = svc.CancelTask(sum.ID, false)
	require.NoError(t, err)
	select {
	case <-interrupted:
	case <-time.After(2 * time.Second):
		t.Fatal("expected Interrupt to be called")
	}

	require.Eventually(t, func() bool {
		d, getErr := svc.GetTask(sum.ID)
		return getErr == nil && d.Status == models.EvalTaskStatusCanceled
	}, 2*time.Second, 10*time.Millisecond)

	// Canceling an already-finished task returns ErrEvalManageTaskNotRunning.
	_, err = svc.CancelTask(sum.ID, false)
	require.ErrorIs(t, err, constants.ErrEvalManageTaskNotRunning)

	// Now deleting the finished task succeeds.
	require.NoError(t, svc.DeleteTask(t.Context(), sum.ID))
	_, err = svc.GetTask(sum.ID)
	require.ErrorIs(t, err, constants.ErrEvalManageTaskNotFound)

	// Non-zero exit in synchronous Exec returns OK=false with stderr message.
	failRunner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			_, _ = io.WriteString(inv.Stderr, "evaluation: campaign not found\n")
			return &fakeEvalProcessHandle{
				waitFn: func() (int, error) { return 1, nil },
			}, nil
		},
	}
	failSvc, _ := newTestEvalManageService(t, failRunner)
	failResp, err := failSvc.Exec(t.Context(), models.EvalCommandRequest{
		Command: []string{"campaigns", "list"},
	})
	require.NoError(t, err)
	assert.False(t, failResp.OK)
	assert.Equal(t, 1, failResp.ExitCode)
	assert.Equal(t, "evaluation: campaign not found", failResp.Error)
	assert.Empty(t, failResp.Data)
	_ = json.Valid(failResp.Data)
}

// The Gateway's cfg.WorkDir is the embedded Operator's isolated execution
// directory. Console eval commands must instead run from the Gateway's project
// root, where its CLI identity, vault, and evaluation registry live.
func TestEvalManageService_RunsFromGatewayProjectRootNotEmbeddedOperatorDir(t *testing.T) {
	var got EvalCommandInvocation
	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			got = inv
			_, _ = io.WriteString(inv.Stdout, `{"campaigns":[]}`)
			return &fakeEvalProcessHandle{}, nil
		},
	}
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))
	embeddedDir := fileSvc.Resolve(filepath.Join(constants.OperatorsDirname, constants.EmbeddedOperatorDirname))
	cfg := &config.Config{WorkDir: embeddedDir}
	svc, err := NewEvalManageService(EvalManageServiceDeps{
		Cfg:        cfg,
		FileSvc:    fileSvc,
		Logger:     slog.New(slog.DiscardHandler),
		BinaryPath: "/usr/local/bin/ztd",
		Runner:     runner,
		Catalog:    testEvalCatalog(),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(stopCtx)
	})

	_, err = svc.Exec(t.Context(), models.EvalCommandRequest{Command: []string{"campaigns", "list"}})
	require.NoError(t, err)

	wantRoot := filepath.Dir(fileSvc.Resolve(""))
	assert.Equal(t, wantRoot, got.WorkDir)
	assert.Contains(t, got.Argv, "--project-root="+wantRoot)
	assert.NotContains(t, got.Argv, "--project-root="+embeddedDir)
}
