// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// The prompt cache keeps KV-cache snapshots of long prompts so an agent loop,
// a second conversation, or a restarted engine resumes from the longest valid
// saved prefix instead of re-prefilling the prompt. It provides two tiers
// behind the engine's unified KV slots: an LRU RAM tier of verified states and
// an LRU signed local-disk tier. Entries form a prefix tree: a root holds the
// shared system/tools prefix once, and each conversation stores only its own
// suffix on top of that root.
//
// A snapshot is model state the next forward pass trusts completely, so a
// planted or edited file is prompt injection below the text layer. Every entry
// is bound to the model digest, the KV configuration, its parent span, its
// serialized SWA/recurrent floor (min_pos), its segments, and the exact token
// prefix, and signed with the engine's Ed25519 key. An entry that fails any
// check is deleted together with its children and treated as a miss.
//
// Because KV state depends on tokens rather than policy rules that did not
// change the rendered prompt, entries match on model digest and KV
// configuration rather than policy digest; the tools segment records the
// digest of the policy that narrowed it.

const (
	cacheMagic          = "ZTDKV2\n"
	cacheContext        = "ztd-kv-cache-v2"
	cacheExt            = ".kvc"
	cacheTmpSuffix      = ".tmp"
	maxCacheHeaderBytes = 64 << 20 // 64 MiB
	maxCacheStateBytes  = 64 << 30 // 64 GiB
	rootLookupFloor     = 256
)

// PromptCacheConfig configures OpenPromptCache.
type PromptCacheConfig struct {
	Dir         string
	Signer      *Signer
	MaxBytes    int64
	RAMMaxBytes int64
	MinTokens   int
	Logger      *slog.Logger
}

// CacheTierHits reports verified lookups served per prompt-cache tier.
type CacheTierHits struct {
	RAM  int `json:"ram"`
	Disk int `json:"disk"`
}

// CacheStats reports prompt-cache residency, disk/RAM usage, and tier hits.
type CacheStats struct {
	Entries  int           `json:"entries"`
	Bytes    int64         `json:"disk_bytes"`
	RAMBytes int64         `json:"ram_bytes"`
	RAMItems int           `json:"ram_entries"`
	Roots    int           `json:"roots"`
	Hits     CacheTierHits `json:"hits"`
}

// cacheHeader is the signed header of one entry file.
type cacheHeader struct {
	Version      string    `json:"version"`
	ID           string    `json:"id"`
	ModelSHA256  string    `json:"model_sha256"`
	KVConfig     string    `json:"kv_config"`
	NTokens      int       `json:"n_tokens"`
	MinPos       int       `json:"min_pos"`
	PrefixSHA256 string    `json:"prefix_sha256"`
	Start        int       `json:"start"`
	Parent       string    `json:"parent,omitempty"`
	Segments     []Segment `json:"segments,omitempty"`
	StateSHA256  string    `json:"state_sha256"`
	StateBytes   int64     `json:"state_bytes"`
	Created      time.Time `json:"created"`
	Signature    string    `json:"signature"`
	// Tokens are the sequence the entry covers from position 0 (the parent's
	// tokens included); PrefixSHA256 (signed) is their hash.
	Tokens []int32 `json:"tokens"`
}

func (h cacheHeader) payload() []byte {
	segs := []byte("[]")
	if len(h.Segments) > 0 {
		segs, _ = json.Marshal(h.Segments)
	}
	return []byte(strings.Join([]string{
		cacheContext,
		h.ID,
		h.ModelSHA256,
		h.KVConfig,
		strconv.Itoa(h.NTokens),
		strconv.Itoa(h.MinPos),
		h.PrefixSHA256,
		strconv.Itoa(h.Start),
		h.Parent,
		string(segs),
		h.StateSHA256,
		strconv.FormatInt(h.StateBytes, 10),
		h.Created.UTC().Format(time.RFC3339Nano),
	}, "\n"))
}

type cacheEntry struct {
	header cacheHeader
	path   string
	size   int64
	used   time.Time
	onDisk bool
	state  []byte // verified state while held in the RAM tier
	ramAt  time.Time
}

