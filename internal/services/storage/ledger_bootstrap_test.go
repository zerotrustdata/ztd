// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/vault"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// ---------------------------------------------------------------------------
// Bootstrap helpers
// ---------------------------------------------------------------------------

// setupBootstrapLedger creates a minimal ledger service for bootstrap testing.
// It uses a fresh temp directory and does NOT perform any mutations, so the
// only directory structure present is what bootstrap() created.
func setupBootstrapLedger(t *testing.T) (*GitLedgerService, string) {
	t.Helper()
	tempDir := testutil.OperatorDir(t)

	fileSvc := newTestFileSvc(t, tempDir)
	ledgerDir := fileSvc.Resolve(filepath.Join(constants.DataDirname, constants.LedgerDirname))

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	vHeader, _, err := vault.NewVaultHeader(privKey.Bytes())
	require.NoError(t, err)
	require.NoError(t, vHeader.Save(fileSvc))
	testVault, err := vault.NewVault(&vault.VaultConfig{FileSvc: fileSvc, Logger: testutil.NewTestLogger()})
	require.NoError(t, err)
	require.NoError(t, testVault.Unlock(privKey.Bytes()))
	t.Cleanup(func() { testVault.Close() })

	config := &LedgerConfig{
		EncryptionVault: testVault,
	}
	svc, err := NewGitLedgerService(config, testutil.NewTestLogger(), fileSvc)
	require.NoError(t, err)
	require.NotNil(t, svc)

	return svc, ledgerDir
}

// ---------------------------------------------------------------------------
// Directory structure tests
// ---------------------------------------------------------------------------

// TestBootstrap_CreatesBaseDir verifies that BaseDir exists immediately after
// construction, even when it did not exist before.
func TestBootstrap_CreatesBaseDir(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	info, err := svc.fileSvc.Stat(t.Context(), filepath.Join(constants.DataDirname, constants.LedgerDirname))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

// TestBootstrap_CreatesFilesDir verifies that the files/ subdirectory exists
// immediately after construction.
func TestBootstrap_CreatesFilesDir(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	info, err := svc.fileSvc.Stat(t.Context(), filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

// TestBootstrap_CreatesSessionsDir verifies that the sessions/ subdirectory
// exists immediately after construction.
func TestBootstrap_CreatesSessionsDir(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	info, err := svc.fileSvc.Stat(t.Context(), filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.SessionsDirname))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

// TestBootstrap_FilesDirHasGitRepo verifies that the files/ directory has a
// valid .git directory immediately after construction.
func TestBootstrap_FilesDirHasGitRepo(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	info, err := svc.fileSvc.Stat(t.Context(), filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname, constants.GitDirname))
	require.NoError(t, err)
	assert.True(t, info.IsDir(), ".git directory must exist in files/")
}

// TestBootstrap_GitignoreExistsInFilesDir verifies that the .gitignore file
// was created in the files/ directory during bootstrap.
func TestBootstrap_GitignoreExistsInFilesDir(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	info, err := svc.fileSvc.Stat(t.Context(), filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname, constants.GitignoreFilename))
	require.NoError(t, err)
	assert.False(t, info.IsDir())
}

// TestBootstrap_AllPathsExist is a comprehensive single-check test that
// verifies the entire expected directory tree in one assertion block.
func TestBootstrap_AllPathsExist(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	expectedPaths := []string{
		filepath.Join(constants.DataDirname, constants.LedgerDirname),
		filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname),
		filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname, constants.GitDirname),
		filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname, constants.GitignoreFilename),
		filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.SessionsDirname),
	}

	for _, relPath := range expectedPaths {
		_, err := svc.fileSvc.Stat(t.Context(), relPath)
		require.NoError(t, err, "expected path to exist: %s", relPath)
	}
}

// ---------------------------------------------------------------------------
// Git repo state tests (no mutations performed)
// ---------------------------------------------------------------------------

// TestBootstrap_FilesDirHasInitialCommit verifies that the files/ git repo
// has at least one commit (the initial commit) immediately after construction.
// This is the core regression test: before the fix, no git repo existed at all
// until a mutation triggered lazy init.
func TestBootstrap_FilesDirHasInitialCommit(t *testing.T) {
	t.Parallel()
	_, ledgerDir := setupBootstrapLedger(t)

	filesDir := filepath.Join(ledgerDir, constants.FilesDirname)
	repo, err := git.PlainOpen(filesDir)
	require.NoError(t, err)

	ref, err := repo.Head()
	require.NoError(t, err)

	commit, err := repo.CommitObject(ref.Hash())
	require.NoError(t, err)
	assert.Equal(t, "Initial ledger commit", strings.TrimSpace(commit.Message))
}

