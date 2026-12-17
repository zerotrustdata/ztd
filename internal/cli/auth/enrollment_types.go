// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"crypto/mldsa"
	"crypto/x509"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// LocalEnrollmentState is the coordinator's classification of the local CLI
// identity on disk, per the state machine in the enrollment plan §3. It is
// the single source of truth for "what should the coordinator do next" and
// replaces the ad-hoc "do two files exist?" check that performEnroll used.
//
// The classification is derived from a complete-set inspection performed by
// CredentialStore.Inspect — never from individual file existence checks at
// the call site.
type LocalEnrollmentState int

const (
	// LocalStateAbsent means no managed artifacts are present. This is the
	// first-time-CLI state: the coordinator will bootstrap (unbootstrapped
	// gateway) or create a CLI recovery request (bootstrapped gateway).
	LocalStateAbsent LocalEnrollmentState = iota

	// LocalStateComplete means all managed artifacts are present, parseable,
	// and mutually consistent: credentials JSON, CLI cert, CLI key (or
	// platform-key reference), and the runtime trust bundle. The coordinator
	// reuses this identity and does not issue a new certificate unless
	// rotation is required (expiring) or explicitly requested.
	LocalStateComplete

	// LocalStatePartial means some but not all managed artifacts are present,
	// OR the present artifacts fail to parse or are mutually inconsistent.
	// The coordinator never treats partial state as a valid identity; it
	// routes through the human-approved recovery flow and replaces the
	// incomplete set.
	LocalStatePartial

	// LocalStateCorrupt is a specialization of LocalStatePartial where the
	// credentials JSON is present but unparseable, or the CLI cert/key pair
	// is present but the cert does not match the key. Recovery is the only
	// safe path; the coordinator must not overwrite one file at a time.
	LocalStateCorrupt
)

// String returns a human-readable label for the state, suitable for command-
// layer progress output.
func (s LocalEnrollmentState) String() string {
	switch s {
	case LocalStateAbsent:
		return "absent"
	case LocalStateComplete:
		return "complete"
	case LocalStatePartial:
		return "partial"
	case LocalStateCorrupt:
		return "corrupt"
	default:
		return "unknown"
	}
}

// LocalIdentity is the coordinator's typed view of the local CLI identity
// on disk, produced by CredentialStore.Inspect. It carries the parsed
// artifacts needed by the state machine and the rotation/reuse decision —
// never raw file bytes.
//
// State reflects LOCAL file consistency only. It does NOT reflect whether
// the local trust bundle matches the LIVE gateway root CA — that is a
// coordinator-level concern (the coordinator compares
// TrustBundle.PrimaryRootFingerprint against the live fingerprint from
// EnrollmentGateway.DiscoverGatewayCA and sets BundleStale accordingly).
// Inspect has no gateway access and must not perform network I/O.
type LocalIdentity struct {
	State LocalEnrollmentState

	// Credentials is the parsed credentials JSON. Nil when State is
	// LocalStateAbsent or when the JSON failed to parse (LocalStateCorrupt).
	Credentials *Credentials

	// CLICert is the parsed CLI certificate. Nil when absent or unparseable.
	CLICert *x509.Certificate

	// HasCLIKey reports whether the CLI private key file is present and
	// parseable. The key bytes themselves are not loaded here; the mTLS
	// client builder loads them lazily via the key provider.
	HasCLIKey bool

	// KeyMatchesCert reports whether the CLI key's public key matches the
	// CLI certificate's public key. False when either side is missing or
	// when they mismatch (LocalStateCorrupt).
	KeyMatchesCert bool

	// TrustBundle is the parsed runtime trust bundle. Nil when absent or
	// unparseable.
	TrustBundle *TrustBundle

	// CertExpired reports whether the CLI certificate has already expired.
	// An expired cert cannot be used for mTLS rotation; the coordinator
	// reinstates it (RenewCLIIdentityIfDue) and routes through recovery when
	// that is refused or the reinstatement window has passed.
	CertExpired bool

	// BundleStale reports whether the local trust bundle's primary root
	// fingerprint does NOT match the live gateway root CA fingerprint
	// (e.g., after `gw clean` regenerated the gateway PKI). Set by the
	// coordinator AFTER comparing TrustBundle.PrimaryRootFingerprint to
	// the live fingerprint returned by DiscoverGatewayCA. Inspect does
	// NOT set this — it has no gateway access.
	//
	// When true on a LocalStateComplete identity, the local CLI cert was
	// issued by the old CA and cannot authenticate to the new gateway via
	// mTLS, so rotation is impossible. The coordinator routes through
	// recovery (human-approved, pre-mTLS HTTPS, token-scoped), which issues a
	// fresh cert signed by the new CA.
	BundleStale bool
}

