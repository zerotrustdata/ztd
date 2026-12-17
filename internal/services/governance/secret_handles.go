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
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	secretHandlePrefix = "ztd-handle:"
	maxSecretHandles   = 4096
)

var (
	secretHandleRe    = regexp.MustCompile(`ztd-handle:[0-9a-f]{32}`)
	destinationFields = map[string]struct{}{
		"to":          {},
		"cc":          {},
		"bcc":         {},
		"recipient":   {},
		"recipients":  {},
		"destination": {},
		"endpoint":    {},
		"url":         {},
		"uri":         {},
		"host":        {},
		"webhook_url": {},
	}
)

type boundSecretHandle struct {
	investigationID     string
	rawSecret           string
	allowedTools        map[string]struct{}
	allowedDestinations map[string]struct{}
	expiresAt           time.Time
}

// SecretHandleVault issues short-lived, investigation- and destination-bound
// opaque handles (ztd-handle:<32hex>) so raw secrets never enter LLM context.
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

// Mint registers a raw secret under a 128-bit random opaque handle bound to one
// investigation, an explicit set of permitted tools, optional destinations, and a TTL.
func (v *SecretHandleVault) Mint(investigationID, rawSecret string, allowedTools, allowedDestinations []string, ttl time.Duration) (string, error) {
	invID := strings.TrimSpace(investigationID)
	if invID == "" {
		return "", fmt.Errorf("%w: investigation_id is required", constants.ErrTxSecretHandleUnauthorized)
	}
	if strings.TrimSpace(rawSecret) == "" || ttl <= 0 || len(allowedTools) == 0 {
		return "", fmt.Errorf("%w: secret, positive ttl, and allowed tools are required", constants.ErrTxSecretHandleUnauthorized)
	}

	tools := make(map[string]struct{}, len(allowedTools))
	for _, t := range allowedTools {
		norm := strings.ToLower(strings.TrimSpace(t))
		if norm == "" {
			return "", fmt.Errorf("%w: allowed tool name cannot be blank", constants.ErrTxSecretHandleUnauthorized)
		}
		tools[norm] = struct{}{}
	}
	dests := make(map[string]struct{}, len(allowedDestinations))
	for _, d := range allowedDestinations {
		if norm := strings.ToLower(strings.TrimSpace(d)); norm != "" {
			dests[norm] = struct{}{}
		}
	}

	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("secret handle mint: %w", err)
	}
	handle := secretHandlePrefix + hex.EncodeToString(buf[:])

	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for k, existing := range v.handles {
		if now.After(existing.expiresAt) {
			delete(v.handles, k)
		}
	}
	if len(v.handles) >= maxSecretHandles {
		return "", fmt.Errorf("%w: handle vault capacity exceeded", constants.ErrTxSecretHandleUnauthorized)
	}
	v.handles[handle] = boundSecretHandle{
		investigationID:     invID,
		rawSecret:           rawSecret,
		allowedTools:        tools,
		allowedDestinations: dests,
		expiresAt:           now.Add(ttl),
	}
	return handle, nil
}

