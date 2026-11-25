// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software
// is released under the Apache License, Version 2.0.

package governance

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// TestDecodePayloadForAction_Inference verifies that the shared package-level
// decoder decodes ActionTypeInference into a typed *operatorv1.InferenceRequested.
// Before this case existed, inference payloads fell through to the nil default in
// the warden, skipping L1 doctrine validation entirely — a mutation-classified
// action could reach execution without L1 screening.
func TestDecodePayloadForAction_Inference(t *testing.T) {
	t.Parallel()

	infReq := &operatorv1.InferenceRequested{
		Role:  operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Model: "gemma3:4b",
		Messages: []*operatorv1.InferenceMessage{{
			Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
			Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "summarize the doctrine"}}},
		}},
		Temperature: 0.7,
		MaxTokens:   256,
		KeepAlive:   "5m",
	}
	payload, err := proto.Marshal(infReq)
	require.NoError(t, err)

	decoded, err := DecodePayloadForAction(constants.ActionTypeInference, payload)
	require.NoError(t, err)
	require.NotNil(t, decoded, "inference payload must decode to a typed message, not nil")

	got, ok := decoded.(*operatorv1.InferenceRequested)
	require.True(t, ok, "decoded payload must be *operatorv1.InferenceRequested, got %T", decoded)
	assert.True(t, proto.Equal(infReq, got))
}

// TestDecodePayloadForAction_Inference_MalformedFails verifies that a malformed
// inference payload fails closed with a decode error rather than returning nil
// (which would skip L1 validation).
func TestDecodePayloadForAction_Inference_MalformedFails(t *testing.T) {
	t.Parallel()

	_, err := DecodePayloadForAction(constants.ActionTypeInference, []byte{0xFF, 0xFF, 0xFF})
	require.Error(t, err, "malformed inference payload must fail closed")
}

// TestDecodePayloadForAction_KnownActionsDecode verifies that the shared decoder
// still decodes every previously-supported action type, proving the promotion
// from the warden method to the package-level function preserved behavior.
func TestDecodePayloadForAction_MissingDecoderFailsClosed(t *testing.T) {
	t.Parallel()

	_, err := DecodePayloadForAction(constants.ActionType("UNKNOWN_DECODER"), []byte{0x01})
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrTxPayloadDecoderMissing)
}

