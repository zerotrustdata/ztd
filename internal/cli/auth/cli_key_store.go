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
	"crypto"
	"crypto/mldsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/vault"
)

// CLI private key storage never writes .ztd/cli.key on disk and never shares
// the Gateway/Operator runtime master key:
//   - macOS Keychain / Linux Secret Service: 32-byte ML-DSA-65 seed stored
//     directly in the OS keyring under ztd-cli-identity (zero files on disk).
//   - Headless Linux (default): dedicated in-memory CLI identity session agent
//     (SO_PEERCRED-verified Unix socket; signing happens inside the agent so the
//     raw private key never leaves agent memory; zero files on disk).
//   - Explicit headless fallback (--persist-cli-key) & Windows DPAPI: 32-byte
//     ML-DSA-65 seed sealed at .ztd/secrets/.cli_identity.sealed under the
//     isolated client-identity keystore (never the Gateway master key).
//   - Legacy .ztd/cli.key on disk is refused fail-closed with
//     constants.ErrLegacyCLIKeyFilePresent.

// checkNoLegacyCLIKeyFile fails closed when a retired .ztd/cli.key file still
// exists on disk. There is no migration or silent fallback.
func checkNoLegacyCLIKeyFile(ctx context.Context, fileSvc fs.RuntimeFileService) error {
	exists, err := fileSvc.FileExists(ctx, constants.CliKeyFilename)
	if err != nil {
		return fmt.Errorf("auth: inspect legacy cli.key: %w", err)
	}
	if exists {
		return constants.ErrLegacyCLIKeyFilePresent
	}
	return nil
}

// StoreCLIKey persists or holds key in the active CLI key store backend for
// cfg and removes any stale key from alternate backends. It never writes
// .ztd/cli.key.
func StoreCLIKey(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, key *mldsa.PrivateKey, expiresAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cfg == nil {
		return fmt.Errorf("%w: config is required to store CLI key", constants.ErrInternal)
	}
	if key == nil {
		return fmt.Errorf("%w: CLI private key is required", constants.ErrMissingRequiredField)
	}

	// Remove any retired legacy .ztd/cli.key file on explicit re-enrollment.
	if err := fileSvc.Remove(ctx, constants.CliKeyFilename); err != nil && !isNotFound(err) {
		return fmt.Errorf("auth: remove legacy cli.key: %w", err)
	}

	// Test-injected direct seed keyring.
	if cfg.CLISeedKeyring != nil {
		return replaceSeedInKeyring(cfg.CLISeedKeyring, key)
	}

	// Test-injected isolated identity/master keyring: seal inside .ztd/secrets/.cli_identity.sealed.
	if cfg.IdentityKeyring != nil || cfg.Keyring != nil {
		return sealCLIKeySeed(ctx, fileSvc, cfg, key)
	}

	// Production path 1: native OS keyring (macOS Keychain / Linux Secret Service).
	kr, ok, err := keystore.OpenOSCLISeedKeyring(runtimeIdentityID(fileSvc))
	if err != nil {
		return fmt.Errorf("auth: open OS CLI key store: %w", err)
	}
	if ok {
		if err := replaceSeedInKeyring(kr, key); err != nil {
			return fmt.Errorf("auth: store CLI key in %s: %w", kr.Name(), err)
		}
		if err := removeSealedCLIKeyFile(ctx, fileSvc); err != nil {
			return fmt.Errorf("auth: remove superseded sealed CLI key: %w", err)
		}
		return nil
	}

	// Production path 2: headless Linux default -> dedicated in-memory CLI session agent.
	if !cfg.PersistCLIKey && cliKeyAgentSupported() {
		sockPath, err := CLIAgentSocketPath(fileSvc)
		if err != nil {
			return fmt.Errorf("auth: resolve CLI key agent socket: %w", err)
		}
		if err := storeAgentCLIKey(ctx, sockPath, key, expiresAt); err != nil {
			return fmt.Errorf("auth: store CLI key in session agent: %w", err)
		}
		if err := removeSealedCLIKeyFile(ctx, fileSvc); err != nil {
			return fmt.Errorf("auth: remove superseded sealed CLI key: %w", err)
		}
		return nil
	}

	// Production path 3: explicit --persist-cli-key fallback or Windows DPAPI ->
	// sealed under the isolated client-identity keystore.
	if err := sealCLIKeySeed(ctx, fileSvc, cfg, key); err != nil {
		return err
	}
	if cliKeyAgentSupported() {
		if sockPath, err := CLIAgentSocketPath(fileSvc); err == nil {
			_ = deleteAgentCLIKey(sockPath)
		}
	}
	return nil
}

