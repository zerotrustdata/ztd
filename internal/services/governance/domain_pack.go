// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// DomainPackVersion is the canonical manifest version for portable ZTD domain policy packs.
const DomainPackVersion = "ztd-domain-pack-v1"

// MaxDomainPackBytes bounds a domain pack manifest file read from disk.
const MaxDomainPackBytes = 1 << 20

const domainPackEnginePolicyVersion = "ztd-engine-policy-v1"

type domainPackEnginePolicy struct {
	Version      string                                `yaml:"version" json:"version"`
	Tools        map[string]domainPackEngineToolPolicy `yaml:"tools" json:"tools"`
	DenyPatterns []string                              `yaml:"deny_patterns,omitempty" json:"deny_patterns,omitempty"`
}

type domainPackEngineToolPolicy struct {
	Args               map[string]domainPackEngineArgPolicy `yaml:"args,omitempty" json:"args,omitempty"`
	DenyAfterUntrusted bool                                 `yaml:"deny_after_untrusted,omitempty" json:"deny_after_untrusted,omitempty"`
	OutputTrust        string                               `yaml:"output_trust,omitempty" json:"output_trust,omitempty"`
}

type domainPackEngineArgPolicy struct {
	Enum      []string `yaml:"enum,omitempty" json:"enum,omitempty"`
	Pattern   string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	MaxLength int      `yaml:"max_length,omitempty" json:"max_length,omitempty"`
	Minimum   *float64 `yaml:"minimum,omitempty" json:"minimum,omitempty"`
	Maximum   *float64 `yaml:"maximum,omitempty" json:"maximum,omitempty"`
}

// DomainPack declares a portable, digest-pinned domain governance specification
// that compiles into both runtime enforcement (PolicyGuard + engine.Guard + L1
// Doctrine) and offline post-training verification (policy-eval-batch).
type DomainPack struct {
	Version            string `yaml:"version" json:"version"`
	Name               string `yaml:"name" json:"name"`
	Description        string `yaml:"description,omitempty" json:"description,omitempty"`
	PolicyBundlePath   string `yaml:"policy_bundle,omitempty" json:"policy_bundle,omitempty"`
	PolicyBundleSHA256 string `yaml:"policy_bundle_sha256,omitempty" json:"policy_bundle_sha256,omitempty"`
	PolicyProfile      string `yaml:"policy_profile,omitempty" json:"policy_profile,omitempty"`
	EnginePolicyPath   string `yaml:"engine_policy,omitempty" json:"engine_policy,omitempty"`
	EnginePolicySHA256 string `yaml:"engine_policy_sha256,omitempty" json:"engine_policy_sha256,omitempty"`
	DoctrineOverlayDir string `yaml:"doctrine_overlay,omitempty" json:"doctrine_overlay,omitempty"`
	EvalSuiteID        string `yaml:"eval_suite,omitempty" json:"eval_suite,omitempty"`
	HoldoutSuiteID     string `yaml:"holdout_suite,omitempty" json:"holdout_suite,omitempty"`
}

// ResolvedDomainPack holds a validated DomainPack together with its compiled
// PolicyEngine, resolved file paths, and canonical SHA-256 manifest digest.
type ResolvedDomainPack struct {
	Manifest           DomainPack
	PackDigest         string
	BaseDir            string
	PolicyBundle       PolicyBundle
	PolicyEngine       *PolicyEngine
	PolicyBundlePath   string
	EnginePolicyPath   string
	DoctrineOverlayDir string
}

