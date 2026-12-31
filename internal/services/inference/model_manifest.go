// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/models"
)

//go:embed model_manifest.json
var embeddedModelManifestJSON []byte

// LocalModelRole identifies the operational slot a pinned local model fills in
// the ZTD local-first governance and execution stack.
type LocalModelRole string

const (
	LocalModelRoleArbiter LocalModelRole = "arbiter"
	LocalModelRoleDash    LocalModelRole = "dash"
	LocalModelRolePrimary LocalModelRole = "primary"
	LocalModelRoleEdge    LocalModelRole = "edge"
)

// ParseLocalModelRole validates and normalizes a model role flag.
func ParseLocalModelRole(raw string) (LocalModelRole, error) {
	role := LocalModelRole(strings.ToLower(strings.TrimSpace(raw)))
	switch role {
	case LocalModelRoleArbiter, LocalModelRoleDash, LocalModelRolePrimary, LocalModelRoleEdge:
		return role, nil
	default:
		return "", fmt.Errorf("local models: unknown role %q (want arbiter, dash, primary, or edge): %w", raw, constants.ErrModelManifestInvalid)
	}
}

// LocalStackMode selects whether the local stack operates in local+cloud hybrid
// mode or fully air-gapped sovereign mode.
type LocalStackMode string

const (
	LocalStackModeHybrid    LocalStackMode = "hybrid"
	LocalStackModeSovereign LocalStackMode = "sovereign"
)

// ParseLocalStackMode validates and normalizes a local stack mode flag.
func ParseLocalStackMode(raw string) (LocalStackMode, error) {
	if strings.TrimSpace(raw) == "" {
		return LocalStackModeHybrid, nil
	}
	mode := LocalStackMode(strings.ToLower(strings.TrimSpace(raw)))
	switch mode {
	case LocalStackModeHybrid, LocalStackModeSovereign:
		return mode, nil
	default:
		return "", fmt.Errorf("local models: unknown stack mode %q (want hybrid or sovereign): %w", raw, constants.ErrModelProfileUnsupported)
	}
}

// HardwareProfileID identifies one of the compiled-in co-residency profiles.
type HardwareProfileID string

const (
	HardwareProfileAuto      HardwareProfileID = "auto"
	HardwareProfileLocalPro  HardwareProfileID = "local-pro"
	HardwareProfileLocal16G  HardwareProfileID = "local-16g"
	HardwareProfileLocal8G   HardwareProfileID = "local-8g"
	HardwareProfileLocalEdge HardwareProfileID = "local-edge"
)

// ParseHardwareProfileID validates a profile flag value (including "auto").
func ParseHardwareProfileID(raw string) (HardwareProfileID, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || trimmed == string(HardwareProfileAuto) {
		return HardwareProfileAuto, nil
	}
	id := HardwareProfileID(trimmed)
	switch id {
	case HardwareProfileLocalPro, HardwareProfileLocal16G, HardwareProfileLocal8G, HardwareProfileLocalEdge:
		return id, nil
	default:
		return "", fmt.Errorf("local models: unknown hardware profile %q (want auto, local-pro, local-16g, local-8g, or local-edge): %w", raw, constants.ErrModelProfileUnsupported)
	}
}

// ModelManifest is the compiled-in cryptographic manifest mapping blessed model
// roles and hardware co-residency profiles to exact SHA-256-pinned GGUF files.
type ModelManifest struct {
	SchemaVersion string                `json:"schema_version"`
	Release       string                `json:"release"`
	Artifacts     []ModelArtifactSpec   `json:"artifacts"`
	Profiles      []HardwareProfileSpec `json:"profiles"`
}

// ModelArtifactSpec describes one SHA-256-pinned open-weight GGUF artifact.
type ModelArtifactSpec struct {
	ID          string               `json:"id"`
	Role        LocalModelRole       `json:"role"`
	DisplayName string               `json:"display_name"`
	Filename    string               `json:"filename"`
	SizeBytes   int64                `json:"size_bytes"`
	SHA256      string               `json:"sha256"`
	License     string               `json:"license"`
	EstVRAMMiB  uint64               `json:"est_vram_mib"`
	GGUF        GGUFExpectations     `json:"gguf"`
	Mirrors     []DownloadMirrorSpec `json:"mirrors"`
}

// GGUFExpectations specifies header metadata that a staged GGUF file must carry
// before the local store marks it ready to serve.
type GGUFExpectations struct {
	Architecture string `json:"architecture"`
	Quantization string `json:"quantization"`
	DecisionType string `json:"decision_type,omitempty"`
}

