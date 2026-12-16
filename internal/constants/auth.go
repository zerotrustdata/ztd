// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package constants defines authentication and authorization constants used across the ztd platform.
// This includes WebAuthn/passkey constants, PKI leaf types, HTTP headers, and context keys.
package constants

import "time"

const JWTClockSkew time.Duration = time.Minute

// Passkey purpose constants define the intended use of a passkey credential.
const (
	// PasskeyPurposeRegister indicates the passkey is being created/registered.
	PasskeyPurposeRegister = "register"
	// PasskeyPurposeAuth indicates the passkey is being used for authentication.
	PasskeyPurposeAuth = "auth"
)

// WebAuthn algorithm and type constants define COSE algorithm identifiers and credential types.
const (
	// WebAuthnTypePublicKey is the credential type for public key credentials.
	WebAuthnTypePublicKey = "public-key"
	// WebAuthnAlgES256 is the COSE algorithm identifier for ECDSA using P-256 and SHA-256 (COSE value -7).
	WebAuthnAlgES256 = -7
	// WebAuthnAlgRS256 is the COSE algorithm identifier for RSASSA-PKCS1-v1_5 using SHA-256 (COSE value -257).
	WebAuthnAlgRS256 = -257
)

// WebAuthn attestation and selection constants define credential policy requirements.
const (
	// WebAuthnAttestationNone indicates no attestation is required.
	WebAuthnAttestationNone = "none"
	// WebAuthnResidentKeyRequired indicates a resident key (discoverable credential) is required.
	WebAuthnResidentKeyRequired = "required"
	// WebAuthnUserVerificationRequired indicates user verification is required for credential usage.
	WebAuthnUserVerificationRequired = "required"
)

// PKI leaf type constants define the types of leaf certificates in the ztd PKI hierarchy.
const (
	// LeafTypeOperator identifies an operator node certificate.
	LeafTypeOperator = "operator"
	// LeafTypeApp identifies an application certificate.
	LeafTypeApp = "app"
	// LeafTypeHub identifies a hub/gateway certificate.
	LeafTypeHub = "hub"
	// LeafTypeCLI identifies a CLI client certificate.
	LeafTypeCLI = "cli"
)

// PKI common-name constants define the subject CNs for the ztd CA hierarchy.
// These are the SSOT for CN matching across gateway certificate generation,
// OS trust-store installation, and stale-anchor enumeration.
const (
	// RootCACommonName is the subject CN of the ztd self-signed root CA anchor.
	RootCACommonName = "ztd Root CA"
)

// HTTP header constants.
const (
	HeaderAccept                        = "Accept"
	HeaderAcceptLanguage                = "Accept-Language"
	HeaderAccessControlAllowCredentials = "Access-Control-Allow-Credentials"
	HeaderAccessControlAllowHeaders     = "Access-Control-Allow-Headers"
	HeaderAccessControlAllowMethods     = "Access-Control-Allow-Methods"
	HeaderAccessControlAllowOrigin      = "Access-Control-Allow-Origin"
	HeaderAccessControlMaxAge           = "Access-Control-Max-Age"
	HeaderAccessControlRequestHeaders   = "Access-Control-Request-Headers"
	HeaderAccessControlRequestMethod    = "Access-Control-Request-Method"
	HeaderAuthorization                 = "Authorization"
	HeaderBoundOperators                = "X-ZTD-Bound-Operators"
	HeaderCLISessionID                  = "X-ZTD-CLI-Session-ID"
	HeaderCacheControl                  = "Cache-Control"
	HeaderCaseID                        = "X-ZTD-Case-ID"
	HeaderConnection                    = "Connection"
	HeaderContentDisposition            = "Content-Disposition"
	HeaderContentLanguage               = "Content-Language"
	HeaderContentLength                 = "Content-Length"
	HeaderContentType                   = "Content-Type"
	HeaderCookie                        = "Cookie"
	HeaderDeploymentID                  = "X-ZTD-Deployment-ID"
	HeaderExecutionID                   = "X-ZTD-Execution-ID"
	HeaderGoogAPIKey                    = "x-goog-api-key"
	HeaderAnthropicAPIKey               = "x-api-key"
	HeaderAnthropicVersion              = "anthropic-version"
	HeaderInvestigationID               = "X-ZTD-Investigation-ID"
	HeaderLastEventID                   = "Last-Event-ID"
	HeaderOperatorID                    = "X-ZTD-Operator-ID"
	HeaderOperatorSessionID             = "X-ZTD-Operator-Session-ID"
	HeaderOrganizationID                = "X-ZTD-Organization-ID"
	HeaderOrigin                        = "Origin"
	HeaderPragma                        = "Pragma"
	HeaderRequestID                     = "X-ZTD-Request-ID"
	HeaderRequestedWith                 = "X-Requested-With"
	HeaderSetCookie                     = "Set-Cookie"
	HeaderSourceComponent               = "X-ZTD-Source-Component"
	HeaderSystemFingerprint             = "X-ZTD-System-Fingerprint"
	HeaderTaskID                        = "X-ZTD-Task-ID"
	HeaderUserAgent                     = "User-Agent"
	HeaderUserID                        = "X-ZTD-User-ID"
	HeaderVary                          = "Vary"
	HeaderWebSessionID                  = "X-ZTD-Web-Session-ID"
	HeaderXAccelBuffering               = "X-Accel-Buffering"
	HeaderXContentTypeOptions           = "X-Content-Type-Options"
	HeaderXForwardedFor                 = "X-Forwarded-For"
	HeaderXForwardedHost                = "X-Forwarded-Host"
	HeaderXForwardedProto               = "X-Forwarded-Proto"
	HeaderXFrameOptions                 = "X-Frame-Options"
	HeaderContentSecurityPolicy         = "Content-Security-Policy"
	HeaderXRequestTimestamp             = "X-Request-Timestamp"
)

