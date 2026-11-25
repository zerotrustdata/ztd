// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package llamaserver

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// ReadyWait bounds how long a test waits for a supervised fake router to
// become ready, or to come back after a crash.
const ReadyWait = 30 * time.Second

// StatusProvider is the part of an inference provider AwaitReady uses.
type StatusProvider interface {
	Status(ctx context.Context) (*models.BackendStatus, error)
}

// AwaitReady waits until a request through provider reaches the router.
func AwaitReady(tb testing.TB, provider StatusProvider) {
	tb.Helper()
	require.Eventually(tb, func() bool {
		_, err := provider.Status(testutil.Context(tb))
		return err == nil
	}, ReadyWait, constants.InferenceLlamaCppReadyPollInterval, "the managed router never became ready")
}

// GenerateRequest is a one-message request for Model. The fake router starts
// a model worker for it.
func GenerateRequest() models.GenerateRequest {
	return models.GenerateRequest{Model: Model, Messages: []*operatorv1.InferenceMessage{{
		Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
		Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "hi"}}},
	}}}
}

// Managed is one managed llama.cpp runtime served by the fake: a model root
// holding Model, the running test binary as llama-server, and a free loopback
// port that is never the managed default. The test package's TestMain must
// call IfRequested.
type Managed struct {
	Bin       string
	ModelRoot string
	Port      int
}

// NewManaged creates a model root holding Model with control written to it,
// and picks a free port. Its cleanup kills every fake router and model worker
// the root recorded, so a failed test never leaves one running.
func NewManaged(tb testing.TB, control Control) Managed {
	tb.Helper()
	bin, err := os.Executable()
	require.NoError(tb, err)
	modelRoot := testutil.TempDir(tb)
	require.NoError(tb, os.WriteFile(filepath.Join(modelRoot, Model+".gguf"), inferencetest.GGUF(Model), constants.PermFilePrivate))
	require.NoError(tb, WriteControl(modelRoot, control))
	m := Managed{Bin: bin, ModelRoot: modelRoot, Port: freePort(tb)}
	tb.Cleanup(func() {
		records, _ := ReadRecords(modelRoot)
		for _, pid := range recordedPIDs(records) {
			testutil.KillPID(pid)
		}
	})
	return m
}

// InferenceConfig is the managed llama.cpp inference config of m.
func (m Managed) InferenceConfig() config.InferenceConfig {
	return InferenceConfig(m.Bin, m.ModelRoot, m.Port)
}

// Records returns the records of every fake router started over m's root.
func (m Managed) Records(tb testing.TB) []Record {
	tb.Helper()
	records, err := ReadRecords(m.ModelRoot)
	require.NoError(tb, err)
	return records
}

// RecordedPIDs returns every router and model worker PID recorded over m's
// root.
func (m Managed) RecordedPIDs(tb testing.TB) []int {
	tb.Helper()
	return recordedPIDs(m.Records(tb))
}

// InferenceConfig is the managed llama.cpp inference config that serves the
// model root with bin on the loopback port, as config.Load resolves it.
func InferenceConfig(bin, modelRoot string, port int) config.InferenceConfig {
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

func recordedPIDs(records []Record) []int {
	var pids []int
	for _, record := range records {
		pids = append(pids, record.PID)
		pids = append(pids, record.Workers...)
	}
	return pids
}

func freePort(tb testing.TB) int {
	tb.Helper()
	for {
		port, reservation, err := netutil.ReserveTCPPort()
		require.NoError(tb, err)
		require.NoError(tb, reservation.Close())
		if port != constants.InferenceLlamaCppManagedDefaultPort {
			return port
		}
	}
}
