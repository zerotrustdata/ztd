// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package auth

import (
	"context"
	"crypto"
	"crypto/mldsa"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func CLIAgentSocketPath(fs.RuntimeFileService) (string, error) {
	return "", constants.ErrCLIKeyStoreUnsupported
}

func ServeCLIKeyAgent(context.Context, string) error {
	return constants.ErrCLIKeyStoreUnsupported
}

type cliKeyAgentClient struct{}

func (*cliKeyAgentClient) send(cliAgentRequest) (cliAgentResponse, error) {
	return cliAgentResponse{}, constants.ErrCLIKeyStoreUnsupported
}

func cliKeyAgentSupported() bool { return false }

func loadAgentCLISigner(string) (crypto.Signer, error) {
	return nil, constants.ErrCLIKeyNotFound
}

func storeAgentCLIKey(context.Context, string, *mldsa.PrivateKey, time.Time) error {
	return constants.ErrCLIKeyStoreUnsupported
}

func deleteAgentCLIKey(string) error { return nil }

func agentCLIKeyExists(string) (bool, error) { return false, nil }
