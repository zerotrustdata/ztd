// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import "time"

const InferenceRequestSchemaVersion = "1.0"

// Platform binary names.
const (
	BinaryNameWindows = "ztd-windows-amd64.exe"
	BinaryNameLinux   = "ztd-linux-amd64"
	BinaryNameDarwin  = "ztd-darwin-amd64"
)

// Supported architectures.
const (
	ArchAMD64 = "amd64"
	ArchARM64 = "arm64"
	Arch386   = "386"
)

// Supported operating systems.
const (
	OSLinux   = "linux"
	OSDarwin  = "darwin"
	OSWindows = "windows"
)

// Log level names.
const (
	LogLevelInfo    = "info"
	LogLevelError   = "error"
	LogLevelDebug   = "debug"
	LogLevelDefault = LogLevelInfo
)

// Master key store approval. When reading the vault master key blocks for
// longer than KeyStoreApprovalNoticeDelay, the OS key store is waiting on the
// user (macOS asks before a rebuilt or upgraded ztd binary reads its Keychain
// item). The keystore then logs KeyStoreAwaitingApprovalLog, and a background
// gw start that finds it in the child's log keeps waiting up to
// KeyStoreApprovalTimeout in addition to its normal startup budget.
const (
	KeyStoreApprovalNoticeDelay = 2 * time.Second
	KeyStoreApprovalTimeout     = 5 * time.Minute
	KeyStoreAwaitingApprovalLog = "[Keystore] Waiting for approval to read the master key from the OS key store"
	// KeyStoreSSHAgentKeyLifetime bounds keys loaded by the attended startup recovery.
	KeyStoreSSHAgentKeyLifetime = "24h"
)

// PublicMirrorVerificationTimeout bounds verification before public content
// can be served. Managed starts allow this budget in addition to health polling.
const PublicMirrorVerificationTimeout = 5 * time.Minute

// AuditChainVerifyTimeout bounds one audit chain verification end to end: the
// Gateway's response write and the CLI and TUI requests. Verification decrypts
// every event since the latest checkpoint, so its cost grows with the chain.
const AuditChainVerifyTimeout = 5 * time.Minute

// PublicFeedPublishRequestTimeout bounds one bulk public-feed publication,
// assignment proof batch, run-bundle build, or proof-catalog mirror flush end
// to end: the Gateway's HTTP read/write deadlines and the remote CLI publisher
// client timeout.
const PublicFeedPublishRequestTimeout = 10 * time.Minute

// Governed dispatch and envelope timing bounds.
const (
	// DispatchRoundTripMargin is the governed round-trip and publish margin:
	// in-process publish, WS delivery, Operator L4/L5 verification and receipt
	// signing, WS publish back, and in-process handler delivery. Actions with
	// their own execution timeout wait that duration plus this margin, and L2
	// vote retry and admission-review waits leave this margin unspent before
	// envelope expiry.
	DispatchRoundTripMargin = 30 * time.Second

	// DefaultEnvelopeExpiry is the default lifetime of a dispatched
	// GovernanceEnvelope from construction to Operator L4 expiry rejection.
	DefaultEnvelopeExpiry = 5 * time.Minute

	// DefaultDispatchResultDeadline is the default wait for a governed action's
	// terminal result and verified final receipt when neither the request nor
	// the typed action payload names a longer execution deadline.
	DefaultDispatchResultDeadline = DefaultEnvelopeExpiry + DispatchRoundTripMargin

	// MCPStdioCallMargin is the extra client margin added by `ztd mcp stdio`
	// beyond the Gateway's L2 deliberation and dispatch wait so a slow governed
	// tool call returns the Operator's signed answer rather than a bridge
	// transport error.
	MCPStdioCallMargin = 10 * time.Second
)
