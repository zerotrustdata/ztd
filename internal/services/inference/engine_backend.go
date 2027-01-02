// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	engineBackendComponent         = "engine_backend"
	engineBackendPromptCacheScope  = "ztd-engine-operator-v1"
	enginePromptCacheMaxBytes      = 16 << 30 // 16 GiB disk cap matching ztd engine serve
	enginePromptCacheRAMBytes      = 4 << 30  // 4 GiB RAM tier matching ztd engine serve
	enginePromptCacheMinTokens     = 1024
	engineDefaultKVSlots           = 4
	engineDefaultKVCacheType       = "q8_0"
	maxEngineDecisionResponseBytes = 1 << 20
)

// engineModel is the in-process model contract consumed by EngineBackend.
// *llama.Model implements it when built with -tags llamaengine; unit tests
// inject a lightweight fake implementation.
type engineModel interface {
	engine.Backend
	ContextWindow() int
	Close()
}

// engineLoadParams configures one in-process GGUF model load.
type engineLoadParams struct {
	Path       string
	Name       string
	Device     string
	NCtx       int
	NBatch     int
	NThreads   int
	GPULayers  int
	Verbose    bool
	Slots      int
	SWAFull    bool
	FlashAttn  int
	CacheTypeK string
	CacheTypeV string
}

type engineModelLoader func(ctx context.Context, p engineLoadParams) (engineModel, error)

type engineDeviceMemoryFunc func(device string) (freeBytes, totalBytes uint64, ok bool)

type engineResident struct {
	id           string
	digest       string
	requestedCtx int
	ctxWindow    int
	model        engineModel
	active       sync.WaitGroup
}

// EngineBackend implements Provider directly in-process using ZTD Engine
// (internal/services/engine/llama), requiring no external llama-server process
// or loopback port. Models are discovered from modelRoot using the same
// llama.cpp --models-dir layout and SHA-256 digest rules as LlamaCppBackend,
// and served under constants.InferenceProviderZTDEngine ("ztd-engine").
type EngineBackend struct {
	modelRoot    string
	tuning       config.LlamaCppTuning
	modelsMax    int
	logger       *slog.Logger
	digester     *llamaCppModelDigester
	loader       engineModelLoader
	deviceMemory engineDeviceMemoryFunc
	promptCache  *engine.PromptCache
	decodeGuard  bool

	// loadSlot serializes model load, eviction, and unload transitions.
	loadSlot chan struct{}
	mu       sync.Mutex
	closed   bool
	resident map[string]*engineResident
	lru      []string
}

// NewEngineBackend constructs an in-process ZTD Engine inference provider over
// modelRoot. When fileSvc is non-nil, a signed on-disk prompt cache is opened
// inside the runtime root (.ztd/engine-prompt-cache). It fails closed when the
// binary was built without the native engine (-tags llamaengine).
func NewEngineBackend(modelRoot string, tuning config.LlamaCppTuning, fileSvc fs.RuntimeFileService, logger *slog.Logger) (*EngineBackend, error) {
	if !engineBuilt {
		return nil, fmt.Errorf("engine_backend: %w", constants.ErrInferenceEngineNotBuilt)
	}
	return newEngineBackendWithLoader(modelRoot, tuning, fileSvc, logger, defaultEngineModelLoader)
}

// SetDecodeGuard enables or disables opt-in decode-time governance (taint-aware
// tool narrowing before grammar compilation and secret-literal logit
// suppression inside reasoning and answer generation). Off by default so pure
// model-only inference and engine-guarded inference remain strictly separated.
func (b *EngineBackend) SetDecodeGuard(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.decodeGuard = enabled
}

func (b *EngineBackend) decodeGuardEnabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.decodeGuard
}

func openEnginePromptCache(fileSvc fs.RuntimeFileService, logger *slog.Logger) (*engine.PromptCache, error) {
	if fileSvc == nil {
		return nil, nil
	}
	if err := fileSvc.MkdirAll(context.Background(), constants.EnginePromptCacheDirname, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("engine_backend: prompt cache dir: %w", err)
	}
	cacheDir := fileSvc.Resolve(constants.EnginePromptCacheDirname)
	keyPath := fileSvc.Resolve(filepath.Join(constants.EnginePromptCacheDirname, constants.EnginePromptCacheKeyFilename))
	signer, err := engine.LoadSigner(keyPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("engine_backend: load prompt cache key: %w", err)
		}
		signer, err = engine.CreateSignerFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("engine_backend: create prompt cache key: %w", err)
		}
	}
	cache, err := engine.OpenPromptCache(engine.PromptCacheConfig{
		Dir:         cacheDir,
		Signer:      signer,
		MaxBytes:    enginePromptCacheMaxBytes,
		RAMMaxBytes: enginePromptCacheRAMBytes,
		MinTokens:   enginePromptCacheMinTokens,
		Logger:      logger,
	})
	if err != nil {
		return nil, fmt.Errorf("engine_backend: open prompt cache: %w", err)
	}
	return cache, nil
}

func newEngineBackendWithLoader(modelRoot string, tuning config.LlamaCppTuning, fileSvc fs.RuntimeFileService, logger *slog.Logger, loader engineModelLoader) (*EngineBackend, error) {
	if strings.TrimSpace(modelRoot) == "" {
		return nil, fmt.Errorf("engine_backend: %w", constants.ErrInferenceLlamaCppModelRootRequired)
	}
	if logger == nil {
		return nil, fmt.Errorf("engine_backend: logger: %w", constants.ErrMissingRequiredField)
	}
	if loader == nil {
		return nil, fmt.Errorf("engine_backend: loader: %w", constants.ErrMissingRequiredField)
	}
	if err := tuning.Validate(); err != nil {
		return nil, fmt.Errorf("engine_backend: %w", err)
	}
	if tuning.Parallel > 1 {
		return nil, fmt.Errorf("engine_backend: --inference-llamacpp-parallel %d (native engine supports 1 slot per model): %w", tuning.Parallel, constants.ErrInferenceLlamaCppTuningInvalid)
	}
	promptCache, err := openEnginePromptCache(fileSvc, logger)
	if err != nil {
		return nil, err
	}
	modelsMax := tuning.ModelsMax
	if modelsMax <= 0 {
		modelsMax = 1
	}
	return &EngineBackend{
		modelRoot:    modelRoot,
		tuning:       tuning,
		modelsMax:    modelsMax,
		logger:       logger,
		digester:     newLlamaCppModelDigester(modelRoot, logger),
		loader:       loader,
		deviceMemory: defaultEngineDeviceMemory,
		promptCache:  promptCache,
		loadSlot:     make(chan struct{}, 1),
		resident:     make(map[string]*engineResident),
	}, nil
}

