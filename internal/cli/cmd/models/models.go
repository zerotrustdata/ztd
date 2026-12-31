// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package modelscmd implements the `ztd models` CLI group for inspecting the
// compiled-in cryptographic model manifest, probing hardware co-residency
// profiles, pulling/resuming verified GGUFs into .ztd/models/, auditing SHA-256
// and GGUF metadata, importing offline sovereign bundles, and pruning superseded
// model weights.
package modelscmd

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
)

type fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)

type modelsDeps struct {
	newFileSvc    fileSvcFactory
	loadManifest  func() (*inference.ModelManifest, error)
	probeHardware func(device string) inference.HardwareInfo
	transport     http.RoundTripper
}

func defaultModelsDeps() modelsDeps {
	return modelsDeps{
		newFileSvc:    shared.NewFileSvc,
		loadManifest:  inference.DefaultModelManifest,
		probeHardware: inference.ProbeHardware,
	}
}

type statusOutput struct {
	Hardware   inference.HardwareInfo           `json:"hardware"`
	Resolved   inference.ResolvedProfile        `json:"resolved"`
	Inspection *inference.LocalModelsInspection `json:"inspection"`
}

type pullOutput struct {
	Profile string                       `json:"profile,omitempty"`
	Mode    inference.LocalStackMode     `json:"mode,omitempty"`
	Results []inference.StageModelResult `json:"results"`
}

// Cmd returns the `ztd models` Cobra command group.
func Cmd() *cobra.Command {
	return cmdWithDeps(defaultModelsDeps())
}

func cmdWithDeps(deps modelsDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "models",
		Short: "Manage SHA-256-pinned local models and hardware co-residency profiles",
		Long: `Inspect the compiled-in ZTD model manifest, detect local GPU/RAM
co-residency profiles, pull and resume verified GGUFs into .ztd/models/, import
air-gapped sovereign bundles, and audit local model integrity.`,
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.AddCommand(
		catalogCmdWithDeps(deps),
		statusCmdWithDeps(deps),
		pullCmdWithDeps(deps),
		verifyCmdWithDeps(deps),
		importCmdWithDeps(deps),
		pruneCmdWithDeps(deps),
	)
	return cmd
}

func catalogCmdWithDeps(deps modelsDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Print compiled-in pinned model artifacts and hardware profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models catalog: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), manifest)
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "ZTD Local Model Manifest (release %s, schema %s)\n\n", manifest.Release, manifest.SchemaVersion)
			_, _ = fmt.Fprintln(out, "Pinned Artifacts:")
			for _, a := range manifest.Artifacts {
				extra := ""
				if a.GGUF.DecisionType != "" {
					extra = fmt.Sprintf(", decision=%s", a.GGUF.DecisionType)
				}
				_, _ = fmt.Fprintf(out, "  %-38s role=%-7s size=%-8s vram~%4d MiB sha256=%s... (%s/%s%s)\n",
					a.ID, a.Role, formatBytes(a.SizeBytes), a.EstVRAMMiB, a.SHA256[:12], a.GGUF.Architecture, a.GGUF.Quantization, extra)
			}
			_, _ = fmt.Fprintln(out, "\nHardware Co-Residency Profiles:")
			for _, p := range manifest.Profiles {
				modes := make([]string, 0, len(p.SupportedModes))
				for _, m := range p.SupportedModes {
					modes = append(modes, string(m))
				}
				_, _ = fmt.Fprintf(out, "  %-10s min_vram=%5d MiB ctx=%5d kv=%s gpu_layers=%-3s models_max=%d tribunal_isolated=%v modes=%s\n",
					p.ID, p.MinVRAMMiB, p.CtxSize, p.KVCacheType, p.GPULayers, p.ModelsMax, p.DedicatedTribunal, strings.Join(modes, ","))
			}
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	return cmd
}

