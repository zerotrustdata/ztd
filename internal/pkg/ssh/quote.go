// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package ssh

import "strings"

// QuoteArg quotes one literal argument for a POSIX shell, including embedded
// single quotes. It is also used when displaying commands for a user to paste.
func QuoteArg(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
}
