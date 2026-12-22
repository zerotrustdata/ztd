// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package logging

func isPlatformConnectionRefused(error) bool { return false }
func isPlatformConnectionReset(error) bool   { return false }