// TestBootstrap_InitialCommitAuthor verifies the initial commit has the
// expected ztd-operator author identity.
func TestBootstrap_InitialCommitAuthor(t *testing.T) {
	t.Parallel()
	_, ledgerDir := setupBootstrapLedger(t)

	filesDir := filepath.Join(ledgerDir, constants.FilesDirname)
	repo, err := git.PlainOpen(filesDir)
	require.NoError(t, err)

	ref, err := repo.Head()
	require.NoError(t, err)

	commit, err := repo.CommitObject(ref.Hash())
	require.NoError(t, err)
	assert.Equal(t, "ztd-operator", commit.Author.Name)
	assert.Equal(t, "ztd-operator@system", commit.Author.Email)
}

// TestBootstrap_GetStateMerkleRootImmediately verifies that GetStateMerkleRoot
// returns a non-empty hash immediately after construction, without any prior
// file mutations. This was the exact scenario that failed before the fix:
// scenarios that never trigger a file write (e.g. HTTP-only operations) would
// get an error because the files/ git repo didn't exist.
func TestBootstrap_GetStateMerkleRootImmediately(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	root, err := svc.GetStateMerkleRoot()
	require.NoError(t, err)
	assert.NotEmpty(t, root)
	assert.Len(t, root, 40, "expected a 40-char SHA-1 hash")
}

// TestBootstrap_ListCommitsImmediately verifies that ListCommits returns at
// least the initial commit immediately after construction, with no mutations.
func TestBootstrap_ListCommitsImmediately(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	commits, err := svc.ListCommits("", 100)
	require.NoError(t, err)
	require.NotEmpty(t, commits, "expected at least the initial commit")

	first := commits[0]
	assert.NotEmpty(t, first.CommitHash)
	assert.Equal(t, "Initial ledger commit", strings.TrimSpace(first.Message))
	assert.False(t, first.TimestampUTC.IsZero())
}

// TestBootstrap_ListCommitsEmptySessionUsesFilesDir verifies that ListCommits
// with an empty session ID queries the default files/ repo, not a session repo.
func TestBootstrap_ListCommitsEmptySessionUsesFilesDir(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	commits, err := svc.ListCommits("", 10)
	require.NoError(t, err)
	require.NotEmpty(t, commits)
}

// ---------------------------------------------------------------------------
// Idempotency tests
// ---------------------------------------------------------------------------

// TestBootstrap_InitGitRepoIdempotent verifies that calling initGitRepo on a
// directory that already has a .git directory is a no-op and does not error.
func TestBootstrap_InitGitRepoIdempotent(t *testing.T) {
	t.Parallel()
	svc, ledgerDir := setupBootstrapLedger(t)

	filesRelPath := filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.FilesDirname)

	// The repo was already initialized during bootstrap. Calling again must not fail.
	err := svc.initGitRepo(filesRelPath)
	require.NoError(t, err)

	// Verify the repo is still valid
	repo, err := git.PlainOpen(filepath.Join(ledgerDir, constants.FilesDirname))
	require.NoError(t, err)
	ref, err := repo.Head()
	require.NoError(t, err)
	assert.NotEmpty(t, ref.Hash().String())
}

// TestBootstrap_ReconstructionOverExistingDir verifies that constructing a
// second GitLedgerService over an already-bootstrapped directory succeeds
// (bootstrap must be safe to run on an existing structure).
func TestBootstrap_ReconstructionOverExistingDir(t *testing.T) {
	t.Parallel()
	tempDir := testutil.OperatorDir(t)

	fileSvc := newTestFileSvc(t, tempDir)

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	vHeader, _, err := vault.NewVaultHeader(privKey.Bytes())
	require.NoError(t, err)
	require.NoError(t, vHeader.Save(fileSvc))
	testVault, err := vault.NewVault(&vault.VaultConfig{FileSvc: fileSvc, Logger: testutil.NewTestLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { testVault.Close() })

	config := &LedgerConfig{
		EncryptionVault: testVault,
	}

	// First construction bootstraps the directory
	svc1, err := NewGitLedgerService(config, testutil.NewTestLogger(), fileSvc)
	require.NoError(t, err)

	// Capture the initial commit hash
	root1, err := svc1.GetStateMerkleRoot()
	require.NoError(t, err)

	// Second construction over the same directory must succeed
	svc2, err := NewGitLedgerService(config, testutil.NewTestLogger(), fileSvc)
	require.NoError(t, err)

	// The initial commit should still be the HEAD (initGitRepo is idempotent)
	root2, err := svc2.GetStateMerkleRoot()
	require.NoError(t, err)
	assert.Equal(t, root1, root2, "reconstruction must not alter the existing git history")
}

// ---------------------------------------------------------------------------
// Constructor validation tests
// ---------------------------------------------------------------------------

// TestBootstrap_NilConfigReturnsError verifies that a nil config is rejected.
func TestBootstrap_NilConfigReturnsError(t *testing.T) {
	t.Parallel()
	svc, err := NewGitLedgerService(nil, testutil.NewTestLogger(), nil)
	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "config")
}

