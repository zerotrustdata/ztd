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

func openTestPromptCache(t *testing.T, dir string, signer *Signer, maxBytes, ramBytes int64, minTokens int) *PromptCache {
	t.Helper()
	c, err := OpenPromptCache(PromptCacheConfig{
		Dir:         dir,
		Signer:      signer,
		MaxBytes:    maxBytes,
		RAMMaxBytes: ramBytes,
		MinTokens:   minTokens,
		Logger:      slog.New(slog.DiscardHandler),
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

func storeTestRoot(s PrefixCache, tokens []int32, minPos int, state string) string {
	return s.Store(&CacheEntry{Tokens: tokens, MinPos: minPos, State: []byte(state)})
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

	_, err = OpenPromptCache(PromptCacheConfig{Dir: base, Signer: signer, MaxBytes: 1024, RAMMaxBytes: -1, MinTokens: 4, Logger: logger})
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

func TestPromptCache_DenseLongestPrefixKVConfigAndScopeIsolation(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 0, 4)
	s := c.Scope("model", "k=f16,v=f16,swa_full=1,fa=auto", "policy")
	storeTestRoot(s, testTokenSeq(8), 0, "state-8")
	storeTestRoot(s, testTokenSeq(16), 0, "state-16")
	c.Wait()

	n, e, tier, ok := s.Lookup(append(testTokenSeq(16), 7, 7, 7), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 16, n)
	assert.Equal(t, "disk", tier)
	assert.Equal(t, "state-16", string(e.State))

	// A request sharing 12 tokens reuses the entry covering them.
	n, e, _, ok = s.Lookup(append(testTokenSeq(12), 5), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 12, n)
	assert.Len(t, e.Tokens, 16)

	// Respects MinMatch (already resident in VRAM).
	_, _, _, ok = s.Lookup(append(testTokenSeq(12), 5), CacheConstraint{MinMatch: 12})
	assert.False(t, ok)

	// Respects MaxTokens (n_ctx): skips state-16 (>=16) and falls back to state-8.
	n, e, _, ok = s.Lookup(append(testTokenSeq(16), 7), CacheConstraint{MaxTokens: 16})
	require.True(t, ok)
	assert.Equal(t, 8, n)
	assert.Equal(t, "state-8", string(e.State))

	_, _, _, ok = s.Lookup(append(testTokenSeq(16), 7), CacheConstraint{MaxTokens: 8})
	assert.False(t, ok)

	diverged := testTokenSeq(16)
	diverged[2] = 1
	_, _, _, ok = s.Lookup(diverged, CacheConstraint{})
	assert.False(t, ok, "a request sharing fewer than MinTokens must miss")

	// Another model or KV configuration never matches.
	_, _, _, ok = c.Scope("other-model", "k=f16,v=f16,swa_full=1,fa=auto", "policy").Lookup(testTokenSeq(16), CacheConstraint{})
	assert.False(t, ok)
	_, _, _, ok = c.Scope("model", "k=q8_0,v=q8_0,swa_full=1,fa=on", "policy").Lookup(testTokenSeq(16), CacheConstraint{})
	assert.False(t, ok)
}

func TestPromptCache_PolicyScopedToToolsSegmentAllowsPrefixReuseAcrossPolicyEdits(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 0, 4)
	s := c.Scope("model", "kv", "policy-a")
	id := s.Store(&CacheEntry{
		Tokens: testTokenSeq(16),
		State:  []byte("st"),
		Segments: []Segment{
			{Kind: "system", End: 6},
			{Kind: "tools", End: 10},
			{Kind: "conversation", End: 16},
		},
	})
	require.NotEmpty(t, id)
	c.Wait()

	// Under policy-b, an identical prefix (or prefix before tools) still hits
	// and preserves the policy digest that shaped the tools segment.
	e, ok := c.Scope("model", "kv", "policy-b").Get(id)
	require.True(t, ok)
	require.Len(t, e.Segments, 3)
	assert.Empty(t, e.Segments[0].PolicySHA256)
	assert.Equal(t, "policy-a", e.Segments[1].PolicySHA256)
	assert.Empty(t, e.Segments[2].PolicySHA256)

	n, _, _, ok := c.Scope("model", "kv", "policy-b").Lookup(append(testTokenSeq(8), 5, 5), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 8, n)
}

func TestPromptCache_PrefixTreeParentChildLookupAndOrphanCleanupOnReopen(t *testing.T) {
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "cache")
	signer := newTestCacheSigner(t)
	c := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
	s := c.Scope("model", "kv", "p")

	root := storeTestRoot(s, testTokenSeq(10), 0, "root-state")
	require.NotEmpty(t, root)
	a := append(testTokenSeq(10), 1, 1, 1, 1)
	b := append(testTokenSeq(10), 2, 2, 2, 2, 2)
	idA := s.Store(&CacheEntry{Tokens: a, Start: 10, Parent: root, State: []byte("leaf-a")})
	idB := s.Store(&CacheEntry{Tokens: b, Start: 10, Parent: root, State: []byte("leaf-b")})
	require.NotEmpty(t, idA)
	require.NotEmpty(t, idB)
	c.Wait()

	assert.Equal(t, 1, c.Stats().Roots)

	// Child must sit on an existing parent matching Tokens[:Start] exactly.
	assert.Empty(t, s.Store(&CacheEntry{Tokens: append(testTokenSeq(9), 3, 3), Start: 9, Parent: root, State: []byte("x")}))
	assert.Empty(t, s.Store(&CacheEntry{Tokens: append(testTokenSeq(10), 3), Start: 10, Parent: "nonexistent", State: []byte("x")}))

	n, e, _, ok := s.Lookup(append(b, 9), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, len(b), n)
	assert.Equal(t, idB, e.ID)
	assert.Equal(t, 10, e.Start)
	assert.Equal(t, root, e.Parent)
	assert.Equal(t, "leaf-b", string(e.State))

	// A shared prefix matching only the root resolves to the root, not a child.
	n, e, _, ok = s.Lookup(append(testTokenSeq(10), 7, 7), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 10, n)
	assert.Equal(t, root, e.ID)

	id, ok := s.Find(a)
	require.True(t, ok)
	assert.Equal(t, idA, id)
	id, ok = s.Find(testTokenSeq(10))
	require.True(t, ok)
	assert.Equal(t, root, id)

	// Deleting the root removes orphaned children on the next open.
	require.NoError(t, os.Remove(filepath.Join(dir, root+cacheExt)))
	c2 := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
	assert.Equal(t, 0, c2.Stats().Entries)
	assert.Empty(t, cacheFilesIn(t, dir))
}

func TestPromptCache_RAMTierServesPromotesEvictsAndWarmsInBackground(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	signer := newTestCacheSigner(t)
	c := openTestPromptCache(t, dir, signer, 1<<30, 100, 4)
	s := c.Scope("model", "kv", "p")

	storeTestRoot(s, testTokenSeq(8), 0, string(bytes.Repeat([]byte("a"), 40)))
	c.Wait()

	_, _, tier, ok := s.Lookup(testTokenSeq(8), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, "ram", tier, "freshly stored entry is served from RAM")

	storeTestRoot(s, testTokenSeq(9)[1:], 0, string(bytes.Repeat([]byte("b"), 40)))
	storeTestRoot(s, append([]int32{7}, testTokenSeq(8)...), 0, string(bytes.Repeat([]byte("c"), 40)))
	c.Wait()
	assert.LessOrEqual(t, c.Stats().RAMBytes, int64(100), "RAM tier stays within its byte budget")

	// Reopening reads from disk once, then promotes and serves from RAM.
	c2 := openTestPromptCache(t, dir, signer, 1<<30, 100, 4)
	s2 := c2.Scope("model", "kv", "p")
	_, _, tier, ok = s2.Lookup(testTokenSeq(8), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, "disk", tier)
	_, _, tier, ok = s2.Lookup(testTokenSeq(8), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, "ram", tier)
	assert.Equal(t, 1, c2.Stats().Hits.Disk)
	assert.Equal(t, 1, c2.Stats().Hits.RAM)

	// Warm promotes from disk asynchronously and is joined cleanly by Wait.
	c3 := openTestPromptCache(t, dir, signer, 1<<30, 100, 4)
	c3.Scope("model", "kv", "p").Warm(testTokenSeq(8))
	c3.Wait()
	assert.Equal(t, 1, c3.Stats().RAMItems)
}

func TestPromptCache_Gemma4SlidingWindowSkipsUnsafeTrimAndHandlesTreeChildMinPos(t *testing.T) {
	// Simulates Gemma 4 E4B (n_swa = 512): llama_kv_cache::state_write drops
	// SWA-masked cells on serialization even under swa_full, so serialized
	// entries carry signed min_pos floors and Lookup refuses unsafe trims.
	const swaWindow = 512
	dir := filepath.Join(testutil.TempDir(t), "cache-gemma4")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 0, 256)
	s := c.Scope("gemma4-e4b", "k=f16,v=f16,swa_full=1,fa=auto", "policy")

	rootTokens := testTokenSeq(1400)
	rootID := storeTestRoot(s, rootTokens, 1400-swaWindow, "root-1400")
	require.NotEmpty(t, rootID)

	// Child spanning 200 tokens (< n_swa) stays contiguous with root's minPos (888).
	shortChildToks := append(append([]int32(nil), rootTokens...), make([]int32, 200)...)
	for i := range 200 {
		shortChildToks[1400+i] = int32(40000 + i)
	}
	shortChildID := s.Store(&CacheEntry{
		Tokens: shortChildToks,
		MinPos: 1400 - swaWindow,
		Start:  1400,
		Parent: rootID,
		State:  []byte("child-1600"),
	})
	require.NotEmpty(t, shortChildID)

	// Child spanning 800 tokens (> n_swa) has serialized SWA floor 2200 - 512 = 1688.
	longChildToks := append(append([]int32(nil), shortChildToks...), make([]int32, 600)...)
	for i := range 600 {
		longChildToks[1600+i] = int32(50000 + i)
	}
	longChildID := s.Store(&CacheEntry{
		Tokens: longChildToks,
		MinPos: 2200 - swaWindow,
		Start:  1400,
		Parent: rootID,
		State:  []byte("child-2200"),
	})
	require.NotEmpty(t, longChildID)
	c.Wait()

	constraint := CacheConstraint{SWAWindow: swaWindow, MaxTokens: 8192}

	// Diverging at 1550: longChild (minPos=1688) cannot cover SWA [1039..1549],
	// so Lookup MUST skip it and select shortChild (minPos=888 <= 1039).
	div1550 := append(append([]int32(nil), longChildToks[:1550]...), 99991, 99992)
	match, e, _, ok := s.Lookup(div1550, constraint)
	require.True(t, ok)
	assert.Equal(t, 1550, match)
	assert.Equal(t, shortChildID, e.ID)

	// Strict continuation of longChild (2200 tokens): posEval=2200, needMin=1689 >= 1688 -> hits longChild.
	cont2200 := append(append([]int32(nil), longChildToks...), 77777)
	match, e, _, ok = s.Lookup(cont2200, constraint)
	require.True(t, ok)
	assert.Equal(t, 2200, match)
	assert.Equal(t, longChildID, e.ID)

	// Diverging at 1100 (e.g. policy edit changing tools on Gemma 4): needMin=589 < 888
	// -> serialized root lacks SWA cells [589..887], so Lookup MUST miss cleanly.
	div1100 := append(append([]int32(nil), rootTokens[:1100]...), 88881, 88882)
	_, _, _, ok = s.Lookup(div1100, constraint)
	assert.False(t, ok)
}

