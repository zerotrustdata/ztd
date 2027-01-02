// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package gateway provides services for gateway mode (operator platform mode).
//
// This package contains mode-specific services that are only used in gateway mode,
// including GatewayModeService (the top-level orchestrator) and CanonicalDBService
// (shared with outbound mode for state root calculation).
//
// For more information on runtime modes, see docs/devs/codemap.md and docs/architecture/gateway.md.
package gateway

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/execution"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway/embedded"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/inference/model_provenance"
	"github.com/zerotrustdata/ztd/internal/services/inference/provider_observer"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/ztdbinaries"
)

// GatewayModeService is the top-level orchestrator for gateway mode (operator).
// It acts as the platform's central persistence and messaging backbone.
// In this mode, the Operator does NOT execute commands or initiate outbound
// connections. It strictly serves inbound requests from platform components.
type GatewayModeService struct {
	cfg      *config.Config
	logger   *slog.Logger
	fileSvc  fs.RuntimeFileService
	doctrine *governance.L1Doctrine
	// serviceCtx is the Start lifecycle context. Pub/sub callbacks dispatched
	// by the broker carry no request context, so they read it from here.
	serviceCtx context.Context

	db                       *CanonicalDBService
	docStore                 *DocumentStoreService
	consensusStore           *ConsensusStoreService
	signerStore              *SignerStoreService
	eventsStore              *storage.LocalFirstEventsStore
	stateRootSvc             *StateRootService
	kvStore                  *KVStoreService
	replayStore              *storage.ReplayStore
	sseStore                 *SSEEventService
	blobStore                *BlobStoreService
	pubsub                   *GatewayWebSocketHandler
	auth                     *AuthService
	pki                      *PKIAuthority
	reg                      *RegistrationService
	passkey                  *PasskeyHandler
	enrollmentTokenSvc       *EnrollmentTokenService
	deviceLinkKeySvc         *DeviceLinkKeyService
	userSvc                  *UserService
	cliSessionSvc            *CLISessionService
	operatorSessionSvc       *OperatorSessionService
	embeddedOperator         *embedded.Service
	embeddedLedger           *storage.GitLedgerService
	webSessionSvc            *WebSessionService
	suspendedTxService       *storage.SuspendedTransactionService
	suspendedStore           storage.SuspendedTransactionStore
	orchestrator             *PasskeyOrchestrator
	mcpGateway               *mcp.GatewayService
	cmdSvc                   *pubsub.OperatorPubSubService
	inferenceProvider        inference.Provider
	llamaCppServer           *inference.LlamaCppServer
	envProc                  governance.EnvelopeProcessor
	platformEnrollmentSvc    *PlatformEnrollmentService
	dispatchSvc              *DispatchService
	inferenceDispatchSvc     *dispatch.DispatchService
	tribunalConsensus        *TribunalConsensusDeliberator
	consensusSigner          ConsensusMemberSigner
	providerObservationCoord *ProviderBoundaryObservationCoordinator
	modelProvenanceCoord     *ModelProvenanceObservationCoordinator
	observeProducer          *ObserveProducerService
	evaluationsPublisher     *EvaluationsChangePublisher
	evalManageSvc            *EvalManageService
	responder                *response.Writer
	scrubbingService         *scrubbing.ScrubbingService
	publicServer             *http.Server
	publicSpectator          *PublicSpectatorRuntime

	handler *HTTPHandler

	extraIPs []net.IP

	mu        sync.Mutex
	running   bool
	ready     bool
	readyCh   chan struct{}
	readyOnce sync.Once
}

// gatewayServiceBuilder constructs a GatewayModeService from configuration.
type gatewayServiceBuilder struct {
	cfg         *config.Config
	logger      *slog.Logger
	fileSvc     fs.RuntimeFileService
	db          *CanonicalDBService
	deliberator mcp.L2ConsensusDeliberator
	cmdSvc      *pubsub.OperatorPubSubService
}

// newGatewayServiceBuilder creates a builder for production use.
func newGatewayServiceBuilder(cfg *config.Config, fileSvc fs.RuntimeFileService, logger *slog.Logger) *gatewayServiceBuilder {
	return &gatewayServiceBuilder{cfg: cfg, logger: logger, fileSvc: fileSvc}
}

// withDB configures an existing database.
func (b *gatewayServiceBuilder) withDB(db *CanonicalDBService) *gatewayServiceBuilder {
	b.db = db
	return b
}

// withDeliberator configures an explicit L2 consensus deliberator.
func (b *gatewayServiceBuilder) withDeliberator(delib mcp.L2ConsensusDeliberator) *gatewayServiceBuilder {
	b.deliberator = delib
	return b
}

// loadDoctrine constructs the Gateway L1 doctrine and attaches
// DataFlowPolicyGuard when --policy-guard is enabled, selecting the configured
// --policy-guard-profile (strict default, or devops) or file-backed --policy-bundle.
func (b *gatewayServiceBuilder) loadDoctrine() (*governance.L1Doctrine, error) {
	doctrine, err := governance.NewL1DoctrineFromDir(b.cfg.Gateway.DoctrineDir)
	if err != nil {
		return nil, fmt.Errorf("gateway: load doctrine: %w", err)
	}
	if b.cfg.Gateway.PolicyGuardEnabled {
		policyGuard, err := governance.NewDataFlowPolicyGuardForConfig(b.cfg.Gateway.PolicyGuardProfile, b.cfg.Gateway.PolicyGuardBundlePath)
		if err != nil {
			return nil, fmt.Errorf("gateway: initialize policy guard: %w", err)
		}
		doctrine.AttachPolicyGuard(policyGuard)
		b.logger.Info("Data-flow policy guard attached",
			"profile", b.cfg.Gateway.PolicyGuardProfile,
			"bundle_path", b.cfg.Gateway.PolicyGuardBundlePath,
			"bundle_version", doctrine.DoctrineBundleVersion(),
			"bundle_digest", policyGuard.PolicyBundleDigest())
	}
	return doctrine, nil
}