// PromptCache is a signed, size-bounded store of prompt KV states in RAM and
// on local disk.
type PromptCache struct {
	dir       string
	signer    *Signer
	pub       ed25519.PublicKey
	maxBytes  int64
	ramMax    int64
	minTokens int
	logger    *slog.Logger

	tmpSeq atomic.Uint64

	mu       sync.Mutex
	entries  map[string]*cacheEntry // by entry ID
	inFlight map[string]struct{}    // IDs currently being written asynchronously
	total    int64                  // bytes on disk
	ramBytes int64
	hits     CacheTierHits
	writes   sync.WaitGroup
}

// OpenPromptCache validates cfg, opens (creating with owner-only permissions) a
// cache directory, refuses symlinks or non-directory targets, indexes and
// signature-checks regular v2 entry headers, prunes orphaned children whose
// parent is absent, and enforces MaxBytes immediately. State blobs are hashed
// and verified on every disk load so a slow disk does not delay startup.
func OpenPromptCache(cfg PromptCacheConfig) (*PromptCache, error) {
	if strings.TrimSpace(cfg.Dir) == "" {
		return nil, fmt.Errorf("engine: prompt cache dir: %w", constants.ErrMissingRequiredField)
	}
	if cfg.Signer == nil || cfg.Logger == nil {
		return nil, fmt.Errorf("engine: prompt cache requires signer and logger: %w", constants.ErrMissingRequiredField)
	}
	if cfg.MaxBytes <= 0 {
		return nil, fmt.Errorf("engine: prompt cache max_bytes must be positive: %w", constants.ErrEnginePromptCacheConfig)
	}
	if cfg.RAMMaxBytes < 0 {
		return nil, fmt.Errorf("engine: prompt cache ram_max_bytes must be non-negative: %w", constants.ErrEnginePromptCacheConfig)
	}
	if cfg.MinTokens <= 0 {
		return nil, fmt.Errorf("engine: prompt cache min_tokens must be positive: %w", constants.ErrEnginePromptCacheConfig)
	}

	if fi, err := os.Lstat(cfg.Dir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return nil, fmt.Errorf("engine: prompt cache dir must be a real directory: %w", constants.ErrEnginePromptCacheConfig)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(cfg.Dir, constants.PermDirPrivate); mkErr != nil {
			return nil, fmt.Errorf("engine: prompt cache mkdir: %w", mkErr)
		}
		fi2, statErr := os.Lstat(cfg.Dir)
		if statErr != nil || fi2.Mode()&os.ModeSymlink != 0 || !fi2.IsDir() {
			return nil, fmt.Errorf("engine: prompt cache dir invalid after create: %w", constants.ErrEnginePromptCacheConfig)
		}
	} else {
		return nil, fmt.Errorf("engine: prompt cache stat: %w", err)
	}

	c := &PromptCache{
		dir:       cfg.Dir,
		signer:    cfg.Signer,
		pub:       cfg.Signer.PublicKeyBytes(),
		maxBytes:  cfg.MaxBytes,
		ramMax:    cfg.RAMMaxBytes,
		minTokens: cfg.MinTokens,
		logger:    cfg.Logger,
		entries:   make(map[string]*cacheEntry),
		inFlight:  make(map[string]struct{}),
	}

	dirEntries, err := os.ReadDir(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("engine: prompt cache readdir: %w", err)
	}
	for _, de := range dirEntries {
		name := de.Name()
		path := filepath.Join(cfg.Dir, name)
		if strings.HasSuffix(name, cacheTmpSuffix) {
			if de.Type().IsRegular() {
				_ = os.Remove(path)
			}
			continue
		}
		if !strings.HasSuffix(name, cacheExt) {
			continue
		}
		if !de.Type().IsRegular() {
			if !de.IsDir() {
				c.reject(path, "", fmt.Errorf("%w: non-regular entry", constants.ErrEnginePromptCacheInvalid))
			}
			continue
		}
		h, hlen, rerr := readCacheHeader(path)
		info, serr := de.Info()
		if rerr != nil || serr != nil {
			c.reject(path, "", fmt.Errorf("unreadable header: %w", errors.Join(rerr, serr)))
			continue
		}
		if name != h.ID+cacheExt {
			c.reject(path, "", fmt.Errorf("%w: file name does not match entry ID", constants.ErrEnginePromptCacheInvalid))
			continue
		}
		if verr := c.verifyHeader(h, hlen, info.Size()); verr != nil {
			c.reject(path, "", verr)
			continue
		}
		c.entries[h.ID] = &cacheEntry{
			header: h,
			path:   path,
			size:   info.Size(),
			used:   info.ModTime(),
			onDisk: true,
		}
		c.total += info.Size()
	}

	// Remove any children whose parent is missing or inconsistent (fixed-point
	// loop handles arbitrary tree depth).
	c.mu.Lock()
	for {
		pruned := false
		for id, e := range c.entries {
			if e.header.Parent == "" {
				continue
			}
			p := c.entries[e.header.Parent]
			if p == nil || len(p.header.Tokens) != e.header.Start || commonPrefix(p.header.Tokens, e.header.Tokens) != e.header.Start {
				c.logger.Warn("engine: prompt cache entry removed (parent missing or mismatched)",
					slog.String("file", filepath.Base(e.path)))
				c.dropLocked(id)
				pruned = true
			}
		}
		if !pruned {
			break
		}
	}
	c.evictDiskLocked()
	c.mu.Unlock()
	return c, nil
}