// TestBootstrap_NilVaultReturnsError verifies that a nil vault is rejected.
func TestBootstrap_NilVaultReturnsError(t *testing.T) {
	t.Parallel()
	config := &LedgerConfig{}
	svc, err := NewGitLedgerService(config, testutil.NewTestLogger(), nil)
	require.Error(t, err)
	assert.Nil(t, svc)
	assert.Contains(t, err.Error(), "vault")
}

// TestBootstrap_BootstrapFailureOnUnwritableBaseDir verifies that bootstrap
// returns an error when the base directory cannot be created (e.g. under a
// read-only parent).
func TestBootstrap_BootstrapFailureOnUnwritableBaseDir(t *testing.T) {
	t.Parallel()

	// Create a file to block directory creation — os.MkdirAll will fail because
	// the path component is a file, not a directory. This is cross-platform,
	// unlike chmod 0555 which doesn't prevent writes on Windows.
	blocker := filepath.Join(testutil.OperatorDir(t), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0644))

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	tempDir := testutil.OperatorDir(t)
	fileSvc := newTestFileSvc(t, tempDir)
	require.NoError(t, err)
	vHeader, _, err := vault.NewVaultHeader(privKey.Bytes())
	require.NoError(t, err)
	require.NoError(t, vHeader.Save(fileSvc))
	testVault, err := vault.NewVault(&vault.VaultConfig{FileSvc: fileSvc, Logger: testutil.NewTestLogger()})
	require.NoError(t, err)
	t.Cleanup(func() { testVault.Close() })

	config := &LedgerConfig{
		EncryptionVault: testVault,
	}
	fileSvc, err = fs.NewRuntimeFileService(blocker, testutil.NewTestLogger())
	require.NoError(t, err)
	svc, err := NewGitLedgerService(config, testutil.NewTestLogger(), fileSvc)
	require.Error(t, err)
	assert.Nil(t, svc)
}

// ---------------------------------------------------------------------------
// Session management tests (lazy init still works alongside bootstrap)
// ---------------------------------------------------------------------------

// TestBootstrap_OpenSessionLedgerEmptyReturnsFilesDir verifies that an
// empty session ID returns the default files/ directory (not a session repo).
func TestBootstrap_OpenSessionLedgerEmptyReturnsFilesDir(t *testing.T) {
	t.Parallel()
	svc, ledgerDir := setupBootstrapLedger(t)

	path, err := svc.openSessionLedger("")
	require.NoError(t, err)

	expectedFilesDir := filepath.Join(ledgerDir, constants.FilesDirname)
	assert.Equal(t, expectedFilesDir, path)
}

// TestBootstrap_SessionRepoCreatedLazily verifies that a per-session git repo
// is created on first access (not during bootstrap) and has a valid initial commit.
func TestBootstrap_SessionRepoCreatedLazily(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	sessionID := "bootstrap-test-session"
	sessionRelPath := filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.SessionsDirname, sessionID)
	sessionPath := svc.fileSvc.Resolve(sessionRelPath)

	// Before creation, the session directory should not exist, and a read-path lookup must not create it
	_, err := svc.fileSvc.Stat(t.Context(), filepath.Join(sessionRelPath, constants.GitDirname))
	require.ErrorIs(t, err, constants.ErrNotFound, "session .git should not exist before first access")
	_, err = svc.openSessionLedger(sessionID)
	require.ErrorIs(t, err, constants.ErrLedgerSessionNotFound)
	_, err = svc.fileSvc.Stat(t.Context(), sessionRelPath)
	require.ErrorIs(t, err, constants.ErrNotFound, "a read-path lookup must not create the session ledger")

	// After creation, it should exist and be a valid git repo
	path, err := svc.createSessionLedger(sessionID)
	require.NoError(t, err)
	assert.Equal(t, sessionPath, path)

	_, err = svc.fileSvc.Stat(t.Context(), filepath.Join(sessionRelPath, constants.GitDirname))
	require.NoError(t, err, "session .git must exist after createSessionLedger")

	// Verify the session repo has an initial commit
	repo, err := git.PlainOpen(sessionPath)
	require.NoError(t, err)
	ref, err := repo.Head()
	require.NoError(t, err)
	commit, err := repo.CommitObject(ref.Hash())
	require.NoError(t, err)
	assert.Equal(t, "Initial ledger commit", strings.TrimSpace(commit.Message))
}

