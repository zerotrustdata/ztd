// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// OllamaModelCommandDispatchRequest carries one governed, unscored model
// maintenance command to the exact Inference Operator session.
type OllamaModelCommandDispatchRequest struct {
	TargetOperatorSessionID string
	ActionType              constants.ActionType
	Payload                 []byte
	ExecutionID             string
	CaseID                  string
	InvestigationID         string
	TaskID                  string
}

// OllamaModelCommandDispatchResult is the Operator outcome for one model
// maintenance command.
type OllamaModelCommandDispatchResult struct {
	Status          int
	Success         bool
	ActionType      constants.ActionType
	InventoryResult *operatorv1.OllamaModelInventoryResult
	ResidencyResult *operatorv1.OllamaModelResidencyResult
	ReleaseResult   *operatorv1.OllamaModelReleaseResult
	PullResult      *operatorv1.OllamaModelPullResult
	CopyResult      *operatorv1.OllamaModelCopyResult
	StageResult     *operatorv1.LlamaCppModelStageResult
	ResponseBody    []byte
}

// OllamaModelCommandDispatcher sends governed model maintenance commands to
// one exact Operator session.
type OllamaModelCommandDispatcher interface {
	DispatchOllamaModelCommand(context.Context, OllamaModelCommandDispatchRequest) (*OllamaModelCommandDispatchResult, error)
}

// ValidateOllamaModelInventoryResult validates the HTTP and Operator result
// for one typed inventory query.
func ValidateOllamaModelInventoryResult(result *OllamaModelCommandDispatchResult) error {
	inventory := result.inventoryResult()
	if err := validateOllamaModelResult("inventory", result, inventory != nil, inventory.GetStatus(), inventory.GetErrorMessage(), inventory.GetErrorType()); err != nil {
		return err
	}
	if len(inventory.GetEntries()) == 0 {
		return fmt.Errorf("%w: Ollama model inventory returned no entries", constants.ErrInferenceModelNotFound)
	}
	return nil
}

// ValidateOllamaModelResidencyResult validates the HTTP and Operator result for
// one typed residency query.
func ValidateOllamaModelResidencyResult(result *OllamaModelCommandDispatchResult) error {
	residency := result.residencyResult()
	return validateOllamaModelResult("residency", result, residency != nil, residency.GetStatus(), residency.GetErrorMessage(), residency.GetErrorType())
}

// ValidateOllamaModelReleaseResult validates the HTTP and Operator result for
// one typed batch release.
func ValidateOllamaModelReleaseResult(result *OllamaModelCommandDispatchResult) error {
	release := result.releaseResult()
	return validateOllamaModelResult("release", result, release != nil, release.GetStatus(), release.GetErrorMessage(), release.GetErrorType())
}

// validateOllamaModelResult validates the HTTP and Operator result of one
// typed model maintenance command. A FAILED result is the Operator's own typed
// failure (ollamaModelOperatorFailure).
func validateOllamaModelResult(operation string, result *OllamaModelCommandDispatchResult, present bool, status operatorv1.ExecutionStatus, errorMessage, errorType string) error {
	if result == nil {
		return fmt.Errorf("%w: Ollama model %s returned no result", constants.ErrEvaluationDispatchFailed, operation)
	}
	if result.Status != http.StatusOK || !result.Success {
		return fmt.Errorf("%w: Ollama model %s rejected with status %d", constants.ErrEvaluationDispatchFailed, operation, result.Status)
	}
	if !present {
		return fmt.Errorf("%w: Ollama model %s missing typed result", constants.ErrEvaluationDispatchFailed, operation)
	}
	if status != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		return &ollamaModelOperatorFailure{operation: operation, errorType: errorType, message: errorMessage}
	}
	return nil
}

// ollamaModelOperatorFailure is a FAILED typed result of one model
// maintenance command. It matches ErrEvaluationDispatchFailed and
// ErrActionExecutionFailed, and, when errorType names an inference failure
// class, that class's sentinel, so callers branch with errors.Is instead of
// reading the Operator's text. The text is rendered once: it already carries
// the sentinel's own words.
type ollamaModelOperatorFailure struct {
	operation string
	// errorType is the Operator's closed failure category: an inference
	// failure class or a logging error kind.
	errorType string
	message   string
}