// build assembles the GatewayModeService from the builder's configuration.
// SecretManager lifecycle: sm is obtained from CanonicalDBService via
// GetSecretManager() and passed to PKIAuthority, but is not retained on
// GatewayModeService. CanonicalDBService owns the SecretManager lifecycle
// (initialized in initSchema, closed in CanonicalDBService.Close).
func (b *gatewayServiceBuilder) build() (*GatewayModeService, error) {
	// Construction-time I/O runs before Start establishes the lifecycle context.
	ctx := context.Background()
	cfg := b.cfg
	logger := b.logger

	// The embedded Operator's git ledger and history handler are opened inside the
	// command-service block.
	var localEvidence *storage.LocalExecutionEvidence

	// --- DB and pubsub ---
	var db *CanonicalDBService
	var err error
	if b.db != nil {
		db = b.db
	} else {
		ks, ksErr := keystore.Open(b.fileSvc, logger, keystore.Options{Keyring: cfg.Gateway.Keyring})
		if ksErr != nil {
			return nil, fmt.Errorf("gateway: open keystore: %w", ksErr)
		}
		db, err = OpenCanonicalDBServiceWithOptions(logger, ks, b.fileSvc, CanonicalDBOptions{
			AuditRetentionDays: cfg.Gateway.AuditRetentionDays,
		})
		if err != nil {
			return nil, fmt.Errorf("gateway: failed to initialize database: %w", err)
		}
	}

	// Retrieve narrow typed stores once at the assembly boundary. Consumers
	// below receive only the specific store they use; the private aggregate
	// never leaves the persistence package.
	docStore := db.GetDocStore()
	signerStore := db.GetSignerStore()
	consensusStore := db.GetConsensusStore()
	stateRootSvc := db.GetStateRootSvc()
	replayStore := db.GetReplayStore()
	kvStore := db.GetKVStore()
	sseStore := db.GetSSEStore()
	blobStore := db.GetBlobStore()
	eventsStore := db.GetLocalFirstEventsStore()

	wsHandler := NewGatewayWebSocketHandler(logger)

	// The document store reports every Operator status transition it
	// reconciles or is told about to the dashboard push path. Bind it once,
	// before any reader or sweeper can run.
	if err := docStore.BindOperatorStatusObserver(NewOperatorStatusPublisher(docStore, NewSSEEventPublisher(sseStore, wsHandler), logger)); err != nil {
		return nil, fmt.Errorf("gateway: bind operator status observer: %w", err)
	}

	// --- Secret manager ---
	sm := db.GetSecretManager()

	// --- PKI ---
	pki := newPKIAuthority(b.fileSvc, docStore, sm, logger)
	if err := config.ValidateOperatorLeafCertTTL(cfg.Gateway.OperatorLeafCertTTL); err != nil {
		return nil, fmt.Errorf("gateway: operator leaf cert TTL: %w", err)
	}
	pki.operatorLeafTTL = cfg.Gateway.OperatorLeafCertTTL

	// --- Core services ---
	userSvc := NewUserService(docStore, logger)
	approvalsPublisher := NewApprovalsChangePublisher(docStore, userSvc, NewSSEEventPublisher(sseStore, wsHandler), logger)
	res := response.NewWriter(logger)

	var jwksProvider *JWKSProvider
	if cfg.Gateway.JWKSURL != "" {
		jwksProvider = NewJWKSProvider(cfg.Gateway.JWKSURL)
	}

	personaSvc := NewPersonaService(docStore, logger)
	for _, persona := range DefaultPersonaDefinitions() {
		existing, err := personaSvc.GetByID(ctx, persona.ID)
		if err != nil {
			return nil, fmt.Errorf("gateway: failed to check existing persona %s: %w", persona.ID, err)
		}
		if existing == nil {
			if err := personaSvc.CreatePersona(ctx, &persona); err != nil {
				return nil, fmt.Errorf("gateway: failed to create persona %s: %w", persona.ID, err)
			}
		}
	}

	jwtRoleClaim := cfg.Gateway.JWTRoleClaim
	jwtIssuer := cfg.Gateway.JWTIssuer
	jwtAudience := cfg.Gateway.JWTAudience
	auth := NewAuthService(docStore, pki, logger, userSvc, personaSvc, res, jwksProvider, jwtRoleClaim, jwtIssuer, jwtAudience)
	userSvc.SetAuthService(auth)

	// Wire the pubsub receipt relay dependencies: the gateway intercepts
	// operator-published signed EventReceipts on receipts: channels,
	// verifies the receipt signature against the operator's actuator public
	// key (via the SignerStore), records the receipt in the gateway's
	// LocalFirstEventsStore, and fans out the envelope to subscribers.
	wsHandler.SetReceiptRelayDeps(signerStore, eventsStore)

	// Outbound Operators renew their leaf, and refresh their L2 trust, over
	// their own renewal: channel.
	wsHandler.SetCertRenewalService(NewOperatorCertRenewalService(pki, auth, consensusStore, logger))

	cliSessionSvc := NewCLISessionService(docStore, logger)
	operatorSessionSvc, err := NewOperatorSessionService(docStore, eventsStore, logger)
	if err != nil {
		return nil, err
	}
	webSessionSvc := NewWebSessionService(docStore, logger)

	// The in-process embedded Operator substrate is enrolled and bound
	// only by the explicit first-user enrollment act; until then it exists
	// as an unclaimed pending record. Idempotent across restarts.
	embeddedOperator := embedded.New(docStore, operatorSessionSvc)
	if err := embeddedOperator.RegisterPending(ctx); err != nil {
		return nil, err
	}
	// Commit the embedded Operator's runtime configuration before PKI, remote
	// enrollment services, or listeners exist.

	// The embedded Operator executes in its own runtime directory.
	if err := b.fileSvc.MkdirAll(ctx, filepath.Join(constants.OperatorsDirname, constants.EmbeddedOperatorDirname), constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("gateway: create embedded operator working directory: %w", err)
	}
	reg := NewRegistrationService(docStore, kvStore, pki, logger, userSvc, cliSessionSvc, operatorSessionSvc, &cfg.Gateway)
	if err := reg.UpdateOperatorRuntimeConfig(ctx, string(constants.DocIDEmbeddedOperator), &operatorv1.OperatorRuntimeConfig{Capabilities: models.OperatorCapabilitiesToProto(cfg.EffectiveOperatorCapabilities()), LocalDir: cfg.WorkDir, InferenceOllamaEndpoint: cfg.Inference.OllamaEndpoint, InferenceLlamacppEndpoint: cfg.Inference.LlamaCppEndpoint, InferenceLlamacppModelRoot: cfg.Inference.LlamaCppModelRoot, InferenceLlamacppManaged: cfg.Inference.LlamaCppManaged, InferenceEngine: cfg.Inference.Engine, InferenceLlamacppTuning: models.LlamaCppTuningToProto(cfg.Inference.LlamaCppTuning), InferenceKeepAlive: cfg.Inference.KeepAlive, InferenceHostedProviders: cfg.Inference.HostedProviders, ProvenanceOperatorId: cfg.ProvenanceOperator.OperatorID, ProvenanceOperatorModelStorageRoot: cfg.ProvenanceOperator.ModelStorageRoot, ProvenanceOperatorModelStorageFormat: cfg.ProvenanceOperator.ModelStorageFormat, ProviderBoundaryObserverId: cfg.ProviderBoundaryObserver.ObserverID}); err != nil {
		return nil, fmt.Errorf("gateway: embedded runtime config: %w", err)
	}

	// The embedded Operator executes before it is claimed, so the Gateway starts
	// the audit session it owns up front; the claim later supersedes it with the
	// minted operator session.
	if err := eventsStore.StartSession(constants.EmbeddedOperatorBootstrapSessionID, constants.SessionTypeOperator, "Embedded Operator Bootstrap Session", string(constants.DocIDEmbeddedOperator)); err != nil {
		return nil, fmt.Errorf("gateway: start embedded operator bootstrap audit session: %w", err)
	}

	// --- Certificate identity and PKI initialization ---
	extraIPs, extraDNSNames, err := resolveGatewayCertificateIdentity(cfg.Gateway.CertMode, cfg.Gateway.NetworkIdentityFile, b.fileSvc, network.NewDetector(logger), logger)
	if err != nil {
		return nil, err
	}
	if len(extraDNSNames) > 0 {
		if err := pki.InitializePKIWithNames(extraIPs, extraDNSNames); err != nil {
			return nil, fmt.Errorf("gateway: failed to initialize PKI hierarchy: %w", err)
		}
	} else {
		if err := pki.InitializePKI(extraIPs); err != nil {
			return nil, fmt.Errorf("gateway: failed to initialize PKI hierarchy: %w", err)
		}
	}

	deviceLinkKeySvc := NewDeviceLinkKeyService(docStore, pki, logger)

	// --- Passkey ---
	passkeyCfg := &PasskeyConfig{
		RpID:      cfg.Gateway.PasskeyRpID,
		RpName:    cfg.Gateway.PasskeyRpName,
		RpOrigins: cfg.Gateway.PasskeyRpOrigins,
		HTTPSPort: cfg.Gateway.HTTPSPort,
	}
	passkey, err := NewPasskeyService(docStore, userSvc, logger, passkeyCfg)
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to initialize passkey service: %w", err)
	}

	// --- Suspended transaction service (owned by the canonical DB) ---
	suspendedTxService := db.GetSuspendedStore()

	// --- Scrubbing and MCP gateway ---
	// UEI tokens persist encrypted in the canonical KV store, as on the outbound Operator, so every
	// scrubbed value is a reversible UEI token rather than a lossy marker.
	scrubbingConfig := scrubbing.DefaultConfig()
	scrubbingService, err := scrubbing.NewScrubbingService(context.Background(), scrubbingConfig, logger, NewEncryptedKVAdapter(kvStore, db.GetVault()))
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to initialize scrubbing service: %w", err)
	}

	publicBaseURL := cfg.Gateway.PublicBaseURL
	if publicBaseURL == "" {
		publicBaseURL = network.LocalhostHTTPSURL(cfg.Gateway.HTTPSPort)
	}

	doctrine, err := b.loadDoctrine()
	if err != nil {
		return nil, err
	}

	actuatorPriv, actuatorKeyID, err := sm.GetActuatorKey()
	if err != nil {
		return nil, fmt.Errorf("gateway: load actuator signing key: %w", err)
	}
	// The embedded Operator signs receipts with the Gateway's Actuator key;
	// recording it binds that key the way enrollment binds an outbound one.
	if err := reg.RecordEmbeddedActuatorKey(ctx, pqcrypto.EncodePublicKeyHex(actuatorPriv.PublicKey())); err != nil {
		return nil, fmt.Errorf("gateway: embedded actuator key: %w", err)
	}
	auditorPriv, auditorKeyID, err := sm.GetAuditorKey()
	if err != nil {
		return nil, fmt.Errorf("gateway: load auditor signing key: %w", err)
	}
	if err := reg.RecordEmbeddedAuditorKey(ctx, pqcrypto.EncodePublicKeyHex(auditorPriv.PublicKey())); err != nil {
		return nil, fmt.Errorf("gateway: embedded auditor key: %w", err)
	}

	// --- Consensus bootstrap (C2 inverted order: before pubsub and mcpGateway) ---
	// The router reads the binding provider per envelope; its Tribunal vote
	// producer is bound below, once inference dispatch exists. An injected
	// deliberator replaces only the application provider's producer.
	applicationDeliberator := b.deliberator
	if applicationDeliberator == nil {
		applicationDeliberator = consensusStore.NewConsensusAppDeliberatorWithClientFactory(pki.NewConsensusAppHTTPClient)
	}
	consensusRouter := &consensusDeliberatorRouter{store: consensusStore, application: applicationDeliberator}
	var l2Deliberator mcp.L2ConsensusDeliberator = consensusRouter

	// --- Command Service (OperatorPubSubService) ---
	cliVerifier := NewCLISessionVerifier(docStore, pki, logger, userSvc, cliSessionSvc)
	l3Notary := governance.NewGatewayL3Notary(cliVerifier, passkey, logger)
	outboundApproval, err := NewOutboundApprovalService(l3Notary, passkey)
	if err != nil {
		return nil, fmt.Errorf("gateway: outbound approval: %w", err)
	}
	cmdSvc := b.cmdSvc
	var inferenceProvider inference.Provider
	var llamaCppServer *inference.LlamaCppServer
	if cmdSvc == nil {
		platformDeps := &pubsub.PlatformEnrollmentDeps{
			DocStore:         docStore,
			PKI:              pki,
			CLISessions:      cliSessionSvc,
			OperatorSessions: operatorSessionSvc,
			Connections:      wsHandler,
			Posture:          cfg.Gateway.Posture,
		}
		govCore := pubsub.GovernanceCoreDeps{
			ExecutionTarget:   embeddedOperator,
			ReplayStore:       replayStore,
			StateRootProvider: stateRootSvc,
			TransactionAudit:  docStore,
			L3Notary:          l3Notary,
			SignerStore:       signerStore,
			Doctrine:          doctrine,
		}
		embeddedOperatorLogger := logger.With(logging.ComponentKey, logging.ComponentEmbeddedOperator)
		execSvc := execution.NewExecutionService(cfg, embeddedOperatorLogger)
		fileEditSvc, err := execution.NewFileEditService(cfg, embeddedOperatorLogger, b.fileSvc)
		if err != nil {
			return nil, fmt.Errorf("gateway: create file edit service: %w", err)
		}
		// The Gateway always holds an local-first events store once its canonical DB is open,
		// so the embedded Operator's evidence is required, not optional.
		localEvidence, err = storage.OpenLocalExecutionEvidence(storage.LocalExecutionEvidenceConfig{
			FileSvc:     b.fileSvc,
			Vault:       db.GetVault(),
			EventsStore: eventsStore,
			WorkDir:     cfg.WorkDir,
			Logger:      embeddedOperatorLogger,
		})
		if err != nil {
			return nil, fmt.Errorf("gateway: open embedded operator evidence: %w", err)
		}
		loopbackClient := pubsub.NewInProcessPubSubClient(wsHandler, embeddedOperatorLogger)
		results, err := pubsub.NewPubSubResultsService(cfg, embeddedOperatorLogger, loopbackClient, scrubbingService)
		if err != nil {
			return nil, fmt.Errorf("gateway: operator results: %w", err)
		}
		if cfg.Inference.Enabled {
			// A managed llama-server is constructed here and started only in
			// Start: construction spawns nothing.
			if cfg.Inference.LlamaCppManaged {
				llamaCppServer, err = inference.NewLlamaCppServer(cfg.Inference, b.fileSvc, embeddedOperatorLogger)
				if err != nil {
					return nil, fmt.Errorf("gateway: embedded managed llama-server: %w", err)
				}
			}
			inferenceProvider, err = inference.NewProvider(cfg.Inference, llamaCppServer, b.fileSvc, embeddedOperatorLogger)
			if err != nil {
				return nil, fmt.Errorf("gateway: embedded inference provider: %w", err)
			}
		}
		handlers, err := pubsub.NewCapabilityHandlers(cfg, embeddedOperatorLogger, b.fileSvc, scrubbingService, results, inferenceProvider)
		if err != nil {
			return nil, fmt.Errorf("gateway: embedded capability handlers: %w", err)
		}

		govModeDeps := &pubsub.GatewayModeDeps{
			GovernanceCoreDeps:     govCore,
			GovernedDocStore:       docStore,
			ConsensusPolicyStore:   consensusStore,
			FieldReader:            docStore,
			PlatformEnrollmentDeps: platformDeps,
			Posture:                cfg.Gateway.Posture,
		}

		cmdSvc, err = pubsub.NewGatewayOperatorPubSubService(pubsub.GatewayCommandServiceConfig{
			CommandServiceConfig: pubsub.CommandServiceConfig{
				Config:                   cfg,
				ResultsService:           results,
				Inference:                handlers.Inference,
				InferenceAttemptStore:    handlers.InferenceAttemptStore,
				InferenceProvider:        handlers.InferenceProvider,
				InferenceHosted:          handlers.InferenceHosted,
				LlamaCppServer:           llamaCppServer,
				ProviderBoundaryObserver: handlers.ProviderBoundaryObserver,
				ModelProvenanceOperator:  handlers.ModelProvenanceOperator,
				Logger:                   embeddedOperatorLogger,
				Execution:                execSvc,
				FileEdit:                 fileEditSvc,
				FileService:              b.fileSvc,
				PubSubClient:             loopbackClient,
				EventsStore:              eventsStore,
				RuntimeVault:             db.GetVault(),
				Ledger:                   localEvidence.Ledger,
				HistoryHandler:           localEvidence.HistoryHandler,
				Scrubbing:                scrubbingService,
				ActuatorSigningKey:       actuatorPriv,
				ActuatorKeyID:            actuatorKeyID,
				AuditorSigningKey:        auditorPriv,
				AuditorKeyID:             auditorKeyID,
				OperatorDeployLinkKeyIssuer: func(deployCtx context.Context, _ string, count int) ([]string, error) {
					resp, mintErr := deviceLinkKeySvc.Generate(deployCtx, "", constants.DeviceLinkKeyDefaultTTL, count)
					if mintErr != nil {
						return nil, mintErr
					}
					keys := make([]string, 0, len(resp.Keys))
					for _, k := range resp.Keys {
						keys = append(keys, k.LinkKey)
					}
					return keys, nil
				},
			},
			GovDeps: govModeDeps,
		})
		if err != nil {
			return nil, fmt.Errorf("gateway: failed to initialize command service: %w", err)
		}
	}

	// Construct dispatch before MCP so outbound suspension resume can reuse its
	// verified delivery loop without importing gateway from the mcp package.
	suspender, err := mcp.NewEnvelopeSuspender(newNotifyingSuspendedStore(suspendedTxService, approvalsPublisher), eventsStore, cfg.Gateway.Posture, publicBaseURL)
	if err != nil {
		return nil, fmt.Errorf("gateway: dispatch suspender: %w", err)
	}
	dispatchApprovals, err := NewDispatchApprovalCoordinator(suspender)
	if err != nil {
		return nil, fmt.Errorf("gateway: dispatch approvals: %w", err)
	}
	dispatchSvc := NewDispatchService(logger, wsHandler, stateRootSvc, auth, cfg.Gateway.Posture, doctrine, l2Deliberator, signerStore, cmdSvc, dispatchApprovals)
	dispatchSvc.SetDeviceLinkKeyService(deviceLinkKeySvc)

	// --- MCP gateway (C2: concrete cmdSvc, auditLogger, l2Deliberator injected) ---
	var auditLogger mcp.AuditLogger
	if eventsStore != nil {
		auditLogger = pubsub.NewAuditLogger(eventsStore, logger)
	}
	fsGrep, err := execution.NewFsGrepService(cfg.WorkDir, logger)
	if err != nil {
		return nil, fmt.Errorf("gateway: file search service: %w", err)
	}

	mcpGateway, err := mcp.NewGatewayService(mcp.Dependencies{
		Logger:                 logger,
		Responder:              res,
		SuspendedStore:         newNotifyingSuspendedStore(suspendedTxService, approvalsPublisher),
		ScrubbingService:       scrubbingService,
		ThreatScanner:          doctrine,
		MaxPayloadBytes:        cfg.Gateway.MaxPayloadBytes,
		Posture:                cfg.Gateway.Posture,
		A2ADownstreamURL:       cfg.Gateway.A2ADownstreamURL,
		PublicBaseURL:          publicBaseURL,
		EventsStore:            eventsStore,
		EventReceiptQuery:      eventsStore,
		FsGrep:                 fsGrep,
		EnvProc:                cmdSvc,
		OutboundEnvProc:        dispatchSvc,
		OutboundProofPreparer:  outboundApproval,
		PendingDispatchResumer: dispatchApprovals,
		StateRootProvider:      stateRootSvc,
		SigningKey:             actuatorPriv,
		KeyID:                  actuatorKeyID,
		DownstreamURL:          cfg.Gateway.MCPDownstreamURL,
		DownstreamCmd:          cfg.Gateway.MCPDownstreamCmd,
		DownstreamArgs:         cfg.Gateway.MCPDownstreamArgs,
		DBService:              docStore,
		SessionValidator:       auth,
		AuditLogger:            auditLogger,
		L2ConsensusDeliberator: l2Deliberator,
		EmbeddedSession:        embeddedOperator,
	})
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to initialize MCP gateway: %w", err)
	}

	// The command service processes MCP envelopes for the MCP gateway, while the MCP gateway performs verified command-service egress. Complete this unavoidable construction cycle exactly once before either service starts.
	if err := cmdSvc.BindMCPGateway(mcpGateway); err != nil {
		return nil, fmt.Errorf("gateway: bind MCP gateway to command service: %w", err)
	}

	// --- Platform enrollment service (C2: concrete cmdSvc, mcpGateway, embeddedOperator injected) ---
	platformEnrollmentSvc := NewPlatformEnrollmentService(docStore, userSvc, cmdSvc, stateRootSvc, cfg.Gateway.Posture, approvalsPublisher, mcpGateway, embeddedOperator, logger)

	// --- Passkey orchestrator and handler ---
	passkeyOrchestrator, err := NewPasskeyOrchestrator(mcpGateway, newNotifyingSuspendedStore(suspendedTxService, approvalsPublisher), sseStore, wsHandler, logger)
	if err != nil {
		return nil, fmt.Errorf("gateway: failed to initialize passkey orchestrator: %w", err)
	}
	enrollmentTokenSvc := NewEnrollmentTokenService(docStore, logger)
	passkeyHandler := NewPasskeyHandler(PasskeyHandlerDeps{
		Service:            passkey,
		WebSessionSvc:      webSessionSvc,
		EnrollmentTokenSvc: enrollmentTokenSvc,
		OperatorBinder:     reg,
		OperatorClaimer:    embeddedOperator,
		Responder:          res,
		MaxPayload:         cfg.Gateway.MaxPayloadBytes,
		Orchestrator:       passkeyOrchestrator,
		Posture:            cfg.Gateway.Posture,
	})

	// Construct the inference dispatch service around the command dispatch
	// service created above. The inference dispatch service wraps command dispatch
	// service and the registration service through adapters that implement
	// the dispatch package's interfaces, breaking the import cycle. The
	// dispatch service is wired with the L1 doctrine (for envelope L1
	// screening) and the L2 consensus deliberator (for postures that require
	// L2 signatures). Under postures that require L3 proof (ratify, notary),
	// mutation dispatches suspend and wait for a real human decision through
	// the dispatch approval coordinator; the Gateway never mints human proofs.
	inferenceDispatchSvc := dispatch.NewDispatchService(
		&gatewayDispatcherAdapter{svc: dispatchSvc},
		&gatewayOperatorListerAdapter{svc: reg},
		logger,
	)
	tribunalConsensus, err := NewTribunalConsensusDeliberator(consensusStore, db.GetAppPolicyStore(), inferenceDispatchSvc, eventsStore, nil, dispatch.DefaultTransientRetry(), logger)
	if err != nil {
		return nil, fmt.Errorf("gateway: tribunal consensus deliberator: %w", err)
	}
	consensusRouter.tribunal = tribunalConsensus
	ownerOperatorLister := &registrationOwnerOperatorLister{reg: reg, userSvc: userSvc}
	evidenceWindows := NewEvidenceWindowPublisher(docStore, NewSSEEventPublisher(sseStore, wsHandler), logger)
	providerObservationCoord := NewProviderBoundaryObservationCoordinator(dispatchSvc, ownerOperatorLister, wsHandler, nil, nil, logger)
	if windowStore, err := provider_observer.NewWindowStore(b.fileSvc); err == nil {
		providerObservationCoord = NewProviderBoundaryObservationCoordinator(dispatchSvc, ownerOperatorLister, wsHandler, windowStore, evidenceWindows, logger)
		inferenceDispatchSvc.SetProviderObservationNotifier(providerObservationCoord)
	} else {
		logger.Warn("Provider-boundary observation window store unavailable", "error", err)
	}
	var modelProvenanceCoord *ModelProvenanceObservationCoordinator
	if provenanceWindowStore, err := model_provenance.NewWindowStore(b.fileSvc); err == nil {
		modelProvenanceCoord = NewModelProvenanceObservationCoordinator(dispatchSvc, ownerOperatorLister, wsHandler, provenanceWindowStore, evidenceWindows, logger)
		inferenceDispatchSvc.SetProvenanceObservationNotifier(modelProvenanceCoord)
		inferenceDispatchSvc.SetHostedProvenanceRecorder(modelProvenanceCoord)
	} else {
		logger.Warn("Model provenance attestation window store unavailable", "error", err)
	}

	ls := &GatewayModeService{
		cfg:                      cfg,
		logger:                   logger,
		fileSvc:                  b.fileSvc,
		doctrine:                 doctrine,
		db:                       db,
		docStore:                 docStore,
		consensusStore:           consensusStore,
		signerStore:              signerStore,
		eventsStore:              eventsStore,
		stateRootSvc:             stateRootSvc,
		kvStore:                  kvStore,
		replayStore:              replayStore,
		sseStore:                 sseStore,
		blobStore:                blobStore,
		pubsub:                   wsHandler,
		auth:                     auth,
		pki:                      pki,
		reg:                      reg,
		passkey:                  passkeyHandler,
		enrollmentTokenSvc:       enrollmentTokenSvc,
		deviceLinkKeySvc:         deviceLinkKeySvc,
		userSvc:                  userSvc,
		cliSessionSvc:            cliSessionSvc,
		operatorSessionSvc:       operatorSessionSvc,
		embeddedOperator:         embeddedOperator,
		embeddedLedger:           localEvidenceLedger(localEvidence),
		webSessionSvc:            webSessionSvc,
		suspendedTxService:       suspendedTxService,
		suspendedStore:           newNotifyingSuspendedStore(suspendedTxService, approvalsPublisher),
		orchestrator:             passkeyOrchestrator,
		extraIPs:                 extraIPs,
		mcpGateway:               mcpGateway,
		cmdSvc:                   cmdSvc,
		inferenceProvider:        inferenceProvider,
		llamaCppServer:           llamaCppServer,
		envProc:                  cmdSvc,
		platformEnrollmentSvc:    platformEnrollmentSvc,
		dispatchSvc:              dispatchSvc,
		inferenceDispatchSvc:     inferenceDispatchSvc,
		tribunalConsensus:        tribunalConsensus,
		providerObservationCoord: providerObservationCoord,
		modelProvenanceCoord:     modelProvenanceCoord,
		observeProducer:          NewObserveProducerService(docStore, sseStore, wsHandler, b.fileSvc, logger),
		evaluationsPublisher:     NewEvaluationsChangePublisher(docStore, userSvc, NewSSEEventPublisher(sseStore, wsHandler), logger),
		responder:                res,
		scrubbingService:         scrubbingService,
		readyCh:                  make(chan struct{}),
	}

	// Build the HTTP handler and servers now that all dependencies are constructed.
	if err := ls.initHTTPHandler(); err != nil {
		return nil, fmt.Errorf("gateway: initialize HTTP handler: %w", err)
	}

	if cfg.Gateway.EvalExplorerEnabled {
		spectatorCfg := DefaultPublicSpectatorConfig()
		spectatorCfg.PublicMirrorDisabled = !cfg.Gateway.PublicSpectatorEnabled
		if cfg.Gateway.PublicSpectatorPrivateAddr != "" {
			spectatorCfg.PrivateListenAddress = cfg.Gateway.PublicSpectatorPrivateAddr
		}
		if cfg.Gateway.PublicSpectatorPublicAddr != "" {
			spectatorCfg.PublicListenAddress = cfg.Gateway.PublicSpectatorPublicAddr
		}
		if cfg.Gateway.EvalExplorerAddr != "" {
			spectatorCfg.ExplorerListenAddress = cfg.Gateway.EvalExplorerAddr
		}
		if cfg.Gateway.EvalExplorerRoot != "" {
			spectatorCfg.ExplorerRoot = cfg.Gateway.EvalExplorerRoot
		}
		if cfg.Gateway.PublicBaseURL != "" {
			spectatorCfg.PublicBaseURL = cfg.Gateway.PublicBaseURL
		}
		spectatorCfg.TrustedProxyCIDRs = cfg.Gateway.PublicSpectatorTrustedProxyCIDRs
		spectatorCfg.DetailReleaseSeries = cfg.Gateway.PublicSpectatorDetailSeries
		spectatorCfg.AllowContainerBind = cfg.Gateway.PublicSpectatorAllowContainerBind
		spectator, err := NewPublicSpectatorRuntime(spectatorCfg, b.fileSvc, db.GetSecretManager().GetKeystore(), logger)
		if err != nil {
			return nil, fmt.Errorf("gateway: initialize public spectator: %w", err)
		}
		ls.publicSpectator = spectator
		bindTribunalVoteFeed(ls.tribunalConsensus, spectator)
	}

	return ls, nil
}

