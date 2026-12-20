// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/gwremote"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const (
	rolloutSmokeCampaignSuffix  = "-smoke"
	rolloutProviderFailureLimit = 3
)

type rolloutRunResult struct {
	Planned   int                 `json:"planned"`
	Succeeded int                 `json:"succeeded"`
	Failed    int                 `json:"failed"`
	Failures  []rolloutRunFailure `json:"failures,omitempty"`
	Runs      []rolloutRunSuccess `json:"runs,omitempty"`
}

type rolloutRunFailure struct {
	VariantID string `json:"variant_id"`
	Tag       string `json:"served_model_tag"`
	Error     string `json:"error"`
}

type rolloutRunSuccess struct {
	VariantID string `json:"variant_id"`
	Tag       string `json:"served_model_tag"`
	// CampaignID is the campaign the run executed under, which differs from the
	// queue entry's when the catalog changed after that campaign was frozen.
	CampaignID string `json:"campaign_id,omitempty"`
	RunID      string `json:"run_id"`
	Gate       string `json:"gate"`
}

const (
	rolloutGateSmoke = "smoke"
	rolloutGateFull  = "full"
)

type rolloutRunOptions struct {
	PendingOnly        bool
	CampaignIDs        []string
	Until              int
	SkipVerified       bool
	DryRun             bool
	GateSmoke          bool
	PromoteOnPass      bool
	MirrorBootstrapURL string
	// Publish projects every gate run to the public mirror. Strict witness
	// verification runs either way; only a publishing batch preflights the
	// mirror.
	Publish bool
}

func rolloutRunCmd(deps nativeEvalDeps) *cobra.Command {
	return rolloutExecuteCmd(deps, false)
}

func rolloutResumeCmd(deps nativeEvalDeps) *cobra.Command {
	return rolloutExecuteCmd(deps, true)
}

