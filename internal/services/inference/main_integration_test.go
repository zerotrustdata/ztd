// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package inference

import (
	"context"
	"log/slog"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest/llamaserver"
)

func TestMain(m *testing.M) {
	llamaserver.IfRequested()
	runLlamaCppServerOwnerIfRequested()
	os.Exit(m.Run())
}

// llamaCppServerOwnerArg selects the owner helper: a process that supervises
// a fake llama-server and is then killed by an owner-crash test. Its argv is
// llamaCppServerOwnerArg <server-bin> <model-root> <runtime-root> <port>.
const llamaCppServerOwnerArg = "llamacpp-server-owner"

// llamaCppServerOwnerLifetime bounds a helper the test never kills.
const llamaCppServerOwnerLifetime = 2 * time.Minute

// managedLlamaCppConfig is the managed llama.cpp config a supervisor test
// runs with.
func managedLlamaCppConfig(bin, modelRoot string, port int) config.InferenceConfig {
	return config.InferenceConfig{
		Enabled:           true,
		Provider:          constants.InferenceProviderLlamaCpp,
		LlamaCppManaged:   true,
		LlamaCppEndpoint:  "http://" + net.JoinHostPort(constants.LocalhostIP, strconv.Itoa(port)),
		LlamaCppModelRoot: modelRoot,
		LlamaCppServerBin: bin,
		LlamaCppPort:      port,
	}
}

// runLlamaCppServerOwnerIfRequested runs the owner helper and exits when this
// process was started as one. It starts the supervisor, waits for the router,
// and generates once so the router starts a model worker.
func runLlamaCppServerOwnerIfRequested() {
	if len(os.Args) != 6 || os.Args[1] != llamaCppServerOwnerArg {
		return
	}
	port, err := strconv.Atoi(os.Args[5])
	if err != nil {
		os.Exit(2)
	}
	logger := slog.New(slog.DiscardHandler)
	fileSvc, err := fs.NewRuntimeFileService(os.Args[4], logger)
	if err != nil {
		os.Exit(2)
	}
	cfg := managedLlamaCppConfig(os.Args[2], os.Args[3], port)
	server, err := NewLlamaCppServer(cfg, fileSvc, logger)
	if err != nil {
		os.Exit(2)
	}
	provider, err := NewProvider(cfg, server, logger)
	if err != nil {
		os.Exit(2)
	}
	ctx := context.Background()
	if err := server.Start(ctx); err != nil {
		os.Exit(2)
	}
	deadline := time.Now().Add(llamaCppServerOwnerLifetime)
	for time.Now().Before(deadline) {
		if _, err := provider.Status(ctx); err == nil {
			_, _ = provider.Generate(ctx, models.GenerateRequest{Model: llamaserver.Model, Messages: textInferenceMessages("hi")})
			break
		}
		time.Sleep(constants.InferenceLlamaCppReadyPollInterval)
	}
	time.Sleep(time.Until(deadline))
	os.Exit(0)
}