func statusCmdWithDeps(deps modelsDeps) *cobra.Command {
	var (
		profileFlag string
		modeFlag    string
		workingDir  string
		verify      bool
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect detected hardware profile and local .ztd/models/ store",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models status: %w", err)
			}
			profileID, err := inference.ParseHardwareProfileID(profileFlag)
			if err != nil {
				return fmt.Errorf("models status: %w", err)
			}
			mode, err := inference.ParseLocalStackMode(modeFlag)
			if err != nil {
				return fmt.Errorf("models status: %w", err)
			}
			hw := deps.probeHardware("")
			resolved, err := inference.SelectHardwareProfile(manifest, hw, mode, profileID)
			if err != nil {
				return fmt.Errorf("models status: %w", err)
			}
			inspection, err := inference.InspectLocalModels(shared.CommandContext(cmd), fileSvc, manifest, inference.InspectLocalModelsOptions{
				VerifyDigests: verify,
			})
			if err != nil {
				return fmt.Errorf("models status: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), statusOutput{
					Hardware:   hw,
					Resolved:   resolved,
					Inspection: inspection,
				})
			}

			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Hardware: %s/%s | GPU detected=%v (effective %d MiB VRAM) | Host RAM=%d MiB | Engine built=%v\n",
				hw.OS, hw.Arch, hw.GPUDetected, hw.EffectiveVRAMMiB(), hw.HostRAMTotalMiB(), hw.EngineBuilt)
			_, _ = fmt.Fprintf(out, "Selected Profile: %s (mode=%s, ctx=%d, kv=%s, gpu_layers=%s, models_max=%d, est_vram=%d MiB)\n",
				resolved.Profile.ID, resolved.Mode, resolved.Profile.CtxSize, resolved.Profile.KVCacheType, resolved.Profile.GPULayers, resolved.Profile.ModelsMax, resolved.EstimatedVRAMMiB)
			_, _ = fmt.Fprintf(out, "Reason: %s\n", resolved.SelectionReason)
			for _, w := range resolved.Warnings {
				_, _ = fmt.Fprintf(out, "Warning: %s\n", w)
			}
			_, _ = fmt.Fprintf(out, "\nLocal Store (%s):\n", inspection.ModelsRoot)
			for _, a := range inspection.Artifacts {
				_, _ = fmt.Fprintf(out, "  %-38s role=%-7s state=%-17s size=%s\n", a.ID, a.Role, a.State, formatBytes(a.ExpectedBytes))
			}
			if len(inspection.Untracked) > 0 {
				_, _ = fmt.Fprintf(out, "\nUntracked entries (%d): %s\n", len(inspection.Untracked), strings.Join(inspection.Untracked, ", "))
			}
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().StringVar(&profileFlag, "profile", string(inference.HardwareProfileAuto), "Hardware profile: auto, local-pro, local-16g, local-8g, or local-edge")
	cmd.Flags().StringVar(&modeFlag, "mode", string(inference.LocalStackModeHybrid), "Local stack mode: hybrid or sovereign")
	cmd.Flags().BoolVar(&verify, "verify", false, "Run full streaming SHA-256 and GGUF header verification")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root; models are inspected under .ztd/models/")
	return cmd
}

func pullCmdWithDeps(deps modelsDeps) *cobra.Command {
	var (
		profileFlag string
		modeFlag    string
		roleFlag    string
		modelID     string
		mirrorURL   string
		workingDir  string
	)
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Download, resume, and cryptographically verify local models into .ztd/models/",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models pull: %w", err)
			}
			artifacts, profileLabel, mode, err := resolveRequestedArtifacts(deps, manifest, profileFlag, modeFlag, roleFlag, modelID)
			if err != nil {
				return fmt.Errorf("models pull: %w", err)
			}

			var lastPhase string
			results, err := inference.StageModelPack(shared.CommandContext(cmd), fileSvc, manifest, inference.StageModelPackOptions{
				Artifacts:      artifacts,
				MirrorOverride: mirrorURL,
				Transport:      deps.transport,
				Progress: func(ev inference.ModelStageProgress) {
					if output.JSONEnabled(cmd) {
						return
					}
					if ev.Phase == "downloading" && lastPhase == "downloading" && ev.BytesDone < ev.BytesTotal {
						return
					}
					lastPhase = ev.Phase
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%s / %s)\n", ev.ArtifactID, ev.Phase, formatBytes(ev.BytesDone), formatBytes(ev.BytesTotal))
				},
			})
			if err != nil {
				return fmt.Errorf("models pull: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), pullOutput{
					Profile: profileLabel,
					Mode:    mode,
					Results: results,
				})
			}
			for _, r := range results {
				state := "verified"
				if r.Skipped {
					state = "already verified"
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "OK %s (%s, %s, sha256=%s...)\n", r.ArtifactID, state, formatBytes(r.SizeBytes), r.SHA256[:12])
			}
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().StringVar(&profileFlag, "profile", string(inference.HardwareProfileAuto), "Hardware profile: auto, local-pro, local-16g, local-8g, or local-edge")
	cmd.Flags().StringVar(&modeFlag, "mode", string(inference.LocalStackModeHybrid), "Local stack mode: hybrid or sovereign")
	cmd.Flags().StringVar(&roleFlag, "role", "", "Filter selected profile artifacts by role: arbiter, dash, primary, or edge")
	cmd.Flags().StringVar(&modelID, "model", "", "Pull a specific manifest model ID directly")
	cmd.Flags().StringVar(&mirrorURL, "mirror", "", "Optional HTTPS mirror base URL tried before default mirrors")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root; models are staged under .ztd/models/")
	return cmd
}

