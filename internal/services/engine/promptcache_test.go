// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func openTestPromptCache(t *testing.T, dir string, signer *Signer, maxBytes int64, minTokens int) *PromptCache {
	t.Helper()
	c, err := OpenPromptCache(PromptCacheConfig{
		Dir:       dir,
		Signer:    signer,
		MaxBytes:  maxBytes,
		MinTokens: minTokens,
		Logger:    slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	return c
}

func newTestCacheSigner(t *testing.T) *Signer {
	t.Helper()
	signer, err := GenerateSigner()
	require.NoError(t, err)
	return signer
}

func testTokenSeq(n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = int32(1000 + i)
	}
	return out
}

func cacheFilesIn(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*"+cacheExt))
	require.NoError(t, err)
	return m
}

func TestOpenPromptCache_ValidatesConfigAndRejectsSymlinkDir(t *testing.T) {
	signer := newTestCacheSigner(t)
	logger := slog.New(slog.DiscardHandler)
	base := testutil.TempDir(t)

	_, err := OpenPromptCache(PromptCacheConfig{Signer: signer, MaxBytes: 1024, MinTokens: 4, Logger: logger})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	_, err = OpenPromptCache(PromptCacheConfig{Dir: base, MaxBytes: 1024, MinTokens: 4, Logger: logger})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	_, err = OpenPromptCache(PromptCacheConfig{Dir: base, Signer: signer, MaxBytes: 0, MinTokens: 4, Logger: logger})
	require.ErrorIs(t, err, constants.ErrEnginePromptCacheConfig)

	_, err = OpenPromptCache(PromptCacheConfig{Dir: base, Signer: signer, MaxBytes: 1024, MinTokens: 0, Logger: logger})
	require.ErrorIs(t, err, constants.ErrEnginePromptCacheConfig)

	realDir := filepath.Join(base, "real")
	require.NoError(t, os.MkdirAll(realDir, constants.PermDirPrivate))
	linkDir := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(realDir, linkDir))
	_, err = OpenPromptCache(PromptCacheConfig{Dir: linkDir, Signer: signer, MaxBytes: 1024, MinTokens: 4, Logger: logger})
	require.ErrorIs(t, err, constants.ErrEnginePromptCacheConfig)
}

func TestPromptCache_DenseLongestPrefixAndScopeIsolation(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 4)
	s := c.Scope("model", "policy")
	s.Store(testTokenSeq(8), 0, []byte("state-8"))
	s.Store(testTokenSeq(16), 0, []byte("state-16"))
	c.Wait()

	n, total, st, ok := s.Lookup(append(testTokenSeq(16), 7, 7, 7), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 16, n)
	assert.Equal(t, 16, total)
	assert.Equal(t, "state-16", string(st))

	// A request sharing 12 tokens reuses the entry covering them.
	n, total, _, ok = s.Lookup(append(testTokenSeq(12), 5), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 12, n)
	assert.Equal(t, 16, total)

	// Respects MinMatch (already resident in RAM).
	_, _, _, ok = s.Lookup(append(testTokenSeq(12), 5), CacheConstraint{MinMatch: 12})
	assert.False(t, ok)

	// Respects MaxTokens (n_ctx): skips state-16 (>=16) and falls back to state-8;
	// at MaxTokens=8 both entries are skipped.
	n, total, st, ok = s.Lookup(append(testTokenSeq(16), 7), CacheConstraint{MaxTokens: 16})
	require.True(t, ok)
	assert.Equal(t, 8, n)
	assert.Equal(t, 8, total)
	assert.Equal(t, "state-8", string(st))

	_, _, _, ok = s.Lookup(append(testTokenSeq(16), 7), CacheConstraint{MaxTokens: 8})
	assert.False(t, ok)

	diverged := testTokenSeq(16)
	diverged[2] = 1
	_, _, _, ok = s.Lookup(diverged, CacheConstraint{})
	assert.False(t, ok, "a request sharing fewer than MinTokens must miss")

	_, _, _, ok = c.Scope("other-model", "policy").Lookup(testTokenSeq(16), CacheConstraint{})
	assert.False(t, ok, "another model must miss")
	_, _, _, ok = c.Scope("model", "other-policy").Lookup(testTokenSeq(16), CacheConstraint{})
	assert.False(t, ok, "another policy must miss")
}