// JSON-RPC 2.0 protocol constants.
const (
	JSONRPCVersion           = "2.0"
	JSONRPCFieldVersion      = "jsonrpc"
	JSONRPCFieldMethod       = "method"
	JSONRPCFieldParams       = "params"
	JSONRPCFieldID           = "id"
	JSONRPCFieldResult       = "result"
	JSONRPCFieldError        = "error"
	JSONRPCFieldCode         = "code"
	JSONRPCFieldMessage      = "message"
	JSONRPCFieldData         = "data"
	JSONRPCErrorCodeInternal = -32603
	// JSONRPCErrorCodeMethodNotFound is the standard JSON-RPC 2.0 code for a
	// method the server does not provide.
	JSONRPCErrorCodeMethodNotFound = -32601
	// JSONRPCErrorCodeParseError is the standard JSON-RPC 2.0 parse error code
	// (https://www.jsonrpc.org/specification#error_object), returned when a
	// request body cannot be parsed as valid JSON.
	JSONRPCErrorCodeParseError = -32700
	// JSONRPCErrorMessageParseError is the standard JSON-RPC 2.0 parse error
	// message prefix emitted by the gateway when a request body is invalid JSON.
	JSONRPCErrorMessageParseError = "parse error"
)

// HTTP header value constants.
const (
	HeaderValueNoSniff             = "nosniff"
	HeaderValueDeny                = "DENY"
	HeaderValueCSPNone             = "default-src 'none'; frame-ancestors 'none'"
	HeaderValueKeepAlive           = "keep-alive"
	HeaderValueNoCache             = "no-cache"
	HeaderValueTextEvent           = "text/event-stream"
	HeaderValueApplicationJSON     = "application/json"
	HeaderValueApplicationNDJSON   = "application/x-ndjson"
	HeaderValueGzip                = "gzip"
	HeaderValueXHTML               = "application/xhtml+xml"
	HeaderValueXML                 = "application/xml"
	HeaderValueOctetStream         = "application/octet-stream"
	HeaderValueTextPlain           = "text/plain; charset=utf-8"
	HeaderValuePEM                 = "application/x-pem-file"
	HeaderValueCRL                 = "application/pkix-crl"
	HeaderValueShell               = "application/x-sh"
	HeaderValuePowerShell          = "application/x-powershell"
	HeaderValueCORSPreflightMaxAge = "3600"
)

// ContextKey is a custom type for context keys to avoid collisions with other packages.
// Use these keys to store and retrieve values from context.Context values.
type ContextKey string

// AuthErrorReason is a typed string for authentication error reasons.
type AuthErrorReason string

