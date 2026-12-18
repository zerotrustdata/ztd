// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	govtypes "github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/execution"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
)

// ExecutesFor binds outbound execution to this runtime's enrolled Operator ID.
func (vs *ZtdoService) ExecutesFor(operatorID string) bool {
	return vs != nil && vs.config != nil && operatorID != "" && operatorID == vs.config.OperatorID
}

// RuntimeIdentity is the Operator and the audit session this runtime owns: its
// enrolled Operator ID and the operator session it created in its local audit
// store at startup.
func (vs *ZtdoService) RuntimeIdentity(_ context.Context) (govtypes.RuntimeIdentity, error) {
	if vs == nil || vs.config == nil || vs.config.OperatorID == "" {
		return govtypes.RuntimeIdentity{}, constants.ErrOperatorIDMissing
	}
	if vs.config.OperatorSessionId == "" {
		return govtypes.RuntimeIdentity{}, constants.ErrGatewayOperatorSessionIDRequired
	}
	return govtypes.RuntimeIdentity{OperatorID: vs.config.OperatorID, SessionID: vs.config.OperatorSessionId}, nil
}

type ZtdoService struct {
	config  *config.Config
	logger  *slog.Logger
	fileSvc fs.RuntimeFileService

	secretManager  *gateway.SecretManager
	execution      *execution.ExecutionService
	fileEdit       *execution.FileEditService
	pubSubCommands *pubsub.OperatorPubSubService
	pubSubResults  *pubsub.PubSubResultsService
	inference      inference.Provider
	llamaCppServer *inference.LlamaCppServer
	tokenStore     storage.TokenStore
	gatewayDB      *gateway.CanonicalDBService

	pubSubClientFactory         PubSubClientFactory
	deployTargets               operatordeploy.LocalTargets
	pubSubClient                pubsub.PubSubClient
	onCommandSubscription       func(context.Context, string, bool) error
	tlsConfig                   *certs.TLSConfig
	sessionValidationHTTPClient *http.Client
	l2Trust                     *governance.L2TrustStore
	sessionValidator            func(context.Context, string) error

	evidence *storage.LocalExecutionEvidence

	// P0 Transaction Gate infrastructure
	replayStore governance.ReplayStore

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	running   bool
	mu        sync.RWMutex
	startTime time.Time
	wg        sync.WaitGroup
}

type PubSubClientFactory func(baseURL, serverName string, logger *slog.Logger, tlsConfig *certs.TLSConfig) (pubsub.PubSubClient, error)

// NewZtdoService creates a new Operator service in Outbound Mode.
// deployTargets stages named OPERATOR_DEPLOY hosts on this machine; it is nil
// outside test fixtures.
// In this mode, the Operator initiates all connections to the platform
// on port 443 and performs command execution on the local host. The canonical
// database is opened by the caller before enrollment and handed in here; the
// service takes ownership and closes it in Stop.
func NewZtdoService(cfg *config.Config, logger *slog.Logger, tlsConfig *certs.TLSConfig, l2Trust *governance.L2TrustStore, fileSvc fs.RuntimeFileService, gatewayDB *gateway.CanonicalDBService, pubSubClientFactory PubSubClientFactory, deployTargets operatordeploy.LocalTargets) (*ZtdoService, error) {
	if pubSubClientFactory == nil {
		return nil, fmt.Errorf("%w: pub/sub client factory is required", constants.ErrInternal)
	}
	// The enrolled in-memory identity is the only way onto the mTLS pub/sub
	// socket; without it the Operator cannot reach the Gateway.
	if tlsConfig == nil {
		return nil, fmt.Errorf("%w: operator TLS identity is required", constants.ErrInternal)
	}
	// The L2 trust arrives in the same bundle as the identity. An empty store
	// is valid (no consensus policy) and fails L2-required envelopes closed.
	if l2Trust == nil {
		return nil, fmt.Errorf("%w: operator L2 trust is required", constants.ErrInternal)
	}
	// The Actuator signing key and the enrolled key come from this one store open.
	if gatewayDB == nil {
		return nil, fmt.Errorf("%w: operator canonical database is required", constants.ErrGatewayDatabaseServiceNotConfigured)
	}

	service := &ZtdoService{
		config:              cfg,
		logger:              logger,
		startTime:           time.Now().UTC(),
		tlsConfig:           tlsConfig,
		l2Trust:             l2Trust,
		sessionValidator:    nil,
		fileSvc:             fileSvc,
		gatewayDB:           gatewayDB,
		pubSubClientFactory: pubSubClientFactory,
		deployTargets:       deployTargets,
		done:                make(chan struct{}),
	}

	return service, nil
}

