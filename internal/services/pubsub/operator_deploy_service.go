// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pubsub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	storage "github.com/zerotrustdata/ztd/internal/services/storage"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// OperatorDeployService executes governed OPERATOR_DEPLOY actions at L5.
// It stages and starts Operators in the background with deterministic
// deployment IDs, and never approves enrollment.
type OperatorDeployService struct {
	config        *config.Config
	logger        *slog.Logger
	results       ResultsPublisher
	files         fs.RuntimeFileService
	localTargets  operatordeploy.LocalTargets
	remoteFactory operatordeploy.RemoteDeployClientFactory
	eventsStore   *storage.LocalFirstEventsStore
}

// NewOperatorDeployService creates a new OperatorDeployService. files is the
// executing runtime's file service: a localhost deploy stages under its
// Operators directory. localTargets is nil outside test fixtures. Every
// required dependency fails closed at construction.
func NewOperatorDeployService(
	cfg *config.Config,
	logger *slog.Logger,
	results ResultsPublisher,
	files fs.RuntimeFileService,
	localTargets operatordeploy.LocalTargets,
	remoteFactory operatordeploy.RemoteDeployClientFactory,
	eventsStore *storage.LocalFirstEventsStore,
) (*OperatorDeployService, error) {
	if cfg == nil || logger == nil {
		return nil, fmt.Errorf("operator deploy service: %w", constants.ErrMissingRequiredField)
	}
	if results == nil {
		return nil, fmt.Errorf("operator deploy service: %w", constants.ErrPubSubResultsPublisher)
	}
	if files == nil {
		return nil, fmt.Errorf("operator deploy service: %w", constants.ErrFileServiceInit)
	}
	if err := requireEventsStore("operator deploy service", eventsStore); err != nil {
		return nil, err
	}
	return &OperatorDeployService{
		config:        cfg,
		logger:        logger,
		results:       results,
		files:         files,
		localTargets:  localTargets,
		remoteFactory: remoteFactory,
		eventsStore:   eventsStore,
	}, nil
}

// deployEndpoint is the Gateway host a deployed Operator dials: the runtime's
// own endpoint, else its non-wildcard listen host, else the default.
func (s *OperatorDeployService) deployEndpoint() string {
	if endpoint := strings.TrimSpace(s.config.Endpoint); endpoint != "" {
		return endpoint
	}
	if host := s.config.Gateway.ListenHost; host != "" && host != "0.0.0.0" {
		return host
	}
	return constants.DefaultEndpoint
}

// deployStartArgs are the arguments every deployed Operator starts with: the
// runtime's reported Gateway ports and trust bundle, and the data capability.
func (s *OperatorDeployService) deployStartArgs() []string {
	var args []string
	if port := s.config.ReportedHTTPPort(); port > 0 {
		args = append(args, fmt.Sprintf("--gateway-http-port=%d", port))
	}
	if port := s.config.ReportedHTTPSPort(); port > 0 {
		args = append(args, fmt.Sprintf("--gateway-https-port=%d", port))
	}
	if s.config.TrustBundlePath != "" {
		args = append(args, "--trust-bundle="+s.config.TrustBundlePath)
	}
	return append(args, "--capabilities="+constants.OperatorCapabilities{constants.OperatorCapabilityData}.Canonical().String())
}

// hostLaunches names each host's one Operator by its deployment ID. A
// localhost Operator runs in the runtime's .ztd/operators/<deployment ID>,
// which no CLI-numbered op-NNNNN directory can collide with; a remote one runs
// in the SSH user's home directory, as `ztd operator deploy --hosts` does.
func (s *OperatorDeployService) hostLaunches(ctx context.Context, executionID string, hostnames []string) ([]operatordeploy.HostLaunch, error) {
	launches := make([]operatordeploy.HostLaunch, len(hostnames))
	localBase := ""
	for i, host := range hostnames {
		id := operatordeploy.DeploymentIDForExecution(executionID, i)
		if !operatordeploy.IsLocalTarget(host) {
			launches[i] = operatordeploy.HostLaunch{BaseDir: "~", Dir: "~", LaunchID: id}
			continue
		}
		if localBase == "" {
			base, err := operatordeploy.LocalOperatorsDir(ctx, s.files)
			if err != nil {
				return nil, err
			}
			localBase = base
		}
		launches[i] = operatordeploy.HostLaunch{BaseDir: localBase, Dir: filepath.Join(localBase, id), LaunchID: id}
	}
	return launches, nil
}

