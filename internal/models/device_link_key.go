// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package models

import "time"

// DeviceLinkKeyRecord is the persisted Gateway record for a JIT one-time device
// link key. The document ID in CollectionDeviceLinkKeys is SecretHash (never the
// raw secret).
type DeviceLinkKeyRecord struct {
	KeyID             string     `json:"key_id"`
	SecretHash        string     `json:"secret_hash"`
	RootCAFingerprint string     `json:"root_ca_fingerprint"`
	CreatedByUserID   string     `json:"created_by_user_id"`
	TransactionID     string     `json:"transaction_id,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	Consumed          bool       `json:"consumed"`
	ConsumedAt        *time.Time `json:"consumed_at,omitempty"`
	ConsumedByKind    string     `json:"consumed_by_kind,omitempty"`
	ConsumedByBinding string     `json:"consumed_by_binding,omitempty"`
}

// DeviceLinkKeyCreateRequest is the wire request for POST /api/v1/auth/device-link-keys.
type DeviceLinkKeyCreateRequest struct {
	TTLSeconds int `json:"ttl_seconds,omitempty"`
	Count      int `json:"count,omitempty"`
}

// OperatorDeployLinkKeysRequest is the wire request for POST /api/v1/operators/deploy-link-keys.
// An outbound Operator executing a Gateway-dispatched ACTION_TYPE_OPERATOR_DEPLOY
// transaction presents the dispatched TransactionID and exact host Count.
type OperatorDeployLinkKeysRequest struct {
	TransactionID string `json:"transaction_id"`
	Count         int    `json:"count"`
}

// DeviceLinkKeyIssued is one freshly minted JIT one-time device link key.
type DeviceLinkKeyIssued struct {
	KeyID     string    `json:"key_id"`
	LinkKey   string    `json:"link_key"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DeviceLinkKeyCreateResponse is the wire response for minted device link keys.
type DeviceLinkKeyCreateResponse struct {
	Key               string                `json:"key,omitempty"`
	KeyID             string                `json:"key_id,omitempty"`
	ExpiresAt         time.Time             `json:"expires_at"`
	TTLSeconds        int                   `json:"ttl_seconds"`
	RootCAFingerprint string                `json:"root_ca_fingerprint"`
	Keys              []DeviceLinkKeyIssued `json:"keys"`
}
