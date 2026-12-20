// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLlamaCppBackend_RouterStateFailsClosed(t *testing.T) {
	for name, body := range map[string]string{
		"missing data":    `{}`,
		"null data":       `{"data":null}`,
		"missing status":  `{"data":[{"id":"qwen3"}]}`,
		"unknown status":  `{"data":[{"id":"qwen3","status":{"value":"unknown"}}]}`,
		"duplicate model": `{"data":[{"id":"qwen3","status":{"value":"unloaded"}},{"id":"qwen3","status":{"value":"loaded"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/models", r.URL.Path, "invalid state must be rejected before unloading")
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(server.Close)
			backend, err := NewLlamaCppBackend(server.URL, testutil.TempDir(t), LlamaCppBackendOptions{}, testutil.NewTestLogger())
			require.NoError(t, err)
			ctx := testutil.Context(t)
			_, err = backend.Status(ctx)
			require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid)
			_, err = backend.ReadResidency(ctx)
			require.ErrorIs(t, err, constants.ErrInferenceProviderResponseInvalid)
			require.ErrorIs(t, backend.ReleaseModels(ctx, []string{"qwen3"}), constants.ErrInferenceProviderResponseInvalid)
		})
	}
}

func TestLlamaCppBackend_RejectsDigestDriftDuringProviderCall(t *testing.T) {
	for _, decision := range []bool{false, true} {
		name := "generate"
		if decision {
			name = "decide"
		}
		t.Run(name, func(t *testing.T) {
			root := testutil.TempDir(t)
			digest := writeLlamaCppTestModel(t, root, "qwen3.gguf", []byte("before"))
			router := inferencetest.NewFakeLlamaCppRouter("qwen3")
			router.Provider = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := os.WriteFile(filepath.Join(root, "qwen3.gguf"), []byte("after"), constants.PermFilePrivate); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if decision {
					assert.Equal(t, "/v1/systemone", r.URL.Path)
					_, _ = w.Write([]byte(`{"model":"qwen3","answers":{"safe":{"type":"noul","noul":0.99}},"usage":{"input_tokens":12,"output_tokens":1}}`))
				} else {
					assert.Equal(t, "/v1/chat/completions", r.URL.Path)
					_, _ = w.Write([]byte(inferencetest.FakeLlamaCppStream))
				}
			})
			server := httptest.NewServer(router)
			t.Cleanup(server.Close)
			backend, err := NewLlamaCppBackend(server.URL, root, LlamaCppBackendOptions{}, testutil.NewTestLogger())
			require.NoError(t, err)
			ctx := testutil.Context(t)
			if decision {
				response, err := backend.Decide(ctx, models.DecisionRequest{Model: "qwen3", ModelDigest: digest, Input: decisionInput()})
				require.ErrorIs(t, err, constants.ErrInferenceModelDigestMismatch)
				assert.Nil(t, response)
			} else {
				response, err := backend.Generate(ctx, models.GenerateRequest{Model: "qwen3", ModelDigest: digest, Messages: textInferenceMessages("hi")})
				require.ErrorIs(t, err, constants.ErrInferenceModelDigestMismatch)
				assert.Nil(t, response)
			}
		})
	}
}

func TestLlamaCppModelDigester_RehashesSameSizeWriteWithRestoredMtime(t *testing.T) {
	root := testutil.TempDir(t)
	path := filepath.Join(root, "m.gguf")
	first := writeLlamaCppTestModel(t, root, "m.gguf", []byte("first"))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	digester := newLlamaCppModelDigester(root, testutil.NewTestLogger())
	// Advance the injected clock beyond the settle window without sleeping.
	digester.now = func() time.Time { return time.Now().Add(time.Hour) }
	_, digest, err := digester.modelDigest(testutil.Context(t), "m")
	require.NoError(t, err)
	require.Equal(t, first, digest)
	ctx := testutil.Context(t)
	// Repeat the write until the filesystem's change-time tick advances.
	// The injected future clock above deliberately bypasses the settle window.
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		if !assert.NoError(collect, os.WriteFile(path, []byte("other"), constants.PermFilePrivate)) {
			return
		}
		if !assert.NoError(collect, os.Chtimes(path, old, old)) {
			return
		}
		_, digest, err := digester.modelDigest(ctx, "m")
		assert.NoError(collect, err)
		assert.Equal(collect, models.SHA256Hex([]byte("other")), digest, "restoring mtime must not conceal changed weights")
	}, time.Second, time.Millisecond)
}

func TestLlamaCppModelDigester_CanceledContextDoesNotReturnCachedDigest(t *testing.T) {
	root := testutil.TempDir(t)
	writeLlamaCppTestModel(t, root, "m.gguf", []byte("weights"))
	digester := newLlamaCppModelDigester(root, testutil.NewTestLogger())
	digester.now = func() time.Time { return time.Now().Add(time.Hour) }
	_, _, err := digester.modelDigest(testutil.Context(t), "m")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(testutil.Context(t))
	cancel()
	_, digest, err := digester.modelDigest(ctx, "m")
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, digest)
}

// llamaCppTestGGUF is a minimal GGUF v3 header naming the model architecture.
// recordedChatBody decodes the last chat request the router received.
func recordedChatBody(t *testing.T, router *inferencetest.FakeLlamaCppRouter) llamaCppChatRequest {
	t.Helper()
	var body llamaCppChatRequest
	require.NoError(t, json.Unmarshal(router.ChatBody(), &body))
	return body
}

func newLlamaCppTestBackend(t *testing.T, router *inferencetest.FakeLlamaCppRouter) (*LlamaCppBackend, string) {
	t.Helper()
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	root := testutil.TempDir(t)
	backend, err := NewLlamaCppBackend(server.URL, root, LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.NoError(t, err)
	return backend, root
}

func writeLlamaCppTestModel(t *testing.T, root, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(path, body, constants.PermFilePrivate))
	return models.SHA256Hex(body)
}

func TestLlamaCppBackend_GenerateVerifiesDigestAndUnloadsOnKeepAliveZero(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	router.Stream = inferencetest.FakeLlamaCppStream
	backend, root := newLlamaCppTestBackend(t, router)
	digest := writeLlamaCppTestModel(t, root, "qwen3.gguf", inferencetest.GGUF("qwen3"))

	resp, err := backend.Generate(testutil.Context(t), models.GenerateRequest{
		Model:       "qwen3",
		ModelDigest: digest,
		KeepAlive:   "0",
		Messages:    textInferenceMessages("hi"),
	})
	require.NoError(t, err)
	assert.Equal(t, "hello", resp.Parts[0].GetText())
	assert.Equal(t, "stop", resp.FinishReason)
	assert.Equal(t, int32(7), resp.PromptTokens)
	assert.Equal(t, int32(2), resp.CompletionTokens)
	assert.Equal(t, int32(9), resp.TotalTokens)
	require.NotNil(t, resp.CacheTokens)
	assert.Equal(t, int32(3), *resp.CacheTokens)
	require.NotNil(t, resp.ThinkingTokens, "a stream without reasoning measures zero thinking tokens")
	assert.Zero(t, *resp.ThinkingTokens)
	assert.Equal(t, int64(4_000_000), *resp.PromptEvalDurationNS)
	assert.Equal(t, int64(8_000_000), *resp.GenerationDurationNS)
	assert.NotNil(t, resp.TimeToFirstTokenNS)
	assert.Equal(t, digest, resp.ServedModelDigest)
	assert.NotEmpty(t, resp.NormalizedRequestHash)
	assert.NotEmpty(t, resp.OutputHash)
	assert.True(t, recordedChatBody(t, router).Stream)
	assert.True(t, recordedChatBody(t, router).TimingsPerToken)
	assert.Zero(t, recordedChatBody(t, router).Temperature)
	assert.Equal(t, int32(inferencetest.FakeLlamaCppContextWindow), recordedChatBody(t, router).MaxTokens, "an unstated limit runs to the loaded window")
	assert.Equal(t, int32(inferencetest.FakeLlamaCppContextWindow), resp.ContextWindow)
	assert.Equal(t, []string{"GET /models", "POST /models/load", "GET /models", "GET /props", "POST /v1/chat/completions", "POST /models/unload"}, router.Calls())
}

func TestLlamaCppBackend_GenerateFailsClosedBeforeEgress(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	router.Stream = inferencetest.FakeLlamaCppStream
	backend, root := newLlamaCppTestBackend(t, router)
	writeLlamaCppTestModel(t, root, "qwen3.gguf", inferencetest.GGUF("qwen3"))

	_, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", ModelDigest: models.SHA256Hex([]byte("other")), Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, err, constants.ErrInferenceModelDigestMismatch)
	_, err = backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "absent", ModelDigest: models.SHA256Hex([]byte("other")), Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, err, constants.ErrInferenceModelNotFound)
	_, err = backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", KeepAlive: "5m", Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, err, constants.ErrInferenceCapabilityUnsupported)
	assert.Empty(t, router.Calls(), "no request leaves before validation and digest verification pass")
}

func TestLlamaCppBackend_GenerateEnforcesContextLimit(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	router.Stream = inferencetest.FakeLlamaCppStream
	backend, _ := newLlamaCppTestBackend(t, router)
	limit := int32(8)

	_, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", ContextLimit: &limit, Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, err, constants.ErrInferenceContextOverflow)
}

func TestLlamaCppBackend_GenerateClassifiesProviderErrors(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	router.Provider = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"type":"exceed_context_size_error","message":"request exceeds the available context size"}}`))
	})
	backend, _ := newLlamaCppTestBackend(t, router)

	_, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, err, constants.ErrInferenceContextOverflow)
}

