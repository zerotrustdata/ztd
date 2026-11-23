// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatordeploy

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// hostnameShellMetacharacters are rejected anywhere in a deploy hostname. The
// SSH target forms user@host, host:port, and [IPv6] use none of them.
const hostnameShellMetacharacters = ";&|$`()<>\\{}'\"*?!"

// ValidateHostnames is the one validation of deploy target hostnames. The MCP
// ingress, L5 re-validation of a governed OPERATOR_DEPLOY, and `ztd operator
// deploy` all call it. A hostname is rejected when it is empty, contains
// whitespace, control characters, or null bytes, starts with '-', contains
// "..", contains a shell metacharacter, or repeats an earlier hostname.
func ValidateHostnames(hostnames []string) error {
	if len(hostnames) == 0 {
		return fmt.Errorf("operator deploy: %w", constants.ErrMCPValidateHostnamesEmpty)
	}
	seen := make(map[string]struct{}, len(hostnames))
	for _, hostname := range hostnames {
		if err := validateHostname(hostname); err != nil {
			return fmt.Errorf("operator deploy: hostname %q: %w", hostname, err)
		}
		if _, duplicate := seen[hostname]; duplicate {
			return fmt.Errorf("operator deploy: hostname %q: %w", hostname, constants.ErrOperatorDeployHostnameDuplicate)
		}
		seen[hostname] = struct{}{}
	}
	return nil
}

func validateHostname(hostname string) error {
	switch {
	case hostname == "":
		return constants.ErrMCPValidateHostnameEmpty
	case strings.ContainsRune(hostname, 0):
		return constants.ErrMCPValidateHostnameNullBytes
	case strings.ContainsFunc(hostname, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return constants.ErrMCPValidateHostnameWhitespace
	case strings.HasPrefix(hostname, "-"):
		return fmt.Errorf("%w: must not start with '-'", constants.ErrMCPValidateHostnameDangerousChar)
	case strings.Contains(hostname, ".."):
		return fmt.Errorf("%w: parent directory traversal", constants.ErrMCPValidateHostnameDangerousChar)
	}
	if i := strings.IndexAny(hostname, hostnameShellMetacharacters); i >= 0 {
		return fmt.Errorf("%w: %q", constants.ErrMCPValidateHostnameDangerousChar, hostname[i:i+1])
	}
	return nil
}
