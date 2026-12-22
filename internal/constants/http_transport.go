// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// GatewayHTTP2MaxConcurrentStreams is a Go runtime transport limit, not a
// wire-contract constant. It accommodates the supported 5,000-Operator fleet
// plus the embedded Operator and concurrent control-plane requests on one
// connection, avoiding a TCP dial burst at the standard library stream limit.
const GatewayHTTP2MaxConcurrentStreams = 8192