func TestPromptCache_Gemma4SlidingWindowSkipsUnsafeTrimAndSelectsValidSnapshot(t *testing.T) {
	// Simulates Gemma 4 E4B (n_swa = 512) multi-turn thinking behavior:
	// - Post-prefill snapshot at 2200 tokens has SWA window [1688..2199] (minPos=1688).
	// - Post-generation snapshot at 2400 tokens (including stripped <|channel>thought)
	//   has SWA window [1888..2399] (minPos=1888).
	// - Turn 2 shares 2202 tokens with the 2400-token snapshot (diverging inside
	//   thought) and 2200 tokens with the 2200-token snapshot.
	// Trimming the 2400-token snapshot to 2202 would leave SWA positions
	// [1691..1887] missing, so Lookup MUST skip it and select the 2200-token entry.
	const swaWindow = 512
	dir := filepath.Join(testutil.TempDir(t), "cache-gemma4")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 256)
	s := c.Scope("gemma4-e4b", "policy")

	turn1Prompt := testTokenSeq(2200)
	turn1AfterGen := append(append([]int32(nil), turn1Prompt...), make([]int32, 200)...)
	for i := 0; i < 200; i++ {
		turn1AfterGen[2200+i] = int32(50000 + i)
	}
	s.Store(turn1Prompt, 2200-swaWindow, []byte("prefill-2200"))
	s.Store(turn1AfterGen, 2400-swaWindow, []byte("after-gen-2400"))
	c.Wait()

	// Turn 2 shares tokens [0..2201] with turn1AfterGen (2202 tokens), then diverges.
	turn2Prompt := append([]int32(nil), turn1AfterGen[:2202]...)
	turn2Prompt = append(turn2Prompt, 99999, 99998, 99997)

	constraint := CacheConstraint{SWAWindow: swaWindow, MaxTokens: 8192}
	match, total, st, ok := s.Lookup(turn2Prompt, constraint)
	require.True(t, ok)
	assert.Equal(t, 2200, match)
	assert.Equal(t, 2200, total)
	assert.Equal(t, "prefill-2200", string(st))

	// Exact replay of turn1Prompt (2200 tokens): posEval = 2199, needMin = 1688 == minPos -> valid!
	match, total, st, ok = s.Lookup(turn1Prompt, constraint)
	require.True(t, ok)
	assert.Equal(t, 2200, match)
	assert.Equal(t, 2200, total)
	assert.Equal(t, "prefill-2200", string(st))

	// Strict continuation of turn1AfterGen (no thinking stripped): posEval = 2400, needMin = 1889 >= 1888 -> valid!
	contPrompt := append(append([]int32(nil), turn1AfterGen...), 77777)
	match, total, st, ok = s.Lookup(contPrompt, constraint)
	require.True(t, ok)
	assert.Equal(t, 2400, match)
	assert.Equal(t, 2400, total)
	assert.Equal(t, "after-gen-2400", string(st))

	// Different user sharing only the first 1500 tokens: neither 2200 (minPos=1688)
	// nor 2400 (minPos=1888) covers SWA window [989..1499] -> MUST miss cleanly.
	siblingPrompt := append(append([]int32(nil), turn1Prompt[:1500]...), 88888, 88889)
	_, _, _, ok = s.Lookup(siblingPrompt, constraint)
	assert.False(t, ok)

	// Short prompt <= swaWindow has minPos = 0 and can be trimmed arbitrarily.
	shortPrompt := testTokenSeq(400)
	s.Store(shortPrompt, 0, []byte("short-400"))
	c.Wait()
	shortDiverged := append(append([]int32(nil), shortPrompt[:300]...), 42424)
	match, total, st, ok = s.Lookup(shortDiverged, constraint)
	require.True(t, ok)
	assert.Equal(t, 300, match)
	assert.Equal(t, 400, total)
	assert.Equal(t, "short-400", string(st))
}