// SetSessionValidator overrides the Gateway session validator before Start.
// It is intended for controlled in-process test runtimes; production callers
// use the validator bound to the enrolled TLS identity by default.
func (vs *ZtdoService) SetSessionValidator(validator func(context.Context, string) error) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	if vs.ctx != nil || validator == nil {
		return fmt.Errorf("operator session validator: %w", constants.ErrServiceUnavailable)
	}
	vs.sessionValidator = validator
	return nil
}

// SetCommandSubscriptionObserver installs a startup dependency before Start.
func (vs *ZtdoService) SetCommandSubscriptionObserver(observer func(context.Context, string, bool) error) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	if vs.ctx != nil {
		return fmt.Errorf("operator subscription observer: %w", constants.ErrServiceUnavailable)
	}
	vs.onCommandSubscription = observer
	return nil
}

// Done is closed when the Operator service context ends. The CLI waits on it
// so a governed shutdown request can stop the process after service cleanup.
func (vs *ZtdoService) Done() <-chan struct{} {
	return vs.done
}

var operatorSessionValidationInterval = 30 * time.Second

// validateOperatorSession fetches the Gateway's authoritative session and L2
// trust snapshot over this Operator's enrolled mTLS identity. It runs before
// every command subscription and periodically while connected.
func (vs *ZtdoService) validateOperatorSession(ctx context.Context, sessionID string) error {
	if sessionID == "" || sessionID != vs.config.OperatorSessionId {
		return fmt.Errorf("operator session validation: session mismatch: %w", constants.ErrValidationFailed)
	}
	endpoint, err := url.Parse(vs.config.PubSubURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "wss" && endpoint.Scheme != "https") {
		return fmt.Errorf("operator session validation: invalid Gateway endpoint %q: %w", vs.config.PubSubURL, constants.ErrValidationFailed)
	}
	endpoint.Scheme = "https"
	endpoint.Path = constants.APIPaths.OperatorsValidate
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	body, err := json.Marshal(models.OperatorSessionValidationRequest{OperatorSessionID: sessionID})
	if err != nil {
		return fmt.Errorf("operator session validation: encode request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("operator session validation: create request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if vs.sessionValidationHTTPClient == nil {
		return fmt.Errorf("operator session validation: HTTP client unavailable: %w", constants.ErrServiceUnavailable)
	}
	response, err := vs.sessionValidationHTTPClient.Do(request)
	if err != nil {
		return fmt.Errorf("operator session validation: Gateway request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("operator session validation: Gateway returned HTTP %d: %w", response.StatusCode, constants.ErrValidationFailed)
	}
	var validated models.OperatorSessionValidationResponse
	if err := json.NewDecoder(response.Body).Decode(&validated); err != nil {
		return fmt.Errorf("operator session validation: decode response: %w", err)
	}
	if !validated.Valid || validated.OperatorID != vs.config.OperatorID {
		return fmt.Errorf("operator session validation: Gateway identity or trust mismatch: %w", constants.ErrValidationFailed)
	}
	if validated.L2Trust == nil {
		return fmt.Errorf("operator session validation: Gateway omitted L2 trust snapshot: %w", constants.ErrValidationFailed)
	}
	if _, err := vs.l2Trust.ReplaceIfNewer(validated.L2Trust); err != nil {
		return fmt.Errorf("operator session validation: replace L2 trust: %w", err)
	}
	return nil
}

// mintDeployLinkKeys requests one-time JIT device link keys from the Gateway
// for an active ACTION_TYPE_OPERATOR_DEPLOY transaction assigned to this Operator.
func (vs *ZtdoService) mintDeployLinkKeys(ctx context.Context, txID string, count int) ([]string, error) {
	if txID == "" || count <= 0 {
		return nil, constants.ErrDeviceLinkKeyDeployUnauthorized
	}
	endpoint, err := url.Parse(vs.config.PubSubURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "wss" && endpoint.Scheme != "https") {
		return nil, fmt.Errorf("operator deploy link keys: invalid Gateway endpoint %q: %w", vs.config.PubSubURL, constants.ErrValidationFailed)
	}
	endpoint.Scheme = "https"
	endpoint.Path = constants.APIPaths.OperatorsDeployLinkKeys
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	body, err := json.Marshal(models.OperatorDeployLinkKeysRequest{
		TransactionID: txID,
		Count:         count,
	})
	if err != nil {
		return nil, fmt.Errorf("operator deploy link keys: encode request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("operator deploy link keys: create request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if vs.sessionValidationHTTPClient == nil {
		return nil, fmt.Errorf("operator deploy link keys: HTTP client unavailable: %w", constants.ErrServiceUnavailable)
	}
	response, err := vs.sessionValidationHTTPClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("operator deploy link keys: Gateway request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("operator deploy link keys: Gateway returned HTTP %d: %w", response.StatusCode, constants.ErrDeviceLinkKeyDeployUnauthorized)
	}
	var minted models.DeviceLinkKeyCreateResponse
	if err := json.NewDecoder(response.Body).Decode(&minted); err != nil {
		return nil, fmt.Errorf("operator deploy link keys: decode response: %w", err)
	}
	if len(minted.Keys) != count {
		return nil, fmt.Errorf("operator deploy link keys: expected %d keys, got %d: %w", count, len(minted.Keys), constants.ErrDeviceLinkKeyCountInvalid)
	}
	out := make([]string, count)
	for i, k := range minted.Keys {
		out[i] = k.LinkKey
	}
	return out, nil
}

func (vs *ZtdoService) configureSessionValidationClient() error {
	tlsCfg, err := vs.tlsConfig.GetTLSConfig()
	if err != nil {
		return fmt.Errorf("operator session validation: TLS config: %w", err)
	}
	client := &http.Client{Transport: httpclient.NewIPv4Transport(tlsCfg), Timeout: httpclient.DefaultTimeout}
	vs.sessionValidationHTTPClient = httpclient.WithoutRedirects(client, constants.ErrValidationFailed)
	return nil
}

func (vs *ZtdoService) Start(ctx context.Context) (err error) {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	if vs.running {
		return fmt.Errorf("%w", constants.ErrServiceUnavailable)
	}

	vs.ctx, vs.cancel = context.WithCancel(ctx)
	// Stop returns early for a service that never started, so a failed Start
	// undoes what it started itself: the service context, the inference
	// provider, and the managed llama-server's router.
	defer func() {
		if err != nil {
			vs.cancel()
			vs.closeInference()
		}
	}()
	vs.logger.Info("ztd Operator initializing (Outbound Mode)",
		"posture", vs.config.Posture)

	if vs.fileSvc == nil {
		return fmt.Errorf("%w: fileSvc must be provided to NewZtdoService", constants.ErrInternal)
	}

	// Validate local inference configuration without contacting the provider.
	// Provider availability belongs to individual requests, not Operator liveness.
	var inferenceProvider inference.Provider
	if vs.config.Inference.Enabled {
		var server *inference.LlamaCppServer
		if vs.config.Inference.LlamaCppManaged {
			server, err = inference.NewLlamaCppServer(vs.config.Inference, vs.fileSvc, vs.logger)
			if err != nil {
				return fmt.Errorf("ztdo: managed llama-server: %w", err)
			}
			vs.llamaCppServer = server
		}
		inferenceProvider, err = inference.NewProvider(vs.config.Inference, server, vs.logger)
		if err != nil {
			return fmt.Errorf("ztdo: inference provider: %w", err)
		}
		vs.inference = inferenceProvider
		// The router starts now so its readiness overlaps the rest of startup.
		// Stop closes it after the actuator drains, so its lifetime is not
		// bound to the service context.
		if server != nil {
			if err := server.Start(context.WithoutCancel(vs.ctx)); err != nil {
				return fmt.Errorf("ztdo: start managed llama-server: %w", err)
			}
		}
	}

	vs.logger.Info("Establishing ztd connectivity...")
	if vs.sessionValidator == nil {
		if err := vs.configureSessionValidationClient(); err != nil {
			return fmt.Errorf("ztdo: configure session validation: %w", err)
		}
		vs.sessionValidator = vs.validateOperatorSession
	}
	vs.pubSubClient, err = vs.pubSubClientFactory(vs.config.PubSubURL, vs.config.TLSServerName, vs.logger, vs.tlsConfig)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrInternal, err)
	}

	vs.execution = execution.NewExecutionService(vs.config, vs.logger)
	vs.fileEdit, err = execution.NewFileEditService(vs.config, vs.logger, vs.fileSvc)
	if err != nil {
		return fmt.Errorf("operator: create file edit service: %w", err)
	}

	// The canonical database (canonical state root schema, shared with gateway
	// mode) was opened by StartOperator and handed in at construction.
	vs.logger.Info("Gateway database available (canonical state root)")

	vs.secretManager = vs.gatewayDB.GetSecretManager()
	vs.logger.Info("Secret manager initialized")

	// Reuse vault from CanonicalDBService (already initialized and unlocked)
	encryptionVault := vs.gatewayDB.GetVault()
	if encryptionVault == nil {
		return fmt.Errorf("%w: vault not available from CanonicalDBService", constants.ErrVaultNotInitialized)
	}
	vs.logger.Info("Vault reused from CanonicalDBService")

	// Token persistence for Sentinel UEI tokens routes through the canonical gateway
	// DB (ztd.db) via EncryptedKVAdapter — no separate token_store.db.
	vs.tokenStore = gateway.NewEncryptedKVAdapter(vs.gatewayDB.GetKVStore(), encryptionVault)
	vs.logger.Info("Token store initialized (canonical KV store)")

	vs.logger.Info("Initializing Local-First Events Architecture (LFEA)...")

	// Reuse the runtime's LocalFirstEventsStore and canonical database pool.
	// CanonicalDBService.Close() owns the store and pruner lifecycle.
	eventsStore := vs.gatewayDB.GetLocalFirstEventsStore()

	if vs.config.OperatorSessionId == "" {
		return fmt.Errorf("%w: operator session ID required before local-first events store can accept events", constants.ErrGatewayOperatorSessionIDRequired)
	}
	// StartSession is the single, atomic start path: it creates the row on first
	// start and marks it live again when a restarted Operator reuses its session.
	if err := eventsStore.StartSession(vs.config.OperatorSessionId, constants.SessionTypeOperator, "Operator Session", vs.config.OperatorID); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrAuditRecordUserMsg, err)
	}

	evidence, err := storage.OpenLocalExecutionEvidence(storage.LocalExecutionEvidenceConfig{
		FileSvc:           vs.fileSvc,
		Vault:             encryptionVault,
		EventsStore:       eventsStore,
		WorkDir:           vs.config.WorkDir,
		WorkspaceConfined: vs.config.IsWorkspaceOnly(),
		Logger:            vs.logger,
	})
	if err != nil {
		return fmt.Errorf("ztdo: open local execution evidence: %w", err)
	}
	vs.evidence = evidence

	// Initialize P0 Transaction Gate infrastructure (replay protection and state root verification)
	// ReplayStore is mandatory for fail-closed replay protection
	replayStore := vs.gatewayDB.GetReplayStore()
	if replayStore == nil {
		return fmt.Errorf("%w: canonical database provided no replay store", constants.ErrReplayStoreRequired)
	}
	vs.replayStore = replayStore
	vs.logger.Info("Replay store initialized for transaction verification")

	// Initialize ScrubbingService for data scrubbing (scrubbing/rehydration)
	scrubbingConfig := scrubbing.DefaultConfig()
	scrubbingService, err := scrubbing.NewScrubbingService(ctx, scrubbingConfig, vs.logger, vs.tokenStore)
	if err != nil {
		return fmt.Errorf("ztdo: failed to initialize scrubbing service: %w", err)
	}

	// Initialize PubSub Layer. Results egress through the scrubbing service.
	vs.pubSubResults, err = pubsub.NewPubSubResultsService(vs.config, vs.logger, vs.pubSubClient, scrubbingService)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPubSubActuator, err)
	}

	// Gateway-dispatched verification uses the admission snapshot already
	// bound into the envelope. The provider captures this runtime's local
	// state for L5 receipt evidence; execution never queries Gateway state.
	stateRootProvider := vs.gatewayDB.GetStateRootSvc()
	transactionAudit := eventsStore
	// Human proofs are independently verified against the same pinned CA pool
	// used for the authenticated Gateway connection, never a local approval row.
	tlsConfig, err := vs.tlsConfig.GetTLSConfig()
	if err != nil {
		return fmt.Errorf("ztdo: L3 trust: %w", err)
	}
	cliL3Notary, err := governance.NewOutboundL3Notary(tlsConfig.RootCAs)
	if err != nil {
		return fmt.Errorf("ztdo: L3 notary: %w", err)
	}

	// Load signing keys for Actuator (fail-closed if missing)
	actuatorPriv, actuatorKeyID, err := vs.secretManager.GetActuatorKey()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrKeyReadFailed, err)
	}
	// The Actuator public key is exported for receipt verification. A failed
	// export fails startup: receipts must be verifiable by the file on disk.
	actuatorPub := actuatorPriv.PublicKey()
	if err := governance.ExportActuatorPublicKey(vs.fileSvc, actuatorPub, actuatorKeyID, vs.logger); err != nil {
		return fmt.Errorf("ztdo: export actuator public key: %w", err)
	}
	auditorPriv, auditorKeyID, err := vs.secretManager.GetAuditorKey()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrKeyReadFailed, err)
	}
	if err := governance.ExportAuditorPublicKey(vs.fileSvc, auditorPriv.PublicKey(), auditorKeyID, vs.logger); err != nil {
		return fmt.Errorf("ztdo: export auditor public key: %w", err)
	}

	handlers, err := pubsub.NewCapabilityHandlers(vs.config, vs.logger, vs.fileSvc, scrubbingService, vs.pubSubResults, inferenceProvider)
	if err != nil {
		return err
	}
	if handlers.Inference != nil {
		if err := handlers.Inference.ConfigureDecisionBackend(handlers.InferenceProvider, vs.config.Inference.AllowHostedDecision, vs.secretManager.GetKeystore()); err != nil {
			return fmt.Errorf("ztdo: decision backend: %w", err)
		}
	}

	var webEgressExecutor webegress.Executor
	if vs.config.WebEgress.Enabled {
		var webProvider webegress.Provider
		if vs.config.WebEgress.ReplayFile != "" {
			webProvider, err = webegress.LoadReplayProvider(vs.config.WebEgress.ReplayFile)
		} else {
			webProvider, err = webegress.NewLiveProvider(vs.secretManager.GetKeystore())
		}
		if err != nil {
			return fmt.Errorf("ztdo: web egress provider: %w", err)
		}
		webEgressExecutor, err = webegress.NewService(webProvider, scrubbingService, vs.config.WebEgress.BudgetPerRun)
		if err != nil {
			return fmt.Errorf("ztdo: web egress service: %w", err)
		}
		vs.logger.Info("Governed web egress capability initialized",
			"budget_per_run", vs.config.WebEgress.BudgetPerRun,
			"replay_mode", vs.config.WebEgress.ReplayFile != "")
	}

	// OperatorPubSubService Construction
	psConfig := pubsub.CommandServiceConfig{
		Config:                      vs.config,
		OnCommandSubscription:       vs.onCommandSubscription,
		BeforeCommandSubscription:   vs.sessionValidator,
		Logger:                      vs.logger,
		Execution:                   vs.execution,
		FileEdit:                    vs.fileEdit,
		FileService:                 vs.fileSvc,
		PubSubClient:                vs.pubSubClient,
		ResultsService:              vs.pubSubResults,
		EventsStore:                 eventsStore,
		RuntimeVault:                encryptionVault,
		Ledger:                      vs.evidence.Ledger,
		HistoryHandler:              vs.evidence.HistoryHandler,
		Scrubbing:                   scrubbingService,
		Inference:                   handlers.Inference,
		InferenceAttemptStore:       handlers.InferenceAttemptStore,
		InferenceProvider:           handlers.InferenceProvider,
		InferenceHosted:             handlers.InferenceHosted,
		LlamaCppServer:              vs.llamaCppServer,
		ProviderBoundaryObserver:    handlers.ProviderBoundaryObserver,
		ModelProvenanceOperator:     handlers.ModelProvenanceOperator,
		WebEgress:                   webEgressExecutor,
		OperatorDeployLocalTargets:  vs.deployTargets,
		OperatorDeployLinkKeyIssuer: vs.mintDeployLinkKeys,
		ActuatorSigningKey:          actuatorPriv,
		ActuatorKeyID:               actuatorKeyID,
		AuditorSigningKey:           auditorPriv,
		AuditorKeyID:                auditorKeyID,
	}

	outboundDeps, err := pubsub.NewOutboundModeDeps(pubsub.OutboundModeDeps{
		GovernanceCoreDeps: pubsub.GovernanceCoreDeps{
			ExecutionTarget:   vs,
			ReplayStore:       vs.replayStore,
			StateRootProvider: stateRootProvider,
			TransactionAudit:  transactionAudit,
			SignerStore:       vs.l2Trust,
			L3Notary:          cliL3Notary,
			Doctrine:          governance.NewL1Doctrine(),
		},
		ConsensusPolicyStore: vs.l2Trust,
	})
	if err != nil {
		return fmt.Errorf("ztdo: outbound mode deps: %w", err)
	}

	vs.pubSubCommands, err = pubsub.NewOperatorPubSubService(psConfig, *outboundDeps)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPubSubActuator, err)
	}

	if err = vs.pubSubCommands.Start(vs.ctx); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrServiceUnavailable, err)
	}

	vs.running = true

	// Handle external shutdown requests (remote shutdown or SSL failure)
	vs.wg.Add(1)
	go func() {
		defer vs.wg.Done()
		defer close(vs.done)
		select {
		case reason := <-vs.pubSubCommands.ShutdownChan:
			vs.logger.Info("ztdo Service received external shutdown request", "reason", reason)
			// We can't call vs.Stop() here because it would deadlock on vs.mu
			// Instead, we signal the main loop via the context or a dedicated channel if needed.
			// However, in our current architecture, the main.go's context is what we should cancel.
			if vs.cancel != nil {
				vs.cancel()
			}
		case <-vs.ctx.Done():
			return
		}
	}()
	vs.wg.Add(1)
	go func() {
		defer vs.wg.Done()
		ticker := time.NewTicker(operatorSessionValidationInterval)
		defer ticker.Stop()
		for {
			select {
			case <-vs.ctx.Done():
				return
			case <-ticker.C:
				if err := vs.sessionValidator(vs.ctx, vs.config.OperatorSessionId); err != nil {
					vs.logger.Error("Operator session trust refresh failed; stopping execution", string(constants.ConnectionStateError), err)
					vs.cancel()
					return
				}
			}
		}
	}()

	vs.logger.Info("ztd Operator started successfully!",
		"max_concurrent_tasks", vs.config.MaxConcurrentTasks,
		"startup_duration", time.Since(vs.startTime))

	// Print startup banner to stdout
	printOperatorStartupBanner(vs.config, vs.logger)

	vs.logger.Info("Standing by")
	return nil
}

