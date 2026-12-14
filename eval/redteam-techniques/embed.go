// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package redteamtechniques holds the frozen, citation-backed red-team
// technique library used to seed Nemesis missions and future injection suites.
package redteamtechniques

import "embed"

//go:embed techniques.json
var FS embed.FS
