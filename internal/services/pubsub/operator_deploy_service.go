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
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	storage "github.com/zerotrustdata/ztd/internal/services/storage"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// OperatorDeployLinkKeyIssuer mints one-time JIT device link keys for an
// active ACTION_TYPE_OPERATOR_DEPLOY transaction.
type OperatorDeployLinkKeyIssuer func(ctx context.Context, txID string, count int) ([]string, error)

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
	linkKeyIssuer OperatorDeployLinkKeyIssuer
	eventsStore   *storage.LocalFirstEventsStore
	externalIP    func() string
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
	linkKeyIssuer ...OperatorDeployLinkKeyIssuer,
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
	var issuer OperatorDeployLinkKeyIssuer
	if len(linkKeyIssuer) > 0 {
		issuer = linkKeyIssuer[0]
	}
	return &OperatorDeployService{
		config:        cfg,
		logger:        logger,
		results:       results,
		files:         files,
		localTargets:  localTargets,
		remoteFactory: remoteFactory,
		linkKeyIssuer: issuer,
		eventsStore:   eventsStore,
		externalIP:    network.GetExternalInterfaceIP,
	}, nil
}

func (s *OperatorDeployService) hasRemoteTarget(hostnames []string) bool {
	for _, rawHost := range hostnames {
		host := strings.TrimSpace(rawHost)
		if operatordeploy.IsLocalTarget(host) {
			continue
		}
		if _, isLocalOverride := s.localTargets[host]; isLocalOverride {
			continue
		}
		return true
	}
	return false
}

// deployEndpointForHosts is the Gateway host a deployed Operator dials: the
// runtime's own endpoint, else its non-wildcard listen host, else the default.
// Remote targets fail closed when only a loopback endpoint or listen host is
// available and neither PublicBaseURL nor an external interface IP provides a
// non-loopback host.
func (s *OperatorDeployService) deployEndpointForHosts(hostnames []string) (string, error) {
	configuredEndpoint := strings.TrimSpace(s.config.Endpoint)
	listenHost := strings.TrimSpace(s.config.Gateway.ListenHost)
	isWildcardListen := listenHost == "0.0.0.0" || listenHost == "::"

	endpoint := configuredEndpoint
	if endpoint == "" {
		if listenHost != "" && !isWildcardListen {
			endpoint = listenHost
		} else {
			endpoint = constants.DefaultEndpoint
		}
	}

	if !s.hasRemoteTarget(hostnames) {
		return endpoint, nil
	}

	if configuredEndpoint == "" && !isWildcardListen && netutil.IsLoopbackEndpoint(listenHost) {
		return "", fmt.Errorf("%w: gateway listen host %q is loopback", constants.ErrOperatorEndpointInvalid, s.config.Gateway.ListenHost)
	}

	if !netutil.IsLoopbackEndpoint(endpoint) {
		return endpoint, nil
	}

	if publicBaseURL := strings.TrimSpace(s.config.Gateway.PublicBaseURL); publicBaseURL != "" {
		if u, err := url.Parse(publicBaseURL); err == nil {
			if host := strings.TrimSpace(u.Hostname()); host != "" && !netutil.IsLoopbackEndpoint(host) {
				return host, nil
			}
		}
	}

	if s.externalIP != nil {
		if ip := strings.TrimSpace(s.externalIP()); ip != "" && !netutil.IsLoopbackEndpoint(ip) {
			return ip, nil
		}
	}

	return "", fmt.Errorf("%w: remote deploy requires a non-loopback Gateway endpoint (got %q)", constants.ErrOperatorEndpointInvalid, endpoint)
}

// deployStartArgs are the arguments every deployed Operator starts with: the
// runtime's reported Gateway HTTPS port and optional trust bundle,
// non-interactive recovery acceptance, and the data capability.
func (s *OperatorDeployService) deployStartArgs() []string {
	var args []string
	if port := s.config.ReportedHTTPSPort(); port > 0 {
		args = append(args, fmt.Sprintf("--gateway-https-port=%d", port))
	}
	if s.config.TrustBundlePath != "" {
		args = append(args, "--trust-bundle="+s.config.TrustBundlePath)
	}
	return append(args,
		"--"+constants.Flag.AcceptUnrecoverable,
		"--capabilities="+constants.OperatorCapabilities{constants.OperatorCapabilityData}.Canonical().String(),
	)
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

	endpoint, err := s.deployEndpointForHosts(hostnames)
	if err != nil {
		pubErr := s.publishFailureResult(ctx, msg, executionID, err)
		return "", errors.Join(err, pubErr)
	}
	if !operatordeploy.EndpointPattern.MatchString(endpoint) {
		err := fmt.Errorf("%w: %q", constants.ErrOperatorEndpointInvalid, endpoint)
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

	var mintLinkKey func(context.Context) (string, error)
	if s.linkKeyIssuer != nil {
		mintedKeys, mintErr := s.linkKeyIssuer(runCtx, msg.ID, len(hostnames))
		if mintErr != nil {
			pubErr := s.publishFailureResult(ctx, msg, executionID, mintErr)
			return "", errors.Join(mintErr, pubErr)
		}
		var keyMu sync.Mutex
		nextKey := 0
		mintLinkKey = func(_ context.Context) (string, error) {
			keyMu.Lock()
			defer keyMu.Unlock()
			if nextKey >= len(mintedKeys) {
				return "", constants.ErrDeviceLinkKeyCountInvalid
			}
			k := mintedKeys[nextKey]
			nextKey++
			return k, nil
		}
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
			Background:       true,
			Endpoint:         endpoint,
			StartArgs:        s.deployStartArgs(),
			MintLinkKey:      mintLinkKey,
			ReadFingerprints: true,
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
			var fingerprints *commonv1.PlatformEnrollmentFingerprints
			if op.Fingerprints.Operator != "" || op.Fingerprints.AuditorKey != "" {
				fingerprints = &commonv1.PlatformEnrollmentFingerprints{
					Operator:   op.Fingerprints.Operator,
					AuditorKey: op.Fingerprints.AuditorKey,
				}
			}
			deployments = append(deployments, &operatorv1.OperatorDeployedHost{
				Hostname:     host,
				DeploymentId: op.LaunchID,
				Phase:        string(models.OperatorDeploymentPhasePendingApproval),
				RequestId:    op.RequestID,
				WorkingDir:   op.Dir,
				Success:      true,
				Message:      fmt.Sprintf("Operator staged and started on %s (awaiting human enrollment approval)", host),
				Fingerprints: fingerprints,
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