// NeedsRecovery reports whether the coordinator must use the human-approved
// CLI recovery flow. True when the local state is absent on a bootstrapped
// gateway, partial, corrupt, or complete-but-expired (an expired cert
// cannot rotate via mTLS).
func (i LocalIdentity) NeedsRecovery() bool {
	switch i.State {
	case LocalStatePartial, LocalStateCorrupt:
		return true
	case LocalStateComplete:
		return i.CertExpired
	default:
		return false
	}
}

// EnrollmentArtifacts is the coordinator's internal result type for a
// successful credential-preparation step (bootstrap, recovery completion,
// rotation, or remote operator enrollment). It replaces the
// catch-all auth.RegistrationResponse union that callers previously used.
//
// Wire models in internal/models are mapped into this type by the
// enrollment client after centralized response validation. The coordinator
// then stages and commits these artifacts via CredentialStore.
type EnrollmentArtifacts struct {
	// Source identifies which enrollment operation produced these artifacts.
	Source EnrollmentSource

	// CLISessionID is the gateway-issued CLI session ID. Required for all
	// local CLI enrollment paths.
	CLISessionID string

	// UserID is the gateway user ID bound to the CLI session.
	UserID string

	// OperatorSessionID is the operator session ID, when the enrollment
	// path created one (bootstrap, recovery, remote operator/device). Empty
	// for CLI-only rotation.
	OperatorSessionID string

	// OperatorID is the operator document ID, when applicable. Empty for
	// CLI-only rotation.
	OperatorID string

	// CLICertPEM is the signed CLI certificate PEM. Required.
	CLICertPEM string

	// CLICertChainPEM is the CLI certificate chain PEM (intermediates),
	// when provided by the gateway.
	CLICertChainPEM string

	// CLIKey is the CLI private key. The coordinator owns this in-memory
	// only for the duration of staging; it is never logged. Nil for remote
	// operator enrollment where the CLI key was generated elsewhere.
	CLIKey *mldsa.PrivateKey

	// TrustBundlePEM is the full gateway runtime trust bundle PEM. Used by
	// CredentialStore to refresh the local runtime bundle and by
	// ExtractRootAnchors/InstallRoot to install root anchors for OS trust.
	TrustBundlePEM string
}

// EnrollmentSource identifies which gateway enrollment operation produced
// an EnrollmentArtifacts value. Used for logging, validation, and to drive
// commit-time decisions (e.g., remote operator enrollment does not install
// OS trust or register a passkey).
type EnrollmentSource int

const (
	// EnrollmentSourceBootstrap is the initial unbootstrapped-gateway path
	// (POST /api/v1/auth/bootstrap).
	EnrollmentSourceBootstrap EnrollmentSource = iota

	// EnrollmentSourceRecovery is the human-approved CLI recovery path
	// (POST /api/v1/auth/cli/recovery/complete).
	EnrollmentSourceRecovery

	// EnrollmentSourceRotation is the mTLS CLI rotation path
	// (POST /api/v1/auth/cli/rotate).
	EnrollmentSourceRotation
	// EnrollmentSourceRenewal is the session-preserving mTLS CLI renewal
	// path (POST /api/v1/auth/cli/renew).
	EnrollmentSourceRenewal
	// EnrollmentSourceReinstatement is the session-preserving reissue of an
	// expired CLI certificate by proof of possession of its key
	// (POST /api/v1/auth/cli/reinstate).
	EnrollmentSourceReinstatement
)

// String returns a human-readable label for the enrollment source.
func (s EnrollmentSource) String() string {
	switch s {
	case EnrollmentSourceBootstrap:
		return "bootstrap"
	case EnrollmentSourceRecovery:
		return "recovery"
	case EnrollmentSourceRotation:
		return "rotation"
	case EnrollmentSourceRenewal:
		return "renewal"
	case EnrollmentSourceReinstatement:
		return "reinstatement"
	default:
		return "unknown"
	}
}

// inheritsOperatorBinding reports whether the source reissues the certificate
// of an existing CLI identity, which keeps the operator binding in its local
// credentials, so the Gateway response carries none.
func (s EnrollmentSource) inheritsOperatorBinding() bool {
	switch s {
	case EnrollmentSourceRotation, EnrollmentSourceRenewal, EnrollmentSourceReinstatement:
		return true
	default:
		return false
	}
}

