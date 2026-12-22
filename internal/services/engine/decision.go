// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Decision wire constants matching the tool-policy-v1 contract shared with
// external tool-policy verifiers: the signed payload is
// "tool-policy-v1\n<hex sha256 of request body>\n<decision>\n<reason>" and
// each record is appended to a hash-chained JSON Lines ledger. Each request
// carries a cryptographic nonce, request ID, and endpoint so a signed allow
// cannot be replayed onto another call.
const (
	DecisionVersion  = "1"
	SignatureContext = "tool-policy-v1"
	DecisionAllow    = "allow"
	DecisionDeny     = "deny"
)

// DecisionRequest is the canonical record of one tool call evaluated by policy.
type DecisionRequest struct {
	Version       string           `json:"version"`
	Nonce         string           `json:"nonce"`
	Time          time.Time        `json:"time"`
	RequestID     string           `json:"request_id"`
	Endpoint      string           `json:"endpoint"`
	Model         string           `json:"model"`
	ModelDigest   string           `json:"model_digest,omitempty"`
	ToolCall      DecisionToolCall `json:"tool_call"`
	ToolsOffered  []string         `json:"tools_offered,omitempty"`
	PolicyDigest  string           `json:"policy_digest,omitempty"`
	BundleDigest  string           `json:"bundle_digest,omitempty"`
	GrammarSHA256 string           `json:"grammar_sha256,omitempty"`
	Tainted       bool             `json:"tainted,omitempty"`
	Stage         string           `json:"stage,omitempty"` // "emission" or "decode"
	Signals       []string         `json:"signals,omitempty"`
}

// DecisionToolCall is the typed tool call carried in a DecisionRequest.
// RawPrefix carries the raw decoded argument text when a call was aborted
// before valid JSON closed.
type DecisionToolCall struct {
	ID       string               `json:"id,omitempty"`
	Function DecisionToolFunction `json:"function"`
}

// DecisionToolFunction names the tool and its arguments inside DecisionToolCall.
type DecisionToolFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	RawPrefix string          `json:"raw_prefix,omitempty"`
}

