// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package compliancecmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/buildinfo"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/compliance/evidence"
	compliancereport "github.com/zerotrustdata/ztd/internal/services/compliance/report"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/vault"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
)

var sha256HexRegexp = regexp.MustCompile(`^[0-9a-f]{64}$`)

// releasePrepareDeps are the external facts and sub-commands release
// preparation composes. They are injected so tests exercise the sequence
// without git, the running executable, or a real clock.
type releasePrepareDeps struct {
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)
	runtimeVault   func(fs.RuntimeFileService) (*vault.Vault, func(), error)
	signingLoader  complianceReportSigningIdentityLoader
	binaryDigest   func() (string, error)
	gitRevision    func(ctx context.Context, repoRoot string) (string, error)
	newGenerateCmd func() *cobra.Command
	newExportCmd   func() *cobra.Command
	newVerifyCmd   func() *cobra.Command
	newProjectCmd  func() *cobra.Command
	random         io.Reader
	now            func() time.Time
}

// releasePrepareOptions are the operator-facing inputs to release preparation.
type releasePrepareOptions struct {
	projectRoot       string
	repoRoot          string
	workDir           string
	releaseDir        string
	databasePath      string
	reportID          string
	windowStart       string
	windowEnd         string
	windowSpan        time.Duration
	maxRows           int
	organization      string
	deploymentID      string
	binaryDigest      string
	buildIdentity     string
	sourceRevision    string
	signingMetadata   string
	signingPrivateKey string
	newKey            bool
	assessor          string
}

