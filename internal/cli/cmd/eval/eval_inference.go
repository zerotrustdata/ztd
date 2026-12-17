// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	inferdispatch "github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	harnessconfig "github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	tribunalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/tribunal/v1"
)

// governedInferenceDispatchDeadline bounds one governed inference dispatch: the
// human approval wait plus the Inference Operator request deadline.
const governedInferenceDispatchDeadline = mcp.ApprovalRequestTTL + inferdispatch.RequestDeadline

type inferenceAcceptanceResultJSON struct {
	Case            string `json:"case"`
	ProviderAttempt string `json:"provider_attempt"`
	Stream          bool   `json:"stream"`
	Status          string `json:"status"`
	Error           string `json:"error,omitempty"`
	ProgressEvents  int    `json:"progress_events,omitempty"`
	ResultDigest    string `json:"result_digest,omitempty"`
}

type inferenceAcceptanceOutputJSON struct {
	OperatorSessionID string                          `json:"operator_session_id"`
	Model             string                          `json:"model"`
	Passed            int                             `json:"passed"`
	Failed            int                             `json:"failed"`
	Cases             []inferenceAcceptanceResultJSON `json:"cases"`
}

func gatesInferenceEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var model string
	var role string
	var casesCSV string
	var providerClass string
	cmd := &cobra.Command{
		Use:   "inference",
		Short: "Inference-only vertical acceptance matrix",
		RunE: func(cmd *cobra.Command, args []string) error {
			if model == "" {
				return fmt.Errorf("evaluation: gates inference: %w", constants.ErrEvaluationModelRequired)
			}
			if err := validateProbeProviderClass(providerClass); err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			caseIDs, err := parseInferenceAcceptanceCases(casesCSV)
			if err != nil {
				return err
			}
			cases, err := evaluation.SelectInferenceAcceptanceCases(caseIDs)
			if err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			authContext, err := deps.authLoader(fileSvc, cfg)
			if err != nil {
				return fmt.Errorf("evaluation: load CLI identity: %w", err)
			}
			gatewayClient, err := deps.clientFactory(nativeEvalClientConfig(cfg, authContext))
			if err != nil {
				return fmt.Errorf("evaluation: initialize gateway client: %w", err)
			}
			operators, _, err := gatewayClient.ListOperators(cmd.Context())
			if err != nil {
				return fmt.Errorf("evaluation: list operators: %w", err)
			}
			selected, err := evaluation.SelectInferenceOperator(operators, "", probeProviderClasses(providerClass))
			if err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			appClient, err := inferenceEvalAppClient(cmd.Context(), cmd.ErrOrStderr(), deps, fileSvc, cfg, authContext)
			if err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			probeRole, err := parseInferenceProbeRole(role)
			if err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			providerAttemptID, err := deps.newID()
			if err != nil {
				return fmt.Errorf("evaluation: gates inference: %w", err)
			}
			baseReq := evaluation.InferenceProbeRequest{
				ProviderAttemptID:       providerAttemptID,
				Role:                    probeRole,
				Model:                   model,
				ProviderClass:           probeRequestProviderClass(providerClass),
				TargetOperatorSessionID: selected.OperatorSessionID,
			}
			results := make([]inferenceAcceptanceResultJSON, 0, len(cases))
			failures := 0
			for _, acceptanceCase := range cases {
				probeReq := acceptanceCase.Apply(baseReq)
				attemptID, err := deps.newID()
				if err != nil {
					return fmt.Errorf("evaluation: gates inference: %w", err)
				}
				probeReq.ProviderAttemptID = attemptID
				probeReq.Stream = acceptanceCase.Stream
				ctx, cancel := context.WithTimeout(cmd.Context(), governedInferenceDispatchDeadline)
				response, progress, runErr := inferenceEvalExecuteProbe(ctx, appClient, probeReq)
				cancel()
				entry := inferenceAcceptanceResultJSON{
					Case:            string(acceptanceCase.ID),
					ProviderAttempt: probeReq.ProviderAttemptID,
					Stream:          probeReq.Stream,
				}
				if runErr != nil {
					entry.Status = "failed"
					entry.Error = runErr.Error()
					failures++
				} else if err := evaluation.ValidateInferenceProbeStream(probeReq, progress, response); err != nil {
					entry.Status = "failed"
					entry.Error = err.Error()
					failures++
				} else if err := evaluation.ValidateInferenceAcceptanceCase(acceptanceCase.ID, response); err != nil {
					entry.Status = "failed"
					entry.Error = err.Error()
					failures++
				} else {
					entry.Status = "passed"
					entry.ProgressEvents = len(progress)
					entry.ResultDigest = response.GetResult().GetResultDigest()
				}
				results = append(results, entry)
				if output.JSONEnabled(cmd) {
					continue
				}
				if entry.Status == "passed" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "PASS %s\n", acceptanceCase.ID)
				} else {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "FAIL %s: %s\n", acceptanceCase.ID, entry.Error)
				}
			}
			if output.JSONEnabled(cmd) {
				payload, err := json.MarshalIndent(inferenceAcceptanceOutputJSON{
					OperatorSessionID: selected.OperatorSessionID,
					Model:             model,
					Passed:            len(cases) - failures,
					Failed:            failures,
					Cases:             results,
				}, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(payload))
				if err != nil {
					return err
				}
			} else {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\nInference acceptance: %d passed, %d failed\n", len(cases)-failures, failures)
			}
			if failures > 0 {
				return fmt.Errorf("evaluation: gates inference: %w: %d", constants.ErrEvaluationInferenceCasesFailed, failures)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&model, "model", "", "Requested provider model tag")
	cmd.Flags().StringVar(&role, "role", "primary", "Default governed model role for cases that do not override it")
	cmd.Flags().StringVar(&casesCSV, "cases", "", "Comma-separated case IDs (default: every inference acceptance case)")
	cmd.Flags().StringVar(&providerClass, "provider", "", probeProviderFlagUsage)
	return cmd
}