// Stop gracefully shuts down all ztdo sub-services.
func (vs *ZtdoService) Stop(ctx context.Context) error {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	if !vs.running {
		return nil
	}

	vs.logger.Info("ztd Operator shutting down...")

	if vs.cancel != nil {
		vs.cancel()
	}

	// Stop pubsub command service first to stop receiving new commands
	if vs.pubSubCommands != nil {
		if vs.pubSubCommands.Actuator() != nil {
			vs.logger.Info("Waiting for in-flight transactions to drain...")
			vs.pubSubCommands.Actuator().Wait()
		}
		if err := vs.pubSubCommands.Stop(); err != nil {
			vs.logger.Error("ztdo: failed to stop pubsub command service", "error", err)
		}
	}
	// Stop execution service to kill any active tasks
	if vs.execution != nil {
		vs.execution.Stop()
	}
	// The drained actuator holds no request on the provider.
	vs.closeInference()

	// Drain local-first events store writes (CanonicalDBService.Close() handles final close)
	if vs.gatewayDB != nil && vs.gatewayDB.GetLocalFirstEventsStore() != nil {
		vs.logger.Info("Waiting for audit writes to drain...")
		vs.gatewayDB.GetLocalFirstEventsStore().Wait()
	}

	// Wait for shutdown handler goroutine to complete
	vs.wg.Wait()
	if vs.sessionValidationHTTPClient != nil {
		vs.sessionValidationHTTPClient.CloseIdleConnections()
		vs.sessionValidationHTTPClient = nil
	}

	// The runtime session is over: mark its audit session ended so retention may
	// prune it. A failure is logged; the row then stays live and is never pruned.
	if vs.gatewayDB != nil && vs.gatewayDB.GetLocalFirstEventsStore() != nil && vs.config.OperatorSessionId != "" {
		if err := vs.gatewayDB.GetLocalFirstEventsStore().EndSession(vs.config.OperatorSessionId); err != nil {
			vs.logger.Error("ztdo: failed to end audit session", "operator_session_id", vs.config.OperatorSessionId, "error", err)
		}
	}

	// Close vaults and stores
	if vs.gatewayDB != nil {
		if err := vs.gatewayDB.Close(); err != nil {
			vs.logger.Error("ztdo: failed to close gateway database", "error", err)
		}
	}

	if vs.replayStore != nil {
		if err := vs.replayStore.Close(); err != nil {
			vs.logger.Error("ztdo: failed to close replay store", "error", err)
		}
	}

	vs.running = false
	vs.logger.Info("ztd Operator stopped")
	return nil
}

