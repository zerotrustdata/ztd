// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package pubsub

import (
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	govpkg "github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	runtimefs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest/llamaserver"
	pubsubtest "github.com/zerotrustdata/ztd/internal/services/pubsub/pubsubtest"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	stageTestRepo     = "acme/Staged-4B-GGUF"
	stageTestModelID  = "Staged-4B-Q4_K_M"
	stageTestShard    = "Staged-4B-Q4_K_M.gguf"
	stageTestMMProj   = "mmproj-Staged-4B-F16.gguf"
	stageTestMessage  = "msg-llamacpp-stage-1"
	stageTestSession  = "sess-llamacpp-stage"
	stageTestRevision = "0123456789abcdef0123456789abcdef01234567"
)

// stageHub is a TLS fake Hugging Face hub that redirects every resolve
// request to a second TLS host, as the hub redirects to its CDN.
type stageHub struct {
	hub, cdn *httptest.Server
	roots    *x509.CertPool
	// files maps a repository path to the bytes the CDN serves for it.
	files map[string][]byte

	mu sync.Mutex
	// requests are the hub paths requested; credentialed counts requests
	// that carried an Authorization header to either host.
	requests     []string
	credentialed int
	// redirectTo, when set, replaces the CDN URL in the hub's redirect.
	redirectTo string
}

func newStageHub(t *testing.T, files map[string][]byte) *stageHub {
	t.Helper()
	h := &stageHub{files: files}
	h.cdn = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.noteCredential(r)
		content, ok := h.files[strings.TrimPrefix(r.URL.Path, "/cdn/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(content)
	}))
	t.Cleanup(h.cdn.Close)
	resolvePrefix := "/" + stageTestRepo + "/resolve/" + stageTestRevision + "/"
	h.hub = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.noteCredential(r)
		h.mu.Lock()
		h.requests = append(h.requests, r.URL.Path)
		target := h.redirectTo
		h.mu.Unlock()
		filePath, ok := strings.CutPrefix(r.URL.Path, resolvePrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if target == "" {
			target = h.cdn.URL
		}
		http.Redirect(w, r, target+"/cdn/"+filePath, http.StatusFound)
	}))
	t.Cleanup(h.hub.Close)
	h.roots = x509.NewCertPool()
	h.roots.AddCert(h.hub.Certificate())
	h.roots.AddCert(h.cdn.Certificate())
	return h
}

func (h *stageHub) noteCredential(r *http.Request) {
	if r.Header.Get(constants.HeaderAuthorization) == "" {
		return
	}
	h.mu.Lock()
	h.credentialed++
	h.mu.Unlock()
}

func (h *stageHub) credentialedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.credentialed
}

func (h *stageHub) requestCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.requests)
}

func stageFile(repoPath string, content []byte) *operatorv1.LlamaCppModelStageFile {
	digest := sha256.Sum256(content)
	return &operatorv1.LlamaCppModelStageFile{Path: repoPath, Sha256: hex.EncodeToString(digest[:]), SizeBytes: int64(len(content))}
}

// stageTestFiles are a model shard and a projector held in a repository
// subdirectory, so a stage must flatten repository paths.
func stageTestFiles() map[string][]byte {
	return map[string][]byte{
		stageTestShard:              inferencetest.GGUF(stageTestModelID),
		"mmproj/" + stageTestMMProj: inferencetest.GGUF("mmproj"),
	}
}

func stageRequest(files map[string][]byte) *operatorv1.LlamaCppModelStageRequested {
	request := &operatorv1.LlamaCppModelStageRequested{
		ExecutionId: "exec-stage-1",
		ModelId:     stageTestModelID,
		HfRepo:      stageTestRepo,
		Revision:    stageTestRevision,
	}
	paths := make([]string, 0, len(files))
	for repoPath := range files {
		paths = append(paths, repoPath)
	}
	slices.Sort(paths)
	for _, repoPath := range paths {
		request.Files = append(request.Files, stageFile(repoPath, files[repoPath]))
	}
	return request
}

func stageMessage(t *testing.T, request *operatorv1.LlamaCppModelStageRequested) *PubSubCommandMessage {
	t.Helper()
	return &PubSubCommandMessage{
		ID:                stageTestMessage,
		EventType:         constants.Event.Operator.LlamaCppModelStage.Requested,
		OperatorSessionID: stageTestSession,
		Payload:           mustMarshalProto(t, request),
	}
}

type llamaCppStageEnv struct {
	svc      *LlamaCppMaintenanceService
	client   *pubsubtest.MockOperatorPubSubClient
	managed  llamaserver.Managed
	hub      *stageHub
	cfg      *config.Config
	provider inference.Provider
	server   *inference.LlamaCppServer
}