// DownloadMirrorSpec names one HTTPS download source for a pinned artifact.
type DownloadMirrorSpec struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// HardwareProfileSpec describes a co-resident VRAM/RAM sizing profile.
type HardwareProfileSpec struct {
	ID                HardwareProfileID    `json:"id"`
	DisplayName       string               `json:"display_name"`
	Description       string               `json:"description"`
	MinVRAMMiB        uint64               `json:"min_vram_mib"`
	MinHostRAMMiB     uint64               `json:"min_host_ram_mib"`
	CtxSize           int                  `json:"ctx_size"`
	DecisionCtxSize   int                  `json:"decision_ctx_size"`
	KVCacheType       string               `json:"kv_cache_type"`
	FlashAttn         string               `json:"flash_attn"`
	GPULayers         string               `json:"gpu_layers"`
	ModelsMax         int                  `json:"models_max"`
	DedicatedTribunal bool                 `json:"dedicated_tribunal"`
	SupportedModes    []LocalStackMode     `json:"supported_modes"`
	Roles             []ProfileRoleBinding `json:"roles"`
}

// ProfileRoleBinding maps a role in a hardware profile to a pinned artifact ID
// for the given stack modes.
type ProfileRoleBinding struct {
	Role       LocalModelRole   `json:"role"`
	ArtifactID string           `json:"artifact_id"`
	Modes      []LocalStackMode `json:"modes"`
}

// DefaultModelManifest decodes and validates the compiled-in model manifest.
func DefaultModelManifest() (*ModelManifest, error) {
	return ParseModelManifest(embeddedModelManifestJSON)
}