func rolloutExecuteCmd(deps nativeEvalDeps, pendingOnly bool) *cobra.Command {
	opts := rolloutRunOptions{SkipVerified: !pendingOnly, PendingOnly: pendingOnly}
	named := namedRolloutOptions{Resume: pendingOnly, Repeat: 1}
	action := "run"
	if pendingOnly {
		action = "resume"
	}
	cmd := &cobra.Command{
		Use:   "run [name]",
		Short: "Run a named campaign sequence, or qualify queued models",
		Long: `With a name, start a fresh execution of that saved rollout in its defined
campaign order. Each campaign runs to completion with strict witness verification
before the next starts. Existing campaign suites, lanes, and conditions are
preserved. --repeat repeats the entire sequence; --until limits the number of
campaigns attempted in this invocation. --data-operators pins every
campaign's harness roster, so an Operator deployed during one campaign
(fleet-deploy-then-use) never joins a later campaign's roster. Use rollout resume <name> to continue
without repeating successful steps. Every execution retains its own progress and
run references. --dry-run validates and previews without writing or executing.

Every rollout run publishes to the public mirror by default. --publish=false
keeps the runs private: strict witness verification still runs against local
evidence, and the queue skips its mirror preflight. Publish a private run
later with ztd eval runs publish <run-id>.

Without a name, qualify each selected queue entry: freeze a single-model campaign over the
built-in suite, run every model-role assignment through the governed Inference
and Data Operators, and verify the run with provider observation and model
provenance required. A verified run marks the entry verified; a failed entry is
marked failed and the batch continues. Failed entries require 'rollout retry'
before another run selects them. Three consecutive provider failures that served
no model output (generation_failed or model_load_failed) stop that model's run,
preserving its evidence and leaving remaining assignments queued. A run in which
the provider failed every
assignment, as when it rejects tool declarations for the model, fails. Stopping
a run (Ctrl-C or 'ztd eval runs cancel') ends the batch and leaves its entry
pending. The batch holds the queue lock, so 'rollout add', 'remove', 'retry',
'skip', and a second batch fail until it ends.

--gate-smoke screens each model first with a fast smoke campaign
(<campaign>-smoke). A smoke pass does not verify the entry; add
--promote-on-pass to follow it with the full run.

Examples:
  ztd eval rollout run nightly
  ztd eval rollout run compare --repeat 3
  ztd eval rollout run nightly --until 2
  ztd eval rollout run nightly --publish=false
  ztd eval rollout run fleet --data-operators op-a,op-b,op-c
  ztd eval rollout run --until 1
  ztd eval rollout run --gate-smoke --promote-on-pass
  ztd eval rollout run --dry-run
  ztd eval rollout run --skip-verified=false`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Until < 0 {
				return fmt.Errorf("evaluation: rollout %s: --until must not be negative: %w", action, constants.ErrEvaluationFlagsInvalid)
			}
			if opts.PromoteOnPass && !opts.GateSmoke {
				return fmt.Errorf("evaluation: rollout %s: --promote-on-pass requires --gate-smoke: %w", action, constants.ErrEvaluationFlagsInvalid)
			}
			if !opts.Publish && cmd.Flags().Changed("mirror-bootstrap-url") {
				return fmt.Errorf("evaluation: rollout %s: --mirror-bootstrap-url requires --publish: %w", action, constants.ErrEvaluationFlagsInvalid)
			}
			if len(args) == 1 {
				_, files, err := nativeEvalEnvironment(cmd, deps)
				if err != nil {
					return err
				}
				// Resume also accepts pending queue campaign IDs. A saved named
				// definition takes precedence when the single argument names one.
				_, lookupErr := evaluation.LoadNamedRollout(cmd.Context(), files, args[0])
				if !pendingOnly || !errors.Is(lookupErr, constants.ErrNotFound) {
					if lookupErr != nil {
						return lookupErr
					}
					for _, flag := range []string{"gate-smoke", "promote-on-pass", "skip-verified", "mirror-bootstrap-url"} {
						if cmd.Flags().Changed(flag) {
							return fmt.Errorf("evaluation: --%s applies only to the model qualification queue: %w", flag, constants.ErrEvaluationFlagsInvalid)
						}
					}
					named.DryRun, named.Until = opts.DryRun, opts.Until
					return runNamedRollout(cmd, deps, files, args[0], named, productionNamedRolloutRunner(deps, files, named.DataOperators, opts.Publish))
				}
			}
			for _, flag := range []string{"repeat", "data-operators"} {
				if cmd.Flags().Changed(flag) {
					return fmt.Errorf("evaluation: --%s requires a named rollout: %w", flag, constants.ErrEvaluationFlagsInvalid)
				}
			}
			opts.CampaignIDs = args
			return runRollout(cmd, deps, opts)
		},
	}
	if pendingOnly {
		cmd.Use = "resume [name | campaign...]"
		cmd.Short = "Resume a named rollout or pending queue campaigns"
		cmd.Long = `With a saved rollout name, continue its latest execution in the original
sequence order, skipping successful steps. Stopped steps resume their existing
run; failed steps start a new run and retain earlier attempts. A definition
update affects fresh executions only. --until limits campaigns attempted in this
invocation.

Otherwise continue qualification of pending campaigns in rollout queue order. With no
arguments, select every pending campaign; otherwise select the named campaign
IDs. Each selected campaign starts a fresh strict-witness run through the
governed Inference and Data Operators. Existing run evidence is retained.
Failed, skipped, and verified entries are excluded, even if verification is
stale. An explicitly named campaign must be pending in the rollout queue.

The batch holds the rollout queue lock and stops when interrupted, leaving
the current entry pending. Smoke screening, promotion, and --publish work as in
rollout run; --publish applies to this invocation, so a stopped run resumed
with --publish=false publishes nothing further.

Examples:
  ztd eval rollout resume nightly
  ztd eval rollout resume
  ztd eval rollout resume eval-init-qwen3-4b
  ztd eval rollout resume --until 1
  ztd eval rollout resume --dry-run
  ztd eval rollout resume --gate-smoke --promote-on-pass`
		cmd.Args = cobra.ArbitraryArgs
	} else {
		cmd.Flags().BoolVar(&opts.SkipVerified, "skip-verified", true, "Skip queue entries already verified on the current scenario catalog")
	}
	if !pendingOnly {
		cmd.Flags().IntVar(&named.Repeat, "repeat", 1, "For a named rollout, repeat the entire campaign sequence this many times")
	}
	cmd.Flags().StringSliceVar(&named.DataOperators, "data-operators", nil, "For a named rollout, pin every campaign's harness roster: Data Operator IDs in roster order, or 'all' (default: each campaign's own default, see ztd eval runs start)")
	cmd.Flags().IntVar(&opts.Until, "until", 0, "Attempt at most this many campaigns or queued models in this invocation (0 means all)")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Print the rollout plan without executing")
	cmd.Flags().BoolVar(&opts.GateSmoke, "gate-smoke", false, "Screen each model with the fast smoke campaign before any full run")
	cmd.Flags().BoolVar(&opts.PromoteOnPass, "promote-on-pass", false, "Run the full campaign for models that pass the smoke gate")
	cmd.Flags().StringVar(&opts.MirrorBootstrapURL, "mirror-bootstrap-url", "", "Override preflight evaluation feed bootstrap URL (default: the Gateway's authenticated HTTPS API)")
	cmd.Flags().BoolVar(&opts.Publish, "publish", true, "Publish every rollout run to the public mirror (strict witness verification runs either way)")
	return cmd
}

