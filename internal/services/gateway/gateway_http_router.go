// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"net/http"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/gateway/console"
	"github.com/zerotrustdata/ztd/internal/services/gateway/docs"
)

func (h *HTTPHandler) buildPublicRouter() http.Handler {
	mux := http.NewServeMux()

	// Health endpoint (full health check: platform_settings + state root)
	mux.HandleFunc(constants.APIPaths.Health, h.healthController.handleHealth)

	// State endpoint (for envelope state root binding)
	mux.HandleFunc(constants.APIPaths.State, h.healthController.handleState)

	// Swagger UI documentation
	mux.HandleFunc(constants.SwaggerUIPath, handleSwaggerUI)
	mux.HandleFunc(constants.SwaggerUIPath+"index.html", handleSwaggerUI)
	mux.HandleFunc(constants.SwaggerDocPath, handleSwaggerDoc)

	// Bootstrap routes (CA discovery and platform binary downloads) on HTTPS
	mux.HandleFunc(constants.APIPaths.WellKnownPKICABundle, h.pkiController.handlePKICABundle)
	mux.HandleFunc(constants.APIPaths.WellKnownPKIFingerprint, h.pkiController.handlePKIFingerprint)
	mux.HandleFunc(constants.APIPaths.WellKnownBinPrefix, h.pkiController.handleZtdBinaryDownload)
	mux.HandleFunc(constants.APIPaths.PKICRL, h.pkiController.handlePKIRevocationBundle)
	mux.Handle(constants.APIPaths.DataBlobs, http.HandlerFunc(h.dataController.handleBlob))

	// Console SPA and standalone browser SDK (public, no auth required)
	consoleHandler, err := console.Handler()
	if err != nil {
		h.logger.Error("failed to initialize console handler", "error", err)
	} else {
		mux.Handle(constants.APIPaths.ConsolePrefix, http.StripPrefix(strings.TrimSuffix(constants.APIPaths.ConsolePrefix, "/"), consoleHandler))
	}
	clientJSHandler, err := console.ClientJSHandler()
	if err != nil {
		h.logger.Error("failed to initialize browser client SDK handler", "error", err)
	} else {
		mux.Handle(constants.APIPaths.WellKnownClientJS, clientJSHandler)
	}
	// Same-origin user/model-built UI apps under .ztd/ui-apps/<name>/
	mux.Handle(constants.APIPaths.AppsPrefix, newAppsHandler(h.fileSvc, h.logger))

	// Landing page and health
	mux.HandleFunc(constants.APIPaths.Landing, h.healthController.handleLandingPage)
	mux.HandleFunc(constants.APIPaths.AuthLogout, h.webSessionController.handlePublicAuthLogout)
	mux.HandleFunc(constants.APIPaths.AuthBootstrap, h.bootstrapController.handleLocalBootstrapWithURL)
	mux.HandleFunc(constants.APIPaths.AuthBootstrapStatus, h.bootstrapController.handleBootstrapStatus)
	mux.HandleFunc(constants.APIPaths.PKIDevicesEnroll, h.pkiController.handlePKIDevicesEnroll)

	// CLI recovery flow — request/status/complete are public (token-scoped);
	// approve is web-session protected (browser console only);
	// approve-cli is mTLS-protected (already-enrolled CLI, headless path).
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryRequest, h.cliRecoveryController.handleRecoveryRequest)
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryStatus, h.cliRecoveryController.handleRecoveryStatus)
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryApprove, h.cliRecoveryController.handleRecoveryApprove)
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryApproveCLI, h.cliRecoveryController.handleRecoveryApproveCLI)
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryApproveHost, h.cliRecoveryController.handleRecoveryApproveHost)
	mux.HandleFunc(constants.APIPaths.AuthCLIRecoveryComplete, h.cliRecoveryController.handleRecoveryComplete)

	// Platform enrollment flow — request/status/complete are public
	// (token-scoped, like CLI recovery); pending and decision require
	// owner authentication (web session or mTLS CLI via RouteAuthDual).
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentRequest, h.platformEnrollmentController.handlePlatformEnrollmentRequest)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentStatus, h.platformEnrollmentController.handlePlatformEnrollmentStatus)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentComplete, h.platformEnrollmentController.handlePlatformEnrollmentComplete)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentPending, h.platformEnrollmentController.handlePlatformEnrollmentPending)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentEnrolled, h.platformEnrollmentController.handlePlatformEnrollmentEnrolled)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentDecision, h.platformEnrollmentController.handlePlatformEnrollmentDecision)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentBatchDecision, h.platformEnrollmentController.handlePlatformEnrollmentBatchDecision)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentRevoke, h.platformEnrollmentController.handlePlatformEnrollmentRevoke)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentReceipts, h.platformEnrollmentController.handlePlatformEnrollmentReceipts)
	mux.HandleFunc(constants.APIPaths.AuthPlatformEnrollmentConsensus, h.platformEnrollmentController.handlePlatformEnrollmentConsensus)
	mux.HandleFunc(constants.APIPaths.AuthDeviceLinkKeys, h.deviceLinkKeyController.handleCreateDeviceLinkKeys)
	mux.HandleFunc(constants.APIPaths.AuthOperatorBootstrapWebSocket, h.platformEnrollmentController.handleOperatorBootstrap)

	// CLI rotation — mTLS-protected; the caller's identity is derived from
	// the verified CLI certificate.
	mux.HandleFunc(constants.APIPaths.AuthCLIRotate, h.cliRotationController.handleRotate)
	mux.HandleFunc(constants.APIPaths.AuthCLIRenew, h.cliRotationController.handleRenew)
	// CLI reinstatement — public HTTPS (server-authenticated TLS, no client
	// certificate); an expired CLI certificate proves possession of its key
	// in the body instead of over mTLS.
	mux.HandleFunc(constants.APIPaths.AuthCLIReinstate, h.cliRotationController.handleReinstate)

	// CLI session refresh — mTLS-protected; the caller's identity is
	// derived from the verified CLI certificate. The cert is the proof of
	// identity; the session may be expired or missing (the condition being
	// recovered from).
	mux.HandleFunc(constants.APIPaths.AuthCLIRefresh, h.cliRefreshController.handleRefresh)
	mux.HandleFunc(constants.APIPaths.AuthCLIBind, h.cliRefreshController.handleBind)
	mux.HandleFunc(constants.APIPaths.AuthCLIUnbind, h.cliRefreshController.handleUnbind)
	mux.HandleFunc(constants.APIPaths.AuthCLILogout, h.cliRefreshController.handleLogout)

	// CLI session info — mTLS-protected; reports the authenticated
	// session's persisted operator binding so the CLI can resync local
	// credentials.
	mux.HandleFunc(constants.APIPaths.AuthCLISession, h.cliSessionController.handleSessionInfo)

	// Enrollment token validation (public — the token itself is the credential)
	mux.HandleFunc(constants.APIPaths.AuthEnrollmentTokenValidate, h.enrollmentTokenController.handleEnrollmentTokenValidate)

	// MCP/A2A ingress (rate-limited, JWT when JWKS is configured, else mTLS via main middleware).
	// A2A is mounted only when a downstream is configured.
	a2aEnabled := h.a2aIngressEnabled()
	mcpHandler := h.buildMCPHandler(a2aEnabled)
	registerMCPRoutes(mux, mcpHandler, a2aEnabled)

	jitCfg := passkeyHandlerConfig{source: sourceJWT, enforceFirstCredentialOnly: true, requireAuthenticatedUser: true, enforceSessionUserBinding: true}
	browserBootstrapRegisterCfg := passkeyHandlerConfig{source: sourceBrowserBootstrap, enforceFirstCredentialOnly: true, createWebSession: true, setCookie: true, createUserOnBootstrap: true}
	browserBootstrapAuthCfg := passkeyHandlerConfig{source: sourceBrowserBootstrap, createWebSession: true, setCookie: true}
	// CLI-initiated enrollment: the enrollment token is the single
	// authorization primitive. No enforceFirstCredentialOnly (the token
	// already vouches for the user), no createUserOnBootstrap (the user
	// exists — the CLI created it via `auth enroll user`), no
	// requireAuthenticatedUser (the token is the credential).
	enrollmentRegisterCfg := passkeyHandlerConfig{source: sourceEnrollmentToken, requireEnrollmentToken: true, createWebSession: true, setCookie: true}

	// JIT passkey bootstrap: allow first-credential registration via JWT
	// This unblocks OIDC/JIT users who have zero credentials and cannot reach RouteAuthWebSession routes
	if h.authMiddleware != nil && h.authMiddleware.HasJWKS() {
		jwtPasskeyMux := http.NewServeMux()
		jwtPasskeyMux.HandleFunc(constants.APIPaths.AuthPasskeysJITRegisterChallenge, h.passkeyController.registerChallenge(jitCfg))
		jwtPasskeyMux.HandleFunc(constants.APIPaths.AuthPasskeysJITRegisterVerify, h.passkeyController.registerVerify(jitCfg))
		mux.Handle(constants.APIPaths.AuthPasskeysJITRegisterChallenge, h.authMiddleware.JWTAuthMiddleware(jwtPasskeyMux))
		mux.Handle(constants.APIPaths.AuthPasskeysJITRegisterVerify, h.authMiddleware.JWTAuthMiddleware(jwtPasskeyMux))
	}

	// Passkey console routes (public, no auth required).
	// console/*  — Browser-facing passkey registration and authentication (creates web session, sets cookie).
	passkeyMux := http.NewServeMux()
	passkeyMux.HandleFunc(constants.APIPaths.AuthPasskeysConsoleRegisterChallenge, h.passkeyController.registerChallenge(browserBootstrapRegisterCfg))
	passkeyMux.HandleFunc(constants.APIPaths.AuthPasskeysConsoleRegisterVerify, h.passkeyController.registerVerify(browserBootstrapRegisterCfg))
	passkeyMux.HandleFunc(constants.APIPaths.AuthPasskeysConsoleAuthenticateChallenge, h.passkeyController.authenticateChallenge(browserBootstrapAuthCfg))
	passkeyMux.HandleFunc(constants.APIPaths.AuthPasskeysConsoleAuthenticateVerify, h.passkeyController.authenticateVerify(browserBootstrapAuthCfg))

	mux.Handle(constants.APIPaths.AuthPasskeysConsoleRegisterChallenge, passkeyMux)
	mux.Handle(constants.APIPaths.AuthPasskeysConsoleRegisterVerify, passkeyMux)
	mux.Handle(constants.APIPaths.AuthPasskeysConsoleAuthenticateChallenge, passkeyMux)
	mux.Handle(constants.APIPaths.AuthPasskeysConsoleAuthenticateVerify, passkeyMux)

	// CLI-initiated enrollment routes (public, no auth required — the
	// enrollment token is the credential). These are separate from the
	// console bootstrap routes above so the two ceremonies do not share
	// a config or a JS code path. See plan
	// passkey-enrollment-console-400.md.
	enrollmentMux := http.NewServeMux()
	enrollmentMux.HandleFunc(constants.APIPaths.AuthPasskeysEnrollmentRegisterChallenge, h.passkeyController.registerChallenge(enrollmentRegisterCfg))
	enrollmentMux.HandleFunc(constants.APIPaths.AuthPasskeysEnrollmentRegisterVerify, h.passkeyController.registerVerify(enrollmentRegisterCfg))
	mux.Handle(constants.APIPaths.AuthPasskeysEnrollmentRegisterChallenge, enrollmentMux)
	mux.Handle(constants.APIPaths.AuthPasskeysEnrollmentRegisterVerify, enrollmentMux)

	// mTLS-only routes (merged from buildRouter)
	mux.HandleFunc(constants.APIPaths.DataSettings, h.dataController.handleDataSettings)
	mux.HandleFunc(constants.APIPaths.Operators, h.operatorController.handleListOperators)
	mux.HandleFunc(constants.APIPaths.OperatorsStop, h.operatorController.handleStopOperator)
	mux.HandleFunc(constants.APIPaths.OperatorsValidate, h.operatorController.handleValidateOperatorSession)
	mux.Handle(constants.APIPaths.OperatorsByID, http.HandlerFunc(h.operatorController.handleOperatorsByID))
	mux.HandleFunc(constants.APIPaths.OperatorsBind, h.operatorController.handleBindOperators)
	mux.HandleFunc(constants.APIPaths.OperatorsUnbind, h.operatorController.handleUnbindOperators)
	mux.HandleFunc(constants.APIPaths.OperatorsTarget, h.operatorController.handleSetTargetContext)
	mux.HandleFunc(constants.APIPaths.OperatorsDeployLinkKeys, h.deviceLinkKeyController.handleCreateOperatorDeployLinkKeys)
	mux.Handle(constants.APIPaths.OperatorsSession, http.HandlerFunc(h.operatorController.handleGetOperatorBySession))
	mux.HandleFunc(constants.APIPaths.OperatorsCommands, h.dispatchController.HandleDispatch)
	mux.HandleFunc(constants.APIPaths.InferenceDispatch, h.inferenceDispatchController.HandleDispatch)
	mux.HandleFunc(constants.APIPaths.InferenceInvites, h.deviceLinkKeyController.handleCreateInferenceInvite)
	mux.HandleFunc(constants.APIPaths.InferenceOperators, h.operatorController.handleListInferenceOperators)
	mux.HandleFunc(constants.APIPaths.OperatorsIntents, h.tribunalIntentController.HandleIntent)
	mux.HandleFunc(constants.APIPaths.GovernanceSigners, h.signerController.handleGovernanceSigners)
	mux.Handle(constants.APIPaths.GovernanceSignersByID, http.HandlerFunc(h.signerController.handleGovernanceSignerByID))

	// Rate-limited governance envelope
	govEnvMux := http.NewServeMux()
	govEnvMux.HandleFunc(constants.APIPaths.GovernanceDeliberations, h.governanceController.handleGovernanceDeliberation)
	govEnvMux.HandleFunc(constants.APIPaths.GovernanceEnvelopes, h.governanceController.handleGovernanceEnvelope)
	govEnvHandler := h.rateLimitMiddleware(govEnvMux)
	mux.Handle(constants.APIPaths.GovernanceEnvelopes, govEnvHandler)
	mux.Handle(constants.APIPaths.GovernanceDeliberations, govEnvHandler)

	mux.HandleFunc(constants.APIPaths.AuditEventReceipts, h.auditController.handleAuditEventReceipts)
	mux.HandleFunc(constants.APIPaths.AuditEventReceiptsExport, h.auditController.handleAuditEventReceiptsExport)
	mux.HandleFunc(constants.APIPaths.AuditRecords, h.auditController.handleAuditRecords)
	mux.HandleFunc(constants.APIPaths.AuditEvents, h.auditController.handleAuditEvents)
	mux.HandleFunc(constants.APIPaths.AuditConsensusVotes, h.auditController.handleAuditConsensusVotes)
	mux.HandleFunc(constants.APIPaths.AuditSummary, h.auditController.handleAuditSummary)
	mux.HandleFunc(constants.APIPaths.AuditReport, h.auditController.handleAuditReport)
	mux.HandleFunc(constants.APIPaths.AuditVerify, h.auditController.handleAuditVerify)
	mux.HandleFunc(constants.APIPaths.PublicFeedBatches, h.publicFeedController.handlePublicFeedBatches)
	mux.HandleFunc(constants.APIPaths.PublicFeedBootstrap, h.publicFeedController.handlePublicFeedBootstrap)
	mux.HandleFunc(constants.APIPaths.PublicFeedSnapshot, h.publicFeedController.handlePublicFeedSnapshot)
	mux.HandleFunc(constants.APIPaths.PublicFeedProofs, h.publicFeedController.handlePublicFeedProofs)
	mux.HandleFunc(constants.APIPaths.PublicFeedProofsBatch, h.publicFeedController.handlePublicFeedProofsBatch)
	mux.HandleFunc(constants.APIPaths.PublicFeedProofsPush, h.publicFeedController.handlePublicFeedProofsPush)
	mux.HandleFunc(constants.APIPaths.PublicFeedProofsPrune, h.publicFeedController.handlePublicFeedProofsPrune)
	mux.HandleFunc(constants.APIPaths.PublicFeedProofsRunBundle, h.publicFeedController.handlePublicFeedProofsRunBundle)
	mux.Handle(constants.APIPaths.EvalCampaignPublicationStateByRun, http.HandlerFunc(h.evalCampaignPublicationController.handlePublicationState))
	mux.HandleFunc(constants.APIPaths.EvalOperatorLeases, h.evalOperatorLeaseController.handleLeases)
	mux.Handle(constants.APIPaths.EvalOperatorLeasesByRun, http.HandlerFunc(h.evalOperatorLeaseController.handleLeaseByRun))
	mux.HandleFunc(constants.APIPaths.EvalManageCatalog, h.evalManageController.handleCatalog)
	mux.HandleFunc(constants.APIPaths.EvalManageExec, h.evalManageController.handleExec)
	mux.HandleFunc(constants.APIPaths.EvalManageTasks, h.evalManageController.handleTasks)
	mux.Handle(constants.APIPaths.EvalManageTasksByID, http.HandlerFunc(h.evalManageController.handleTaskByID))
	mux.Handle(constants.APIPaths.InferenceProviderObservations, http.HandlerFunc(h.providerObservationController.handleProviderObservation))
	mux.Handle(constants.APIPaths.InferenceModelProvenanceAttestations, http.HandlerFunc(h.modelProvenanceController.handleModelProvenance))

	mux.HandleFunc(constants.APIPaths.SSEEvents, h.sseController.handleInternalSSEEvents)
	mux.HandleFunc(constants.APIPaths.SSEStream, h.sseController.handleInternalSSEStream)
	mux.Handle(constants.APIPaths.DataDB, http.HandlerFunc(h.dataController.handleDataDB))
	mux.HandleFunc(constants.APIPaths.PubSubPublish, h.dataController.handlePubSubPublish)
	if h.authMiddleware != nil {
		mux.Handle(constants.APIPaths.PubSubStream, h.authMiddleware.Middleware(http.HandlerFunc(h.pubsubController.handleWebSocket)))
	} else {
		mux.Handle(constants.APIPaths.PubSubStream, http.HandlerFunc(h.pubsubController.handleWebSocket))
	}

	// PKI management routes (require mTLS)
	mux.HandleFunc(constants.APIPaths.PKICSRSign, h.pkiController.handlePKICSRSign)
	mux.HandleFunc(constants.APIPaths.PKICertificatesRevoke, h.pkiController.handlePKICertificatesRevoke)
	mux.HandleFunc(constants.APIPaths.PKIRevocationBundle, h.pkiController.handlePKIRevocationBundle)

	// User management routes (require mTLS)
	mux.HandleFunc(constants.APIPaths.Users, h.userController.handleUsers)

	// Passkey CLI status (require mTLS)
	mux.HandleFunc(constants.APIPaths.AuthPasskeysCLIStatus, h.passkeyController.cliStatus)

	// Enrollment token generation (require mTLS CLI session)
	mux.HandleFunc(constants.APIPaths.AuthEnrollmentTokenGenerate, h.enrollmentTokenController.handleEnrollmentTokenGenerate)

	// OOB Approval UI for suspended MCP/A2A transactions
	mux.HandleFunc(constants.APIPaths.ApprovePage, h.passkeyController.handleApprovalPage)
	mux.HandleFunc(constants.APIPaths.ApprovalsCLIList, h.passkeyController.handleCLIListSuspended)

	// Direct approve/deny for suspended transactions (RouteAuthDual — mTLS CLI
	// or web session; posture-specific grounding enforced by the handler).
	mux.HandleFunc(constants.APIPaths.ApprovalsRespond, h.passkeyController.handleApprovalRespond)

	mux.HandleFunc(constants.APIPaths.GatewayReputationSign, h.dataController.handleReputationSign)

	// Browser-facing routes (RouteAuthWebSession — unified middleware validates cookie)
	mux.HandleFunc(constants.APIPaths.UsersMe, h.userController.handleUserMe)
	mux.HandleFunc(constants.APIPaths.AuthSessionsMe, h.webSessionController.handleWebSession)
	mux.Handle(constants.APIPaths.ApprovalsByID, http.HandlerFunc(h.passkeyController.handleApprovalAction))
	mux.HandleFunc(constants.APIPaths.Approvals, h.passkeyController.handleListSuspendedTransactions)
	mux.HandleFunc(constants.APIPaths.AuthPasskeys, h.passkeyController.listCredentials)
	mux.Handle(constants.APIPaths.AuthPasskeysByID, http.HandlerFunc(h.passkeyController.revokeCredential))

	// Observe API routes (RouteAuthWebSession — passkey-scoped, read-only
	// observability surface). The unified auth middleware validates the web
	// session cookie and stamps context with user_id before these handlers
	// run. Controllers derive user_id from context and apply ownership
	// scoping through the ObserveService.
	mux.HandleFunc(constants.APIPaths.ObserveBootstrap, h.observeController.handleBootstrap)
	mux.HandleFunc(constants.APIPaths.ObserveRuns, h.observeController.handleListRuns)
	mux.Handle(constants.APIPaths.ObserveRunsByID, http.HandlerFunc(h.observeController.handleGetRun))
	mux.HandleFunc(constants.APIPaths.ObserveEvals, h.observeController.handleListEvals)
	mux.Handle(constants.APIPaths.ObserveEvalsByID, http.HandlerFunc(h.observeController.handleGetEval))
	mux.HandleFunc(constants.APIPaths.ObserveDownloads, h.observeController.handleListDownloads)
	mux.Handle(constants.APIPaths.ObserveDownloadsByID, http.HandlerFunc(h.observeController.handleGetDownload))

	// Observe producer endpoints (RouteAuthMTLS — mTLS-authenticated app
	// workload only, never browser-accessible). App workloads call these
	// endpoints to report agent and run state changes. The unified
	// auth middleware enforces mTLS and stamps context with the app
	// identity and delegated user_id; the controller rejects non-app
	// callers. These are registered after the read-only observe routes so
	// the producer prefix does not shadow any by-id read path.
	mux.HandleFunc(constants.APIPaths.ObserveProducerAgentState, h.observeProducerController.handleAgentState)
	mux.HandleFunc(constants.APIPaths.ObserveProducerRunState, h.observeProducerController.handleRunState)
	mux.HandleFunc(constants.APIPaths.ObserveProducerStop, h.observeProducerController.handleStop)
	mux.HandleFunc(constants.APIPaths.ObserveProducerAssignmentStarted, h.observeProducerController.handleAssignmentStarted)
	mux.HandleFunc(constants.APIPaths.ObserveProducerAssignmentCompleted, h.observeProducerController.handleAssignmentCompleted)
	mux.HandleFunc(constants.APIPaths.ObserveProducerToolCallFannedOut, h.observeProducerController.handleToolCallFannedOut)

	var handler http.Handler = mux
	if h.authMiddleware != nil {
		handler = h.authMiddleware.Middleware(mux)
	}
	return h.corsMiddleware(h.pathTraversalGuard(handler))
}

