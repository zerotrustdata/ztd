// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// Client identity secrets never touch disk in the clear and are isolated from
// the Gateway/Operator runtime master key:
//   - The CLI private key is stored in the OS keyring (macOS Keychain or Linux
//     Secret Service) or an in-memory CLI identity session agent (headless
//     Linux), or explicitly opted-in sealed storage under the isolated identity
//     keystore (see cli_key_store.go). Legacy .ztd/cli.key files are refused.
//   - App private keys (.ztd/apps/<name>.key, .ztd/apps/<name>.signing.key) and
//     pending app enrollment state (.ztd/pki/pending-enrollment/app_<name>.json)
//     are sealed under the isolated client-identity keystore (never the Gateway
//     master key), bound to their runtime-relative path. Plaintext files at
//     those paths are refused with constants.ErrIdentityFilePlaintext.

// openIdentityKeystore returns the isolated keystore that seals client identity
// files. Its sealing key is independent of the Gateway/Operator runtime master
// key so client operations never require or expose CA/vault key material.
// Sealing may create the identity key on first use; opening never does, so a
// read with a missing or locked key store fails closed.
func openIdentityKeystore(fileSvc fs.RuntimeFileService, cfg *config.Config, create bool) (*keystore.Keystore, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: config is required to open the identity keystore", constants.ErrInternal)
	}
	kr := cfg.IdentityKeyring
	if kr == nil {
		// Honor test-injected cfg.Keyring when IdentityKeyring is unset so
		// hermetic tests never touch host keyrings; in production both are nil
		// and keystore.NewIdentityWithFS/OpenIdentity select the isolated
		// platform identity keyring.
		kr = cfg.Keyring
	}
	opts := keystore.Options{Keyring: kr}
	// Every CLI request unseals identity material, so keystore progress logging
	// stays below warn/error level instead of printing on each command.
	logger, err := logging.NewLogger(constants.LogLevelError, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("auth: configure logger: %w", err)
	}
	if create {
		return keystore.OpenIdentity(fileSvc, logger, opts)
	}
	return keystore.NewIdentityWithFS(fileSvc, logger, opts)
}

// identityRelPath resolves an absolute runtime path to the slash-separated
// runtime-relative path that binds its sealed contents.
func identityRelPath(fileSvc fs.RuntimeFileService, absPath string) (string, error) {
	rel, err := fileSvc.RelFromAbs(absPath)
	if err != nil {
		return "", fmt.Errorf("auth: resolve identity path: %w", err)
	}
	return filepath.ToSlash(rel), nil
}

// sealIdentityFile seals plaintext under the keystore master key and writes it
// to relPath with private permissions.
func sealIdentityFile(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, relPath string, plaintext []byte) error {
	ks, err := openIdentityKeystore(fileSvc, cfg, true)
	if err != nil {
		return fmt.Errorf("auth: seal %s: %w", relPath, err)
	}
	sealed, err := ks.Encrypt(filepath.ToSlash(relPath), string(plaintext))
	if err != nil {
		return fmt.Errorf("auth: seal %s: %w", relPath, err)
	}
	if err := fileSvc.WriteFile(ctx, relPath, []byte(sealed), constants.PermFilePrivate); err != nil {
		return fmt.Errorf("auth: write sealed %s: %w", relPath, err)
	}
	return nil
}

// unsealIdentityFile reads relPath and unseals it. A missing file keeps its
// not-found error; a plaintext file returns ErrIdentityFilePlaintext; any other
// failure (including a missing or locked master key) wraps ErrIdentityFileUnseal.
func unsealIdentityFile(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, relPath string) ([]byte, error) {
	data, err := fileSvc.ReadFile(ctx, relPath)
	if err != nil {
		return nil, fmt.Errorf("auth: read %s: %w", relPath, err)
	}
	trimmed := bytes.TrimSpace(data)
	if block, _ := pem.Decode(trimmed); block != nil || bytes.HasPrefix(trimmed, []byte("{")) {
		return nil, fmt.Errorf("%w: %s", constants.ErrIdentityFilePlaintext, relPath)
	}
	ks, err := openIdentityKeystore(fileSvc, cfg, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", constants.ErrIdentityFileUnseal, relPath, err)
	}
	plaintext, err := ks.Decrypt(filepath.ToSlash(relPath), string(trimmed))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", constants.ErrIdentityFileUnseal, relPath, err)
	}
	return []byte(plaintext), nil
}