// TestBootstrap_SessionRepoIdempotent verifies that creating a session ledger
// twice for the same session ID returns the same path and does not reinitialize.
func TestBootstrap_SessionRepoIdempotent(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	sessionID := "idempotent-session"

	path1, err := svc.createSessionLedger(sessionID)
	require.NoError(t, err)

	path2, err := svc.createSessionLedger(sessionID)
	require.NoError(t, err)

	path3, err := svc.openSessionLedger(sessionID)
	require.NoError(t, err)

	assert.Equal(t, path1, path2)
	assert.Equal(t, path1, path3)
}

// ---------------------------------------------------------------------------
// End-to-end: git operations work immediately after construction
// ---------------------------------------------------------------------------

// TestBootstrap_MutationWorksImmediatelyAfterConstruction verifies that a
// full write-mirror cycle works immediately after construction without any
// prior "warm-up" mutations. This simulates a scenario where the operator
// starts, performs HTTP-only actions, and then later needs to write a file.
func TestBootstrap_MutationWorksImmediatelyAfterConstruction(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)
	// Host files live outside the runtime .ztd/ tree; mirror writes are governed FILE_EDIT targets.
	tempDir := testutil.OperatorDir(t)

	// No mutations have been performed yet. Directly do a file write.
	testFile := filepath.Join(tempDir, "immediate_write.txt")
	result := recordMutation(t, svc, "sess-immediate", testFile, tempDir, "immediate content")
	assert.NotEmpty(t, result.LedgerHashAfter)

	// The snapshot is read back from the session ledger's git objects.
	mirrored := readLedgerSnapshot(t, svc, "sess-immediate", result)
	assert.Equal(t, "immediate content", string(mirrored))
}

// TestBootstrap_DiffStatWorksImmediatelyAfterConstruction verifies that
// diff operations work on the bootstrapped repo without prior mutations.
// This uses the public two-phase mirror API to ensure the full pipeline
// works from a freshly bootstrapped state.
func TestBootstrap_DiffStatWorksImmediatelyAfterConstruction(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)
	// Host files live outside the runtime .ztd/ tree; mirror writes are governed FILE_EDIT targets.
	tempDir := testutil.OperatorDir(t)

	// First mutation: create a file
	testFile := filepath.Join(tempDir, "diffstat_immediate.txt")
	result1 := recordMutation(t, svc, "sess-diffstat-boot", testFile, tempDir, "line one\nline two\n")

	hashBefore := result1.LedgerHashAfter
	require.NotEmpty(t, hashBefore)

	// Second mutation: modify the file
	result2 := recordMutation(t, svc, "sess-diffstat-boot", testFile, tempDir, "line one\nline two\nline three\n")

	hashAfter := result2.LedgerHashAfter
	require.NotEmpty(t, hashAfter)
	assert.NotEqual(t, hashBefore, hashAfter)

	// Diff stat should work on the bootstrapped repo
	stat, err := svc.GetDiffStat(hashBefore, hashAfter, testFile, "sess-diffstat-boot")
	require.NoError(t, err)
	assert.NotEmpty(t, stat)
}

// TestBootstrap_GetFileHistoryEmptyRepo verifies that GetFileHistory on the
// freshly bootstrapped repo returns no error and empty results.
func TestBootstrap_GetFileHistoryEmptyRepo(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	history, err := svc.GetFileHistory(t.Context(), "/some/nonexistent/file.txt", nil, 10, "")
	require.NoError(t, err)
	assert.Empty(t, history)
}

// ---------------------------------------------------------------------------
// Concurrent bootstrap safety
// ---------------------------------------------------------------------------

// TestBootstrap_ConcurrentReadersAfterConstruction verifies that multiple
// goroutines can read from the bootstrapped repo concurrently without issues.
func TestBootstrap_ConcurrentReadersAfterConstruction(t *testing.T) {
	t.Parallel()
	svc, _ := setupBootstrapLedger(t)

	const goroutines = 10
	done := make(chan error, goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			_, err := svc.GetStateMerkleRoot()
			done <- err
		}()
	}

	for i := 0; i < goroutines; i++ {
		err := <-done
		assert.NoError(t, err)
	}
}

// ---------------------------------------------------------------------------
// Gitignore content test
// ---------------------------------------------------------------------------