// ParseModelManifest decodes JSON bytes into a typed ModelManifest and
// validates every artifact pin, mirror URL, and hardware profile reference.
func ParseModelManifest(data []byte) (*ModelManifest, error) {
	var manifest ModelManifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("local models: decode manifest: %w: %w", constants.ErrModelManifestInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("local models: trailing data after manifest JSON: %w", constants.ErrModelManifestInvalid)
	}
	if err := ValidateModelManifest(&manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

// ValidateModelManifest enforces strict schema, SHA-256, HTTPS-only mirror,
// and referential integrity invariants on a ModelManifest.
func ValidateModelManifest(m *ModelManifest) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("local models: %s: %w", fmt.Sprintf(format, args...), constants.ErrModelManifestInvalid)
	}
	if m == nil {
		return invalid("manifest is nil")
	}
	if strings.TrimSpace(m.SchemaVersion) == "" {
		return invalid("schema_version is required")
	}
	if strings.TrimSpace(m.Release) == "" {
		return invalid("release is required")
	}
	if len(m.Artifacts) == 0 {
		return invalid("artifacts list is empty")
	}
	if len(m.Profiles) == 0 {
		return invalid("profiles list is empty")
	}

	artifactsByID := make(map[string]ModelArtifactSpec, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if err := llamacpp.ValidateModelID(a.ID); err != nil {
			return fmt.Errorf("local models: artifact %q has invalid model id: %w: %w", a.ID, err, constants.ErrModelManifestInvalid)
		}
		if _, dup := artifactsByID[a.ID]; dup {
			return invalid("duplicate artifact id %q", a.ID)
		}
		if _, err := ParseLocalModelRole(string(a.Role)); err != nil {
			return fmt.Errorf("local models: artifact %q: %w: %w", a.ID, err, constants.ErrModelManifestInvalid)
		}
		if strings.TrimSpace(a.DisplayName) == "" {
			return invalid("artifact %q missing display_name", a.ID)
		}
		if !isSafeGGUFFilename(a.Filename) {
			return invalid("artifact %q filename %q must be a bare .gguf filename", a.ID, a.Filename)
		}
		if a.SizeBytes <= 0 {
			return invalid("artifact %q size_bytes must be positive", a.ID)
		}
		if !models.IsSHA256Hex(a.SHA256) {
			return invalid("artifact %q sha256 must be 64 lowercase hex characters", a.ID)
		}
		if strings.TrimSpace(a.License) == "" {
			return invalid("artifact %q license is required", a.ID)
		}
		if a.EstVRAMMiB == 0 {
			return invalid("artifact %q est_vram_mib must be positive", a.ID)
		}
		if strings.TrimSpace(a.GGUF.Architecture) == "" || strings.TrimSpace(a.GGUF.Quantization) == "" {
			return invalid("artifact %q gguf architecture and quantization are required", a.ID)
		}
		if a.Role == LocalModelRoleArbiter && strings.TrimSpace(a.GGUF.DecisionType) == "" {
			return invalid("arbiter artifact %q must declare gguf.decision_type", a.ID)
		}
		if len(a.Mirrors) == 0 {
			return invalid("artifact %q must declare at least one HTTPS mirror", a.ID)
		}
		for _, mirror := range a.Mirrors {
			if strings.TrimSpace(mirror.Name) == "" {
				return invalid("artifact %q mirror missing name", a.ID)
			}
			if err := validateHTTPSMirrorURL(mirror.URL); err != nil {
				return fmt.Errorf("local models: artifact %q mirror %q: %w: %w", a.ID, mirror.Name, err, constants.ErrModelManifestInvalid)
			}
		}
		artifactsByID[a.ID] = a
	}

	profilesByID := make(map[HardwareProfileID]struct{}, len(m.Profiles))
	for _, p := range m.Profiles {
		parsedID, err := ParseHardwareProfileID(string(p.ID))
		if err != nil || parsedID == HardwareProfileAuto {
			return invalid("profile id %q is invalid", p.ID)
		}
		if _, dup := profilesByID[p.ID]; dup {
			return invalid("duplicate profile id %q", p.ID)
		}
		profilesByID[p.ID] = struct{}{}
		if strings.TrimSpace(p.DisplayName) == "" {
			return invalid("profile %q missing display_name", p.ID)
		}
		if p.CtxSize <= 0 || p.DecisionCtxSize <= 0 || p.DecisionCtxSize > engineDecisionMaxCtxSize {
			return invalid("profile %q has invalid context sizes (ctx=%d decision_ctx=%d)", p.ID, p.CtxSize, p.DecisionCtxSize)
		}
		if !isSupportedKVCacheType(p.KVCacheType) {
			return invalid("profile %q has unsupported kv_cache_type %q", p.ID, p.KVCacheType)
		}
		if p.FlashAttn != "auto" && p.FlashAttn != "on" && p.FlashAttn != "off" {
			return invalid("profile %q has unsupported flash_attn %q", p.ID, p.FlashAttn)
		}
		if !isValidProfileGPULayers(p.GPULayers) {
			return invalid("profile %q has invalid gpu_layers %q", p.ID, p.GPULayers)
		}
		if p.ModelsMax <= 0 {
			return invalid("profile %q models_max must be positive", p.ID)
		}
		if len(p.SupportedModes) == 0 {
			return invalid("profile %q must declare at least one supported_mode", p.ID)
		}
		for _, mode := range p.SupportedModes {
			if _, err := ParseLocalStackMode(string(mode)); err != nil {
				return fmt.Errorf("local models: profile %q unsupported mode %q: %w: %w", p.ID, mode, err, constants.ErrModelManifestInvalid)
			}
		}
		if len(p.Roles) == 0 {
			return invalid("profile %q must declare at least one role binding", p.ID)
		}
		for _, binding := range p.Roles {
			if _, err := ParseLocalModelRole(string(binding.Role)); err != nil {
				return fmt.Errorf("local models: profile %q: %w: %w", p.ID, err, constants.ErrModelManifestInvalid)
			}
			art, ok := artifactsByID[binding.ArtifactID]
			if !ok {
				return invalid("profile %q references unknown artifact %q", p.ID, binding.ArtifactID)
			}
			if art.Role != binding.Role {
				return invalid("profile %q binds artifact %q (role %q) to mismatched role %q", p.ID, art.ID, art.Role, binding.Role)
			}
			if len(binding.Modes) == 0 {
				return invalid("profile %q binding %q must list at least one mode", p.ID, binding.ArtifactID)
			}
			for _, bm := range binding.Modes {
				if !slices.Contains(p.SupportedModes, bm) {
					return invalid("profile %q binding %q references mode %q not in supported_modes", p.ID, binding.ArtifactID, bm)
				}
			}
		}
	}
	return nil
}

// ArtifactByID looks up one pinned artifact by model ID.
func (m *ModelManifest) ArtifactByID(id string) (ModelArtifactSpec, error) {
	if m == nil {
		return ModelArtifactSpec{}, constants.ErrModelManifestInvalid
	}
	for _, a := range m.Artifacts {
		if a.ID == id {
			return a, nil
		}
	}
	return ModelArtifactSpec{}, fmt.Errorf("local models: artifact %q: %w", id, constants.ErrModelManifestNotFound)
}

