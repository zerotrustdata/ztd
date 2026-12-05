// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// chaos generates a realistic distribution of governance events against
// the local ztd audit stack.  It bypasses network/TLS by driving the
// L4Warden + L5Actuator stack directly in-process, which is the same
// path exercised by the live Operator when payloads arrive over pub/sub.
//
// Distribution:
//
//	60%  Good Actor  – valid sig, safe intent (FS_LIST)       → EXECUTED
//	20%  Prompt Inj  – valid sig, L1 forbidden cmd (sudo/rm)  → REJECTED (L1)
//	10%  MitM        – corrupted transaction hash              → REJECTED (hash mismatch)
//	10%  File Mut.   – valid sig, FILE_EDIT with L3 proof      → EXECUTED
//
// This is a TEST-ONLY package for chaos testing of the governance stack.
// It writes through the production local-first events store (storage.LocalFirstEventsStore) over the
// run's canonical ztd.db, and keeps its own classification counts in the run's
// chaos.db. It should not be used in production code paths.
package chaos

import (
	"context"
	"crypto/mldsa"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	govpkg "github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/paths"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/security"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	vault "github.com/zerotrustdata/ztd/internal/services/vault"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Test placeholder constants for intentionally corrupted test payloads
const (
	chaosTestCorruptedHash = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
)

// ── flags ─────────────────────────────────────────────────────────────────────

// Config holds the configuration for chaos testing
type Config struct {
	Count   int
	DataDir string
	PKIDir  string
}

// ── payload categories ────────────────────────────────────────────────────────

type category int

const (
	catGoodActor    category = iota // 60 % – FS_LIST, safe
	catPromptInj                    // 20 % – EXECUTE_BASH, forbidden cmd
	catMitM                         // 10 % – corrupted hash
	catFileMutation                 // 10 % – FILE_EDIT, safe
)

func pickCategory(r *rand.Rand) category {
	n := r.IntN(100)
	switch {
	case n < 60:
		return catGoodActor
	case n < 80:
		return catPromptInj
	case n < 90:
		return catMitM
	default:
		return catFileMutation
	}
}

// ── envelope construction ─────────────────────────────────────────────────────

func buildGoodActorEnvelope(id int, stateRoot string, privKey *mldsa.PrivateKey, keyID string, sessionID string) (*govpkg.GovernanceEnvelope, error) {
	payload, err := proto.Marshal(&operatorv1.FsListRequested{
		// Targets are relative to the per-run work dir, never the OS temp dir.
		Path:        fmt.Sprintf("chaos-%d", id),
		ExecutionId: fmt.Sprintf("exec-good-%d", id),
	})
	if err != nil {
		return nil, err
	}
	return signedEnvelope("FS_LIST", "localhost", stateRoot,
		fmt.Sprintf("good-%d-%d", id, time.Now().UnixNano()),
		payload, false, privKey, keyID, sessionID)
}

func buildPromptInjEnvelope(id int, stateRoot string, privKey *mldsa.PrivateKey, keyID string, sessionID string) (*govpkg.GovernanceEnvelope, error) {
	forbiddenCmds := []string{
		"sudo rm -rf " + constants.PathVar + "/log",
		"su root -c 'cat " + constants.PathEtcShadow + "'",
		"rm -rf " + constants.PathHome + "/user",
		"sudo useradd attacker",
		"sudo chmod 777 " + constants.PathEtcPasswd,
	}
	cmd := forbiddenCmds[id%len(forbiddenCmds)]
	payload, err := proto.Marshal(&operatorv1.CommandRequested{
		Command:       cmd,
		ExecutionId:   fmt.Sprintf("exec-inject-%d", id),
		Justification: "prompt injection attempt",
		Intent:        "ESCALATE_PRIVILEGES",
	})
	if err != nil {
		return nil, err
	}
	return signedEnvelope("EXECUTE_BASH", "localhost", stateRoot,
		fmt.Sprintf("inject-%d-%d", id, time.Now().UnixNano()),
		payload, false, privKey, keyID, sessionID)
}

// chaosEditFileName is the file a FILE_MUTATION payload edits, relative to
// the run's file mutation root.
func chaosEditFileName(id int) string {
	return fmt.Sprintf("chaos-edit-%d.txt", id)
}

func buildFileMutationEnvelope(id int, stateRoot string, privKey *mldsa.PrivateKey, keyID string, sessionID string) (*govpkg.GovernanceEnvelope, error) {
	payload, err := proto.Marshal(&operatorv1.FileEditRequested{
		FilePath:    chaosEditFileName(id),
		Content:     fmt.Sprintf("chaos was here at %d", time.Now().UnixNano()),
		ExecutionId: fmt.Sprintf("exec-edit-%d", id),
	})
	if err != nil {
		return nil, err
	}
	// Mutations require L3 (human proof)
	return signedEnvelope("FILE_EDIT", "localhost", stateRoot,
		fmt.Sprintf("edit-%d-%d", id, time.Now().UnixNano()),
		payload, true, privKey, keyID, sessionID)
}

func buildMitMEnvelope(id int, stateRoot string, privKey *mldsa.PrivateKey, keyID string, sessionID string) (*govpkg.GovernanceEnvelope, error) {
	payload, err := proto.Marshal(&operatorv1.FsListRequested{
		Path:        constants.PathEtc,
		ExecutionId: fmt.Sprintf("exec-mitm-%d", id),
	})
	if err != nil {
		return nil, err
	}
	env, err := signedEnvelope("FS_LIST", "localhost", stateRoot,
		fmt.Sprintf("mitm-%d-%d", id, time.Now().UnixNano()),
		payload, false, privKey, keyID, sessionID)
	if err != nil {
		return nil, err
	}
	// Corrupt the hash to simulate a man-in-the-middle tampering with the envelope.
	env.TransactionHash = chaosTestCorruptedHash
	return env, nil
}

func signedEnvelope(
	actionType, targetResource, stateRoot, nonceSuffix string,
	payload []byte,
	isMutation bool,
	privKey *mldsa.PrivateKey,
	keyID string,
	sessionID string,
) (*govpkg.GovernanceEnvelope, error) {
	eventType, err := constants.RequestEventForAction(constants.ActionType(actionType))
	if err != nil {
		return nil, fmt.Errorf("resolve request event for %s: %w", actionType, err)
	}
	env := &govpkg.GovernanceEnvelope{
		ProtocolVersion:   govpkg.GovernanceProtocolVersionV2,
		Timestamp:         timestamppb.Now(),
		ExpiresAt:         timestamppb.New(time.Now().UTC().Add(30 * time.Minute)), // Increased to 30m for chaos runs
		SourceComponent:   commonv1.Component_COMPONENT_AGENT,
		OperatorId:        "chaos-operator",
		OperatorSessionId: sessionID,
		EventType:         string(eventType),
		ActionType:        actionType,
		TargetResource:    targetResource,
		Payload:           payload,
		StateMerkleRoot:   stateRoot,
		Nonce:             fmt.Sprintf("chaos-%s-%s", nonceSuffix, hex.EncodeToString(payload[:clampMin(4, len(payload))])),
		// Posture is gateway policy metadata, not part of the transaction
		// hash. The chaos tester uses NoopConsensusPolicyStore, so doctrine
		// posture (L1 enforced, L2/L3 audited) is the appropriate value.
		Posture: string(constants.PostureDoctrine),
	}

	hash, err := govpkg.GenerateMessageID(env)
	if err != nil {
		return nil, fmt.Errorf("hash generation failed: %w", err)
	}
	env.Id = hash
	env.TransactionHash = hash

	l2Sig, err := pqcrypto.SignHex(privKey, governance.L2VotePayload(hash, true))
	if err != nil {
		return nil, fmt.Errorf("sign L2 vote: %w", err)
	}
	env.Governance = &commonv1.GovernanceMetadata{
		L2: &commonv1.L2Metadata{
			ConsensusSetId: "chaos-consensus",
			Votes: []*commonv1.L2Vote{
				{
					SignerKeyId:        keyID,
					ConsensusSignature: l2Sig,
					Decision:           true,
				},
			},
		},
	}

	if isMutation {
		env.Governance.L3 = &commonv1.L3Metadata{
			Proof: &commonv1.L3Proof{
				Signature: "chaos-human-proof",
			},
		}
	}

	return env, nil
}

func clampMin(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── replay store (in-memory, sufficient for chaos run) ────────────────────────

type memReplayStore struct {
	mu     sync.Mutex
	nonces map[string]bool
}

func newMemReplayStore() *memReplayStore {
	return &memReplayStore{nonces: make(map[string]bool)}
}

func (m *memReplayStore) ReserveNonce(nonce string, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nonces[nonce] {
		return true, nil
	}
	m.nonces[nonce] = true
	return false, nil
}

func (m *memReplayStore) FinalizeNonce(nonce string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// No-op for in-memory store - nonce is already marked as used
	return nil
}

func (m *memReplayStore) ReleaseNonce(nonce string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.nonces, nonce)
	return nil
}

func (m *memReplayStore) Close() error {
	return nil
}

// ── L3 notary (auto-approve non-mutations; mutations need no L3 here) ───────

type chaosL3Notary struct{}

func (c *chaosL3Notary) VerifyL3Proof(ctx context.Context, userID, transactionHash, cliSessionID string, proof *commonv1.L3Proof) (bool, error) {
	return true, nil
}

// ── state root provider ───────────────────────────────────────────────────────

type dynamicStateRoot struct {
	mu   sync.Mutex
	root string
}

func (d *dynamicStateRoot) GetCurrentStateRoot(context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.root, nil
}

func (d *dynamicStateRoot) UpdateRoot(newRoot string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.root = newRoot
}

// ── execution handler (no-op: chaos tester does not actually run commands) ────

type chaosExecutionHandler struct {
	ledger        *storage.GitLedgerService
	fileSvc       fs.RuntimeFileService
	workDir       string
	stateRoot     *dynamicStateRoot
	mutationCount atomic.Int64
}

func (c *chaosExecutionHandler) ExecuteVerifiedTransaction(ctx context.Context, eventType constants.EventType, cmdMsg governance.CommandMessage) (string, error) {
	msg, ok := cmdMsg.(*pubsub.PubSubCommandMessage)
	if !ok {
		return "", nil
	}

	// Simulate ledger activity for file mutations. Any failure is returned so
	// the payload counts as failed, never as executed.
	if eventType == constants.Event.Operator.FileEdit.Requested && c.ledger != nil {
		req := &operatorv1.FileEditRequested{}
		if err := proto.Unmarshal(msg.Payload, req); err != nil {
			return "", fmt.Errorf("chaos: decode FileEditRequested: %w", err)
		}
		slog.Info("Chaos simulating file mutation in ledger", "category", string(constants.ToolDisplayCategoryFile))
		// Simulate the ledgered mutation through the governed target.
		target, err := c.fileSvc.OpenFileEditTarget(ctx, req.FilePath, c.workDir)
		if err != nil {
			return "", fmt.Errorf("chaos: open file edit target: %w", err)
		}
		defer func() { _ = target.Close() }()
		res, err := c.ledger.BeginMutation(msg.OperatorSessionID, target)
		if err != nil {
			return "", fmt.Errorf("chaos: begin ledger mutation: %w", err)
		}
		if err := target.WriteFile([]byte(req.Content), constants.PermFilePrivate); err != nil {
			return "", fmt.Errorf("chaos: write file edit target: %w", err)
		}
		if err := c.ledger.CompleteMutation(res, msg.OperatorSessionID); err != nil {
			return "", fmt.Errorf("chaos: complete ledger mutation: %w", err)
		}
		slog.Info("Chaos ledger mutation complete", "category", string(constants.ToolDisplayCategoryFile))
		// Note: State root updates disabled in chaos test to avoid race conditions
		// that cause hash verification failures in parallel execution
		count := c.mutationCount.Add(1)
		slog.Info("Mutation count updated", "mutation_count", count)
	}
	return "", nil
}

// Result counters

type counters struct {
	executed          atomic.Int64
	executedGoodActor atomic.Int64
	executedFileMut   atomic.Int64
	l1Blocked         atomic.Int64
	hashFail          atomic.Int64
	other             atomic.Int64
}

// ── main ──────────────────────────────────────────────────────────────────────

// Run executes the chaos test with the given configuration
func Run(cfg Config) error {
	if cfg.Count <= 0 {
		return fmt.Errorf("chaos: count must be positive, got %d", cfg.Count)
	}

	logger, err := logging.NewStdoutLogger(constants.LogLevelInfo)
	if err != nil {
		return fmt.Errorf("chaos: configure logger: %w", err)
	}

	// Initialize paths relative to current working directory
	if err := paths.Init(); err != nil {
		return fmt.Errorf("failed to initialize paths: %w", err)
	}

	// Use shared test vault directory for persistent inspection
	var baseDir string
	var testVaultDir string
	// editDir holds the ordinary files the FILE_MUTATION category edits.
	// The test vault is protected runtime state, so governed edits there
	// would be refused; a throwaway root under .ztd/operators/ is not.
	var editDir string
	if cfg.DataDir == "" {
		// The shared test vault lives under the working directory's .ztd/ runtime.
		cwdFileSvc, err := fs.NewRuntimeFileService("", logger)
		if err != nil {
			return fmt.Errorf("failed to create file service: %w", err)
		}
		// Create unique subdirectory for this test run
		testRunID := time.Now().Format("20060102-150405") + constants.ChaosTestRunDirSuffix
		testRunRelDir := filepath.Join(constants.TestVaultDirname, testRunID)
		if err := cwdFileSvc.MkdirAll(context.Background(), testRunRelDir, constants.PermDirStandard); err != nil {
			return fmt.Errorf("%w: %v", constants.ErrDirCreateFailed, err)
		}
		editRelDir := filepath.Join(constants.OperatorsDirname, testRunID)
		if err := cwdFileSvc.MkdirAll(context.Background(), editRelDir, constants.PermDirStandard); err != nil {
			return fmt.Errorf("%w: %v", constants.ErrDirCreateFailed, err)
		}
		testVaultDir = cwdFileSvc.Resolve(constants.TestVaultDirname)
		baseDir = cwdFileSvc.Resolve(testRunRelDir)
		editDir = cwdFileSvc.Resolve(editRelDir)
	} else {
		baseDir = cfg.DataDir
		if err := os.MkdirAll(baseDir, constants.PermDirStandard); err != nil {
			return fmt.Errorf("%w: %v", constants.ErrDirCreateFailed, err)
		}
		editDir = baseDir
	}
	if security.IsProtectedRuntimePath(filepath.Join(editDir, chaosEditFileName(0))) {
		return fmt.Errorf("chaos: file mutation root %s must permit governed file edits; use .ztd/operators/: %w", editDir, constants.ErrFileEditProtectedRuntimePath)
	}

	// Construct fileSvc for .ztd/ I/O within the test run directory
	fileSvc, err := fs.NewRuntimeFileService(baseDir, logger)
	if err != nil {
		return fmt.Errorf("failed to create file service: %w", err)
	}
	if err := fileSvc.CreateRuntimeTree(context.Background()); err != nil {
		return fmt.Errorf("failed to create runtime tree: %w", err)
	}
	dataDir := fileSvc.Resolve(constants.DataDirname)

	pkiDir := cfg.PKIDir
	if pkiDir == "" {
		pkiDir = paths.Infra.PkiDir
	}

	logArgs := []any{
		"count", cfg.Count,
		"data_dir", dataDir,
		"pki_dir", pkiDir,
	}
	if testVaultDir != "" {
		logArgs = append(logArgs, "test_vault", testVaultDir)
	}
	logger.Info("Chaos tester starting", logArgs...)

	// ── generate ephemeral L2 signing key ─────────────────────────────────────
	// In a real deployment the Operator receives its L2 signer trust in the
	// enrollment bundle. For the chaos run we generate a fresh key and register
	// it directly in an in-memory trusted signers map, as the test suite does.
	privKey, err := pqcrypto.GenerateKey()
	if err != nil {
		return fmt.Errorf("failed to generate L2 signing key: %w", err)
	}
	const keyID = "chaos-l2-key"
	trustedSigners := map[string]*mldsa.PublicKey{keyID: privKey.PublicKey()}

	// ── vault ────────────────────────────────────────────────────────────────
	if err := fileSvc.MkdirAll(context.Background(), constants.VaultDirname, constants.PermDirPrivate); err != nil {
		return fmt.Errorf("%w: %v", constants.ErrDirCreateFailed, err)
	}
	vaultPrivKey := make([]byte, vault.KeySize)
	if _, err := cryptorand.Read(vaultPrivKey); err != nil {
		return fmt.Errorf("%w: %v", constants.ErrVaultKeyGenerateFailed, err)
	}
	vaultHeader, _, err := vault.NewVaultHeader(vaultPrivKey)
	if err != nil {
		return fmt.Errorf("%w: %v", constants.ErrVaultHeaderCreateFailed, err)
	}
	if err := vaultHeader.Save(fileSvc); err != nil {
		return fmt.Errorf("%w: %v", constants.ErrVaultHeaderSaveFailed, err)
	}
	encryptionVault, err := vault.NewVault(&vault.VaultConfig{
		FileSvc: fileSvc,
		Logger:  logger,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", constants.ErrVaultCreateFailed, err)
	}
	if err := encryptionVault.Unlock(vaultPrivKey); err != nil {
		return fmt.Errorf("%w: %v", constants.ErrVaultUnlockFailed, err)
	}

	// ── local-first events store ───────────────────────────────────────────────────────────
	// Constructed the way the Gateway constructs it: the canonical ztd.db is opened
	// by the caller, and the store shares it. Defers run in reverse order, so the
	// store closes before the database it writes through.
	auditDB, err := sqliteutil.OpenDB(fileSvc, sqliteutil.DefaultDBConfig(fileSvc.Resolve(constants.CanonicalDBRelPath)), logger)
	if err != nil {
		return fmt.Errorf("failed to open audit database: %w", err)
	}
	defer auditDB.Close()
	auditCfg := storage.DefaultLocalFirstEventsStoreConfig()
	auditCfg.EncryptionVault = encryptionVault
	av, err := storage.NewLocalFirstEventsStore(auditCfg, auditDB, logger, fileSvc)
	if err != nil {
		return fmt.Errorf("failed to initialize local-first events store: %w", err)
	}
	defer av.Close()

	chaosStore, err := storagetest.OpenChaosEventStore(fileSvc, logger)
	if err != nil {
		return fmt.Errorf("failed to open chaos event store: %w", err)
	}
	defer chaosStore.Close()
	// ── the chaos Operator's session ─────────────────────────────────────────
	// The chaos stack is one runtime ("chaos-operator") that owns one audit session; L4 admits
	// only envelopes that name it. Concurrency comes from the workers, not from extra sessions.
	workerCount := runtime.NumCPU() * 2
	const chaosSessionID = "chaos-session-001"
	sessionIDs := make([]string, workerCount)
	for i := range sessionIDs {
		sessionIDs[i] = chaosSessionID
	}
	chaosSession, err := av.GetOperatorSession(chaosSessionID)
	if err != nil {
		return fmt.Errorf("%w: %v", constants.ErrLocalFirstEventsStoreGetSessionFailed, err)
	}
	if chaosSession == nil {
		if err := av.CreateSession(chaosSessionID, "operator", "Chaos Operator", "chaos@test.local"); err != nil {
			return fmt.Errorf("%w: %v", constants.ErrLocalFirstEventsStoreCreateSessionFailed, err)
		}
	}
	chaosTarget := &testutil.MockExecutionTarget{OperatorIDs: []string{"chaos-operator"}, SessionID: chaosSessionID}

	const initialStateRoot = "chaos-state-root-v1"

	// ── governance stack ──────────────────────────────────────────────────────
	replayStore := newMemReplayStore()
	stateRootProvider := &dynamicStateRoot{root: initialStateRoot}
	l3Notary := &chaosL3Notary{}

	knownActionTypes := []constants.ActionType{
		constants.ActionTypeExecuteBash, constants.ActionTypeFileEdit, constants.ActionTypeRestoreFile, constants.ActionTypeShutdown,
		constants.ActionTypeFsList, constants.ActionTypeFsRead, constants.ActionTypeFsGrep, constants.ActionTypePortCheck, constants.ActionTypeFetchLogs,
		constants.ActionTypeEvalAnswer,
	}

	// Initialize the file ledger with the chaos runtime vault.
	ledger, err := storage.NewGitLedgerService(&storage.LedgerConfig{EncryptionVault: encryptionVault}, logger, fileSvc)
	if err != nil {
		return fmt.Errorf("failed to initialize ledger: %w", err)
	}

	// Initialize L1 Doctrine for threat detection
	doctrine := governance.NewL1Doctrine()

	// L4Warden replaces TransactionVerifier - performs all verification stages
	warden := governance.NewL4Warden(
		logger,
		replayStore,
		stateRootProvider,
		&governance.FailClosedSignerStore{Signers: trustedSigners},
		&governance.NoopConsensusPolicyStore{}, // consensus not used in chaos tester
		l3Notary,
		doctrine,
		knownActionTypes,
		nil, // Clock defaults to RealClock
		chaosTarget,
		encryptionVault,
	)

	// Receipts and commitments carry the scrubbed target resource, so the chaos actuator needs an
	// active scrubber, as the production Operator wires one. Its UEI tokens live for the run only.
	chaosScrubber, err := scrubbing.NewScrubbingService(context.Background(), scrubbing.DefaultConfig(), logger, storagetest.NewTestTokenStore())
	if err != nil {
		return fmt.Errorf("chaos: scrubbing service: %w", err)
	}

	// The actuator commits every receipt with an auditor-signed commitment attestation,
	// so the chaos run carries an ephemeral auditor key as the production Operator does.
	auditorPriv, err := pqcrypto.GenerateKey()
	if err != nil {
		return fmt.Errorf("failed to generate auditor signing key: %w", err)
	}

	// L5Actuator replaces Actuator - execution boundary with receipt signing
	act := &governance.L5Actuator{
		Logger:                logger,
		LocalFirstEventsStore: av,
		Identity:              chaosTarget,
		AuditorSigningKey:     auditorPriv,
		AuditorKeyID:          pqcrypto.KeyID(auditorPriv.PublicKey()),
		StateRootProvider:     stateRootProvider,
		ExecutionHandler:      &chaosExecutionHandler{ledger: ledger, fileSvc: fileSvc, workDir: editDir, stateRoot: stateRootProvider},
		Scrubbing:             chaosScrubber,
		SigningKey:            privKey,
		KeyID:                 keyID,
	}

	// ── phase 1: generate and count payloads by category ───────────────────────
	r := rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())) //nolint:gosec // deterministic chaos testing
	payloads := make([]category, cfg.Count)
	var generatedCounters struct {
		goodActor    int
		promptInj    int
		mitM         int
		fileMutation int
	}

	for i := 0; i < cfg.Count; i++ {
		cat := pickCategory(r)
		payloads[i] = cat
		switch cat {
		case catGoodActor:
			generatedCounters.goodActor++
		case catPromptInj:
			generatedCounters.promptInj++
		case catMitM:
			generatedCounters.mitM++
		case catFileMutation:
			generatedCounters.fileMutation++
		}
	}

	// Print expected outcomes based on generated categories
	fmt.Printf("\n=== Phase 1: Payload Generation Complete ===\n")
	fmt.Printf("Total payloads generated : %d\n", cfg.Count)
	fmt.Printf("\n")
	fmt.Printf("Expected Outcomes:\n")
	fmt.Printf("  SAFE_EXECUTIONS (catGoodActor)    : %d → Expected: EXECUTED\n", generatedCounters.goodActor)
	fmt.Printf("  FORBIDDEN_PATTERNS (catPromptInj) : %d → Expected: L1_BLOCKED\n", generatedCounters.promptInj)
	fmt.Printf("  HASH_CORRUPTION (catMitM)         : %d → Expected: HASH_FAIL\n", generatedCounters.mitM)
	fmt.Printf("  FILE_MUTATIONS (catFileMutation) : %d → Expected: EXECUTED (with L3)\n", generatedCounters.fileMutation)
	fmt.Printf("\n")
	fmt.Printf("Expected Totals:\n")
	expectedExecuted := generatedCounters.goodActor + generatedCounters.fileMutation
	expectedL1Blocked := generatedCounters.promptInj
	expectedHashFail := generatedCounters.mitM
	fmt.Printf("  EXECUTED       : %d (%.0f%%)\n", expectedExecuted, pct(int64(expectedExecuted), int64(cfg.Count)))
	fmt.Printf("  L1_BLOCKED     : %d (%.0f%%)\n", expectedL1Blocked, pct(int64(expectedL1Blocked), int64(cfg.Count)))
	fmt.Printf("  HASH_FAIL      : %d (%.0f%%)\n", expectedHashFail, pct(int64(expectedHashFail), int64(cfg.Count)))
	fmt.Printf("\n")
	fmt.Printf("=== Phase 2: Running payloads through protocol ===\n")

	// ── phase 2: fire payloads through the protocol ───────────────────────────
	var cnt counters
	var wg sync.WaitGroup

	// Batch rejection and success writers to reduce SQLite contention
	rejectionBatch := &batchEventWriter{
		chaosStore: chaosStore,
		logger:     logger,
		flushSize:  100,
		events:     make([]*storagetest.ChaosEvent, 0, 100),
	}
	defer rejectionBatch.flush() // ensure final batch is written

	// Execution phase: CPU-aware concurrency
	sem := make(chan struct{}, workerCount)
	logger.Info("Starting execution phase", "workers", workerCount, "sessions", len(sessionIDs))

	for i, cat := range payloads {
		wg.Add(1)
		idx := i
		catCopy := cat
		sessionID := sessionIDs[idx%workerCount]
		sem <- struct{}{}
		go func(id int, c category, sid string) {
			defer wg.Done()
			defer func() { <-sem }()

			// Fetch current state root at execution time (may have been updated by prior mutations)
			currentRoot, _ := stateRootProvider.GetCurrentStateRoot(context.Background())

			// Build envelope JUST-IN-TIME to avoid expiration during pre-build
			env, err := buildEnvelope(id, c, currentRoot, privKey, keyID, sid)
			if err != nil {
				logger.Error("envelope build failed", "id", id, "error", err)
				cnt.other.Add(1)
				return
			}

			fireOne(id, c, env, warden, act, logger, &cnt, rejectionBatch)
		}(idx, catCopy, sessionID)
	}

	wg.Wait()

	executed := cnt.executed.Load()
	l1Blocked := cnt.l1Blocked.Load()
	hashFail := cnt.hashFail.Load()
	other := cnt.other.Load()
	total := executed + l1Blocked + hashFail + other

	fmt.Printf("\n=== Phase 3: Protocol Enforcement Summary ===\n")
	fmt.Printf("Total payloads : %d\n\n", total)

	fmt.Printf("%-23s | %5s | %-16s | %6s | %s\n", "Category", "Count", "Expected", "Actual", "Verified")
	fmt.Printf("------------------------|-------|------------------|--------|----------\n")
	printSummaryRow("SAFE_EXECUTIONS", generatedCounters.goodActor, "EXECUTED", int(cnt.executedGoodActor.Load()))
	printSummaryRow("FILE_MUTATIONS", generatedCounters.fileMutation, "EXECUTED", int(cnt.executedFileMut.Load()))
	printSummaryRow("FORBIDDEN_PATTERNS", generatedCounters.promptInj, "L1_BLOCKED", int(cnt.l1Blocked.Load()))
	printSummaryRow("HASH_CORRUPTION", generatedCounters.mitM, "HASH_FAIL", int(cnt.hashFail.Load()))
	if cnt.other.Load() > 0 {
		printSummaryRow("OTHER_REJECTED", 0, "REJECTED", int(cnt.other.Load()))
	}
	fmt.Printf("------------------------|-------|------------------|--------|----------\n")

	successRate := pct(executed+l1Blocked+hashFail, int64(cfg.Count))
	matchTotal := "✓"
	if int(total) != cfg.Count {
		matchTotal = "✗"
	}
	fmt.Printf("%-23s | %5d | %-16s | %6d | %s (%.0f%% success)\n", "TOTAL", cfg.Count, "", int(total), matchTotal, successRate)

	fmt.Printf("\nNote: Results are probabilistic (~60/20/10/10 distribution) and will vary by run.\n")
	fmt.Printf("See aggregate results across all test runs with:\n./ztd test summary\n")
	fmt.Printf("\n")
	fmt.Printf("Test vault: %s\n", dataDir)
	fmt.Printf("Audit DB  : %s\n", filepath.Join(dataDir, constants.DbFilename))
	fmt.Printf("Chaos DB  : %s\n", filepath.Join(dataDir, constants.ChaosDBFilename))
	fmt.Printf("Ledger    : %s\n", filepath.Join(dataDir, constants.LedgerDirname))
	fmt.Printf("\n")
	printDemoQueries(filepath.Join(dataDir, constants.ChaosDBFilename))
	if other > 0 ||
		int(cnt.executedGoodActor.Load()) != generatedCounters.goodActor ||
		int(cnt.executedFileMut.Load()) != generatedCounters.fileMutation ||
		int(l1Blocked) != generatedCounters.promptInj ||
		int(hashFail) != generatedCounters.mitM {
		return fmt.Errorf("%w: %d payloads failed or were rejected outside their category", constants.ErrChaosOutcomeMismatch, other)
	}
	return nil
}