func TestLlamaCppBackend_GenerateOutputIsBoundedByLoadedContextWindow(t *testing.T) {
	for _, tt := range []struct {
		name      string
		requested int32
		want      int32
	}{
		{name: "unset runs to the loaded window", requested: 0, want: inferencetest.FakeLlamaCppContextWindow},
		{name: "stated value below the window passes through", requested: 512, want: 512},
		{name: "stated value above the window is the window", requested: inferencetest.FakeLlamaCppContextWindow * 2, want: inferencetest.FakeLlamaCppContextWindow},
	} {
		t.Run(tt.name, func(t *testing.T) {
			router := inferencetest.NewFakeLlamaCppRouter("qwen3")
			router.Stream = inferencetest.FakeLlamaCppStream
			backend, _ := newLlamaCppTestBackend(t, router)

			response, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", MaxTokens: tt.requested, Messages: textInferenceMessages("hi")})

			require.NoError(t, err)
			assert.Equal(t, tt.want, recordedChatBody(t, router).MaxTokens)
			assert.Equal(t, int32(inferencetest.FakeLlamaCppContextWindow), response.ContextWindow)
		})
	}
}

func TestLlamaCppBackend_GenerateLoadsModelBeforeGenerating(t *testing.T) {
	for _, tt := range []struct {
		name      string
		status    string
		wantCalls []string
		wantWarm  bool
	}{
		{name: "unloaded model is loaded", status: "unloaded", wantCalls: []string{"GET /models", "POST /models/load", "GET /models", "GET /props", "POST /v1/chat/completions"}},
		{name: "downloaded model is loaded", status: "downloaded", wantCalls: []string{"GET /models", "POST /models/load", "GET /models", "GET /props", "POST /v1/chat/completions"}},
		{name: "loaded model is not reloaded", status: "loaded", wantCalls: []string{"GET /models", "GET /props", "POST /v1/chat/completions"}, wantWarm: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			router := inferencetest.NewFakeLlamaCppRouter("qwen3")
			router.SetStatus("qwen3", tt.status)
			router.Stream = inferencetest.FakeLlamaCppStream
			backend, _ := newLlamaCppTestBackend(t, router)

			response, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, router.Calls())
			require.NotNil(t, response.LoadDurationNS)
			if tt.wantWarm {
				assert.Zero(t, *response.LoadDurationNS, "a resident model reports a zero load so the attempt classifies warm")
			}
		})
	}
}