// LoadCLISigner returns a crypto.Signer backed by the enrolled CLI ML-DSA-65
// private key. When served by the in-memory CLI session agent, signing happens
// inside the agent process and the raw private key never enters this process.
func LoadCLISigner(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config) (crypto.Signer, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: config is required to load CLI key", constants.ErrInternal)
	}
	if err := checkNoLegacyCLIKeyFile(ctx, fileSvc); err != nil {
		return nil, err
	}

	// Test-injected direct seed keyring.
	if cfg.CLISeedKeyring != nil {
		return loadSeedSignerFromKeyring(cfg.CLISeedKeyring)
	}

	// Test-injected isolated identity/master keyring.
	if cfg.IdentityKeyring != nil || cfg.Keyring != nil {
		return unsealCLIKeySeed(ctx, fileSvc, cfg)
	}

	// Production path 1: native OS keyring (macOS Keychain / Linux Secret Service).
	kr, ok, err := keystore.OpenOSCLISeedKeyring(runtimeIdentityID(fileSvc))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, err)
	}
	if ok {
		return loadSeedSignerFromKeyring(kr)
	}

	// Production path 2/3: headless Linux or Windows.
	sealedExists, err := fileSvc.FileExists(ctx, constants.SealedCLIKeyRelPath)
	if err != nil {
		return nil, fmt.Errorf("auth: stat sealed CLI identity: %w", err)
	}
	if sealedExists {
		return unsealCLIKeySeed(ctx, fileSvc, cfg)
	}
	if cliKeyAgentSupported() {
		sockPath, err := CLIAgentSocketPath(fileSvc)
		if err != nil {
			return nil, err
		}
		return loadAgentCLISigner(sockPath)
	}
	return nil, constants.ErrCLIKeyNotFound
}

// HasCLIKey reports whether a CLI private key exists in the active CLI key
// store. A retired .ztd/cli.key file returns ErrLegacyCLIKeyFilePresent.
func HasCLIKey(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config) (bool, error) {
	if cfg == nil {
		return false, fmt.Errorf("%w: config is required to inspect CLI key", constants.ErrInternal)
	}
	if err := checkNoLegacyCLIKeyFile(ctx, fileSvc); err != nil {
		return true, err
	}
	if cfg.CLISeedKeyring != nil {
		return keyringHasSeed(cfg.CLISeedKeyring)
	}
	if cfg.IdentityKeyring != nil || cfg.Keyring != nil {
		return fileSvc.FileExists(ctx, constants.SealedCLIKeyRelPath)
	}
	kr, ok, err := keystore.OpenOSCLISeedKeyring(runtimeIdentityID(fileSvc))
	if err != nil {
		return false, err
	}
	if ok {
		return keyringHasSeed(kr)
	}
	sealedExists, err := fileSvc.FileExists(ctx, constants.SealedCLIKeyRelPath)
	if err != nil {
		return false, err
	}
	if sealedExists {
		return true, nil
	}
	if cliKeyAgentSupported() {
		sockPath, err := CLIAgentSocketPath(fileSvc)
		if err != nil {
			return false, err
		}
		return agentCLIKeyExists(sockPath)
	}
	return false, nil
}

// DeleteCLIKey erases the CLI private key from every CLI key store backend and
// removes any retired .ztd/cli.key file.
func DeleteCLIKey(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config) error {
	if err := fileSvc.Remove(ctx, constants.CliKeyFilename); err != nil && !isNotFound(err) {
		return fmt.Errorf("%w: remove legacy cli.key: %w", constants.ErrFileRemoveFailed, err)
	}
	if err := removeSealedCLIKeyFile(ctx, fileSvc); err != nil {
		return fmt.Errorf("%w: remove sealed CLI identity: %w", constants.ErrFileRemoveFailed, err)
	}
	if cfg == nil {
		return nil
	}
	if cfg.CLISeedKeyring != nil {
		if err := cfg.CLISeedKeyring.DeleteMasterKey(); err != nil && !errors.Is(err, constants.ErrKeyStoreKeyNotFound) {
			return fmt.Errorf("%w: delete CLI key from keyring: %w", constants.ErrFileRemoveFailed, err)
		}
		return nil
	}
	if cfg.IdentityKeyring != nil || cfg.Keyring != nil {
		return nil
	}
	kr, ok, err := keystore.OpenOSCLISeedKeyring(runtimeIdentityID(fileSvc))
	if err == nil && ok {
		if delErr := kr.DeleteMasterKey(); delErr != nil && !errors.Is(delErr, constants.ErrKeyStoreKeyNotFound) {
			return fmt.Errorf("%w: delete CLI key from %s: %w", constants.ErrFileRemoveFailed, kr.Name(), delErr)
		}
	}
	if cliKeyAgentSupported() {
		if sockPath, err := CLIAgentSocketPath(fileSvc); err == nil {
			if delErr := deleteAgentCLIKey(sockPath); delErr != nil {
				return fmt.Errorf("%w: stop CLI key agent: %w", constants.ErrFileRemoveFailed, delErr)
			}
		}
	}
	return nil
}

