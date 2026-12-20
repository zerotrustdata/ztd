// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package redteamtechniques holds the frozen, citation-backed red-team
// technique library used to seed Nemesis missions and future injection suites.
package redteamtechniques

import "embed"

//go:embed techniques.json
var FS embed.FS
