// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	basetenComponent    = "baseten_backend"
	nebiusComponent     = "nebius_backend"
	openrouterComponent = "openrouter_backend"
	mistralComponent    = "mistral_backend"
	xaiComponent        = "xai_backend"
	hostedChatAPIVer    = "v1"
	hostedChatMaxIDLen  = 128
	hostedChatMaxSchema = "response"
)

// HostedChatBackend is the hosted client for OpenAI-compatible Chat
// Completions providers (Baseten Model API, Nebius Token Factory, OpenRouter,
// Mistral, and xAI Grok). It streams chat completions over server-sent events
// with usage reporting enabled, sends the API key only in the Authorization
// Bearer header, and re-reads the models catalog before every generation so the
// frozen hosted model identity digest fails closed if the provider changes or
// reroutes the model behind the name.
type HostedChatBackend struct {
	providerHTTP
	providerClass string
	apiPath       []string
	origin        string
	logger        *slog.Logger
}

var _ HostedBackend = (*HostedChatBackend)(nil)

// NewBasetenBackend builds a Baseten Model API client only against the
// baseten class's fixed API origin.
func NewBasetenBackend(origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	return newHostedChatBackend(constants.InferenceProviderBaseten, basetenComponent, []string{hostedChatAPIVer}, origin, key, logger)
}

// NewNebiusBackend builds a Nebius Token Factory client only against the
// nebius class's fixed API origin.
func NewNebiusBackend(origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	return newHostedChatBackend(constants.InferenceProviderNebius, nebiusComponent, []string{hostedChatAPIVer}, origin, key, logger)
}

// NewOpenRouterBackend builds an OpenRouter client only against the
// openrouter class's fixed API origin (/api/v1).
func NewOpenRouterBackend(origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	return newHostedChatBackend(constants.InferenceProviderOpenRouter, openrouterComponent, []string{"api", hostedChatAPIVer}, origin, key, logger)
}

// NewMistralBackend builds a Mistral API client only against the
// mistral class's fixed API origin.
func NewMistralBackend(origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	return newHostedChatBackend(constants.InferenceProviderMistral, mistralComponent, []string{hostedChatAPIVer}, origin, key, logger)
}

// NewXAIBackend builds an xAI Grok API client only against the
// xai class's fixed API origin.
func NewXAIBackend(origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	return newHostedChatBackend(constants.InferenceProviderXAI, xaiComponent, []string{hostedChatAPIVer}, origin, key, logger)
}

func newHostedChatBackend(providerClass, component string, apiPath []string, origin, key string, logger *slog.Logger) (*HostedChatBackend, error) {
	if logger == nil {
		return nil, fmt.Errorf("%s: %w", component, constants.ErrMissingRequiredField)
	}
	expected, ok := constants.HostedInferenceProviderOrigin(providerClass)
	if !ok || origin != expected {
		return nil, fmt.Errorf("%s: hosted origin: %w", component, constants.ErrInferenceEndpointInvalid)
	}
	if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return nil, fmt.Errorf("%s: %w", component, constants.ErrInferenceHostedProviderKeyMissing)
	}
	headers := http.Header{}
	headers.Set(constants.HeaderAuthorization, constants.BearerScheme+strings.TrimSpace(key))
	provider, err := newHostedProviderHTTP(component, origin, headers)
	if err != nil {
		return nil, err
	}
	return &HostedChatBackend{
		providerHTTP:  provider,
		providerClass: providerClass,
		apiPath:       slices.Clone(apiPath),
		origin:        provider.base.String(),
		logger:        logger,
	}, nil
}

func (b *HostedChatBackend) endpointParts(tail ...string) []string {
	parts := make([]string, 0, len(b.apiPath)+len(tail))
	parts = append(parts, b.apiPath...)
	parts = append(parts, tail...)
	return parts
}

// ProviderClass implements HostedBackend.
func (b *HostedChatBackend) ProviderClass() string { return b.providerClass }

// validateHostedChatModelID admits a bounded model ID, either bare or
// single-level org/model (e.g. deepseek-ai/DeepSeek-V4.1-Flash, or OpenRouter
// suffixed IDs such as org/model:free), rejecting empty segments, path
// traversal, percent escapes, and control characters.
func validateHostedChatModelID(providerClass, model string) error {
	if model == "" || len(model) > hostedChatMaxIDLen {
		return constants.ErrInferenceModelRefInvalid
	}
	parts := strings.Split(model, "/")
	if len(parts) > 2 {
		return constants.ErrInferenceModelRefInvalid
	}
	allowColon := providerClass == constants.InferenceProviderOpenRouter
	for _, segment := range parts {
		if segment == "" || segment == "." || segment == ".." {
			return constants.ErrInferenceModelRefInvalid
		}
		if allowColon {
			for i, ch := range segment {
				alphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
				if alphaNum || (i > 0 && strings.ContainsRune("._-:", ch)) {
					continue
				}
				return constants.ErrInferenceModelRefInvalid
			}
			continue
		}
		if err := validateHostedModelID(segment); err != nil {
			return err
		}
	}
	return nil
}