// newLlamaCppStageEnv runs a managed fake router that lists the model root
// as it was when the router started, and a stage service that fetches from
// hub.
func newLlamaCppStageEnv(t *testing.T, hub *stageHub) *llamaCppStageEnv {
	t.Helper()
	managed := llamaserver.NewManaged(t, llamaserver.Control{ListModelsDir: true})
	cfg := testutil.NewTestConfig(t)
	cfg.Inference = managed.InferenceConfig()
	logger := testutil.NewTestLogger()
	fileSvc, err := runtimefs.NewRuntimeFileService(testutil.TempDir(t), logger)
	require.NoError(t, err)
	server, err := inference.NewLlamaCppServer(cfg.Inference, fileSvc, logger)
	require.NoError(t, err)
	provider, err := inference.NewProvider(cfg.Inference, server, logger)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, server.Close()) })
	require.NoError(t, server.Start(testutil.Context(t)))
	llamaserver.AwaitReady(t, provider)

	client := pubsubtest.NewMockOperatorPubSubClient()
	svc, err := NewLlamaCppMaintenanceService(cfg, logger, client, mustNewScrubbingSvc(t, logger), storagetest.NewTestEventsStore(t, stageTestSession), provider, server, ModelStageSource{Origin: hub.hub.URL, RootCAs: hub.roots})
	require.NoError(t, err)
	return &llamaCppStageEnv{svc: svc, client: client, managed: managed, hub: hub, cfg: cfg, provider: provider, server: server}
}

func (e *llamaCppStageEnv) stage(t *testing.T, request *operatorv1.LlamaCppModelStageRequested) (*operatorv1.LlamaCppModelStageResult, string, error) {
	t.Helper()
	before := e.client.PublishedCount()
	_, err := e.svc.HandleStageRequest(testutil.Context(t), stageMessage(t, request))
	require.Equal(t, before+1, e.client.PublishedCount(), "exactly one result must be published")
	env := mustUnmarshalGovernanceEnvelope(t, e.client.LastPublished().Data)
	result := &operatorv1.LlamaCppModelStageResult{}
	require.NoError(t, proto.Unmarshal(env.Payload, result))
	assert.Equal(t, stageTestMessage, env.Id, "the result must be correlated with the originating command")
	return result, env.EventType, err
}

// modelRootSnapshot maps every model-root file except the fake's control and
// record files to its content digest.
func (e *llamaCppStageEnv) modelRootSnapshot(t *testing.T) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	require.NoError(t, filepath.WalkDir(e.managed.ModelRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() || name == llamaserver.ControlFilename {
			return nil
		}
		if matched, _ := path.Match(llamaserver.RecordPattern, name); matched || strings.HasSuffix(name, ".record.json.tmp") {
			return nil
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(content)
		rel, _ := filepath.Rel(e.managed.ModelRoot, p)
		snapshot[filepath.ToSlash(rel)] = hex.EncodeToString(digest[:])
		return nil
	}))
	return snapshot
}

func (e *llamaCppStageEnv) requireNoStagingDir(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(e.managed.ModelRoot)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.False(t, strings.HasPrefix(entry.Name(), constants.ModelStageStagingDirPrefix), "staging directory %s left in the model root", entry.Name())
	}
}

func (e *llamaCppStageEnv) routerListsStagedModel(t *testing.T) bool {
	t.Helper()
	status, err := e.svc.provider.Status(testutil.Context(t))
	require.NoError(t, err)
	return slices.Contains(status.Models, stageTestModelID)
}

func TestLlamaCppMaintenanceService_StagesVerifiedFilesIntoModelRoot(t *testing.T) {
	files := stageTestFiles()
	env := newLlamaCppStageEnv(t, newStageHub(t, files))

	result, eventType, err := env.stage(t, stageRequest(files))
	require.NoError(t, err)
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Completed), eventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.GetStatus())
	assert.Equal(t, "exec-stage-1", result.GetExecutionId())

	modelDir := filepath.Join(env.managed.ModelRoot, stageTestModelID)
	for repoPath, content := range files {
		staged, err := os.ReadFile(filepath.Join(modelDir, path.Base(repoPath)))
		require.NoError(t, err, "every pinned file lands flat under the model id")
		assert.Equal(t, content, staged)
	}
	env.requireNoStagingDir(t)
	assert.Len(t, env.hub.requests, len(files), "one hub request per pinned file")
	assert.Zero(t, env.hub.credentialedCount(), "a stage sends no credential to the hub or the CDN")
	assert.True(t, env.routerListsStagedModel(t))

	again, eventType, err := env.stage(t, stageRequest(files))
	require.NoError(t, err, "restaging the same pinned files is a no-op success")
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Completed), eventType)
	assert.False(t, again.GetRouterRestarted(), "a listed model needs no restart")
	assert.Len(t, env.hub.requests, len(files), "a no-op stage fetches nothing")
}