func TestPromptCache_RecurrentExactOnlyRequiresStrictExtension(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache-recurrent")
	c := openTestPromptCache(t, dir, newTestCacheSigner(t), 1<<30, 0, 4)
	s := c.Scope("mamba", "kv", "policy")
	storeTestRoot(s, testTokenSeq(10), 9, "rec-10")
	c.Wait()

	constraint := CacheConstraint{ExactOnly: true}
	_, _, _, ok := s.Lookup(testTokenSeq(10), constraint)
	assert.False(t, ok)

	_, _, _, ok = s.Lookup(append(testTokenSeq(8), 999), constraint)
	assert.False(t, ok)

	match, e, _, ok := s.Lookup(append(testTokenSeq(10), 999), constraint)
	require.True(t, ok)
	assert.Equal(t, 10, match)
	assert.Equal(t, "rec-10", string(e.State))
}

func TestPromptCache_SurvivesRestart(t *testing.T) {
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "cache")
	keyPath := filepath.Join(base, "signing.key")
	signer, err := CreateSignerFile(keyPath)
	require.NoError(t, err)

	c := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
	storeTestRoot(c.Scope("m", "kv", "p"), testTokenSeq(10), 0, "persisted")
	c.Wait()

	signer2, err := LoadSigner(keyPath)
	require.NoError(t, err)
	c2 := openTestPromptCache(t, dir, signer2, 1<<30, 0, 4)
	n, e, tier, ok := c2.Scope("m", "kv", "p").Lookup(testTokenSeq(10), CacheConstraint{})
	require.True(t, ok)
	assert.Equal(t, 10, n)
	assert.Equal(t, "disk", tier)
	assert.Equal(t, "persisted", string(e.State))
}