// IsLocalCLI reports whether the source is a local human CLI enrollment
// path (bootstrap, recovery, rotation, renewal, or reinstatement).
func (s EnrollmentSource) IsLocalCLI() bool {
	switch s {
	case EnrollmentSourceBootstrap, EnrollmentSourceRecovery, EnrollmentSourceRotation, EnrollmentSourceRenewal, EnrollmentSourceReinstatement:
		return true
	default:
		return false
	}
}

// EnrollmentOptions is the input to EnrollmentCoordinator.Enroll. It is
// constructed by the command layer (auth.go, demos.go, mcp.go) and carries
// only options — dependencies are injected on the coordinator itself.
type EnrollmentOptions struct {
	// NoSystemTrust skips the OS trust installer after printing an
	// administrator notice. The passkey ceremony still runs and runtime
	// mTLS/trust-bundle errors still fail the enrollment. Per §6.5.
	NoSystemTrust bool

	// RotateCLI requests an mTLS CLI rotation of a complete local identity:
	// a new certificate under a new CLI session. It is the only path that
	// rotates; a certificate past its renewal time is renewed in place
	// instead (RenewCLIIdentityIfDue). At most one rotation per run.
	RotateCLI bool

	// CAFingerprint, when non-empty, pins the expected SHA-256 fingerprint
	// of the gateway root CA. The coordinator verifies any received trust
	// bundle against it before committing.
	CAFingerprint string

	// DeviceLinkKey, when non-empty, pins the Gateway Root CA SHA-256
	// fingerprint during TLS 1.3 handshake verification and authorizes
	// pre-mTLS CLI recovery request creation on a remote host that does not
	// already possess the Gateway CA bundle.
	DeviceLinkKey string

	// PasskeyTimeout, when zero, uses the registrar's default. Allows
	// callers (e.g., demos) to shorten or extend the browser ceremony
	// wait.
	PasskeyTimeout time.Duration

	// SkipPasskey suppresses the passkey ceremony. This is NOT exposed as a
	// CLI flag (per the fixed decision "no --skip-passkey"); it exists for
	// internal callers that already hold a valid passkey. The command layer
	// must never set this from a user flag. Headless implies SkipPasskey.
	SkipPasskey bool

	// Headless opts into a CLI-only identity: the passkey ceremony is
	// skipped and recovery approval is delegated to an already-enrolled CLI
	// via `ztd auth approve-recovery <token>` instead of opening a browser.
	// The resulting identity is mTLS-only and cannot authenticate to the
	// Console SPA. Headless implies SkipPasskey but also drives the
	// recovery-branch output change (printing the approve-recovery command
	// instead of opening a browser). CLI-session callers (`ztd login`,
	// `mcp agent run` without L3) build these options with CLILoginOptions.
	Headless bool

	// PasskeyIfMissing runs OS trust installation, the browser-restart gate,
	// and the passkey ceremony only when the gateway reports that the
	// session's user has no registered passkey. A user who already holds a
	// passkey finishes headless once the CLI credentials are in place. It is
	// for CLI sessions under a posture that requires L3, where every
	// governed action needs a passkey approval. Mutually exclusive with
	// Headless and SkipPasskey; PostureLoginOptions builds it.
	PasskeyIfMissing bool

	// PersistCLIKey opts into persistent sealed storage
	// (.ztd/secrets/.cli_identity.sealed under the isolated identity keystore)
	// on headless hosts without an OS keyring, instead of the default in-memory
	// CLI identity session agent.
	PersistCLIKey bool
}

// CLILoginOptions returns the options for a headless CLI session: no OS
// trust installation, no passkey ceremony, and recovery delegated to an
// already-enrolled CLI. It is the single definition shared by `ztd login`
// and every CLI-only caller that ensures a CLI identity.
func CLILoginOptions(rotateCLI bool) EnrollmentOptions {
	return EnrollmentOptions{
		NoSystemTrust: true,
		RotateCLI:     rotateCLI,
		Headless:      true,
	}
}

// PostureLoginOptions returns the options for a CLI session against a
// gateway running under posture. Without L3 it is a headless CLI login
// (CLILoginOptions). Under ratify and notary L3 approval needs a passkey, so
// the session also registers one when the user does not hold one yet.
func PostureLoginOptions(posture constants.Posture) EnrollmentOptions {
	if !posture.RequiresL3() {
		return CLILoginOptions(false)
	}
	return EnrollmentOptions{PasskeyIfMissing: true}
}