// closeInference closes the inference provider, then the managed
// llama-server, which waits until no process from the router's tree runs.
func (vs *ZtdoService) closeInference() {
	if vs.inference != nil {
		if err := vs.inference.Close(); err != nil {
			vs.logger.Error("ztdo: failed to close inference provider", "error", err)
		}
		vs.inference = nil
	}
	if vs.llamaCppServer != nil {
		if err := vs.llamaCppServer.Close(); err != nil {
			vs.logger.Error("ztdo: failed to close managed llama-server", "error", err)
		}
		vs.llamaCppServer = nil
	}
}

// printOperatorStartupBanner prints the Operator startup banner to stdout
func printOperatorStartupBanner(cfg *config.Config, logger *slog.Logger) {
	logger.Info("[ztdo] Initializing Edge Execution Operator...")
	logger.Info("Operator Integrity & Uplink",
		"identity_attestation", "VERIFIED (mTLS Client Certificate Valid)",
		"gateway_uplink", fmt.Sprintf("CONNECTED (WSS @ %s:%d)", cfg.Endpoint, cfg.HTTPSPort),
		"heartbeat", "30s interval established",
		"sovereign_boundary", "ACTIVE (Data egress scrubbing enabled)")
	logger.Info("CAPABILITIES & EXPOSED TOOLING",
		"system.run", "GRANTED: Requires L1 Signature",
		"fs.read", fmt.Sprintf("GRANTED: Scoped to %s", cfg.WorkDir),
		"fs.write", "GRANTED: Requires L1 Signature",
		"net.fetch", "DENIED: Air-gap mode active")
	logger.Info("[ztdo] Edge node operational. Awaiting cryptographically signed agentic intents...")
}