func TestLlamaCppBackend_GenerateFailsClosedWithoutALoadedWindow(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*inferencetest.FakeLlamaCppRouter)
		want   []error
	}{
		{name: "no window reported", mutate: func(f *inferencetest.FakeLlamaCppRouter) { f.ContextWindow = 0 }, want: []error{constants.ErrInferenceContextWindowUnavailable, constants.ErrInferenceProviderResponseInvalid}},
		{name: "load falls back to unloaded", mutate: func(f *inferencetest.FakeLlamaCppRouter) { f.LoadFails = true }, want: []error{constants.ErrInferenceModelLoadFailed}},
		{name: "router reports a failed model", mutate: func(f *inferencetest.FakeLlamaCppRouter) { f.SetStatus("qwen3", "incomplete") }, want: []error{constants.ErrInferenceBackendUnavailable}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			router := inferencetest.NewFakeLlamaCppRouter("qwen3")
			router.Stream = inferencetest.FakeLlamaCppStream
			tt.mutate(router)
			backend, _ := newLlamaCppTestBackend(t, router)

			response, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})

			require.Error(t, err)
			assert.Nil(t, response)
			for _, want := range tt.want {
				require.ErrorIs(t, err, want)
			}
			assert.NotContains(t, router.Calls(), "POST /v1/chat/completions", "no generation runs without a loaded window")
		})
	}
}