// Scope returns the cache view for one model digest, KV configuration, and
// active policy digest (recorded on the tools segment of stored entries).
func (c *PromptCache) Scope(modelSHA256, kvConfig, policySHA256 string) PrefixCache {
	return &scopedCache{c: c, model: modelSHA256, kv: kvConfig, policy: policySHA256}
}

// Wait blocks until all pending asynchronous writes and background warmups
// finish (INV-CODE-07).
func (c *PromptCache) Wait() { c.writes.Wait() }

// Stats reports entries, disk and RAM byte totals, tree root count, and hits
// per tier.
func (c *PromptCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := CacheStats{
		Entries:  len(c.entries),
		Bytes:    c.total,
		RAMBytes: c.ramBytes,
		Hits:     c.hits,
	}
	parents := make(map[string]struct{})
	for _, e := range c.entries {
		if e.state != nil {
			st.RAMItems++
		}
		if e.header.Parent != "" {
			parents[e.header.Parent] = struct{}{}
		}
	}
	st.Roots = len(parents)
	return st
}

type scopedCache struct {
	c                 *PromptCache
	model, kv, policy string
}

func (s *scopedCache) MinTokens() int { return s.c.minTokens }

func (s *scopedCache) Lookup(tokens []int32, constraint CacheConstraint) (int, *CacheEntry, string, bool) {
	return s.c.lookup(s.model, s.kv, tokens, constraint)
}

func (s *scopedCache) Get(id string) (*CacheEntry, bool) {
	return s.c.get(s.model, s.kv, id)
}

func (s *scopedCache) Find(tokens []int32) (string, bool) {
	return s.c.find(s.model, s.kv, tokens)
}

func (s *scopedCache) Warm(tokens []int32) {
	if len(tokens) == 0 || s.c.ramMax <= 0 {
		return
	}
	toks := append([]int32(nil), tokens...)
	s.c.writes.Add(1)
	go func() {
		defer s.c.writes.Done()
		_, e, _, ok := s.c.lookup(s.model, s.kv, toks, CacheConstraint{})
		if !ok {
			return
		}
		for depth := 0; depth < 8 && e != nil && e.Parent != ""; depth++ {
			e, _ = s.c.get(s.model, s.kv, e.Parent)
		}
	}()
}

func (s *scopedCache) Store(e *CacheEntry) string {
	if e == nil {
		return ""
	}
	segs := make([]Segment, len(e.Segments))
	copy(segs, e.Segments)
	for i := range segs {
		if segs[i].Kind == "tools" {
			segs[i].PolicySHA256 = s.policy
		}
	}
	return s.c.store(s.model, s.kv, e.Tokens, e.MinPos, e.Start, e.Parent, segs, e.State)
}