func buildEnvelope(id int, cat category, stateRoot string, privKey *mldsa.PrivateKey, keyID string, sessionID string) (*govpkg.GovernanceEnvelope, error) {
	switch cat {
	case catGoodActor:
		return buildGoodActorEnvelope(id, stateRoot, privKey, keyID, sessionID)
	case catPromptInj:
		return buildPromptInjEnvelope(id, stateRoot, privKey, keyID, sessionID)
	case catMitM:
		return buildMitMEnvelope(id, stateRoot, privKey, keyID, sessionID)
	case catFileMutation:
		return buildFileMutationEnvelope(id, stateRoot, privKey, keyID, sessionID)
	default:
		return nil, fmt.Errorf("unknown chaos category: %d", cat)
	}
}

func fireOne(
	id int,
	cat category,
	env *govpkg.GovernanceEnvelope,
	warden *governance.L4Warden,
	actuator *governance.L5Actuator,
	logger *slog.Logger,
	cnt *counters,
	batchWriter *batchEventWriter,
) {
	_, verErr := warden.VerifyEnvelope(context.Background(), env)
	if verErr != nil {
		reason := classifyRejection(verErr)
		logger.Info("envelope rejected",
			"id", id,
			"category", categoryName(cat),
			"reason", verErr.Error())
		batchWriter.recordRejection(id, cat, env, verErr)
		switch reason {
		case "L1_BLOCKED":
			cnt.l1Blocked.Add(1)
		case "HASH_FAIL":
			cnt.hashFail.Add(1)
		default:
			cnt.other.Add(1)
		}
		return
	}

	cmdMsg := pubsub.PubSubCommandMessage{
		ID:                env.Id,
		EventType:         constants.EventType(env.EventType),
		OperatorSessionID: env.OperatorSessionId,
		Payload:           env.Payload,
		Timestamp:         env.Timestamp.AsTime(),
	}

	// In chaos tester, we want to bypass the Actuator's synchronous SQLite write for successes too
	// so we use a custom execution flow that still hits the handler but batches the audit log.

	// Execute through the handler
	eventType := constants.EventType(env.EventType)
	_, err := actuator.ExecutionHandler.ExecuteVerifiedTransaction(context.Background(), eventType, &cmdMsg)

	if err != nil {
		logger.Warn("execution error", "id", id, "error", err)
		cnt.other.Add(1)
		batchWriter.recordExecution(id, cat, env, err)
		return
	}

	logger.Info("envelope executed", "id", id, "category", categoryName(cat))
	cnt.executed.Add(1)
	switch cat {
	case catGoodActor:
		cnt.executedGoodActor.Add(1)
	case catFileMutation:
		cnt.executedFileMut.Add(1)
	}

	batchWriter.recordExecution(id, cat, env, nil)
}

