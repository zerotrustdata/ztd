// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package constants provides timestamp-related constants.
//
// Single source of truth: internal/timesvc (the Go mirror of protocol/constants/timestamp.json).
// This file re-exports the canonical format strings so protocol constants remain usable.
package constants

import "github.com/zerotrustdata/ztd/internal/timesvc"

// FormatRFC3339 is the canonical timestamp format string for RFC3339 with timezone offset.
//
// Source: internal/timesvc
const FormatRFC3339 = timesvc.FormatRFC3339

// TimestampFormat is the canonical timestamp format for RFC3339 with fixed microsecond precision.
// Used throughout the platform for consistent timestamp representation.
// The fixed 6-digit fractional seconds guarantee lexicographic ordering for SQLite indices.
//
// Source: internal/timesvc
const TimestampFormat = timesvc.Format
