// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package serve

// VersionInfo holds build-time version and provenance metadata passed
// from cmd/ztd/main.go. SourceRevision and SourceTreeStateHash are stamped
// by the Makefile (full commit hash and the canonical source-tree digest);
// a plain `go build` leaves them at their "unknown" defaults while the
// toolchain's own vcs stamping still covers SourceRevision.
type VersionInfo struct {
	Version             string
	BuildID             string
	BuildTime           string
	Platform            string
	SourceRevision      string
	SourceTreeStateHash string
}
