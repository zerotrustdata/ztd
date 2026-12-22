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

// The prompt cache keeps KV-cache snapshots of long prompts on local disk so
// an agent loop, a second conversation, or a restarted engine resumes from the
// longest valid saved prefix instead of re-prefilling the prompt. A snapshot is
// model state the next forward pass trusts completely, so a planted or edited
// file is prompt injection below the text layer. Every entry is therefore bound
// to the model digest, the policy digest, the KV window floor (min_pos), and
// the exact token prefix, and signed with the engine's Ed25519 key. An entry
// that fails any check is deleted and treated as a miss; prefill recomputes it.

const (
	cacheMagic          = "ZTDKV1\n"
	cacheContext        = "ztd-kv-cache-v1"
	cacheExt            = ".kvc"
	cacheTmpSuffix      = ".tmp"
	maxCacheHeaderBytes = 64 << 20 // 64 MiB
	maxCacheStateBytes  = 64 << 30 // 64 GiB
)

// PromptCacheConfig configures OpenPromptCache.
type PromptCacheConfig struct {
	Dir       string
	Signer    *Signer
	MaxBytes  int64
	MinTokens int
	Logger    *slog.Logger
}

// cacheHeader is the signed header of one entry file.
type cacheHeader struct {
	Version      string    `json:"version"`
	ModelSHA256  string    `json:"model_sha256"`
	PolicySHA256 string    `json:"policy_sha256"`
	NTokens      int       `json:"n_tokens"`
	MinPos       int       `json:"min_pos"`
	PrefixSHA256 string    `json:"prefix_sha256"`
	StateSHA256  string    `json:"state_sha256"`
	StateBytes   int64     `json:"state_bytes"`
	Created      time.Time `json:"created"`
	Signature    string    `json:"signature"`
	// Tokens are the sequence the state covers; PrefixSHA256 (signed) is
	// their hash, so a request can reuse any valid common prefix of them.
	Tokens []int32 `json:"tokens"`
}

func (h cacheHeader) payload() []byte {
	return []byte(strings.Join([]string{
		cacheContext,
		h.ModelSHA256,
		h.PolicySHA256,
		strconv.Itoa(h.NTokens),
		strconv.Itoa(h.MinPos),
		h.PrefixSHA256,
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
}

// PromptCache is a signed, size-bounded store of prompt KV states on local disk.
type PromptCache struct {
	dir       string
	signer    *Signer
	pub       ed25519.PublicKey
	maxBytes  int64
	minTokens int
	logger    *slog.Logger

	tmpSeq atomic.Uint64

	mu       sync.Mutex
	entries  map[string]*cacheEntry // by file path
	inFlight map[string]struct{}    // paths currently being written asynchronously
	total    int64
	writes   sync.WaitGroup
}

// OpenPromptCache validates cfg, opens (creating with owner-only permissions) a
// cache directory, refuses symlinks or non-directory targets, indexes and
// signature-checks regular entry headers, and enforces MaxBytes immediately.
// State blobs are hashed and verified on every load (alongside full header
// re-verification) so a slow disk does not delay startup.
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
				c.reject(path, fmt.Errorf("%w: non-regular entry", constants.ErrEnginePromptCacheInvalid))
			}
			continue
		}
		h, hlen, rerr := readCacheHeader(path)
		info, serr := de.Info()
		if rerr != nil || serr != nil {
			c.reject(path, fmt.Errorf("unreadable header: %w", errors.Join(rerr, serr)))
			continue
		}
		if verr := c.verifyHeader(h, hlen, info.Size()); verr != nil {
			c.reject(path, verr)
			continue
		}
		c.entries[path] = &cacheEntry{header: h, path: path, size: info.Size(), used: info.ModTime()}
		c.total += info.Size()
	}

	c.mu.Lock()
	c.evictLocked()
	c.mu.Unlock()
	return c, nil
}

// Scope returns the cache view bound to one model digest and one policy digest.
func (c *PromptCache) Scope(modelSHA256, policySHA256 string) PrefixCache {
	return &scopedCache{c: c, model: modelSHA256, policy: policySHA256}
}

// Wait blocks until all pending asynchronous cache writes finish.
func (c *PromptCache) Wait() { c.writes.Wait() }

// Stats reports the number of indexed entries and their total size in bytes.
func (c *PromptCache) Stats() (entries int, totalBytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.total
}

type scopedCache struct {
	c             *PromptCache
	model, policy string
}

func (s *scopedCache) MinTokens() int { return s.c.minTokens }

func (s *scopedCache) Lookup(tokens []int32, constraint CacheConstraint) (int, int, []byte, bool) {
	return s.c.lookup(s.model, s.policy, tokens, constraint)
}

func (s *scopedCache) Has(tokens []int32) bool {
	return s.c.has(s.model, s.policy, tokens)
}