type hostedChatModelCapabilities struct {
	FunctionCalling bool `json:"function_calling"`
}

type hostedChatModel struct {
	ID                  string                       `json:"id"`
	Object              string                       `json:"object"`
	Created             int64                        `json:"created"`
	OwnedBy             string                       `json:"owned_by"`
	CanonicalSlug       string                       `json:"canonical_slug"`
	ContextLength       uint32                       `json:"context_length"`
	MaxContextLength    uint32                       `json:"max_context_length"`
	Quantization        string                       `json:"quantization"`
	SupportedFeatures   []string                     `json:"supported_features"`
	SupportedParameters []string                     `json:"supported_parameters"`
	Capabilities        *hostedChatModelCapabilities `json:"capabilities"`
}

func (m hostedChatModel) effectiveContextLength() uint32 {
	if m.ContextLength > 0 {
		return m.ContextLength
	}
	return m.MaxContextLength
}

func (m hostedChatModel) supportsTools() bool {
	return slices.Contains(m.SupportedFeatures, "tools") ||
		slices.Contains(m.SupportedParameters, "tools") ||
		(m.Capabilities != nil && m.Capabilities.FunctionCalling)
}

func (b *HostedChatBackend) validateModel(m hostedChatModel) error {
	if m.ID == "" {
		return constants.ErrInferenceProviderResponseInvalid
	}
	if b.providerClass == constants.InferenceProviderOpenRouter {
		if (m.Object != "" && m.Object != "model") || m.Created < 0 {
			return constants.ErrInferenceProviderResponseInvalid
		}
		return nil
	}
	if m.Object != "model" || m.Created <= 0 {
		return constants.ErrInferenceProviderResponseInvalid
	}
	return nil
}

// modelVersion returns the stable provider-advertised version string bound into
// the hosted model identity digest. Baseten publishes a static model creation
// timestamp per catalog entry; Nebius Token Factory, Mistral, and xAI Grok
// use the versioned model ID as the stable version token; OpenRouter publishes
// a dated canonical_slug when available.
func (b *HostedChatBackend) modelVersion(m hostedChatModel) string {
	switch b.providerClass {
	case constants.InferenceProviderNebius, constants.InferenceProviderMistral, constants.InferenceProviderXAI:
		return m.ID
	case constants.InferenceProviderOpenRouter:
		if m.CanonicalSlug != "" {
			return m.CanonicalSlug
		}
		if m.Created > 0 {
			return strconv.FormatInt(m.Created, 10)
		}
		return m.ID
	default:
		return strconv.FormatInt(m.Created, 10)
	}
}

type hostedChatModelList struct {
	Object string            `json:"object"`
	Data   []hostedChatModel `json:"data"`
}

type hostedChatReasoningConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

type hostedChatRequest struct {
	Model             string                     `json:"model"`
	Messages          []llamaCppChatMessage      `json:"messages"`
	Tools             []ollamaTool               `json:"tools,omitempty"`
	ToolChoice        string                     `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool                      `json:"parallel_tool_calls,omitempty"`
	Stream            bool                       `json:"stream"`
	StreamOptions     llamaCppStreamOptions      `json:"stream_options"`
	Temperature       *float32                   `json:"temperature,omitempty"`
	MaxTokens         int32                      `json:"max_tokens,omitempty"`
	TopP              *float32                   `json:"top_p,omitempty"`
	Seed              *int32                     `json:"seed,omitempty"`
	RandomSeed        *int32                     `json:"random_seed,omitempty"`
	Stop              []string                   `json:"stop,omitempty"`
	ResponseFormat    *hostedChatResponseFormat  `json:"response_format,omitempty"`
	ReasoningEffort   string                     `json:"reasoning_effort,omitempty"`
	Reasoning         *hostedChatReasoningConfig `json:"reasoning,omitempty"`
}

type hostedChatResponseFormat struct {
	Type       string               `json:"type"`
	JSONSchema hostedChatJSONSchema `json:"json_schema"`
}

type hostedChatJSONSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict"`
}

type hostedChatChunk struct {
	ID      string                  `json:"id"`
	Model   string                  `json:"model"`
	Choices []hostedChatChunkChoice `json:"choices"`
	Usage   *hostedChatUsage        `json:"usage"`
	Error   *openaiAPIError         `json:"error"`
}

type hostedChatChunkChoice struct {
	Index        int                  `json:"index"`
	Delta        hostedChatChunkDelta `json:"delta"`
	FinishReason *string              `json:"finish_reason"`
}

type hostedChatContentSegment struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type hostedChatContentPart struct {
	Type     string                     `json:"type"`
	Text     string                     `json:"text"`
	Thinking []hostedChatContentSegment `json:"thinking"`
}