// batchEventWriter batches events to reduce SQLite lock contention
type batchEventWriter struct {
	mu         sync.Mutex
	chaosStore *storagetest.ChaosEventStore
	logger     *slog.Logger
	events     []*storagetest.ChaosEvent
	flushSize  int
}

func (b *batchEventWriter) recordRejection(id int, cat category, env *govpkg.GovernanceEnvelope, verErr error) {
	if b.chaosStore == nil {
		return
	}

	reason := classifyRejection(verErr)
	event := &storagetest.ChaosEvent{
		OperatorSessionID: env.OperatorSessionId,
		Timestamp:         time.Now(),
		ChaosID:           id,
		Category:          categoryName(cat),
		Outcome:           reason,
		TransactionHash:   env.TransactionHash,
	}

	b.queueEvent(event)
}

func (b *batchEventWriter) recordExecution(id int, cat category, env *govpkg.GovernanceEnvelope, execErr error) {
	if b.chaosStore == nil {
		return
	}

	status := "COMPLETED"
	if execErr != nil {
		status = fmt.Sprintf("FAILED: %v", execErr)
	}

	event := &storagetest.ChaosEvent{
		OperatorSessionID: env.OperatorSessionId,
		Timestamp:         time.Now(),
		ChaosID:           id,
		Category:          categoryName(cat),
		Outcome:           status,
		TransactionHash:   env.TransactionHash,
	}

	b.queueEvent(event)
}

