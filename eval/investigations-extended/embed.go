// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package investigationsextended holds the expanded corpus of planted-fault
// production-outage and cybersecurity DFIR investigation scenarios.
package investigationsextended

import "embed"

//go:embed *.json
var FS embed.FS