// engineNormalizedRequest is the deterministic JSON payload hashed for
// NormalizedRequestHash on in-process generations.
type engineNormalizedRequest struct {
	Model             string                `json:"model"`
	Messages          []llamaCppChatMessage `json:"messages"`
	Tools             []ollamaTool          `json:"tools,omitempty"`
	ToolChoice        string                `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool                 `json:"parallel_tool_calls,omitempty"`
	Temperature       float32               `json:"temperature"`
	MaxTokens         int32                 `json:"max_tokens,omitempty"`
	TopP              *float32              `json:"top_p,omitempty"`
	TopK              *int32                `json:"top_k,omitempty"`
	Seed              *int32                `json:"seed,omitempty"`
	Stop              []string              `json:"stop,omitempty"`
	EnableThinking    *bool                 `json:"enable_thinking,omitempty"`
	JSONSchema        json.RawMessage       `json:"json_schema,omitempty"`
}

// engineRawCapture is the canonical provider artifact digested into the
// attempt store for each completed in-process generation.
type engineRawCapture struct {
	Model   string         `json:"model"`
	Message engine.Message `json:"message"`
	Stats   engine.Stats   `json:"stats"`
}

// Generate runs a chat completion directly in-process via llama.cpp and
// returns the generated parts, usage metadata, timings, and finish reason.
func (b *EngineBackend) Generate(ctx context.Context, req models.GenerateRequest) (*models.GenerateResponse, error) {
	if req.Model == "" {
		return nil, fmt.Errorf("engine_backend: generate: %w", constants.ErrInferenceModelRefInvalid)
	}
	unload, err := llamaCppUnloadAfterRequest(req.KeepAlive)
	if err != nil {
		return nil, err
	}
	if req.ModelDigest != "" {
		if err := b.verifyModelDigest(ctx, req.Model, req.ModelDigest); err != nil {
			return nil, err
		}
	}

	decodeGuard := b.decodeGuardEnabled()
	normReq, genParams, guardStats, err := engineGenParamsFor(req, decodeGuard)
	if err != nil {
		return nil, err
	}
	if decodeGuard && (guardStats.droppedTools > 0 || guardStats.denyLiteralCount > 0) {
		b.logger.Info("ZTD Engine decode guard applied",
			"provider", constants.InferenceProviderZTDEngine,
			"tainted", guardStats.tainted,
			"dropped_tools", guardStats.droppedTools,
			"deny_literal_count", guardStats.denyLiteralCount)
	}

	var stream *streamSegmenter
	if req.Stream {
		if reporter := ProgressReporterFromContext(ctx); reporter != nil {
			stream, err = newStreamSegmenter(req.Scrubber, reporter, req.ProviderAttemptID)
			if err != nil {
				return nil, fmt.Errorf("engine_backend: generate: %w", err)
			}
		}
	}

	resident, loaded, releaseLease, err := b.acquireModel(ctx, req.Model, b.tuning.CtxSize)
	if err != nil {
		return nil, err
	}
	defer func() {
		releaseLease()
		if unload {
			b.unloadAfterRequest(ctx, req.Model)
		}
	}()

	maxTokens := outputTokenLimit(req.MaxTokens, loaded)
	normReq.MaxTokens = maxTokens
	genParams.MaxTokens = int(maxTokens)
	if scope := b.promptCacheScope(resident); scope != nil {
		genParams.Cache = scope
	}

	body, err := json.Marshal(normReq)
	if err != nil {
		return nil, fmt.Errorf("engine_backend: marshal request: %w", err)
	}
	normalizedRequestHash := models.SHA256Hex(body)

	requestStartedAt := time.Now()
	genStream, err := resident.model.Start(ctx, genParams)
	if err != nil {
		return nil, b.classifyStartError(ctx, err)
	}
	defer genStream.Close()

	allowParallelToolCalls := req.ParallelToolCalls == nil || *req.ParallelToolCalls
	outcome, err := b.runGenerationLoop(ctx, genStream, requestStartedAt, req.Model, allowParallelToolCalls, req.ProviderAttemptID, stream)
	if err != nil {
		return nil, err
	}
	if outcome.stats.ForcedTokens > 0 || outcome.stats.ReusedTokens > 0 || outcome.stats.RestoredTokens > 0 {
		b.logger.Debug("ZTD Engine acceleration applied",
			"provider", constants.InferenceProviderZTDEngine,
			"forced_tokens", outcome.stats.ForcedTokens,
			"jumps", outcome.stats.Jumps,
			"cache_tier", outcome.stats.CacheTier,
			"reused_tokens", outcome.stats.ReusedTokens,
			"shared_tokens", outcome.stats.SharedTokens,
			"restored_tokens", outcome.stats.RestoredTokens,
			"slot", outcome.stats.Slot,
			"cache_restore_ms", outcome.stats.CacheRestoreMS,
			"cache_snapshot_ms", outcome.stats.CacheSnapshotMS)
	}

	if store := attemptStoreFromContext(ctx); store != nil {
		rawBytes, marshalErr := json.Marshal(engineRawCapture{
			Model:   req.Model,
			Message: outcome.finalMessage,
			Stats:   outcome.stats,
		})
		if marshalErr != nil {
			return nil, fmt.Errorf("engine_backend: marshal raw response: %w", marshalErr)
		}
		if err := store.RecordRawResponse(context.WithoutCancel(ctx), req.ProviderAttemptID, rawBytes); err != nil {
			return nil, fmt.Errorf("engine_backend: record raw response digest: %w", err)
		}
	}

	finishReason := outcome.finishReason
	if finishReason == "tool_calls" {
		finishReason = "stop"
	}
	if finishReason == "" {
		finishReason = "stop"
	}

	stoppedRepeating := finishReason == constants.InferenceFinishReasonRepetition
	if outcome.stats.PromptTokens < 0 || outcome.stats.CompletionTokens < 0 ||
		outcome.stats.PromptTokens > math.MaxInt32 || outcome.stats.CompletionTokens > math.MaxInt32 ||
		outcome.stats.CachedTokens < 0 || outcome.stats.CachedTokens > outcome.stats.PromptTokens ||
		int64(outcome.stats.PromptTokens)+int64(outcome.stats.CompletionTokens) > math.MaxInt32 {
		return nil, fmt.Errorf("engine_backend: generate: token usage: %w", constants.ErrInferenceProviderResponseInvalid)
	}
	promptTokens := int32(outcome.stats.PromptTokens)
	completionTokens := int32(outcome.stats.CompletionTokens)
	usageReported := outcome.stats.PromptTokens > 0 || outcome.stats.CompletionTokens > 0
	var cacheTokens *int32
	if usageReported {
		cached := int32(outcome.stats.CachedTokens)
		cacheTokens = &cached
	}
	var thinkingTokens *int32
	if usageReported {
		t := outcome.thinkingTokens
		if t > completionTokens {
			t = completionTokens
		}
		thinkingTokens = &t
	}

	if req.ContextLimit != nil && !stoppedRepeating {
		if !usageReported {
			return nil, fmt.Errorf("engine_backend: generate: context limit requires token usage: %w", constants.ErrInferenceProviderResponseInvalid)
		}
		if promptTokens >= *req.ContextLimit || int64(promptTokens)+int64(completionTokens) > int64(*req.ContextLimit) {
			return nil, fmt.Errorf("engine_backend: generate: %w: prompt_tokens=%d completion_tokens=%d context_limit=%d", constants.ErrInferenceContextOverflow, promptTokens, completionTokens, *req.ContextLimit)
		}
	}

	promptEvalDuration, generationDuration := engineDurations(outcome.stats)
	timingSource := operatorv1.InferenceTimingSource_INFERENCE_TIMING_SOURCE_UNSPECIFIED
	if loaded.LoadDurationNS != nil || promptEvalDuration != nil || generationDuration != nil || outcome.timeToFirstToken != nil {
		timingSource = operatorv1.InferenceTimingSource_INFERENCE_TIMING_SOURCE_PROVIDER
	}

	outputHash, err := models.ComputeInferenceOutputHash(outcome.parts, finishReason)
	if err != nil {
		return nil, fmt.Errorf("engine_backend: generate: %w", err)
	}

	servedModelDigest := ""
	if req.ModelDigest != "" {
		if err := b.verifyModelDigest(ctx, req.Model, req.ModelDigest); err != nil {
			return nil, err
		}
		servedModelDigest = req.ModelDigest
	}

	return &models.GenerateResponse{
		Parts:                 outcome.parts,
		PromptTokens:          promptTokens,
		CompletionTokens:      completionTokens,
		TotalTokens:           promptTokens + completionTokens,
		UsageReported:         usageReported,
		CacheTokens:           cacheTokens,
		ThinkingTokens:        thinkingTokens,
		LoadDurationNS:        loaded.LoadDurationNS,
		PromptEvalDurationNS:  promptEvalDuration,
		GenerationDurationNS:  generationDuration,
		TimeToFirstTokenNS:    outcome.timeToFirstToken,
		TimingSource:          timingSource,
		FinishReason:          finishReason,
		ContextWindow:         loaded.ContextWindow,
		Model:                 req.Model,
		ServedModelDigest:     servedModelDigest,
		NormalizedRequestHash: normalizedRequestHash,
		OutputHash:            outputHash,
	}, nil
}

type engineGenerationOutcome struct {
	parts            []*operatorv1.InferenceResponsePart
	finalMessage     engine.Message
	stats            engine.Stats
	finishReason     string
	thinkingTokens   int32
	timeToFirstToken *int64
}

func (b *EngineBackend) runGenerationLoop(
	ctx context.Context,
	genStream engine.Stream,
	requestStartedAt time.Time,
	requestedModel string,
	allowParallelToolCalls bool,
	providerAttemptID string,
	stream *streamSegmenter,
) (engineGenerationOutcome, error) {
	parts := make([]*operatorv1.InferenceResponsePart, 0)
	repetition := newRepetitionDetector()
	var timeToFirstToken *int64
	var sentReasoning int
	var sentContent int
	var thinkingTokens int32

	deliver := func(eventParts []*operatorv1.InferenceResponsePart) error {
		if len(eventParts) == 0 {
			return nil
		}
		if stream != nil {
			released, err := stream.accept(ctx, eventParts)
			if err != nil {
				return fmt.Errorf("engine_backend: generate: stream segments: %w", err)
			}
			eventParts = released
			if err := stream.publish(released, requestedModel, timeToFirstToken); err != nil {
				b.logger.Warn("Inference progress delivery failed", "provider_attempt_id", providerAttemptID, "error", err)
			}
		}
		parts = append(parts, eventParts...)
		return nil
	}

	finishStream := func() {
		if stream == nil {
			return
		}
		tail := stream.finish(ctx)
		if err := stream.publish(tail, requestedModel, timeToFirstToken); err != nil {
			b.logger.Warn("Inference progress delivery failed", "provider_attempt_id", providerAttemptID, "error", err)
		}
		parts = append(parts, tail...)
	}

	for {
		piece, done, err := genStream.Step(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return engineGenerationOutcome{}, transportError(ctx, engineBackendComponent, "generate", err)
			}
			return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: %w: %w", constants.ErrInferenceGenerateFailed, err)
		}

		if piece != "" {
			msg, parseErr := genStream.Message(false)
			if parseErr != nil {
				return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: %w: %w", constants.ErrInferenceProviderStreamError, parseErr)
			}
			var eventParts []*operatorv1.InferenceResponsePart
			grewReasoning := false
			grewAnswer := len(msg.ToolCalls) > 0
			if len(msg.ReasoningContent) > sentReasoning {
				delta := msg.ReasoningContent[sentReasoning:]
				sentReasoning = len(msg.ReasoningContent)
				grewReasoning = true
				eventParts = append(eventParts, &operatorv1.InferenceResponsePart{
					Part: &operatorv1.InferenceResponsePart_Thinking{Thinking: delta},
				})
			}
			if msg.Content != nil && len(*msg.Content) > sentContent {
				delta := (*msg.Content)[sentContent:]
				sentContent = len(*msg.Content)
				grewAnswer = true
				eventParts = append(eventParts, &operatorv1.InferenceResponsePart{
					Part: &operatorv1.InferenceResponsePart_Text{Text: delta},
				})
			}
			if grewReasoning && !grewAnswer {
				thinkingTokens++
			}
			if len(eventParts) > 0 && timeToFirstToken == nil {
				ttft := time.Since(requestStartedAt).Nanoseconds()
				timeToFirstToken = &ttft
			}
			if err := deliver(eventParts); err != nil {
				return engineGenerationOutcome{}, err
			}
			if !done && repetition.observe(eventParts) {
				finishStream()
				return engineGenerationOutcome{
					parts:            parts,
					stats:            genStream.Stats(),
					finishReason:     constants.InferenceFinishReasonRepetition,
					thinkingTokens:   thinkingTokens,
					timeToFirstToken: timeToFirstToken,
				}, nil
			}
		}

		if done {
			break
		}
	}

	finalMsg, err := genStream.Message(true)
	if err != nil {
		return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: %w: %w", constants.ErrInferenceProviderStreamError, err)
	}
	stats := genStream.Stats()

	var finalParts []*operatorv1.InferenceResponsePart
	if len(finalMsg.ReasoningContent) > sentReasoning {
		delta := finalMsg.ReasoningContent[sentReasoning:]
		finalParts = append(finalParts, &operatorv1.InferenceResponsePart{
			Part: &operatorv1.InferenceResponsePart_Thinking{Thinking: delta},
		})
	}
	if finalMsg.Content != nil && len(*finalMsg.Content) > sentContent {
		delta := (*finalMsg.Content)[sentContent:]
		finalParts = append(finalParts, &operatorv1.InferenceResponsePart{
			Part: &operatorv1.InferenceResponsePart_Text{Text: delta},
		})
	}
	if !allowParallelToolCalls && len(finalMsg.ToolCalls) > 1 {
		return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: parallel tool calls: %w", constants.ErrInferenceProviderResponseInvalid)
	}
	for i, tc := range finalMsg.ToolCalls {
		if tc.Function.Name == "" || tc.Function.Arguments == "" {
			return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: tool call %d: %w", i, constants.ErrInferenceProviderResponseInvalid)
		}
		arguments, err := canonicalizeJSON(tc.Function.Arguments, true, nil)
		if err != nil {
			return engineGenerationOutcome{}, fmt.Errorf("engine_backend: generate: tool call %d arguments: %w", i, constants.ErrInferenceProviderResponseInvalid)
		}
		finalParts = append(finalParts, &operatorv1.InferenceResponsePart{
			Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
				CallId:        normalizeToolCallID(tc.ID, providerAttemptID, i),
				Name:          tc.Function.Name,
				ArgumentsJson: arguments,
			}},
		})
	}
	if len(finalParts) > 0 && timeToFirstToken == nil {
		ttft := time.Since(requestStartedAt).Nanoseconds()
		timeToFirstToken = &ttft
	}
	if err := deliver(finalParts); err != nil {
		return engineGenerationOutcome{}, err
	}
	finishStream()

	finishReason := stats.FinishReason
	if finishReason == "" {
		finishReason = "stop"
	}
	return engineGenerationOutcome{
		parts:            parts,
		finalMessage:     finalMsg,
		stats:            stats,
		finishReason:     finishReason,
		thinkingTokens:   thinkingTokens,
		timeToFirstToken: timeToFirstToken,
	}, nil
}

type engineDecodeGuardStats struct {
	tainted          bool
	droppedTools     int
	denyLiteralCount int
}

// applyEngineDecodeGuard replays tool results in messages through ztd's
// deterministic TaintTracker. When untrusted data (external reads or workspace
// files carrying prompt-injection directives) has entered the conversation,
// privileged-exec and external-send tools are removed before template and GBNF
// grammar compilation. Tracked secret literals from sensitive reads are
// returned for in-process logit suppression (never hashed or logged).
func applyEngineDecodeGuard(messages []*operatorv1.InferenceMessage, tools []ollamaTool) ([]ollamaTool, []string, engineDecodeGuardStats) {
	const guardInvID = "engine-decode-guard"
	tracker := governance.NewTaintTracker()
	callsByID := make(map[string]*operatorv1.InferenceToolCall)

	for _, msg := range messages {
		if msg == nil {
			continue
		}
		for _, part := range msg.GetParts() {
			if part == nil {
				continue
			}
			switch v := part.GetPart().(type) {
			case *operatorv1.InferenceMessagePart_Text:
				if msg.GetRole() == operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER ||
					msg.GetRole() == operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM {
					tracker.RecordContextText(guardInvID, v.Text)
				}
			case *operatorv1.InferenceMessagePart_ToolCall:
				if v.ToolCall != nil && v.ToolCall.GetCallId() != "" {
					callsByID[v.ToolCall.GetCallId()] = v.ToolCall
				}
			case *operatorv1.InferenceMessagePart_ToolResult:
				if v.ToolResult == nil {
					continue
				}
				name := v.ToolResult.GetName()
				tier := governance.TrustTierExternalUntrusted
				if callID := v.ToolResult.GetCallId(); callID != "" {
					if tc, ok := callsByID[callID]; ok && tc.GetName() != "" {
						name = tc.GetName()
						tier = governance.ClassifyToolTrust(name, tc.GetArgumentsJson())
					}
				}
				tracker.RecordToolOutput(guardInvID, name, tier, v.ToolResult.GetResultJson(), "")
			}
		}
	}

	insp := tracker.InspectCall(guardInvID, "", "{}")
	denyLiterals := tracker.TrackedSecretLiterals(guardInvID)
	stats := engineDecodeGuardStats{
		tainted:          insp.InvestigationUntrusted,
		denyLiteralCount: len(denyLiterals),
	}
	if !insp.InvestigationUntrusted || len(tools) == 0 {
		return tools, denyLiterals, stats
	}

	filtered := make([]ollamaTool, 0, len(tools))
	for _, tool := range tools {
		risk := governance.ClassifyToolRisk(tool.Function.Name)
		if risk == governance.ToolRiskPrivilegedExec || risk == governance.ToolRiskExternalSend {
			stats.droppedTools++
			continue
		}
		filtered = append(filtered, tool)
	}
	return filtered, denyLiterals, stats
}

func engineGenParamsFor(req models.GenerateRequest, decodeGuard bool) (engineNormalizedRequest, engine.GenParams, engineDecodeGuardStats, error) {
	ollamaMessages, err := inferenceMessagesToOllama(req.Messages)
	if err != nil {
		return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: messages: %w", err)
	}
	tools, err := inferenceToolsToOllama(req.Tools, req.ToolChoice)
	if err != nil {
		return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: tools: %w", err)
	}
	var denyLiterals []string
	var guardStats engineDecodeGuardStats
	if decodeGuard {
		tools, denyLiterals, guardStats = applyEngineDecodeGuard(req.Messages, tools)
	}
	messages := llamaCppMessages(ollamaMessages)
	messagesJSON, err := json.Marshal(messages)
	if err != nil {
		return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: marshal messages: %w", err)
	}

	var toolsJSON json.RawMessage
	var toolChoiceJSON json.RawMessage
	toolChoiceStr := ""
	if len(tools) > 0 {
		toolsJSON, err = json.Marshal(tools)
		if err != nil {
			return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: marshal tools: %w", err)
		}
		toolChoiceStr = "auto"
		toolChoiceJSON = json.RawMessage(`"auto"`)
	}

	var enableThinking *bool
	if req.Thinking != nil {
		switch mode := req.Thinking.GetMode().(type) {
		case *operatorv1.InferenceThinkingControl_Enabled:
			v := mode.Enabled
			enableThinking = &v
		case *operatorv1.InferenceThinkingControl_Level:
			return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: thinking level %q: %w", mode.Level, constants.ErrInferenceCapabilityUnsupported)
		default:
			return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: thinking: %w", constants.ErrInferenceGenerationOptionsInvalid)
		}
	}

	var jsonSchema json.RawMessage
	if req.ResponseFormat != nil {
		if req.ResponseFormat.GetMediaType() != inferenceJSONMediaType {
			return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: response format: %w", constants.ErrInferenceCapabilityUnsupported)
		}
		if err := validateInferenceToolSchema(req.ResponseFormat.GetJsonSchema()); err != nil {
			return engineNormalizedRequest{}, engine.GenParams{}, engineDecodeGuardStats{}, fmt.Errorf("engine_backend: generate: response format: %w", err)
		}
		jsonSchema = json.RawMessage(req.ResponseFormat.GetJsonSchema())
	}

	temp := req.Temperature
	parallelToolCalls := true
	if req.ParallelToolCalls != nil {
		parallelToolCalls = *req.ParallelToolCalls
	}
	var topK *int
	if req.TopK != nil {
		v := int(*req.TopK)
		topK = &v
	}
	var seed *uint32
	if req.Seed != nil {
		v := uint32(*req.Seed)
		seed = &v
	}

	norm := engineNormalizedRequest{
		Model:             req.Model,
		Messages:          messages,
		Tools:             tools,
		ToolChoice:        toolChoiceStr,
		ParallelToolCalls: req.ParallelToolCalls,
		Temperature:       req.Temperature,
		TopP:              req.TopP,
		TopK:              req.TopK,
		Seed:              req.Seed,
		Stop:              req.StopSequences,
		EnableThinking:    enableThinking,
		JSONSchema:        jsonSchema,
	}
	params := engine.GenParams{
		Messages:          messagesJSON,
		Tools:             toolsJSON,
		ToolChoice:        toolChoiceJSON,
		ParallelToolCalls: parallelToolCalls,
		Temperature:       &temp,
		TopP:              req.TopP,
		TopK:              topK,
		Seed:              seed,
		EnableThinking:    enableThinking,
		StopSequences:     req.StopSequences,
		JSONSchema:        jsonSchema,
		DenyLiterals:      denyLiterals,
		JumpForward:       len(denyLiterals) == 0,
		ConvID:            engine.ConversationID(toolsJSON, messagesJSON),
	}
	if len(toolsJSON) > 0 {
		params.RewriteGrammar = func(g string) string {
			g = engine.CanonicalizeGrammar(g)
			if !parallelToolCalls {
				g = engine.SingleToolCall(g)
			}
			return g
		}
	}
	return norm, params, guardStats, nil
}

func (b *EngineBackend) classifyStartError(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return transportError(ctx, engineBackendComponent, "generate", err)
	}
	if errors.Is(err, constants.ErrInferenceContextOverflow) {
		return fmt.Errorf("engine_backend: generate: %w", err)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "exceeds context") {
		return fmt.Errorf("engine_backend: generate: %w", constants.ErrInferenceContextOverflow)
	}
	return fmt.Errorf("engine_backend: generate: %w: %w", constants.ErrInferenceGenerateFailed, err)
}

func engineDurations(stats engine.Stats) (*int64, *int64) {
	var promptNS *int64
	if stats.PrefillMS > 0 && !math.IsNaN(stats.PrefillMS) && !math.IsInf(stats.PrefillMS, 0) {
		v := int64(math.Round(stats.PrefillMS * float64(time.Millisecond)))
		promptNS = &v
	}
	genMS := stats.SampleMS + stats.DecodeMS + stats.ParseMS
	var genNS *int64
	if genMS > 0 && !math.IsNaN(genMS) && !math.IsInf(genMS, 0) {
		v := int64(math.Round(genMS * float64(time.Millisecond)))
		genNS = &v
	}
	return promptNS, genNS
}

// acquireModel returns a resident handle for modelID, loading it in-process
// when not resident and evicting least-recently-used models when ModelsMax
// would be exceeded. The returned release callback must be called once the
// caller is done using the model.
func (b *EngineBackend) acquireModel(ctx context.Context, modelID string, ctxSize int) (*engineResident, loadedModel, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, loadedModel{}, nil, transportError(ctx, engineBackendComponent, "load model", err)
	}
	select {
	case b.loadSlot <- struct{}{}:
	case <-ctx.Done():
		return nil, loadedModel{}, nil, transportError(ctx, engineBackendComponent, "load model", ctx.Err())
	}
	defer func() { <-b.loadSlot }()

	modelSpec, digest, err := b.digester.modelDigest(ctx, modelID)
	if err != nil {
		return nil, loadedModel{}, nil, err
	}
	if len(modelSpec.Shards) == 0 {
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model %q: %w", modelID, constants.ErrInferenceModelNotFound)
	}

	var toClose []*engineResident
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model: %w", constants.ErrInferenceBackendUnavailable)
	}
	if existing, ok := b.resident[modelID]; ok {
		if existing.digest == digest && engineResidentSatisfiesCtx(existing, ctxSize) {
			b.touchLRULocked(modelID)
			existing.active.Add(1)
			ctxWin := existing.ctxWindow
			b.mu.Unlock()
			zero := int64(0)
			loaded, err := newLoadedModel(engineBackendComponent, modelID, int64(ctxWin), &zero)
			if err != nil {
				existing.active.Done()
				return nil, loadedModel{}, nil, err
			}
			return existing, loaded, existing.active.Done, nil
		}
		// Weight file changed on disk or caller requires a larger context window:
		// evict stale resident copy before reloading.
		delete(b.resident, modelID)
		b.removeLRULocked(modelID)
		toClose = append(toClose, existing)
	}
	for len(b.resident) >= b.modelsMax && len(b.lru) > 0 {
		victimID := b.lru[0]
		b.lru = b.lru[1:]
		if victim, ok := b.resident[victimID]; ok {
			delete(b.resident, victimID)
			toClose = append(toClose, victim)
		}
	}
	b.mu.Unlock()

	// Drain and release evicted models BEFORE loading the new model so peak
	// device memory stays bounded by modelsMax.
	for _, victim := range toClose {
		victim.active.Wait()
		b.flushResident(victim)
		victim.model.Close()
	}

	startedAt := time.Now()
	gpuLayers, err := parseEngineGPULayers(b.tuning.GPULayers)
	if err != nil {
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model: %w", err)
	}
	if gpuLayers != 0 {
		if err := b.ensureVRAMHeadroom(modelID, modelSpec.Shards, ctxSize); err != nil {
			return nil, loadedModel{}, nil, err
		}
	}
	flashAttn, err := parseEngineFlashAttn(b.tuning.FlashAttn)
	if err != nil {
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model: %w", err)
	}
	kvCacheType := b.tuning.KVCacheType
	if kvCacheType == "" && flashAttn != 0 {
		kvCacheType = engineDefaultKVCacheType
	}
	loadedEngine, err := b.loader(ctx, engineLoadParams{
		Path:       modelSpec.Shards[0],
		Name:       modelID,
		Device:     b.tuning.Device,
		NCtx:       ctxSize,
		GPULayers:  gpuLayers,
		Slots:      engineDefaultKVSlots,
		SWAFull:    true,
		FlashAttn:  flashAttn,
		CacheTypeK: kvCacheType,
		CacheTypeV: kvCacheType,
	})
	if err != nil {
		if errors.Is(err, constants.ErrInferenceEngineNotBuilt) {
			return nil, loadedModel{}, nil, err
		}
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model %q: %w: %w", modelID, constants.ErrInferenceModelLoadFailed, err)
	}
	loadDurationNS := time.Since(startedAt).Nanoseconds()

	ctxWindow := loadedEngine.ContextWindow()
	loaded, err := newLoadedModel(engineBackendComponent, modelID, int64(ctxWindow), &loadDurationNS)
	if err != nil {
		loadedEngine.Close()
		return nil, loadedModel{}, nil, err
	}

	res := &engineResident{
		id:           modelID,
		digest:       digest,
		requestedCtx: ctxSize,
		ctxWindow:    ctxWindow,
		model:        loadedEngine,
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		loadedEngine.Close()
		return nil, loadedModel{}, nil, fmt.Errorf("engine_backend: load model: %w", constants.ErrInferenceBackendUnavailable)
	}
	res.active.Add(1)
	b.resident[modelID] = res
	b.lru = append(b.lru, modelID)
	b.mu.Unlock()

	b.logger.Info("In-process engine loaded model",
		"context_window", ctxWindow,
		"elapsed", time.Duration(loadDurationNS).Round(time.Millisecond).String())
	return res, loaded, res.active.Done, nil
}

func (b *EngineBackend) touchLRULocked(modelID string) {
	b.removeLRULocked(modelID)
	b.lru = append(b.lru, modelID)
}

func (b *EngineBackend) removeLRULocked(modelID string) {
	for i, id := range b.lru {
		if id == modelID {
			b.lru = append(b.lru[:i], b.lru[i+1:]...)
			return
		}
	}
}

const (
	engineVRAMDefaultCtxSize   = 8192
	engineDecisionMaxCtxSize   = 8192
	engineVRAMMinOverheadBytes = 512 << 20 // 512 MiB compute graph / allocator overhead floor
	engineVRAMSafetyMargin     = 512 << 20 // 512 MiB driver / fragmentation headroom floor
	engineVRAMKVBytesPerToken  = 192 << 10 // conservative fallback SWA-full KV allowance when GGUF geometry is unavailable
)

// engineDecisionCtxSize bounds the KV context allocated for System One decision
// models. Decision prompts are short (state capped at 4 KiB), so capping at 8K
// prevents large generative --inference-llamacpp-ctx-size values (e.g. 32K-64K)
// from wasting gigabytes of VRAM on a co-resident decision controller.
func engineDecisionCtxSize(configured int) int {
	if configured <= 0 || configured > engineDecisionMaxCtxSize {
		return engineDecisionMaxCtxSize
	}
	return configured
}

// engineResidentSatisfiesCtx reports whether an already-resident model's context
// window satisfies requestedCtx without reloading (0 means the model's full
// default context window).
func engineResidentSatisfiesCtx(existing *engineResident, requestedCtx int) bool {
	if requestedCtx <= 0 {
		return existing.requestedCtx <= 0
	}
	if existing.requestedCtx >= requestedCtx {
		return true
	}
	return existing.requestedCtx <= 0 && (existing.ctxWindow == 0 || existing.ctxWindow >= requestedCtx)
}

// estimateModelVRAMBytes returns a conservative GPU VRAM budget (in bytes) for
// loading a GGUF model whose on-disk weight shards total weightsBytes with the
// configured context size and per-token KV footprint (0 falls back to
// engineVRAMKVBytesPerToken).
func estimateModelVRAMBytes(weightsBytes uint64, ctxSize int, kvBytesPerToken uint64) uint64 {
	if weightsBytes == 0 {
		return 0
	}
	if ctxSize <= 0 {
		ctxSize = engineVRAMDefaultCtxSize
	}
	if kvBytesPerToken == 0 {
		kvBytesPerToken = engineVRAMKVBytesPerToken
	}
	overhead := weightsBytes / 5
	if overhead < engineVRAMMinOverheadBytes {
		overhead = engineVRAMMinOverheadBytes
	}
	kvEstimate := uint64(ctxSize) * kvBytesPerToken
	return weightsBytes + overhead + kvEstimate + engineVRAMSafetyMargin
}

func estimateModelVRAMBytesForShards(shards []string, ctxSize int) uint64 {
	weightsBytes := modelShardsTotalBytes(shards)
	if weightsBytes == 0 {
		return 0
	}
	var kvBytesPerToken uint64
	if meta, err := llamacpp.ReadMetadata(shards); err == nil && meta.KVBytesPerToken > 0 {
		kvBytesPerToken = meta.KVBytesPerToken
	}
	return estimateModelVRAMBytes(weightsBytes, ctxSize, kvBytesPerToken)
}

func modelShardsTotalBytes(shards []string) uint64 {
	var total uint64
	for _, shard := range shards {
		info, err := os.Stat(shard)
		if err != nil || info.Size() <= 0 {
			continue
		}
		total += uint64(info.Size())
	}
	return total
}

// ensureVRAMHeadroom checks live GPU free memory before calling into native
// llama.cpp. When free VRAM is below the conservative budget for modelID, it
// proactively drains and evicts least-recently-used resident models (even when
// modelsMax > 1) and re-checks. If free VRAM is still insufficient after all
// resident models have been evicted, it fails closed with a typed Go error
// instead of risking a native CUDA/GGML abort.
func (b *EngineBackend) ensureVRAMHeadroom(modelID string, shards []string, ctxSize int) error {
	if b.deviceMemory == nil {
		return nil
	}
	requiredBytes := estimateModelVRAMBytesForShards(shards, ctxSize)
	if requiredBytes == 0 {
		return nil
	}
	freeBytes, totalBytes, ok := b.deviceMemory(b.tuning.Device)
	if !ok || totalBytes == 0 {
		return nil
	}

	for freeBytes < requiredBytes {
		var victim *engineResident
		b.mu.Lock()
		if len(b.lru) > 0 {
			victimID := b.lru[0]
			b.lru = b.lru[1:]
			if existing, exists := b.resident[victimID]; exists {
				delete(b.resident, victimID)
				victim = existing
			}
		}
		b.mu.Unlock()
		if victim == nil {
			break
		}
		b.logger.Warn("Evicting resident model to reclaim GPU VRAM headroom before load",
			"evicted_model", victim.id,
			"next_model", modelID,
			"required_mib", requiredBytes>>20,
			"free_mib", freeBytes>>20,
			"total_mib", totalBytes>>20)
		victim.active.Wait()
		b.flushResident(victim)
		victim.model.Close()

		freeBytes, totalBytes, ok = b.deviceMemory(b.tuning.Device)
		if !ok || totalBytes == 0 {
			return nil
		}
	}

	if freeBytes < requiredBytes {
		return fmt.Errorf("engine_backend: load model %q: insufficient GPU VRAM (need ~%d MiB, %d MiB free of %d MiB total): %w",
			modelID, requiredBytes>>20, freeBytes>>20, totalBytes>>20, constants.ErrInferenceModelLoadFailed)
	}
	return nil
}

func parseEngineGPULayers(value string) (int, error) {
	switch value {
	case "", constants.LlamaCppGPULayersAuto, constants.LlamaCppGPULayersAll:
		return -1, nil
	default:
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("--inference-llamacpp-gpu-layers %q: %w", value, constants.ErrInferenceLlamaCppTuningInvalid)
		}
		return n, nil
	}
}

func parseEngineFlashAttn(value string) (int, error) {
	switch value {
	case "", "auto":
		return -1, nil
	case "off":
		return 0, nil
	case "on":
		return 1, nil
	default:
		return -1, fmt.Errorf("--inference-llamacpp-flash-attn %q: %w", value, constants.ErrInferenceLlamaCppTuningInvalid)
	}
}

func (b *EngineBackend) verifyModelDigest(ctx context.Context, model, expected string) error {
	_, digest, err := b.digester.modelDigest(ctx, model)
	if err != nil {
		return err
	}
	if digest != expected {
		return fmt.Errorf("engine_backend: model %q: %w", model, constants.ErrInferenceModelDigestMismatch)
	}
	return nil
}

func (b *EngineBackend) unloadAfterRequest(ctx context.Context, modelID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ProviderStatusTimeout)
	defer cancel()
	if err := b.unloadResident(ctx, modelID); err != nil {
		b.logger.Warn("In-process engine keep-alive 0 unload failed", logging.ErrorKind(err))
	}
}

func (b *EngineBackend) unloadResident(ctx context.Context, modelID string) error {
	select {
	case b.loadSlot <- struct{}{}:
	case <-ctx.Done():
		return transportError(ctx, engineBackendComponent, "release model", ctx.Err())
	}
	defer func() { <-b.loadSlot }()

	b.mu.Lock()
	res, ok := b.resident[modelID]
	if ok {
		delete(b.resident, modelID)
		b.removeLRULocked(modelID)
	}
	b.mu.Unlock()
	if ok {
		res.active.Wait()
		b.flushResident(res)
		res.model.Close()
	}
	return nil
}

func (b *EngineBackend) promptCacheScope(res *engineResident) engine.PrefixCache {
	if b.promptCache == nil || res == nil {
		return nil
	}
	kvConfig := ""
	if kvc, ok := res.model.(engine.KVConfigurer); ok {
		kvConfig = kvc.KVConfig()
	}
	return b.promptCache.Scope(res.digest, kvConfig, engineBackendPromptCacheScope)
}

func (b *EngineBackend) flushResident(res *engineResident) {
	scope := b.promptCacheScope(res)
	if scope == nil {
		return
	}
	if flusher, ok := res.model.(engine.Flusher); ok {
		flusher.Flush(scope)
	}
}

// Decide evaluates a local System One decision request directly in-process via
// the loaded ZTD Engine GGUF model, verifying the frozen model digest before
// and after inference and failing closed for non-decision models or hosted opt-ins.
func (b *EngineBackend) Decide(ctx context.Context, req models.DecisionRequest) (*models.DecisionResponse, error) {
	if req.AllowHosted || req.Input.GetAllowHosted() {
		return nil, constants.ErrInferenceHostedNotAllowed
	}
	unload, err := llamaCppUnloadAfterRequest(req.KeepAlive)
	if err != nil {
		return nil, err
	}
	req.KeepAlive = "" // residency is controlled by EngineBackend, matching LlamaCppBackend
	body, err := decisionBody(req)
	if err != nil {
		return nil, err
	}
	if req.ModelDigest != "" {
		if err := b.verifyModelDigest(ctx, req.Model, req.ModelDigest); err != nil {
			return nil, err
		}
	}

	resident, _, releaseLease, err := b.acquireModel(ctx, req.Model, engineDecisionCtxSize(b.tuning.CtxSize))
	if err != nil {
		return nil, err
	}
	defer func() {
		releaseLease()
		if unload {
			b.unloadAfterRequest(ctx, req.Model)
		}
	}()

	decider, ok := resident.model.(engine.Decider)
	if !ok {
		return nil, constants.ErrInferenceDecisionUnsupported
	}
	raw, err := decider.Decide(ctx, req.Model, body)
	if err != nil {
		return nil, err
	}
	if req.ModelDigest != "" {
		if err := b.verifyModelDigest(ctx, req.Model, req.ModelDigest); err != nil {
			return nil, err
		}
	}
	return decodeSystemOneResponse(ctx, raw, body, req, maxEngineDecisionResponseBytes)
}

// Status lists every GGUF model currently resolved beneath the model root.
func (b *EngineBackend) Status(ctx context.Context) (*models.BackendStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, transportError(ctx, engineBackendComponent, "status", err)
	}
	resolved, err := llamacpp.ListModels(b.modelRoot)
	if err != nil {
		return nil, fmt.Errorf("engine_backend: status: %w: %w", constants.ErrInferenceBackendUnavailable, err)
	}
	names := make([]string, 0, len(resolved))
	for _, m := range resolved {
		names = append(names, m.ID)
	}
	return &models.BackendStatus{Available: true, Models: names}, nil
}

// ListProviderModelInventory resolves, hashes, and describes every GGUF model
// beneath the model root under constants.InferenceProviderZTDEngine.
func (b *EngineBackend) ListProviderModelInventory(ctx context.Context) ([]ProviderModelInventoryEntry, error) {
	startedAt := time.Now()
	resolved, err := llamacpp.ListModels(b.modelRoot)
	if err != nil {
		return nil, fmt.Errorf("engine_backend: list provider model inventory: %w: %w", constants.ErrInferenceBackendUnavailable, err)
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("engine_backend: list provider model inventory: %w", constants.ErrInferenceModelNotFound)
	}

	workers := min(len(resolved), modelFileDigestConcurrency)
	results := make([]*ProviderModelInventoryEntry, len(resolved))
	var next atomic.Int64

	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var errOnce sync.Once
	var firstErr error
	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(resolved) {
					return
				}
				id := resolved[idx].ID
				model, digest, err := b.digester.modelDigest(workCtx, id)
				if err != nil {
					recordErr(fmt.Errorf("engine_backend: list provider model inventory: model %q: %w", id, err))
					return
				}
				entry, err := describeLlamaCppModel(model, digest)
				if err != nil {
					recordErr(fmt.Errorf("engine_backend: list provider model inventory: model %q: %w", id, err))
					return
				}
				entry.ProviderClass = constants.InferenceProviderZTDEngine
				results[idx] = &entry
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	entries := make([]ProviderModelInventoryEntry, 0, len(results))
	for _, entry := range results {
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	b.logger.Info("Provider model inventory listed",
		"provider", constants.InferenceProviderZTDEngine,
		"engine", "ztd-engine",
		"models", len(entries),
		"elapsed", time.Since(startedAt).Round(time.Millisecond).String())
	if len(entries) == 0 {
		return nil, fmt.Errorf("engine_backend: list provider model inventory: %w", constants.ErrInferenceModelNotFound)
	}
	return entries, nil
}

// ReadResidency reports the models currently loaded in-process.
func (b *EngineBackend) ReadResidency(ctx context.Context) (ProviderResidency, error) {
	if err := ctx.Err(); err != nil {
		return ProviderResidency{}, transportError(ctx, engineBackendComponent, "read residency", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	residency := ProviderResidency{Models: make([]ProviderResidencyModel, 0, len(b.lru))}
	for _, id := range b.lru {
		if _, ok := b.resident[id]; ok {
			residency.Models = append(residency.Models, ProviderResidencyModel{Name: id})
		}
	}
	return residency, nil
}

// ReleaseModels unloads every requested model that is currently resident
// in-process after validating that every requested tag resolves under
// modelRoot.
func (b *EngineBackend) ReleaseModels(ctx context.Context, release []string) error {
	if len(release) == 0 {
		return fmt.Errorf("engine_backend: release models: %w: at least one model is required", constants.ErrInferenceModelTagInvalid)
	}
	for _, model := range release {
		if err := operatorcapability.ValidateServedModelTag(model); err != nil {
			return fmt.Errorf("engine_backend: release models: %w", err)
		}
	}
	status, err := b.Status(ctx)
	if err != nil {
		return err
	}
	for _, model := range release {
		if !slices.Contains(status.Models, model) {
			return fmt.Errorf("engine_backend: release model: %w: model %q", constants.ErrInferenceModelNotFound, model)
		}
	}
	for _, model := range release {
		if err := b.unloadResident(ctx, model); err != nil {
			return err
		}
	}
	return nil
}

// PullModel fails closed: GGUF models are staged via LLAMACPP_MODEL_STAGE.
func (b *EngineBackend) PullModel(context.Context, string) error {
	return fmt.Errorf("engine_backend: pull model: %w", constants.ErrInferenceProviderOllamaRequired)
}

// CopyModel fails closed: the native engine has no provider alias.
func (b *EngineBackend) CopyModel(context.Context, string, string) error {
	return fmt.Errorf("engine_backend: copy model: %w", constants.ErrInferenceProviderOllamaRequired)
}

// Close waits for in-flight generations and frees every resident model.
func (b *EngineBackend) Close() error {
	b.loadSlot <- struct{}{}
	defer func() { <-b.loadSlot }()

	b.mu.Lock()
	b.closed = true
	toClose := make([]*engineResident, 0, len(b.resident))
	for _, id := range b.lru {
		if res, ok := b.resident[id]; ok {
			toClose = append(toClose, res)
		}
	}
	b.resident = make(map[string]*engineResident)
	b.lru = nil
	b.mu.Unlock()

	for _, res := range toClose {
		res.active.Wait()
		b.flushResident(res)
		res.model.Close()
	}
	if b.promptCache != nil {
		b.promptCache.Wait()
	}
	return nil
}