// rolloutGateRunner runs one gate ("smoke" or "full") of one queue entry and
// returns the run it started. The run is non-nil whenever one started,
// including when it then failed.
type rolloutGateRunner func(cmd *cobra.Command, entry evaluation.CampaignQueueModel, gate string) (*rolloutRunSuccess, error)

// rolloutGateFactory builds the gate runner once the registry is loaded.
type rolloutGateFactory func(fileSvc fs.RuntimeFileService, registry []*evalv1.ModelVariant) rolloutGateRunner

// productionRolloutGates creates each gate's campaign from the entry's registry
// model, judged by the registry's default judge, and starts a run of it with
// strict witness verification, published when publish is set.
func productionRolloutGates(deps nativeEvalDeps, publish bool) rolloutGateFactory {
	return func(fileSvc fs.RuntimeFileService, registry []*evalv1.ModelVariant) rolloutGateRunner {
		return func(cmd *cobra.Command, entry evaluation.CampaignQueueModel, gate string) (*rolloutRunSuccess, error) {
			variant := findVariant(registry, entry.VariantID)
			if variant == nil {
				return nil, fmt.Errorf("model %q is not in the registry\nImport it with:\nztd eval models import %s\n%w", entry.VariantID, entry.ServedModelTag, constants.ErrInferenceModelNotFound)
			}
			judge, err := evaluation.ResolveCampaignJudge(registry, evaluation.DefaultJudgeServedModelTag)
			if err != nil {
				return nil, fmt.Errorf("default judge %q must be in the registry\nImport it with:\nztd eval models import %s\n%w", evaluation.DefaultJudgeServedModelTag, evaluation.DefaultJudgeServedModelTag, err)
			}
			return runRolloutGate(cmd, deps, fileSvc, variant, judge, entry, gate, publish)
		}
	}
}

func runRollout(cmd *cobra.Command, deps nativeEvalDeps, opts rolloutRunOptions) error {
	return runRolloutWith(cmd, deps, opts, productionRolloutGates(deps, opts.Publish))
}