// NewGatewayModeService creates a new gateway mode service.
func NewGatewayModeService(cfg *config.Config, fileSvc fs.RuntimeFileService, logger *slog.Logger) (*GatewayModeService, error) {
	return newGatewayServiceBuilder(cfg, fileSvc, logger).build()
}

// NewGatewayModeServiceWithDB creates a new gateway mode service with existing DB and optional deliberator.
func NewGatewayModeServiceWithDB(cfg *config.Config, fileSvc fs.RuntimeFileService, logger *slog.Logger, db *CanonicalDBService, deliberators ...any) (*GatewayModeService, error) {
	b := newGatewayServiceBuilder(cfg, fileSvc, logger).withDB(db)
	for _, d := range deliberators {
		if d == nil {
			continue
		}
		if delib, ok := d.(mcp.L2ConsensusDeliberator); ok {
			b = b.withDeliberator(delib)
		}
	}
	return b.build()
}

type networkIdentityDetector interface {
	DetectAll(context.Context) (*network.NetworkIdentity, error)
}

func resolveGatewayCertificateIdentity(certMode, identityFile string, fileSvc fs.RuntimeFileService, detector networkIdentityDetector, logger *slog.Logger) ([]net.IP, []string, error) {
	switch certMode {
	case "localhost":
		return resolveLocalhostCertificateIdentity(detector, logger)
	default:
		return resolveFullCertificateIdentity(identityFile, fileSvc, detector, logger)
	}
}

