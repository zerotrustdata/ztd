// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package explorer

import (
	"embed"
	"io/fs"
)

//go:embed static
var staticFS embed.FS

// StaticFS returns the embedded evaluation explorer production assets.
func StaticFS() (fs.FS, error) {
	return fs.Sub(staticFS, "static")
}