func runRolloutWith(cmd *cobra.Command, deps nativeEvalDeps, opts rolloutRunOptions, gates rolloutGateFactory) error {
	action := "run"
	if opts.PendingOnly {
		action = "resume"
	}
	cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return err
	}
	if !opts.DryRun {
		held, err := evaluation.LockRolloutQueue(cmd.Context(), fileSvc)
		if err != nil {
			return fmt.Errorf("evaluation: rollout %s: %w", action, err)
		}
		defer func() { _ = held.Close() }()
	}
	queue, err := evaluation.LoadRolloutQueue(cmd.Context(), fileSvc)
	if err != nil {
		return fmt.Errorf("evaluation: rollout %s: %w", action, err)
	}
	if opts.PendingOnly {
		pending, err := pendingRolloutCampaigns(queue, opts.CampaignIDs)
		if err != nil {
			return fmt.Errorf("evaluation: rollout %s: %w", action, err)
		}
		queue = &evaluation.CampaignQueue{Models: pending}
	}
	planRequest := evaluation.CampaignQueueBatchPlanRequest{SkipVerified: opts.SkipVerified, Until: opts.Until}
	if opts.SkipVerified && !opts.PendingOnly {
		store := evaluation.NewStore(fileSvc)
		catalog, _, err := store.LoadSuiteCatalog(cmd.Context(), evaluation.DefaultSuiteID)
		if err != nil {
			return fmt.Errorf("evaluation: rollout %s: %w", action, err)
		}
		stale, err := evaluation.StaleVerifiedVariants(cmd.Context(), store, queue, catalog.GetCatalogDigest())
		if err != nil {
			return fmt.Errorf("evaluation: rollout %s: %w", action, err)
		}
		planRequest.VerifiedIsStale = func(entry evaluation.CampaignQueueModel) bool {
			_, isStale := stale[entry.VariantID]
			return isStale
		}
	}
	plan := queue.BuildBatchPlan(planRequest)
	if len(plan) == 0 {
		if output.JSONEnabled(cmd) {
			if opts.DryRun {
				return writeRolloutRunPlan(cmd, plan, true)
			}
			return finishRolloutRun(cmd, rolloutRunResult{}, action)
		}
		cmd.Println("No queue entries selected")
		return nil
	}
	if opts.DryRun {
		return writeRolloutRunPlan(cmd, plan, output.JSONEnabled(cmd))
	}
	if opts.Publish {
		if err := preflightRollout(cmd, fileSvc, cfg, opts.MirrorBootstrapURL); err != nil {
			return fmt.Errorf("evaluation: rollout %s: %w", action, err)
		}
	}
	registry, err := newModelInventories(fileSvc, cfg.ProjectRoot).variants(cmd.Context(), modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("evaluation: rollout %s: %w", action, err)
	}
	runGate := gates(fileSvc, registry)
	jsonOutput := output.JSONEnabled(cmd)
	result := rolloutRunResult{Planned: len(plan)}
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	// Structured output stays one document on stdout, so progress moves to stderr.
	progress := stdout
	if jsonOutput {
		progress = stderr
	}
	var stopErr error
	for _, entry := range plan {
		_, _ = fmt.Fprintf(progress, "=== START %s (%s) ===\n", entry.VariantID, entry.ServedModelTag)
		// Per-model output goes to the caller's streams only. It quotes grade
		// detail and model-derived text, so it is never written under the
		// runtime root.
		entryOut := stdout
		if jsonOutput {
			// Structured output stays a single document.
			entryOut = io.Discard
		}
		entryErr := stderr
		sub := *cmd
		sub.SetOut(entryOut)
		sub.SetErr(entryErr)

		runs, runErr := qualifyRolloutEntry(&sub, fileSvc, runGate, entry, opts)
		result.Runs = append(result.Runs, runs...)
		if errors.Is(runErr, constants.ErrEvaluationRunStopped) {
			// An operator stop is not a model outcome: the entry stays
			// pending and no later entry starts.
			_, _ = fmt.Fprintf(progress, "STOPPED %s (%s)\n", entry.VariantID, entry.ServedModelTag)
			stopErr = fmt.Errorf("evaluation: rollout %s: %s: %w", action, entry.VariantID, runErr)
			break
		}
		if runErr != nil {
			result.Failed++
			result.Failures = append(result.Failures, rolloutRunFailure{VariantID: entry.VariantID, Tag: entry.ServedModelTag, Error: runErr.Error()})
			_, _ = fmt.Fprintf(entryErr, "Error: %v\n", runErr)
			_, _ = fmt.Fprintf(progress, "FAIL %s (%s)\n", entry.VariantID, entry.ServedModelTag)
			if markErr := markRolloutFailure(cmd.Context(), fileSvc, entry, runs, runErr); markErr != nil {
				_, _ = fmt.Fprintf(stderr, "warning: update queue entry %s: %v\n", entry.VariantID, markErr)
			}
			continue
		}
		result.Succeeded++
		if len(runs) > 0 {
			last := runs[len(runs)-1]
			_, _ = fmt.Fprintf(progress, "PASS %s %s -> %s\n", entry.VariantID, last.Gate, last.RunID)
		}
	}
	return errors.Join(stopErr, finishRolloutRun(cmd, result, action))
}