func resolveLocalhostCertificateIdentity(detector networkIdentityDetector, logger *slog.Logger) ([]net.IP, []string, error) {
	logger.Info("Using localhost-only mode for certificate")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	netIdentity, err := detector.DetectAll(ctx)
	if err != nil {
		logger.Warn("Failed to detect localhost identities, using defaults", "error", err)
		return []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"}, nil
	}

	var extraIPs []net.IP
	for _, ip := range netIdentity.GetAllIPs() {
		if ip.IsLoopback() {
			extraIPs = append(extraIPs, ip)
		}
	}
	return extraIPs, []string{"localhost"}, nil
}

func resolveFullCertificateIdentity(identityFile string, fileSvc fs.RuntimeFileService, detector networkIdentityDetector, logger *slog.Logger) ([]net.IP, []string, error) {
	if identityFile != "" {
		logger.Info("Using pre-detected network identity from file", "file", identityFile)
		relPath, err := fileSvc.RelFromAbs(identityFile)
		if err != nil {
			return nil, nil, fmt.Errorf("gateway: resolve network identity file: %w", err)
		}
		identityData, err := fileSvc.ReadFile(context.Background(), relPath)
		if err != nil {
			return nil, nil, fmt.Errorf("gateway: failed to read network identity file: %w", err)
		}

		var netIdentity network.NetworkIdentity
		if err := json.Unmarshal(identityData, &netIdentity); err != nil {
			return nil, nil, fmt.Errorf("gateway: failed to unmarshal network identity: %w", err)
		}

		extraIPs := netIdentity.GetAllIPs()
		extraDNSNames := netIdentity.GetAllDNSNames()
		logger.Info("Network identity loaded from file for certificate", "dns_names", len(extraDNSNames), "ips", len(extraIPs))
		return extraIPs, extraDNSNames, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	netIdentity, err := detector.DetectAll(ctx)
	if err != nil {
		logger.Warn("Failed to detect full network identity, falling back to basic IP detection", "error", err)
		extraIPs := detectBasicNonLoopbackIPv4Addresses()
		return extraIPs, []string{"localhost"}, nil
	}

	extraIPs := netIdentity.GetAllIPs()
	extraDNSNames := netIdentity.GetAllDNSNames()
	logger.Info("Network identity detected for certificate", "dns_names", len(extraDNSNames), "ips", len(extraIPs))
	return extraIPs, extraDNSNames, nil
}

func detectBasicNonLoopbackIPv4Addresses() []net.IP {
	var extraIPs []net.IP
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			addrs, _ := iface.Addrs()
			for _, addr := range addrs {
				var ip net.IP
				switch v := addr.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip != nil && !ip.IsLoopback() && ip.To4() != nil {
					extraIPs = append(extraIPs, ip)
				}
			}
		}
	}
	return extraIPs
}

