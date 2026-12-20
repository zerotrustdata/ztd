// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// ScrubTokenPrefix opens every reversible scrub token ({{UEI_<owner>_<N>}}).
// The egress scrubber replaces a sensitive value a governed read returns with
// such a token, so a model sees the token, never the value.
const ScrubTokenPrefix = "{{UEI_"