// hostedChatDeltaContent decodes delta.content as either a plain JSON string
// (standard OpenAI chat completions) or an array of structured content blocks
// (Mistral reasoning models emitting {"type":"thinking","thinking":[...]} and
// {"type":"text","text":"..."}).
type hostedChatDeltaContent struct {
	text     string
	thinking string
}

func (c *hostedChatDeltaContent) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	switch trimmed[0] {
	case '"':
		return json.Unmarshal(trimmed, &c.text)
	case '[':
		var parts []hostedChatContentPart
		if err := json.Unmarshal(trimmed, &parts); err != nil {
			return err
		}
		var textBuf, thinkBuf strings.Builder
		for _, part := range parts {
			switch part.Type {
			case "thinking":
				if part.Text != "" {
					thinkBuf.WriteString(part.Text)
				}
				for _, seg := range part.Thinking {
					thinkBuf.WriteString(seg.Text)
				}
			case "text", "":
				textBuf.WriteString(part.Text)
			}
		}
		c.text = textBuf.String()
		c.thinking = thinkBuf.String()
		return nil
	default:
		return constants.ErrInferenceProviderResponseInvalid
	}
}

type hostedChatChunkDelta struct {
	Content          hostedChatDeltaContent `json:"content"`
	ReasoningContent string                 `json:"reasoning_content"`
	Reasoning        string                 `json:"reasoning"`
	ToolCalls        []llamaCppToolCall     `json:"tool_calls"`
}

