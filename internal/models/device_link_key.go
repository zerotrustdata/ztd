// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const maxExternalBindingIDBytes = 128

var externalBindingIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// DeviceLinkKeyScope pins optional, immutable Gateway-enforced constraints on
// what a JIT one-time Device Link Key is permitted to enroll.
type DeviceLinkKeyScope struct {
	AllowedComponentKind PlatformComponentKind          `json:"allowed_component_kind,omitempty"`
	AllowedCapabilities  constants.OperatorCapabilities `json:"allowed_capabilities,omitempty"`
	ExternalBindingID    string                         `json:"external_binding_id,omitempty"`
	AutoApprove          bool                           `json:"auto_approve,omitempty"`
}

// NormalizeAndValidate checks scope invariants fail-closed against the
// Gateway's immutable governance posture.
//
// Security invariant: AutoApprove is permitted ONLY when:
//  1. Posture does not require L3 human notary (doctrine or consensus),
//  2. AllowedComponentKind is strictly PlatformComponentOperator, and
//  3. AllowedCapabilities is strictly ["inference"] (never data, observer, or unscoped).
func (s DeviceLinkKeyScope) NormalizeAndValidate(posture constants.Posture) (DeviceLinkKeyScope, error) {
	out := DeviceLinkKeyScope{
		AllowedComponentKind: PlatformComponentKind(strings.TrimSpace(string(s.AllowedComponentKind))),
		ExternalBindingID:    strings.TrimSpace(s.ExternalBindingID),
		AutoApprove:          s.AutoApprove,
	}

	if out.ExternalBindingID != "" {
		if len(out.ExternalBindingID) > maxExternalBindingIDBytes || !externalBindingIDPattern.MatchString(out.ExternalBindingID) {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: invalid external_binding_id", constants.ErrDeviceLinkKeyScopeInvalid)
		}
	}

	if len(s.AllowedCapabilities) > 0 {
		var parsed constants.OperatorCapabilities
		if err := parsed.Set(s.AllowedCapabilities.String()); err != nil {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyScopeInvalid, err)
		}
		out.AllowedCapabilities = parsed
		if out.AllowedComponentKind == "" {
			out.AllowedComponentKind = PlatformComponentOperator
		} else if out.AllowedComponentKind != PlatformComponentOperator {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: allowed_capabilities requires operator component kind", constants.ErrDeviceLinkKeyScopeInvalid)
		}
	}

	if out.AllowedComponentKind != "" {
		switch out.AllowedComponentKind {
		case PlatformComponentOperator, PlatformComponentApplication, PlatformComponentDashboard:
		default:
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: unsupported allowed_component_kind %q", constants.ErrDeviceLinkKeyScopeInvalid, out.AllowedComponentKind)
		}
	}

	if out.AutoApprove {
		if posture.RequiresL3() {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: posture %q requires human L3 approval", constants.ErrDeviceLinkKeyAutoApproveForbidden, posture)
		}
		if out.AllowedComponentKind != PlatformComponentOperator {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: component kind must be operator", constants.ErrDeviceLinkKeyAutoApproveForbidden)
		}
		if len(out.AllowedCapabilities) != 1 || out.AllowedCapabilities[0] != constants.OperatorCapabilityInference {
			return DeviceLinkKeyScope{}, fmt.Errorf("%w: allowed_capabilities must be strictly [inference]", constants.ErrDeviceLinkKeyAutoApproveForbidden)
		}
	}

	return out, nil
}

// EnforceOperatorEnrollment verifies that an Operator enrollment declaring
// requestedCapabilities satisfies the link key's immutable scope.
func (s DeviceLinkKeyScope) EnforceOperatorEnrollment(requestedCapabilities constants.OperatorCapabilities) error {
	if s.AllowedComponentKind != "" && s.AllowedComponentKind != PlatformComponentOperator {
		return fmt.Errorf("%w: link key is restricted to %s", constants.ErrDeviceLinkKeyScopeViolation, s.AllowedComponentKind)
	}
	if len(s.AllowedCapabilities) == 0 {
		return nil
	}
	effective := requestedCapabilities.WithDefault()
	if len(effective) == 0 {
		return fmt.Errorf("%w: operator declared no capabilities", constants.ErrDeviceLinkKeyScopeViolation)
	}
	for _, capName := range effective {
		if !slices.Contains(s.AllowedCapabilities, capName) {
			return fmt.Errorf("%w: capability %q is not permitted by link key", constants.ErrDeviceLinkKeyScopeViolation, capName)
		}
	}
	if s.AutoApprove {
		if len(effective) != 1 || effective[0] != constants.OperatorCapabilityInference {
			return fmt.Errorf("%w: auto-approve link key permits only inference capability", constants.ErrDeviceLinkKeyScopeViolation)
		}
	}
	return nil
}

// DeviceLinkKeyRecord is the persisted Gateway record for a JIT one-time device
// link key. The document ID in CollectionDeviceLinkKeys is SecretHash (never the
// raw secret).
type DeviceLinkKeyRecord struct {
	KeyID             string `json:"key_id"`
	SecretHash        string `json:"secret_hash"`
	RootCAFingerprint string `json:"root_ca_fingerprint"`
	CreatedByUserID   string `json:"created_by_user_id"`
	IssuedByAppID     string `json:"issued_by_app_id,omitempty"`
	TransactionID     string `json:"transaction_id,omitempty"`
	DeviceLinkKeyScope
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
	DeviceLinkKeyScope
}

// InferenceInviteCreateRequest is the wire request for POST /api/v1/inference/invites
// called by a platform-enrolled application workload over mTLS. The Gateway
// hard-clamps component_kind=operator and capabilities=["inference"].
type InferenceInviteCreateRequest struct {
	TTLSeconds        int    `json:"ttl_seconds,omitempty"`
	ExternalBindingID string `json:"external_binding_id,omitempty"`
	AutoApprove       bool   `json:"auto_approve,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	Port              int    `json:"port,omitempty"`
}

// InferenceInviteCreateResponse is the wire response for POST /api/v1/inference/invites.
type InferenceInviteCreateResponse struct {
	KeyID             string                         `json:"key_id"`
	LinkKey           string                         `json:"link_key"`
	InviteToken       string                         `json:"invite_token"`
	Endpoint          string                         `json:"endpoint"`
	Port              int                            `json:"port,omitempty"`
	Capabilities      constants.OperatorCapabilities `json:"capabilities"`
	ExternalBindingID string                         `json:"external_binding_id,omitempty"`
	AutoApprove       bool                           `json:"auto_approve"`
	ExpiresAt         time.Time                      `json:"expires_at"`
	TTLSeconds        int                            `json:"ttl_seconds"`
	RootCAFingerprint string                         `json:"root_ca_fingerprint"`
	JoinCommand       string                         `json:"join_command"`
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