// HandleDeployRequest unmarshals an OperatorDeployRequested payload, stages and
// starts the Operator on each target host in background mode (never approving
// enrollment), publishes OperatorDeployResult, and returns its canonical summary.
func (s *OperatorDeployService) HandleDeployRequest(ctx context.Context, msg *PubSubCommandMessage) (string, error) {
	var req operatorv1.OperatorDeployRequested
	if err := proto.Unmarshal(msg.Payload, &req); err != nil {
		decodeErr := fmt.Errorf("operator deploy: decode request: %w", err)
		pubErr := s.publishFailureResult(ctx, msg, msg.ID, decodeErr)
		return "", errors.Join(decodeErr, pubErr)
	}

	executionID := req.GetExecutionId()
	if executionID == "" {
		executionID = executionIDFromMessage(msg)
	}
	hostnames := req.GetHostnames()

	if err := operatordeploy.ValidateHostnames(hostnames); err != nil {
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}

	endpoint := s.deployEndpoint()
	if !operatordeploy.EndpointPattern.MatchString(endpoint) {
		err := fmt.Errorf("%w: %q", constants.ErrOperatorEndpointInvalid, endpoint)
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}
	if err := operatordeploy.ValidateGatewayPort("gateway-http-port", s.config.ReportedHTTPPort()); err != nil {
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}
	if err := operatordeploy.ValidateGatewayPort("gateway-https-port", s.config.ReportedHTTPSPort()); err != nil {
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}

	// The Gateway waits DeployDeadline plus its dispatch margin for this
	// result, so the run ends, and its result is still published, before the
	// Gateway stops waiting.
	runCtx, cancel := context.WithTimeout(ctx, operatordeploy.DeployDeadline(len(hostnames)))
	defer cancel()

	launches, err := s.hostLaunches(runCtx, executionID, hostnames)
	if err != nil {
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}

	s.logger.Info("Operator deploy requested", "execution_id", executionID, "host_count", len(hostnames))

	var deployOut bytes.Buffer
	outcome, cleanup, deployErr := operatordeploy.ExecuteDeploy(runCtx, operatordeploy.DeployRequest{
		HostList:      hostnames,
		Launches:      launches,
		LocalTargets:  s.localTargets,
		RemoteFactory: s.remoteFactory,
		Output:        &deployOut,
		Stage: operatordeploy.StageOptions{
			Background: true,
			Endpoint:   endpoint,
			StartArgs:  s.deployStartArgs(),
		},
	})
	if cleanup != nil {
		defer cleanup()
	}

	deployedByLaunch := make(map[string]operatordeploy.DeployedOperator, len(outcome.Deployed))
	for _, op := range outcome.Deployed {
		deployedByLaunch[op.LaunchID] = op
	}

	deployments := make([]*operatorv1.OperatorDeployedHost, 0, len(hostnames))
	for i, host := range hostnames {
		if op, ok := deployedByLaunch[launches[i].LaunchID]; ok {
			deployments = append(deployments, &operatorv1.OperatorDeployedHost{
				Hostname:     host,
				DeploymentId: op.LaunchID,
				Phase:        string(models.OperatorDeploymentPhasePendingApproval),
				RequestId:    op.RequestID,
				WorkingDir:   op.Dir,
				Success:      true,
				Message:      fmt.Sprintf("Operator staged and started on %s (awaiting human enrollment approval)", host),
			})
			continue
		}
		errMsg := constants.ErrOperatorDeployFailed.Error()
		if deployErr != nil {
			errMsg = deployErr.Error()
		}
		deployments = append(deployments, &operatorv1.OperatorDeployedHost{
			Hostname:     host,
			DeploymentId: launches[i].LaunchID,
			Phase:        string(models.OperatorDeploymentPhaseFailed),
			Success:      false,
			Message:      fmt.Sprintf("Operator deploy failed on %s", host),
			Error:        errMsg,
		})
	}

	var execErr error
	switch {
	case deployErr != nil:
		execErr = fmt.Errorf("%w: %w", constants.ErrOperatorDeployFailed, deployErr)
	case len(outcome.Failed) > 0:
		execErr = fmt.Errorf("%w: %s", constants.ErrOperatorDeployFailed, strings.Join(outcome.Failed, ", "))
	}

	status := operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED
	protoResult := &operatorv1.OperatorDeployResult{
		ExecutionId: executionID,
		Status:      status,
		Deployments: deployments,
	}
	if execErr != nil {
		protoResult.Status = operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED
		protoResult.ErrorMessage = execErr.Error()
		protoResult.ErrorType = logging.ErrorKindValue(execErr)
	}

	publishErr := s.results.PublishOperatorDeployResult(ctx, protoResult, msg)
	if err := errors.Join(execErr, publishErr); err != nil {
		s.logger.Warn("Operator deploy failed", "execution_id", executionID, logging.ErrorKindKey, logging.ErrorKindValue(err))
		return "", fmt.Errorf("operator deploy: %w", err)
	}

	return typedResultSummary(protoResult)
}

func (s *OperatorDeployService) publishFailureResult(
	ctx context.Context,
	msg *PubSubCommandMessage,
	executionID string,
	cause error,
) error {
	result := &operatorv1.OperatorDeployResult{
		ExecutionId:  executionID,
		Status:       operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
		ErrorMessage: cause.Error(),
		ErrorType:    logging.ErrorKindValue(cause),
	}
	return s.results.PublishOperatorDeployResult(ctx, result, msg)
}