// initHTTPHandler is the internal constructor for the HTTP handler and
// servers. Called once by NewGatewayModeService after all dependencies
// are constructed.
func (ls *GatewayModeService) initHTTPHandler() error {
	cfg := ls.cfg
	logger := ls.logger
	pubsub := ls.pubsub
	auth := ls.auth
	pki := ls.pki
	cliSessionSvc := ls.cliSessionSvc
	operatorSessionSvc := ls.operatorSessionSvc
	reg := ls.reg
	passkey := ls.passkey
	userSvc := ls.userSvc

	envProc := ls.envProc
	if envProc == nil && ls.cmdSvc != nil {
		envProc = ls.cmdSvc
	}

	providerObservationDeps := providerObservationControllerDeps(logger, ls.responder, ls.fileSvc)
	providerObservationDeps.ObservationCoordinator = ls.providerObservationCoord
	modelProvenanceDeps := modelProvenanceControllerDeps(logger, ls.responder, ls.fileSvc)
	evalCampaignPublicationSvc, err := NewEvalCampaignPublicationService(ls.docStore, func() *PublicSpectatorRuntime { return ls.publicSpectator })
	if err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	evalOperatorLeaseSvc := NewEvalOperatorLeaseService()
	evalManageSvc, err := NewEvalManageService(EvalManageServiceDeps{
		Cfg:         cfg,
		FileSvc:     ls.fileSvc,
		Logger:      logger,
		TaskChanged: ls.evaluationsPublisher.TaskChanged,
	})
	if err != nil {
		return fmt.Errorf("gateway: initialize eval manage service: %w", err)
	}
	ls.evalManageSvc = evalManageSvc

	ztdReader, err := ztdbinaries.OpenReader(constants.ZtdBinariesDir)
	if err != nil {
		return fmt.Errorf("gateway: initialize ztd-binary reader: %w", err)
	}
	if !ztdReader.HasManifest() {
		if executable, execErr := os.Executable(); execErr == nil {
			adjacentReader, readerErr := ztdbinaries.OpenReader(filepath.Join(filepath.Dir(executable), constants.BinDirname))
			if readerErr == nil && adjacentReader.HasManifest() {
				ztdReader = adjacentReader
			}
		}
	}

	handler, err := newHTTPHandler(HTTPHandlerDependencies{
		Cfg:     cfg,
		Logger:  logger,
		Auth:    auth,
		FileSvc: ls.fileSvc,
		PKIControllerDeps: PKIControllerDeps{
			Cfg:          cfg,
			Logger:       logger,
			PKI:          pki,
			Registration: reg,
			Responder:    ls.responder,
			ZtdReader:    ztdReader,
		},
		AuditControllerDeps: AuditControllerDeps{
			Cfg:            cfg,
			Logger:         logger,
			EventsStore:    ls.eventsStore,
			AuditIngestSvc: NewAuditIngestService(auth, pubsub, logger),
			Responder:      ls.responder,
			Scrubber:       ls.scrubbingService,
		},
		DataControllerDeps: DataControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			DocStore:           ls.docStore,
			BlobStore:          ls.blobStore,
			Pubsub:             pubsub,
			Responder:          ls.responder,
			AuditorKeyProvider: ls.db.GetSecretManager(),
		},
		SignerControllerDeps: SignerControllerDeps{
			Cfg:         cfg,
			Logger:      logger,
			DocStore:    ls.docStore,
			SignerStore: ls.signerStore,
			Responder:   ls.responder,
		},
		BootstrapControllerDeps: BootstrapControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			DocStore:           ls.docStore,
			UserSvc:            userSvc,
			PKI:                pki,
			CLISessionSvc:      cliSessionSvc,
			OperatorSessionSvc: operatorSessionSvc,
			EmbeddedOperator:   ls.embeddedOperator,
			Responder:          ls.responder,
		},
		CLIRecoveryControllerDeps: CLIRecoveryControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			DeviceLinkKeySvc:   ls.deviceLinkKeySvc,
			UserSvc:            userSvc,
			PKI:                pki,
			CLISessionSvc:      cliSessionSvc,
			OperatorSessionSvc: operatorSessionSvc,
			DocStore:           ls.docStore,
			Responder:          ls.responder,
		},
		CLIRotationControllerDeps: CLIRotationControllerDeps{
			Cfg:           cfg,
			Logger:        logger,
			PKI:           pki,
			CLISessionSvc: cliSessionSvc,
			UserSvc:       userSvc,
			Responder:     ls.responder,
		},
		CLIRefreshControllerDeps: CLIRefreshControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			CLISessionSvc:      cliSessionSvc,
			OperatorSessionSvc: operatorSessionSvc,
			Reg:                ls.reg,
			Auth:               ls.auth,
			UserSvc:            userSvc,
			LogoutSvc: NewUserLogoutService(UserLogoutServiceDeps{
				Logger:      logger,
				CLISessions: cliSessionSvc,
				WebSessions: ls.webSessionSvc,
				Reg:         ls.reg,
				PKI:         pki,
			}),
			Responder: ls.responder,
		},
		CLISessionControllerDeps: CLISessionControllerDeps{
			Logger:    logger,
			UserSvc:   userSvc,
			Responder: ls.responder,
		},
		EnrollmentTokenControllerDeps: EnrollmentTokenControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			EnrollmentTokenSvc: ls.enrollmentTokenSvc,
			Responder:          ls.responder,
		},
		DeviceLinkKeyControllerDeps: DeviceLinkKeyControllerDeps{
			Cfg:              cfg,
			Logger:           logger,
			DeviceLinkKeySvc: ls.deviceLinkKeySvc,
			UserSvc:          userSvc,
			Responder:        ls.responder,
		},
		UserControllerDeps: UserControllerDeps{
			Cfg:       cfg,
			Logger:    logger,
			UserSvc:   userSvc,
			Responder: ls.responder,
		},
		WebSessionControllerDeps: WebSessionControllerDeps{
			Logger:      logger,
			DocStore:    ls.docStore,
			Responder:   ls.responder,
			CrossOrigin: len(cfg.Gateway.AllowedOrigins) > 0,
		},
		OperatorControllerDeps: OperatorControllerDeps{
			Cfg:       cfg,
			Logger:    logger,
			Reg:       reg,
			Auth:      auth,
			Dispatch:  ls.dispatchSvc,
			Trust:     ls.consensusStore,
			Responder: ls.responder,
		},
		DispatchControllerDeps: DispatchControllerDeps{
			DispatchSvc: ls.dispatchSvc,
			Responder:   ls.responder,
			Logger:      logger,
		},
		InferenceDispatchControllerDeps: InferenceDispatchControllerDeps{
			DispatchSvc: ls.inferenceDispatchSvc,
			Responder:   ls.responder,
			Logger:      logger,
			MaxPayload:  cfg.Gateway.MaxPayloadBytes,
		},
		TribunalIntentControllerDeps: TribunalIntentControllerDeps{
			CommandDispatchSvc:   ls.dispatchSvc,
			InferenceDispatchSvc: ls.inferenceDispatchSvc,
			Doctrine:             ls.doctrine,
			Responder:            ls.responder,
			Logger:               logger,
			MaxPayload:           cfg.Gateway.MaxPayloadBytes,
		},
		SSEControllerDeps: SSEControllerDeps{
			Cfg:       cfg,
			Logger:    logger,
			DocStore:  ls.docStore,
			KVStore:   ls.kvStore,
			SSEStore:  ls.sseStore,
			Pubsub:    pubsub,
			Auth:      auth,
			Responder: ls.responder,
		},
		HealthControllerDeps: HealthControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			DocStore:           ls.docStore,
			StateRootSvc:       ls.stateRootSvc,
			Responder:          ls.responder,
			IsReady:            ls.IsReady,
			IsGovernanceReady:  ls.IsGovernanceReady,
			ConsensusHealth:    ls.ConsensusHealth,
			PublicMirrorHealth: ls.PublicMirrorHealth,
		},
		GovernanceControllerDeps: GovernanceControllerDeps{
			Cfg:         cfg,
			Logger:      logger,
			Responder:   ls.responder,
			EnvProc:     envProc,
			Deliberator: ls.tribunalConsensus,
			CLISessions: cliSessionSvc,
		},
		MCPControllerDeps: MCPControllerDeps{
			MCPGateway: ls.mcpGateway,
		},
		PubSubControllerDeps: PubSubControllerDeps{
			Handler: pubsub,
		},
		PasskeyControllerDeps: PasskeyControllerDeps{
			Handler: passkey,
		},
		PlatformEnrollmentControllerDeps: PlatformEnrollmentControllerDeps{
			Cfg:              cfg,
			Logger:           logger,
			EnrollSvc:        ls.platformEnrollmentSvc,
			DeviceLinkKeySvc: ls.deviceLinkKeySvc,
			UserSvc:          userSvc,
			Reg:              reg,
			Responder:        ls.responder,
			Consensus:        ls.consensusStore,
			EventsStore:      ls.eventsStore,
		},
		ObserveControllerDeps: ObserveControllerDeps{
			Cfg:              cfg,
			Logger:           logger,
			ObserveSvc:       NewObserveService(ls.docStore, logger),
			DownloadStreamer: ls.GetObserveProducerService(),
			Responder:        ls.responder,
		},
		ObserveProducerControllerDeps: ObserveProducerControllerDeps{
			Cfg:                cfg,
			Logger:             logger,
			ProducerSvc:        ls.GetObserveProducerService(),
			Responder:          ls.responder,
			MaxBodyBytes:       cfg.Gateway.MaxPayloadBytes,
			CampaignProgressed: ls.evaluationsPublisher.CampaignProgressed,
		},
		PublicFeedControllerDeps: PublicFeedControllerDeps{
			Logger:    logger,
			Responder: ls.responder,
			Spectator: func() *PublicSpectatorRuntime { return ls.publicSpectator },
		},
		EvalCampaignPublicationControllerDeps: EvalCampaignPublicationControllerDeps{
			Logger:    logger,
			Responder: ls.responder,
			Service:   evalCampaignPublicationSvc,
		},
		EvalOperatorLeaseControllerDeps: EvalOperatorLeaseControllerDeps{
			Logger:    logger,
			Responder: ls.responder,
			Service:   evalOperatorLeaseSvc,
		},
		EvalManageControllerDeps: EvalManageControllerDeps{
			Cfg:       cfg,
			Logger:    logger,
			ManageSvc: evalManageSvc,
			UserSvc:   userSvc,
			Responder: ls.responder,
		},
		ProviderObservationControllerDeps: providerObservationDeps,
		ModelProvenanceControllerDeps:     modelProvenanceDeps,
	})
	if err != nil {
		return fmt.Errorf("gateway: failed to create HTTP handler: %w", err)
	}
	ls.handler = handler

	// Register in-process handler so the broker delivers heartbeats to the DB.
	pubsub.SetHeartbeatHandler(func(channel string, data []byte) {
		ls.handleHeartbeatPublish(channel, data)
	})

	// A deploy-launched worker's established command subscription is its
	// readiness; announce it to the owner so the deploying CLI need not poll.
	pubsub.SetCommandSubscribedHandler(func(operatorID, sessionID, deploymentID string) {
		if err := ls.docStore.OperatorCommandSubscribed(ls.serviceCtx, operatorID, sessionID, deploymentID); err != nil {
			ls.logger.Warn("operator command subscription not announced",
				"operator_id", operatorID, "deployment_id", deploymentID, "error", err)
		}
	})

	// TLS verification: client certs are accepted and verified when present, but not required.
	// mTLS enforcement for protected routes happens at the application layer via auth.Middleware(),
	// which uses RouteAuthRegistry to classify routes by auth mode (RouteAuthNone, RouteAuthMTLS,
	// RouteAuthWebSession, RouteAuthDual) and enforces the appropriate authentication.
	// Browser clients (console, WebAuthn flows) and Device Link Key enrollments reach public routes
	// over TLS 1.3 without a client cert.
	tlsConfig := pki.TLSConfig()
	tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	listenHost := cfg.Gateway.ListenHost
	if listenHost == "" {
		listenHost = constants.LocalhostIP
	}

	// Single primary HTTPS server: TLS 1.3 / mTLS for all routes (API, Console, enrollment, bootstrap).
	ls.publicServer = &http.Server{
		ErrorLog:          slog.NewLogLogger(ls.logger.With("server", "https").Handler(), slog.LevelError),
		Addr:              net.JoinHostPort(listenHost, strconv.Itoa(cfg.Gateway.HTTPSPort)),
		Handler:           ls.handler,
		TLSConfig:         tlsConfig,
		HTTP2:             &http.HTTP2Config{MaxConcurrentStreams: constants.GatewayHTTP2MaxConcurrentStreams},
		ReadHeaderTimeout: cfg.Gateway.ReadHeaderTimeout,
		ReadTimeout:       cfg.Gateway.ReadTimeout,
		WriteTimeout:      cfg.Gateway.WriteTimeout,
		IdleTimeout:       cfg.Gateway.IdleTimeout,
		MaxHeaderBytes:    cfg.Gateway.MaxHeaderBytes,
	}

	return nil
}