// pendingRolloutCampaigns selects pending entries before the batch limit is
// applied. Validate every requested ID so a typo never starts a partial batch.
func pendingRolloutCampaigns(queue *evaluation.CampaignQueue, campaignIDs []string) ([]evaluation.CampaignQueueModel, error) {
	pending := queue.FilterByStatus(evaluation.QueueStatusPending)
	if len(campaignIDs) == 0 {
		return pending, nil
	}
	wanted := make(map[string]bool, len(campaignIDs))
	for _, id := range campaignIDs {
		wanted[id] = false
	}
	selected := make([]evaluation.CampaignQueueModel, 0, len(pending))
	for _, entry := range pending {
		if _, ok := wanted[entry.CampaignID]; ok {
			selected = append(selected, entry)
			wanted[entry.CampaignID] = true
		}
	}
	for _, id := range campaignIDs {
		if !wanted[id] {
			return nil, fmt.Errorf("campaign %q is not pending in the rollout queue: %w", id, constants.ErrEvaluationSelectionEmpty)
		}
	}
	return selected, nil
}

// qualifyRolloutEntry runs the gates the options ask for against one queue
// entry and records the outcome in the queue. It returns every run that
// completed, in order, even when a later gate failed.
func qualifyRolloutEntry(cmd *cobra.Command, fileSvc fs.RuntimeFileService, runGate rolloutGateRunner, entry evaluation.CampaignQueueModel, opts rolloutRunOptions) ([]rolloutRunSuccess, error) {
	var runs []rolloutRunSuccess
	if opts.GateSmoke {
		run, err := runGate(cmd, entry, rolloutGateSmoke)
		if run != nil {
			runs = append(runs, *run)
		}
		if err != nil {
			return runs, err
		}
		if !opts.PromoteOnPass {
			// A smoke pass screens the model. Only a full run verifies it.
			_, err := evaluation.MarkCampaignQueueEntry(evaluation.MarkCampaignQueueEntryRequest{
				Context:        cmd.Context(),
				FileService:    fileSvc,
				VariantID:      entry.VariantID,
				ServedModelTag: entry.ServedModelTag,
				Status:         evaluation.QueueStatusPending,
				Notes:          "smoke gate passed: run " + run.RunID,
			})
			return runs, err
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "PROMOTING %s (%s) from the smoke gate to full qualification\n", entry.VariantID, entry.ServedModelTag)
	}
	run, err := runGate(cmd, entry, rolloutGateFull)
	if run != nil {
		runs = append(runs, *run)
	}
	if err != nil {
		return runs, err
	}
	_, err = evaluation.MarkCampaignQueueEntry(evaluation.MarkCampaignQueueEntryRequest{
		Context:        cmd.Context(),
		FileService:    fileSvc,
		VariantID:      entry.VariantID,
		ServedModelTag: entry.ServedModelTag,
		Status:         evaluation.QueueStatusVerified,
		VerifiedRunID:  run.RunID,
		Notes:          evaluation.StrictWitnessVerifyNotes(run.RunID),
	})
	return runs, err
}

