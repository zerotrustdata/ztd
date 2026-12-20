// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package providersnapshots holds frozen, release-pinned hosted provider
// model/pricing/deprecation snapshots used by on-demand provider drift checks.
package providersnapshots

import "embed"

//go:embed v1.14.0-hosted-providers.json
var FS embed.FS