func TestLlamaCppMaintenanceService_DigestMismatchLeavesModelRootUntouched(t *testing.T) {
	files := stageTestFiles()
	hub := newStageHub(t, files)
	env := newLlamaCppStageEnv(t, hub)
	request := stageRequest(files)
	hub.files[stageTestShard] = append([]byte(nil), files[stageTestShard]...)
	hub.files[stageTestShard][len(files[stageTestShard])-1] ^= 0xff
	before := env.modelRootSnapshot(t)

	result, eventType, err := env.stage(t, request)
	require.ErrorIs(t, err, constants.ErrModelStageDigestMismatch)
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Failed), eventType)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, result.GetStatus())
	assert.NotEmpty(t, result.GetErrorType())
	assert.Equal(t, before, env.modelRootSnapshot(t), "the model root is byte-identical after a failed stage")
	env.requireNoStagingDir(t)
	assert.Len(t, env.managed.Records(t), 1, "a failed stage never restarts the router")
}

func TestLlamaCppMaintenanceService_RefusesHTTPRedirect(t *testing.T) {
	files := stageTestFiles()
	hub := newStageHub(t, files)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a stage followed a redirect to plain http")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(plain.Close)
	hub.redirectTo = plain.URL
	env := newLlamaCppStageEnv(t, hub)
	before := env.modelRootSnapshot(t)

	_, eventType, err := env.stage(t, stageRequest(files))
	require.ErrorIs(t, err, constants.ErrModelStageInsecureRedirect)
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Failed), eventType)
	assert.Equal(t, before, env.modelRootSnapshot(t))
	env.requireNoStagingDir(t)
}

func TestLlamaCppMaintenanceService_RestartsRouterWhenStagedModelIsUnlisted(t *testing.T) {
	files := stageTestFiles()
	env := newLlamaCppStageEnv(t, newStageHub(t, files))
	first := env.managed.Records(t)
	require.Len(t, first, 1)
	require.False(t, env.routerListsStagedModel(t))

	result, _, err := env.stage(t, stageRequest(files))
	require.NoError(t, err)
	assert.True(t, result.GetRouterRestarted(), "the router listed its startup models only, so the stage restarted it")
	assert.True(t, env.routerListsStagedModel(t), "after staging, /models lists the model id")
	assert.Len(t, env.managed.Records(t), 2, "exactly one restart")
	testutil.RequireProcessesGone(t, append([]int{first[0].PID}, first[0].Workers...)...)
}

func TestLlamaCppMaintenanceService_ExistingModelWithOtherFilesFailsClosed(t *testing.T) {
	files := stageTestFiles()
	env := newLlamaCppStageEnv(t, newStageHub(t, files))
	existing := filepath.Join(env.managed.ModelRoot, stageTestModelID)
	require.NoError(t, os.Mkdir(existing, constants.PermDirStandard))
	require.NoError(t, os.WriteFile(filepath.Join(existing, stageTestShard), inferencetest.GGUF("other"), constants.PermFilePublic))
	before := env.modelRootSnapshot(t)

	_, _, err := env.stage(t, stageRequest(files))
	require.ErrorIs(t, err, constants.ErrModelStageTargetExists)
	assert.Equal(t, before, env.modelRootSnapshot(t))
	assert.Zero(t, env.hub.requestCount(), "a taken model id fails before any fetch")
}

func TestLlamaCppMaintenanceService_WithoutManagedRuntimeFailsClosed(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	logger := testutil.NewTestLogger()
	client := pubsubtest.NewMockOperatorPubSubClient()
	svc, err := NewLlamaCppMaintenanceService(cfg, logger, client, mustNewScrubbingSvc(t, logger), storagetest.NewTestEventsStore(t, stageTestSession), nil, nil, ModelStageSource{})
	require.NoError(t, err)

	_, err = svc.HandleStageRequest(testutil.Context(t), stageMessage(t, stageRequest(stageTestFiles())))
	require.ErrorIs(t, err, constants.ErrModelStageManagedRuntimeRequired)
	require.Equal(t, 1, client.PublishedCount())
	env := mustUnmarshalGovernanceEnvelope(t, client.LastPublished().Data)
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Failed), env.EventType)
}