func TestPromptCache_RecurrentExactOnlyRequiresStrictExtension(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache-recurrent")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 4)
	s := c.Scope("mamba", "policy")
	s.Store(testTokenSeq(10), 9, []byte("rec-10"))
	c.Wait()

	constraint := CacheConstraint{ExactOnly: true}

	// Exact same length requires trimming 1 token for fresh logits -> cannot reuse recurrent state.
	_, _, _, ok := s.Lookup(testTokenSeq(10), constraint)
	assert.False(t, ok)

	// Shorter diverging prompt -> cannot reuse recurrent state.
	_, _, _, ok = s.Lookup(append(testTokenSeq(8), 999), constraint)
	assert.False(t, ok)

	// Strict extension -> posEval = 10 == total -> reusable!
	match, total, st, ok := s.Lookup(append(testTokenSeq(10), 999), constraint)
	require.True(t, ok)
	assert.Equal(t, 10, match)
	assert.Equal(t, 10, total)
	assert.Equal(t, "rec-10", string(st))
}

func TestPromptCache_SurvivesRestart(t *testing.T) {
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "cache")
	keyPath := filepath.Join(base, "signing.key")
	signer, err := CreateSignerFile(keyPath)
	require.NoError(t, err)

	c := openTestPromptCache(t, dir, signer, 1<<30, 4)
	c.Scope("m", "p").Store(testTokenSeq(10), 0, []byte("persisted"))
	c.Wait()

	signer2, err := LoadSigner(keyPath)
	require.NoError(t, err)
	c2 := openTestPromptCache(t, dir, signer2, 1<<30, 4)
	n, _, st, ok := c2.Scope("m", "p").Lookup(testTokenSeq(10), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 10, n)
	assert.Equal(t, "persisted", string(st))
}

func TestPromptCache_RejectsTamperingAndDeletesEntry(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"state byte flipped": func(t *testing.T, path string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			raw[len(raw)-1] ^= 0xff
			require.NoError(t, os.WriteFile(path, raw, constants.PermFilePrivate))
		},
		"trailing bytes appended": func(t *testing.T, path string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			raw = append(raw, 'X')
			require.NoError(t, os.WriteFile(path, raw, constants.PermFilePrivate))
		},
		"header token count edited": func(t *testing.T, path string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, bytes.Replace(raw, []byte(`"n_tokens":10`), []byte(`"n_tokens":9`), 1), constants.PermFilePrivate))
		},
		"header min_pos edited": func(t *testing.T, path string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, bytes.Replace(raw, []byte(`"min_pos":5`), []byte(`"min_pos":0`), 1), constants.PermFilePrivate))
		},
		"token list edited": func(t *testing.T, path string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, bytes.Replace(raw, []byte(`1009]`), []byte(`1666]`), 1), constants.PermFilePrivate))
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			base := testutil.TempDir(t)
			dir := filepath.Join(base, "cache")
			signer := newTestCacheSigner(t)
			c := openTestPromptCache(t, dir, signer, 1<<30, 4)
			c.Scope("m", "p").Store(testTokenSeq(10), 5, []byte("good-state"))
			c.Wait()

			files := cacheFilesIn(t, dir)
			require.Len(t, files, 1)
			tamper(t, files[0])

			c2 := openTestPromptCache(t, dir, signer, 1<<30, 4)
			_, _, _, ok := c2.Scope("m", "p").Lookup(append(testTokenSeq(10), 42), CacheConstraint{SWAWindow: 6})
			assert.False(t, ok)
			assert.Empty(t, cacheFilesIn(t, dir), "rejected entry must be removed")
		})
	}

	t.Run("state tampered after startup indexing is rejected on load", func(t *testing.T) {
		dir := filepath.Join(testutil.TempDir(t), "cache")
		signer := newTestCacheSigner(t)
		c := openTestPromptCache(t, dir, signer, 1<<30, 4)
		c.Scope("m", "p").Store(testTokenSeq(10), 0, []byte("good-state"))
		c.Wait()

		files := cacheFilesIn(t, dir)
		require.Len(t, files, 1)
		raw, err := os.ReadFile(files[0])
		require.NoError(t, err)
		raw[len(raw)-1] ^= 0xff
		require.NoError(t, os.WriteFile(files[0], raw, constants.PermFilePrivate))

		_, _, _, ok := c.Scope("m", "p").Lookup(testTokenSeq(10), CacheConstraint{})
		assert.False(t, ok)
		assert.Empty(t, cacheFilesIn(t, dir))
	})
}