// GetDocStore returns the document store service.
func (ls *GatewayModeService) GetDocStore() *DocumentStoreService {
	return ls.docStore
}

// GetPublicMirror returns the Gateway-owned public mirror, or nil when the
// public spectator is disabled or still verifying its durable store.
func (ls *GatewayModeService) GetPublicMirror() *PublicMirrorServer {
	return ls.publicSpectator.Mirror()
}

// PublicMirrorHealth returns the current verification/serving state of the
// Gateway-owned public mirror stack, or nil when disabled.
func (ls *GatewayModeService) PublicMirrorHealth() *models.HealthPublicMirror {
	return ls.publicSpectator.Health()
}

// WaitPublicSpectatorReady waits until the Gateway-owned public mirror stack
// finishes startup verification or ctx is cancelled.
func (ls *GatewayModeService) WaitPublicSpectatorReady(ctx context.Context) error {
	return ls.publicSpectator.WaitReady(ctx)
}

// GetPKI returns the PKI authority service.
func (ls *GatewayModeService) GetPKI() *PKIAuthority {
	return ls.pki
}

// GetCLISessionService returns the CLI session service.
func (ls *GatewayModeService) GetCLISessionService() *CLISessionService {
	return ls.cliSessionSvc
}

// GetOperatorSessionService returns the operator session service.
func (ls *GatewayModeService) GetOperatorSessionService() *OperatorSessionService {
	return ls.operatorSessionSvc
}

// GetUserService returns the user service.
func (ls *GatewayModeService) GetUserService() *UserService {
	return ls.userSvc
}

// GetRegistrationService returns the registration service.
func (ls *GatewayModeService) GetRegistrationService() *RegistrationService {
	return ls.reg
}

// GetConsensusStore returns the consensus store service.
func (ls *GatewayModeService) GetConsensusStore() *ConsensusStoreService {
	return ls.consensusStore
}

// SetConsensusMemberSigner installs the Gateway host's Tribunal member vote
// signer. The host calls it once, before Start.
func (ls *GatewayModeService) SetConsensusMemberSigner(signer ConsensusMemberSigner) {
	ls.consensusSigner = signer
	ls.tribunalConsensus.signer = signer
}

// SetEvalCatalog installs the allowlisted `ztd eval` command catalog served by
// the eval management API. The host calls it once, before Start.
func (ls *GatewayModeService) SetEvalCatalog(cat models.EvalCommandCatalog) {
	if ls.evalManageSvc != nil {
		ls.evalManageSvc.SetCatalog(cat)
	}
}

// GetSignerStore returns the signer store service.
func (ls *GatewayModeService) GetSignerStore() *SignerStoreService {
	return ls.signerStore
}

// GetLocalFirstEventsStore returns the local-first events store service.
func (ls *GatewayModeService) GetLocalFirstEventsStore() *storage.LocalFirstEventsStore {
	return ls.eventsStore
}

// GetStateRootSvc returns the state root service.
func (ls *GatewayModeService) GetStateRootSvc() *StateRootService {
	return ls.stateRootSvc
}

// GetKVStore returns the key-value store service.
func (ls *GatewayModeService) GetKVStore() *KVStoreService {
	return ls.kvStore
}

// GetReplayStore returns the replay store service.
func (ls *GatewayModeService) GetReplayStore() *storage.ReplayStore {
	return ls.replayStore
}

// GetSecretManager returns the secret manager initialized during database open.
func (ls *GatewayModeService) GetSecretManager() (*SecretManager, error) {
	return ls.db.GetSecretManager(), nil
}

// GetCommandService returns the in-process operator pubsub command service.
func (ls *GatewayModeService) GetCommandService() *pubsub.OperatorPubSubService {
	return ls.cmdSvc
}

// GetPlatformEnrollmentService returns the platform enrollment service
// that owns the owner-approved workload enrollment lifecycle.
func (ls *GatewayModeService) GetPlatformEnrollmentService() *PlatformEnrollmentService {
	return ls.platformEnrollmentSvc
}