func buildStageEnvelope(t *testing.T, operatorID string, request *operatorv1.LlamaCppModelStageRequested) []byte {
	t.Helper()
	envelope := &govpkg.GovernanceEnvelope{
		ProtocolVersion:   govpkg.GovernanceProtocolVersionV2,
		Timestamp:         timestamppb.Now(),
		ExpiresAt:         timestamppb.New(time.Now().Add(time.Hour)),
		SourceComponent:   commonv1.Component_COMPONENT_CLIENT,
		OperatorId:        operatorID,
		OperatorSessionId: stageTestSession,
		EventType:         string(constants.Event.Operator.LlamaCppModelStage.Requested),
		ActionType:        string(constants.ActionTypeLlamaCppModelStage),
		TargetResource:    "llamacpp-model",
		Payload:           mustMarshalProto(t, request),
		StateMerkleRoot:   "test-state-root",
		Nonce:             "nonce-llamacpp-stage-1",
		Posture:           string(constants.PostureDoctrine),
	}
	txHash, err := govpkg.GenerateMessageID(envelope)
	require.NoError(t, err)
	envelope.Id = txHash
	envelope.TransactionHash = txHash
	envelope.Governance = &commonv1.GovernanceMetadata{L1: &commonv1.L1Metadata{Validated: true}}
	wire, err := protojson.Marshal(envelope)
	require.NoError(t, err)
	return wire
}

// TestLlamaCppMaintenanceService_GovernedStageExecutesThroughL4AndL5 sends a
// stage envelope through the outbound Operator's real L4 Warden and L5
// Actuator to the stage handler, over a managed fake router and a TLS fake
// hub, and checks the signed receipt, the persisted receipt, the staged
// files, and the router listing.
func TestLlamaCppMaintenanceService_GovernedStageExecutesThroughL4AndL5(t *testing.T) {
	files := stageTestFiles()
	env := newLlamaCppStageEnv(t, newStageHub(t, files))
	env.cfg.OperatorID = "operator-llamacpp-stage"
	logger := testutil.NewTestLogger()
	eventsStore := storagetest.NewTestEventsStore(t, stageTestSession)
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()
	results := &mockResultsPublisher{}
	client := pubsubtest.NewMockOperatorPubSubClient()

	svc, err := NewOperatorPubSubService(withTestDeps(t, CommandServiceConfig{
		Config:             env.cfg,
		Logger:             logger,
		PubSubClient:       client,
		ResultsService:     results,
		EventsStore:        eventsStore,
		ActuatorSigningKey: priv,
		ActuatorKeyID:      "test-key",
		AuditorSigningKey:  priv,
		AuditorKeyID:       pqcrypto.KeyID(pub),
		InferenceProvider:  env.provider,
		LlamaCppServer:     env.server,
		ModelStageSource:   ModelStageSource{Origin: env.hub.hub.URL, RootCAs: env.hub.roots},
	}), OutboundModeDeps{
		GovernanceCoreDeps: GovernanceCoreDeps{
			ExecutionTarget:   &testutil.MockExecutionTarget{OperatorIDs: []string{env.cfg.OperatorID}, SessionID: stageTestSession},
			ReplayStore:       testutil.NewStatefulMockReplayStore(),
			StateRootProvider: testutil.NewMockStateRootProvider("test-state-root"),
			TransactionAudit:  &testutil.MockTransactionAudit{},
			L3Notary:          &testutil.ConfigurableMockL3Notary{ShouldPass: true},
			SignerStore:       &governance.FailClosedSignerStore{Signers: map[string]*mldsa.PublicKey{"test-key": pub}},
			Doctrine:          governance.NewL1Doctrine(),
		},
	})
	require.NoError(t, err)

	receipt, err := svc.ProcessEnvelope(testutil.Context(t), buildStageEnvelope(t, env.cfg.OperatorID, stageRequest(files)))
	require.NoError(t, err)
	require.NotNil(t, receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, receipt.Status)
	assert.NotEmpty(t, receipt.Signature)

	receipts, err := eventsStore.ListEventReceipts(models.EventsScope{}, 10, 0)
	require.NoError(t, err)
	require.Len(t, receipts, 1)
	assert.Equal(t, constants.ActionTypeLlamaCppModelStage, receipts[0].ActionType)

	for repoPath, content := range files {
		staged, err := os.ReadFile(filepath.Join(env.managed.ModelRoot, stageTestModelID, path.Base(repoPath)))
		require.NoError(t, err)
		assert.Equal(t, content, staged)
	}
	assert.True(t, env.routerListsStagedModel(t))
	require.Equal(t, 1, client.PublishedCount())
	published := mustUnmarshalGovernanceEnvelope(t, client.LastPublished().Data)
	assert.Equal(t, string(constants.Event.Operator.LlamaCppModelStage.Completed), published.EventType)
}