func verifyCmdWithDeps(deps modelsDeps) *cobra.Command {
	var (
		modelID    string
		workingDir string
	)
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Run full streaming SHA-256 and GGUF metadata verification on staged models",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models verify: %w", err)
			}
			var ids []string
			if strings.TrimSpace(modelID) != "" {
				ids = []string{strings.TrimSpace(modelID)}
			}
			inspection, verifyErr := inference.VerifyLocalModels(shared.CommandContext(cmd), fileSvc, manifest, ids)
			if output.JSONEnabled(cmd) && inspection != nil {
				if writeErr := output.WriteJSON(cmd.OutOrStdout(), inspection); writeErr != nil {
					return writeErr
				}
				if verifyErr != nil {
					return fmt.Errorf("models verify: %w", verifyErr)
				}
				return nil
			}
			if inspection != nil {
				for _, a := range inspection.Artifacts {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%-38s state=%-17s %s\n", a.ID, a.State, a.Detail)
				}
			}
			if verifyErr != nil {
				return fmt.Errorf("models verify: %w", verifyErr)
			}
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().StringVar(&modelID, "model", "", "Verify a single manifest model ID (fails if missing)")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root; models are verified under .ztd/models/")
	return cmd
}

func importCmdWithDeps(deps modelsDeps) *cobra.Command {
	var (
		bundlePath  string
		profileFlag string
		modeFlag    string
		modelID     string
		workingDir  string
	)
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Import and SHA-256-verify models strictly offline from a sovereign bundle",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models import: %w", err)
			}
			var artifacts []inference.ModelArtifactSpec
			var profileLabel string
			var mode inference.LocalStackMode
			if strings.TrimSpace(modelID) != "" || cmd.Flags().Changed("profile") || cmd.Flags().Changed("mode") {
				artifacts, profileLabel, mode, err = resolveRequestedArtifacts(deps, manifest, profileFlag, modeFlag, "", modelID)
				if err != nil {
					return fmt.Errorf("models import: %w", err)
				}
			}
			results, err := inference.ImportModelBundle(shared.CommandContext(cmd), fileSvc, manifest, inference.ImportModelBundleOptions{
				BundlePath: bundlePath,
				Artifacts:  artifacts,
			})
			if err != nil {
				return fmt.Errorf("models import: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), pullOutput{
					Profile: profileLabel,
					Mode:    mode,
					Results: results,
				})
			}
			for _, r := range results {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Imported %s (%s, sha256=%s...)\n", r.ArtifactID, formatBytes(r.SizeBytes), r.SHA256[:12])
			}
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().StringVar(&bundlePath, "bundle", "", "Path to a local sovereign bundle directory or .tar/.tar.gz archive (required)")
	cmd.Flags().StringVar(&profileFlag, "profile", string(inference.HardwareProfileAuto), "Require all artifacts for profile: auto, local-pro, local-16g, local-8g, or local-edge")
	cmd.Flags().StringVar(&modeFlag, "mode", string(inference.LocalStackModeHybrid), "Local stack mode when --profile is set: hybrid or sovereign")
	cmd.Flags().StringVar(&modelID, "model", "", "Require and import a single manifest model ID")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root; models are staged under .ztd/models/")
	_ = cmd.MarkFlagRequired("bundle")
	return cmd
}