const (
	// AuthErrorReasonTTLExceeded indicates the session exceeded its time-to-live.
	AuthErrorReasonTTLExceeded AuthErrorReason = "ttl_exceeded"
	// AuthErrorReasonRetiredByRealLogin indicates the identity was retired by a real login.
	AuthErrorReasonRetiredByRealLogin AuthErrorReason = "retired_by_real_login"
	// AuthErrorReasonIdentityDisabled indicates the identity is disabled.
	AuthErrorReasonIdentityDisabled AuthErrorReason = "identity_disabled"
	// AuthErrorReasonInvalidSession indicates the session is invalid.
	AuthErrorReasonInvalidSession AuthErrorReason = "invalid_session"
	// AuthErrorReasonSessionExpired indicates the session has expired.
	AuthErrorReasonSessionExpired AuthErrorReason = "session_expired"
	// AuthErrorReasonCertificateRevoked indicates the certificate is revoked.
	AuthErrorReasonCertificateRevoked AuthErrorReason = "certificate_revoked"
	// AuthErrorReasonIdentityMismatch indicates the mTLS identity does not match.
	AuthErrorReasonIdentityMismatch AuthErrorReason = "identity_mismatch"
	// AuthErrorReasonAppPolicyNotFound indicates the app policy was not found.
	AuthErrorReasonAppPolicyNotFound AuthErrorReason = "app_policy_not_found"
	// AuthErrorReasonRateLimitExceeded indicates the rate limit was exceeded.
	AuthErrorReasonRateLimitExceeded AuthErrorReason = "rate_limit_exceeded"
	// AuthErrorReasonPayloadTooLarge indicates the payload exceeds the maximum allowed size.
	AuthErrorReasonPayloadTooLarge AuthErrorReason = "payload_too_large"
	// AuthErrorReasonCollectionNotAllowed indicates the collection is not in the allowed list.
	AuthErrorReasonCollectionNotAllowed AuthErrorReason = "collection_not_allowed"
	// AuthErrorReasonJWTInvalid indicates the JWT token is invalid.
	AuthErrorReasonJWTInvalid AuthErrorReason = "jwt_invalid"
	// AuthErrorReasonJWTMissingSubject indicates the JWT is missing the subject claim.
	AuthErrorReasonJWTMissingSubject AuthErrorReason = "jwt_missing_subject"
)

const (
	// ContextKeyUserID stores the authenticated user ID in context.
	ContextKeyUserID ContextKey = "user_id"
	// ContextKeyDelegatedUserID stores an app certificate's user SAN for
	// governed request attribution. It does not authenticate a human session.
	ContextKeyDelegatedUserID ContextKey = "delegated_user_id"
	// ContextKeyAppID stores the application ID in context.
	ContextKeyAppID ContextKey = "app_id"
	// ContextKeyTenantID stores the tenant/organization ID in context.
	ContextKeyTenantID ContextKey = "tenant_id"
	// ContextKeyBindingPersona stores the binding persona identifier in context.
	ContextKeyBindingPersona ContextKey = "binding_persona"
	// ContextKeyOperatorID stores the operator ID in context.
	ContextKeyOperatorID ContextKey = "operator_id"
	// ContextKeyOperatorSessionID stores the operator session ID in context.
	ContextKeyOperatorSessionID ContextKey = "operator_session_id"
	// ContextKeyBoundOperatorSessionIDs stores every operator session bound to the CLI session, primary first.
	ContextKeyBoundOperatorSessionIDs ContextKey = "bound_operator_session_ids"
	// ContextKeyCapability stores the JIT-minted execution capability in context.
	ContextKeyCapability ContextKey = "execution_capability"
	// ContextKeyWebSessionID stores the web session ID for cookie-authenticated requests.
	ContextKeyWebSessionID ContextKey = "web_session_id"
	// ContextKeyCLISessionID stores the CLI session ID for mTLS-authenticated CLI requests.
	ContextKeyCLISessionID ContextKey = "cli_session_id"
	// ContextKeyStateMerkleRoot stores a pre-fetched state merkle root so the
	// in-process gateway build-verify window sees the same root for the same
	// transaction. Gateway-dispatched cmd-channel envelopes bind the PDP-issued
	// root the same way. External ProcessEnvelope callers without this key
	// still re-fetch the current root from the provider.
	ContextKeyStateMerkleRoot ContextKey = "state_merkle_root"
)

// MaxWorkloadLeafCertTTL is the platform maximum validity of a workload leaf
// certificate (Operator, CLI, and app). It is the single source for the CLI and
// app leaf validity in the Gateway PKI and the ceiling that config validation
// enforces on OperatorLeafCertTTL.
const MaxWorkloadLeafCertTTL = 7 * 24 * time.Hour