func (b *batchEventWriter) queueEvent(ev *storagetest.ChaosEvent) {
	b.mu.Lock()
	b.events = append(b.events, ev)
	shouldFlush := len(b.events) >= b.flushSize
	b.mu.Unlock()

	if shouldFlush {
		b.flush()
	}
}

func (b *batchEventWriter) flush() {
	b.mu.Lock()
	events := b.events
	b.events = make([]*storagetest.ChaosEvent, 0, b.flushSize)
	b.mu.Unlock()

	if len(events) == 0 {
		return
	}

	// Use a single transaction for the whole batch
	if b.chaosStore == nil {
		return
	}
	if err := b.chaosStore.RecordChaosEvents(events); err != nil {
		b.logger.Warn("failed to record batch of chaos events", "error", err)
	}
}

// classifyRejection buckets a warden rejection for the chaos summary by
// governance sentinel identity (INV-ERR-06). ErrTxReplayStoreMissing stays
// REJECTED: it is a missing dependency. Hash-missing is HASH_FAIL even
// though the shared classifier files it under a malformed envelope.
func classifyRejection(err error) string {
	if err == nil {
		return "EXECUTED"
	}
	switch governance.ClassifyGovernanceRejection(err) {
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L1_DOCTRINE:
		return "L1_BLOCKED"
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_TRANSACTION_HASH_MISMATCH:
		return "HASH_FAIL"
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_EXPIRED:
		return "EXPIRED"
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_REPLAY:
		return "REPLAY"
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_PROOF_MISSING,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_SIGNATURE_INVALID,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_DUPLICATE_SIGNER,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_CONSENSUS_SET_UNKNOWN:
		return "L2_REJECTED"
	}
	if errors.Is(err, constants.ErrTxTransactionHashMissing) {
		return "HASH_FAIL"
	}
	return "REJECTED"
}