func TestPromptCache_RejectsTamperingAndCascadesToChildren(t *testing.T) {
	cases := map[string]func(b []byte) []byte{
		"state byte flipped": func(b []byte) []byte {
			b[len(b)-1] ^= 0xff
			return b
		},
		"trailing bytes appended": func(b []byte) []byte {
			return append(b, 'X')
		},
		"n_tokens edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"n_tokens":10`), []byte(`"n_tokens":11`), 1)
		},
		"min_pos edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"min_pos":5`), []byte(`"min_pos":0`), 1)
		},
		"start edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"start":0`), []byte(`"start":5`), 1)
		},
		"kv_config edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"kv_config":"kv"`), []byte(`"kv_config":"vk"`), 1)
		},
		"segment policy edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"policy_sha256":"p"`), []byte(`"policy_sha256":"q"`), 1)
		},
		"token list edited": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`1009]`), []byte(`1666]`), 1)
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(testutil.TempDir(t), "cache")
			signer := newTestCacheSigner(t)
			c := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
			c.Scope("m", "kv", "p").Store(&CacheEntry{
				Tokens:   testTokenSeq(10),
				MinPos:   5,
				State:    []byte("good-state"),
				Segments: []Segment{{Kind: "tools", End: 5}},
			})
			c.Wait()

			files := cacheFilesIn(t, dir)
			require.Len(t, files, 1)
			raw, err := os.ReadFile(files[0])
			require.NoError(t, err)
			mutated := mutate(append([]byte(nil), raw...))
			require.NotEqual(t, raw, mutated, "mutation must alter file bytes")
			require.NoError(t, os.WriteFile(files[0], mutated, constants.PermFilePrivate))

			c2 := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
			kv := "kv"
			if name == "kv_config edited" {
				kv = "vk"
			}
			_, _, _, ok := c2.Scope("m", kv, "p").Lookup(append(testTokenSeq(10), 42), CacheConstraint{SWAWindow: 6})
			assert.False(t, ok)
			assert.Empty(t, cacheFilesIn(t, dir), "rejected entry must be removed")
		})
	}

	t.Run("tampered parent cascades deletion to child on load", func(t *testing.T) {
		dir := filepath.Join(testutil.TempDir(t), "cache")
		signer := newTestCacheSigner(t)
		c := openTestPromptCache(t, dir, signer, 1<<30, 0, 4)
		s := c.Scope("m", "kv", "p")
		rootID := storeTestRoot(s, testTokenSeq(8), 0, "root-good")
		childID := s.Store(&CacheEntry{Tokens: append(testTokenSeq(8), 1, 2), Start: 8, Parent: rootID, State: []byte("child-good")})
		require.NotEmpty(t, childID)
		c.Wait()

		// Tamper with root's state bytes on disk after indexing.
		rootPath := filepath.Join(dir, rootID+cacheExt)
		raw, err := os.ReadFile(rootPath)
		require.NoError(t, err)
		raw[len(raw)-1] ^= 0xff
		require.NoError(t, os.WriteFile(rootPath, raw, constants.PermFilePrivate))

		_, ok := s.Get(rootID)
		assert.False(t, ok)
		assert.Empty(t, cacheFilesIn(t, dir), "parent rejection must cascade and delete its child too")
		assert.Equal(t, 0, c.Stats().Entries)
	})
}