func (s *scopedCache) Store(tokens []int32, minPos int, state []byte) {
	s.c.store(s.model, s.policy, tokens, minPos, state)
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

// canReusePrefix checks whether a saved sequence of total tokens whose
// serialized KV memory begins at minPos can safely seed a prompt of length
// promptLen sharing match leading tokens under constraint.
//
// In llama.cpp, llama_kv_cache::state_write drops SWA-masked cells on
// interleaved sliding-window models such as Gemma 4 (n_swa = 512 on E2B/E4B,
// 1024 on 26B/31B), so a serialized snapshot only carries SWA positions
// [max(0, total-n_swa), total-1]. Prefill always re-decodes at least the last
// prompt token (posEval = match, or match-1 on exact prompt length match), and
// token posEval attends to SWA positions [max(0, posEval-n_swa+1), posEval-1].
// Restoring a snapshot whose minPos exceeds that lower bound would silently
// leave missing SWA cells and corrupt attention.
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

// lookup finds the entry sharing the longest reusable token prefix with tokens
// under constraint and returns that prefix length, the entry's own length, and
// its verified state.
func (c *PromptCache) lookup(model, policy string, tokens []int32, constraint CacheConstraint) (int, int, []byte, bool) {
	if len(tokens) < c.minTokens {
		return 0, 0, nil, false
	}
	type cand struct {
		path   string
		header cacheHeader
		match  int
	}
	c.mu.Lock()
	var cands []cand
	for _, e := range c.entries {
		if e.header.ModelSHA256 != model || e.header.PolicySHA256 != policy {
			continue
		}
		m := commonPrefix(e.header.Tokens, tokens)
		if m < c.minTokens {
			continue
		}
		if !canReusePrefix(m, e.header.NTokens, e.header.MinPos, len(tokens), constraint) {
			continue
		}
		cands = append(cands, cand{path: e.path, header: e.header, match: m})
	}
	c.mu.Unlock()

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].match != cands[j].match {
			return cands[i].match > cands[j].match
		}
		return cands[i].header.NTokens < cands[j].header.NTokens // less to load and trim
	})

	for _, cd := range cands {
		state, err := c.load(cd.path, cd.header)
		if err != nil {
			c.reject(cd.path, err)
			continue
		}
		now := time.Now()
		c.mu.Lock()
		if e, ok := c.entries[cd.path]; ok {
			e.used = now
		}
		c.mu.Unlock()
		_ = os.Chtimes(cd.path, now, now)
		return cd.match, cd.header.NTokens, state, true
	}
	return 0, 0, nil, false
}

// load opens an entry safely (refusing symlinks and TOCTOU swaps) and verifies
// every claim before returning the state: header continuity, Ed25519 signature,
// token prefix digest, exact file length, and state SHA-256.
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

// verifyHeader checks an entry's Ed25519 signature, token-prefix digest, bounds,
// and exact on-disk file size without reading the state blob.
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
	if h.StateBytes <= 0 || h.StateBytes > maxCacheStateBytes {
		return fmt.Errorf("%w: state size out of range", constants.ErrEnginePromptCacheInvalid)
	}
	stateOffset := int64(len(cacheMagic)) + 4 + int64(hlen)
	if fileSize != stateOffset+h.StateBytes {
		return fmt.Errorf("%w: file size does not match signed state length", constants.ErrEnginePromptCacheInvalid)
	}
	return nil
}

func (c *PromptCache) entryPath(model, policy, prefix string) string {
	idSum := sha256.Sum256([]byte(model + "\n" + policy + "\n" + prefix))
	return filepath.Join(c.dir, hex.EncodeToString(idSum[:16])+cacheExt)
}

func (c *PromptCache) has(model, policy string, tokens []int32) bool {
	path := c.entryPath(model, policy, prefixSHA256(tokens))
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[path]; ok {
		return true
	}
	_, pending := c.inFlight[path]
	return pending
}

func (c *PromptCache) store(model, policy string, tokens []int32, minPos int, state []byte) {
	if len(tokens) < c.minTokens || len(state) == 0 || int64(len(state)) > c.maxBytes {
		return
	}
	if minPos < 0 || minPos >= len(tokens) {
		return
	}
	sum := sha256.Sum256(state)
	h := cacheHeader{
		Version:      cacheContext,
		ModelSHA256:  model,
		PolicySHA256: policy,
		NTokens:      len(tokens),
		MinPos:       minPos,
		PrefixSHA256: prefixSHA256(tokens),
		StateSHA256:  hex.EncodeToString(sum[:]),
		StateBytes:   int64(len(state)),
		Created:      time.Now().UTC(),
		Tokens:       append([]int32(nil), tokens...),
	}
	h.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(c.signer.key, h.payload()))
	path := c.entryPath(model, policy, h.PrefixSHA256)

	c.mu.Lock()
	if _, exists := c.entries[path]; exists {
		c.mu.Unlock()
		return
	}
	if _, pending := c.inFlight[path]; pending {
		c.mu.Unlock()
		return
	}
	c.inFlight[path] = struct{}{}
	c.mu.Unlock()

	seq := c.tmpSeq.Add(1)
	c.writes.Add(1)
	go func() {
		defer c.writes.Done()
		written, err := writeCacheFile(path, seq, h, state)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.inFlight, path)
		if err != nil {
			c.logger.Warn("engine: prompt cache write failed",
				slog.String("file", filepath.Base(path)),
				logging.ErrorKind(err))
			return
		}
		if prev, ok := c.entries[path]; ok {
			c.total -= prev.size
		}
		c.entries[path] = &cacheEntry{header: h, path: path, size: written, used: time.Now()}
		c.total += written
		c.evictLocked()
	}()
}

// evictLocked removes least recently used entries until total <= maxBytes.
func (c *PromptCache) evictLocked() {
	if c.total <= c.maxBytes {
		return
	}
	all := make([]*cacheEntry, 0, len(c.entries))
	for _, e := range c.entries {
		all = append(all, e)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].used.Before(all[j].used) })
	for _, e := range all {
		if c.total <= c.maxBytes {
			break
		}
		_ = os.Remove(e.path)
		c.total -= e.size
		delete(c.entries, e.path)
	}
}

func (c *PromptCache) reject(path string, err error) {
	c.logger.Warn("engine: prompt cache entry rejected and removed",
		slog.String("file", filepath.Base(path)),
		logging.ErrorKind(err))
	_ = os.Remove(path)
	c.mu.Lock()
	if e, ok := c.entries[path]; ok {
		c.total -= e.size
		delete(c.entries, path)
	}
	c.mu.Unlock()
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
		return cacheHeader{}, 0, fmt.Errorf("%w: bad magic", constants.ErrEnginePromptCacheInvalid)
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