// Session constants
const (
	// WebSessionTTL defines the lifetime of a web session.
	WebSessionTTL = 24 * time.Hour
	// WebSessionCookieName is the name of the browser session cookie used by the unified auth middleware.
	WebSessionCookieName = "ztd_web_session_cookie"
	// CLISessionTTL defines the lifetime of a CLI session. It is aligned with
	// the CLI certificate TTL (7 days, per leafCertValidityDays in
	// gateway_certs.go) so the session does not expire while the cert is
	// still valid. Renewal (auth/cli/renew), which Gateway client commands run
	// once the cert passes two thirds of its lifetime, moves the session
	// expiry forward with the renewed cert. When the session does expire
	// anyway, the auth/cli/refresh endpoint extends that same session in
	// place for the still-valid cert, which is the proof of identity.
	CLISessionTTL = 7 * 24 * time.Hour

	// CLIReinstateWindow bounds how long after its expiry a CLI certificate
	// can still be reinstated (POST /api/v1/auth/cli/reinstate) by proving
	// possession of its keystore-sealed key. It is one CLI certificate
	// lifetime. A certificate expired for longer needs human-approved
	// recovery (ztd auth enroll user).
	CLIReinstateWindow = 7 * 24 * time.Hour
	// CLIReinstateProofDomain prefixes the CLI reinstatement proof message so
	// the expired certificate's key cannot be induced to sign one for any
	// other purpose (certutil.CLIReinstateProofDigest).
	CLIReinstateProofDomain = "ztd-cli-reinstate-v1"

	// CLIHostRecoveryProofDomain prefixes the Gateway-host CLI recovery
	// approval proof signed by the Gateway's Root CA ML-DSA-65 private key
	// (certutil.CLIHostRecoveryProofDigest).
	CLIHostRecoveryProofDomain = "ztd-cli-recovery-host-v1"

	// CLIBindMaxOperators caps how many operator sessions one bind call may
	// target. 5000 UUIDs stay well inside the gateway's 512KB request limit.
	CLIBindMaxOperators = 5000

	// CLILogoutCertRevocationReason is the PKI revocation reason recorded for a
	// CLI certificate revoked by a user-initiated logout.
	CLILogoutCertRevocationReason = "cli_logout"
)

// LogoutScope selects which of a user's sessions a logout terminates.
type LogoutScope string

const (
	// LogoutScopeAll terminates every web and CLI session of the user.
	LogoutScopeAll LogoutScope = "all"
	// LogoutScopeWeb terminates every web session of the user.
	LogoutScopeWeb LogoutScope = "web"
	// LogoutScopeCLI terminates every CLI session of the user and revokes the
	// CLI certificates behind them.
	LogoutScopeCLI LogoutScope = "cli"
)

// IncludesWeb reports whether the scope terminates web sessions.
func (s LogoutScope) IncludesWeb() bool { return s == LogoutScopeAll || s == LogoutScopeWeb }

// IncludesCLI reports whether the scope terminates CLI sessions.
func (s LogoutScope) IncludesCLI() bool { return s == LogoutScopeAll || s == LogoutScopeCLI }

// Valid reports whether the scope is one of the defined logout scopes.
func (s LogoutScope) Valid() bool {
	switch s {
	case LogoutScopeAll, LogoutScopeWeb, LogoutScopeCLI:
		return true
	}
	return false
}

// L3 notary constants
const ()

// Auth scheme and default identity constants.
const (
	// BearerScheme is the HTTP authorization scheme prefix for bearer tokens.
	BearerScheme = "Bearer "
	// DefaultTenantID is the fallback tenant ID when none is specified.
	DefaultTenantID = "default"
	// DefaultBindingPersona is the fallback persona when role mapping fails.
	DefaultBindingPersona = "default"
)

// Device link key constants define the JIT one-time enrollment key format and
// lifetime bounds. Each key pins the Gateway Root CA SHA-256 fingerprint for
// TLS 1.3 handshake verification and carries a 256-bit one-time secret.
const (
	DeviceLinkKeyPrefix          = "ztd_dlk_"
	DeviceLinkKeyVersion         = byte(1)
	DeviceLinkKeySecretBytes     = 32
	DeviceLinkKeyDefaultTTL      = 2 * time.Minute
	DeviceLinkKeyMinTTL          = time.Second
	DeviceLinkKeyMaxTTL          = 5 * time.Minute
	DeviceLinkKeyCleanupInterval = 2 * time.Minute
)