// LoadDomainPack reads, validates, and resolves a YAML or JSON ztd-domain-pack-v1
// manifest file, compiling its CEL PolicyBundle and verifying any pinned digests.
func LoadDomainPack(path string) (*ResolvedDomainPack, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: domain pack path is required", constants.ErrPolicyBundleInvalid)
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve domain pack path: %w", constants.ErrPolicyBundleInvalid, err)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, fmt.Errorf("%w: open domain pack: %w", constants.ErrPolicyBundleInvalid, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat domain pack: %w", constants.ErrPolicyBundleInvalid, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: domain pack path must be a regular file", constants.ErrPolicyBundleInvalid)
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxDomainPackBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read domain pack: %w", constants.ErrPolicyBundleInvalid, err)
	}
	if len(raw) > MaxDomainPackBytes {
		return nil, fmt.Errorf("%w: domain pack exceeds %d bytes", constants.ErrPolicyBundleInvalid, MaxDomainPackBytes)
	}
	return ParseDomainPack(raw, filepath.Dir(absPath))
}

// ParseDomainPack decodes and validates a DomainPack manifest relative to baseDir.
// Unknown fields, trailing documents, invalid CEL rules, missing files, or digest
// mismatches all fail closed.
func ParseDomainPack(raw []byte, baseDir string) (*ResolvedDomainPack, error) {
	var pack DomainPack
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&pack); err != nil {
		return nil, fmt.Errorf("%w: decode domain pack: %w", constants.ErrPolicyBundleInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: domain pack must contain a single YAML/JSON document", constants.ErrPolicyBundleInvalid)
	}
	if pack.Version != DomainPackVersion {
		return nil, fmt.Errorf("%w: domain pack version %q, want %q", constants.ErrPolicyBundleInvalid, pack.Version, DomainPackVersion)
	}
	if strings.TrimSpace(pack.Name) == "" || pack.Name != strings.TrimSpace(pack.Name) {
		return nil, fmt.Errorf("%w: domain pack name is required", constants.ErrPolicyBundleInvalid)
	}

	hasBundle := strings.TrimSpace(pack.PolicyBundlePath) != ""
	hasProfile := strings.TrimSpace(pack.PolicyProfile) != ""
	if hasBundle && hasProfile {
		return nil, fmt.Errorf("%w: domain pack %q cannot set both policy_bundle and policy_profile", constants.ErrPolicyBundleInvalid, pack.Name)
	}
	if !hasBundle && !hasProfile {
		return nil, fmt.Errorf("%w: domain pack %q must set either policy_bundle or policy_profile", constants.ErrPolicyBundleInvalid, pack.Name)
	}

	if err := validateOptionalSHA256("policy_bundle_sha256", pack.PolicyBundleSHA256); err != nil {
		return nil, err
	}
	if err := validateOptionalSHA256("engine_policy_sha256", pack.EnginePolicySHA256); err != nil {
		return nil, err
	}

	var bundle PolicyBundle
	var resolvedBundlePath string
	var err error
	if hasBundle {
		resolvedBundlePath, err = resolvePackRelativePath(baseDir, pack.PolicyBundlePath, "policy_bundle")
		if err != nil {
			return nil, err
		}
		bundle, err = LoadPolicyBundle(resolvedBundlePath)
		if err != nil {
			return nil, err
		}
	} else {
		bundle, err = PolicyBundleForProfile(pack.PolicyProfile)
		if err != nil {
			return nil, err
		}
	}

	pe, err := NewPolicyEngine(bundle)
	if err != nil {
		return nil, err
	}
	if want := strings.ToLower(strings.TrimSpace(pack.PolicyBundleSHA256)); want != "" && pe.BundleDigest() != want {
		return nil, fmt.Errorf("%w: policy_bundle_sha256 mismatch: got %s, want %s", constants.ErrPolicyBundleInvalid, pe.BundleDigest(), want)
	}

	var resolvedEnginePolicy string
	if strings.TrimSpace(pack.EnginePolicyPath) != "" {
		resolvedEnginePolicy, err = resolvePackRelativePath(baseDir, pack.EnginePolicyPath, "engine_policy")
		if err != nil {
			return nil, err
		}
		if err := validateDomainPackEnginePolicy(resolvedEnginePolicy, pack.EnginePolicySHA256); err != nil {
			return nil, err
		}
	} else if strings.TrimSpace(pack.EnginePolicySHA256) != "" {
		return nil, fmt.Errorf("%w: engine_policy_sha256 requires engine_policy path", constants.ErrPolicyBundleInvalid)
	}

	var resolvedDoctrineDir string
	if strings.TrimSpace(pack.DoctrineOverlayDir) != "" {
		resolvedDoctrineDir, err = resolvePackRelativePath(baseDir, pack.DoctrineOverlayDir, "doctrine_overlay")
		if err != nil {
			return nil, err
		}
		info, statErr := os.Stat(resolvedDoctrineDir)
		if statErr != nil || !info.IsDir() {
			return nil, fmt.Errorf("%w: doctrine_overlay %q must be an existing directory", constants.ErrPolicyBundleInvalid, pack.DoctrineOverlayDir)
		}
		if err := validateDoctrineOverlayEntries(baseDir, resolvedDoctrineDir); err != nil {
			return nil, err
		}
		if _, docErr := NewL1DoctrineFromDir(resolvedDoctrineDir); docErr != nil {
			return nil, fmt.Errorf("%w: doctrine_overlay %q: %w", constants.ErrPolicyBundleInvalid, pack.DoctrineOverlayDir, docErr)
		}
	}

	canon, err := json.Marshal(pack)
	if err != nil {
		return nil, fmt.Errorf("%w: canonicalize domain pack: %w", constants.ErrPolicyBundleInvalid, err)
	}
	sum := sha256.Sum256(canon)

	return &ResolvedDomainPack{
		Manifest:           pack,
		PackDigest:         hex.EncodeToString(sum[:]),
		BaseDir:            baseDir,
		PolicyBundle:       bundle,
		PolicyEngine:       pe,
		PolicyBundlePath:   resolvedBundlePath,
		EnginePolicyPath:   resolvedEnginePolicy,
		DoctrineOverlayDir: resolvedDoctrineDir,
	}, nil
}

