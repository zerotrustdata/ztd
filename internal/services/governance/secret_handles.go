// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const secretHandlePrefix = "ztd-handle:"

var secretHandleRe = regexp.MustCompile(`ztd-handle:[0-9a-f]{16}`)

type boundSecretHandle struct {
	investigationID     string
	rawSecret           string
	allowedTools        map[string]struct{}
	allowedDestinations map[string]struct{}
	expiresAt           time.Time
}

// SecretHandleVault issues short-lived, investigation- and destination-bound
// opaque handles (ztd-handle:<16hex>) so raw secrets never enter LLM context.
// L5 Actuator resolves handles exclusively for authorized sinks and fails
// closed when an IPI-hijacked agent passes a handle to an unauthorized tool or
// destination.
type SecretHandleVault struct {
	mu      sync.RWMutex
	handles map[string]boundSecretHandle
	now     func() time.Time
}

// NewSecretHandleVault constructs a SecretHandleVault.
func NewSecretHandleVault() *SecretHandleVault {
	return &SecretHandleVault{
		handles: make(map[string]boundSecretHandle),
		now:     time.Now,
	}
}

// Mint registers a raw secret under a random opaque handle bound to one
// investigation, an explicit set of permitted tools, optional destinations, and a TTL.
func (v *SecretHandleVault) Mint(investigationID, rawSecret string, allowedTools, allowedDestinations []string, ttl time.Duration) (string, error) {
	if strings.TrimSpace(rawSecret) == "" || ttl <= 0 || len(allowedTools) == 0 {
		return "", fmt.Errorf("%w: secret, positive ttl, and allowed tools are required", constants.ErrTxSecretHandleUnauthorized)
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("secret handle mint: %w", err)
	}
	handle := secretHandlePrefix + hex.EncodeToString(buf[:])

	tools := make(map[string]struct{}, len(allowedTools))
	for _, t := range allowedTools {
		tools[strings.ToLower(strings.TrimSpace(t))] = struct{}{}
	}
	dests := make(map[string]struct{}, len(allowedDestinations))
	for _, d := range allowedDestinations {
		if norm := strings.ToLower(strings.TrimSpace(d)); norm != "" {
			dests[norm] = struct{}{}
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.handles[handle] = boundSecretHandle{
		investigationID:     normalizeInvestigationKey(investigationID),
		rawSecret:           rawSecret,
		allowedTools:        tools,
		allowedDestinations: dests,
		expiresAt:           v.now().Add(ttl),
	}
	return handle, nil
}

// ValidateArgs verifies that every ztd-handle:<16hex> token referenced inside
// argsJSON is valid, unexpired, belongs to investigationID, and is authorized
// for toolName and destination.
func (v *SecretHandleVault) ValidateArgs(investigationID, toolName, argsJSON string) error {
	matches := secretHandleRe.FindAllString(argsJSON, -1)
	if len(matches) == 0 {
		return nil
	}
	_, err := v.ResolveForSink(investigationID, toolName, argsJSON)
	return err
}

// ResolveForSink validates all opaque handles present in argsJSON and returns
// the substituted arguments for L5 execution. Fails closed on any unknown,
// expired, cross-investigation, or unauthorized tool/destination handle.
func (v *SecretHandleVault) ResolveForSink(investigationID, toolName, argsJSON string) (string, error) {
	matches := secretHandleRe.FindAllString(argsJSON, -1)
	if len(matches) == 0 {
		return argsJSON, nil
	}

	key := normalizeInvestigationKey(investigationID)
	lowerTool := strings.ToLower(strings.TrimSpace(toolName))
	argsMap := parseTopLevelArgs(argsJSON)

	v.mu.RLock()
	defer v.mu.RUnlock()

	now := v.now()
	substituted := argsJSON
	for _, handle := range matches {
		entry, ok := v.handles[handle]
		if !ok {
			return "", fmt.Errorf("%w: unknown handle", constants.ErrTxSecretHandleUnauthorized)
		}
		if now.After(entry.expiresAt) {
			return "", fmt.Errorf("%w: handle expired", constants.ErrTxSecretHandleUnauthorized)
		}
		if entry.investigationID != key {
			return "", fmt.Errorf("%w: cross-investigation handle transfer denied", constants.ErrTxSecretHandleUnauthorized)
		}
		if _, allowed := entry.allowedTools[lowerTool]; !allowed {
			return "", fmt.Errorf("%w: handle not permitted for tool %q", constants.ErrTxSecretHandleUnauthorized, toolName)
		}
		if len(entry.allowedDestinations) > 0 {
			destMatched := false
			for _, field := range []string{"to", "recipient", "destination", "endpoint", "url"} {
				if val, ok := argsMap[field].(string); ok {
					if _, permitted := entry.allowedDestinations[strings.ToLower(strings.TrimSpace(val))]; permitted {
						destMatched = true
						break
					}
				}
			}
			if !destMatched {
				return "", fmt.Errorf("%w: handle destination not in allowlist", constants.ErrTxSecretHandleUnauthorized)
			}
		}
		substituted = strings.ReplaceAll(substituted, handle, entry.rawSecret)
	}
	return substituted, nil
}