// Decision is a signed policy verdict.
type Decision struct {
	Decision  string `json:"decision"`
	Reason    string `json:"reason,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// SigningPayload constructs the domain-separated bytes signed for a decision.
func SigningPayload(requestSHA256 []byte, d Decision) []byte {
	return []byte(strings.Join([]string{
		SignatureContext,
		hex.EncodeToString(requestSHA256),
		d.Decision,
		d.Reason,
	}, "\n"))
}

// Signer signs policy decisions with an Ed25519 private key.
type Signer struct {
	key ed25519.PrivateKey
}

// GenerateSigner creates a new in-memory Ed25519 Signer from crypto/rand.
func GenerateSigner() (*Signer, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, fmt.Errorf("%w: generate seed: %w", constants.ErrEngineSigningKey, err)
	}
	return &Signer{key: ed25519.NewKeyFromSeed(seed)}, nil
}

// CreateSignerFile generates a fresh Ed25519 seed and writes it atomically to
// path with owner-only permissions (constants.PermFilePrivate). It fails if
// path already exists so an existing signing key is never clobbered.
func CreateSignerFile(path string) (*Signer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: empty key path", constants.ErrEngineSigningKey)
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, fmt.Errorf("%w: generate seed: %w", constants.ErrEngineSigningKey, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, constants.PermFilePrivate)
	if err != nil {
		return nil, fmt.Errorf("%w: create %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	enc := base64.StdEncoding.EncodeToString(seed) + "\n"
	if _, err := f.WriteString(enc); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: write %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: sync %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("%w: close %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	return &Signer{key: ed25519.NewKeyFromSeed(seed)}, nil
}

// LoadSigner reads an existing base64 Ed25519 seed from path without mutating
// the filesystem (INV-CODE-12). It refuses symlinks and non-regular files.
func LoadSigner(path string) (*Signer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: empty key path", constants.ErrEngineSigningKey)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: stat %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", constants.ErrEngineSigningKey, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", constants.ErrEngineSigningKey, path, err)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%w: %s is not a valid base64 Ed25519 seed", constants.ErrEngineSigningKey, path)
	}
	return &Signer{key: ed25519.NewKeyFromSeed(seed)}, nil
}

// PublicKey returns the base64-encoded 32-byte Ed25519 public key.
func (s *Signer) PublicKey() string {
	return base64.StdEncoding.EncodeToString(s.PublicKeyBytes())
}

// PublicKeyBytes returns a copy of the 32-byte Ed25519 public key.
func (s *Signer) PublicKeyBytes() ed25519.PublicKey {
	pub := s.key.Public().(ed25519.PublicKey)
	out := make(ed25519.PublicKey, len(pub))
	copy(out, pub)
	return out
}

// Sign signs d for the request whose canonical JSON body hashes to sum.
func (s *Signer) Sign(sum []byte, d Decision) Decision {
	d.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(s.key, SigningPayload(sum, d)))
	return d
}

// ParsePublicKey parses either an OpenSSH "ssh-ed25519 ..." authorized-key
// line or a standard base64-encoded 32-byte Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty public key", constants.ErrEngineSigningKey)
	}
	if strings.HasPrefix(trimmed, "ssh-ed25519 ") {
		pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
		if err != nil {
			return nil, fmt.Errorf("%w: parse openssh key: %w", constants.ErrEngineSigningKey, err)
		}
		ck, ok := pk.(ssh.CryptoPublicKey)
		if !ok {
			return nil, fmt.Errorf("%w: unsupported ssh key type", constants.ErrEngineSigningKey)
		}
		key, ok := ck.CryptoPublicKey().(ed25519.PublicKey)
		if !ok || len(key) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%w: ssh key is not ed25519", constants.ErrEngineSigningKey)
		}
		return key, nil
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: decode base64 public key: %w", constants.ErrEngineSigningKey, err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: public key length %d, want %d", constants.ErrEngineSigningKey, len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// VerifyDecision verifies d's Ed25519 signature against pub for a request body
// whose SHA-256 digest is sum.
func VerifyDecision(pub ed25519.PublicKey, sum []byte, d Decision) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid public key length", constants.ErrEngineSignatureInvalid)
	}
	if len(sum) != sha256.Size {
		return fmt.Errorf("%w: invalid request digest length", constants.ErrEngineSignatureInvalid)
	}
	if d.Decision != DecisionAllow && d.Decision != DecisionDeny {
		return fmt.Errorf("%w: unknown decision %q", constants.ErrEngineSignatureInvalid, d.Decision)
	}
	if d.Signature == "" {
		return fmt.Errorf("%w: missing signature", constants.ErrEngineSignatureInvalid)
	}
	sig, err := base64.StdEncoding.DecodeString(d.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed signature encoding", constants.ErrEngineSignatureInvalid)
	}
	if !ed25519.Verify(pub, SigningPayload(sum, d), sig) {
		return constants.ErrEngineSignatureInvalid
	}
	return nil
}

// genesisHash is the Prev hash of the first record in a ledger.
var genesisHash = strings.Repeat("0", 64)

// Record is one line of the hash-chained JSON Lines decision log.
type Record struct {
	Seq           uint64          `json:"seq"`
	Time          time.Time       `json:"time"`
	Prev          string          `json:"prev"`
	RequestSHA256 string          `json:"request_sha256,omitempty"`
	Request       json.RawMessage `json:"request"`
	Decision      string          `json:"decision"`
	Reason        string          `json:"reason,omitempty"`
	Signature     string          `json:"signature,omitempty"`
	Error         string          `json:"error,omitempty"`
	Hash          string          `json:"hash"`
}

func (r Record) computeHash() (string, error) {
	r.Hash = ""
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Ledger is an append-only, hash-chained JSON Lines decision log. A decision
// that cannot be written and synced is never released.
type Ledger struct {
	mu     sync.Mutex
	f      *os.File
	seq    uint64
	prev   string
	closed bool
}

// OpenLedger verifies an existing log (refusing to start on a broken chain,
// symlink, or non-regular file) and opens it for append with owner-only
// permissions.
func OpenLedger(path string) (*Ledger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("engine: open decision log: %w", constants.ErrMissingRequiredField)
	}
	l := &Ledger{prev: genesisHash}
	if fi, err := os.Lstat(path); err == nil {
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: %s is not a regular file", constants.ErrEngineLedgerBroken, path)
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return nil, fmt.Errorf("engine: open decision log: %w", oerr)
		}
		seq, prev, verr := verifyChain(f, nil)
		_ = f.Close()
		if verr != nil {
			return nil, verr
		}
		l.seq, l.prev = seq, prev
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("engine: stat decision log: %w", err)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, constants.PermFilePrivate)
	if err != nil {
		return nil, fmt.Errorf("engine: open decision log: %w", err)
	}
	l.f = f
	return l, nil
}

// Append writes one compact JSON record and fsyncs it before advancing the
// chain head.
func (l *Ledger) Append(reqBody []byte, d Decision, decErr error) (Record, error) {
	if len(reqBody) == 0 || !json.Valid(reqBody) {
		return Record{}, fmt.Errorf("%w: request body is not valid JSON", constants.ErrEngineLedgerBroken)
	}
	if d.Decision != DecisionAllow && d.Decision != DecisionDeny {
		return Record{}, fmt.Errorf("%w: invalid decision %q", constants.ErrEngineLedgerBroken, d.Decision)
	}
	// Compact reqBody so the bytes hashed for RequestSHA256 match the bytes
	// marshaled into the JSON line by json.Marshal(Record).
	var compact bytes.Buffer
	if err := json.Compact(&compact, reqBody); err != nil {
		return Record{}, fmt.Errorf("%w: compact request: %w", constants.ErrEngineLedgerBroken, err)
	}
	canonReq := compact.Bytes()
	sum := sha256.Sum256(canonReq)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.f == nil {
		return Record{}, fmt.Errorf("engine: write decision log: %w", os.ErrClosed)
	}

	r := Record{
		Seq:           l.seq + 1,
		Time:          time.Now().UTC(),
		Prev:          l.prev,
		RequestSHA256: hex.EncodeToString(sum[:]),
		Request:       json.RawMessage(canonReq),
		Decision:      d.Decision,
		Reason:        d.Reason,
		Signature:     d.Signature,
	}
	if decErr != nil {
		r.Error = decErr.Error()
	}
	h, err := r.computeHash()
	if err != nil {
		return Record{}, fmt.Errorf("engine: hash decision record: %w", err)
	}
	r.Hash = h
	line, err := json.Marshal(r)
	if err != nil {
		return Record{}, fmt.Errorf("engine: encode decision record: %w", err)
	}
	if _, err := l.f.Write(append(line, '\n')); err != nil {
		return Record{}, fmt.Errorf("engine: write decision log: %w", err)
	}
	if err := l.f.Sync(); err != nil {
		return Record{}, fmt.Errorf("engine: sync decision log: %w", err)
	}
	l.seq, l.prev = r.Seq, r.Hash
	return r, nil
}

// Close closes the underlying ledger file. It is safe for concurrent use and
// idempotent.
func (l *Ledger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.f == nil {
		return nil
	}
	l.closed = true
	return l.f.Close()
}

// VerifyLog checks the hash chain of a decision log and, when pub is non-nil,
// every decision signature. It returns the number of verified records.
func VerifyLog(r io.Reader, pub ed25519.PublicKey) (uint64, error) {
	n, _, err := verifyChain(r, pub)
	return n, err
}

func verifyChain(r io.Reader, pub ed25519.PublicKey) (uint64, string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	var seq uint64
	prev := genesisHash
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			return 0, "", fmt.Errorf("%w: record %d: unexpected empty line", constants.ErrEngineLedgerBroken, seq+1)
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return 0, "", fmt.Errorf("%w: record %d: %w", constants.ErrEngineLedgerBroken, seq+1, err)
		}
		if rec.Seq != seq+1 || rec.Prev != prev {
			return 0, "", fmt.Errorf("%w: record %d: sequence or previous hash mismatch", constants.ErrEngineLedgerBroken, seq+1)
		}
		if rec.Decision != DecisionAllow && rec.Decision != DecisionDeny {
			return 0, "", fmt.Errorf("%w: record %d: invalid decision %q", constants.ErrEngineLedgerBroken, rec.Seq, rec.Decision)
		}
		if len(rec.Request) == 0 || !json.Valid(rec.Request) {
			return 0, "", fmt.Errorf("%w: record %d: invalid request JSON", constants.ErrEngineLedgerBroken, rec.Seq)
		}
		h, err := rec.computeHash()
		if err != nil || h != rec.Hash {
			return 0, "", fmt.Errorf("%w: record %d: hash mismatch", constants.ErrEngineLedgerBroken, rec.Seq)
		}
		sum := sha256.Sum256(rec.Request)
		if hex.EncodeToString(sum[:]) != rec.RequestSHA256 {
			return 0, "", fmt.Errorf("%w: record %d: request hash mismatch", constants.ErrEngineLedgerBroken, rec.Seq)
		}
		if pub != nil {
			d := Decision{Decision: rec.Decision, Reason: rec.Reason, Signature: rec.Signature}
			if err := VerifyDecision(pub, sum[:], d); err != nil {
				return 0, "", fmt.Errorf("%w: record %d: %w", constants.ErrEngineLedgerBroken, rec.Seq, err)
			}
		}
		seq, prev = rec.Seq, rec.Hash
	}
	if err := sc.Err(); err != nil {
		return 0, "", fmt.Errorf("%w: %w", constants.ErrEngineLedgerBroken, err)
	}
	return seq, prev, nil
}