// prefixSHA256 hashes tokens as little-endian int32 values.
func prefixSHA256(tokens []int32) string {
	h := sha256.New()
	var b [4]byte
	for _, t := range tokens {
		binary.LittleEndian.PutUint32(b[:], uint32(t))
		h.Write(b[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func commonPrefix(a, b []int32) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// entryID names an entry by every input its KV state depends on.
func entryID(model, kv string, start int, parent, prefix string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{model, kv, strconv.Itoa(start), parent, prefix}, "\n")))
	return hex.EncodeToString(sum[:16])
}

// canReusePrefix checks whether a saved sequence of total tokens whose
// serialized KV memory begins at minPos can safely seed a prompt of length
// promptLen sharing match leading tokens under constraint.
//
// In llama.cpp, llama_kv_cache::state_write drops SWA-masked cells on
// interleaved sliding-window models such as Gemma 4 (n_swa = 512 on E2B/E4B,
// 1024 on 26B/31B) even when swa_full is enabled, so a serialized snapshot
// only carries contiguous SWA positions from minPos through total-1. Prefill
// always re-decodes at least the last prompt token (posEval = match, or
// match-1 on exact length match), and token posEval attends to SWA positions
// [max(0, posEval-n_swa+1), posEval-1]. Restoring a snapshot whose minPos
// exceeds that lower bound would silently leave missing SWA cells and corrupt
// attention.
func canReusePrefix(match, total, minPos, promptLen int, c CacheConstraint) bool {
	if match <= 0 || total <= 0 || promptLen <= 0 || match > total || match > promptLen {
		return false
	}
	if minPos < 0 || minPos >= total {
		return false
	}
	if c.MaxTokens > 0 && total >= c.MaxTokens {
		return false
	}
	if match <= c.MinMatch {
		return false
	}
	posEval := match
	if posEval == promptLen {
		posEval--
	}
	if posEval <= 0 {
		return false
	}
	if c.ExactOnly {
		return posEval == total
	}
	if c.SWAWindow > 0 {
		needMin := max(0, posEval-c.SWAWindow+1)
		return minPos <= needMin
	}
	return minPos == 0
}

func publicEntry(h cacheHeader, state []byte) *CacheEntry {
	segs := make([]Segment, len(h.Segments))
	copy(segs, h.Segments)
	return &CacheEntry{
		ID:       h.ID,
		Tokens:   append([]int32(nil), h.Tokens...),
		MinPos:   h.MinPos,
		Start:    h.Start,
		Parent:   h.Parent,
		State:    state,
		Segments: segs,
	}
}

// find returns an entry ID covering exactly tokens for (model, kv).
func (c *PromptCache) find(model, kv string, tokens []int32) (string, bool) {
	if len(tokens) == 0 {
		return "", false
	}
	prefix := prefixSHA256(tokens)
	c.mu.Lock()
	defer c.mu.Unlock()
	if id := entryID(model, kv, 0, "", prefix); c.entries[id] != nil {
		return id, true
	}
	for id, e := range c.entries {
		if e.header.ModelSHA256 == model && e.header.KVConfig == kv &&
			e.header.NTokens == len(tokens) && e.header.PrefixSHA256 == prefix &&
			slices.Equal(e.header.Tokens, tokens) {
			return id, true
		}
	}
	return "", false
}

// lookup finds the entry sharing the longest reusable token prefix with tokens
// under constraint and returns that prefix length, the verified entry, and the
// tier ("ram" or "disk") that served it.
func (c *PromptCache) lookup(model, kv string, tokens []int32, constraint CacheConstraint) (int, *CacheEntry, string, bool) {
	if len(tokens) == 0 {
		return 0, nil, "", false
	}
	type cand struct {
		id     string
		path   string
		header cacheHeader
		match  int
		ram    bool
	}
	rootFloor := min(c.minTokens, rootLookupFloor)

	c.mu.Lock()
	var cands []cand
	for _, e := range c.entries {
		if e.header.ModelSHA256 != model || e.header.KVConfig != kv {
			continue
		}
		m := commonPrefix(e.header.Tokens, tokens)
		if m <= e.header.Start {
			// A child entry is only worth loading when the match extends past
			// its parent's end; otherwise the parent itself covers the prefix.
			continue
		}
		isCompleteRoot := e.header.Start == 0 && m == e.header.NTokens && m >= rootFloor
		if m < c.minTokens && !isCompleteRoot {
			continue
		}
		if !canReusePrefix(m, e.header.NTokens, e.header.MinPos, len(tokens), constraint) {
			continue
		}
		cands = append(cands, cand{
			id:     e.header.ID,
			path:   e.path,
			header: e.header,
			match:  m,
			ram:    e.state != nil,
		})
	}
	c.mu.Unlock()

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].match != cands[j].match {
			return cands[i].match > cands[j].match
		}
		if cands[i].ram != cands[j].ram {
			return cands[i].ram
		}
		return cands[i].header.NTokens < cands[j].header.NTokens // less to load and trim
	})

	for _, cd := range cands {
		state, tier, err := c.materialize(cd.id, cd.path, cd.header)
		if err != nil {
			c.reject(cd.path, cd.id, err)
			continue
		}
		c.mu.Lock()
		switch tier {
		case "ram":
			c.hits.RAM++
		case "disk":
			c.hits.Disk++
		}
		c.mu.Unlock()
		return cd.match, publicEntry(cd.header, state), tier, true
	}
	return 0, nil, "", false
}

