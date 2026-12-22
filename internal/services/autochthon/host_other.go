// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package autochthon

func readHostFacts() hostFacts {
	return hostFacts{}
}