func pruneCmdWithDeps(deps modelsDeps) *cobra.Command {
	var (
		dryRun     bool
		assumeYes  bool
		workingDir string
	)
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove superseded or untracked model files from .ztd/models/",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			manifest, err := deps.loadManifest()
			if err != nil {
				return fmt.Errorf("models prune: %w", err)
			}
			preview, err := inference.PruneLocalModels(shared.CommandContext(cmd), fileSvc, manifest, true)
			if err != nil {
				return fmt.Errorf("models prune: %w", err)
			}
			if dryRun || len(preview.Removed) == 0 {
				if output.JSONEnabled(cmd) {
					return output.WriteJSON(cmd.OutOrStdout(), preview)
				}
				if len(preview.Removed) == 0 {
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No untracked or superseded model entries found.")
					return nil
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Would remove %d entry(s) (%s): %s\n", len(preview.Removed), formatBytes(preview.ReclaimedBytes), strings.Join(preview.Removed, ", "))
				return nil
			}
			effects := make([]string, 0, len(preview.Removed))
			for _, rel := range preview.Removed {
				effects = append(effects, fmt.Sprintf("Remove %s", rel))
			}
			proceed, err := shared.ConfirmDestructive(cmd, shared.DestructiveOptions{
				Effects:   effects,
				AssumeYes: assumeYes,
			})
			if err != nil {
				return fmt.Errorf("models prune: %w", err)
			}
			if !proceed {
				return constants.ErrConfirmationAborted
			}
			result, err := inference.PruneLocalModels(shared.CommandContext(cmd), fileSvc, manifest, false)
			if err != nil {
				return fmt.Errorf("models prune: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), result)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Removed %d entry(s), reclaimed %s.\n", len(result.Removed), formatBytes(result.ReclaimedBytes))
			return nil
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "List entries that would be removed without deleting anything")
	cmd.Flags().BoolVarP(&assumeYes, shared.FlagYes, "y", false, "Skip interactive confirmation prompt")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root; models are pruned under .ztd/models/")
	return cmd
}

func resolveRequestedArtifacts(
	deps modelsDeps,
	manifest *inference.ModelManifest,
	profileFlag, modeFlag, roleFlag, modelID string,
) ([]inference.ModelArtifactSpec, string, inference.LocalStackMode, error) {
	if strings.TrimSpace(modelID) != "" && strings.TrimSpace(roleFlag) != "" {
		return nil, "", "", fmt.Errorf("--model and --role are mutually exclusive: %w", constants.ErrModelStageRequestInvalid)
	}
	if strings.TrimSpace(modelID) != "" {
		art, err := manifest.ArtifactByID(strings.TrimSpace(modelID))
		if err != nil {
			return nil, "", "", err
		}
		return []inference.ModelArtifactSpec{art}, "", "", nil
	}
	profileID, err := inference.ParseHardwareProfileID(profileFlag)
	if err != nil {
		return nil, "", "", err
	}
	mode, err := inference.ParseLocalStackMode(modeFlag)
	if err != nil {
		return nil, "", "", err
	}
	hw := deps.probeHardware("")
	resolved, err := inference.SelectHardwareProfile(manifest, hw, mode, profileID)
	if err != nil {
		return nil, "", "", err
	}
	if strings.TrimSpace(roleFlag) == "" {
		return resolved.Artifacts, string(resolved.Profile.ID), mode, nil
	}
	role, err := inference.ParseLocalModelRole(roleFlag)
	if err != nil {
		return nil, "", "", err
	}
	var filtered []inference.ModelArtifactSpec
	for _, a := range resolved.Artifacts {
		if a.Role == role {
			filtered = append(filtered, a)
		}
	}
	if len(filtered) == 0 {
		return nil, "", "", fmt.Errorf("profile %s (mode %s) has no artifact for role %q: %w", resolved.Profile.ID, mode, role, constants.ErrModelManifestNotFound)
	}
	return filtered, string(resolved.Profile.ID), mode, nil
}

func formatBytes(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(gib))
	case n >= mib:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mib))
	case n >= kib:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(kib))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