// GetDeviceLinkKeyService returns the JIT one-time device link key service.
func (ls *GatewayModeService) GetDeviceLinkKeyService() *DeviceLinkKeyService {
	return ls.deviceLinkKeySvc
}

// GetHTTPHandler returns the HTTP handler. The handler is built during
// NewGatewayModeService construction; this returns nil only if construction
// failed before the handler was initialized.
func (ls *GatewayModeService) GetHTTPHandler() *HTTPHandler {
	return ls.handler
}

// GetMCPGateway returns the MCP gateway service.
func (ls *GatewayModeService) GetMCPGateway() *mcp.GatewayService {
	return ls.mcpGateway
}

// GetDoctrine returns the Gateway's shared L1Doctrine instance (used by both
// L4Warden and MCP receipt taint tracking).
func (ls *GatewayModeService) GetDoctrine() *governance.L1Doctrine {
	return ls.doctrine
}

// GetGatewayWebSocketHandler returns the pub/sub websocket handler.
func (ls *GatewayModeService) GetGatewayWebSocketHandler() *GatewayWebSocketHandler {
	return ls.pubsub
}

// GetDispatchService returns the command dispatch service for sending signed
// commands to operators over the WS pub/sub cmd channel.
func (ls *GatewayModeService) GetDispatchService() *DispatchService {
	return ls.dispatchSvc
}

// GetInferenceDispatchService returns the platform-internal inference
// dispatch service for routing governed inference requests to the Inference
// Node. Platform-internal; not AI-visible.
func (ls *GatewayModeService) GetInferenceDispatchService() *dispatch.DispatchService {
	return ls.inferenceDispatchSvc
}

// GetObserveProducerService returns the observe producer service that
// persists agent and run state projections and emits typed SSE events after
// successful persistence. Activity handlers call this to report state changes
// through the persist-before-publish ordering.
func (ls *GatewayModeService) GetObserveProducerService() *ObserveProducerService {
	return ls.observeProducer
}

// GetHTTPSPort returns the actual HTTPS port the server is listening on.
// After Start(), this reflects the dynamically assigned port when configured as 0.
func (ls *GatewayModeService) GetHTTPSPort() int {
	if ls.publicServer == nil {
		return 0
	}
	_, portStr, _ := net.SplitHostPort(ls.publicServer.Addr)
	port, _ := strconv.Atoi(portStr)
	return port
}

func (ls *GatewayModeService) IsReady() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.ready
}

// Ready returns a channel that is closed once every Gateway server is
// listening. It is closed at most once and stays closed across Stop.
func (ls *GatewayModeService) Ready() <-chan struct{} {
	return ls.readyCh
}

func (ls *GatewayModeService) IsGovernanceReady(ctx context.Context) bool {
	// When L2 is audited rather than enforced, governance is ready as soon as
	// the service is running without requiring a bound consensus.
	if !ls.cfg.Gateway.Posture.RequiresL2() {
		return true
	}
	return ls.ConsensusHealth(ctx).Ready
}

// ConsensusHealth returns the unauthenticated /health summary of the bound L2
// consensus readiness. The member signer is read at call time so a signer
// installed after construction is observed. On a readiness error it logs and
// returns the zero HealthConsensus, which reports not ready.
func (ls *GatewayModeService) ConsensusHealth(ctx context.Context) models.HealthConsensus {
	readiness, err := ls.consensusStore.ConsensusReadiness(ctx, ls.consensusSigner, ls.tribunalConsensus)
	if err != nil {
		ls.logger.Error("Failed to compute consensus readiness", "state", string(constants.ConnectionStateError), "error", err)
		return models.HealthConsensus{}
	}
	return readiness.Summary()
}

// GetGovernanceDeps returns the governance dependencies for transaction verification.
// This enables the in-process OperatorPubSubService to perform fail-closed verification.
// The L3 notary handles both WebAuthn (web sessions) and mTLS (CLI sessions).
func (ls *GatewayModeService) GetGovernanceDeps() *pubsub.GatewayModeDeps {
	cliVerifier := NewCLISessionVerifier(ls.docStore, ls.pki, ls.logger, ls.userSvc, ls.cliSessionSvc)

	l3Notary := governance.NewGatewayL3Notary(cliVerifier, ls.passkey.PasskeyService, ls.logger)
	platformDeps := &pubsub.PlatformEnrollmentDeps{
		DocStore:         ls.docStore,
		PKI:              ls.pki,
		CLISessions:      ls.cliSessionSvc,
		OperatorSessions: ls.operatorSessionSvc,
		Connections:      ls.pubsub,
		Posture:          ls.cfg.Gateway.Posture,
	}

	return &pubsub.GatewayModeDeps{
		GovernanceCoreDeps: pubsub.GovernanceCoreDeps{
			ExecutionTarget:   ls.embeddedOperator,
			ReplayStore:       ls.replayStore,
			StateRootProvider: ls.stateRootSvc,
			TransactionAudit:  ls.docStore,
			L3Notary:          l3Notary,
			SignerStore:       ls.signerStore,
			Doctrine:          ls.doctrine,
		},
		GovernedDocStore:       ls.docStore,
		ConsensusPolicyStore:   ls.consensusStore,
		FieldReader:            ls.docStore,
		PlatformEnrollmentDeps: platformDeps,
		Posture:                ls.cfg.Gateway.Posture,
	}
}

// Start begins serving HTTP/WS requests. Blocks until the context is cancelled
// or the server encounters a fatal error.
func (ls *GatewayModeService) Start(ctx context.Context) error {
	ls.serviceCtx = ctx
	ls.mu.Lock()
	if ls.running {
		ls.mu.Unlock()
		return constants.ErrGatewayAlreadyRunning
	}
	ls.running = true
	ls.mu.Unlock()

	ls.logger.Info("operator Gateway Mode ready",
		"posture", ls.cfg.Gateway.Posture,
		"https_port", ls.cfg.Gateway.HTTPSPort,
		"data_dir", ls.cfg.Gateway.DataDir)

	ls.logger.Info("Gateway server starting", "https_port", ls.cfg.Gateway.HTTPSPort)

	// The managed router starts first so its readiness overlaps startup.
	// closeResources closes it after the provider, so its lifetime is not
	// bound to the serving context.
	if ls.llamaCppServer != nil {
		if err := ls.llamaCppServer.Start(context.WithoutCancel(ctx)); err != nil {
			return fmt.Errorf("gateway: start managed llama-server: %w", err)
		}
	}

	if ls.publicSpectator != nil {
		if err := ls.publicSpectator.StartAsync(ctx); err != nil {
			return fmt.Errorf("gateway: start public spectator: %w", err)
		}
		ls.cfg.Gateway.PublicSpectatorPrivateAddr = ls.publicSpectator.cfg.PrivateListenAddress
		ls.cfg.Gateway.PublicSpectatorPublicAddr = ls.publicSpectator.cfg.PublicListenAddress
		ls.cfg.Gateway.EvalExplorerAddr = ls.publicSpectator.cfg.ExplorerListenAddress
		ls.logger.Info("Public spectator listeners bound; verifying mirror store in background",
			"mirror_private", ls.publicSpectator.cfg.PrivateListenAddress,
			"explorer", ls.publicSpectator.cfg.ExplorerListenAddress,
			"mirror_public", ls.publicSpectator.cfg.PublicListenAddress,
			"public_base_url", ls.publicSpectator.cfg.PublicBaseURL)
	}

	// Start background maintenance for MCP gateway
	go ls.mcpGateway.RunMaintenance(ctx)

	// Start background service certificate renewal loop
	go ls.runServiceCertRenewalLoop(ctx)

	// Start background enrollment token cleanup
	go ls.runEnrollmentTokenCleanup(ctx)

	if ls.embeddedLedger != nil {
		go ls.runLedgerRepackLoop(ctx)
	}

	// Start managed cleanup for platform enrollment (expired lease
	// reconciliation and terminal request retention cleanup).
	ls.platformEnrollmentSvc.StartCleanup(ctx)
	if ls.deviceLinkKeySvc != nil {
		ls.deviceLinkKeySvc.StartCleanup(ctx)
	}

	errChan := make(chan error, 5)
	readyChan := make(chan struct{}, 5)

	// Identify unique servers to start
	uniqueServers := make(map[*http.Server]string)
	if ls.publicServer != nil {
		uniqueServers[ls.publicServer] = "HTTPS"
	}

	startServer := func(s *http.Server, name string) {
		// Use a temporary gateway to signal readiness before blocking on Serve
		ln, err := net.Listen(string(constants.NetworkProtocolTCP), s.Addr)
		if err != nil {
			ls.logger.Error("Failed to listen", "server", name, "addr", s.Addr, "state", string(constants.ConnectionStateError), "error", err)
			errChan <- err
			return
		}

		// Update server Addr if it was dynamic
		if _, port, _ := net.SplitHostPort(s.Addr); port == "0" {
			s.Addr = ln.Addr().String()
		}

		tlsMode := "plain"
		if s.TLSConfig != nil {
			// The Gateway HTTPS listener verifies client certificates when
			// given; route policy, not the handshake, requires mTLS.
			if s.TLSConfig.ClientAuth == tls.RequireAndVerifyClientCert {
				tlsMode = "mTLS"
			} else {
				tlsMode = "TLS"
			}
		}

		ls.logger.Info("Gateway server listening",
			"server", name,
			"addr", s.Addr,
			"tls", tlsMode)

		readyChan <- struct{}{}
		if s.TLSConfig != nil {
			// ServeTLS configures ALPN and HTTP/2 before wrapping the listener.
			// The certificates and client verification policy are already in TLSConfig.
			errChan <- s.ServeTLS(ln, "", "")
		} else {
			errChan <- s.Serve(ln)
		}
	}

	for s, name := range uniqueServers {
		go startServer(s, name)
	}

	// Wait for all unique servers to be ready before marking service as ready
	numServers := len(uniqueServers)
	go func() {
		for i := 0; i < numServers; i++ {
			select {
			case <-readyChan:
			case <-ctx.Done():
				return
			}
		}
		ls.mu.Lock()
		ls.ready = true
		ls.mu.Unlock()
		ls.readyOnce.Do(func() { close(ls.readyCh) })
		ls.logger.Info("operator Gateway Mode fully operational",
			"posture", ls.cfg.Gateway.Posture)
	}()

	// Listen for context cancellation and trigger shutdown
	//nolint:gosec // G118: ctx is already cancelled, need fresh context for shutdown timeout
	go func() {
		<-ctx.Done()
		ls.logger.Info("Context cancelled, initiating server shutdown")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if ls.publicServer != nil {
			if err := ls.publicServer.Shutdown(shutdownCtx); err != nil {
				ls.logger.Error("Failed to shutdown public server", "error", err)
			}
		}
		if ls.publicSpectator != nil {
			if err := ls.publicSpectator.Stop(shutdownCtx); err != nil {
				ls.logger.Error("Failed to shutdown public spectator", "error", err)
			}
		}
	}()

	err := <-errChan
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Stop gracefully shuts down the HTTP server and closes the database.
// Enforces a strict 30-second timeout - if shutdown hangs, the process will
// force-kill itself to prevent zombie processes.
func (ls *GatewayModeService) Stop(ctx context.Context) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	if !ls.running {
		// Even if the service was never started, resources like the
		// database, pub/sub broker, and suspended transaction service are
		// opened during build() and must be closed to avoid leaking
		// goroutines and file handles (especially on Windows where open
		// files cannot be deleted from TempDir).
		ls.closeResources()
		return nil
	}

	ls.logger.Info("Shutting down gateway service...")

	ls.ready = false

	// Enforce strict 30-second timeout for graceful shutdown
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if ls.publicSpectator != nil {
		if err := ls.publicSpectator.Stop(shutdownCtx); err != nil {
			ls.logger.Error("Public spectator shutdown error", "error", err)
		}
	}

	if err := ls.publicServer.Shutdown(shutdownCtx); err != nil {
		if shutdownCtx.Err() == context.DeadlineExceeded {
			ls.logger.Error("HTTPS server shutdown timeout - forcing exit to prevent zombie process")
			return constants.ErrGatewayShutdownTimeout
		}
		ls.logger.Error("HTTPS server shutdown error", "state", string(constants.ConnectionStateError), "error", err)
	}

	ls.closeResources()

	ls.running = false
	ls.logger.Info("Gateway service stopped")
	return nil
}

