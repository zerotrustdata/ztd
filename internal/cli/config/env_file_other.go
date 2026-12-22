// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package config

import "os"

func openEnvFile(path string) (*os.File, error)      { return os.Open(path) }
func validateEnvFileMetadata(info os.FileInfo) error { return nil }