type hostedChatUsage struct {
	PromptTokens        *int64 `json:"prompt_tokens"`
	CompletionTokens    *int64 `json:"completion_tokens"`
	TotalTokens         *int64 `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type hostedChatStreamResult struct {
	servedModel, responseID, finishReason string
	usage                                 *hostedChatUsage
}

func (b *HostedChatBackend) listModels(ctx context.Context, op string) ([]hostedChatModel, error) {
	var list hostedChatModelList
	if err := b.getJSON(ctx, op, &list, b.endpointParts("models")...); err != nil {
		return nil, err
	}
	if (list.Object != "" && list.Object != "list") || len(list.Data) == 0 {
		return nil, fmt.Errorf("%s: %s: %w", b.component, op, constants.ErrInferenceProviderResponseInvalid)
	}
	seen := make(map[string]struct{}, len(list.Data))
	for _, model := range list.Data {
		if err := b.validateModel(model); err != nil {
			return nil, fmt.Errorf("%s: %s: model metadata: %w", b.component, op, err)
		}
		if _, duplicate := seen[model.ID]; duplicate {
			return nil, fmt.Errorf("%s: %s: duplicate model: %w", b.component, op, constants.ErrInferenceProviderResponseInvalid)
		}
		seen[model.ID] = struct{}{}
	}
	return list.Data, nil
}

func (b *HostedChatBackend) readModel(ctx context.Context, model string) (hostedChatModel, error) {
	listed, err := b.listModels(ctx, "read model")
	if err != nil {
		return hostedChatModel{}, err
	}
	for _, entry := range listed {
		if entry.ID == model {
			return entry, nil
		}
	}
	return hostedChatModel{}, fmt.Errorf("%s: read model %q: %w", b.component, model, constants.ErrInferenceModelNotFound)
}

func (b *HostedChatBackend) identityDigest(metadata hostedChatModel) (string, error) {
	return models.ComputeHostedModelIdentityDigest(b.providerClass, b.origin, metadata.ID, b.modelVersion(metadata))
}

// Status reports the models visible to this API key.
func (b *HostedChatBackend) Status(ctx context.Context) (*models.BackendStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, ProviderStatusTimeout)
	defer cancel()
	listed, err := b.listModels(ctx, "status")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(listed))
	for _, model := range listed {
		if validateHostedChatModelID(b.providerClass, model.ID) == nil {
			names = append(names, model.ID)
		}
	}
	return &models.BackendStatus{Available: true, Models: names}, nil
}

// ListProviderModelInventory reports every model the API key can see whose ID
// passes hosted model ID validation. Each entry's digest is its hosted model
// identity digest.
func (b *HostedChatBackend) ListProviderModelInventory(ctx context.Context) ([]ProviderModelInventoryEntry, error) {
	listed, err := b.listModels(ctx, "list inventory")
	if err != nil {
		return nil, err
	}
	entries := make([]ProviderModelInventoryEntry, 0, len(listed))
	for _, model := range listed {
		if validateHostedChatModelID(b.providerClass, model.ID) != nil {
			continue
		}
		digest, err := b.identityDigest(model)
		if err != nil {
			return nil, fmt.Errorf("%s: list inventory: %w", b.component, err)
		}
		baseName := model.ID
		if _, after, ok := strings.Cut(model.ID, "/"); ok && after != "" {
			baseName = after
		}
		family, _, _ := strings.Cut(strings.ToLower(baseName), "-")
		capabilities := []string{"completion"}
		if model.supportsTools() || (b.providerClass == constants.InferenceProviderXAI && xaiModelSupportsTools(model.ID)) {
			capabilities = append(capabilities, "tools")
		}
		entries = append(entries, ProviderModelInventoryEntry{
			ProviderClass:          b.providerClass,
			ServedModelTag:         model.ID,
			ModelDigest:            digest,
			ModelFamily:            family,
			Quantization:           strings.TrimSpace(model.Quantization),
			Format:                 constants.HostedModelFormat,
			ContextLimit:           model.effectiveContextLength(),
			AdvertisedCapabilities: capabilities,
		})
	}
	return entries, nil
}

func (b *HostedChatBackend) buildChatRequest(req models.GenerateRequest) (hostedChatRequest, error) {
	if req.TopK != nil || req.ContextLimit != nil {
		return hostedChatRequest{}, fmt.Errorf("%s: unsupported parameter or context override: %w", b.component, constants.ErrInferenceCapabilityUnsupported)
	}
	if req.MaxTokens < 0 {
		return hostedChatRequest{}, fmt.Errorf("%s: max_tokens: %w", b.component, constants.ErrInferenceGenerationOptionsInvalid)
	}
	reasoningEffort, reasoning, err := b.thinkingControl(req.Model, req.Thinking)
	if err != nil {
		return hostedChatRequest{}, err
	}
	ollamaMessages, err := inferenceMessagesToOllama(req.Messages)
	if err != nil {
		return hostedChatRequest{}, fmt.Errorf("%s: messages: %w", b.component, err)
	}
	tools, err := inferenceToolsToOllama(req.Tools, req.ToolChoice)
	if err != nil {
		return hostedChatRequest{}, fmt.Errorf("%s: tools: %w", b.component, err)
	}
	isMistral5 := b.providerClass == constants.InferenceProviderMistral && isMistral5Model(req.Model)
	body := hostedChatRequest{
		Model:           req.Model,
		Messages:        llamaCppMessages(ollamaMessages),
		Tools:           tools,
		Stream:          true,
		StreamOptions:   llamaCppStreamOptions{IncludeUsage: true},
		MaxTokens:       req.MaxTokens,
		Stop:            req.StopSequences,
		ReasoningEffort: reasoningEffort,
		Reasoning:       reasoning,
	}
	if !isMistral5 {
		temp := req.Temperature
		body.Temperature = &temp
		body.TopP = req.TopP
	}
	if b.providerClass == constants.InferenceProviderMistral {
		body.RandomSeed = req.Seed
	} else {
		body.Seed = req.Seed
	}
	if len(tools) > 0 {
		body.ToolChoice = "auto"
		if req.ParallelToolCalls != nil {
			body.ParallelToolCalls = req.ParallelToolCalls
		}
	}
	if req.ResponseFormat != nil {
		if req.ResponseFormat.GetMediaType() != inferenceJSONMediaType {
			return hostedChatRequest{}, fmt.Errorf("%s: response format: %w", b.component, constants.ErrInferenceCapabilityUnsupported)
		}
		if err := validateInferenceToolSchema(req.ResponseFormat.GetJsonSchema()); err != nil {
			return hostedChatRequest{}, fmt.Errorf("%s: response format: %w", b.component, err)
		}
		body.ResponseFormat = &hostedChatResponseFormat{
			Type: "json_schema",
			JSONSchema: hostedChatJSONSchema{
				Name:   hostedChatMaxSchema,
				Schema: json.RawMessage(req.ResponseFormat.GetJsonSchema()),
				Strict: true,
			},
		}
	}
	return body, nil
}

func (b *HostedChatBackend) thinkingControl(model string, control *operatorv1.InferenceThinkingControl) (string, *hostedChatReasoningConfig, error) {
	if control == nil {
		return "", nil, nil
	}
	mode, ok := control.GetMode().(*operatorv1.InferenceThinkingControl_Enabled)
	if !ok {
		return "", nil, fmt.Errorf("%s: thinking control: %w", b.component, constants.ErrInferenceCapabilityUnsupported)
	}
	if !mode.Enabled && control.GetIncludeThoughts() {
		return "", nil, fmt.Errorf("%s: thinking control: %w", b.component, constants.ErrInferenceGenerationOptionsInvalid)
	}
	switch b.providerClass {
	case constants.InferenceProviderOpenRouter:
		enabled := mode.Enabled
		return "", &hostedChatReasoningConfig{Enabled: &enabled}, nil
	case constants.InferenceProviderMistral:
		// Mistral 5 models only accept reasoning_effort in {"low", "high", "max"}
		// and reject both "none" and "medium" with HTTP 400.
		if isMistral5Model(model) {
			if !mode.Enabled {
				return "low", nil, nil
			}
			return "high", nil, nil
		}
		if !mode.Enabled {
			return "none", nil, nil
		}
		return "medium", nil, nil
	case constants.InferenceProviderNebius, constants.InferenceProviderBaseten, constants.InferenceProviderXAI:
		if !mode.Enabled {
			return "none", nil, nil
		}
		return "medium", nil, nil
	default:
		return "", nil, fmt.Errorf("%s: thinking control: %w", b.component, constants.ErrInferenceCapabilityUnsupported)
	}
}

func isMistral5Model(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "mistral-5-")
}

func xaiModelSupportsTools(modelID string) bool {
	lower := strings.ToLower(modelID)
	return !strings.Contains(lower, "imagine") &&
		!strings.Contains(lower, "image") &&
		!strings.Contains(lower, "video")
}

// Generate re-reads model metadata before streaming one Chat Completions call.
func (b *HostedChatBackend) Generate(ctx context.Context, req models.GenerateRequest) (*models.GenerateResponse, error) {
	if req.ProviderClass != b.providerClass {
		return nil, fmt.Errorf("%s: generate: provider class %q: %w", b.component, req.ProviderClass, constants.ErrInferenceHostedNotAllowed)
	}
	if err := validateHostedChatModelID(b.providerClass, req.Model); err != nil {
		return nil, fmt.Errorf("%s: generate: %w", b.component, err)
	}
	body, err := b.buildChatRequest(req)
	if err != nil {
		return nil, fmt.Errorf("%s: generate: %w", b.component, err)
	}
	metadata, err := b.readModel(ctx, req.Model)
	if err != nil {
		return nil, err
	}
	identityDigest, err := b.identityDigest(metadata)
	if err != nil {
		return nil, fmt.Errorf("%s: generate: identity: %w", b.component, err)
	}
	if req.ModelDigest != "" && req.ModelDigest != identityDigest {
		return nil, fmt.Errorf("%s: generate: provider model version changed: %w", b.component, constants.ErrInferenceModelDigestMismatch)
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%s: generate: marshal request: %w", b.component, err)
	}
	normalizedRequestHash := models.SHA256Hex(encoded)

	var stream *streamSegmenter
	if req.Stream {
		if reporter := ProgressReporterFromContext(ctx); reporter != nil {
			stream, err = newStreamSegmenter(req.Scrubber, reporter, req.ProviderAttemptID)
			if err != nil {
				return nil, fmt.Errorf("%s: generate: %w", b.component, err)
			}
		}
	}

	generationCtx, stopGeneration := context.WithCancel(ctx)
	defer stopGeneration()
	httpReq, err := b.newRequest(generationCtx, http.MethodPost, b.apiURL(b.endpointParts("chat", "completions")...), bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("%s: generate: build request: %w", b.component, err)
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)

	requestStartedAt := time.Now()
	resp, err := b.client.Do(httpReq)
	if err != nil {
		return nil, transportError(ctx, b.component, "generate", err)
	}
	defer resp.Body.Close()

	var result hostedChatStreamResult
	var parts []*operatorv1.InferenceResponsePart
	var timeToFirstToken *int64
	response, err := b.consumeHostedResponse(ctx, resp, req.ProviderAttemptID, requestStartedAt, stopGeneration, func(capture *providerResponseCapture) (bool, error) {
		var decodeErr error
		allowParallelToolCalls := req.ParallelToolCalls == nil || *req.ParallelToolCalls
		result, parts, timeToFirstToken, decodeErr = b.decodeChatStream(ctx, capture, capture.arrivalTime, req.Model, allowParallelToolCalls, req.ProviderAttemptID, stream)
		return decodeErr == nil && result.finishReason == constants.InferenceFinishReasonRepetition, decodeErr
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, b.statusError(resp.StatusCode, response.body, req.Model, req.ProviderAttemptID)
	}

	servedModel := result.servedModel
	if servedModel == "" {
		servedModel = req.Model
	}
	finishReason := result.finishReason
	if finishReason == "tool_calls" {
		finishReason = "stop"
	}
	attestation, servedModelDigest, err := hostedEgressAttestation(b.component, b.origin, req, hostedResponseEvidence{
		servedModel:           servedModel,
		providerModelVersion:  b.modelVersion(metadata),
		identityDigest:        identityDigest,
		responseID:            result.responseID,
		normalizedRequestHash: normalizedRequestHash,
		rawResponse:           response.body,
	})
	if err != nil {
		return nil, err
	}
	usage, err := b.usageCounts(result.usage)
	if err != nil {
		return nil, err
	}
	outputHash, err := models.ComputeInferenceOutputHash(parts, finishReason)
	if err != nil {
		return nil, fmt.Errorf("%s: generate: %w", b.component, err)
	}
	timing := newHostedTiming(timeToFirstToken, response.completeNS)
	return &models.GenerateResponse{
		HostedEgress:          attestation,
		Parts:                 parts,
		PromptTokens:          usage.prompt,
		CompletionTokens:      usage.completion,
		TotalTokens:           usage.total,
		UsageReported:         usage.reported,
		ThinkingTokens:        usage.thinking,
		CacheTokens:           usage.cached,
		GenerationDurationNS:  timing.generation,
		TotalDurationNS:       timing.total,
		TimeToFirstTokenNS:    timing.firstToken,
		TimingSource:          timing.source,
		FinishReason:          finishReason,
		ContextWindow:         int32(min(metadata.effectiveContextLength(), math.MaxInt32)),
		Model:                 req.Model,
		ServedModelDigest:     servedModelDigest,
		NormalizedRequestHash: normalizedRequestHash,
		OutputHash:            outputHash,
	}, nil
}

func (b *HostedChatBackend) decodeChatStream(
	ctx context.Context,
	body io.Reader,
	arrivalTime func(int64) *int64,
	requestedModel string,
	allowParallelToolCalls bool,
	providerAttemptID string,
	stream *streamSegmenter,
) (hostedChatStreamResult, []*operatorv1.InferenceResponsePart, *int64, error) {
	reader := bufio.NewReaderSize(body, 64<<10)
	var offset int64
	state := hostedChatStreamState{
		allowParallelToolCalls: allowParallelToolCalls,
		toolCalls:              make(map[int]*llamaCppToolCallBuilder),
	}
	parts := make([]*operatorv1.InferenceResponsePart, 0)
	var ttft *int64
	done := false
	repetition := newRepetitionDetector()

	invalid := func(reason string) (hostedChatStreamResult, []*operatorv1.InferenceResponsePart, *int64, error) {
		return hostedChatStreamResult{}, nil, nil, fmt.Errorf("%s: decode stream: %s: %w", b.component, reason, constants.ErrInferenceProviderResponseInvalid)
	}
	deliver := func(eventParts []*operatorv1.InferenceResponsePart) error {
		if len(eventParts) == 0 {
			return nil
		}
		if stream != nil {
			released, err := stream.accept(ctx, eventParts)
			if err != nil {
				return fmt.Errorf("%s: decode stream: %w", b.component, err)
			}
			eventParts = released
			if err := stream.publish(released, requestedModel, ttft); err != nil {
				b.logger.Warn("Inference progress delivery failed", slog.String("provider_attempt_id", providerAttemptID), logging.ErrorKind(err))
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
		if err := stream.publish(tail, requestedModel, ttft); err != nil {
			b.logger.Warn("Inference progress delivery failed", slog.String("provider_attempt_id", providerAttemptID), logging.ErrorKind(err))
		}
		parts = append(parts, tail...)
	}

	for {
		line, readErr := reader.ReadString('\n')
		offset += int64(len(line))
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return hostedChatStreamResult{}, nil, nil, fmt.Errorf("%s: decode stream: %w: %w", b.component, constants.ErrInferenceProviderResponseInvalid, readErr)
		}
		event := strings.TrimRight(line, "\r\n")
		switch {
		case event == "" || strings.HasPrefix(event, ":"):
		case done:
			return invalid("event after [DONE]")
		case strings.HasPrefix(event, "data:"):
			data := strings.TrimSpace(strings.TrimPrefix(event, "data:"))
			if data == "[DONE]" {
				done = true
				break
			}
			eventParts, sawOutput, err := state.consumeChunk(b.providerClass, b.component, data)
			if err != nil {
				return hostedChatStreamResult{}, nil, nil, err
			}
			if sawOutput && ttft == nil {
				ttft = arrivalTime(offset)
			}
			if err := deliver(eventParts); err != nil {
				return hostedChatStreamResult{}, nil, nil, err
			}
			if state.result.finishReason == "" && repetition.observe(eventParts) {
				state.result.finishReason = constants.InferenceFinishReasonRepetition
				finishStream()
				return state.result, parts, ttft, nil
			}
		default:
			return invalid("event field")
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}

	if !done {
		return invalid("stream ended without [DONE]")
	}
	if state.result.finishReason == "" {
		return invalid("stream ended without finish reason")
	}
	toolParts, err := state.finalizeToolCalls(b.component, providerAttemptID)
	if err != nil {
		return hostedChatStreamResult{}, nil, nil, err
	}
	if err := deliver(toolParts); err != nil {
		return hostedChatStreamResult{}, nil, nil, err
	}
	finishStream()
	return state.result, parts, ttft, nil
}

type hostedChatStreamState struct {
	result                 hostedChatStreamResult
	allowParallelToolCalls bool
	toolCalls              map[int]*llamaCppToolCallBuilder
	toolCallOrder          []int
}

func (s *hostedChatStreamState) consumeChunk(providerClass, component, data string) ([]*operatorv1.InferenceResponsePart, bool, error) {
	invalid := func(reason string) ([]*operatorv1.InferenceResponsePart, bool, error) {
		return nil, false, fmt.Errorf("%s: decode stream: %s: %w", component, reason, constants.ErrInferenceProviderResponseInvalid)
	}
	var chunk hostedChatChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return invalid("chunk json")
	}
	if chunk.Error != nil {
		if openaiErrorTransient(*chunk.Error) {
			return nil, false, fmt.Errorf("%s: decode stream: %w", component, constants.ErrInferenceBackendTransient)
		}
		return nil, false, fmt.Errorf("%s: decode stream: %w", component, constants.ErrInferenceProviderStreamError)
	}
	if chunk.ID != "" {
		if s.result.responseID != "" && s.result.responseID != chunk.ID {
			return invalid("response id changed mid-stream")
		}
		s.result.responseID = chunk.ID
	}
	if chunk.Model != "" {
		if validateHostedChatModelID(providerClass, chunk.Model) != nil {
			return invalid("served model invalid")
		}
		if s.result.servedModel != "" && s.result.servedModel != chunk.Model {
			return invalid("served model changed mid-stream")
		}
		s.result.servedModel = chunk.Model
	}
	if chunk.Usage != nil {
		s.result.usage = chunk.Usage
	}
	var eventParts []*operatorv1.InferenceResponsePart
	sawOutput := false
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			return invalid("choice index")
		}
		delta := choice.Delta
		thinking := delta.ReasoningContent
		if thinking == "" {
			thinking = delta.Reasoning
		}
		if thinking == "" {
			thinking = delta.Content.thinking
		}
		text := delta.Content.text
		hasDelta := thinking != "" || text != "" || len(delta.ToolCalls) > 0
		if s.result.finishReason != "" && hasDelta {
			return invalid("delta after finish")
		}
		sawOutput = sawOutput || hasDelta
		if thinking != "" {
			if len(thinking) > maxInferenceResponsePartTextBytes {
				return invalid("thinking chunk too large")
			}
			eventParts = append(eventParts, &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Thinking{Thinking: thinking}})
		}
		if text != "" {
			if len(text) > maxInferenceResponsePartTextBytes {
				return invalid("content chunk too large")
			}
			eventParts = append(eventParts, &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Text{Text: text}})
		}
		if err := s.appendToolCalls(component, delta.ToolCalls); err != nil {
			return nil, false, err
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			s.result.finishReason = *choice.FinishReason
		}
	}
	return eventParts, sawOutput, nil
}

func (s *hostedChatStreamState) appendToolCalls(component string, calls []llamaCppToolCall) error {
	for _, call := range calls {
		if call.Index == nil || *call.Index < 0 {
			return fmt.Errorf("%s: decode stream: tool call index: %w", component, constants.ErrInferenceProviderResponseInvalid)
		}
		builder, ok := s.toolCalls[*call.Index]
		if !ok {
			builder = &llamaCppToolCallBuilder{}
			s.toolCalls[*call.Index] = builder
			s.toolCallOrder = append(s.toolCallOrder, *call.Index)
			if !s.allowParallelToolCalls && len(s.toolCallOrder) > 1 {
				return fmt.Errorf("%s: decode stream: parallel tool calls: %w", component, constants.ErrInferenceProviderResponseInvalid)
			}
		}
		if call.ID != "" {
			builder.id = call.ID
		}
		builder.name += call.Function.Name
		if builder.arguments.Len()+len(call.Function.Arguments) > maxInferenceToolJSONBytes {
			return fmt.Errorf("%s: decode stream: tool arguments too large: %w", component, constants.ErrInferenceProviderResponseInvalid)
		}
		builder.arguments.WriteString(call.Function.Arguments)
	}
	return nil
}

func (s *hostedChatStreamState) finalizeToolCalls(component, providerAttemptID string) ([]*operatorv1.InferenceResponsePart, error) {
	slices.Sort(s.toolCallOrder)
	toolParts := make([]*operatorv1.InferenceResponsePart, 0, len(s.toolCallOrder))
	for _, index := range s.toolCallOrder {
		call := s.toolCalls[index]
		if call.name == "" {
			return nil, fmt.Errorf("%s: decode stream: tool call %d: %w", component, index, constants.ErrInferenceProviderResponseInvalid)
		}
		rawArgs := call.arguments.String()
		if rawArgs == "" {
			rawArgs = "{}"
		}
		arguments, err := canonicalizeJSON(rawArgs, true, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: decode stream: tool call %d arguments: %w", component, index, constants.ErrInferenceProviderResponseInvalid)
		}
		toolParts = append(toolParts, &operatorv1.InferenceResponsePart{
			Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
				CallId:        normalizeToolCallID(call.id, providerAttemptID, index),
				Name:          call.name,
				ArgumentsJson: arguments,
			}},
		})
	}
	return toolParts, nil
}

func (b *HostedChatBackend) usageCounts(usage *hostedChatUsage) (openaiTokenCounts, error) {
	if usage == nil || usage.PromptTokens == nil || usage.CompletionTokens == nil {
		return openaiTokenCounts{}, nil
	}
	invalid := fmt.Errorf("%s: generate: token usage: %w", b.component, constants.ErrInferenceProviderResponseInvalid)
	input := *usage.PromptTokens
	output := *usage.CompletionTokens
	if input < 0 || input > math.MaxInt32 || output < 0 || output > math.MaxInt32 {
		return openaiTokenCounts{}, invalid
	}
	var reasoningPtr *int64
	if usage.CompletionTokensDetails != nil && usage.CompletionTokensDetails.ReasoningTokens != nil {
		r := *usage.CompletionTokensDetails.ReasoningTokens
		if r < 0 || r > math.MaxInt32 {
			return openaiTokenCounts{}, invalid
		}
		reasoningPtr = &r
	}
	// xAI Grok reports reasoning_tokens separately from completion_tokens, so
	// total_tokens == prompt_tokens + completion_tokens + reasoning_tokens.
	// Normalize effective completion tokens to include reasoning tokens when
	// that exact additive invariant holds, while remaining fail-closed on any
	// arithmetic discrepancy.
	if b.providerClass == constants.InferenceProviderXAI && reasoningPtr != nil && usage.TotalTokens != nil &&
		*reasoningPtr > 0 && input+output+*reasoningPtr == *usage.TotalTokens {
		output += *reasoningPtr
	}
	if output > math.MaxInt32 || input+output > math.MaxInt32 {
		return openaiTokenCounts{}, invalid
	}
	total := input + output
	if usage.TotalTokens != nil && *usage.TotalTokens != total {
		return openaiTokenCounts{}, invalid
	}
	counts := openaiTokenCounts{
		reported:   true,
		prompt:     int32(input),
		completion: int32(output),
		total:      int32(total),
	}
	if usage.PromptTokensDetails != nil && usage.PromptTokensDetails.CachedTokens != nil {
		cached := *usage.PromptTokensDetails.CachedTokens
		if cached < 0 || cached > input {
			return openaiTokenCounts{}, invalid
		}
		n := int32(cached)
		counts.cached = &n
	}
	if reasoningPtr != nil {
		reasoning := *reasoningPtr
		if reasoning > output {
			return openaiTokenCounts{}, invalid
		}
		n := int32(reasoning)
		counts.thinking = &n
	}
	return counts, nil
}

func (b *HostedChatBackend) statusError(status int, body []byte, model, attemptID string) error {
	var envelope struct {
		Error   openaiAPIError `json:"error"`
		Message string         `json:"message"`
	}
	_ = json.Unmarshal(body, &envelope)
	b.logger.Warn("Hosted chat request failed",
		"provider_class", b.providerClass,
		"status", status,
		"provider_attempt_id", attemptID,
	)

	apiErr := envelope.Error
	rawMessage := apiErr.Message
	if rawMessage == "" {
		rawMessage = envelope.Message
	}
	message := strings.ToLower(rawMessage)
	kind := constants.ErrInferenceGenerateFailed

	switch {
	case status == http.StatusNotFound || apiErr.Code == "model_not_found":
		return fmt.Errorf("%s: provider status %d: %w: model %q", b.component, status, constants.ErrInferenceModelNotFound, model)
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || apiErr.Code == "timeout":
		kind = constants.ErrInferenceBackendTimeout
	case status == http.StatusRequestEntityTooLarge || apiErr.Code == "context_length_exceeded":
		kind = constants.ErrInferenceContextOverflow
	case status >= http.StatusMultipleChoices && status < http.StatusBadRequest:
		kind = constants.ErrInferenceBackendUnavailable
	case status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden || apiErr.Code == "insufficient_quota":
		kind = constants.ErrInferenceBackendUnavailable
	case hostedStatusTransient(status) || openaiErrorTransient(apiErr):
		kind = constants.ErrInferenceBackendTransient
	case status >= http.StatusInternalServerError:
		kind = constants.ErrInferenceBackendUnavailable
	case status == http.StatusBadRequest:
		switch {
		case strings.Contains(message, "context length") || strings.Contains(message, "context window"):
			kind = constants.ErrInferenceContextOverflow
		case apiErr.Param == "temperature" || apiErr.Param == "top_p" || apiErr.Param == "response_format" ||
			apiErr.Param == "seed" || apiErr.Param == "stop" ||
			apiErr.Param == "reasoning_effort" || apiErr.Param == "reasoning" ||
			apiErr.Code == "unsupported_parameter" || apiErr.Code == "invalid_json_schema" ||
			strings.Contains(message, "temperature") || strings.Contains(message, "top_p") ||
			strings.Contains(message, "reasoning") || strings.Contains(message, "thinking") ||
			strings.Contains(message, "schema"):
			kind = constants.ErrInferenceCapabilityUnsupported
		case apiErr.Param == "tools" || apiErr.Param == "tool_choice" || apiErr.Param == "parallel_tool_calls" ||
			strings.Contains(message, "tool"):
			kind = constants.ErrInferenceToolsUnsupported
		case apiErr.Param == "max_tokens":
			kind = constants.ErrInferenceGenerationOptionsInvalid
		}
	}
	return fmt.Errorf("%s: provider status %d: %w", b.component, status, kind)
}