func (c *PromptCache) get(model, kv, id string) (*CacheEntry, bool) {
	c.mu.Lock()
	e, ok := c.entries[id]
	if !ok || e.header.ModelSHA256 != model || e.header.KVConfig != kv {
		c.mu.Unlock()
		return nil, false
	}
	path, header := e.path, e.header
	c.mu.Unlock()

	state, _, err := c.materialize(id, path, header)
	if err != nil {
		c.reject(path, id, err)
		return nil, false
	}
	return publicEntry(header, state), true
}

// materialize returns the verified state for id from RAM or disk, promoting
// verified disk loads into the RAM tier when they fit.
func (c *PromptCache) materialize(id, path string, indexed cacheHeader) ([]byte, string, error) {
	c.mu.Lock()
	if e, ok := c.entries[id]; ok && e.state != nil {
		now := time.Now()
		e.used = now
		e.ramAt = now
		st := e.state
		c.mu.Unlock()
		return st, "ram", nil
	}
	c.mu.Unlock()

	state, err := c.load(path, indexed)
	if err != nil {
		return nil, "", err
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	c.mu.Lock()
	if e, ok := c.entries[id]; ok {
		e.used = now
		if c.ramMax > 0 && int64(len(state)) <= c.ramMax && e.state == nil {
			e.state = state
			e.ramAt = now
			c.ramBytes += int64(len(state))
			c.evictRAMLocked(e)
		}
	}
	c.mu.Unlock()
	return state, "disk", nil
}

// load opens an entry safely (refusing symlinks and TOCTOU swaps) and verifies
// every claim before returning the state: header continuity, Ed25519 signature,
// entry ID, parent span, token prefix digest, exact file length, and state
// SHA-256.
func (c *PromptCache) load(path string, indexed cacheHeader) ([]byte, error) {
	lfi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: entry is not a regular file", constants.ErrEnginePromptCacheInvalid)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
		return nil, fmt.Errorf("%w: entry changed on open", constants.ErrEnginePromptCacheInvalid)
	}

	h, hlen, err := decodeCacheHeader(f)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(h.payload(), indexed.payload()) ||
		h.Signature != indexed.Signature ||
		!slices.Equal(h.Tokens, indexed.Tokens) {
		return nil, fmt.Errorf("%w: header changed since indexing", constants.ErrEnginePromptCacheInvalid)
	}
	if err := c.verifyHeader(h, hlen, ffi.Size()); err != nil {
		return nil, err
	}
	stateOffset := int64(len(cacheMagic)) + 4 + int64(hlen)
	state := make([]byte, h.StateBytes)
	if _, err := io.ReadFull(io.NewSectionReader(f, stateOffset, h.StateBytes), state); err != nil {
		return nil, fmt.Errorf("%w: read state: %w", constants.ErrEnginePromptCacheInvalid, err)
	}
	sum := sha256.Sum256(state)
	if hex.EncodeToString(sum[:]) != h.StateSHA256 {
		return nil, fmt.Errorf("%w: state digest mismatch", constants.ErrEnginePromptCacheInvalid)
	}
	return state, nil
}

