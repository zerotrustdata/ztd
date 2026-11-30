// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// stageRecordingDispatcher answers every llama.cpp stage as completed and
// records the payloads; any other action fails the test's dispatch.
type stageRecordingDispatcher struct {
	staged []*operatorv1.LlamaCppModelStageRequested
}

func (d *stageRecordingDispatcher) DispatchOllamaModelCommand(_ context.Context, request evaluation.OllamaModelCommandDispatchRequest) (*evaluation.OllamaModelCommandDispatchResult, error) {
	if request.ActionType != constants.ActionTypeLlamaCppModelStage {
		return nil, fmt.Errorf("unexpected action %s: %w", request.ActionType, constants.ErrEvaluationDispatchFailed)
	}
	var stage operatorv1.LlamaCppModelStageRequested
	if err := proto.Unmarshal(request.Payload, &stage); err != nil {
		return nil, err
	}
	d.staged = append(d.staged, &stage)
	return &evaluation.OllamaModelCommandDispatchResult{
		Status:      200,
		Success:     true,
		StageResult: &operatorv1.LlamaCppModelStageResult{ExecutionId: stage.GetExecutionId(), Status: operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED},
	}, nil
}

func llamaCppInferenceOperators(managed bool) []*operatorv1.OperatorDocument {
	return []*operatorv1.OperatorDocument{{
		Id:                "inf-1",
		OperatorSessionId: "inference-session",
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:              []string{string(constants.OperatorCapabilityInference)},
			InferenceLlamacppEndpoint: "http://127.0.0.1:11480",
			InferenceLlamacppManaged:  managed,
		},
	}}
}

func pullDepsWithDispatcher(root string, operators []*operatorv1.OperatorDocument, dispatcher evaluation.OllamaModelCommandDispatcher) nativeEvalDeps {
	deps := testDeps(root)
	deps.modelMaintenance = func(*cobra.Command, nativeEvalDeps) (governedModelMaintenanceEnv, error) {
		return governedModelMaintenanceEnv{
			Maintenance: evaluation.OllamaModelMaintenanceContext{
				TargetOperatorSessionID: "inference-session",
				CaseID:                  "eval-models-maintenance",
				NewID:                   func(prefix string) string { return prefix + "-1" },
			},
			ModelDispatcher: dispatcher,
			operators:       operators,
		}, nil
	}
	return deps
}

func writePullCatalog(t *testing.T, root string, entries ...evaluation.ModelPullEntry) {
	t.Helper()
	data, err := json.Marshal(evaluation.ModelPullCatalog{Description: "test", Models: entries})
	require.NoError(t, err)
	path := filepath.Join(root, evaluation.DefaultModelPullCatalogRelPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), constants.PermDirStandard))
	require.NoError(t, os.WriteFile(path, data, constants.PermFilePrivate))
}

func runPullCmd(t *testing.T, deps nativeEvalDeps, root string, args ...string) (string, error) {
	t.Helper()
	command := evalCmdWithConfig(deps)
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetArgs(append(append([]string{"models", "pull"}, args...), "--project-root", root))
	err := command.Execute()
	return out.String(), err
}

func pinnedPullEntry() evaluation.ModelPullEntry {
	return evaluation.ModelPullEntry{
		VariantID:      "acme-4b",
		ServedModelTag: "hf.co/acme/Acme-4B-GGUF:Q4_K_M",
		ModelFamily:    "acme",
		ParameterCount: "4000000000",
		Staging: evaluation.ModelPullStaging{
			Method:          "ollama_hf_pull",
			OllamaPull:      "hf.co/acme/Acme-4B-GGUF:Q4_K_M",
			HFGGUFRepo:      "acme/Acme-4B-GGUF",
			HFGGUFRevision:  strings.Repeat("c3", 20),
			LlamaCppModelID: "Acme-4B-Q4_K_M",
			HFGGUFFiles:     []evaluation.ModelPullFile{{Path: "Acme-4B-Q4_K_M.gguf", SHA256: strings.Repeat("4d", 32), SizeBytes: 2048}},
		},
	}
}

func TestModelsPull_LlamaCppOperatorDispatchesStageAction(t *testing.T) {
	root := testutil.TempDir(t)
	writePullCatalog(t, root, pinnedPullEntry())
	dispatcher := &stageRecordingDispatcher{}

	out, err := runPullCmd(t, pullDepsWithDispatcher(root, llamaCppInferenceOperators(true), dispatcher), root, "hf.co/acme/Acme-4B-GGUF:Q4_K_M", "--timeout", "2h")
	require.NoError(t, err, out)
	require.Len(t, dispatcher.staged, 1)
	stage := dispatcher.staged[0]
	assert.Equal(t, "Acme-4B-Q4_K_M", stage.GetModelId())
	assert.Equal(t, "acme/Acme-4B-GGUF", stage.GetHfRepo())
	assert.Equal(t, strings.Repeat("c3", 20), stage.GetRevision())
	assert.Equal(t, int32(7200), stage.GetTimeoutSeconds())
	require.Len(t, stage.GetFiles(), 1)
	assert.Equal(t, "Acme-4B-Q4_K_M.gguf", stage.GetFiles()[0].GetPath())
	assert.Equal(t, strings.Repeat("4d", 32), stage.GetFiles()[0].GetSha256())
	assert.Equal(t, int64(2048), stage.GetFiles()[0].GetSizeBytes())
	assert.Contains(t, out, "Pulled Acme-4B-Q4_K_M")
}

func TestModelsPull_UnmanagedLlamaCppOperatorFailsBeforeDispatch(t *testing.T) {
	root := testutil.TempDir(t)
	writePullCatalog(t, root, pinnedPullEntry())
	dispatcher := &stageRecordingDispatcher{}

	_, err := runPullCmd(t, pullDepsWithDispatcher(root, llamaCppInferenceOperators(false), dispatcher), root, "hf.co/acme/Acme-4B-GGUF:Q4_K_M")
	require.ErrorIs(t, err, constants.ErrModelStageManagedRuntimeRequired)
	assert.Empty(t, dispatcher.staged)
}
