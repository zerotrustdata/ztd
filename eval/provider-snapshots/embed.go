// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package providersnapshots holds frozen, release-pinned hosted provider
// model/pricing/deprecation snapshots used by on-demand provider drift checks.
package providersnapshots

import "embed"

//go:embed v1.14.0-hosted-providers.json
var FS embed.FS