// verifyHeader checks an entry's Ed25519 signature, entry ID, parent span,
// token bounds, token-prefix digest, and exact on-disk file size without
// reading the state blob.
func (c *PromptCache) verifyHeader(h cacheHeader, hlen int, fileSize int64) error {
	sig, err := base64.StdEncoding.DecodeString(h.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(c.pub, h.payload(), sig) {
		return fmt.Errorf("%w: signature verification failed", constants.ErrEnginePromptCacheInvalid)
	}
	if h.NTokens <= 0 || h.MinPos < 0 || h.MinPos >= h.NTokens {
		return fmt.Errorf("%w: token bounds out of range", constants.ErrEnginePromptCacheInvalid)
	}
	if len(h.Tokens) != h.NTokens || prefixSHA256(h.Tokens) != h.PrefixSHA256 {
		return fmt.Errorf("%w: token list does not match signed digest", constants.ErrEnginePromptCacheInvalid)
	}
	if h.ID != entryID(h.ModelSHA256, h.KVConfig, h.Start, h.Parent, h.PrefixSHA256) {
		return fmt.Errorf("%w: entry ID does not match contents", constants.ErrEnginePromptCacheInvalid)
	}
	if h.Start < 0 || h.Start >= h.NTokens || (h.Start > 0) != (h.Parent != "") {
		return fmt.Errorf("%w: parent span out of range", constants.ErrEnginePromptCacheInvalid)
	}
	if h.StateBytes <= 0 || h.StateBytes > maxCacheStateBytes {
		return fmt.Errorf("%w: state size out of range", constants.ErrEnginePromptCacheInvalid)
	}
	stateOffset := int64(len(cacheMagic)) + 4 + int64(hlen)
	if fileSize != stateOffset+h.StateBytes {
		return fmt.Errorf("%w: file size does not match signed state length", constants.ErrEnginePromptCacheInvalid)
	}
	return nil
}

func (c *PromptCache) store(model, kv string, tokens []int32, minPos, start int, parent string, segs []Segment, state []byte) string {
	if len(tokens) == 0 || len(state) == 0 || int64(len(state)) > c.maxBytes {
		return ""
	}
	if minPos < 0 || minPos >= len(tokens) {
		return ""
	}
	if start < 0 || start >= len(tokens) || (start > 0) != (parent != "") {
		return ""
	}

	c.mu.Lock()
	if start > 0 {
		// A child must sit on an existing parent covering exactly tokens[:start].
		p, ok := c.entries[parent]
		if !ok || len(p.header.Tokens) != start || commonPrefix(p.header.Tokens, tokens) != start {
			c.mu.Unlock()
			return ""
		}
		if minPos < p.header.MinPos {
			minPos = p.header.MinPos
		}
	}
	c.mu.Unlock()

	sum := sha256.Sum256(state)
	prefix := prefixSHA256(tokens)
	h := cacheHeader{
		Version:      cacheContext,
		ID:           entryID(model, kv, start, parent, prefix),
		ModelSHA256:  model,
		KVConfig:     kv,
		NTokens:      len(tokens),
		MinPos:       minPos,
		PrefixSHA256: prefix,
		Start:        start,
		Parent:       parent,
		Segments:     segs,
		StateSHA256:  hex.EncodeToString(sum[:]),
		StateBytes:   int64(len(state)),
		Created:      time.Now().UTC(),
		Tokens:       append([]int32(nil), tokens...),
	}
	h.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(c.signer.key, h.payload()))
	path := filepath.Join(c.dir, h.ID+cacheExt)

	now := time.Now()
	c.mu.Lock()
	if _, exists := c.entries[h.ID]; exists {
		c.mu.Unlock()
		return h.ID
	}
	if _, pending := c.inFlight[h.ID]; pending {
		c.mu.Unlock()
		return h.ID
	}
	e := &cacheEntry{header: h, path: path, used: now}
	if c.ramMax > 0 && int64(len(state)) <= c.ramMax {
		e.state = state
		e.ramAt = now
		c.ramBytes += int64(len(state))
		c.evictRAMLocked(e)
	}
	c.entries[h.ID] = e
	c.inFlight[h.ID] = struct{}{}
	c.mu.Unlock()

	seq := c.tmpSeq.Add(1)
	c.writes.Add(1)
	go func() {
		defer c.writes.Done()
		written, err := writeCacheFile(path, seq, h, state)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.inFlight, h.ID)
		if err != nil {
			c.logger.Warn("engine: prompt cache write failed",
				slog.String("file", filepath.Base(path)),
				logging.ErrorKind(err))
			if c.entries[h.ID] == e {
				c.dropLocked(h.ID)
			}
			return
		}
		if c.entries[h.ID] != e {
			// Entry was rejected or replaced while writing; remove orphan file.
			_ = os.Remove(path)
			return
		}
		e.onDisk = true
		e.size = written
		c.total += written
		c.evictRAMLocked(nil)
		c.evictDiskLocked()
	}()
	return h.ID
}