func TestLlamaCppBackend_InventoryDescribesModelsUnderTheModelRoot(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3", "preset-only")
	backend, root := newLlamaCppTestBackend(t, router)
	body := inferencetest.GGUF("qwen3")
	digest := writeLlamaCppTestModel(t, root, filepath.Join("qwen3", "qwen3-q4.gguf"), body)
	writeLlamaCppTestModel(t, root, filepath.Join("qwen3", "mmproj-qwen3.gguf"), []byte("projector"))

	entries, err := backend.ListProviderModelInventory(testutil.Context(t))
	require.NoError(t, err)
	require.Len(t, entries, 1, "a router model outside the model root cannot be digested and is skipped")
	entry := entries[0]
	assert.Equal(t, constants.InferenceProviderLlamaCpp, entry.ProviderClass)
	assert.Equal(t, "qwen3", entry.ServedModelTag)
	assert.Equal(t, digest, entry.ModelDigest)
	assert.Equal(t, "qwen3", entry.ModelFamily)
	assert.Equal(t, constants.ModelWeightFormatGGUF, entry.Format)
	assert.Equal(t, uint64(len(body)), entry.ArtifactSizeBytes)
	assert.Equal(t, uint32(32768), entry.ContextLimit)
	assert.Equal(t, []string{"completion", "vision"}, entry.AdvertisedCapabilities)
}

// Inventory logs carry counts, sizes and error kinds only: a skipped router
// model's error names the model and can name its path, and each hashed file
// reports progress without naming the file (INV-STOR-LOG-01).
func TestLlamaCppBackend_InventoryLogsProgressWithoutExecutionContent(t *testing.T) {
	server := httptest.NewServer(inferencetest.NewFakeLlamaCppRouter("qwen3", "preset-only"))
	t.Cleanup(server.Close)
	root := testutil.TempDir(t)
	logger, sink := testutil.NewBufferLogger(t)
	backend, err := NewLlamaCppBackend(server.URL, root, LlamaCppBackendOptions{}, logger)
	require.NoError(t, err)
	body := inferencetest.GGUF("qwen3")
	writeLlamaCppTestModel(t, root, filepath.Join("qwen3", "qwen3-q4.gguf"), body)

	_, err = backend.ListProviderModelInventory(testutil.Context(t))
	require.NoError(t, err)

	logged := sink.String()
	assert.NotContains(t, logged, root, "no log line names a path under the model root")
	assert.NotContains(t, logged, "preset-only", "a skipped model is counted, not named")
	assert.Contains(t, logged, "Model file hashed")
	assert.Contains(t, logged, fmt.Sprintf("size_bytes=%d", len(body)))
	assert.Contains(t, logged, "Provider model inventory listed")
	assert.Contains(t, logged, "models=1")
	assert.Contains(t, logged, "skipped=1")
}

func TestLlamaCppBackend_InventoryErrorNamesItsOperationOnce(t *testing.T) {
	// A closed server refuses the connection at once.
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	backend, err := NewLlamaCppBackend(server.URL, testutil.TempDir(t), LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.NoError(t, err)

	_, err = backend.ListProviderModelInventory(testutil.Context(t))

	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)
	assert.Equal(t, 1, strings.Count(err.Error(), "list provider model inventory"))
}

