// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package certs

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	// OperatorInviteTokenPrefix identifies a v1 compact operator invite token.
	OperatorInviteTokenPrefix = "ztd_inv1_"

	operatorInviteTokenVersion = 1
	maxInviteTokenBytes        = 4096
)

// OperatorInvite bundles the non-privileged Gateway routing metadata with a
// JIT one-time Device Link Key so an Operator can join with a single command
// (`ztd operator join <token>`). The embedded Device Link Key still provides
// the Root CA SHA-256 TLS pin and one-time authorization secret; all scope and
// capability constraints remain enforced server-side by the Gateway.
type OperatorInvite struct {
	Version      int                            `json:"v"`
	Endpoint     string                         `json:"endpoint"`
	Port         int                            `json:"port,omitempty"`
	LinkKey      string                         `json:"link_key"`
	Capabilities constants.OperatorCapabilities `json:"capabilities,omitempty"`
}

// FormatOperatorInvite validates and encodes an OperatorInvite into the
// compact URL-safe `ztd_inv1_<base64url>` representation.
func FormatOperatorInvite(inv OperatorInvite) (string, error) {
	inv.Version = operatorInviteTokenVersion
	inv.Endpoint = strings.TrimSpace(inv.Endpoint)
	inv.LinkKey = strings.TrimSpace(inv.LinkKey)
	if inv.Endpoint == "" || strings.ContainsAny(inv.Endpoint, " \t\r\n/\\") {
		return "", fmt.Errorf("%w: invalid endpoint", constants.ErrInviteTokenInvalid)
	}
	if inv.Port < 0 || inv.Port > 65535 {
		return "", fmt.Errorf("%w: invalid port", constants.ErrInviteTokenInvalid)
	}
	if _, err := ParseDeviceLinkKey(inv.LinkKey); err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrInviteTokenInvalid, err)
	}
	if len(inv.Capabilities) > 0 {
		normalized, err := normalizeInviteCapabilities(inv.Capabilities)
		if err != nil {
			return "", fmt.Errorf("%w: %w", constants.ErrInviteTokenInvalid, err)
		}
		inv.Capabilities = normalized
	}
	raw, err := json.Marshal(inv)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrInviteTokenInvalid, err)
	}
	return OperatorInviteTokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParseOperatorInvite decodes and validates a `ztd_inv1_...` invite token.
func ParseOperatorInvite(raw string) (OperatorInvite, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxInviteTokenBytes || !strings.HasPrefix(trimmed, OperatorInviteTokenPrefix) {
		return OperatorInvite{}, constants.ErrInviteTokenInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(trimmed, OperatorInviteTokenPrefix))
	if err != nil {
		return OperatorInvite{}, fmt.Errorf("%w: decode: %w", constants.ErrInviteTokenInvalid, err)
	}
	var inv OperatorInvite
	if err := json.Unmarshal(payload, &inv); err != nil {
		return OperatorInvite{}, fmt.Errorf("%w: parse: %w", constants.ErrInviteTokenInvalid, err)
	}
	if inv.Version != operatorInviteTokenVersion {
		return OperatorInvite{}, fmt.Errorf("%w: unsupported version %d", constants.ErrInviteTokenInvalid, inv.Version)
	}
	inv.Endpoint = strings.TrimSpace(inv.Endpoint)
	inv.LinkKey = strings.TrimSpace(inv.LinkKey)
	if inv.Endpoint == "" || strings.ContainsAny(inv.Endpoint, " \t\r\n/\\") {
		return OperatorInvite{}, fmt.Errorf("%w: invalid endpoint", constants.ErrInviteTokenInvalid)
	}
	if inv.Port < 0 || inv.Port > 65535 {
		return OperatorInvite{}, fmt.Errorf("%w: invalid port", constants.ErrInviteTokenInvalid)
	}
	if _, err := ParseDeviceLinkKey(inv.LinkKey); err != nil {
		return OperatorInvite{}, fmt.Errorf("%w: %w", constants.ErrInviteTokenInvalid, err)
	}
	if len(inv.Capabilities) > 0 {
		normalized, err := normalizeInviteCapabilities(inv.Capabilities)
		if err != nil {
			return OperatorInvite{}, fmt.Errorf("%w: %w", constants.ErrInviteTokenInvalid, err)
		}
		inv.Capabilities = normalized
	}
	return inv, nil
}

func normalizeInviteCapabilities(caps constants.OperatorCapabilities) (constants.OperatorCapabilities, error) {
	var out constants.OperatorCapabilities
	if err := out.Set(caps.String()); err != nil {
		return nil, err
	}
	return out, nil
}