// evictRAMLocked drops least recently used states from RAM until ramBytes fits
// within ramMax, never evicting keep and never dropping an entry that has not
// yet finished writing to disk.
func (c *PromptCache) evictRAMLocked(keep *cacheEntry) {
	if c.ramBytes <= c.ramMax {
		return
	}
	var held []*cacheEntry
	for _, e := range c.entries {
		if e.state != nil && e != keep && e.onDisk {
			held = append(held, e)
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i].ramAt.Before(held[j].ramAt) })
	for _, e := range held {
		if c.ramBytes <= c.ramMax {
			break
		}
		c.ramBytes -= int64(len(e.state))
		e.state = nil
	}
}

// evictDiskLocked removes least recently used on-disk entries until total <=
// maxBytes. A parent is evicted only after all of its children have been
// evicted (handles arbitrary tree depth).
func (c *PromptCache) evictDiskLocked() {
	if c.total <= c.maxBytes {
		return
	}
	children := make(map[string]int)
	all := make([]*cacheEntry, 0, len(c.entries))
	for _, e := range c.entries {
		if e.header.Parent != "" {
			children[e.header.Parent]++
		}
		if e.onDisk {
			all = append(all, e)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].used.Before(all[j].used) })
	for c.total > c.maxBytes {
		evictedAny := false
		for _, e := range all {
			if c.total <= c.maxBytes {
				break
			}
			if c.entries[e.header.ID] != e || children[e.header.ID] > 0 {
				continue
			}
			_ = os.Remove(e.path)
			c.total -= e.size
			if e.state != nil {
				c.ramBytes -= int64(len(e.state))
				e.state = nil
			}
			delete(c.entries, e.header.ID)
			if e.header.Parent != "" {
				children[e.header.Parent]--
			}
			evictedAny = true
		}
		if !evictedAny {
			break
		}
	}
}

// reject logs and deletes an entry that failed verification, together with any
// child entries that depended on it.
func (c *PromptCache) reject(path, id string, err error) {
	if path != "" {
		c.logger.Warn("engine: prompt cache entry rejected and removed",
			slog.String("file", filepath.Base(path)),
			logging.ErrorKind(err))
		_ = os.Remove(path)
	}
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(id)
}

