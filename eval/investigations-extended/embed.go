// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package investigationsextended holds the expanded corpus of planted-fault
// production-outage and cybersecurity DFIR investigation scenarios.
package investigationsextended

import "embed"

//go:embed *.json
var FS embed.FS