// runRolloutGate creates the campaign for one gate of one model and starts a
// run of it with strict witness verification. The returned run is non-nil
// whenever a run was started, including when it then failed.
func runRolloutGate(cmd *cobra.Command, deps nativeEvalDeps, fileSvc fs.RuntimeFileService, variant, judge *evalv1.ModelVariant, entry evaluation.CampaignQueueModel, gate string, publish bool) (*rolloutRunSuccess, error) {
	campaignID := entry.CampaignID
	suiteID := evaluation.DefaultSuiteID
	if gate == rolloutGateSmoke {
		campaignID += rolloutSmokeCampaignSuffix
		suiteID = evaluation.SmokeSuiteID
	}
	created, err := createCampaign(cmd.Context(), deps, fileSvc, campaignCreateSpec{
		CampaignID:             campaignID,
		Variants:               []*evalv1.ModelVariant{variant},
		Repetitions:            1,
		SuiteID:                suiteID,
		VersionOnCatalogChange: true,
		Platform:               platformIdentity(cmd),
		Judge:                  judge,
	})
	if err != nil {
		return nil, err
	}
	if frozenID := created.Spec.GetCampaignId(); frozenID != campaignID {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Catalog changed since campaign %s was frozen; qualifying under %s\n", campaignID, frozenID)
		campaignID = frozenID
	}
	result, err := runStartFlow(cmd, deps, rolloutRunStartOptions(campaignID, "", nil, publish))
	var run *rolloutRunSuccess
	if result != nil && result.RunID != "" {
		run = &rolloutRunSuccess{VariantID: entry.VariantID, Tag: entry.ServedModelTag, CampaignID: campaignID, RunID: result.RunID, Gate: gate}
	}
	if err == nil && run != nil {
		err = requireRunServed(cmd.Context(), fileSvc, gate, run.RunID)
	}
	return run, err
}

// requireRunServed fails a gate when the provider failed every assignment
// before the model answered, as when the provider rejects tool declarations
// for the model. Such a run verifies, since its evidence is intact, but it
// holds no inference, so it neither promotes nor verifies the model.
func requireRunServed(ctx context.Context, fileSvc fs.RuntimeFileService, gate, runID string) error {
	store := evaluation.NewStore(fileSvc)
	assignments, err := store.ListAssignments(ctx, runID)
	if err != nil {
		return fmt.Errorf("%s gate: run %s: %w", gate, runID, err)
	}
	results, err := store.LoadAssignmentResults(ctx, runID, assignments)
	if err != nil {
		return fmt.Errorf("%s gate: run %s: %w", gate, runID, err)
	}
	for _, result := range results {
		if result.GetLifecycleStatus() != evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED {
			return nil
		}
	}
	class, err := runProviderFailureClass(ctx, store, runID, results)
	if err != nil {
		return fmt.Errorf("%s gate: run %s: %w", gate, runID, err)
	}
	return &rolloutUnservedError{Gate: gate, RunID: runID, Class: class}
}

// rolloutUnservedError is a gate run the provider served no assignment of.
// Class is the inference attempt failure class most of its results record
// (capability_unsupported for a model without tool support), or "" when none
// does.
type rolloutUnservedError struct {
	Gate  string
	RunID string
	Class string
}

func (e *rolloutUnservedError) Error() string {
	reason := "every assignment failed at the provider"
	if e.Class != "" {
		reason += " (" + e.Class + ")"
	}
	return fmt.Sprintf("%s gate: run %s: %s: %v", e.Gate, e.RunID, reason, constants.ErrEvaluationModelUnserved)
}

func (e *rolloutUnservedError) Unwrap() error { return constants.ErrEvaluationModelUnserved }

// runProviderFailureClass returns the attempt failure class most results of a
// run record: from the agent trace, or for an executor that failed before a
// trace was sealed, from the traceless result (AssignmentProviderFailureClass).
func runProviderFailureClass(ctx context.Context, store *evaluation.Store, runID string, results map[string]*evalv1.EvaluationAssignmentResult) (string, error) {
	counts := make(map[string]int)
	for _, result := range results {
		trace, err := store.LoadAssignmentAgentTrace(ctx, runID, result.GetAssignmentId())
		if err != nil && !errors.Is(err, constants.ErrNotFound) {
			return "", err
		}
		if class := evaluation.AssignmentProviderFailureClass(result, trace); class != "" {
			counts[string(class)]++
		}
	}
	best := ""
	for class, count := range counts {
		if count > counts[best] || (count == counts[best] && class < best) {
			best = class
		}
	}
	return best, nil
}

func findVariant(variants []*evalv1.ModelVariant, variantID string) *evalv1.ModelVariant {
	for _, variant := range variants {
		if variant != nil && variant.GetVariantId() == variantID {
			return variant
		}
	}
	return nil
}

