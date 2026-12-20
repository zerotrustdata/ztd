// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// TruncatedOutputFormat is the format string used when large command output is
// head/tail truncated before storage. %d is the number of bytes skipped.
const TruncatedOutputFormat = "%s\n\n[TRUNCATED: %d bytes skipped]\n\n%s"