func TestPromptCache_RejectsOtherKeyOlderFormatAndSymlinkEntry(t *testing.T) {
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "cache")
	attacker := newTestCacheSigner(t)
	planted := openTestPromptCache(t, dir, attacker, 1<<30, 0, 4)
	storeTestRoot(planted.Scope("m", "kv", "p"), testTokenSeq(10), 0, "planted")
	planted.Wait()

	engineSigner := newTestCacheSigner(t)
	c := openTestPromptCache(t, dir, engineSigner, 1<<30, 0, 4)
	_, _, _, ok := c.Scope("m", "kv", "p").Lookup(testTokenSeq(10), CacheConstraint{})
	assert.False(t, ok, "an entry signed by another key must not load")
	assert.Empty(t, cacheFilesIn(t, dir))

	// Older v1 format file is rejected and removed at startup.
	v1Path := filepath.Join(dir, "legacy"+cacheExt)
	require.NoError(t, os.WriteFile(v1Path, []byte("ZTDKV1\n\x02\x00\x00\x00{}"), constants.PermFilePrivate))

	// Symlink .kvc pointing outside the cache dir is rejected and unlinked without touching target.
	target := filepath.Join(base, "outside.txt")
	require.NoError(t, os.WriteFile(target, []byte("secret"), constants.PermFilePrivate))
	linkPath := filepath.Join(dir, "evil"+cacheExt)
	require.NoError(t, os.Symlink(target, linkPath))

	c2 := openTestPromptCache(t, dir, engineSigner, 1<<30, 0, 4)
	assert.Equal(t, 0, c2.Stats().Entries)
	assert.Empty(t, cacheFilesIn(t, dir))
	raw, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(raw))
}