func complianceReleasePrepareCmdWithConfig(deps releasePrepareDeps) *cobra.Command {
	var opts releasePrepareOptions
	cmd := &cobra.Command{
		Use:   "release-prepare",
		Short: "Prepare, generate, verify, and project release compliance evidence",
		Long: `Prepare the compliance evidence for the release named by VERSION.

Run it with no flags from the repository root, after the release binary built
from the release HEAD has produced the runtime database under --project-root.
The first run needs --new-key to create the report-signing key; later runs
reuse it.

The command derives the protected assessment scope from VERSION, git, the
digest of the running ztd binary, and the assessment window; reads the runtime
database (or --db) read-only; exports the bounded operational evidence for that
window from it; builds the external report and source-evidence trust policies
from the report-signing identity and the signer keys actually present in the
exported evidence; generates a public signed bundle; verifies it offline
against those trust policies; and projects the verified bundle into
docs/release_notes/vX.Y.x/.

The trust policies record a first-party engineering assessment. They are
written outside the bundle and never confer external attestation. Generated
scope, trust policies, and the source export stay under --work-dir; the
report-signing private key is read from --signing-private-key (default: the
runtime secrets directory) and is never copied. The AI coding agent runs this
command; it does not commit or tag.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return runReleasePrepare(ctx, deps, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.projectRoot, "project-root", "", "Runtime root holding .ztd/data/ztd.db and receiving the bundle (defaults to cwd)")
	flags.StringVar(&opts.repoRoot, "repo-root", "", "Repository root holding VERSION and docs/release_notes (defaults to cwd)")
	flags.StringVar(&opts.workDir, "work-dir", "", "Directory for the scope, trust policies, and source export (defaults to <project-root>/release-evidence/<version>)")
	flags.StringVar(&opts.releaseDir, "release-dir", "", "Release notes directory receiving the projections (defaults to <repo-root>/docs/release_notes/vX.Y.x)")
	flags.StringVar(&opts.databasePath, "db", "", "Runtime ztd.db to assess read-only (defaults to the database under --project-root)")
	flags.StringVar(&opts.reportID, "report-id", "", "Immutable report bundle ID (defaults to <version>-gateway-operational-public)")
	flags.StringVar(&opts.windowStart, "window-start", "", "Assessment window start, RFC 3339 (set with --window-end, or omit both to end the window at the newest ledger commitment)")
	flags.StringVar(&opts.windowEnd, "window-end", "", "Assessment window end, RFC 3339 (set with --window-start, or omit both to end the window at the newest ledger commitment)")
	flags.DurationVar(&opts.windowSpan, "window-span", constants.ComplianceReleaseDefaultWindowSpan, "Window length used when the window is selected automatically")
	flags.IntVar(&opts.maxRows, "max-rows", constants.ComplianceOperationalExportDefaultMaxRows, "Maximum receipts and commitments to export")
	flags.StringVar(&opts.organization, "organization", constants.ComplianceReleaseDefaultOrganization, "Organization recorded in the assessment scope")
	flags.StringVar(&opts.deploymentID, "deployment-id", "", "Deployment recorded in the assessment scope (defaults to "+constants.ComplianceReleaseDeploymentIDPrefix+"<window date>)")
	flags.StringVar(&opts.binaryDigest, "binary-digest", "", "SHA-256 digest of the assessed ztd binary (defaults to the running executable)")
	flags.StringVar(&opts.buildIdentity, "build-identity", "", "Build identity SHA-256 digest (defaults to the binary digest)")
	flags.StringVar(&opts.sourceRevision, "source-revision", "", "Source revision (defaults to git HEAD of --repo-root)")
	flags.StringVar(&opts.signingMetadata, "signing-metadata", "", "Path to canonical report signing-key metadata (defaults to the runtime secrets directory; set with --signing-private-key)")
	flags.StringVar(&opts.signingPrivateKey, "signing-private-key", "", "Path to hex-encoded ML-DSA-65 report private key seed (defaults to the runtime secrets directory; set with --signing-metadata)")
	flags.BoolVar(&opts.newKey, "new-key", false, "Generate the report-signing key at the signing key paths; refuses to overwrite")
	flags.StringVar(&opts.assessor, "assessor", constants.ComplianceReleaseDefaultAssessor, "Assessor identity recorded in the first-party trust policies")
	return cmd
}

// releasePrepareContext is the resolved, validated state shared by the
// preparation steps.
type releasePrepareContext struct {
	version     string
	repoRoot    string
	projectRoot string
	workDir     string
	releaseDir  string
	reportID    string
	scopePath   string
	reportTrust string
	sourceTrust string
	exportDir   string
	bundleDir   string
	windowStart time.Time
	windowEnd   time.Time
}

func runReleasePrepare(ctx context.Context, deps releasePrepareDeps, opts releasePrepareOptions, stdout, stderr io.Writer) error {
	if opts.maxRows <= 0 || opts.windowSpan <= 0 {
		return fmt.Errorf("%w: --max-rows and --window-span must be positive", constants.ErrValidationFailed)
	}
	now := deps.now().UTC()
	prepared, err := resolveReleasePaths(opts)
	if err != nil {
		return err
	}
	fileSvc, err := deps.fileSvcFactory(prepared.projectRoot, slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}
	if err := refusePreparedRelease(ctx, fileSvc, prepared); err != nil {
		return err
	}
	encryptionVault, vaultCleanup, err := deps.runtimeVault(fileSvc)
	if err != nil {
		return fmt.Errorf("release-prepare: open runtime vault: %w", err)
	}
	defer vaultCleanup()
	signingKeys, err := resolveSigningKeyPaths(ctx, &opts, fileSvc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(prepared.workDir, constants.PermDirPrivate); err != nil {
		return fmt.Errorf("%w: create release work directory: %w", constants.ErrDirCreateFailed, err)
	}
	dbPath := opts.databasePath
	if dbPath == "" {
		dbPath = fileSvc.Resolve(constants.CanonicalDBRelPath)
	}
	if err := resolveReleaseWindow(ctx, dbPath, encryptionVault, opts, prepared); err != nil {
		return err
	}
	if err := resolveReleaseIdentity(ctx, deps, &opts, prepared); err != nil {
		return err
	}
	if opts.newKey {
		if err := writeNewReleaseSigningKey(ctx, deps.random, opts, signingKeys, prepared.version, now); err != nil {
			return err
		}
	}
	identity, err := deps.signingLoader(ctx, signingKeys, opts.signingMetadata, opts.signingPrivateKey)
	if err != nil {
		return err
	}
	if err := requireSigningKeyValidAt(identity, now); err != nil {
		return err
	}

	scope, err := compliancereport.BuildReleaseAssessmentScope(compliancereport.ReleaseScopeRequest{
		ScopeID:        prepared.scopeID(),
		OrganizationID: opts.organization,
		DeploymentID:   opts.deploymentID,
		ProductVersion: prepared.version,
		BuildIdentity:  opts.buildIdentity,
		SourceRevision: opts.sourceRevision,
		BinaryDigest:   opts.binaryDigest,
		GatewayVersion: prepared.version,
		WindowStart:    prepared.windowStart,
		WindowEnd:      prepared.windowEnd,
	})
	if err != nil {
		return err
	}
	if err := writeCanonicalReleaseInput(prepared.scopePath, scope); err != nil {
		return err
	}
	inventory, snapshot, err := exportOperationalEvidence(ctx, dbPath, encryptionVault, scope, prepared.exportDir, opts.maxRows)
	if err != nil {
		return err
	}
	if inventory.ReceiptCount == 0 || inventory.CommitmentCount == 0 {
		return fmt.Errorf("%w: assessment window %s to %s holds %d receipts and %d commitments; select a window with governed activity", constants.ErrValidationFailed, prepared.windowStart.Format(time.RFC3339Nano), prepared.windowEnd.Format(time.RFC3339Nano), inventory.ReceiptCount, inventory.CommitmentCount)
	}
	signerKeyIDs, err := compliancereport.CollectOperationalSignerKeys(snapshot)
	if err != nil {
		return err
	}
	signerPublicKeys, err := resolveReleaseSignerPublicKeys(ctx, fileSvc, dbPath, signerKeyIDs)
	if err != nil {
		return err
	}
	trust := compliancereport.ReleaseTrustRequest{
		AssessmentID:     prepared.version + constants.ComplianceReleaseAssessmentIDSuffix,
		AssessorIdentity: opts.assessor,
		ScopeID:          scope.GetScopeId(),
		AssessedAt:       prepared.windowEnd,
	}
	reportTrustRequest := trust
	reportTrustRequest.PolicyID = prepared.version + constants.ComplianceReleaseReportPolicyIDSuffix
	reportTrust, err := compliancereport.BuildReleaseReportTrustPolicy(reportTrustRequest, identity)
	if err != nil {
		return err
	}
	evidenceTrustRequest := trust
	evidenceTrustRequest.PolicyID = prepared.version + constants.ComplianceReleaseEvidencePolicyIDSuffix
	evidenceTrust, err := compliancereport.BuildReleaseEvidenceTrustPolicy(evidenceTrustRequest, signerPublicKeys)
	if err != nil {
		return err
	}
	if err := writeCanonicalReleaseInput(prepared.reportTrust, reportTrust); err != nil {
		return err
	}
	if err := writeCanonicalReleaseInput(prepared.sourceTrust, evidenceTrust); err != nil {
		return err
	}

	if _, err := runComplianceSubcommand(ctx, deps.newGenerateCmd(), []string{
		"--project-root", prepared.projectRoot,
		"--scope", prepared.scopePath,
		"--source", prepared.exportDir,
		"--report-id", prepared.reportID,
		"--profile", constants.ComplianceBundleProfilePublic,
		"--signing-metadata", opts.signingMetadata,
		"--signing-private-key", opts.signingPrivateKey,
		"--evidence-trust", prepared.sourceTrust,
	}); err != nil {
		return fmt.Errorf("release-prepare: generate bundle: %w", err)
	}
	exported, err := runComplianceSubcommand(ctx, deps.newExportCmd(), []string{
		"--project-root", prepared.projectRoot,
		"--report-id", prepared.reportID,
		"--out", prepared.bundleDir,
	})
	if err != nil {
		return fmt.Errorf("release-prepare: export bundle: %w", err)
	}
	bundle := strings.TrimSpace(exported)
	verified, err := runComplianceSubcommand(ctx, deps.newVerifyCmd(), []string{
		bundle,
		"--trust-policy", prepared.reportTrust,
		"--evidence-trust", prepared.sourceTrust,
	})
	if err != nil {
		return fmt.Errorf("release-prepare: verify bundle: %w", err)
	}
	report := &compliancev1.ComplianceVerificationReport{}
	if err := compliancev1.UnmarshalCanonical([]byte(strings.TrimSpace(verified)), report); err != nil {
		return fmt.Errorf("%w: decode verification report: %w", constants.ErrReportVerificationFailed, err)
	}
	if !report.GetValid() || len(report.GetFailures()) != 0 {
		return fmt.Errorf("%w: verification reported %d failures", constants.ErrReportVerificationFailed, len(report.GetFailures()))
	}
	projected, err := runComplianceSubcommand(ctx, deps.newProjectCmd(), []string{
		bundle,
		"--trust-policy", prepared.reportTrust,
		"--evidence-trust", prepared.sourceTrust,
		"--out", prepared.releaseDir,
	})
	if err != nil {
		return fmt.Errorf("release-prepare: project release evidence: %w", err)
	}

	if _, err := fmt.Fprint(stdout, projected); err != nil {
		return fmt.Errorf("release-prepare: write projection paths: %w", err)
	}
	if _, err := fmt.Fprintf(stdout, "%s\n", releasePrepareSummary(prepared, scope, inventory, signerKeyIDs, bundle, report)); err != nil {
		return fmt.Errorf("release-prepare: write summary: %w", err)
	}
	if _, err := fmt.Fprintf(stderr, "note: source revision %s is the git HEAD of the release branch; uncommitted release changes are not part of the recorded revision\n", opts.sourceRevision); err != nil {
		return fmt.Errorf("release-prepare: write note: %w", err)
	}
	return nil
}

func (c *releasePrepareContext) scopeID() string {
	return constants.ComplianceReleaseScopeIDPrefix + c.windowEnd.Format(constants.ComplianceReleaseScopeDateLayout)
}

// resolveReleasePaths reads VERSION and resolves the directory layout. It does
// not touch the runtime database or create anything.
func resolveReleasePaths(opts releasePrepareOptions) (*releasePrepareContext, error) {
	repoRoot, err := absoluteOrWorkingDir(opts.repoRoot)
	if err != nil {
		return nil, err
	}
	projectRoot, err := absoluteOrWorkingDir(opts.projectRoot)
	if err != nil {
		return nil, err
	}
	versionBody, err := os.ReadFile(filepath.Join(repoRoot, constants.ComplianceReleaseVersionFilename))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", constants.ErrValidationFailed, constants.ComplianceReleaseVersionFilename, err)
	}
	version := strings.TrimSpace(string(versionBody))
	if err := validateReleaseVersion(version); err != nil {
		return nil, err
	}
	prepared := &releasePrepareContext{version: version, repoRoot: repoRoot, projectRoot: projectRoot}
	prepared.workDir = opts.workDir
	if prepared.workDir == "" {
		prepared.workDir = filepath.Join(projectRoot, constants.ComplianceReleaseWorkDirname, version)
	}
	prepared.releaseDir = opts.releaseDir
	if prepared.releaseDir == "" {
		minor := version[:strings.LastIndex(version, ".")]
		prepared.releaseDir = filepath.Join(repoRoot, "docs", "release_notes", minor+".x")
	}
	prepared.reportID = opts.reportID
	if prepared.reportID == "" {
		prepared.reportID = version + constants.ComplianceReleaseReportIDSuffix
	}
	prepared.scopePath = filepath.Join(prepared.workDir, constants.ComplianceReleaseScopeFilename)
	prepared.reportTrust = filepath.Join(prepared.workDir, constants.ComplianceReleaseReportTrustFilename)
	prepared.sourceTrust = filepath.Join(prepared.workDir, constants.ComplianceReleaseEvidenceTrustFilename)
	prepared.exportDir = filepath.Join(prepared.workDir, constants.ComplianceReleaseExportDirname)
	prepared.bundleDir = filepath.Join(prepared.workDir, constants.ComplianceReleaseBundleDirname)
	return prepared, nil
}

// refusePreparedRelease stops a rerun before it writes anything: generate
// never replaces a persisted report and export never replaces a disclosed
// bundle, so a second run for the same report ID or work directory would
// otherwise fail only after rewriting the scope, trust policies and source
// export.
func refusePreparedRelease(ctx context.Context, fileSvc fs.RuntimeFileService, prepared *releasePrepareContext) error {
	if _, err := os.Lstat(prepared.bundleDir); err == nil {
		return fmt.Errorf("%w: release evidence for %s was already exported to %s; remove it or pass --work-dir", constants.ErrValidationFailed, prepared.version, prepared.bundleDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: inspect %s: %w", constants.ErrValidationFailed, prepared.bundleDir, err)
	}
	persisted := path.Join(constants.ComplianceBundlesDirname, prepared.reportID)
	exists, err := fileSvc.FileExists(ctx, persisted)
	if err != nil {
		return fmt.Errorf("%w: inspect persisted report %s: %w", constants.ErrValidationFailed, prepared.reportID, err)
	}
	if exists {
		return fmt.Errorf("%w: report %s is already persisted at %s; pass --report-id", constants.ErrValidationFailed, prepared.reportID, fileSvc.Resolve(persisted))
	}
	return nil
}

func absoluteOrWorkingDir(path string) (string, error) {
	if path == "" {
		working, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("release-prepare: get working directory: %w", err)
		}
		return working, nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("release-prepare: resolve %s: %w", path, err)
	}
	return absolute, nil
}

// resolveReleaseWindow fixes the assessment window from explicit flags or, when
// both are absent, from the newest commitment in the runtime ledger. The vault
// is required only by the content readers; the newest commitment time is read
// from the plaintext committed_at column.
func resolveReleaseWindow(ctx context.Context, dbPath string, encryptionVault *vault.Vault, opts releasePrepareOptions, prepared *releasePrepareContext) error {
	switch {
	case opts.windowStart == "" && opts.windowEnd == "":
		reader, err := storage.OpenReadOnlyOperationalEvidence(dbPath, encryptionVault, slog.Default())
		if err != nil {
			return err
		}
		end, windowErr := reader.LatestCommitmentAt(ctx)
		if closeErr := reader.Close(); windowErr == nil && closeErr != nil {
			windowErr = fmt.Errorf("release-prepare: close runtime database: %w", closeErr)
		}
		if windowErr != nil {
			return windowErr
		}
		prepared.windowStart, prepared.windowEnd = end.Add(-opts.windowSpan), end
	case opts.windowStart != "" && opts.windowEnd != "":
		start, err := time.Parse(time.RFC3339Nano, opts.windowStart)
		if err != nil {
			return fmt.Errorf("%w: --window-start must be RFC 3339: %w", constants.ErrValidationFailed, err)
		}
		end, err := time.Parse(time.RFC3339Nano, opts.windowEnd)
		if err != nil {
			return fmt.Errorf("%w: --window-end must be RFC 3339: %w", constants.ErrValidationFailed, err)
		}
		prepared.windowStart, prepared.windowEnd = start.UTC(), end.UTC()
	default:
		return fmt.Errorf("%w: --window-start and --window-end must be set together", constants.ErrValidationFailed)
	}
	if !prepared.windowStart.Before(prepared.windowEnd) {
		return fmt.Errorf("%w: assessment window must have a start before its end", constants.ErrValidationFailed)
	}
	return nil
}

// resolveReleaseIdentity fills the build facts the operator did not supply from
// the running executable and git.
func resolveReleaseIdentity(ctx context.Context, deps releasePrepareDeps, opts *releasePrepareOptions, prepared *releasePrepareContext) error {
	if opts.binaryDigest == "" {
		digest, err := deps.binaryDigest()
		if err != nil {
			return err
		}
		opts.binaryDigest = digest
	}
	if !sha256HexRegexp.MatchString(opts.binaryDigest) {
		return fmt.Errorf("%w: binary digest must be lowercase SHA-256 hex", constants.ErrValidationFailed)
	}
	if opts.buildIdentity == "" {
		opts.buildIdentity = opts.binaryDigest
	}
	if !sha256HexRegexp.MatchString(opts.buildIdentity) {
		return fmt.Errorf("%w: build identity must be lowercase SHA-256 hex", constants.ErrValidationFailed)
	}
	if opts.sourceRevision == "" {
		revision, err := deps.gitRevision(ctx, prepared.repoRoot)
		if err != nil {
			return err
		}
		opts.sourceRevision = revision
	}
	if opts.deploymentID == "" {
		opts.deploymentID = constants.ComplianceReleaseDeploymentIDPrefix + prepared.windowEnd.Format(constants.ComplianceReleaseScopeDateLayout)
	}
	return nil
}

// resolveSigningKeyPaths fills the report-signing key paths from the runtime
// secrets directory when neither flag is set, and rejects a lone path. Without
// --new-key both files must already exist, so a missing key is reported with
// the command that creates it instead of a bare open error.
func resolveSigningKeyPaths(ctx context.Context, opts *releasePrepareOptions, fileSvc fs.RuntimeFileService) (signingKeyLocation, error) {
	opts.signingMetadata = strings.TrimSpace(opts.signingMetadata)
	opts.signingPrivateKey = strings.TrimSpace(opts.signingPrivateKey)
	var location signingKeyLocation
	switch {
	case opts.signingMetadata == "" && opts.signingPrivateKey == "":
		location = signingKeyLocation{
			fileSvc:     fileSvc,
			metadataRel: filepath.Join(constants.SecretsDirname, constants.ComplianceReleaseSigningMetadataFilename),
			privateRel:  filepath.Join(constants.SecretsDirname, constants.ComplianceReleaseSigningPrivateFilename),
		}
		opts.signingMetadata = fileSvc.Resolve(location.metadataRel)
		opts.signingPrivateKey = fileSvc.Resolve(location.privateRel)
	case opts.signingMetadata == "" || opts.signingPrivateKey == "":
		return location, fmt.Errorf("%w: set --signing-metadata and --signing-private-key together, or neither to use the runtime secrets directory", constants.ErrValidationFailed)
	}
	if opts.newKey {
		return location, nil
	}
	for _, target := range []struct{ path, rel string }{{opts.signingMetadata, location.metadataRel}, {opts.signingPrivateKey, location.privateRel}} {
		exists, err := location.exists(ctx, target.path, target.rel)
		if err != nil {
			return location, fmt.Errorf("release-prepare: inspect signing key file %s: %w", target.path, err)
		}
		if !exists {
			return location, fmt.Errorf("%w: report signing key file %s does not exist; run once with --new-key to create it", constants.ErrValidationFailed, target.path)
		}
	}
	return location, nil
}

// signingKeyLocation says where the report-signing key files live. The default
// runtime secrets location is read, written, and inspected only through fileSvc,
// using the runtime-relative paths. Explicit user paths leave fileSvc nil and use
// raw os on the absolute path, because they sit outside the runtime root. The
// zero value therefore means explicit paths.
type signingKeyLocation struct {
	fileSvc     fs.RuntimeFileService
	metadataRel string
	privateRel  string
}

func (l signingKeyLocation) read(ctx context.Context, path, rel string) ([]byte, error) {
	if l.fileSvc == nil {
		return readComplianceReportInputFile(path)
	}
	body, err := l.fileSvc.ReadFile(ctx, rel)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > constants.ComplianceBundleMaxArtifactBytes {
		return nil, constants.ErrEvidenceArtifactTooLarge
	}
	return body, nil
}

func (l signingKeyLocation) exists(ctx context.Context, path, rel string) (bool, error) {
	if l.fileSvc != nil {
		return l.fileSvc.FileExists(ctx, rel)
	}
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func (l signingKeyLocation) makeDir(ctx context.Context, path, rel string) error {
	if l.fileSvc != nil {
		return l.fileSvc.MkdirAll(ctx, filepath.Dir(rel), constants.PermDirPrivate)
	}
	return os.MkdirAll(filepath.Dir(path), constants.PermDirPrivate)
}

func (l signingKeyLocation) write(ctx context.Context, path, rel string, body []byte) error {
	if l.fileSvc != nil {
		return l.fileSvc.WriteFile(ctx, rel, body, constants.PermFilePrivate)
	}
	return os.WriteFile(path, body, constants.PermFilePrivate)
}

// writeNewReleaseSigningKey creates the report-signing key. It refuses to
// overwrite an existing key so a release cannot silently rotate its identity.
func writeNewReleaseSigningKey(ctx context.Context, random io.Reader, opts releasePrepareOptions, location signingKeyLocation, version string, now time.Time) error {
	for _, target := range []struct{ path, rel string }{{opts.signingMetadata, location.metadataRel}, {opts.signingPrivateKey, location.privateRel}} {
		exists, err := location.exists(ctx, target.path, target.rel)
		if err != nil {
			return fmt.Errorf("release-prepare: inspect signing key file %s: %w", target.path, err)
		}
		if exists {
			return fmt.Errorf("%w: refusing to overwrite existing signing key file %s", constants.ErrValidationFailed, target.path)
		}
		if err := location.makeDir(ctx, target.path, target.rel); err != nil {
			return fmt.Errorf("%w: create signing key directory: %w", constants.ErrDirCreateFailed, err)
		}
	}
	metadata, privateKey, err := compliancereport.GenerateReportSigningKey(random, version+constants.ComplianceReleaseSigningKeyIDSuffix, now, constants.ComplianceReleaseNewKeyLifetime)
	if err != nil {
		return err
	}
	metadataBody, err := marshalReleaseInput(opts.signingMetadata, metadata)
	if err != nil {
		return err
	}
	if err := location.write(ctx, opts.signingMetadata, location.metadataRel, metadataBody); err != nil {
		return fmt.Errorf("%w: write %s: %w", constants.ErrFileWriteFailed, opts.signingMetadata, err)
	}
	if err := location.write(ctx, opts.signingPrivateKey, location.privateRel, []byte(privateKey+"\n")); err != nil {
		return fmt.Errorf("%w: write signing key: %w", constants.ErrFileWriteFailed, err)
	}
	return nil
}

func requireSigningKeyValidAt(identity *compliancereport.ComplianceReportSigningIdentity, at time.Time) error {
	metadata := identity.Metadata()
	if metadata == nil || at.Before(metadata.GetCreatedAt().AsTime()) || at.After(metadata.GetExpiresAt().AsTime()) {
		return fmt.Errorf("%w: report signing key is outside its validity interval; pass --new-key with new key paths", constants.ErrReportSignatureFailed)
	}
	return nil
}

func marshalReleaseInput(path string, message proto.Message) ([]byte, error) {
	body, err := compliancev1.MarshalCanonical(message)
	if err != nil {
		return nil, fmt.Errorf("release-prepare: canonicalize %s: %w", filepath.Base(path), err)
	}
	return body, nil
}

func writeCanonicalReleaseInput(path string, message proto.Message) error {
	body, err := marshalReleaseInput(path, message)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, body, constants.PermFilePrivate); err != nil {
		return fmt.Errorf("%w: write %s: %w", constants.ErrFileWriteFailed, path, err)
	}
	return nil
}

// runComplianceSubcommand executes an existing compliance command in process
// and returns its standard output. Failures keep the command's own error.
func runComplianceSubcommand(ctx context.Context, cmd *cobra.Command, args []string) (string, error) {
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	if err := cmd.ExecuteContext(ctx); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

func releasePrepareSummary(prepared *releasePrepareContext, scope *compliancev1.AssessmentScope, inventory *evidence.OperationalSourceInventory, signerKeys []string, bundle string, report *compliancev1.ComplianceVerificationReport) string {
	return fmt.Sprintf(`release evidence prepared for %s
  scope:        %s (window %s to %s, %d receipts, %d commitments, %d source signer keys)
  bundle:       %s
  verification: %s@%s valid=%t failures=%d checksum root %s
  work dir:     %s`,
		prepared.version, scope.GetScopeId(), prepared.windowStart.Format(time.RFC3339Nano), prepared.windowEnd.Format(time.RFC3339Nano), inventory.ReceiptCount, inventory.CommitmentCount, len(signerKeys),
		bundle, report.GetVerifierId(), report.GetVerifierVersion(), report.GetValid(), len(report.GetFailures()), report.GetReproducedChecksumRoot(), prepared.workDir)
}

// resolveReleaseSignerPublicKeys resolves each observed signer key ID to its
// lowercase hex ML-DSA-65 public key from the runtime's exported PKI public
// keys and enrolled operator records. Any unresolved key fails closed.
func resolveReleaseSignerPublicKeys(ctx context.Context, fileSvc fs.RuntimeFileService, dbPath string, keyIDs []string) ([]string, error) {
	byID := make(map[string]string)
	register := func(pubHex string) {
		pubHex = strings.TrimSpace(strings.ToLower(pubHex))
		pub, err := pqcrypto.ParsePublicKeyHex(pubHex)
		if err != nil {
			return
		}
		byID[pqcrypto.KeyID(pub)] = pqcrypto.EncodePublicKeyHex(pub)
	}
	if fileSvc != nil {
		for _, filename := range []string{constants.ActuatorPubJSONFilename, constants.AuditorPubJSONFilename} {
			raw, err := fileSvc.ReadFile(ctx, filepath.Join(constants.PkiDirname, filename))
			if err != nil {
				continue
			}
			var exported models.ActuatorPublicKeyExport
			if err := json.Unmarshal(raw, &exported); err == nil {
				register(exported.PublicKey)
			}
		}
	}
	if dbPath != "" {
		if db, err := sqliteutil.OpenReadOnlyDB(sqliteutil.DBConfig{Path: dbPath}, slog.Default()); err == nil {
			defer db.Close()
			if rows, qErr := db.QueryWithRetry(ctx, "SELECT data FROM documents WHERE collection = ?", constants.CollectionOperators); qErr == nil {
				defer rows.Close()
				for rows.Next() {
					var raw string
					if scanErr := rows.Scan(&raw); scanErr != nil {
						continue
					}
					var doc struct {
						ActuatorPublicKey string `json:"actuator_public_key"`
						AuditorPublicKey  string `json:"auditor_public_key"`
					}
					if err := json.Unmarshal([]byte(raw), &doc); err == nil {
						register(doc.ActuatorPublicKey)
						register(doc.AuditorPublicKey)
					}
				}
			}
		}
	}
	out := make([]string, 0, len(keyIDs))
	for _, id := range keyIDs {
		pubHex, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w: source signer key %q not found in runtime public keys or operator bindings", constants.ErrEvidenceTrustNotAssessed, id)
		}
		out = append(out, pubHex)
	}
	return out, nil
}

// defaultBinaryDigest hashes the executable running this command, the native
// build identity of the assessed ztd binary.
func defaultBinaryDigest() (string, error) {
	digest, err := buildinfo.RunningBinaryDigest()
	if err != nil {
		return "", fmt.Errorf("%w: hash running ztd binary: %w", constants.ErrValidationFailed, err)
	}
	return digest, nil
}

// defaultGitRevision reads the checked-out commit of the repository.
func defaultGitRevision(ctx context.Context, repoRoot string) (string, error) {
	output, err := exec.CommandContext(ctx, constants.ComplianceReleaseGitExecutable, "-C", repoRoot, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("%w: read git revision of %s: %w", constants.ErrValidationFailed, repoRoot, err)
	}
	revision := strings.TrimSpace(string(output))
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fmt.Errorf("%w: git revision %q is not hex", constants.ErrValidationFailed, revision)
	}
	return revision, nil
}

func newReleasePrepareDeps() releasePrepareDeps {
	return releasePrepareDeps{
		fileSvcFactory: shared.NewFileSvc,
		runtimeVault: func(fileSvc fs.RuntimeFileService) (*vault.Vault, func(), error) {
			return openRuntimeVault(fileSvc, keystore.Options{})
		},
		signingLoader: loadComplianceReportSigningIdentity,
		binaryDigest:  defaultBinaryDigest,
		gitRevision:   defaultGitRevision,
		newGenerateCmd: func() *cobra.Command {
			return complianceReportGenerateCmdWithConfig(shared.NewEvidenceFileSvc, loadComplianceReportSigningIdentity, time.Now)
		},
		newExportCmd: func() *cobra.Command {
			return complianceReportExportCmdWithConfig(shared.NewEvidenceFileSvc)
		},
		newVerifyCmd: func() *cobra.Command {
			return complianceReportVerifyCmdWithConfig(loadComplianceReportBundleInput, compliancereport.VerifyComplianceReportBundle, time.Now)
		},
		newProjectCmd: func() *cobra.Command {
			return complianceReleaseEvidenceProjectionCmdWithConfig(loadComplianceReportBundleInput, compliancereport.VerifyComplianceReportBundle, time.Now)
		},
		random: rand.Reader,
		now:    time.Now,
	}
}