// a2aIngressEnabled reports whether the Gateway configuration opts into A2A ingress.
func (h *HTTPHandler) a2aIngressEnabled() bool {
	return h.cfg != nil && h.cfg.Gateway.A2AIngressEnabled()
}

// buildMCPHandler creates the rate-limited, auth-wrapped handler for all MCP/A2A ingress routes.
// When JWKS is configured, JWT middleware is applied for external IdP auth; otherwise MCP/A2A
// routes rely on mTLS + AppPolicy enforced by the main middleware at the router level.
func (h *HTTPHandler) buildMCPHandler(a2aEnabled bool) http.Handler {
	mcpMux := http.NewServeMux()
	mcpMux.HandleFunc(constants.APIPaths.MCPEndpoint, h.mcpController.handleMCP)
	if a2aEnabled {
		mcpMux.HandleFunc(constants.APIPaths.A2ACall, h.mcpController.handleA2aCall)
	}

	mcpRateLimited := h.rateLimitMiddleware(mcpMux)

	if h.authMiddleware != nil && h.authMiddleware.HasJWKS() {
		return h.authMiddleware.JWTAuthMiddleware(mcpRateLimited)
	}
	return mcpRateLimited
}

// registerMCPRoutes registers the MCP ingress path, and the A2A path when enabled, on the given mux.
func registerMCPRoutes(mux *http.ServeMux, handler http.Handler, a2aEnabled bool) {
	mux.Handle(constants.APIPaths.MCPEndpoint, handler)
	if a2aEnabled {
		mux.Handle(constants.APIPaths.A2ACall, handler)
	}
}

const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<title>ztd Gateway API - Swagger UI</title>
<link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
<style>body{margin:0}</style>
</head>
<body>
<div id="swagger-ui"></div>
<script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>
window.onload=function(){
  SwaggerUIBundle({
    url:"/swagger/doc.json",
    dom_id:"#swagger-ui",
    docExpansion:"none",
    deepLinking:true
  });
};
</script>
</body>
</html>`

// handleSwaggerDoc serves the embedded OpenAPI spec. The bytes are compiled in
// (see the docs package), so the route works from a bare binary with no docs/
// directory on disk. Auth is enforced upstream by the route registry.
func handleSwaggerDoc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	w.Header().Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
	w.Header().Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
	_, _ = w.Write(docs.SwaggerJSON)
}

func handleSwaggerUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set(constants.HeaderContentType, constants.MediaTypeHTML)
	_, _ = w.Write([]byte(swaggerUIHTML))
}