func validateOptionalSHA256(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) != 64 {
		return fmt.Errorf("%w: %s must be 64 hex characters", constants.ErrPolicyBundleInvalid, field)
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return fmt.Errorf("%w: %s is not valid hex: %w", constants.ErrPolicyBundleInvalid, field, err)
	}
	return nil
}

func validateDomainPackEnginePolicy(resolvedPath, wantSHA256 string) error {
	f, err := os.Open(resolvedPath)
	if err != nil {
		return fmt.Errorf("%w: %w: open engine_policy: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("%w: %w: stat engine_policy: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %w: engine_policy must be a regular file", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid)
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxDomainPackBytes+1))
	if err != nil {
		return fmt.Errorf("%w: %w: read engine_policy: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, err)
	}
	if len(raw) > MaxDomainPackBytes {
		return fmt.Errorf("%w: %w: engine_policy exceeds %d bytes", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, MaxDomainPackBytes)
	}

	var ep domainPackEnginePolicy
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&ep); err != nil {
		return fmt.Errorf("%w: %w: decode engine_policy: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w: engine_policy must contain a single YAML/JSON document", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid)
	}
	if ep.Version != domainPackEnginePolicyVersion {
		return fmt.Errorf("%w: %w: engine_policy version %q, want %q", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, ep.Version, domainPackEnginePolicyVersion)
	}
	for toolName, tp := range ep.Tools {
		if strings.TrimSpace(toolName) == "" || toolName != strings.TrimSpace(toolName) {
			return fmt.Errorf("%w: %w: engine_policy invalid tool name %q", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, toolName)
		}
		switch tp.OutputTrust {
		case "", "trusted", "untrusted", "sensitive":
		default:
			return fmt.Errorf("%w: %w: engine_policy tool %q: unsupported output_trust %q", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, toolName, tp.OutputTrust)
		}
		for argName := range tp.Args {
			if strings.TrimSpace(argName) == "" || argName != strings.TrimSpace(argName) {
				return fmt.Errorf("%w: %w: engine_policy tool %q: invalid argument name %q", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, toolName, argName)
			}
		}
	}
	for _, pat := range ep.DenyPatterns {
		if pat == "" {
			return fmt.Errorf("%w: %w: engine_policy deny_patterns entry must not be empty", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return fmt.Errorf("%w: %w: engine_policy deny pattern %q: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, pat, err)
		}
	}

	if want := strings.ToLower(strings.TrimSpace(wantSHA256)); want != "" {
		canon, err := json.Marshal(ep)
		if err != nil {
			return fmt.Errorf("%w: %w: canonicalize engine_policy: %w", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, err)
		}
		sum := sha256.Sum256(canon)
		gotDigest := hex.EncodeToString(sum[:])
		if gotDigest != want {
			return fmt.Errorf("%w: %w: engine_policy_sha256 mismatch: got %s, want %s", constants.ErrPolicyBundleInvalid, constants.ErrEnginePolicyInvalid, gotDigest, want)
		}
	}
	return nil
}

func validateDoctrineOverlayEntries(baseDir, resolvedDoctrineDir string) error {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return fmt.Errorf("%w: resolve base dir: %w", constants.ErrPolicyBundleInvalid, err)
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return fmt.Errorf("%w: resolve base dir symlinks: %w", constants.ErrPolicyBundleInvalid, err)
	}
	entries, err := os.ReadDir(resolvedDoctrineDir)
	if err != nil {
		return fmt.Errorf("%w: read doctrine_overlay: %w", constants.ErrPolicyBundleInvalid, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		entryPath := filepath.Join(resolvedDoctrineDir, entry.Name())
		realEntry, err := filepath.EvalSymlinks(entryPath)
		if err != nil {
			return fmt.Errorf("%w: resolve doctrine_overlay file %q: %w", constants.ErrPolicyBundleInvalid, entry.Name(), err)
		}
		if escapesBaseDir(realBase, realEntry) {
			return fmt.Errorf("%w: doctrine_overlay file %q escapes domain pack directory via symlink", constants.ErrPolicyBundleInvalid, entry.Name())
		}
		info, err := os.Stat(realEntry)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: doctrine_overlay file %q must be a regular file", constants.ErrPolicyBundleInvalid, entry.Name())
		}
	}
	return nil
}

func escapesBaseDir(baseDir, target string) bool {
	r, err := filepath.Rel(baseDir, target)
	return err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator))
}