func TestPromptCache_RejectsOtherKeyAndSymlinkEntry(t *testing.T) {
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "cache")
	attacker := newTestCacheSigner(t)
	planted := openTestPromptCache(t, dir, attacker, 1<<30, 4)
	planted.Scope("m", "p").Store(testTokenSeq(10), 0, []byte("planted"))
	planted.Wait()

	engineSigner := newTestCacheSigner(t)
	c := openTestPromptCache(t, dir, engineSigner, 1<<30, 4)
	_, _, _, ok := c.Scope("m", "p").Lookup(testTokenSeq(10), CacheConstraint{})
	assert.False(t, ok, "an entry signed by another key must not load")
	assert.Empty(t, cacheFilesIn(t, dir))

	// Plant a symlink .kvc pointing outside the cache dir; OpenPromptCache must reject and unlink it.
	target := filepath.Join(base, "outside.txt")
	require.NoError(t, os.WriteFile(target, []byte("secret"), constants.PermFilePrivate))
	linkPath := filepath.Join(dir, "evil"+cacheExt)
	require.NoError(t, os.Symlink(target, linkPath))

	c2 := openTestPromptCache(t, dir, engineSigner, 1<<30, 4)
	entries, _ := c2.Stats()
	assert.Equal(t, 0, entries)
	assert.Empty(t, cacheFilesIn(t, dir))
	// Target outside cache dir must remain untouched.
	raw, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(raw))
}

func TestPromptCache_EvictsLeastRecentlyUsedAndEnforcesLimitOnReopen(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	signer := newTestCacheSigner(t)
	state := bytes.Repeat([]byte{1}, 1000)
	c := openTestPromptCache(t, dir, signer, 3600, 4)
	s := c.Scope("m", "p")
	s.Store(testTokenSeq(5), 0, append([]byte(nil), state...))
	c.Wait()
	time.Sleep(2 * time.Millisecond)
	s.Store(testTokenSeq(6), 0, append([]byte(nil), state...))
	c.Wait()
	time.Sleep(2 * time.Millisecond)
	_, _, _, ok := s.Lookup(testTokenSeq(5), CacheConstraint{}) // touch older entry
	require.True(t, ok)
	time.Sleep(2 * time.Millisecond)
	s.Store(testTokenSeq(7), 0, append([]byte(nil), state...))
	c.Wait()

	n, bytesUsed := c.Stats()
	assert.Equal(t, 2, n)
	assert.LessOrEqual(t, bytesUsed, int64(3600))
	assert.False(t, s.Has(testTokenSeq(6)), "least recently used entry is evicted")
	assert.True(t, s.Has(testTokenSeq(5)))
	assert.True(t, s.Has(testTokenSeq(7)))

	// Reopening with a smaller limit evicts down to the new cap immediately.
	cSmall := openTestPromptCache(t, dir, signer, 1800, 4)
	n2, bytesUsed2 := cSmall.Stats()
	assert.Equal(t, 1, n2)
	assert.LessOrEqual(t, bytesUsed2, int64(1800))
}