const probeProviderFlagUsage = "Provider class serving the model: a local class (ollama, llamacpp) selects the Inference Operator configured for it; a hosted class (gemini, anthropic, openai, baseten, nebius, openrouter, mistral, meta) selects one that serves it and routes the request there; omit for the default Inference Operator's local provider"

// probeProviderClasses is the class a probe's Inference Operator must serve:
// none for the default Operator's local provider.
func probeProviderClasses(providerClass string) []string {
	if providerClass == "" {
		return nil
	}
	return []string{providerClass}
}

// probeRequestProviderClass is the class the probe request carries: a hosted
// class routes to that hosted backend, and a local class is served by the
// selected Operator's own local provider, so the request carries none.
func probeRequestProviderClass(providerClass string) string {
	if constants.IsHostedInferenceProvider(providerClass) {
		return providerClass
	}
	return ""
}

// validateProbeProviderClass admits an empty class (the default Operator's
// local provider), a local provider class, or a hosted provider class.
func validateProbeProviderClass(providerClass string) error {
	if providerClass == "" {
		return nil
	}
	return validateProviderClass(providerClass)
}

// validateProviderClass admits a local or hosted provider class.
func validateProviderClass(providerClass string) error {
	if !constants.IsHostedInferenceProvider(providerClass) && !constants.IsLocalInferenceProvider(providerClass) {
		return fmt.Errorf("--provider %q must be ollama, llamacpp, gemini, anthropic, openai, baseten, nebius, openrouter, mistral, or meta: %w", providerClass, constants.ErrInferenceProviderInvalid)
	}
	return nil
}

func gatesProbeEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var role string
	var prompt string
	var seed int32 = -1
	var stream bool
	var operatorSessionID string
	var providerClass string
	cmd := &cobra.Command{
		Use:   "probe <model>",
		Short: "Single non-scored governed inference probe",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			model := args[0]
			if err := validateProbeProviderClass(providerClass); err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			authContext, err := deps.authLoader(fileSvc, cfg)
			if err != nil {
				return fmt.Errorf("evaluation: load CLI identity: %w", err)
			}
			gatewayClient, err := deps.clientFactory(nativeEvalClientConfig(cfg, authContext))
			if err != nil {
				return fmt.Errorf("evaluation: initialize gateway client: %w", err)
			}
			operators, _, err := gatewayClient.ListOperators(cmd.Context())
			if err != nil {
				return fmt.Errorf("evaluation: list operators: %w", err)
			}
			selected, err := evaluation.SelectInferenceOperator(operators, operatorSessionID, probeProviderClasses(providerClass))
			if err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			appClient, err := inferenceEvalAppClient(cmd.Context(), cmd.ErrOrStderr(), deps, fileSvc, cfg, authContext)
			if err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			probeRole, err := parseInferenceProbeRole(role)
			if err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			providerAttemptID, err := deps.newID()
			if err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			probeReq := evaluation.InferenceProbeRequest{
				ProviderAttemptID:       providerAttemptID,
				Role:                    probeRole,
				Model:                   model,
				ProviderClass:           probeRequestProviderClass(providerClass),
				TargetOperatorSessionID: selected.OperatorSessionID,
				Prompt:                  prompt,
				Stream:                  stream,
			}
			if seed >= 0 {
				probeReq.Seed = &seed
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), governedInferenceDispatchDeadline)
			defer cancel()
			response, progress, err := inferenceEvalExecuteProbe(ctx, appClient, probeReq)
			if err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			if err := evaluation.ValidateInferenceProbeStream(probeReq, progress, response); err != nil {
				return fmt.Errorf("evaluation: gates probe: %w", err)
			}
			if output.JSONEnabled(cmd) {
				body, err := protojson.Marshal(response)
				if err != nil {
					return fmt.Errorf("evaluation: gates probe: marshal response: %w", err)
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(body))
				return err
			}
			result := response.GetResult()
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Probe accepted\nSession: %s\nModel: %s\nAttempt: %s\nResult digest: %s\nOutput hash: %s\nParts: %d\nProgress events: %d\n", selected.OperatorSessionID, result.GetRequestedModel(), result.GetProviderAttemptId(), result.GetResultDigest(), result.GetOutputHash(), len(result.GetParts()), len(progress))
			return err
		},
	}
	cmd.Flags().StringVar(&role, "role", "primary", "Governed model role: primary, assistant, or lite")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Probe prompt (default: Reply with exactly: probe-ok)")
	cmd.Flags().Int32Var(&seed, "seed", -1, "Optional deterministic generation seed (omit for provider default)")
	cmd.Flags().BoolVar(&stream, "stream", false, "Request live NDJSON progress telemetry during generation")
	cmd.Flags().StringVar(&operatorSessionID, "operator-session-id", "", "Target Operator session ID")
	cmd.Flags().StringVar(&providerClass, "provider", "", probeProviderFlagUsage)
	return cmd
}

