// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows
// +build !linux,!darwin,!windows

package platform

import (
	"context"
	"crypto/x509"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func (i *SystemTrustInstaller) isTrustedPlatform(ctx context.Context, root *x509.Certificate, fingerprint string) (bool, error) {
	return false, constants.ErrSystemTrustUnsupported
}

func (i *SystemTrustInstaller) installPlatform(ctx context.Context, root *x509.Certificate, fingerprint string) error {
	return constants.ErrSystemTrustUnsupported
}

func (i *SystemTrustInstaller) listStaleAnchorsPlatform(ctx context.Context, currentFingerprint string) ([]StaleAnchor, error) {
	return nil, constants.ErrSystemTrustUnsupported
}

func (i *SystemTrustInstaller) removeStaleAnchorsPlatform(ctx context.Context, anchors []StaleAnchor) error {
	return constants.ErrSystemTrustUnsupported
}