func (e *ollamaModelOperatorFailure) Error() string {
	failed := "failed"
	if e.errorType != "" {
		failed = fmt.Sprintf("failed (%s)", e.errorType)
	}
	return fmt.Sprintf("%v: %v: Ollama model %s %s: %s", constants.ErrEvaluationDispatchFailed, constants.ErrActionExecutionFailed, e.operation, failed, e.message)
}

func (e *ollamaModelOperatorFailure) Unwrap() []error {
	causes := []error{constants.ErrEvaluationDispatchFailed, constants.ErrActionExecutionFailed}
	if class := inference.AttemptFailureClass(e.errorType).Err(); class != nil {
		causes = append(causes, class)
	}
	return causes
}

func (r *OllamaModelCommandDispatchResult) inventoryResult() *operatorv1.OllamaModelInventoryResult {
	if r == nil {
		return nil
	}
	return r.InventoryResult
}

func (r *OllamaModelCommandDispatchResult) residencyResult() *operatorv1.OllamaModelResidencyResult {
	if r == nil {
		return nil
	}
	return r.ResidencyResult
}

func (r *OllamaModelCommandDispatchResult) releaseResult() *operatorv1.OllamaModelReleaseResult {
	if r == nil {
		return nil
	}
	return r.ReleaseResult
}

// ValidateOllamaModelPullResult validates one typed pull result.
func ValidateOllamaModelPullResult(result *OllamaModelCommandDispatchResult) error {
	if result == nil {
		return validateOllamaModelResult("pull", nil, false, 0, "", "")
	}
	pull := result.PullResult
	return validateOllamaModelResult("pull", result, pull != nil, pull.GetStatus(), pull.GetErrorMessage(), pull.GetErrorType())
}

// ValidateOllamaModelCopyResult validates one typed copy result.
func ValidateOllamaModelCopyResult(result *OllamaModelCommandDispatchResult) error {
	if result == nil {
		return validateOllamaModelResult("copy", nil, false, 0, "", "")
	}
	modelCopy := result.CopyResult
	return validateOllamaModelResult("copy", result, modelCopy != nil, modelCopy.GetStatus(), modelCopy.GetErrorMessage(), modelCopy.GetErrorType())
}

// ValidateLlamaCppModelStageResult validates one typed llama.cpp stage result.
func ValidateLlamaCppModelStageResult(result *OllamaModelCommandDispatchResult) error {
	if result == nil {
		return validateOllamaModelResult("stage", nil, false, 0, "", "")
	}
	stage := result.StageResult
	return validateOllamaModelResult("stage", result, stage != nil, stage.GetStatus(), stage.GetErrorMessage(), stage.GetErrorType())
}

// MarshalOllamaModelPullPayload builds the typed pull payload.
func MarshalOllamaModelPullPayload(executionID, modelTag string, timeoutSeconds int32) ([]byte, error) {
	if executionID == "" || modelTag == "" {
		return nil, fmt.Errorf("%w: execution ID and model tag are required", constants.ErrMissingRequiredField)
	}
	payload, err := proto.Marshal(&operatorv1.OllamaModelPullRequested{ExecutionId: executionID, ModelTag: modelTag, TimeoutSeconds: timeoutSeconds})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal Ollama model pull: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	return payload, nil
}

// MarshalOllamaModelCopyPayload builds the typed copy payload.
func MarshalOllamaModelCopyPayload(executionID, source, destination string) ([]byte, error) {
	if executionID == "" || source == "" || destination == "" {
		return nil, fmt.Errorf("%w: execution ID, source, and destination are required", constants.ErrMissingRequiredField)
	}
	payload, err := proto.Marshal(&operatorv1.OllamaModelCopyRequested{ExecutionId: executionID, Source: source, Destination: destination})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal Ollama model copy: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	return payload, nil
}

// MarshalOllamaModelInventoryPayload builds the typed inventory query payload.
// providerClasses scopes the listing; empty lists every class the Operator
// serves.
func MarshalOllamaModelInventoryPayload(executionID string, providerClasses []string) ([]byte, error) {
	if executionID == "" {
		return nil, fmt.Errorf("%w: execution ID is required", constants.ErrMissingRequiredField)
	}
	payload, err := proto.Marshal(&operatorv1.OllamaModelInventoryRequested{ExecutionId: executionID, ProviderClasses: providerClasses})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal Ollama model inventory request: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	return payload, nil
}