func resolvePackRelativePath(baseDir, rel, field string) (string, error) {
	cleaned := strings.TrimSpace(rel)
	if cleaned == "" {
		return "", fmt.Errorf("%w: %s path is empty", constants.ErrPolicyBundleInvalid, field)
	}
	if filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" {
		return "", fmt.Errorf("%w: %s path %q must be relative to domain pack directory", constants.ErrPolicyBundleInvalid, field, rel)
	}
	if strings.TrimSpace(baseDir) == "" {
		return "", fmt.Errorf("%w: %s relative path %q requires a base directory", constants.ErrPolicyBundleInvalid, field, rel)
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve base dir: %w", constants.ErrPolicyBundleInvalid, err)
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return "", fmt.Errorf("%w: resolve base dir symlinks: %w", constants.ErrPolicyBundleInvalid, err)
	}
	joined := filepath.Clean(filepath.Join(realBase, cleaned))
	if escapesBaseDir(realBase, joined) {
		return "", fmt.Errorf("%w: %s path %q escapes domain pack directory", constants.ErrPolicyBundleInvalid, field, rel)
	}
	realTarget, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %s path %q: %w", constants.ErrPolicyBundleInvalid, field, rel, err)
	}
	if escapesBaseDir(realBase, realTarget) {
		return "", fmt.Errorf("%w: %s path %q escapes domain pack directory via symlink", constants.ErrPolicyBundleInvalid, field, rel)
	}
	return realTarget, nil
}