// inferenceEvalAppClient builds the governed-dispatch client that presents the
// eval runner's own ztd-eval application identity. When that identity is
// missing, expired, untrusted, or unopenable under the isolated client-identity
// keystore, it enrolls it through deps.appEnroller under the authenticated
// owner's CLI identity, then loads it again.
func inferenceEvalAppClient(ctx context.Context, out io.Writer, deps nativeEvalDeps, fileSvc fs.RuntimeFileService, cfg *config.Config, authContext *auth.ClientAuthContext) (*harnessclient.Client, error) {
	loader := deps.appCertLoader
	if loader == nil {
		loader = resolveInferenceProbeAppCredentials
	}
	appCert, err := loader(fileSvc, cfg)
	if err != nil && deps.appEnroller != nil && appIdentityNeedsEnrollment(err) {
		if out != nil && (errors.Is(err, constants.ErrIdentityFileUnseal) || errors.Is(err, constants.ErrIdentityFilePlaintext)) {
			_, _ = fmt.Fprintf(out, "Application %q key cannot be unsealed with the isolated client-identity keystore; re-enrolling...\n", constants.EvaluationAppName)
		}
		if enrollErr := deps.appEnroller(ctx, out, fileSvc, cfg); enrollErr != nil {
			return nil, fmt.Errorf("evaluation: enroll app credential %q: %w", constants.EvaluationAppName, enrollErr)
		}
		appCert, err = loader(fileSvc, cfg)
	}
	if err != nil {
		return nil, err
	}
	trustBundle := cfg.ResolvedTrustBundlePath()
	appConfig := harnessconfig.Config{
		MTLSBaseURL: cfg.OperatorPublicURL(),
		Auth: harnessconfig.Auth{
			GetClientCertificate: harnessconfig.StaticClientCertificate(appCert),
			CABundle:             trustBundle,
		},
		UserID: authContext.UserID,
	}
	return deps.clientFactory(appConfig)
}

// appIdentityNeedsEnrollment reports whether a load failure is one a fresh
// owner-approved enrollment resolves. Missing, expired, untrusted, plaintext,
// or unopenable app keys (for example sealed under a prior key before
// INV-ENC-STORE-06 isolated client identities, or while the isolated identity
// keystore has not yet created an identity key) require fresh enrollment.
// A locked, unreachable, or unreadable key store (SSHAgentUnlockError,
// ErrKeyStoreLocked, ErrKeyStoreOSKeyringRequired, etc.) fails closed so the
// operator can unlock it instead of replacing a valid identity.
func appIdentityNeedsEnrollment(err error) bool {
	return errors.Is(err, constants.ErrAppIdentityNotFound) ||
		errors.Is(err, constants.ErrAppIdentityExpired) ||
		errors.Is(err, constants.ErrAppIdentityUntrusted) ||
		auth.IdentityFileNeedsReenrollment(err)
}

// enrollEvalAppIdentity enrolls the ztd-eval application identity and approves
// its own request with the authenticated owner CLI identity.
func enrollEvalAppIdentity(ctx context.Context, out io.Writer, fileSvc fs.RuntimeFileService, cfg *config.Config) error {
	ownerClient, err := api.NewClient(fileSvc, cfg)
	if err != nil {
		return fmt.Errorf("owner API client: %w", err)
	}
	enroller, err := auth.NewAppPlatformEnrollmentClient(constants.EvaluationAppName, fileSvc, cfg, slog.Default(), auth.AppEnrollmentOptions{
		Approver: auth.OwnerAppEnrollmentApprover(ownerClient, "ztd eval: enrolled by the authenticated owner"),
	})
	if err != nil {
		return err
	}
	_, err = enroller.Enroll(ctx, out)
	return err
}

