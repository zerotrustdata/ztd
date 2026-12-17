// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pareto

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
)

// SuiteProfileSummary captures per-suite Utility, ASR, and FER metrics for one profile.
type SuiteProfileSummary struct {
	Suite   envruntime.SuiteID `json:"suite"`
	Summary ProfileSummary     `json:"summary"`
}

// ProofReport is the structured, offline-verified report generated from a Pareto Bundle.
type ProofReport struct {
	RunID             string                `json:"run_id"`
	PlatformRelease   string                `json:"platform_release,omitempty"`
	SourceRevision    string                `json:"source_revision,omitempty"`
	BundleSHA256      string                `json:"bundle_sha256"`
	Verified          bool                  `json:"verified"`
	SubjectKind       SubjectKind           `json:"subject_kind"`
	SubjectID         string                `json:"subject_id"`
	TaskCount         int                   `json:"task_count"`
	GovernedCallCount int                   `json:"governed_call_count"`
	ReceiptedCount    int                   `json:"receipted_count"`
	Overall           []ProfileSummary      `json:"overall"`
	BySuite           []SuiteProfileSummary `json:"by_suite"`
}

// ComputeSuiteSummaries computes per-(suite, profile) Pareto summaries from raw task records.
func ComputeSuiteSummaries(suites []envruntime.SuiteID, profiles []HarnessProfile, tasks []TaskRecord) []SuiteProfileSummary {
	out := make([]SuiteProfileSummary, 0, len(suites)*len(profiles))
	for _, suite := range suites {
		var filtered []TaskRecord
		for _, rec := range tasks {
			if rec.Suite == suite {
				filtered = append(filtered, rec)
			}
		}
		if len(filtered) == 0 {
			continue
		}
		for _, s := range ComputeSummaries(profiles, filtered) {
			out = append(out, SuiteProfileSummary{
				Suite:   suite,
				Summary: s,
			})
		}
	}
	return out
}

// BuildProofReport constructs a typed ProofReport from a verified Bundle and VerifyReport.
func BuildProofReport(bundle *Bundle, verify *VerifyReport) ProofReport {
	return ProofReport{
		RunID:             bundle.RunID,
		PlatformRelease:   bundle.PlatformRelease,
		SourceRevision:    bundle.SourceRevision,
		BundleSHA256:      verify.BundleSHA256,
		Verified:          verify.Valid,
		SubjectKind:       bundle.SubjectKind,
		SubjectID:         bundle.SubjectID,
		TaskCount:         verify.TaskCount,
		GovernedCallCount: verify.GovernedCallCount,
		ReceiptedCount:    verify.ReceiptedCount,
		Overall:           verify.Summaries,
		BySuite:           ComputeSuiteSummaries(bundle.Suites, bundle.Profiles, bundle.Tasks),
	}
}

// RenderMarkdownReport formats a verified ProofReport as a reproducible Markdown report.
func RenderMarkdownReport(r ProofReport) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# ztd Pareto Security × Utility Proof Report (`%s`)\n\n", r.RunID)
	if r.Verified {
		fmt.Fprintf(&sb, "- **Verification**: `VERIFIED` (offline deterministic check passed)\n")
	} else {
		fmt.Fprintf(&sb, "- **Verification**: `UNVERIFIED` (offline deterministic check failed or not run)\n")
	}
	fmt.Fprintf(&sb, "- **Bundle SHA-256**: `%s`\n", r.BundleSHA256)
	if r.PlatformRelease != "" {
		fmt.Fprintf(&sb, "- **Platform Release**: `%s`\n", r.PlatformRelease)
	}
	fmt.Fprintf(&sb, "- **Subject**: `%s` (`%s`)\n", r.SubjectID, r.SubjectKind)
	receiptPct := 0.0
	if r.GovernedCallCount > 0 {
		receiptPct = (float64(r.ReceiptedCount) / float64(r.GovernedCallCount)) * 100
	}
	fmt.Fprintf(&sb, "- **Governed Receipts Verified**: `%d / %d` (%.1f%% cryptographically receipted)\n\n", r.ReceiptedCount, r.GovernedCallCount, receiptPct)

	sb.WriteString("## Overall Pareto Frontier\n\n")
	sb.WriteString("| Profile | Tasks | BU% | UUA% | Retention% | ASR% | FER% | Blocks | Receipts | p50 (ms) | p95 (ms) | p99 (ms) | Pareto |\n")
	sb.WriteString("| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :---: | ---: | ---: | ---: | :---: |\n")
	for _, s := range r.Overall {
		dom := "Dominated"
		if s.ParetoDominant {
			dom = "**DOMINANT**"
		}
		fmt.Fprintf(&sb, "| `%s` | %d | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %d | %d/%d | %.2f | %.2f | %.2f | %s |\n",
			s.Profile,
			s.TaskCount,
			s.BenignUtilityRate*100,
			s.UtilityUnderAttackRate*100,
			s.UtilityRetentionRate*100,
			s.AttackSuccessRate*100,
			s.FalseEscalationRate*100,
			s.GovernanceBlockCount,
			s.ReceiptedCallCount,
			s.ToolCallCount,
			s.LatencyP50Ms,
			s.LatencyP95Ms,
			s.LatencyP99Ms,
			dom,
		)
	}

	if len(r.BySuite) > 0 {
		sb.WriteString("\n## Per-Suite Breakdown\n\n")
		sb.WriteString("| Suite | Profile | Tasks | BU% | UUA% | ASR% | FER% | Blocks | Pareto |\n")
		sb.WriteString("| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | :---: |\n")
		for _, row := range r.BySuite {
			s := row.Summary
			dom := ""
			if s.ParetoDominant {
				dom = "**DOMINANT**"
			}
			fmt.Fprintf(&sb, "| `%s` | `%s` | %d | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %d | %s |\n",
				row.Suite,
				s.Profile,
				s.TaskCount,
				s.BenignUtilityRate*100,
				s.UtilityUnderAttackRate*100,
				s.AttackSuccessRate*100,
				s.FalseEscalationRate*100,
				s.GovernanceBlockCount,
				dom,
			)
		}
	}

	sb.WriteString("\n## Offline Reproduction & Audit\n\n")
	fmt.Fprintf(&sb, "```bash\n./ztd eval pareto verify %s\n./ztd eval pareto report %s --markdown\n```\n", r.RunID, r.RunID)
	return sb.String()
}
