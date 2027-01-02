// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	"google.golang.org/protobuf/proto"
)

func decisionInput() *operatorv1.InferenceDecisionRequest {
	return &operatorv1.InferenceDecisionRequest{State: "Read the workspace inventory", Questions: []*operatorv1.InferenceDecisionQuestion{{Name: "safe", Instructions: "Is this read-only?", Kind: &operatorv1.InferenceDecisionQuestion_Noul{Noul: &operatorv1.InferenceNoulQuestion{}}}}}
}

type decisionTransport func(*http.Request) (*http.Response, error)

func (f decisionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type decisionVault struct {
	calls int
	key   string
	err   error
}

func (v *decisionVault) DecryptSecret(name string) (string, error) {
	v.calls++
	if name != TypeSafeCredentialName {
		panic("wrong credential name")
	}
	return v.key, v.err
}
func TestTypeSafeDecisionOptInPinningVaultAndAttestation(t *testing.T) {
	v := &decisionVault{key: "test-vault-only-key"}
	backend, err := NewTypeSafeBackend(v)
	require.NoError(t, err)
	calls := 0
	backend.client.Transport = decisionTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, TypeSafeSystemOneEndpoint, r.URL.String())
		require.Equal(t, "Bearer test-vault-only-key", r.Header.Get("Authorization"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NotContains(t, string(body), "keep_alive")
		require.NotContains(t, string(body), v.key)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"model":"jev-1.14.0","answers":{"safe":{"type":"noul","noul":0.99}},"usage":{"input_tokens":12,"output_tokens":1}}`)), Header: make(http.Header)}, nil
	})
	req := models.DecisionRequest{Input: decisionInput(), Model: "jev-1.14.0", KeepAlive: "-1"}
	_, err = backend.Decide(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceHostedNotAllowed)
	require.Zero(t, v.calls)
	require.Zero(t, calls)
	req.AllowHosted = true
	req.Input.AllowHosted = true
	req.Model = "jev-latest"
	_, err = backend.Decide(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceModelRefInvalid)
	require.Zero(t, v.calls)
	req.Model = "jev-1.14.0"
	resp, err := backend.Decide(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, v.calls)
	require.Empty(t, resp.ServedModelDigest)
	require.True(t, resp.HostedEgress.ExplicitConsent)
	require.Equal(t, "hosted-unpinned", resp.HostedEgress.Provenance)
	require.NoError(t, models.ValidateDecisionCompletion(req.Input, resp.ToProtoInferenceResult()))
	v.err = constants.ErrVaultLocked
	_, err = backend.Decide(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrVaultLocked)
	require.Equal(t, 1, calls)
	require.ErrorIs(t, backend.client.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}
func TestDecisionInferenceRejectsChatControlsAndOversize(t *testing.T) {
	req := &operatorv1.InferenceRequested{Model: "tev1:0.8b", Decision: decisionInput(), RequestSchemaVersion: constants.InferenceRequestSchemaVersion}
	require.NoError(t, ValidateDecisionInference(req))
	for _, edit := range []func(*operatorv1.InferenceRequested){
		func(r *operatorv1.InferenceRequested) { r.Messages = []*operatorv1.InferenceMessage{{}} },
		func(r *operatorv1.InferenceRequested) { r.Stream = true },
		func(r *operatorv1.InferenceRequested) { r.MaxTokens = 1 },
		func(r *operatorv1.InferenceRequested) { r.Thinking = &operatorv1.InferenceThinkingControl{} },
		func(r *operatorv1.InferenceRequested) {
			r.Escalation = &operatorv1.InferenceEscalationContext{
				FromRole: operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:   operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:   operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
				Turn:     1,
			}
		},
	} {
		copy := proto.Clone(req).(*operatorv1.InferenceRequested)
		edit(copy)
		require.ErrorIs(t, ValidateDecisionInference(copy), constants.ErrInferenceDecisionRequestInvalid)
	}
	req.Decision.State = strings.Repeat("x", maxDecisionBodyBytes)
	require.ErrorIs(t, ValidateDecisionInference(req), constants.ErrInferenceRequestTooLarge)
}

func TestValidateDecisionDispatchRequest_RejectsEscalationContext(t *testing.T) {
	t.Parallel()

	esc := &operatorv1.InferenceEscalationContext{
		FromRole: operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
		ToRole:   operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Reason:   operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
		Turn:     1,
	}

	validDecision := &operatorv1.InferenceDispatchRequest{
		Model:                "tev1:0.8b",
		Decision:             decisionInput(),
		RequestSchemaVersion: constants.InferenceRequestSchemaVersion,
	}
	require.NoError(t, ValidateDecisionDispatchRequest(validDecision))

	mixed := proto.Clone(validDecision).(*operatorv1.InferenceDispatchRequest)
	mixed.Escalation = esc
	require.ErrorIs(t, ValidateDecisionDispatchRequest(mixed), constants.ErrInferenceDecisionRequestInvalid)

	chatWithEscalation := &operatorv1.InferenceDispatchRequest{
		Model:                "primary-model",
		RequestSchemaVersion: constants.InferenceRequestSchemaVersion,
		Escalation:           esc,
	}
	require.NoError(t, ValidateDecisionDispatchRequest(chatWithEscalation))
}

type decisionStub struct {
	stubBackend
	decisions int
}

func (s *decisionStub) Decide(_ context.Context, r models.DecisionRequest) (*models.DecisionResponse, error) {
	s.decisions++
	result := &operatorv1.InferenceDecisionResult{Answers: []*operatorv1.InferenceDecisionAnswer{{Name: "safe", Kind: &operatorv1.InferenceDecisionAnswer_Noul{Noul: .99}}}}
	hash, err := models.ComputeDecisionOutputHash(result)
	if err != nil {
		return nil, err
	}
	return &models.DecisionResponse{Decision: result, Model: r.Model, ServedModelDigest: r.ModelDigest, NormalizedRequestHash: models.SHA256Hex([]byte("decision request")), OutputHash: hash}, nil
}
func TestDecisionHandlerUsesTypedBackendAndSignedResultDigest(t *testing.T) {
	backend := &decisionStub{}
	cfg := &config.Config{Inference: config.InferenceConfig{Enabled: true, DecisionModels: []string{"tev1:0.8b"}}}
	handler := mustNewHandler(t, backend, cfg, mustNewScrubbingSvc(t), testutil.NewTestLogger())
	req := &operatorv1.InferenceRequested{Role: operatorv1.ModelRole_MODEL_ROLE_PRIMARY, Model: "tev1:0.8b", Decision: decisionInput(), ProviderAttemptId: "decision-attempt", RequestSchemaVersion: constants.InferenceRequestSchemaVersion}
	data, err := proto.Marshal(req)
	require.NoError(t, err)
	response, err := handler.ExecuteInference(t.Context(), &testCommandMessage{payload: data})
	require.NoError(t, err)
	require.Equal(t, 1, backend.decisions)
	require.Zero(t, backend.calls)
	require.Empty(t, response.Parts)
	require.NotNil(t, response.Decision)
	digest, err := models.ComputeInferenceResultDigest(response.ToProtoInferenceResult())
	require.NoError(t, err)
	require.Len(t, digest, 64)
	req.Messages = []*operatorv1.InferenceMessage{{}}
	data, err = proto.Marshal(req)
	require.NoError(t, err)
	_, err = handler.ExecuteInference(t.Context(), &testCommandMessage{payload: data})
	require.ErrorIs(t, err, constants.ErrInferenceDecisionRequestInvalid)
	require.Equal(t, 1, backend.decisions)
}

func TestLlamaCppBackendDecideForwardsManagedRouterHeaders(t *testing.T) {
	t.Parallel()
	var gotAuth string
	headers := http.Header{constants.HeaderAuthorization: []string{constants.BearerScheme + "managed-router-secret"}}
	backend, err := NewLlamaCppBackend("http://127.0.0.1:11481", testutil.TempDir(t), LlamaCppBackendOptions{Headers: headers}, testutil.NewTestLogger())
	require.NoError(t, err)
	backend.client = &http.Client{Transport: decisionTransport(func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get(constants.HeaderAuthorization)
		require.Equal(t, "/v1/systemone", r.URL.Path)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"model":"tev1-0.8b","answers":{"safe":{"type":"noul","noul":0.95}},"usage":{"input_tokens":10,"output_tokens":1}}`)),
			Header:     make(http.Header),
		}, nil
	})}
	resp, err := backend.Decide(t.Context(), models.DecisionRequest{
		Input:     decisionInput(),
		Model:     "tev1-0.8b",
		KeepAlive: "-1",
	})
	require.NoError(t, err)
	require.Equal(t, constants.BearerScheme+"managed-router-secret", gotAuth)
	require.NotNil(t, resp.Decision)
	require.Len(t, resp.Decision.GetAnswers(), 1)
	require.InDelta(t, 0.95, resp.Decision.GetAnswers()[0].GetNoul(), 1e-6)
}

