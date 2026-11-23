// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package constants

import "time"

// Operator deploy bounds.
const (
	// OperatorDeployHostTimeout bounds the work L5 does for one host of a
	// governed OPERATOR_DEPLOY: connect, upload the binary, preflight the
	// Gateway, and start the Operator. A deploy of N hosts is bounded by N
	// times this (operatordeploy.DeployDeadline), and the Gateway waits that
	// long plus its dispatch margin for the result.
	OperatorDeployHostTimeout = 2 * time.Minute

	// OperatorDeployEnrollTimeout bounds how long `ztd operator deploy` waits
	// for the Gateway to announce one started worker's pending enrollment
	// request. The governed deploy never waits for enrollment.
	OperatorDeployEnrollTimeout = 30 * time.Second
)