// TestDecodePayloadForAction_MatchesRegistryPayloadDeclaration asserts that every
// governed event in protocol/constants/events.json declares the protobuf message
// name that DecodePayloadForAction actually produces for its action class. The
// decoder is keyed by action class, so an empty payload (which unmarshals to an
// all-default message) is enough to recover the decoded message type.
func TestDecodePayloadForAction_MatchesRegistryPayloadDeclaration(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../../protocol/constants/events.json")
	require.NoError(t, err)
	var raw struct {
		Events map[string]struct {
			Governance *struct {
				ActionType string `json:"action_type"`
				Payload    string `json:"payload"`
			} `json:"governance"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal(data, &raw))

	governed := 0
	for event, entry := range raw.Events {
		if entry.Governance == nil {
			continue
		}
		governed++
		gov := entry.Governance
		t.Run(event, func(t *testing.T) {
			require.NotEmpty(t, gov.Payload, "governed event %s must declare a payload message", event)
			decoded, err := payloadMessageForAction(constants.ActionType(gov.ActionType))
			require.NoError(t, err, "action %s must have a payload decoder", gov.ActionType)
			assert.Equal(t, gov.Payload, string(proto.MessageName(decoded)),
				"registry payload for %s must match the message DecodePayloadForAction produces", gov.ActionType)
		})
	}
	require.NotZero(t, governed, "events.json must declare at least one governed event")
}

func TestDecodePayloadForAction_KnownActionsDecode(t *testing.T) {
	t.Parallel()

	// A representative sample across read, mutation, and bootstrap classes.
	samples := []constants.ActionType{
		constants.ActionTypeFsRead,
		constants.ActionTypeExecuteBash,
		constants.ActionTypeMcpCall,
		constants.ActionTypeHeartbeat,
		constants.ActionTypeOperatorDeploy,
	}
	for _, at := range samples {
		t.Run(string(at), func(t *testing.T) {
			t.Parallel()
			payload := typedPayload(t, at)
			decoded, err := DecodePayloadForAction(at, payload)
			require.NoError(t, err)
			if at == constants.ActionTypeHeartbeat {
				// HeartbeatRequested has no fields; it still decodes to a non-nil message.
				assert.NotNil(t, decoded)
			} else {
				assert.NotNil(t, decoded, "%s must decode to a typed message", at)
			}
		})
	}
}

// validLlamaCppModelStage is a stage request that pins one shard and a
// projector at a commit.
func validLlamaCppModelStage() *operatorv1.LlamaCppModelStageRequested {
	return &operatorv1.LlamaCppModelStageRequested{
		ExecutionId: "exec-1",
		ModelId:     "Qwen3.5-4B-Q4_K_M",
		HfRepo:      "unsloth/Qwen3.5-4B-GGUF",
		Revision:    strings.Repeat("a1", 20),
		Files: []*operatorv1.LlamaCppModelStageFile{
			{Path: "Qwen3.5-4B-Q4_K_M.gguf", Sha256: strings.Repeat("0f", 32), SizeBytes: 2_700_000_000},
			{Path: "mmproj/mmproj-F16.gguf", Sha256: strings.Repeat("e3", 32), SizeBytes: 600_000_000},
		},
	}
}

func TestLlamaCppModelStageRequested_RejectsUnpinnedRevisionAndDigests(t *testing.T) {
	t.Parallel()

	valid, err := proto.Marshal(validLlamaCppModelStage())
	require.NoError(t, err)
	decoded, err := DecodePayloadForAction(constants.ActionTypeLlamaCppModelStage, valid)
	require.NoError(t, err)
	assert.True(t, proto.Equal(validLlamaCppModelStage(), decoded))

	cases := map[string]func(*operatorv1.LlamaCppModelStageRequested){
		"branch revision":            func(r *operatorv1.LlamaCppModelStageRequested) { r.Revision = "main" },
		"tag revision":               func(r *operatorv1.LlamaCppModelStageRequested) { r.Revision = "v1.0" },
		"short SHA":                  func(r *operatorv1.LlamaCppModelStageRequested) { r.Revision = "a1a1a1a" },
		"uppercase SHA":              func(r *operatorv1.LlamaCppModelStageRequested) { r.Revision = strings.Repeat("A1", 20) },
		"no files":                   func(r *operatorv1.LlamaCppModelStageRequested) { r.Files = nil },
		"missing digest":             func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Sha256 = "" },
		"short digest":               func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Sha256 = strings.Repeat("0f", 31) },
		"non-hex digest":             func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Sha256 = strings.Repeat("zz", 32) },
		"zero size":                  func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].SizeBytes = 0 },
		"non-GGUF file":              func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Path = "README.md" },
		"absolute path":              func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Path = "/etc/model.gguf" },
		"parent path":                func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Path = "../model.gguf" },
		"backslash path":             func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[0].Path = `sub\model.gguf` },
		"duplicate base name":        func(r *operatorv1.LlamaCppModelStageRequested) { r.Files[1].Path = "other/Qwen3.5-4B-Q4_K_M.gguf" },
		"model id with colon":        func(r *operatorv1.LlamaCppModelStageRequested) { r.ModelId = "qwen3.5:4b" },
		"model id with slash":        func(r *operatorv1.LlamaCppModelStageRequested) { r.ModelId = "unsloth/qwen" },
		"model id dot":               func(r *operatorv1.LlamaCppModelStageRequested) { r.ModelId = ".." },
		"empty model id":             func(r *operatorv1.LlamaCppModelStageRequested) { r.ModelId = "" },
		"repo without owner":         func(r *operatorv1.LlamaCppModelStageRequested) { r.HfRepo = "Qwen3.5-4B-GGUF" },
		"repo with query":            func(r *operatorv1.LlamaCppModelStageRequested) { r.HfRepo = "unsloth/Qwen?x=1" },
		"negative timeout":           func(r *operatorv1.LlamaCppModelStageRequested) { r.TimeoutSeconds = -1 },
		"empty execution id":         func(r *operatorv1.LlamaCppModelStageRequested) { r.ExecutionId = "" },
		"no model GGUF, only mmproj": func(r *operatorv1.LlamaCppModelStageRequested) { r.Files = r.Files[1:] },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			request := validLlamaCppModelStage()
			mutate(request)
			payload, err := proto.Marshal(request)
			require.NoError(t, err)
			_, err = DecodePayloadForAction(constants.ActionTypeLlamaCppModelStage, payload)
			require.ErrorIs(t, err, constants.ErrModelStageRequestInvalid)
			require.ErrorIs(t, err, constants.ErrTxPayloadDecodeFailed, "every decode caller classifies an invalid stage as a decode failure")
		})
	}
}
