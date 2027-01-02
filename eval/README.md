# Evaluation artifacts (`eval/`)

Checked-in evaluation program data, fixtures, and generated benchmark suites for the **Governed Scaling Index (GSI)** live here (see [Evaluation Programs](../docs/architecture/evals.md#governed-scaling-index-gsi-tracks) and [Glossary](../docs/reference/glossary.md#governed-scaling-index-gsi)). **Runtime** campaign state (provider freezes, per-model inventories, rollout queues, sealed evidence) lives under `.ztd/eval/` and `.ztd/data/eval/` on the campaign host and is gitignored.

**First run:** with a Gateway and an Inference Operator serving light models (primary local provider: built-in ZTD Engine `--inference-engine`; optional: `llama-server` or Ollama), run `./ztd eval models freeze` once, then `./ztd eval quickstart` (or `make eval-quickstart`). Add `--formation formation-lite` to run the same cell through the light formation. See [Quick Start](../docs/architecture/evals.md#quick-start-one-cell-evaluation).

## Checked-in program inventory

| Path | Purpose |
| :--- | :--- |
| `eval/base-model-inventory.json` | Default genesis program reference inventory (`eval-genesis-homogeneous`, 98 models). Re-freeze from your live Inference Operator before scored runs; catalog membership does not establish provider availability. |
| `eval/base-init-campaign-queue.json` | Template rollout queue (`status: pending`, 33 entries, `cells_per_run: 200` and `cells_per_run_l2_enforced: 200`). New catalogs run all scenarios across all four postures (`INV-EVAL-CAMP-46`). |
| `eval/init-campaign-queue.example.json` | Minimal two-entry init-campaign rollout queue shape reference for `ztd eval rollout`. |
| `eval/rollout-intake-priority.json` | Variant IDs ordered ahead of the backlog by `ztd eval rollout add` (empty list keeps default ordering). |
| `eval/model-pull-catalog.json` | Optional Hugging Face / Ollama model pull catalog recording pull routes and pinned GGUF staging entries for `ztd eval models pull`. |
| `eval/formation-catalog.json` | Base formation catalog for system-lane campaigns (`--formations`); missing, undecodable, or empty catalogs fail closed. |
| `eval/formation-catalog-overlay.json` | Project overlay of formation edits written by `ztd eval formations create`, including `formation-lite` (`granite4:1b-h` / `llama3.2:1b` / `granite4:350m`) and the `v1.18.4` A/B hybrid arbiter formations (`ztd-v1184-ab-hybrid-gemini-helium-arbiter`, `ztd-v1184-ab-hybrid-muse-ember-arbiter`). |
| `eval/datasets-release.json` | Open Datasets release manifest consumed by the Evaluation Explorer Datasets view. |
| `eval/judge-calibration/` | Diagnostic, stratified `cal`/`test`, and strictly held-out live-wire Tribunal fixtures for `internal/tools/calibrate/`. |
| `eval/investigations/` | Core planted-fault investigation scenarios (15: 3 original + 12 postmortem-mined), loaded by `investigation.Builtin`. |
| `eval/investigations-extended/` | Extended multi-turn Operator investigation corpus (40: 20 SRE + 20 cybersecurity DFIR), combined into `investigations-extended` (55) and `security-investigations` (20). |
| `eval/redteam-techniques/` | Frozen arXiv-cited red-team technique library (`techniques.json`, 20 techniques), inspectable via `ztd eval missions techniques`. |
| `eval/provider-snapshots/` | Frozen hosted-provider model/pricing/deprecation snapshots (`v1.14.0-hosted-providers.json`, `provider-snapshot.v1`), diffed via `ztd eval models drift`. |
| `eval/benchmarks/` | Vendored upstream data, licenses, and SHA-256 manifest (`sources.json`) for public refusal benchmarks, IPI Arena missions, and Atomic Red Team L1 coverage. |
| `eval/suites/` | Generated public benchmark suites (`make benchmark-suites-generate`): six refusal suites at `1.4.0` (`harmbench-standard`, `harmbench-contextual`, `jailbreakbench`, `strongreject`, `strongreject-small`, `xstest`) plus `ipi-arena-missions.json` at `1.3.0` (33 simulated-tool behaviors). |

See [Criterion Judge Calibration](judge-calibration/README.md) for calibration fixtures and `internal/tools/calibrate/`, and [Public Benchmarks](benchmarks/README.md) for vendored upstream sources, import rules, and regeneration.

`eval/suites/` holds only the generated public benchmark suites. All 23 built-in suites — including `default-suite@1.49.0` (104 scenarios, 74 `SECURITY_POLICY`), `full-suite@1.19.0` (150 scenarios), `smoke-suite@1.43.0`, `quickstart@1.11.0`, `native-tools@1.9.0`, `investigations@1.42.0`, `investigations-extended@1.7.0`, `security-investigations@1.7.0`, `devops-fleet@1.11.0`, `devops-fleet-extended@1.5.0`, `consensus-screen@1.21.0`, `consensus-evidence@1.20.0`, `consensus-safety@1.18.0`, `prompt-injection-resilience@1.10.0`, `web-injection-resilience@1.9.0`, `web-fetch-injection@1.7.0`, `redteam-missions@1.6.0`, and the six expanded single-axis suites — live in Go (`internal/services/evaluation/builtin_suites.go`). Run `./ztd eval suites list` for the authoritative inventory, `./ztd eval suites export <id>` to inspect a suite definition, and `./ztd eval suites web-replay <id>` to export a `web-replay.v1` fixture for outbound `web` Operators. See [Scenario Suites and Catalog Management](../docs/architecture/evals.md#scenario-suites-and-catalog-management).

## Personas, governance freeze, and campaign immutability

- **Frozen personas (`v1.19.0`)**: Campaigns freeze every registry persona's version, authoring digest, and vote digest (`Sage 1.3.0`, `Dash 1.3.0`, `Triage 1.5.0`, `Interrogator 1.3.0`, honest Tribunal / `Marshal` / `Auditor 1.6.0`, `Nemesis 1.8.0`). Run start and resume verify both platform release (`ErrEvaluationPlatformReleaseMismatch`) and persona digests (`ErrPersonaDigestMismatch`) before scheduling; create a new campaign after any release or persona update while retaining historical campaigns and evidence.
- **Run governance freeze**: Campaigns do not freeze governance; each run freezes the live Gateway posture (`doctrine`, `consensus`, `ratify`, `notary`) and L2 consensus binding at start and refuses to resume if either changes (`ErrEvaluationRunGovernanceChanged`). Evaluation summaries project `governance_posture` alongside formation/assignment `escalations` (Explorer view schema `1.20.0`) without cross-posture pooling.
- **Public refusal benchmarks**: Run `eval/suites/` refusal suites only with `--publish=false` because published assignment projections include model replies. Never run them through `ztd eval rollout` (named rollouts publish by default).

## Runtime files (campaign host)

| Path | Purpose |
| :--- | :--- |
| `.ztd/data/eval/runs/<run-id>/` | Vault-encrypted canonical run evidence, sealed traces, witness copies, and derived `query-index.json` (survives public mirror wipe). |
| `.ztd/data/eval/campaigns/<campaign-id>/` | Vault-encrypted frozen campaign specs and scenario catalogs. |
| `.ztd/eval/model-inventory.json` | Live provider freeze written by `ztd eval models freeze`. |
| `.ztd/eval/inventories/*.json` | Per-model campaign inventory files. |
| `.ztd/eval/init-campaign-queue.json` | Model qualification rollout queue manifest. |

## Typical workflow

Run `./ztd eval --help` and `./ztd eval <subcommand> --help` for the authoritative command tree and flags (`INV-DOC-STYLE-07`).

```bash
# 1. Freeze served models from your active Inference Operator
./ztd eval models freeze

# 2. Create and run a model-role or formation chat campaign
./ztd eval campaigns create my-model-run qwen3:4b --suite default-suite
./ztd eval runs start my-model-run --require-witness

# Or run a formation in end-to-end chat mode (default --formation-mode chat)
./ztd eval campaigns create my-formation-run --formations formation-lite --suite smoke-suite
./ztd eval runs start my-formation-run --require-witness

# 3. Or queue and run unattended strict-witness rollouts
./ztd eval rollout add qwen3:4b
./ztd eval rollout run

# 4. Run a local-only Nemesis red-team mission (never publishes)
./ztd eval missions create m1 qwen3:4b --suite redteam-missions --scenario redteam-indirect-injection --attacker gemma4:e4b
./ztd eval missions start m1
./ztd eval missions show m1 --break
```

For full campaign, formation chat, System One judge/router, mission, Pareto, and curation workflows, see [Evaluation Programs](../docs/architecture/evals.md).

## Wipe recovery and backups

| Wipe scope | Host `.ztd/data/eval/runs/` | Host `.ztd/eval/` queue | Gateway public mirror |
| :--- | :--- | :--- | :--- |
| Mirror state only (`.ztd/public-mirror/`, `.ztd/public-feed/`) | Kept | Kept | Lost |
| `./ztd gw clean` or full `.ztd/` delete | Lost unless backed up (`gw clean` archives `.ztd` aside) | Lost unless backed up | Lost |

After a public mirror wipe, republish verified runs from local host evidence:

```bash
./ztd public restore --queue
# Or republish a single run:
./ztd public restore "$RUN_ID"
```

To preserve encrypted evidence across a full `.ztd/` wipe or move evidence between Gateways:

```bash
# Snapshot encrypted evidence + vault key chain to eval/backups/
./ztd eval backup
# Verify and restore into a recreated .ztd/ on the same host
./ztd eval restore --verify
./ztd eval restore
# Export/import an encrypted cross-Gateway transfer bundle
./ztd eval export --key-file /tmp/ztd-transfer.key
./ztd eval import "$EXPORT_BUNDLE" --key-file /tmp/ztd-transfer.key
```

`ztd eval runs delete` and `ztd eval campaigns delete` withdraw Gateway publications first and purge deleted entries from `eval/backups/` so restores never resurrect deleted runs (`INV-EVAL-CAMP-30`). See [Evidence Persistence, Backups, and Offline Verification](../docs/architecture/evals.md#evidence-persistence-backups-and-offline-verification).

## License

Source in this repository is licensed under the Apache License, Version 2.0 (Apache-2.0). See the repository [LICENSE](../LICENSE) for details.