// closeResources releases all resources allocated during build(): the
// pub/sub broker, suspended transaction service, inference provider, managed
// llama-server, and the canonical database.
// All close methods are idempotent, so this is safe to call even if some
// resources have already been closed.
func (ls *GatewayModeService) closeResources() {
	if ls.evalManageSvc != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		ls.evalManageSvc.Stop(stopCtx)
		stopCancel()
	}
	if ls.providerObservationCoord != nil {
		ls.providerObservationCoord.Stop()
	}
	if ls.modelProvenanceCoord != nil {
		ls.modelProvenanceCoord.Stop()
	}
	if ls.platformEnrollmentSvc != nil {
		ls.platformEnrollmentSvc.StopCleanup()
	}
	if ls.deviceLinkKeySvc != nil {
		ls.deviceLinkKeySvc.StopCleanup()
	}
	if ls.pubsub != nil {
		ls.pubsub.Close()
	}
	if ls.inferenceProvider != nil {
		if err := ls.inferenceProvider.Close(); err != nil {
			ls.logger.Error("Inference provider close error", "error", err)
		}
	}
	if ls.llamaCppServer != nil {
		if err := ls.llamaCppServer.Close(); err != nil {
			ls.logger.Error("Managed llama-server close error", "error", err)
		}
	}
	if ls.db != nil {
		if err := ls.db.Close(); err != nil {
			ls.logger.Error("Database close error", "state", string(constants.ConnectionStateError), "error", err)
		}
	}
	if ls.mcpGateway != nil {
		if err := ls.mcpGateway.Close(); err != nil {
			ls.logger.Error("MCP gateway close error", "state", string(constants.ConnectionStateError), "error", err)
		}
	}
}

// runEnrollmentTokenCleanup periodically removes expired enrollment tokens
// to prevent unbounded growth of the enrollment_tokens collection.
// Runs every 5 minutes, matching the token TTL.
func (ls *GatewayModeService) runEnrollmentTokenCleanup(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ls.handler == nil || ls.handler.enrollmentTokenController == nil || ls.handler.enrollmentTokenController.enrollmentTokenSvc == nil {
				continue
			}
			if err := ls.handler.enrollmentTokenController.enrollmentTokenSvc.CleanupExpiredTokens(ctx); err != nil {
				ls.logger.Warn("Enrollment token cleanup error", "error", err)
			}
		}
	}
}

func localEvidenceLedger(ev *storage.LocalExecutionEvidence) *storage.GitLedgerService {
	if ev == nil {
		return nil
	}
	return ev.Ledger
}

func (ls *GatewayModeService) runLedgerRepackLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if repacked, err := ls.embeddedLedger.RepackIfNeeded(ctx, storage.DefaultLedgerRepackLooseThreshold); err != nil {
				ls.logger.Warn("Ledger repack failed", "error_kind", logging.ErrorKind(err))
			} else if repacked > 0 {
				ls.logger.Info("Repacked ledger repositories", "count", repacked)
			}
		}
	}
}

// runServiceCertRenewalLoop runs a background goroutine that periodically checks
// and renews the service certificate if it is expiring soon.
func (ls *GatewayModeService) runServiceCertRenewalLoop(ctx context.Context) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()

	// Check immediately on startup, but only if the context is still active
	if ctx.Err() != nil {
		return
	}
	if err := ls.renewServiceCertWithIdentity(ctx); err != nil {
		ls.logger.Error("Failed to renew service certificate on startup", "state", string(constants.ConnectionStateError), "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := ls.renewServiceCertWithIdentity(ctx); err != nil {
				ls.logger.Error("Failed to renew service certificate", "state", string(constants.ConnectionStateError), "error", err)
			}
		}
	}
}

// renewServiceCertWithIdentity renews the service certificate with current network identity.
func (ls *GatewayModeService) renewServiceCertWithIdentity(ctx context.Context) error {
	// Detect current network identity
	netDetector := network.NewDetector(ls.logger)
	netIdentity, err := netDetector.DetectAll(ctx)
	if err != nil {
		ls.logger.Warn("Failed to detect network identity for renewal, using cached IPs", "error", err)
		return ls.pki.RenewServiceCert(ls.extraIPs)
	}

	// Use detected identity for renewal
	extraIPs := netIdentity.GetAllIPs()
	extraDNSNames := netIdentity.GetAllDNSNames()
	return ls.pki.RenewServiceCertWithNames(extraIPs, extraDNSNames)
}

// handleHeartbeatPublish processes a heartbeat published to the pub/sub broker,
// recording the Operator's latest_heartbeat_snapshot and Gateway-clock
// last_heartbeat_at as observed-tier telemetry (RecordOperatorHeartbeat), so the
// bound Operator document and state root do not change. Recording last-seen is
// all a heartbeat does: staleness is derived from it at read time
// (deriveOperatorStaleness).
func (ls *GatewayModeService) handleHeartbeatPublish(channel string, data []byte) {
	ctx := ls.serviceCtx
	var env commonv1.GovernanceEnvelope
	if err := protojson.Unmarshal(data, &env); err != nil {
		ls.logger.Warn("heartbeat: failed to decode envelope", "channel", channel, "error", err)
		return
	}
	if env.GetOperatorId() == "" {
		ls.logger.Warn("heartbeat: envelope missing operator_id", "channel", channel)
		return
	}

	heartbeat, err := heartbeatResultFromEnvelope(&env)
	if err != nil {
		ls.logger.Warn("heartbeat: failed to decode result", "operator_id", env.GetOperatorId(), "error", err)
		return
	}

	snapshot, err := marshalHeartbeatSnapshot(heartbeat)
	if err != nil {
		ls.logger.Warn("heartbeat: failed to marshal snapshot", "operator_id", env.GetOperatorId(), "error", err)
		return
	}

	if err := ls.docStore.RecordOperatorHeartbeat(ctx, env.GetOperatorId(), heartbeatUpdate{
		LatestHeartbeatSnapshot: snapshot,
		LastHeartbeatAt:         time.Now().UTC(),
		CurrentHostname:         currentHostnameFromHeartbeat(heartbeat),
	}); err != nil {
		ls.logger.Warn("heartbeat: failed to record telemetry", "operator_id", env.GetOperatorId(), "error", err)
		return
	}

	ls.logger.Debug("heartbeat: operator snapshot updated", "operator_id", env.GetOperatorId(), "channel", channel)
}