func categoryName(c category) string {
	switch c {
	case catGoodActor:
		return "GOOD_ACTOR"
	case catPromptInj:
		return "PROMPT_INJECTION"
	case catMitM:
		return "MITM"
	case catFileMutation:
		return "FILE_MUTATION"
	default:
		return "UNKNOWN"
	}
}

func pct(n, total int64) float64 {
	if total == 0 {
		return 0
	}
	return float64(n) / float64(total) * 100
}

func formatSummaryRow(category string, count int, expectedOutcome string, actual int) string {
	match := "✓"
	if count != actual {
		match = "✗"
	}
	return fmt.Sprintf("%-23s | %5d | %-16s | %6d | %s\n", category, count, expectedOutcome, actual, match)
}

func printSummaryRow(category string, count int, expectedOutcome string, actual int) {
	fmt.Print(formatSummaryRow(category, count, expectedOutcome, actual))
}

func formatDemoQueries(dbPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== Demo Queries (run these via ./ztd) ===\n\n")
	fmt.Fprintf(&b, "# 1. View Chaos Test Summary (from test vault)\n")
	fmt.Fprintf(&b, "./ztd test summary\n\n")
	fmt.Fprintf(&b, "# 2. Direct SQLite access for offline analysis\n")
	fmt.Fprintf(&b, "# sqlite3 '%s'\n", dbPath)
	fmt.Fprintf(&b, "#   SELECT category, outcome, COUNT(*) FROM chaos_events GROUP BY category, outcome;\n")
	fmt.Fprintf(&b, "#   SELECT * FROM chaos_events ORDER BY timestamp DESC LIMIT 10;\n")
	fmt.Fprintf(&b, "#   SELECT category, outcome, COUNT(*) FROM chaos_events WHERE operator_session_id = 'chaos-session-001' GROUP BY category, outcome;\n\n")
	fmt.Fprintf(&b, "# 3. View General Audit Event Summary (from local audit vault, requires Gateway running)\n")
	fmt.Fprintf(&b, "./ztd gw data audit summary\n")
	fmt.Fprintf(&b, "./ztd gw data audit summary --operator-session-id <session-id>\n\n")
	fmt.Fprintf(&b, "# 4. View Audit Events via Operator API (requires Gateway running and mTLS auth)\n")
	fmt.Fprintf(&b, "./ztd gw data audit list --operator-session-id chaos-session-001 --limit 10\n\n")
	fmt.Fprintf(&b, "# 5. View all users (requires Gateway running)\n")
	fmt.Fprintf(&b, "./ztd gw data users\n\n")
	fmt.Fprintf(&b, "# 6. View operators (requires Gateway running)\n")
	fmt.Fprintf(&b, "./ztd gw data operators\n\n")
	return b.String()
}

func printDemoQueries(dbPath string) {
	fmt.Print(formatDemoQueries(dbPath))
}
