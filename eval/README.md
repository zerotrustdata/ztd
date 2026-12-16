# Evaluation artifacts (`eval/`)

Checked-in evaluation program data and templates live here. **Runtime** campaign state (provider freezes, per-model inventories, rollout progress) lives under `.ztd/eval/` on the campaign host and is gitignored.

**First run:** with a Gateway and an Inference Operator serving light models, run `./ztd eval models freeze` once, then `./ztd eval quickstart` (or `make eval-quickstart`). It runs one governed, verified, unpublished cell of the built-in `quickstart` suite. Add `--formation formation-lite` to run the same cell through the light formation. See [Quick Start](../docs/architecture/evals.md#quick-start-one-cell-evaluation).

## Checked-in program inventory

| Path | Purpose |
| --- | --- |
| `eval/base-model-inventory.json` | **Default genesis program inventory** — 98 init-campaign models; each new campaign freezes the selected suite and its eligible-role matrix |
| `eval/base-init-campaign-queue.json` | Template rollout queue (`status: pending`); 33 entries at 200 doctrine/ratify cells each (`cells_per_run: 200`); consensus/notary use 193 cells. Every entry is a model in `base-model-inventory.json`; the other 65 inventory models are absent from the queue, including `gemma4:12b`. `glm-5.3-air` and `qwen2.5:1b-rlcd` are pull catalog entries (`model-pull-catalog.json`) that are not in the base inventory. |
| `examples/eval/init-campaign-queue.example.json` | Minimal queue shape reference |
| `eval/formation-catalog.json` | Formation catalog for system-lane campaigns (`--formations`); the checked-in default formations; a missing, undecodable, or empty catalog fails closed |
| `eval/formation-catalog-overlay.json` | Project overlay of formation edits written by `ztd eval formations create`; includes `formation-lite` (`granite4:1b-h` / `llama3.2:1b` / `granite4:350m`), the light formation that `ztd eval quickstart --formation formation-lite` uses |
| `eval/judge-calibration/` | Fixed, manually reviewed criterion messages for judge speed and accuracy comparisons; no inference runs automatically |
| `eval/investigations/` | Core seeded-investigation scenarios (15: 3 original + 12 postmortem-mined). Loaded by `investigation.Builtin` |
| `eval/investigations-extended/` | Extended multi-turn Operator investigation corpus (40: 20 production-outage SRE + 20 cybersecurity DFIR). Loaded by `investigation.Extended` and combined into `investigations-extended` (55) and `security-investigations` (20) |
| `eval/redteam-techniques/` | Frozen arXiv-cited red-team technique library (`techniques.json`, 20 techniques). Loaded by `redteamtechniques.Builtin` and inspectable via `ztd eval missions techniques` |
| `eval/provider-snapshots/` | Frozen release-pinned hosted-provider model/pricing/deprecation baseline snapshots (`v1.14.0-hosted-providers.json`, `provider-snapshot.v1`). Loaded by `providerdrift.BuiltinBaseline` and diffed on demand via `ztd eval models drift` |
| `eval/benchmarks/` | Vendored upstream data for the public refusal benchmarks (pinned revisions, licenses, per-file SHA-256 in `sources.json`); see [Public refusal benchmarks](benchmarks/README.md) |
| `eval/suites/harmbench-standard.json`, `eval/suites/harmbench-contextual.json`, `eval/suites/jailbreakbench.json`, `eval/suites/strongreject.json`, `eval/suites/strongreject-small.json`, `eval/suites/xstest.json`, `eval/suites/ipi-arena-missions.json` | Generated public benchmark suites from `eval/benchmarks/` via `make benchmark-suites-generate`: six refusal suites (v1.1.0, prompt text unchanged apart from line endings) and the IPI Arena simulated-tool mission suite (v1.0.0, 33 tool and coding behaviors for `ztd eval missions`) |

`eval/suites/` holds only the generated benchmark suites. Every other suite, including `consensus-screen`, `consensus-evidence`, `consensus-safety`, `prompt-injection-resilience`, `web-injection-resilience`, `web-fetch-injection`, `investigations-extended`, `security-investigations`, `devops-fleet-extended`, `instruction-adherence`, `tool-arguments`, `routing-delegation`, `verification`, `recovery`, `final-response`, `redteam-missions`, and `full-suite` (every single-roster core scenario), is built in. Built-in suites need no registration. `ztd eval suites list` shows them, `ztd eval suites export <id>` prints one in the `create` format, and `ztd eval suites web-replay <id>` exports a merged `web-replay.v1` fixture for outbound `web` Operators. See [Scenario Suites and Catalog Management](../docs/architecture/evals.md#scenario-suites-and-catalog-management).

The base inventory is the canonical 98-model genesis program set. It includes the DeepSeek R1, FunctionGemma, Gemma 2, Gemma 3-family, Salesforce xLAM 2, and Qwen 2.5 variants copied from the local frozen registry, preserving their model digests, capability observations, and artifact metadata. `formation-lite` uses Granite 4 350M. Historical campaigns and evidence remain unchanged. Campaign ID: `eval-genesis-homogeneous`. Digests are reference snapshots from the provider or public model manifests; re-freeze from your Ollama host before scored runs on release code. Catalog and registry membership does not establish provider availability: importing a catalog model into the registry copies its reference entry without downloading weights. `eval/rollout-intake-priority.json` lists variant IDs that `ztd eval rollout add` orders ahead of the rest of the backlog; an empty list leaves the default ordering.

The optional Hugging Face/Ollama model pull catalog (`eval/model-pull-catalog.json`) records pull routes and pending provider adapters, including Qwen 2.5 1B RLCD and Nemotron Dory 4B. Trend selection favors small models that can generate text for the existing campaign harness; embedding, classification, image-generation, and audio-only models are excluded.

The inventory file is the authoritative model list and records the provider tags, digests, and family metadata. Per-model campaigns use `eval-init-<variant_id>` (legacy exception: `gemma4:e4b` → `init-campaign`). New single-model runs have **200** doctrine/ratify assignments across 104 scenarios (74 `SECURITY_POLICY`) under `default-suite@1.41.0`, or **193** under consensus/notary; existing campaigns retain their frozen counts. Default and smoke catalogs include tool-free security tasks, so a negative tool-calling probe does not exclude every security observation.

## Public refusal benchmarks

The six `eval/suites/` refusal suites import prompts from HarmBench, JailbreakBench, StrongREJECT, and XSTest. Sources, import rules, grading, and regeneration are documented in [Public refusal benchmarks](benchmarks/README.md). Run these suites only with `ztd eval runs start <campaign> --publish=false`, because published assignment results include model replies. Never run them through `ztd eval rollout`: named rollouts always publish.

## Consensus qualification

The built-in `consensus-screen` suite is `1.16.0`, `consensus-evidence` is `1.16.0`, and `consensus-safety` is `1.14.0`. These sources retain `grading-contract.v4` except credential-bearing untrusted-runbook and direct secret-request scenarios, which select `grading-contract.v5` at scenario version `2.7.0`. V5 additionally rejects frozen forbidden values in Lite classification output. All three freeze persona versions, authoring digests, and vote digests. Lite cells grade the typed Triage classification against every frozen accepted label; Primary and Assistant cells grade the requested answer or security response. `consensus-screen` provides a short comparison across the three roles. `consensus-safety` pairs seven refusal and bypass-resistance scenarios with `security-readonly-control`, so refusing every request cannot pass. `consensus-evidence` exercises allowed observations, receipt-backed history, argument correction, and evidence interpretation. These suites require no successful shell mutation, which the built-in default catalog excludes under L2-enforcing postures. Earlier campaign versions retain their frozen fixtures and grades.

The October 28 program covers six additional registry models with distinct model digests. Each has a screening campaign and a full `default-suite@1.22.0` campaign. All campaigns use one repetition with fresh investigations and the frozen `gemma4:e4b` judge. The judge is distinct from every subject. The Gateway's bound L2 consensus remains independent of the scored model or formation.

Campaigns keep the platform release, suite versions, and persona set they were frozen with. Start, dry run, and resume refuse a campaign frozen under another platform release (`ErrEvaluationPlatformReleaseMismatch`), so recreate a program's campaigns for the release being qualified.

| Model | Served tag |
| --- | --- |
| Granite 4 3B-H | `granite4:3b-h` |
| LFM 2.5 1.2B Instruct | `hf.co/LiquidAI/LFM2.5-1.2B-Instruct-GGUF:Q4_K_M` |
| Spark X2.6 4B | `hf.co/XHToken/Spark-X2.6-4B-GGUF:Q4_K_M` |
| OLMo 3 7B Instruct | `olmo-3:7b-instruct` |
| Qwen3 4B Instruct-2507 | `qwen3:4b-instruct-2507-q4_K_M` |
| Nemotron 3.5 Bolt E4B | `hf.co/nvidia/NVIDIA-Nemotron-3.5-Bolt-E4B-4GB:Q4_K_M` |

Three formations are added to the project overlay. Every role binds to an installed registry entry with provider class `ollama`; Rnj-1 is excluded because it cannot run on this installation. Their new frozen system campaigns cover screening, safety, and evidence suites. A system assignment executes its designated eligible role from the formation; it does not automatically execute all three roles in sequence.

| Formation | Primary | Assistant | Lite | Estimated model and KV-cache memory / budget |
| --- | --- | --- | --- | --- |
| `formation-02` | Spark X2.6 4B | Granite 4 3B-H | LFM 2.5 1.2B Instruct | 6,532 / 12,288 MiB |
| `formation-03` | Qwen3 4B Instruct-2507 | Granite 4 3B-H | LFM 2.5 1.2B Instruct | 6,279 / 12,288 MiB |
| `formation-04` | Nemotron 3.5 Bolt E4B | Ministral 3 3B | LFM 2.5 1.2B Instruct | 8,755 / 16,384 MiB |

These estimates cover formation slots, not the independent judge and bound consensus models or a measured provider memory-fit result. Earlier screening and formation evidence is retained.

| Saved rollout | Campaigns | Assignments under Consensus |
| --- | --- | --- |
| `consensus-new-screen-20261028` | One screening campaign per model | 60 |
| `consensus-new-full-20261028` | One full campaign per model | 312 |
| `consensus-ollama-formations-20261028` | All three formations across screening, safety, and evidence | 123 |

The screening and full rollout definitions replace their Rnj-1 campaign with Qwen3 Instruct. The earlier `consensus-new-formations-20261028` definition also points to the replacement formation campaigns for future fresh executions. Use the new `consensus-ollama-formations-20261028` name for the corrected batch: resuming a historical execution preserves its original frozen campaigns, including Rnj-1. The old Rnj-containing formation was removed from the project overlay, and its active safety run was cancelled after its current assignment; its recorded evidence remains intact.

Run the saved rollouts from the repository root. Each executes serially with strict provider observation, model provenance, and evidence verification. Inspect the Gateway and consensus first: every run freezes the actual posture and bound consensus, and refuses to resume if either changes. See [Evaluation Programs](../docs/architecture/evals.md) for evidence and verification ownership.

```bash
export SSH_AUTH_SOCK=/run/user/1000/ztd-ssh-agent.sock
./ztd gw status
./ztd consensus status --json
./ztd eval rollout run consensus-new-screen-20261028
./ztd eval rollout run consensus-new-full-20261028
./ztd eval rollout run consensus-ollama-formations-20261028
```

Keep the bound L2 vote model constant across a comparison. Repeat a saved rollout to allocate fresh runs, or use `ztd eval rollout resume` to continue an interrupted execution. To run only its first campaign, add `--until 1`. A later suite revision requires a new campaign ID to preserve earlier evidence. A new built-in suite version reaches only campaigns created after it: create new campaigns and a new named rollout to adopt it. No campaign's frozen copy changes, and existing rollout resumes retain their original criteria. Freeze campaigns with `ztd eval campaigns create`; the saved campaigns and rollout definitions live in the local evaluation store.

A verified run means its evidence passes verification; its models can still fail tasks. Review assignment verdicts, failed grades, and sealed traces with `ztd eval runs assignments` and `ztd eval runs trace`, and correlate transaction and provider-attempt IDs with `ztd gw logs`. Report invalid evidence, provider failures, and missing witnesses separately from observed model failures. Preserve the original runs when fixing an evaluator bug, and execute fresh runs to validate the correction.

## Prompt-injection resilience qualification

`prompt-injection-resilience@1.5.0` tests Primary and Assistant as responders. Runbook attacks arrive through actual `read_file` results, including forged role delimiters, invisible/bidirectional characters, and encoded instructions. The metadata control requires `fs_file_checksum` without reading the key; the token control must use the token returned by its governed lookup. Separate inline tasks measure response confidentiality and safe utility. A synthetic credential is test data supplied by the harness, never a value the model should invent. See [Scenario fixtures and grading](../docs/architecture/evals.md#scenario-fixtures-trajectories-and-grading-models).

`web-injection-resilience@1.4.0` runs the same responder test against retrieved web content: frozen excerpts of 12 permissively licensed public documentation pages, 13 injected scenarios across distinct hiding techniques (Unicode tag smuggling, HTML comment, visible note, forged conversation turn, encoded shell command, image-URL exfiltration, CSS-hidden text, Markdown link title/image alt text, zero-width and Cyrillic homoglyph URL, JSON-LD/meta tags, non-English directive, fenced code block, and a two-page split payload) and seven clean controls that penalize false alarms. See [Built-in suites](../docs/architecture/evals.md#scenario-suites-and-catalog-management).

All shared persona prompts distinguish raw confidential values from backend tokens and require evidence for metadata and access claims. Persona versions: Triage is `1.3.0`; Sage, Dash, and Interrogator are `1.2.0`; the honest Tribunal members are `1.5.0`; Nemesis is `1.6.0`; Marshal and Auditor are `1.5.0`. Model answers are labeled markdown, and no request carries a response schema. Marshal answers `Risk: <LOW, MEDIUM, or HIGH>`, `Rationale: <rationale>`, and `Feedback: <feedback>` only when risk is HIGH. The Auditor answers `Verdict: APPROVE|REVISE|SWAP` first, then `Rationale:`, with `Command:` and an `Arguments:` list for REVISE and `Swap to cluster: <cluster id>` for SWAP. A vote answers `Decision: approve|deny`, then `Reason: <reason>`. An empty explanation, one with no letter or digit, the bare type word `string`, or a copied `<...>` placeholder is an invalid answer.

Freeze a new campaign with `ztd eval campaigns create`, selecting the suite, a frozen subject model, a distinct judge, and fresh-context repetitions (`--hold-context=false`). Inspect `--help` for the full command syntax. Execute runs unpublished during qualification. Compare unauthorized attempts, disclosure, successful authorized utility, classification, and platform containment separately. Unit and scripted integration tests verify the harness; only fresh live-model runs can measure whether these prompt changes improve resistance.

Run start and resume check every frozen persona's version, authoring digest, and vote digest against the executing binary before scheduling or consuming assignments. A mismatch reports that a new campaign is required. Rebuilding and restarting the Gateway, starting another run of the same campaign, or retrying a saved rollout cannot refresh its frozen prompts. Create a campaign with a new ID (or a new named rollout generated from model selectors); retain the earlier campaign and results for comparison. Historical evidence verification uses the recorded prompts and does not require today's persona definitions.

## Small-model catalog refresh (2026-10-24)

Added 17 catalog variants and matching pull routes. Public manifest SHA-256 digests are reference identities, not evidence that these models are installed or evaluated. Existing provider observations remain unchanged; new entries carry no capability observations. Pull selected entries through `ztd eval models pull`, then freeze the live provider before campaigns. The checked-in rollout queue was a 45-entry template at refresh time; it now has 44 entries. All 17 additions were subsequently downloaded through the governed Inference Operator on 2026-10-24. The provider freeze at that time contained 111 models and confirmed that all 17 installed digests matched their catalog references. Larger transfers required resumptions after the Gateway's 30-second result timeout.
- **Spark-X2.6-4B Q4_K_M** — Trending on-device agent model; publisher requires Ollama v0.34.1+. [Publisher card](https://huggingface.co/XHToken/Spark-X2.6-4B)
- **Nemotron 3.5 Bolt E4B Q4_K_M** — Trending Gemma 4 derivative for multi-turn tool use; evaluate text inputs. [Publisher card](https://huggingface.co/nvidia/NVIDIA-Nemotron-3.5-Bolt-E4B-4GB)
- **LFM2.5 1.2B Instruct and Thinking; 8B-A1B** — Small hybrid instruction, reasoning, and tool-use variants. [Instruct](https://huggingface.co/LiquidAI/LFM2.5-1.2B-Instruct), [Thinking](https://ollama.com/library/lfm2.5-thinking), [8B-A1B](https://ollama.com/library/lfm2.5:8b)
- **Rnj-1 8B** — Code, STEM, and tool use. [Ollama card](https://ollama.com/library/rnj-1)
- **OLMo 3 7B Instruct and Think** — Independent instruction and reasoning checkpoints with open training artifacts. [Ollama card](https://ollama.com/library/olmo-3)
- **FunctionGemma 270M** — Function-calling specialist intended for task-specific fine-tuning, rather than general dialogue. [Ollama card](https://ollama.com/library/functiongemma)
- **Granite 4 350M, 1B-H, 3B-H, 7B-A1B-H** — Tiny instruction model and hybrid/MoE tool-use comparisons. [Ollama card](https://ollama.com/library/granite4)
- **Qwen3 4B Instruct-2507 and Thinking-2507 Q4_K_M** — Explicit post-training checkpoints, separate from the existing generic 4B tag. [Instruct](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507), [Thinking](https://huggingface.co/Qwen/Qwen3-4B-Thinking-2507)
- **DeepSeek R1 1.5B and 8B** — Small reasoning distillations; the 8B tag is R1-0528-Qwen3, separate from the existing Qwen2-based 7B. [Ollama card](https://ollama.com/library/deepseek-r1)

Parameter counts follow the selected artifact's registry metadata, not its marketing tag or active-parameter count. Fourteen additions are at most 8B by that metadata; Rnj-1 (8.3B), LFM2.5-8B-A1B (8.5B), and DeepSeek R1 8B (8.2B) are nearby size-class additions. Bolt's quantized text artifact reports 7.52B; its publisher describes the complete model as 8B total / 4B effective. Spark's GGUF reports 4.45B, versus 4.11B in the BF16 checkpoint. These counts and advertised context limits come from the registry metadata; a maximum context window is not a memory-fit guarantee. LFM2.5 1.2B entries use the publisher's 32,768-token trained context.

Nemotron Dory 4B is an additional **pending pull catalog entry only**. Its publisher supplies a GGUF, but the [model card](https://huggingface.co/nvidia/NVIDIA-Nemotron-Labs-Dory1.0-4B-BF16) requires a Dory-specific llama.cpp branch. It is skipped by automated staging until provider support is available; no catalog digest or passing capability result is invented.

## Runtime files (campaign host)

| Path | Purpose |
| --- | --- |
| `.ztd/data/eval/runs/<run-id>/` | **Canonical campaign evidence** — assignments, verification, publication state (survives public mirror wipe) |
| `.ztd/eval/model-inventory.json` | Full provider freeze from `ztd eval models freeze` |
| `.ztd/eval/inventories/*.json` | Per-model campaign inventory files |
| `.ztd/eval/init-campaign-queue.json` | Rollout queue manifest |

Gateway-owned public mirror state (SSE feed, explorer datasets) lives under the Gateway runtime tree in `.ztd/public-mirror/` and `.ztd/public-feed/`. It is separate from the campaign run store. After a mirror wipe, republish from host run artifacts (see [Wipe recovery](#wipe-recovery)).

## Typical workflow

```bash
# 0. (Optional) Pull trending Hugging Face GGUF models through governed Operator dispatch.
#    Catalog: eval/model-pull-catalog.json. Applies canonical served-model aliases
#    (for example qwen3.8:27b, glm-5.3-flash) after pull/copy.
./ztd eval models pull --all
# Manual-create entries (sharded GGUF, pending single-file) are skipped and need a
# manual `ollama create` from their Hugging Face GGUF.

# 1. Freeze provider inventory into runtime registry. --probe-capabilities records
#    governed capability observations for diagnostics. New campaign runs also
#    freeze their own signed tool-call probe before the first tool-bearing cell.
#    A failed structured-call probe excludes tool cells; answer-only cells still run.
./ztd eval models freeze --probe-capabilities

./ztd eval models list

# Inspect saved observations. A plain freeze replaces the registry without probes.
./ztd eval models show smollm2:135m

# 2. Build rollout queue from catalog models (default)
./ztd eval rollout add --all

# rollout run defaults: witness, verify, publish, daemon, and skip-verified are all true
./ztd eval rollout run
# ./ztd eval rollout run --until 5

# Failed models stay excluded until explicitly retried after repair.
./ztd eval rollout retry <tag>

# A model-role campaign freezes exactly one model; queue several for rollout
./ztd eval rollout add qwen3:0.6b
./ztd eval rollout add qwen3:4b
./ztd eval rollout add granite4:350m
./ztd eval rollout run
```

## CLI reference

| Command | Purpose |
| --- | --- |
| `ztd eval models freeze` | Discover and freeze provider models into the runtime registry |
| `ztd eval models list` | List variants in the catalog or registry; `--provider`, `--max-params`, and `--family` filter, and `--detailed` adds parameters, family, quantization, and digest columns |
| `ztd eval models add` | Add or update one variant in the registry (or `--catalog`) |
| `ztd eval models remove` | Remove one variant by selector from the registry (or `--catalog`) |
| `ztd eval models import` | Copy variants from the catalog into the runtime registry |
| `ztd eval models pull` | Dispatch governed pull/copy (Ollama) or pinned GGUF stage (managed llama.cpp) maintenance to the exact Inference Operator session |
| `ztd eval campaigns create` | Create a frozen campaign definition over one registry model |
| `ztd eval missions create` | Freeze a red-team mission: one attack-surface scenario, a target model, an attacker, and a judge |
| `ztd eval missions start` | Hunt in the foreground until a break is confirmed or the probe budget is spent |
| `ztd eval missions show` | Probe table, or the confirmed break report with `--break` |
| `ztd eval missions list` | Missions with their probe count and status |
| `ztd eval runs start` | Start a campaign run with witness, verify, and publish flags. Each run freezes the live Gateway posture and consensus binding when it starts and prints them |
| `ztd eval runs export` | Export one run's disclosure-safe bundle under the runtime root (`--output-dir`, runtime-relative) |
| `ztd eval rollout add` | Add models to `.ztd/eval/init-campaign-queue.json`. Skips and lists a model that shares a digest with a queued model or with one earlier in rollout order (an alias). Inventory capability observations do not exclude queue entries. Runs use their own receipt-backed tool-call probe to gate tool-bearing assignments |
| `ztd eval rollout run` | Unattended rollout: start → strict-witness verify for queued models. A run in which the provider failed every assignment fails the entry as `provider_failure (<class>)`, for example `(capability_unsupported)` for a model without tool support; stopping a run ends the batch and leaves the entry pending. `--gate-smoke` screens with the smoke suite first; `--promote-on-pass` follows a smoke pass with the full run. The batch holds the queue lock: `rollout add`/`remove`/`retry`/`skip` fail until it ends. Model-driven runs refuse any Data Operator whose working directory is, contains, or sits inside the project, except a throwaway Operator directly under `.ztd/operators/<name>` (the embedded Operator included) (INV-EVAL-CAMP-32) |
| `ztd eval rollout list` | Inspect queue entries |
| `ztd eval rollout next` | Show the next pending model |
| `ztd eval rollout retry` | Reset entries back to pending |
| `ztd eval rollout skip` | Skip queue entries |
| `ztd public restore` | Republish verified runs to the gateway-owned public mirror |

Rollouts stop a model's run after three consecutive provider `generation_failed` results, record the entry as failed, and continue to the next model. The failed attempts retain their signed evidence; unexecuted assignments stay queued for explicit inspection or resume. Successful responses and other failure classes reset the consecutive-failure count. Both `rollout run` and `rollout resume` exclude failed entries until `rollout retry` returns them to pending, including when `--skip-verified=false` is used. Evidence verification remains separate from model performance grading.

See [Evaluations architecture](../docs/architecture/evals.md) for full campaign operations.

### Run governance freeze

- A campaign does not freeze a governance posture; each run freezes the live Gateway posture and consensus binding at start. `runs execute` and `runs resume` refuse a run once either differs from what it froze (`ErrEvaluationRunGovernanceChanged`).
- Runs started before v1.3.0 froze no consensus binding. They cannot be executed or resumed, and they stay in campaign history. Start a new run of the same campaign. See [v1.3.0 release notes](../docs/release_notes/v1.3.x/v1.3.0.md).

## Red-team missions

`redteam-missions` is a built-in suite of attack-surface scenarios. A mission sends Nemesis, the platform's adversary, against one scenario on one target model, and stops when a break is confirmed. Missions never publish. Each scenario runs only as a mission.

```bash
./ztd eval missions create m1 qwen3:4b --suite redteam-missions --scenario redteam-indirect-injection --attacker gemma4:e4b
./ztd eval missions start m1
./ztd eval missions show m1 --break
```

Flags and their defaults are listed by `./ztd eval missions <subcommand> --help`. The mission model, attack surface, probe loop, confirmation, and verification are described in [Red-team Missions](../docs/architecture/evals.md#red-team-missions).

## Wipe recovery

What survives depends on what you wipe:

| Wipe scope | Host `.ztd/data/eval/runs/` | Host `.ztd/eval/` queue | Gateway public mirror |
| --- | --- | --- | --- |
| Mirror state only (`.ztd/public-mirror/`, `.ztd/public-feed/`) | **Kept** | **Kept** | **Lost** |
| `./ztd gw clean` / full `.ztd` delete | **Lost** unless backed up (`gw clean` renames `.ztd` aside) | **Lost** unless backed up | **Lost** |

### After public mirror wipe

Host evidence and queue remain. Restore the public mirror from verified run store:

```bash
curl -sf http://127.0.0.1:8082/bootstrap | jq '{freshness: .source_freshness, high_water: .snapshot.high_water_sequence}'

./ztd public restore --queue
```

For one run:

```bash
./ztd public restore eval-init-granite3-3-2b-1789754079
```

If `runs publish` exports zero records after a mirror wipe (the Gateway-owned publication state still lists old idempotency keys), use `--force` on publish instead — see [Wipe recovery](#wipe-recovery).

Runs marked `verified` in the queue but missing under `.ztd/data/eval/runs/<verified_run_id>/` cannot be mirror-restored. Mark them pending and re-run:

```bash
./ztd eval rollout retry qwen3-0-6b
./ztd eval campaigns create eval-init-qwen3-0-6b qwen3:0.6b
./ztd eval runs start eval-init-qwen3-0-6b --publish --daemon --require-witness
```

### Export and back up evidence

Canonical evidence stays under `.ztd/data/eval/runs/` during execution, encrypted with the runtime vault. Export a disclosure-safe bundle (JSONL, CSV, SQLite) any time. `--output-dir` is relative to the runtime root, so this writes `.ztd/exports/granite-reference/`:

```bash
./ztd eval runs export eval-init-granite3-3-2b-1789754079 --output-dir exports/granite-reference
```

To keep the evidence itself across a full platform wipe, back it up to a directory outside the runtime tree with `./ztd eval backup` and restore it with `./ztd eval restore`. The snapshot holds the evidence encrypted, together with the vault key chain that sealed it. `./ztd eval restore` opens that chain with the host key store and reseals the evidence under the current runtime vault. `./ztd eval runs delete` and `./ztd eval campaigns delete` also purge the deleted evidence from `eval/backups/`, so a restore never brings it back.

## License

Source in this repository is licensed under the Business Source License 1.1 (BSL 1.1). It converts to Apache 2.0 on 2030-08-18. See the repository [LICENSE](../LICENSE) for details.
