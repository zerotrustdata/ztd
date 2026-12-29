// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatorcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

func operatorDeployCmd() *cobra.Command {
	return operatorDeployCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc, connectGatewayDeploymentEvents, constants.OperatorDeployEnrollTimeout)
}

// operatorDeployCmdWithConfig builds the deploy command. enrollTimeout bounds
// the wait for each started Operator's pending enrollment request.
func operatorDeployCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	connectEvents deploymentEventsConnector,
	enrollTimeout time.Duration,
	remoteFactory ...operatordeploy.RemoteDeployClientFactory,
) *cobra.Command {
	rFactory := operatordeploy.DefaultRemoteDeployClientFactory
	if len(remoteFactory) > 0 && remoteFactory[0] != nil {
		rFactory = remoteFactory[0]
	}

	var hosts string
	var port int
	var identityFile string
	var background bool
	var remoteDir string
	var count int
	var approve bool
	var local bool
	var startIndex int
	var parallel int
	var operatorEndpoint string
	start := operatorStartCmd()

	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy the operator binary locally or over SSH",
		Long: `Deploy up to 5000 Operators locally (--local) or to each SSH host (--hosts).
Use --dest-dir for the binary and isolated runtime state; --remote-dir remains an alias.
--local alone defaults --dest-dir to the project's .ztd/operators/, one op-NNNNN directory per Operator.
With --count N, directories are op-00001 through op-N. --start-index adds later batches
without replacing earlier Operators. An explicit --start-index always uses numbered directories.
The binary is installed once per host and hard-linked into each directory.
--parallel bounds concurrent deployments (default and maximum: the Gateway live Operator request quota).

--capabilities selects any combination of data (default), provenance, inference, observer, and web.
Capability flags and capability-specific settings use the same flags as operator start.
Capability IDs default to unique, stable values per host/directory. Flag values support
{name} (directory basename), {dir} (absolute directory), and {host} substitutions.
--background starts Operators; --endpoint or --operator-endpoint is required.
--operator-endpoint selects the Operator-facing Gateway host and defaults to --endpoint.
Operators dialing a non-loopback host need a Gateway started with --listen-host 0.0.0.0.
--approve approves enrollment as
the authenticated owner after every Operator is staged, in waves that keep a bounded number
of Operators between approval and an established command subscription, refilled as Operators
come online, and verifies every Operator has established its command subscription. Without --approve, Operators remain pending. Repeating a deployment replaces only its own Operators.
Each started Operator receives a one-time Device Link Key that pins the Gateway Root CA SHA-256
fingerprint over TLS 1.3 (wss://) without requiring a pre-staged CA bundle, and deploy approves
only requests carrying the keys each Operator recorded.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return err
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			creds, err := auth.LoadCredentials(fileSvc, cfg)
			if err != nil || creds == nil {
				return fmt.Errorf("%w\nEnroll first with:\n./ztd auth enroll user", constants.ErrNotAuthenticated)
			}

			// A local-only deployment without --dest-dir stages its Operators
			// under the project runtime tree, never the user's home directory.
			numberedDirs := cmd.Flags().Changed("start-index") || startIndex != 1
			destDirSet := cmd.Flags().Changed("dest-dir") || cmd.Flags().Changed("remote-dir")
			if local && strings.TrimSpace(hosts) == "" && !destDirSet {
				remoteDir, err = operatordeploy.LocalOperatorsDir(cmd.Context(), fileSvc)
				if err != nil {
					return err
				}
				numberedDirs = true
			}

			hosts, workerEndpoint, err := validateOperatorDeployFlags(
				cmd, local, hosts, remoteDir, parallel, count, startIndex, background, operatorEndpoint, approve,
			)
			if err != nil {
				return err
			}

			startArgs, err := operatorDeployStartArgs(cmd)
			if err != nil {
				return err
			}
			var apiClient authcmd.APIClient
			if background {
				useDeployGatewayPorts(cmd)
				apiClient, err = clientFactory(fileSvc, cfg)
				if err != nil {
					return fmt.Errorf("operator deploy: create API client: %w", err)
				}
			}

			sourceBinary, err := os.Executable()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
			}
			if _, err := os.Stat(sourceBinary); os.IsNotExist(err) {
				return fmt.Errorf("%w: %s", constants.ErrPathNotFound, sourceBinary)
			}

			hostList := strings.Split(hosts, ",")
			dirs := operatordeploy.OperatorDeployDirs(remoteDir, count)
			if numberedDirs {
				dirs = make([]string, count)
				for i := range dirs {
					dirs[i] = fmt.Sprintf("%s/op-%05d", strings.TrimSuffix(remoteDir, "/"), startIndex+i)
				}
			}
			cmd.Printf("Deploying %d operator(s) to %d target(s): %s\n", len(dirs), len(hostList), strings.Join(hostList, ","))

			ctx := cmd.Context()
			stageOpts := operatordeploy.StageOptions{
				Endpoint:         workerEndpoint,
				Background:       background,
				StartArgs:        startArgs,
				ReadFingerprints: approve,
				EnrollTimeout:    enrollTimeout,
			}
			if background {
				stageOpts.Preflight = operatorDeployPreflightArgs(cmd, workerEndpoint)
				stageOpts.PreflightFunc = operatordeploy.ExecuteDeployHostPreflight
				stageOpts.MintLinkKey = newDeployLinkKeyPool(apiClient, len(hostList)*len(dirs)).Next
				events, stopEvents, err := connectEvents(ctx, fileSvc, cfg)
				if err != nil {
					return err
				}
				defer stopEvents()
				stageOpts.Events = events
			}

			acceptUnrecoverable, _ := cmd.Flags().GetBool(shared.FlagAcceptUnrecoverable)
			ensureRecovery := func(dir string) error {
				workerFileSvc, err := fs.NewRuntimeFileService(dir, slog.Default())
				if err != nil {
					return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
				}
				return shared.EnsureRecoveryKey(cmd.InOrStdin(), cmd.ErrOrStderr(), workerFileSvc, cfg.Keyring, keystore.RecoveryRoleOperator, acceptUnrecoverable)
			}

			outcome, cleanup, err := operatordeploy.ExecuteDeploy(ctx, operatordeploy.DeployRequest{
				HostList:       hostList,
				Dirs:           dirs,
				RemoteDir:      remoteDir,
				SourceBinary:   sourceBinary,
				Port:           port,
				IdentityFile:   identityFile,
				Parallel:       parallel,
				Stage:          stageOpts,
				EnsureRecovery: ensureRecovery,
				RemoteFactory:  rFactory,
				Output:         cmd.OutOrStdout(),
			})
			if err != nil {
				return err
			}
			defer cleanup()

			if len(outcome.Failed) > 0 {
				return fmt.Errorf("%w: staging failed for %d of %d operators; no approvals submitted: %s", constants.ErrOperatorDeployFailed, len(outcome.Failed), len(hostList)*len(dirs), strings.Join(outcome.Failed, ", "))
			}

			if approve && len(outcome.Deployed) > 0 {
				cmd.Printf("Approving %d operator(s), at most %d coming online at once...\n", len(outcome.Deployed), operatordeploy.ApprovalWindow)
				if err := enrollDeployedOperators(ctx, apiClient, outcome.Deployed, operatordeploy.ApprovalWindow, cmd.OutOrStdout()); err != nil {
					return err
				}
				for _, op := range outcome.Deployed {
					cmd.Printf("  %s:%s  session %s\n", op.Target.Name(), op.Dir, op.SessionID)
				}
			}

			cmd.Println("\nDeployment complete")
			return nil
		},
	}

	cmd.Flags().StringVar(&hosts, "hosts", "", "Comma-separated SSH hosts (required unless --local)")
	cmd.Flags().StringVar(&operatorEndpoint, "operator-endpoint", "", "Gateway address used by deployed Operators (defaults to --endpoint)")
	cmd.Flags().IntVar(&parallel, "parallel", operatordeploy.MaxParallel, fmt.Sprintf("Maximum Operators staged concurrently (1..%d)", operatordeploy.MaxParallel))
	cmd.Flags().IntVarP(&port, "port", "P", 0, "SSH port to connect to on remote hosts")
	cmd.Flags().StringVarP(&identityFile, "identity", "i", "", "SSH identity file (private key)")
	cmd.Flags().BoolVar(&background, "background", false, "Start Operator in background after deployment (requires --endpoint or --operator-endpoint)")
	cmd.Flags().StringVar(&remoteDir, "dest-dir", "~", "Destination directory for binary and isolated Operator runtimes")
	cmd.Flags().StringVar(&remoteDir, "remote-dir", "~", "Alias for --dest-dir")
	cmd.MarkFlagsMutuallyExclusive("dest-dir", "remote-dir")
	cmd.Flags().BoolVar(&local, "local", false, "Deploy on this system without SSH (defaults --dest-dir to .ztd/operators/; requires --dest-dir with --hosts)")
	cmd.Flags().IntVar(&startIndex, "start-index", 1, "First numbered operator directory (1..5000)")
	for _, name := range operatorDeployForwardFlags {
		cmd.Flags().AddFlag(start.Flags().Lookup(name))
	}
	cmd.Flags().IntVar(&count, "count", 1, "Operators to deploy per host, each in its own directory under --dest-dir when greater than 1")
	cmd.Flags().BoolVar(&approve, "approve", false, "Approve the fully staged cohort through a readiness-paced window and wait until it is online (requires --background)")

	return cmd
}

// stagedDecisionTargets resolves only this deployment's IDs against one
// pending snapshot taken after staging, keyed by request ID. Each pending
// request must carry the keys its Operator recorded; otherwise another process
// announced that launch ID and nothing is approved.
func stagedDecisionTargets(client authcmd.APIClient, ops []operatordeploy.DeployedOperator) (map[string]models.PlatformEnrollmentDecisionTarget, error) {
	ids := make(map[string]models.PlatformEnrollmentCSRFingerprints, len(ops))
	for _, op := range ops {
		ids[op.RequestID] = op.Fingerprints
	}
	targets := make(map[string]models.PlatformEnrollmentDecisionTarget, len(ids))
	if len(ids) == 0 {
		return targets, nil
	}
	body, err := client.Get(constants.APIPaths.AuthPlatformEnrollmentPending)
	if err != nil {
		return nil, fmt.Errorf("operator deploy: fetch staged requests: %w", err)
	}
	var pending models.PlatformEnrollmentPendingResponse
	if err := json.Unmarshal(body, &pending); err != nil {
		return nil, fmt.Errorf("operator deploy: decode staged requests: %w", err)
	}
	for _, target := range pending.Requests {
		if want, ok := ids[target.RequestID]; ok {
			if target.Fingerprints.Operator != want.Operator || target.Fingerprints.AuditorKey != want.AuditorKey {
				return nil, fmt.Errorf("%w: enrollment request %s does not carry the keys the Operator generated; another process announced this launch ID", constants.ErrOperatorDeployFailed, target.RequestID)
			}
			targets[target.RequestID] = models.PlatformEnrollmentDecisionTarget{RequestID: target.RequestID, Fingerprints: target.Fingerprints}
			delete(ids, target.RequestID)
		}
	}
	if len(ids) != 0 {
		return nil, fmt.Errorf("operator deploy: %d staged requests are no longer pending: %w", len(ids), constants.ErrPlatformEnrollmentRequestNotFound)
	}
	return targets, nil
}

// operatorReadiness is one Operator's announced command subscription, or the
// reason none was announced.
type operatorReadiness struct {
	index     int
	sessionID string
	err       error
}

// enrollDeployedOperators approves the fully staged cohort in staging order
// through a sliding window and returns once every worker has announced an
// active command subscription. At most window approved workers are awaiting
// readiness at once, and the window is refilled only by readiness events, so
// the Gateway's issuance, bundle delivery, and first-dial work arrives at the
// rate the fleet actually comes online. A refill waits until half the window
// is free (or the rest of the queue fits), which bounds the cohort to about
// 2N/window fingerprint-bound decisions instead of one per worker.
//
// When the Gateway answers a wave with an L3 suspension, the wave is not
// approved: its approval instructions are written to out, and the wave is
// awaited like any other, since its workers can only come online after a human
// approves it. A wave that never comes online fails the deploy at the timeout.
func enrollDeployedOperators(ctx context.Context, client authcmd.APIClient, ops []operatordeploy.DeployedOperator, window int, out io.Writer) error {
	targets, err := stagedDecisionTargets(client, ops)
	if err != nil {
		return err
	}
	onlineTimeout := operatordeploy.OnlineBaseTimeout + time.Duration(len(ops))*operatordeploy.OnlinePerOperator + mcp.ApprovalRequestTTL
	ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
	defer cancel()

	// Buffered for every worker, so no watcher blocks once this returns early.
	ready := make(chan operatorReadiness, len(ops))
	await := func(i int) {
		go func() {
			sessionID, err := ops[i].Watch.AwaitReady(ctx)
			ready <- operatorReadiness{index: i, sessionID: sessionID, err: err}
		}()
	}
	queue := make([]int, len(ops))
	for i := range ops {
		queue[i] = i
	}

	refill := max(window/2, 1)
	approved, inFlight := 0, 0
	for remaining := len(ops); remaining > 0; remaining-- {
		if free := window - inFlight; len(queue) > 0 && (free >= refill || len(queue) <= free) {
			wave := queue[:min(free, len(queue))]
			queue = queue[len(wave):]
			req := models.PlatformEnrollmentBatchDecisionRequest{Decision: models.PlatformEnrollmentDecisionApprove}
			for _, i := range wave {
				req.Requests = append(req.Requests, targets[ops[i].RequestID])
			}
			if _, err := auth.PostPlatformEnrollmentBatchDecision(client, req); err != nil {
				var l3Err *models.PlatformEnrollmentL3RequiredError
				if !errors.As(err, &l3Err) {
					return fmt.Errorf("operator deploy: approve staged cohort (%d of %d approved): %w", approved, len(targets), err)
				}
				if err := auth.WritePlatformEnrollmentSuspension(out, l3Err.Suspension); err != nil {
					return fmt.Errorf("operator deploy: write L3 approval instructions: %w", err)
				}
			} else {
				approved += len(wave)
			}
			inFlight += len(wave)
			for _, i := range wave {
				await(i)
			}
		}

		r := <-ready
		op := &ops[r.index]
		if r.err != nil {
			return fmt.Errorf("%w: %s:%s: %w", constants.ErrOperatorDeployFailed, op.Target.Name(), op.Dir, operatordeploy.ExplainDeployWait(ctx, op.Target, op.Dir, r.err))
		}
		inFlight--
		op.SessionID = r.sessionID
		if err := op.Target.MarkReady(ctx, op.Dir); err != nil {
			return err
		}
	}
	return nil
}

// Reuse start's flag definitions so deploy and start cannot drift in types/defaults.
var operatorDeployForwardFlags = append([]string{
	"capabilities", "inference-ollama-endpoint", "inference-llamacpp-endpoint", "inference-llamacpp-model-root",
	"inference-llamacpp-managed", "inference-engine", "inference-llamacpp-server-bin", "inference-llamacpp-port",
	"inference-keep-alive", "allow-hosted-decision", "decision-model", "decision-only",
	"provider-boundary-observer-id", "provenance-operator-id", "model-storage-root", "model-storage-format",
	"gateway-https-port",
	"heartbeat-interval", "log", "trust-bundle",
	shared.FlagAcceptUnrecoverable,
}, config.LlamaCppTuningFlags...)

// operatorDeployPreflightArgs returns the gateway-preflight arguments that probe
// the same host and HTTPS port the workers will dial.
func operatorDeployPreflightArgs(cmd *cobra.Command, endpoint string) []string {
	args := []string{endpoint}
	if flag := cmd.Flags().Lookup("gateway-https-port"); flag.Changed {
		args = append(args, "--gateway-https-port="+flag.Value.String())
	}
	return args
}

// useDeployGatewayPorts points this CLI's own Gateway calls (link-key minting
// and cohort approval) at the Gateway HTTPS port the workers dial. Deploy's SSH
// --port shadows the root -p flag, so --gateway-https-port is the way to name a
// non-default Gateway port here. An explicit URL endpoint is kept.
func useDeployGatewayPorts(cmd *cobra.Command) {
	endpoint, _ := cmd.Flags().GetString("endpoint")
	host := strings.TrimSpace(endpoint)
	if strings.Contains(host, "://") {
		return
	}
	host, _, err := netutil.SplitEndpoint(host)
	if err != nil {
		return
	}
	if host == "" {
		host = constants.LocalhostHostname
	}
	if flag := cmd.Flags().Lookup("gateway-https-port"); flag.Changed {
		config.SetEndpointOverride(net.JoinHostPort(host, flag.Value.String()))
	}
}

func operatorDeployStartArgs(cmd *cobra.Command) ([]string, error) {
	var args []string
	for _, name := range operatorDeployForwardFlags {
		flag := cmd.Flags().Lookup(name)
		if !flag.Changed {
			continue
		}
		if sv, ok := flag.Value.(pflag.SliceValue); ok {
			for _, item := range sv.GetSlice() {
				args = append(args, "--"+name+"="+item)
			}
			continue
		}
		args = append(args, "--"+name+"="+flag.Value.String())
	}
	heartbeat, _ := cmd.Flags().GetInt("heartbeat-interval")
	if err := validateHeartbeatInterval(heartbeat); err != nil {
		return nil, err
	}
	value, _ := cmd.Flags().GetInt("gateway-https-port")
	if err := operatordeploy.ValidateGatewayPort("gateway-https-port", value); err != nil {
		return nil, err
	}
	return args, nil
}

type deployLinkKeyPool struct {
	mu        sync.Mutex
	client    authcmd.APIClient
	remaining int
	buffered  []string
}

func newDeployLinkKeyPool(client authcmd.APIClient, total int) *deployLinkKeyPool {
	return &deployLinkKeyPool{client: client, remaining: total}
}

func (p *deployLinkKeyPool) Next(_ context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buffered) == 0 {
		batch := min(max(p.remaining, 1), constants.PlatformEnrollmentMaxLiveOperatorRequests)
		respBytes, err := p.client.Post(constants.APIPaths.AuthDeviceLinkKeys, models.DeviceLinkKeyCreateRequest{
			Count: batch,
		})
		if err != nil {
			return "", fmt.Errorf("operator deploy: mint device link keys: %w", err)
		}
		var resp models.DeviceLinkKeyCreateResponse
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			return "", fmt.Errorf("operator deploy: decode device link keys: %w", err)
		}
		if len(resp.Keys) < batch {
			return "", fmt.Errorf("operator deploy: %w: expected %d keys, got %d", constants.ErrDeviceLinkKeyGenerationFailed, batch, len(resp.Keys))
		}
		for _, issued := range resp.Keys {
			if strings.TrimSpace(issued.LinkKey) == "" {
				return "", constants.ErrDeviceLinkKeyGenerationFailed
			}
			p.buffered = append(p.buffered, issued.LinkKey)
		}
		if p.remaining >= batch {
			p.remaining -= batch
		} else {
			p.remaining = 0
		}
	}
	key := p.buffered[0]
	p.buffered = p.buffered[1:]
	return key, nil
}

func validateOperatorDeployFlags(
	cmd *cobra.Command,
	local bool,
	hosts string,
	remoteDir string,
	parallel int,
	count int,
	startIndex int,
	background bool,
	operatorEndpoint string,
	approve bool,
) (effectiveHosts string, workerEndpoint string, err error) {
	if !local && strings.TrimSpace(hosts) == "" {
		return "", "", fmt.Errorf("%w: --hosts or --local is required", constants.ErrMissingRequiredField)
	}

	if local && strings.TrimSpace(hosts) != "" && !cmd.Flags().Changed("dest-dir") && !cmd.Flags().Changed("remote-dir") {
		return "", "", fmt.Errorf("%w: --local with --hosts requires --dest-dir", constants.ErrMissingRequiredField)
	}

	var targets []string
	if local {
		targets = append(targets, "local")
	}
	if hosts != "" {
		for _, raw := range strings.Split(hosts, ",") {
			targets = append(targets, strings.TrimSpace(raw))
		}
	}
	if err := operatordeploy.ValidateHostnames(targets); err != nil {
		return "", "", fmt.Errorf("operator deploy: --hosts: %w", err)
	}
	effectiveHosts = strings.Join(targets, ",")

	if remoteDir == "" || strings.ContainsAny(remoteDir, "\x00\r\n") || (!local && (!operatordeploy.RemoteDirPattern.MatchString(remoteDir) || strings.HasPrefix(remoteDir, "-"))) {
		return "", "", fmt.Errorf("%w: --dest-dir %q must match %s", constants.ErrPathValidation, remoteDir, operatordeploy.RemoteDirPattern)
	}
	if parallel < 1 || parallel > operatordeploy.MaxParallel {
		return "", "", fmt.Errorf("%w: --parallel must be between 1 and %d", constants.ErrMissingRequiredField, operatordeploy.MaxParallel)
	}
	if count < 1 || count > 5000 || startIndex < 1 || startIndex > 5000 || count > 5001-startIndex {
		return "", "", fmt.Errorf("%w: --count and --start-index must select operators within 1..5000", constants.ErrMissingRequiredField)
	}

	endpoint, _ := cmd.Flags().GetString("endpoint")
	endpoint = strings.TrimSpace(endpoint)
	workerEndpoint = strings.TrimSpace(operatorEndpoint)

	hasRemote := false
	for _, h := range strings.Split(effectiveHosts, ",") {
		if operatordeploy.IsRemoteTarget(h) {
			hasRemote = true
			break
		}
	}

	if hasRemote {
		if background {
			if workerEndpoint == "" {
				return "", "", fmt.Errorf("%w: %w: --operator-endpoint is required for remote deployment with --background", constants.ErrMissingRequiredField, constants.ErrOperatorEndpointInvalid)
			}
			if netutil.IsLoopbackEndpoint(workerEndpoint) {
				return "", "", fmt.Errorf("%w: remote deployment requires a non-loopback --operator-endpoint (got %q)", constants.ErrOperatorEndpointInvalid, workerEndpoint)
			}
		} else if workerEndpoint != "" && netutil.IsLoopbackEndpoint(workerEndpoint) {
			return "", "", fmt.Errorf("%w: remote deployment requires a non-loopback --operator-endpoint (got %q)", constants.ErrOperatorEndpointInvalid, workerEndpoint)
		}
	} else {
		if workerEndpoint == "" {
			workerEndpoint = endpoint
		}
	}

	if background && workerEndpoint == "" {
		return "", "", fmt.Errorf("%w: --operator-endpoint or --endpoint is required with --background", constants.ErrMissingRequiredField)
	}
	if background && !operatordeploy.EndpointPattern.MatchString(workerEndpoint) {
		return "", "", fmt.Errorf("%w: Operator endpoint %q must match %s", constants.ErrPathValidation, workerEndpoint, operatordeploy.EndpointPattern)
	}
	if approve && !background {
		return "", "", fmt.Errorf("%w: --approve requires --background", constants.ErrMissingRequiredField)
	}

	return effectiveHosts, workerEndpoint, nil
}
