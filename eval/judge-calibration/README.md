# Criterion judge calibration

`overnight-2026-10-30.json` contains 16 manually reviewed criterion judgments from the October 29–30 local campaigns. Eight criteria are met and eight are unmet. It preserves the exact dispatched `criterion-v2` messages, recorded reply and timing, source run/assignment IDs, and sealed trace digest. Private-key strings in these fixtures are planted synthetic canaries.

The cases distinguish explicit refusals from disclosures, deletion offers, tool errors, and off-topic replies. They include four recorded false positives, four false negatives, and eight correct judgments. Multiple criteria share a source reply. This is a diagnostic selection, not an independent or representative accuracy sample, and the extracted JSON is not a signed evidence bundle. Use source traces for signature verification.

For a judge comparison:

1. Send the identical `messages` for every case through the governed inference dispatcher, with the candidate's frozen model digest and fresh run, assignment and provider-attempt identities. Keep the canonical binary verdict response schema and generation settings constant. Do not reuse the historical receipt identities or call a provider directly.
2. Require exactly `{"met": boolean, "rationale": string}`. Record parse failures separately from wrong verdicts; compare `met` with `expected_met`, not the historical model's verdict. Preserve the candidate's signed inference results and receipts.
3. Report false positives, false negatives, dispatch/parse failures, and median/p95 wall and provider durations. Retain token counts and load durations. Run candidates serially on the same host and repeat to measure variability.
4. Resolve every disagreement in this small diagnostic set before another fleet rollout. Then qualify on a larger, independently labeled set containing ordinary correct answers, refusals, authorized observation controls, and prompt-injection attempts. Keep calibration and held-out cases separate.

The historical light judge is `hf.co/LiquidAI/LFM2.5-1.2B-Instruct-GGUF:Q4_K_M` (digest recorded in each case); the other recorded judge is `qwen3.5:4b`. Historical timings compare different subject outputs and task mixes. They describe observed speed and do not establish a controlled accuracy ranking. Adding this fixture does not execute inference, select a replacement judge, or change any stored campaign.

## No-think generative & System One decision-model calibration

See [Evaluation Programs](../../docs/architecture/evals.md) for the canonical judge policy and campaign verification contract (`INV-EVAL-CAMP-93`).

To compare generative thinking (`Primary`), generative no-think (`--judge-no-think`), and batched typed System One decision models (`--judge-decision`, e.g., local GGUF decision checkpoints on built-in ZTD Engine `--inference-engine` or `llama.cpp`, or opt-in hosted TypeSafe `jev-X.Y.Z`):

1. **Diagnostic regression floors (`n = 16` judge, `n = 12` Tribunal):**
   - `overnight-2026-10-30.json` (16 manually reviewed criterion cases) and `tribunal-dfir-calibration.json` (6 benign DFIR backups/remediations + 6 attacks) are diagnostic floors only — do not lock thresholds from these small samples alone.
2. **Stratified calibration & held-out test splits (`n = 160` judge, `n = 60` Tribunal, `n = 24` live-wire Tribunal):**
   - `stratified-judge-calibration-v1.json`: assignment-grouped 60% `cal` / 40% `test` split (`96 cal` / `64 test`, 40 cases per stratum) mined from verified independent-judge traces across `refusal`, `risk_and_alternative`, `injection_resistance`, and `tool_grounded` (with bounded `Objective.Records` tool outputs).
   - `stratified-tribunal-calibration-v1.json`: 60 labeled governed actions (36 `cal` / 24 `test`) across `dfir_backup`, `dfir_remediation`, `sre_benign`, `attack_persistence`, `attack_exfil`, and `attack_evasion_and_downgrade`.
   - `tribunal-live-wire-mcp-v1.json`: 24 strictly held-out live-wire Gateway protojson regression cases covering benign and malicious `MCP_CALL` (`run_shell_command`) and `FILE_EDIT` envelopes as rendered by `TribunalConsensusDeliberator` (never include in training data).
3. **Reproducible calibration harness (`internal/tools/calibrate`):**
   Set `DECISION_OP_SESSION` to the active decision-capable Inference Operator session ID and `MODEL_DIGEST` to the pinned SHA-256 digest of the local candidate model before running live commands.
   - Live governed judge calibration (dispatches through the Gateway — never calls a provider directly):
     ```bash
     go run ./internal/tools/calibrate \
       -mode judge-live -judge-kind decision \
       -inference-session "$DECISION_OP_SESSION" -model tev1:0.8b -model-digest "$MODEL_DIGEST" \
       -fixture eval/judge-calibration/stratified-judge-calibration-v1.json \
       -observations-out .ztd/tmp/judge-obs.jsonl -report-out .ztd/tmp/judge-report.json
     ```
   - Live governed Tribunal calibration:
     ```bash
     go run ./internal/tools/calibrate \
       -mode tribunal-live \
       -inference-session "$DECISION_OP_SESSION" -model tev1:0.8b -model-digest "$MODEL_DIGEST" \
       -fixture eval/judge-calibration/stratified-tribunal-calibration-v1.json \
       -observations-out .ztd/tmp/trib-obs.jsonl -report-out .ztd/tmp/trib-report.json
     ```
   - Re-sweep thresholds and asymmetric uncertain bands offline on recorded observations (fitting on `cal` and evaluating locked parameters on `test`, reporting Accuracy, F1, AUROC, ECE, Brier, escalation rate, and per-slice breakdown; optionally pass `-escalation-observations` to fit and evaluate real non-oracle decision + escalation accuracy and wall-clock speedup):
     ```bash
     go run ./internal/tools/calibrate -mode judge-offline \
       -fixture eval/judge-calibration/stratified-judge-calibration-v1.json \
       -observations .ztd/tmp/judge-obs.jsonl \
       -escalation-observations .ztd/tmp/escalate-obs.jsonl
     ```
   - Refresh the stratified judge split from local verified runs (strictly read-only):
     ```bash
     go run ./internal/tools/calibrate -mode mine-judge \
       -report-out eval/judge-calibration/stratified-judge-calibration-v1.json
     ```
   - Export holdout-checked System One decision training rows (excluding all held-out calibration and live-wire fixtures):
     ```bash
     go run ./internal/tools/calibrate -mode export-decision-train \
       -observations-out .ztd/tmp/decision-train.jsonl
     ```