// MarshalOllamaModelResidencyPayload builds the typed residency query payload.
func MarshalOllamaModelResidencyPayload(executionID string) ([]byte, error) {
	if executionID == "" {
		return nil, fmt.Errorf("%w: execution ID is required", constants.ErrMissingRequiredField)
	}
	payload, err := proto.Marshal(&operatorv1.OllamaModelResidencyRequested{ExecutionId: executionID})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal Ollama model residency request: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	return payload, nil
}

// MarshalOllamaModelReleasePayload builds the typed batch release payload.
func MarshalOllamaModelReleasePayload(executionID string, modelTags []string) ([]byte, error) {
	if executionID == "" || len(modelTags) == 0 {
		return nil, fmt.Errorf("%w: execution ID and model tags are required", constants.ErrMissingRequiredField)
	}
	payload, err := proto.Marshal(&operatorv1.OllamaModelReleaseRequested{ExecutionId: executionID, ModelTags: modelTags})
	if err != nil {
		return nil, fmt.Errorf("%w: marshal Ollama model release request: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	return payload, nil
}

// OllamaModelMaintenanceContext carries governed model-maintenance dispatch
// fields shared by pull, copy, inventory, and residency commands.
type OllamaModelMaintenanceContext struct {
	TargetOperatorSessionID string
	Environment             map[string]string
	Timeout                 time.Duration
	CaseID                  string
	NewID                   func(string) string
}

func (c OllamaModelMaintenanceContext) validate() error {
	if c.TargetOperatorSessionID == "" || c.NewID == nil {
		return fmt.Errorf("evaluation: Ollama model maintenance: %w", constants.ErrMissingRequiredField)
	}
	return nil
}

// pullTimeoutSeconds returns the deadline of one model pull in the whole seconds
// the request carries. Zero selects constants.ModelPullDefaultTimeout. Any other
// value that does not fit is refused: under one second truncates to zero, which
// the Operator reads as no timeout named, and past int32 the conversion wraps.
func pullTimeoutSeconds(timeout time.Duration) (int32, error) {
	if timeout == 0 {
		timeout = constants.ModelPullDefaultTimeout
	}
	seconds := timeout / time.Second
	if seconds < 1 || seconds > math.MaxInt32 {
		return 0, fmt.Errorf("model pull timeout %s is not between 1s and %d seconds: %w", timeout, math.MaxInt32, constants.ErrEvaluationFlagsInvalid)
	}
	return int32(seconds), nil
}

func dispatchOllamaTypedQuery(
	ctx context.Context,
	dispatcher OllamaModelCommandDispatcher,
	maintenance OllamaModelMaintenanceContext,
	actionType constants.ActionType,
	payload []byte,
	investigationID string,
	executionID string,
	validate func(*OllamaModelCommandDispatchResult) error,
) (*OllamaModelCommandDispatchResult, error) {
	if dispatcher == nil {
		return nil, fmt.Errorf("evaluation: Ollama model maintenance: %w", constants.ErrMissingRequiredField)
	}
	if err := maintenance.validate(); err != nil {
		return nil, err
	}
	caseID := strings.TrimSpace(maintenance.CaseID)
	if caseID == "" {
		caseID = constants.ProviderModelMaintenanceCaseID
	}
	request := OllamaModelCommandDispatchRequest{
		TargetOperatorSessionID: maintenance.TargetOperatorSessionID,
		ActionType:              actionType,
		Payload:                 payload,
		ExecutionID:             executionID,
		CaseID:                  caseID,
		InvestigationID:         investigationID,
		TaskID:                  maintenance.NewID(executionID + "-task"),
	}
	result, err := dispatcher.DispatchOllamaModelCommand(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("evaluation: Ollama model maintenance: %w", err)
	}
	if err := validate(result); err != nil {
		return nil, fmt.Errorf("evaluation: Ollama model maintenance: %w", err)
	}
	return result, nil
}

// PullOllamaModel downloads one model tag through the exact Inference Operator.
// The maintenance timeout bounds the download on the Operator. This dispatch
// waits that long plus the approval TTL and the governed round trip, so the
// Operator's typed result arrives before the wait ends.
func PullOllamaModel(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext, modelTag string) error {
	if err := operatorcapability.ValidateServedModelTag(modelTag); err != nil {
		return fmt.Errorf("evaluation: pull Ollama model: %w", err)
	}
	if err := maintenance.validate(); err != nil {
		return fmt.Errorf("evaluation: pull Ollama model: %w", err)
	}
	seconds, err := pullTimeoutSeconds(maintenance.Timeout)
	if err != nil {
		return fmt.Errorf("evaluation: pull Ollama model: %w", err)
	}
	executionID := maintenance.NewID("ollama-pull")
	payload, err := MarshalOllamaModelPullPayload(executionID, modelTag, seconds)
	if err != nil {
		return fmt.Errorf("evaluation: pull Ollama model: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+mcp.ApprovalRequestTTL+dispatch.RequestDeadline)
	defer cancel()
	_, err = dispatchOllamaTypedQuery(ctx, dispatcher, maintenance, constants.ActionTypeOllamaModelPull, payload, constants.ProviderModelPullInvestigationID, executionID, ValidateOllamaModelPullResult)
	return err
}

// StageLlamaCppModel stages one pinned catalog entry onto the exact Inference
// Operator's managed llama.cpp runtime. The maintenance timeout bounds the
// stage on the Operator, and this dispatch waits as long as a pull does.
func StageLlamaCppModel(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext, entry ModelPullEntry) error {
	if err := maintenance.validate(); err != nil {
		return fmt.Errorf("evaluation: stage llama.cpp model: %w", err)
	}
	seconds, err := pullTimeoutSeconds(maintenance.Timeout)
	if err != nil {
		return fmt.Errorf("evaluation: stage llama.cpp model: %w", err)
	}
	executionID := maintenance.NewID("llamacpp-stage")
	request, err := entry.LlamaCppStageRequest(executionID, seconds)
	if err != nil {
		return fmt.Errorf("evaluation: stage llama.cpp model: %w", err)
	}
	payload, err := proto.Marshal(request)
	if err != nil {
		return fmt.Errorf("%w: marshal llama.cpp model stage: %w", constants.ErrEvaluationDispatchFailed, err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+mcp.ApprovalRequestTTL+dispatch.RequestDeadline)
	defer cancel()
	_, err = dispatchOllamaTypedQuery(ctx, dispatcher, maintenance, constants.ActionTypeLlamaCppModelStage, payload, constants.ProviderModelStageInvestigationID, executionID, ValidateLlamaCppModelStageResult)
	return err
}

// CopyOllamaModel aliases one model tag through the exact Inference Operator.
func CopyOllamaModel(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext, source, destination string) error {
	if err := operatorcapability.ValidateServedModelTag(source); err != nil {
		return fmt.Errorf("evaluation: copy Ollama model: %w", err)
	}
	if err := operatorcapability.ValidateServedModelTag(destination); err != nil {
		return fmt.Errorf("evaluation: copy Ollama model: %w", err)
	}
	if err := maintenance.validate(); err != nil {
		return fmt.Errorf("evaluation: copy Ollama model: %w", err)
	}
	executionID := maintenance.NewID("ollama-copy")
	payload, err := MarshalOllamaModelCopyPayload(executionID, source, destination)
	if err != nil {
		return fmt.Errorf("evaluation: copy Ollama model: %w", err)
	}
	_, err = dispatchOllamaTypedQuery(ctx, dispatcher, maintenance, constants.ActionTypeOllamaModelCopy, payload, constants.ProviderModelCopyInvestigationID, executionID, ValidateOllamaModelCopyResult)
	return err
}

// ListOllamaProviderInventory queries provider inventory through the exact
// Inference Operator session. providerClasses scopes the listing to those
// classes, so a hosted-only listing never reads the local provider; empty
// lists every class the Operator serves.
func ListOllamaProviderInventory(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext, providerClasses []string) ([]inference.ProviderModelInventoryEntry, error) {
	executionID := maintenance.NewID("ollama-inventory")
	payload, err := MarshalOllamaModelInventoryPayload(executionID, providerClasses)
	if err != nil {
		return nil, err
	}
	result, err := dispatchOllamaTypedQuery(
		ctx,
		dispatcher,
		maintenance,
		constants.ActionTypeOllamaModelInventory,
		payload,
		constants.ProviderModelInventoryInvestigationID,
		executionID,
		ValidateOllamaModelInventoryResult,
	)
	if err != nil {
		return nil, err
	}
	return inference.ProviderModelInventoryEntriesFromProto(result.InventoryResult.GetEntries()), nil
}

// ModelResidencyRelease is one provider residency release: every model
// resident on the Inference Operator's provider outside Retain is unloaded.
type ModelResidencyRelease struct {
	// RunID is the case that scopes the residency read and release receipts.
	RunID string
	// Retain lists the served model tags that stay resident. An empty Retain
	// releases every resident model.
	Retain []string
}

// ModelResidencyReleaser releases provider model residency, so the provider
// holds only the models the next phase of a run dispatches.
type ModelResidencyReleaser interface {
	ReleaseAllExcept(ctx context.Context, release ModelResidencyRelease) ([]string, error)
}

// ProviderModelResidency releases model residency on one Inference Operator
// session through governed typed residency and release commands, which the
// Operator serves from its configured provider.
type ProviderModelResidency struct {
	dispatcher              OllamaModelCommandDispatcher
	targetOperatorSessionID string
	newID                   func(string) string
}

// NewProviderModelResidency builds the residency releaser for the Inference
// Operator session targetOperatorSessionID.
func NewProviderModelResidency(dispatcher OllamaModelCommandDispatcher, targetOperatorSessionID string, newID func(string) string) (*ProviderModelResidency, error) {
	if dispatcher == nil || targetOperatorSessionID == "" || newID == nil {
		return nil, fmt.Errorf("evaluation: provider model residency: %w", constants.ErrMissingRequiredField)
	}
	return &ProviderModelResidency{dispatcher: dispatcher, targetOperatorSessionID: targetOperatorSessionID, newID: newID}, nil
}

// ReleaseAllExcept reads the provider's residency and sends one governed batch
// release for every resident model outside release.Retain. The Operator
// validates the full set, unloads it, and verifies absence before the release
// completes. It returns the released tags; when nothing outside Retain is
// resident it dispatches no release.
func (r *ProviderModelResidency) ReleaseAllExcept(ctx context.Context, release ModelResidencyRelease) ([]string, error) {
	if release.RunID == "" {
		return nil, fmt.Errorf("evaluation: release provider models: %w", constants.ErrMissingRequiredField)
	}
	maintenance := OllamaModelMaintenanceContext{TargetOperatorSessionID: r.targetOperatorSessionID, CaseID: release.RunID, NewID: r.newID}
	residency, err := readProviderResidency(ctx, r.dispatcher, maintenance)
	if err != nil {
		return nil, fmt.Errorf("evaluation: release provider models: %w", err)
	}
	var modelTags []string
	for _, name := range residency.Names() {
		if !slices.Contains(release.Retain, name) {
			modelTags = append(modelTags, name)
		}
	}
	if len(modelTags) == 0 {
		return nil, nil
	}
	if err := releaseProviderModels(ctx, r.dispatcher, maintenance, modelTags); err != nil {
		return nil, fmt.Errorf("evaluation: release provider models: %w", err)
	}
	return modelTags, nil
}

// readProviderResidency queries typed provider residency through the exact
// Inference Operator session.
func readProviderResidency(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext) (inference.ProviderResidency, error) {
	executionID := maintenance.NewID("ollama-residency")
	payload, err := MarshalOllamaModelResidencyPayload(executionID)
	if err != nil {
		return inference.ProviderResidency{}, err
	}
	result, err := dispatchOllamaTypedQuery(
		ctx,
		dispatcher,
		maintenance,
		constants.ActionTypeOllamaModelResidency,
		payload,
		constants.ProviderModelResidencyInvestigationID,
		executionID,
		ValidateOllamaModelResidencyResult,
	)
	if err != nil {
		return inference.ProviderResidency{}, err
	}
	return inference.ProviderResidencyFromProto(result.ResidencyResult)
}

// releaseProviderModels sends one governed typed batch release of modelTags
// to the exact Inference Operator session.
func releaseProviderModels(ctx context.Context, dispatcher OllamaModelCommandDispatcher, maintenance OllamaModelMaintenanceContext, modelTags []string) error {
	for _, modelTag := range modelTags {
		if err := operatorcapability.ValidateServedModelTag(modelTag); err != nil {
			return err
		}
	}
	executionID := maintenance.NewID("ollama-release")
	payload, err := MarshalOllamaModelReleasePayload(executionID, modelTags)
	if err != nil {
		return err
	}
	_, err = dispatchOllamaTypedQuery(
		ctx,
		dispatcher,
		maintenance,
		constants.ActionTypeOllamaModelRelease,
		payload,
		constants.ProviderModelReleaseInvestigationID,
		executionID,
		ValidateOllamaModelReleaseResult,
	)
	return err
}
