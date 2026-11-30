// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest/llamaserver"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestGatewayBuild_ManagedInferenceSpawnsNothingUntilStart(t *testing.T) {
	managed := llamaserver.NewManaged(t, llamaserver.Control{})
	ls := newTestGatewayService(t, testGatewayOpts{inference: managed.InferenceConfig()})
	require.NotNil(t, ls.llamaCppServer, "the builder constructs the managed llama-server")

	// The supervisor would have spawned within a poll interval; give it ten.
	time.Sleep(10 * constants.InferenceLlamaCppReadyPollInterval)
	assert.Empty(t, managed.Records(t), "build must not start llama-server")

	require.NoError(t, ls.Stop(context.Background()))
	assert.Empty(t, managed.Records(t), "stopping an unstarted Gateway must not start llama-server")
}

func TestGatewayModeService_StopAfterManagedInferenceLeavesNoServerProcess(t *testing.T) {
	managed := llamaserver.NewManaged(t, llamaserver.Control{})
	ls := newTestGatewayService(t, testGatewayOpts{inference: managed.InferenceConfig()})
	ctx, cancel := context.WithCancel(testutil.Context(t))
	defer cancel()
	errChan := make(chan error, 1)
	go func() { errChan <- ls.Start(ctx) }()
	select {
	case <-ls.Ready():
	case <-time.After(llamaserver.ReadyWait):
		t.Fatal("the Gateway never became ready")
	}
	llamaserver.AwaitReady(t, ls.inferenceProvider)
	_, err := ls.inferenceProvider.Generate(testutil.Context(t), llamaserver.GenerateRequest())
	require.NoError(t, err)
	records := managed.Records(t)
	require.Len(t, records, 1)
	require.Len(t, records[0].Workers, 1, "the generate started a model worker")

	cancel()
	require.NoError(t, <-errChan)
	require.NoError(t, ls.Stop(context.Background()))

	testutil.RequireProcessesGone(t, managed.RecordedPIDs(t)...)
	require.NoError(t, netutil.CheckTCPPortAvailable(managed.Port))
}

func TestGatewayModeService_ReportsManagedRuntimeConfig(t *testing.T) {
	managed := llamaserver.NewManaged(t, llamaserver.Control{})
	inference := managed.InferenceConfig()
	inference.LlamaCppTuning = config.LlamaCppTuning{CtxSize: 65536, Parallel: 1}
	ls := newTestGatewayService(t, testGatewayOpts{inference: inference})

	doc, err := ls.GetRegistrationService().GetOperator(testutil.Context(t), string(constants.DocIDEmbeddedOperator))
	require.NoError(t, err)

	runtimeConfig := doc.GetRuntimeConfig()
	require.NotNil(t, runtimeConfig)
	assert.True(t, runtimeConfig.GetInferenceLlamacppManaged())
	assert.Equal(t, managed.InferenceConfig().LlamaCppEndpoint, runtimeConfig.GetInferenceLlamacppEndpoint())
	assert.Equal(t, managed.ModelRoot, runtimeConfig.GetInferenceLlamacppModelRoot())
	assert.Empty(t, runtimeConfig.GetInferenceOllamaEndpoint())
	assert.Equal(t, int32(65536), runtimeConfig.GetInferenceLlamacppTuning().GetCtxSize())
	assert.Equal(t, int32(1), runtimeConfig.GetInferenceLlamacppTuning().GetParallel())
}