func TestPromptCache_EvictsChildrenBeforeParentAndEnforcesLimitOnReopen(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), "cache")
	signer := newTestCacheSigner(t)
	c := openTestPromptCache(t, dir, signer, 3200, 0, 4)
	s := c.Scope("m", "kv", "p")

	root := storeTestRoot(s, testTokenSeq(5), 0, string(bytes.Repeat([]byte("r"), 900)))
	require.NotEmpty(t, root)
	c.Wait()
	time.Sleep(2 * time.Millisecond)

	child := s.Store(&CacheEntry{
		Tokens: append(testTokenSeq(5), 1),
		Start:  5,
		Parent: root,
		State:  bytes.Repeat([]byte("a"), 900),
	})
	require.NotEmpty(t, child)
	c.Wait()
	time.Sleep(2 * time.Millisecond)

	storeTestRoot(s, testTokenSeq(7)[2:], 0, string(bytes.Repeat([]byte("z"), 900)))
	c.Wait()

	_, hasRoot := s.Find(testTokenSeq(5))
	_, hasChild := s.Find(append(testTokenSeq(5), 1))
	assert.True(t, hasRoot, "a root with a child must not be evicted before its child")
	assert.False(t, hasChild)

	// Reopening with a smaller cap evicts down to the new limit immediately.
	cSmall := openTestPromptCache(t, dir, signer, 1800, 0, 4)
	assert.Equal(t, 1, cSmall.Stats().Entries)
	assert.LessOrEqual(t, cSmall.Stats().Bytes, int64(1800))
}