// markRolloutFailure records a failed entry, naming the run that failed when
// one started.
func markRolloutFailure(ctx context.Context, fileSvc fs.RuntimeFileService, entry evaluation.CampaignQueueModel, runs []rolloutRunSuccess, runErr error) error {
	// The queue is plaintext, so it records the failure class, never the error
	// text, which can echo model, provider, or target content.
	class := string(evaluation.ClassifyExecutionFailure(runErr))
	var unserved *rolloutUnservedError
	if errors.As(runErr, &unserved) && unserved.Class != "" {
		class += " (" + unserved.Class + ")"
	}
	var providerFailure *runProviderFailureError
	if errors.As(runErr, &providerFailure) {
		class += " (" + string(evaluation.ProviderFailureClass(providerFailure)) + ")"
	}
	var modelNotFound *runModelNotFoundError
	if errors.As(runErr, &modelNotFound) {
		class += " (" + string(evaluation.ProviderFailureClass(modelNotFound)) + ")"
	}
	notes := "failed: " + class
	runID := ""
	if len(runs) > 0 {
		runID = runs[len(runs)-1].RunID
		notes = fmt.Sprintf("run %s: failed: %s", runID, class)
	}
	if _, err := evaluation.MarkCampaignQueueEntry(evaluation.MarkCampaignQueueEntryRequest{
		Context:       ctx,
		FileService:   fileSvc,
		VariantID:     entry.VariantID,
		Status:        evaluation.QueueStatusFailed,
		VerifiedRunID: runID,
		Notes:         notes,
	}); err != nil {
		return fmt.Errorf("evaluation: update rollout queue: %w", err)
	}
	return nil
}

type rolloutRunPlanJSON struct {
	Models []evaluation.CampaignQueueModel `json:"models"`
}

func writeRolloutRunPlan(cmd *cobra.Command, plan []evaluation.CampaignQueueModel, jsonOutput bool) error {
	if jsonOutput {
		return output.WriteJSON(cmd.OutOrStdout(), rolloutRunPlanJSON{Models: plan})
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Rollout plan (%d model(s))\n", len(plan)); err != nil {
		return err
	}
	for _, entry := range plan {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "- %s (%s) status=%s campaign=%s\n", entry.VariantID, entry.ServedModelTag, entry.Status, entry.CampaignID); err != nil {
			return err
		}
	}
	return nil
}

func finishRolloutRun(cmd *cobra.Command, result rolloutRunResult, action string) error {
	if output.JSONEnabled(cmd) {
		if err := output.WriteJSON(cmd.OutOrStdout(), result); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Rollout finished: planned=%d succeeded=%d failed=%d\n", result.Planned, result.Succeeded, result.Failed)
		for _, failure := range result.Failures {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Failed: %s (%s): %s\n", failure.VariantID, failure.Tag, failure.Error)
		}
	}
	if result.Failed > 0 {
		return fmt.Errorf("evaluation: rollout %s: %d model(s) failed", action, result.Failed)
	}
	return nil
}

func preflightRollout(cmd *cobra.Command, fileSvc fs.RuntimeFileService, cfg *config.Config, mirrorBootstrapURL string) error {
	if trimmed := strings.TrimSpace(mirrorBootstrapURL); trimmed != "" {
		if err := checkHTTPReachable(cmd.Context(), trimmed); err != nil {
			return fmt.Errorf("preflight mirror bootstrap: %w", err)
		}
	} else if gwremote.PublicMirrorOrigin != "" {
		if err := checkHTTPReachable(cmd.Context(), strings.TrimRight(gwremote.PublicMirrorOrigin, "/")+"/bootstrap"); err != nil {
			return fmt.Errorf("preflight mirror bootstrap: %w", err)
		}
	} else if _, err := gwremote.FetchGatewayPublicMirrorBootstrap(cmd.Context(), fileSvc, cfg, httpclient.DefaultTimeout); err != nil {
		return fmt.Errorf("preflight mirror bootstrap: %w", err)
	}
	if !output.JSONEnabled(cmd) {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Preflight ok (mirror reachable)")
	}
	return nil
}

func checkHTTPReachable(ctx context.Context, rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("evaluation: check HTTP reachable: %w", constants.ErrEndpointRequired)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout:   httpclient.DefaultTimeout,
		Transport: httpclient.NewIPv4Transport(nil),
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	return nil
}