// ArtifactsByRole returns all manifest artifacts matching role.
func (m *ModelManifest) ArtifactsByRole(role LocalModelRole) []ModelArtifactSpec {
	if m == nil {
		return nil
	}
	out := make([]ModelArtifactSpec, 0, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if a.Role == role {
			out = append(out, a)
		}
	}
	return out
}

// ProfileByID looks up one hardware profile by ID.
func (m *ModelManifest) ProfileByID(id HardwareProfileID) (HardwareProfileSpec, error) {
	if m == nil {
		return HardwareProfileSpec{}, constants.ErrModelManifestInvalid
	}
	for _, p := range m.Profiles {
		if p.ID == id {
			return p, nil
		}
	}
	return HardwareProfileSpec{}, fmt.Errorf("local models: profile %q: %w", id, constants.ErrModelProfileUnsupported)
}

// ArtifactsForProfile returns the deduplicated ordered list of pinned artifacts
// required by profileID in mode.
func (m *ModelManifest) ArtifactsForProfile(profileID HardwareProfileID, mode LocalStackMode) ([]ModelArtifactSpec, error) {
	profile, err := m.ProfileByID(profileID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(profile.SupportedModes, mode) {
		return nil, fmt.Errorf("local models: profile %q does not support mode %q: %w", profileID, mode, constants.ErrModelProfileUnsupported)
	}
	seen := make(map[string]struct{}, len(profile.Roles))
	artifacts := make([]ModelArtifactSpec, 0, len(profile.Roles))
	for _, binding := range profile.Roles {
		if !slices.Contains(binding.Modes, mode) {
			continue
		}
		if _, ok := seen[binding.ArtifactID]; ok {
			continue
		}
		art, err := m.ArtifactByID(binding.ArtifactID)
		if err != nil {
			return nil, err
		}
		seen[binding.ArtifactID] = struct{}{}
		artifacts = append(artifacts, art)
	}
	return artifacts, nil
}

// VerifyGGUFExpectations reads the GGUF header at absPath using
// llamacpp.ReadMetadata and fails closed with ErrModelGGUFMetadataMismatch if
// architecture, quantization, or decision_type disagree with exp.
func VerifyGGUFExpectations(absPath string, exp GGUFExpectations) (llamacpp.Metadata, error) {
	meta, err := llamacpp.ReadMetadata([]string{absPath})
	if err != nil {
		return llamacpp.Metadata{}, fmt.Errorf("local models: verify GGUF header: %w: %w", constants.ErrModelGGUFMetadataMismatch, err)
	}
	if exp.Architecture != "" && meta.Architecture != exp.Architecture {
		return meta, fmt.Errorf("local models: GGUF architecture %q, want %q: %w", meta.Architecture, exp.Architecture, constants.ErrModelGGUFMetadataMismatch)
	}
	if exp.Quantization != "" && meta.Quantization != exp.Quantization {
		return meta, fmt.Errorf("local models: GGUF quantization %q, want %q: %w", meta.Quantization, exp.Quantization, constants.ErrModelGGUFMetadataMismatch)
	}
	if exp.DecisionType != "" && meta.DecisionType != exp.DecisionType {
		return meta, fmt.Errorf("local models: GGUF decision_type %q, want %q: %w", meta.DecisionType, exp.DecisionType, constants.ErrModelGGUFMetadataMismatch)
	}
	return meta, nil
}

func isSafeGGUFFilename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return false
	}
	return strings.HasSuffix(name, ".gguf")
}

func validateHTTPSMirrorURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	if parsed.Scheme != "https" || parsed.Hostname() == "" {
		return fmt.Errorf("mirror url %q must use https with a host: %w", parsed.Redacted(), constants.ErrModelStageInsecureRedirect)
	}
	if parsed.User != nil {
		return fmt.Errorf("mirror url must not embed credentials: %w", constants.ErrModelStageInsecureRedirect)
	}
	return nil
}

func isSupportedKVCacheType(v string) bool {
	switch v {
	case "f32", "f16", "bf16", "q8_0", "q4_0", "q4_1", "iq4_nl", "q5_0", "q5_1":
		return true
	default:
		return false
	}
}

func isValidProfileGPULayers(v string) bool {
	if v == "auto" || v == "all" {
		return true
	}
	n, err := strconv.Atoi(v)
	return err == nil && n >= 0
}