func TestLlamaCppBackend_InventoryWithNoResolvableModelFailsClosed(t *testing.T) {
	backend, _ := newLlamaCppTestBackend(t, inferencetest.NewFakeLlamaCppRouter("preset-only"))
	_, err := backend.ListProviderModelInventory(testutil.Context(t))
	require.ErrorIs(t, err, constants.ErrInferenceModelNotFound)
}

func TestLlamaCppBackend_ReleaseModelsUnloadsResidentModels(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3", "gemma", "idle")
	router.SetStatus("qwen3", "loaded")
	router.SetStatus("gemma", "sleeping")
	backend, _ := newLlamaCppTestBackend(t, router)

	residency, err := backend.ReadResidency(testutil.Context(t))
	require.NoError(t, err)
	assert.Equal(t, []ProviderResidencyModel{{Name: "qwen3"}, {Name: "gemma"}}, residency.Models)

	require.NoError(t, backend.ReleaseModels(testutil.Context(t), []string{"qwen3", "gemma", "idle"}))
	assert.Equal(t, []string{"GET /models", "GET /models", "POST /models/unload", "POST /models/unload", "GET /models"}, router.Calls())

	residency, err = backend.ReadResidency(testutil.Context(t))
	require.NoError(t, err)
	assert.Empty(t, residency.Models)
}

func TestLlamaCppBackend_ReleaseModelsFailsClosed(t *testing.T) {
	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	backend, _ := newLlamaCppTestBackend(t, router)

	require.ErrorIs(t, backend.ReleaseModels(testutil.Context(t), nil), constants.ErrInferenceModelTagInvalid)
	require.ErrorIs(t, backend.ReleaseModels(testutil.Context(t), []string{"qwen3;whoami"}), constants.ErrInferenceModelTagInvalid)
	require.ErrorIs(t, backend.ReleaseModels(testutil.Context(t), []string{"absent"}), constants.ErrInferenceModelNotFound)
	assert.NotContains(t, router.Calls(), "POST /models/unload")
}

func TestLlamaCppModelDigester_CachesSettledFilesAndRehashesChanges(t *testing.T) {
	root := testutil.TempDir(t)
	path := filepath.Join(root, "m.gguf")
	first := writeLlamaCppTestModel(t, root, "m.gguf", []byte("first"))
	settled := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, settled, settled))
	digester := newLlamaCppModelDigester(root, testutil.NewTestLogger())
	digester.now = func() time.Time { return time.Now().Add(time.Hour) }

	_, digest, err := digester.modelDigest(testutil.Context(t), "m")
	require.NoError(t, err)
	assert.Equal(t, first, digest)
	assert.Contains(t, digester.cached, path, "a file older than the settle window is cached")

	digester.now = time.Now
	second := writeLlamaCppTestModel(t, root, "m.gguf", []byte("second"))
	_, digest, err = digester.modelDigest(testutil.Context(t), "m")
	require.NoError(t, err)
	assert.Equal(t, second, digest, "a changed file identity is re-hashed")
	assert.NotContains(t, digester.cached, path, "a file changed within the settle window is not cached")
}

func TestLlamaCppModelDigester_ComposesSplitModelDigest(t *testing.T) {
	root := testutil.TempDir(t)
	firstShard := writeLlamaCppTestModel(t, root, "big-00001-of-00002.gguf", []byte("a"))
	secondShard := writeLlamaCppTestModel(t, root, "big-00002-of-00002.gguf", []byte("b"))
	digester := newLlamaCppModelDigester(root, testutil.NewTestLogger())

	model, digest, err := digester.modelDigest(testutil.Context(t), "big-00001-of-00002")
	require.NoError(t, err)
	assert.Len(t, model.Shards, 2)
	assert.Equal(t, models.SHA256Hex([]byte(firstShard+"\n"+secondShard)), digest)

	_, _, err = digester.modelDigest(testutil.Context(t), "absent")
	require.ErrorIs(t, err, constants.ErrInferenceModelNotFound)
}

