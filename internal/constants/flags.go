// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package constants

// Flag groups CLI flag name constants. Registered on the 'mcp stdio'
// subcommand, not as root persistent flags — see plan:
// replace-env-vars-with-global-flags.
var Flag = struct {
	ClientCert          string
	ClientKey           string
	CABundle            string
	GatewayURL          string
	App                 string
	Check               string
	AcceptUnrecoverable string
	LinkKey             string
	PersistCLIKey       string
	GatewayHost         string
}{
	ClientCert:          "client-cert",
	ClientKey:           "client-key",
	CABundle:            "ca-bundle",
	GatewayURL:          "gateway-url",
	App:                 "app",
	Check:               "check",
	AcceptUnrecoverable: "accept-unrecoverable",
	LinkKey:             "link-key",
	PersistCLIKey:       "persist-cli-key",
	GatewayHost:         "gateway-host",
}