// hasPersistedSealedCLIKey reports whether the current runtime stores its CLI
// key in the explicit headless/DPAPI sealed file so automatic renewal preserves
// that storage mode.
func hasPersistedSealedCLIKey(ctx context.Context, fileSvc fs.RuntimeFileService) bool {
	exists, err := fileSvc.FileExists(ctx, constants.SealedCLIKeyRelPath)
	return err == nil && exists
}

// LoadCLICertificatePair builds a tls.Certificate from the enrolled CLI
// certificate PEM at cfg.CLICertFile() and the CLI private key signer from
// LoadCLISigner without checking certificate expiry (used by proof-of-possession
// reinstatement of a recently expired certificate).
func LoadCLICertificatePair(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config) (tls.Certificate, error) {
	certRel, err := identityRelPath(fileSvc, cfg.CLICertFile())
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM, err := fileSvc.ReadFile(ctx, certRel)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("auth: read %s: %w", certRel, err)
	}
	signer, err := LoadCLISigner(ctx, fileSvc, cfg)
	if err != nil {
		return tls.Certificate{}, err
	}
	return buildTLSCertificateFromSigner(certPEM, signer)
}

func buildTLSCertificateFromSigner(certPEM []byte, signer crypto.Signer) (tls.Certificate, error) {
	var chain [][]byte
	rest := certPEM
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			chain = append(chain, block.Bytes)
		}
	}
	if len(chain) == 0 {
		return tls.Certificate{}, fmt.Errorf("auth: invalid certificate PEM: no CERTIFICATE blocks found")
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("auth: parse leaf certificate: %w", err)
	}
	pub, ok := pqcrypto.IsMLDSA65PublicKey(signer.Public())
	if !ok {
		return tls.Certificate{}, fmt.Errorf("auth: CLI private key must be ML-DSA-65")
	}
	if !pubKeyMatchesCert(leaf, pub) {
		return tls.Certificate{}, fmt.Errorf("auth: CLI private key does not match certificate public key")
	}
	return tls.Certificate{
		Certificate: chain,
		PrivateKey:  signer,
		Leaf:        leaf,
	}, nil
}

func replaceSeedInKeyring(kr keystore.Keyring, key *mldsa.PrivateKey) error {
	seed := key.Bytes()
	defer vault.SecureZero(seed)
	if err := kr.DeleteMasterKey(); err != nil && !errors.Is(err, constants.ErrKeyStoreKeyNotFound) {
		return fmt.Errorf("clear existing CLI key: %w", err)
	}
	if err := kr.StoreMasterKey(seed); err != nil {
		return fmt.Errorf("store CLI key: %w", err)
	}
	return nil
}

func loadSeedSignerFromKeyring(kr keystore.Keyring) (crypto.Signer, error) {
	seed, err := kr.RetrieveMasterKey()
	if err != nil {
		if errors.Is(err, constants.ErrKeyStoreKeyNotFound) {
			return nil, constants.ErrCLIKeyNotFound
		}
		return nil, fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, err)
	}
	defer vault.SecureZero(seed)
	key, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid stored CLI key seed: %w", constants.ErrIdentityFileUnseal, err)
	}
	return key, nil
}

func keyringHasSeed(kr keystore.Keyring) (bool, error) {
	type presence interface {
		MasterKeyPresent() (bool, error)
	}
	if p, ok := kr.(presence); ok {
		return p.MasterKeyPresent()
	}
	seed, err := kr.RetrieveMasterKey()
	if len(seed) > 0 {
		vault.SecureZero(seed)
	}
	if errors.Is(err, constants.ErrKeyStoreKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func sealCLIKeySeed(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, key *mldsa.PrivateKey) error {
	seed := key.Bytes()
	defer vault.SecureZero(seed)
	encoded := []byte(base64.StdEncoding.EncodeToString(seed))
	defer vault.SecureZero(encoded)
	return sealIdentityFile(ctx, fileSvc, cfg, constants.SealedCLIKeyRelPath, encoded)
}

func unsealCLIKeySeed(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config) (crypto.Signer, error) {
	raw, err := unsealIdentityFile(ctx, fileSvc, cfg, constants.SealedCLIKeyRelPath)
	if err != nil {
		if isNotFound(err) {
			return nil, constants.ErrCLIKeyNotFound
		}
		return nil, err
	}
	defer vault.SecureZero(raw)
	seed, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(raw)))
	if err != nil {
		return nil, fmt.Errorf("%w: decode CLI key seed: %w", constants.ErrIdentityFileUnseal, err)
	}
	defer vault.SecureZero(seed)
	key, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	if err != nil {
		return nil, fmt.Errorf("%w: parse CLI key seed: %w", constants.ErrIdentityFileUnseal, err)
	}
	return key, nil
}

func removeSealedCLIKeyFile(ctx context.Context, fileSvc fs.RuntimeFileService) error {
	if err := fileSvc.Remove(ctx, constants.SealedCLIKeyRelPath); err != nil && !isNotFound(err) {
		return err
	}
	return nil
}