func TestLlamaCppBackend_ModelPullAndCopyFailClosed(t *testing.T) {
	backend, err := NewLlamaCppBackend("http://127.0.0.1:1", testutil.TempDir(t), LlamaCppBackendOptions{}, slog.Default())
	require.NoError(t, err)

	require.ErrorIs(t, backend.PullModel(t.Context(), "qwen3:0.6b"), constants.ErrInferenceProviderOllamaRequired)
	require.ErrorIs(t, backend.CopyModel(t.Context(), "qwen3:0.6b", "alias:1b"), constants.ErrInferenceProviderOllamaRequired)
}

func TestLlamaCppBackend_InventoryRefreshesRouterWhenDiskHasNewModel(t *testing.T) {
	root := testutil.TempDir(t)
	writeLlamaCppTestModel(t, root, filepath.Join("qwen3", "model.gguf"), inferencetest.GGUF("qwen3"))
	mergedDigest := writeLlamaCppTestModel(t, root, "qwen3-lora-e1-r8.gguf", inferencetest.GGUF("qwen3"))

	refreshed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		unloaded := map[string]any{"value": "unloaded"}
		modelsList := []map[string]any{{"id": "qwen3", "status": unloaded}}
		if refreshed {
			modelsList = append(modelsList, map[string]any{"id": "qwen3-lora-e1-r8", "status": unloaded})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": modelsList})
	}))
	t.Cleanup(server.Close)

	refreshCalls := 0
	backend, err := NewLlamaCppBackend(server.URL, root, LlamaCppBackendOptions{
		RefreshRouter: func(context.Context) error {
			refreshCalls++
			refreshed = true
			return nil
		},
	}, testutil.NewTestLogger())
	require.NoError(t, err)

	entries, err := backend.ListProviderModelInventory(testutil.Context(t))
	require.NoError(t, err)
	assert.Equal(t, 1, refreshCalls)
	require.Len(t, entries, 2)
	assert.Equal(t, "qwen3", entries[0].ServedModelTag)
	assert.Equal(t, "qwen3-lora-e1-r8", entries[1].ServedModelTag)
	assert.Equal(t, mergedDigest, entries[1].ModelDigest)
}