// TestBootstrap_GitignoreContent verifies the .gitignore file in the files/
// directory has the expected content.
func TestBootstrap_GitignoreContent(t *testing.T) {
	t.Parallel()
	svc, ledgerDir := setupBootstrapLedger(t)

	gitignorePath := filepath.Join(ledgerDir, constants.FilesDirname, constants.GitignoreFilename)
	// gitignorePath is a .ztd/ runtime ledger path (under
	// .ztd/data/ledger/files/.gitignore), so read it via fileSvc (rule 2)
	// using the readLedgerFile helper from ledger_test.go.
	content := readLedgerFile(t, svc.fileSvc, gitignorePath)
	assert.Contains(t, string(content), "ztd Ledger")
}

// ---------------------------------------------------------------------------
// Files dir git repo is a proper worktree (not bare)
// ---------------------------------------------------------------------------

// TestBootstrap_FilesDirIsNotBareRepo verifies the files/ repo is a working
// tree (not bare), so worktree operations like Add and Commit work correctly.
func TestBootstrap_FilesDirIsNotBareRepo(t *testing.T) {
	t.Parallel()
	_, ledgerDir := setupBootstrapLedger(t)

	filesDir := filepath.Join(ledgerDir, constants.FilesDirname)
	repo, err := git.PlainOpen(filesDir)
	require.NoError(t, err)

	w, err := repo.Worktree()
	require.NoError(t, err)
	assert.NotNil(t, w)
}

// TestBootstrap_FilesDirWorktreeStatusClean verifies that after bootstrap, the
// files/ worktree has a clean status (the initial commit captured everything).
func TestBootstrap_FilesDirWorktreeStatusClean(t *testing.T) {
	t.Parallel()
	_, ledgerDir := setupBootstrapLedger(t)

	filesDir := filepath.Join(ledgerDir, constants.FilesDirname)
	repo, err := git.PlainOpen(filesDir)
	require.NoError(t, err)

	w, err := repo.Worktree()
	require.NoError(t, err)

	status, err := w.Status()
	require.NoError(t, err)
	assert.True(t, status.IsClean(), "worktree should be clean after bootstrap")
}

// ---------------------------------------------------------------------------
// Read-only opener tests
// ---------------------------------------------------------------------------

// TestLedgerReader_WritesNothingOverAnEmptyRuntime verifies that the read-only opener never
// bootstraps: over a runtime with no ledger it creates nothing and its first read fails.
func TestLedgerReader_WritesNothingOverAnEmptyRuntime(t *testing.T) {
	t.Parallel()
	lms, _ := setupTestLedger(t)
	fileSvc := newTestFileSvc(t, testutil.OperatorDir(t))

	reader, err := OpenGitLedgerReader(lms.config, testutil.NewTestLogger(), fileSvc)
	require.NoError(t, err)
	_, err = reader.ListCommits("", 0)
	require.Error(t, err)
	_, err = reader.ListCommits("never-created", 0)
	require.ErrorIs(t, err, constants.ErrLedgerSessionNotFound)

	// The runtime tree owns the bare directories; bootstrap would add the repository and sessions/.
	ledgerRel := filepath.Join(constants.DataDirname, constants.LedgerDirname)
	for _, rel := range []string{
		filepath.Join(ledgerRel, constants.FilesDirname, constants.GitDirname),
		filepath.Join(ledgerRel, constants.SessionsDirname),
	} {
		exists, err := fileSvc.FileExists(t.Context(), rel)
		require.NoError(t, err)
		assert.False(t, exists, "the reader bootstrapped %s", rel)
	}
}

// TestLedgerReader_ReadsTheWritersTrailWithoutAddingToIt verifies that a reader over a live
// ledger sees the writer's commits and snapshots and leaves the trail unchanged.
func TestLedgerReader_ReadsTheWritersTrailWithoutAddingToIt(t *testing.T) {
	t.Parallel()
	lms, tempDir := setupTestLedger(t)
	const session = "reader-session"
	path := filepath.Join(tempDir, "read.txt")
	result := recordMutation(t, lms, session, path, tempDir, "content")
	want, err := lms.ListCommits(session, 0)
	require.NoError(t, err)

	reader, err := OpenGitLedgerReader(lms.config, testutil.NewTestLogger(), lms.fileSvc)
	require.NoError(t, err)
	got, err := reader.ListCommits(session, 0)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	content, err := reader.GetFileAtCommit(path, result.LedgerHashAfter, session)
	require.NoError(t, err)
	assert.Equal(t, "content", content)
	_, err = reader.GetStateMerkleRoot()
	require.NoError(t, err)

	assert.Equal(t, len(want), commitCount(t, lms, session), "reads add no commits")
}