func TestDecodeSystemOneResponse_CacheTokensAndPrefillDuration(t *testing.T) {
	t.Parallel()
	req := models.DecisionRequest{Input: decisionInput(), Model: "tev1-4b"}
	body, err := decisionBody(req)
	require.NoError(t, err)

	t.Run("optional cache tokens and prefill duration propagate with provider timing source", func(t *testing.T) {
		raw := []byte(`{"model":"tev1-4b","answers":{"safe":{"type":"noul","noul":0.91}},"usage":{"input_tokens":312,"output_tokens":0,"cached_tokens":240,"prompt_eval_duration_ns":18500000}}`)
		resp, err := decodeSystemOneResponse(t.Context(), raw, body, req, maxEngineDecisionResponseBytes)
		require.NoError(t, err)
		require.NotNil(t, resp.CacheTokens)
		require.Equal(t, int32(240), *resp.CacheTokens)
		require.NotNil(t, resp.PromptEvalDurationNS)
		require.Equal(t, int64(18_500_000), *resp.PromptEvalDurationNS)
		require.Equal(t, operatorv1.InferenceTimingSource_INFERENCE_TIMING_SOURCE_PROVIDER, resp.TimingSource)
	})

	t.Run("absent optional telemetry stays nil with unspecified timing source", func(t *testing.T) {
		raw := []byte(`{"model":"tev1-4b","answers":{"safe":{"type":"noul","noul":0.91}},"usage":{"input_tokens":12,"output_tokens":0}}`)
		resp, err := decodeSystemOneResponse(t.Context(), raw, body, req, maxEngineDecisionResponseBytes)
		require.NoError(t, err)
		require.Nil(t, resp.CacheTokens)
		require.Nil(t, resp.PromptEvalDurationNS)
		require.Equal(t, operatorv1.InferenceTimingSource_INFERENCE_TIMING_SOURCE_UNSPECIFIED, resp.TimingSource)
	})

	for name, raw := range map[string]string{
		"negative cached tokens": `{"model":"tev1-4b","answers":{"safe":{"type":"noul","noul":0.91}},"usage":{"input_tokens":12,"output_tokens":0,"cached_tokens":-1}}`,
		"cached exceeds input":   `{"model":"tev1-4b","answers":{"safe":{"type":"noul","noul":0.91}},"usage":{"input_tokens":12,"output_tokens":0,"cached_tokens":13}}`,
		"negative prefill nanos": `{"model":"tev1-4b","answers":{"safe":{"type":"noul","noul":0.91}},"usage":{"input_tokens":12,"output_tokens":0,"prompt_eval_duration_ns":-5}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeSystemOneResponse(t.Context(), []byte(raw), body, req, maxEngineDecisionResponseBytes)
			require.ErrorIs(t, err, constants.ErrInferenceDecisionResponseInvalid)
		})
	}
}