// ValidateArgs verifies that every ztd-handle:<32hex> token referenced inside
// argsJSON is valid, unexpired, belongs to investigationID, and is authorized
// for toolName and all destination fields, without materializing plaintext secrets.
func (v *SecretHandleVault) ValidateArgs(investigationID, toolName, argsJSON string) error {
	matches := secretHandleRe.FindAllString(argsJSON, -1)
	if len(matches) == 0 {
		return nil
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	_, err := v.validateHandlesLocked(investigationID, toolName, argsJSON, matches)
	return err
}

// ResolveForSink validates all opaque handles present in argsJSON and returns
// the safely JSON-encoded substituted arguments for L5 execution. Fails closed
// on any unknown, expired, cross-investigation, or unauthorized tool/destination handle.
func (v *SecretHandleVault) ResolveForSink(investigationID, toolName, argsJSON string) (string, error) {
	matches := secretHandleRe.FindAllString(argsJSON, -1)
	if len(matches) == 0 {
		return argsJSON, nil
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	resolvedMap, err := v.validateHandlesLocked(investigationID, toolName, argsJSON, matches)
	if err != nil {
		return "", err
	}

	// Parse JSON AST so raw secrets with quotes, backslashes, or control characters
	// are properly JSON-escaped on re-marshal and cannot inject JSON keys (INV-CODE-04).
	var root any
	if err := json.Unmarshal([]byte(argsJSON), &root); err != nil {
		return "", fmt.Errorf("%w: invalid JSON arguments", constants.ErrTxSecretHandleUnauthorized)
	}
	substituted := substituteJSONHandles(root, resolvedMap, 0)
	out, err := json.Marshal(substituted)
	if err != nil {
		return "", fmt.Errorf("%w: marshal substituted arguments: %w", constants.ErrTxSecretHandleUnauthorized, err)
	}
	return string(out), nil
}

func (v *SecretHandleVault) validateHandlesLocked(investigationID, toolName, argsJSON string, matches []string) (map[string]string, error) {
	invID := strings.TrimSpace(investigationID)
	if invID == "" {
		return nil, fmt.Errorf("%w: investigation_id is required", constants.ErrTxSecretHandleUnauthorized)
	}
	lowerTool := strings.ToLower(strings.TrimSpace(toolName))
	var root any
	if err := json.Unmarshal([]byte(argsJSON), &root); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON arguments", constants.ErrTxSecretHandleUnauthorized)
	}
	destinations := extractDestinationValues(root, 0)

	now := v.now()
	resolved := make(map[string]string, len(matches))
	for _, handle := range matches {
		if _, seen := resolved[handle]; seen {
			continue
		}
		entry, ok := v.handles[handle]
		if !ok {
			return nil, fmt.Errorf("%w: unknown handle", constants.ErrTxSecretHandleUnauthorized)
		}
		if now.After(entry.expiresAt) {
			return nil, fmt.Errorf("%w: handle expired", constants.ErrTxSecretHandleUnauthorized)
		}
		if entry.investigationID != invID {
			return nil, fmt.Errorf("%w: cross-investigation handle transfer denied", constants.ErrTxSecretHandleUnauthorized)
		}
		if _, allowed := entry.allowedTools[lowerTool]; !allowed {
			return nil, fmt.Errorf("%w: handle not permitted for tool %q", constants.ErrTxSecretHandleUnauthorized, toolName)
		}
		if len(entry.allowedDestinations) > 0 {
			if len(destinations) == 0 {
				return nil, fmt.Errorf("%w: handle destination missing", constants.ErrTxSecretHandleUnauthorized)
			}
			for _, dest := range destinations {
				if _, permitted := entry.allowedDestinations[strings.ToLower(strings.TrimSpace(dest))]; !permitted {
					return nil, fmt.Errorf("%w: handle destination not in allowlist", constants.ErrTxSecretHandleUnauthorized)
				}
			}
		}
		resolved[handle] = entry.rawSecret
	}
	return resolved, nil
}

const maxJSONWalkDepth = 16

func extractDestinationValues(v any, depth int) []string {
	if depth > maxJSONWalkDepth {
		return nil
	}
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if _, isDest := destinationFields[strings.ToLower(strings.TrimSpace(k))]; isDest {
				out = append(out, collectStringLeaves(val, depth+1)...)
			} else {
				out = append(out, extractDestinationValues(val, depth+1)...)
			}
		}
	case []any:
		for _, elem := range x {
			out = append(out, extractDestinationValues(elem, depth+1)...)
		}
	}
	return out
}

func collectStringLeaves(v any, depth int) []string {
	if depth > maxJSONWalkDepth {
		return nil
	}
	switch x := v.(type) {
	case string:
		if trimmed := strings.TrimSpace(x); trimmed != "" {
			return []string{trimmed}
		}
	case []any:
		var out []string
		for _, elem := range x {
			out = append(out, collectStringLeaves(elem, depth+1)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, elem := range x {
			out = append(out, collectStringLeaves(elem, depth+1)...)
		}
		return out
	}
	return nil
}

func substituteJSONHandles(v any, replacements map[string]string, depth int) any {
	if depth > maxJSONWalkDepth {
		return v
	}
	switch x := v.(type) {
	case string:
		s := x
		for handle, secret := range replacements {
			s = strings.ReplaceAll(s, handle, secret)
		}
		return s
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = substituteJSONHandles(elem, replacements, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = substituteJSONHandles(val, replacements, depth+1)
		}
		return out
	default:
		return v
	}
}