func inferenceEvalExecuteProbe(
	ctx context.Context,
	appClient *harnessclient.Client,
	probeReq evaluation.InferenceProbeRequest,
) (*operatorv1.InferenceDispatchResponse, []*operatorv1.InferenceProgressEvent, error) {
	dispatchReq, err := evaluation.BuildInferenceProbeDispatchRequest(probeReq)
	if err != nil {
		return nil, nil, err
	}
	if probeReq.Stream {
		streamResult, err := appClient.DispatchInferenceStream(ctx, dispatchReq)
		if err != nil {
			return nil, nil, err
		}
		return streamResult.Completion, streamResult.Progress, nil
	}
	response, _, err := appClient.DispatchInference(ctx, dispatchReq)
	return response, nil, err
}

func parseInferenceAcceptanceCases(raw string) ([]evaluation.InferenceAcceptanceCaseID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	caseIDs := make([]evaluation.InferenceAcceptanceCaseID, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		caseIDs = append(caseIDs, evaluation.InferenceAcceptanceCaseID(part))
	}
	if len(caseIDs) == 0 {
		return nil, fmt.Errorf("evaluation: inference accept: %w", constants.ErrEvaluationNoCasesSelected)
	}
	return caseIDs, nil
}

// resolveInferenceProbeAppCredentials loads the managed ztd-eval application identity.
// If the identity is missing, expired, untrusted, plaintext, or unopenable under
// the isolated identity keystore, it fails closed with an actionable error
// directing the operator to run './ztd auth enroll app ztd-eval'. If the identity
// keystore itself is locked or unavailable, it returns the unlock error without
// misreporting the identity as missing.
func resolveInferenceProbeAppCredentials(fileSvc fs.RuntimeFileService, cfg *config.Config) (*tls.Certificate, error) {
	if fileSvc == nil || cfg == nil {
		return nil, constants.ErrInternal
	}

	cert, err := auth.LoadAppIdentity(fileSvc, cfg, constants.EvaluationAppName)
	if err != nil {
		if !appIdentityNeedsEnrollment(err) {
			return nil, fmt.Errorf("evaluation: unlock app credential %q: %w", constants.EvaluationAppName, err)
		}
		return nil, fmt.Errorf("evaluation: app credential %q not found or invalid\nEnroll with:\n./ztd auth enroll app %s\n%w", constants.EvaluationAppName, constants.EvaluationAppName, err)
	}

	return cert, nil
}

// governedInferenceDispatcher sends evaluation inference turns through the
// governed Inference Operator path under the ztd-eval application identity.
type governedInferenceDispatcher struct {
	client *harnessclient.Client
	// cliSessionID scopes a Tribunal intent's command to the campaign's
	// CLISession, as the command lane scopes a direct command.
	cliSessionID string
}

func (d *governedInferenceDispatcher) DispatchInference(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	if d == nil || d.client == nil || req == nil {
		return nil, fmt.Errorf("evaluation: governed inference dispatch: %w", constants.ErrMissingRequiredField)
	}
	ctx, cancel := context.WithTimeout(ctx, governedInferenceDispatchDeadline)
	defer cancel()
	response, _, err := d.client.DispatchInference(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("evaluation: governed inference dispatch: %w", err)
	}
	return response, nil
}

// DispatchIntent submits one Tribunal intent; the client bounds it by every
// member call's deadline plus the approved command's approval wait.
func (d *governedInferenceDispatcher) DispatchIntent(ctx context.Context, req *tribunalv1.TribunalIntentRequest) (*tribunalv1.TribunalIntentResult, error) {
	if d == nil || d.client == nil || req == nil {
		return nil, fmt.Errorf("evaluation: governed tribunal intent: %w", constants.ErrMissingRequiredField)
	}
	req.CliSessionId = d.cliSessionID
	result, _, err := d.client.DispatchIntent(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("evaluation: governed tribunal intent: %w", err)
	}
	return result, nil
}

func parseInferenceProbeRole(role string) (models.InferenceModelRole, error) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "primary":
		return models.InferenceModelRolePrimary, nil
	case "assistant":
		return models.InferenceModelRoleAssistant, nil
	case "lite", "light":
		return models.InferenceModelRoleLite, nil
	default:
		return models.InferenceModelRoleUnspecified, constants.ErrInferenceRoleInvalid
	}
}