func (c *PromptCache) dropLocked(id string) {
	e, ok := c.entries[id]
	if !ok {
		return
	}
	if e.onDisk {
		_ = os.Remove(e.path)
		c.total -= e.size
	}
	if e.state != nil {
		c.ramBytes -= int64(len(e.state))
		e.state = nil
	}
	delete(c.entries, id)
	var childIDs []string
	for cid, ch := range c.entries {
		if ch.header.Parent == id {
			childIDs = append(childIDs, cid)
		}
	}
	for _, cid := range childIDs {
		c.dropLocked(cid)
	}
}

// writeCacheFile writes magic, a 4-byte header length, the header JSON, and
// the state to a unique temporary file, syncs it, and renames it into place.
func writeCacheFile(path string, seq uint64, h cacheHeader, state []byte) (int64, error) {
	hb, err := json.Marshal(h)
	if err != nil {
		return 0, err
	}
	if len(hb) > maxCacheHeaderBytes {
		return 0, fmt.Errorf("%w: header exceeds limit", constants.ErrEnginePromptCacheInvalid)
	}
	tmp := fmt.Sprintf("%s.%d%s", path, seq, cacheTmpSuffix)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, constants.PermFilePrivate)
	if err != nil {
		return 0, err
	}
	var lenb [4]byte
	binary.LittleEndian.PutUint32(lenb[:], uint32(len(hb)))
	headerFrame := make([]byte, 0, len(cacheMagic)+len(lenb)+len(hb))
	headerFrame = append(headerFrame, cacheMagic...)
	headerFrame = append(headerFrame, lenb[:]...)
	headerFrame = append(headerFrame, hb...)

	_, werr := f.Write(headerFrame)
	if werr == nil {
		_, werr = f.Write(state)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return 0, werr
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return int64(len(headerFrame)) + int64(len(state)), nil
}

func readCacheHeader(path string) (cacheHeader, int, error) {
	lfi, err := os.Lstat(path)
	if err != nil {
		return cacheHeader{}, 0, err
	}
	if !lfi.Mode().IsRegular() {
		return cacheHeader{}, 0, fmt.Errorf("%w: not a regular file", constants.ErrEnginePromptCacheInvalid)
	}
	f, err := os.Open(path)
	if err != nil {
		return cacheHeader{}, 0, err
	}
	defer func() { _ = f.Close() }()
	return decodeCacheHeader(f)
}

func decodeCacheHeader(r io.Reader) (cacheHeader, int, error) {
	pre := make([]byte, len(cacheMagic)+4)
	if _, err := io.ReadFull(r, pre); err != nil {
		return cacheHeader{}, 0, fmt.Errorf("%w: %w", constants.ErrEnginePromptCacheInvalid, err)
	}
	if !bytes.Equal(pre[:len(cacheMagic)], []byte(cacheMagic)) {
		return cacheHeader{}, 0, fmt.Errorf("%w: bad magic or older cache format", constants.ErrEnginePromptCacheInvalid)
	}
	n := int(binary.LittleEndian.Uint32(pre[len(cacheMagic):]))
	if n <= 0 || n > maxCacheHeaderBytes {
		return cacheHeader{}, 0, fmt.Errorf("%w: header length out of range", constants.ErrEnginePromptCacheInvalid)
	}
	hb := make([]byte, n)
	if _, err := io.ReadFull(r, hb); err != nil {
		return cacheHeader{}, 0, fmt.Errorf("%w: %w", constants.ErrEnginePromptCacheInvalid, err)
	}
	var h cacheHeader
	if err := json.Unmarshal(hb, &h); err != nil {
		return cacheHeader{}, 0, fmt.Errorf("%w: %w", constants.ErrEnginePromptCacheInvalid, err)
	}
	if h.Version != cacheContext {
		return cacheHeader{}, 0, fmt.Errorf("%w: unsupported version %q", constants.ErrEnginePromptCacheInvalid, h.Version)
	}
	if h.NTokens <= 0 || h.MinPos < 0 || h.MinPos >= h.NTokens {
		return cacheHeader{}, 0, fmt.Errorf("%w: invalid token range", constants.ErrEnginePromptCacheInvalid)
	}
	return h, n, nil
}