// IdentityFileNeedsReenrollment reports whether an identity-key unseal error
// means the on-disk key file can never be unsealed under the active isolated
// client-identity keystore (for example a legacy plaintext key, a key sealed
// before INV-ENC-STORE-06 isolated client identities from the runtime master
// key while the identity keystore has no key yet or holds a different key, or
// corrupt ciphertext). A locked, unreachable, or corrupt key store
// (SSHAgentUnlockError, ErrKeyStoreLocked, ErrKeyStoreOSKeyringRequired, etc.)
// returns false so callers fail closed instead of replacing a valid identity.
func IdentityFileNeedsReenrollment(err error) bool {
	if errors.Is(err, constants.ErrIdentityFilePlaintext) {
		return true
	}
	if !errors.Is(err, constants.ErrIdentityFileUnseal) {
		return false
	}
	if errors.Is(err, constants.ErrKeyStoreKeyNotFound) {
		return true
	}
	if errors.Is(err, constants.ErrKeyStoreRetrieveFailed) {
		return false
	}
	return errors.Is(err, constants.ErrInvalidCiphertext) ||
		errors.Is(err, constants.ErrKeyStoreDecodeBase64) ||
		errors.Is(err, constants.ErrKeyStoreUnmarshalFailed) ||
		errors.Is(err, constants.ErrKeyStoreUnsupportedVersion)
}

// SealIdentityKey seals keyPEM under the keystore master key and writes it to
// the absolute runtime path keyPath.
func SealIdentityKey(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, keyPath string, keyPEM []byte) error {
	rel, err := identityRelPath(fileSvc, keyPath)
	if err != nil {
		return err
	}
	return sealIdentityFile(ctx, fileSvc, cfg, rel, keyPEM)
}

// UnsealIdentityKey reads the sealed private key at the absolute runtime path
// keyPath and returns its PEM. The caller must not persist it.
func UnsealIdentityKey(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, keyPath string) ([]byte, error) {
	rel, err := identityRelPath(fileSvc, keyPath)
	if err != nil {
		return nil, err
	}
	return unsealIdentityFile(ctx, fileSvc, cfg, rel)
}

// LoadIdentityCertificate builds a tls.Certificate from the certificate PEM at
// certPath and the sealed private key at keyPath.
func LoadIdentityCertificate(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, certPath, keyPath string) (tls.Certificate, error) {
	certRel, err := identityRelPath(fileSvc, certPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM, err := fileSvc.ReadFile(ctx, certRel)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("auth: read %s: %w", certRel, err)
	}
	keyPEM, err := UnsealIdentityKey(ctx, fileSvc, cfg, keyPath)
	if err != nil {
		return tls.Certificate{}, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("auth: invalid certificate and key pair: %w", err)
	}
	return cert, nil
}

// LoadCLICertificate returns the enrolled CLI mTLS client certificate backed
// by its CLI key store signer (OS keyring, in-memory CLI session agent, or
// isolated identity keystore — never .ztd/cli.key). An expired certificate is
// refused with constants.ErrCLICertificateExpired: it cannot authenticate, and
// the Gateway would otherwise reject the handshake with a bare TLS alert.
func LoadCLICertificate(fileSvc fs.RuntimeFileService, cfg *config.Config) (tls.Certificate, error) {
	cert, err := LoadCLICertificatePair(context.Background(), fileSvc, cfg)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("%w: %w", constants.ErrFailedToLoadClientCertificate, err)
	}
	if err := checkCLICertificateUnexpired(cert.Leaf); err != nil {
		return tls.Certificate{}, err
	}
	return cert, nil
}

// checkCLICertificateUnexpired refuses an expired CLI leaf with
// constants.ErrCLICertificateExpired and the recovery command.
func checkCLICertificateUnexpired(leaf *x509.Certificate) error {
	if leaf != nil && !time.Now().Before(leaf.NotAfter) {
		return fmt.Errorf("%w at %s\nRecover the CLI identity with:\n./ztd auth enroll user",
			constants.ErrCLICertificateExpired, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	return nil
}