func TestLlamaCppBackend_ConcurrentGenerateCoalescesModelLoad(t *testing.T) {
	var mu sync.Mutex
	status := "unloaded"
	var loadRequests atomic.Int32
	loadStarted := make(chan struct{})
	var startOnce sync.Once

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			mu.Lock()
			cur := status
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(llamaCppModelsResponse{
				Data: []llamaCppRouterModel{{ID: "qwen3", Status: llamaCppModelStatus{Value: cur}}},
			})
		case "/models/load":
			count := loadRequests.Add(1)
			mu.Lock()
			if status != "unloaded" {
				mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			status = "loading"
			mu.Unlock()
			if count == 1 {
				startOnce.Do(func() { close(loadStarted) })
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/props":
			mu.Lock()
			cur := status
			mu.Unlock()
			if cur != "loaded" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d}}`, inferencetest.FakeLlamaCppContextWindow)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(inferencetest.FakeLlamaCppStream))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	backend, err := NewLlamaCppBackend(server.URL, testutil.TempDir(t), LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.NoError(t, err)

	ctx := testutil.Context(t)
	const workers = 3
	results := make([]*models.GenerateResponse, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = backend.Generate(ctx, models.GenerateRequest{
				Model:    "qwen3",
				Messages: textInferenceMessages("hi"),
			})
		}(i)
	}
	close(start)

	select {
	case <-loadStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial model load")
	}
	// Hold the router in "loading" briefly so all concurrent callers contend on loadModel.
	time.Sleep(25 * time.Millisecond)
	mu.Lock()
	status = "loaded"
	mu.Unlock()

	wg.Wait()
	assert.Equal(t, int32(1), loadRequests.Load(), "concurrent generations for the same unloaded model must issue only one POST /models/load")
	warmCount := 0
	coldCount := 0
	for i := range workers {
		require.NoError(t, errs[i], "worker %d failed", i)
		require.NotNil(t, results[i])
		require.NotNil(t, results[i].LoadDurationNS)
		if *results[i].LoadDurationNS == 0 {
			warmCount++
		} else {
			coldCount++
		}
	}
	assert.Equal(t, 1, coldCount, "only the caller that drove the load should report a cold load duration")
	assert.Equal(t, workers-1, warmCount, "waiters that observed the loaded model should classify warm")
}

func TestLlamaCppBackend_ConcurrentGenerateRespectsCancellationWhileWaitingForModelLoad(t *testing.T) {
	var mu sync.Mutex
	status := "unloaded"
	var loadRequests atomic.Int32
	loadStarted := make(chan struct{})
	var startOnce sync.Once

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			mu.Lock()
			cur := status
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(llamaCppModelsResponse{
				Data: []llamaCppRouterModel{{ID: "qwen3", Status: llamaCppModelStatus{Value: cur}}},
			})
		case "/models/load":
			loadRequests.Add(1)
			mu.Lock()
			if status != "unloaded" {
				mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			status = "loading"
			mu.Unlock()
			startOnce.Do(func() { close(loadStarted) })
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/props":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d}}`, inferencetest.FakeLlamaCppContextWindow)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(inferencetest.FakeLlamaCppStream))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	backend, err := NewLlamaCppBackend(server.URL, testutil.TempDir(t), LlamaCppBackendOptions{}, testutil.NewTestLogger())
	require.NoError(t, err)

	ctx := testutil.Context(t)
	leaderCtx, cancelLeader := context.WithCancel(ctx)
	t.Cleanup(cancelLeader)
	leaderDone := make(chan error, 1)
	go func() {
		_, err := backend.Generate(leaderCtx, models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})
		leaderDone <- err
	}()

	select {
	case <-loadStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for leader to start load")
	}

	// A waiter whose context cancels while the leader holds the load slot must return promptly.
	waiterCtx, cancelWaiter := context.WithTimeout(ctx, 25*time.Millisecond)
	t.Cleanup(cancelWaiter)
	_, waiterErr := backend.Generate(waiterCtx, models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})
	require.ErrorIs(t, waiterErr, constants.ErrInferenceBackendTimeout)

	// Canceling the leader while the model is still "loading" releases the slot so a follow-up caller awaits completion without reloading.
	cancelLeader()
	require.ErrorIs(t, <-leaderDone, context.Canceled)

	followerDone := make(chan error, 1)
	go func() {
		_, err := backend.Generate(ctx, models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})
		followerDone <- err
	}()
	time.Sleep(25 * time.Millisecond)
	mu.Lock()
	status = "loaded"
	mu.Unlock()
	require.NoError(t, <-followerDone)
	assert.Equal(t, int32(1), loadRequests.Load(), "follower must await the in-flight load instead of issuing a second POST /models/load")
}

func TestLlamaCppBackend_LoadModelRecoversWhenExternalClientStartsLoad(t *testing.T) {
	for _, tt := range []struct {
		name           string
		statusAfter500 string
		wantErr        error
	}{
		{name: "external client already loading", statusAfter500: "loading"},
		{name: "external client already loaded", statusAfter500: "loaded"},
		{name: "genuine load failure stays unloaded", statusAfter500: "unloaded", wantErr: constants.ErrInferenceModelLoadFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			status := "unloaded"
			modelPolls := 0

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/models":
					mu.Lock()
					modelPolls++
					if status == "loading" && modelPolls >= 3 {
						status = "loaded"
					}
					cur := status
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(llamaCppModelsResponse{
						Data: []llamaCppRouterModel{{ID: "qwen3", Status: llamaCppModelStatus{Value: cur}}},
					})
				case "/models/load":
					mu.Lock()
					status = tt.statusAfter500
					mu.Unlock()
					w.WriteHeader(http.StatusInternalServerError)
				case "/props":
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d}}`, inferencetest.FakeLlamaCppContextWindow)
				case "/v1/chat/completions":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(inferencetest.FakeLlamaCppStream))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			backend, err := NewLlamaCppBackend(server.URL, testutil.TempDir(t), LlamaCppBackendOptions{}, testutil.NewTestLogger())
			require.NoError(t, err)

			resp, err := backend.Generate(testutil.Context(t), models.GenerateRequest{Model: "qwen3", Messages: textInferenceMessages("hi")})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, resp)
		})
	}
}
