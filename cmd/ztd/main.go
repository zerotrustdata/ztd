// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	clicmd "github.com/zerotrustdata/ztd/internal/cli/cmd"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
)

// Version information (set via ldflags during build)
var (
	version        string = string(constants.VersionStabilityDev)
	buildID        string = string(constants.SystemHealthUnknown)
	buildTime      string = string(constants.SystemHealthUnknown)
	platform       string = string(constants.SystemHealthUnknown)
	sourceRevision string = string(constants.SystemHealthUnknown)
	sourceTreeHash string = string(constants.SystemHealthUnknown)
)

// @title			ztd Gateway API
// @version		1.19.1
// @description	Zero-trust execution and evidence platform Gateway HTTPS/mTLS API covering L1-L5 governance, post-quantum ML-DSA-65 / ML-KEM-768 PKI, WebAuthn passkey L3 approvals, Operator control plane, audit receipts, observability, public feed, and evaluation management.
// @license.name	Apache-2.0
// @license.url	https://www.apache.org/licenses/LICENSE-2.0
// @BasePath		/
func main() {
	// Intercept sandbox re-exec invocations before Cobra or background goroutines start.
	if sandbox.MaybeRunHelperMain() {
		return
	}
	clicmd.ExecuteWithVersionInfo(serve.VersionInfo{
		Version:             version,
		BuildID:             buildID,
		BuildTime:           buildTime,
		Platform:            platform,
		SourceRevision:      sourceRevision,
		SourceTreeStateHash: sourceTreeHash,
	})
}
