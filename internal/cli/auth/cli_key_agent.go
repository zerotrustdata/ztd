// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"crypto"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// cliAgentOp identifies one typed RPC operation supported by the in-memory CLI
// identity session agent.
type cliAgentOp string

const (
	cliAgentOpPing   cliAgentOp = "ping"
	cliAgentOpStore  cliAgentOp = "store"
	cliAgentOpPublic cliAgentOp = "public"
	cliAgentOpSign   cliAgentOp = "sign"
	cliAgentOpDelete cliAgentOp = "delete"
)

// cliAgentRequest is the strictly typed wire request sent to the in-memory CLI
// identity session agent over its owner-only Unix domain socket.
type cliAgentRequest struct {
	Op        cliAgentOp `json:"op"`
	SeedB64   string     `json:"seed_b64,omitempty"`
	ExpiresAt string     `json:"expires_at,omitempty"`
	Message   string     `json:"message_b64,omitempty"`
	HashMu    bool       `json:"hash_mu,omitempty"`
	Context   string     `json:"context_b64,omitempty"`
}

// cliAgentResponse is the strictly typed wire response returned by the
// in-memory CLI identity session agent. The raw private key seed is never
// returned in any response.
type cliAgentResponse struct {
	OK           bool   `json:"ok"`
	HasKey       bool   `json:"has_key,omitempty"`
	NotFound     bool   `json:"not_found,omitempty"`
	PublicKeyB64 string `json:"public_key_b64,omitempty"`
	SignatureB64 string `json:"signature_b64,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Error        string `json:"error,omitempty"`
}

// runtimeIdentityID returns a deterministic 16-hex-character identifier for
// the canonical runtime directory root so per-runtime OS keyring entries and
// in-memory session agent sockets never collide across checkouts.
func runtimeIdentityID(fileSvc fs.RuntimeFileService) string {
	sum := sha256.Sum256([]byte(filepath.Clean(fileSvc.Resolve(""))))
	return hex.EncodeToString(sum[:8])
}

// agentCLISigner implements crypto.Signer by delegating ML-DSA-65 signing to
// the in-memory CLI identity session agent. The raw private key seed never
// leaves the agent process.
type agentCLISigner struct {
	client *cliKeyAgentClient
	pub    *mldsa.PublicKey
}

func (s *agentCLISigner) Public() crypto.PublicKey {
	return s.pub
}

func (s *agentCLISigner) Sign(_ io.Reader, message []byte, opts crypto.SignerOpts) ([]byte, error) {
	req := cliAgentRequest{
		Op:      cliAgentOpSign,
		Message: base64.StdEncoding.EncodeToString(message),
	}
	if opts != nil {
		if opts.HashFunc() == crypto.MLDSAMu {
			req.HashMu = true
		} else if opts.HashFunc() != crypto.Hash(0) {
			return nil, fmt.Errorf("cli key agent: unsupported hash function %v: %w", opts.HashFunc(), constants.ErrValidationFailed)
		}
		if mldsaOpts, ok := opts.(*mldsa.Options); ok && mldsaOpts != nil && mldsaOpts.Context != "" {
			req.Context = base64.StdEncoding.EncodeToString([]byte(mldsaOpts.Context))
		}
	}
	resp, err := s.client.send(req)
	if err != nil {
		return nil, err
	}
	if resp.NotFound {
		return nil, constants.ErrCLIKeyNotFound
	}
	if !resp.OK {
		return nil, fmt.Errorf("cli key agent: sign failed: %s: %w", resp.Error, constants.ErrCLIKeyAgentUnavailable)
	}
	sig, err := base64.StdEncoding.DecodeString(resp.SignatureB64)
	if err != nil {
		return nil, fmt.Errorf("cli key agent: decode signature: %w", err)
	}
	return sig, nil
}

// parseAgentExpiresAt parses an optional RFC3339 expiry timestamp.
func parseAgentExpiresAt(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("cli key agent: parse expires_at: %w", err)
	}
	return t, nil
}
