# OpenDevOps.ai evaluation explorer

## Prerequisites

Run commands from the repository root unless a section changes directory. The repository `ztd` binary exists (`make build`), Node dependencies are installed in `evaluation-explorer`, the CLI has a valid `./ztd auth context`, and the approved Ollama provider is reachable at the endpoint passed to the Gateway as `--inference-ollama-endpoint`. Do not install, start, pull, or manage Ollama on this host. The native evaluation suite does not call Ollama.

On the **provider host** (where Ollama runs), run separate witness Operator sessions when running full campaigns, started with `./ztd operator start` (see `./ztd operator start --help`):

1. **Observer Operator** — `--capabilities observer` for provider-boundary resource observation.
2. **Provenance Operator** — `--capabilities provenance` with `--model-storage-root` pointing at the Ollama models directory (for example `~/.ollama/models`).

## Start and verify the platform

Set `OLLAMA_ENDPOINT` to the approved provider endpoint, including scheme, host, and port, before running the block.

```bash
make gw GW_ARGS="--inference-ollama-endpoint $OLLAMA_ENDPOINT"
./ztd auth enroll pending
make status
./ztd auth context
```

Gateway and Operators report healthy before a real evaluation. Approve or deny an exact pending workload request only through the documented `auth enroll` flow (`pending`, `approve`, `deny`); do not reset the trust domain to repair an enrollment wait.

## Start the complete mock experience

```bash
cd evaluation-explorer
npm run dev:mock
```

Open `http://127.0.0.1:5175`, the Vite dev server. This command requires the Gateway's explorer listener on `127.0.0.1:5173` (`ZTD_FEED_PORT` changes the port it checks; start the Gateway with `./ztd gw start --public-spectator=false` or with the defaults, and `--eval-explorer=false` starts no explorer listener; the command exits if the port is not listening). It does not require the public mirror on `8082`. It publishes deterministic fixture history through `scripts/seed.mjs --fixtures`, which decides what is already present by reading the feed's anonymous history API on the explorer listener; if that API is unavailable, the seed fails with an error and publishes nothing. The supervisor logs the seed failure and continues with replay and Vite. It then replays a scripted lifecycle through the real publisher and mirror, and starts Vite. The browser connects only to the explorer listener on `127.0.0.1:5173` with credentials omitted.

The Vite dev server defaults to `127.0.0.1:5175` (`npm run dev`, `vite.config.ts`, and `ZTD_VITE_PORT` in `dev.mjs`). The Gateway explorer listener holds `127.0.0.1:5173` (`--eval-explorer-listen` changes the Gateway address) and serves the feed, so Vite does not use that port. Set `ZTD_VITE_PORT` to another free loopback port to change Vite's port; Vite runs with `--strictPort` on that port. The same port rule applies to `dev:real`. Playwright e2e uses `127.0.0.1:5174`.

## Start the real native evaluation experience

```bash
cd evaluation-explorer
npm run dev:real
```

Requires the gateway-owned feed (`./ztd gw start --eval-explorer`, which is the default; `make gw` starts it with the embedded Operator) and its explorer listener on `127.0.0.1:5173`. The public mirror on `8082` is optional for the local Explorer (`--public-spectator=false` keeps the feed local). Use `npm run health` to inspect feed state, publisher sequence, freshness, route isolation, and the last accepted record.

Run a campaign evaluation with live publication to the feed. Set `CAMPAIGN_ID` to the new campaign identifier and `MODEL_TAG` to the frozen model tag, then run:

```bash
./ztd eval campaigns create "$CAMPAIGN_ID" "$MODEL_TAG" --suite smoke-suite
./ztd eval runs start "$CAMPAIGN_ID" --require-witness
```

This requires enabled Data, Inference, Observer, and Provenance capabilities. The Gateway embedded Operator can supply all of them (`make gw MODEL_STORAGE_ROOT=<model-store>`); separate outbound Operators are optional. Freeze the provider inventory and pass the chat acceptance gate first; see [Executing a Model Campaign](../docs/architecture/evals.md#executing-a-model-campaign). Provider access comes from the Inference Operator's enrolled configuration.

Resume a prepared or interrupted run, or catch up publication for an existing run. Set `RUN_ID` to the run identifier, then run:

```bash
./ztd eval runs resume "$RUN_ID" --publish --daemon
./ztd eval runs publish "$RUN_ID"
```

Runs started before v1.3.0 froze no consensus binding, so `runs resume` and `runs execute` refuse them. Start a new run of the same campaign instead; the older run stays in history. A run also refuses to resume or execute once the Gateway's posture or consensus binding differs from what it froze.

The Go `CampaignPublicationCoordinator` in the evaluation service projects canonical campaign state into public-safe explorer records and publishes them through the real `ztd public` publisher. The explorer's TypeScript `campaign-adapter` decodes those envelopes from the mirror. No separate projector script is involved.

## Assignment evidence and publication repair

Assignment Details shows the saved role's final response, every recorded tool call in execution order, exact arguments, approved arguments when they differ from the proposed arguments, resolved commands, tool results, outcomes, and trace digest through the existing bounded `role_transcripts` contract. Tool results start expanded. Distinct legacy response text also remains visible. Publication and JSONL/SQLite exports build transcripts from the digest-checked assignment agent trace; the verified result revision includes the same transcript instead of replacing it with a summary-only record. Missing referenced traces, digest failures, and oversized records fail publication rather than silently dropping the evidence.

The page shows every activity family, distinguishing zero observed records, unavailable evidence, and scenario inapplicability. Assignment event history retains every distinct loaded event ID independently of the Live page's 500-event buffer and its grouping of planned/scored invocations or result/verified revisions. The initial snapshot contains no assignment projections and only bounded activity. Opening a run loads that run's bundle once, and earlier historical events are not replayed into the browser. Assignment audit databases are offered under agreement, with their digests in the public result records. “Assignment feed events” exposes each loaded event's fields and downloads the event array. “Published assignment data” exposes the normalized assignment and the validated original public source record, including projection fields that summary components do not display. These public feed records and the existing feed-only audit slice are not the complete Operator audit ledger.

Older signed records do not gain transcripts when the frontend is rebuilt. After deploying the rebuilt binary, republish affected runs from their retained source evidence with `./ztd eval runs publish <run-id> --force`; confirm the latest result and verified-result records contain `role_transcripts`. This appends new signed projections and does not rewrite source evidence or old signed batches. A genuinely absent historical trace cannot be reconstructed from token counts. The page reports that the transcript was not published, without claiming the model generated no output.

New publications do not export full agent traces or audit databases as public artifacts. Assignment Details lists their SHA-256 digests under "Full evidence", with a "Request access" email link for access under a custom agreement. The Gateway hashes the audit database built from retained live events and the exact trace body; these digests remain in the assignment result's evidence bindings. Existing roots retain their historical artifact files and catalog entries. Each criterion badge and the failure diagnosis show the grader's detail verbatim. "Scenario fixture" shows the exact scenario the campaign froze once each body matches its published SHA-256 and the assignment's scenario: the user prompt, inline context, workspace files (decoys marked), the seeded investigation, and the gold criteria the result was graded against, each downloadable. Runs published before these bindings gain them through `./ztd eval runs publish <run-id> --force`.

## Optional disposable public-feed reset

This reset removes the gateway-owned feed generation and mirror state, creates a new local public signing chain, and republishes the selected seed. It does not remove evaluation report roots. Obtain explicit owner confirmation immediately before running it. Then stop the Gateway and remove `.ztd/public-feed`, `.ztd/public-proofs`, `.ztd/proof-mirror-sync.json`, and `.ztd/public-mirror`. The proof log is signed by the feed key, so it must go with that key; Gateway startup fails closed with `ErrPublicFeedOrphanedGeneration` if any of it remains. Start `./ztd gw start --eval-explorer` and run:

```bash
cd evaluation-explorer
npm run dev:mock
```

`npm run dev:mock -- --reset` is no longer supported; `dev.mjs` refuses it.

Do not use `./ztd gw clean` for a public-feed problem.

## Publish evaluation reports

Publication is owned by the Go evaluation service. Campaign runs project lifecycle events, assignment results, and aggregate records into the public feed as they execute (`runs start` publishes by default; `runs resume` uses `--publish`) or on demand (`ztd eval runs publish <run-id>`). The publisher signs batches, writes the durable outbox, and advances the high-water sequence; the mirror ingests signed batches and serves anonymous reads and the public layout. The bucket publisher copies the layout to the bucket that serves `https://feed.opendevops.ai`.

## Model specifications and deployment fit

Model specifications describe the deployed variant frozen in each homogeneous assignment, identified by its served tag and model digest. The Inference Operator reads Ollama's inventory through the existing governed maintenance query. Inventory capture preserves the provider's weight precision / quantization scheme, model format, installed artifact bytes, family, and context limit through `ProviderModelInventoryEntry`, the campaign's `ModelVariant`, and the public `model_summary`. The publisher preserves the frozen provider class instead of assuming Ollama. The browser does not fill missing numeric specifications, weight representations, or served tags from the reference catalog or model names.

Display family and vendor labels distinguish named derivatives from their base architecture: a Nemotron served tag, variant ID, or display name resolves to **Nemotron / NVIDIA**, even when the frozen provider family is `gemma4` or `llama`. DeepSeek R1 likewise retains its own identity over its base family. This shared taxonomy applies to Models, Model Details, Leaderboard, and family filters; it does not change the frozen inventory or deployment specifications.

Total parameters count all parameters reported by the provider; they do not measure storage, runtime memory, or active computation. The Leaderboard's Parameters column and the Model Details Total parameters row display this count for a variant. The Formations Parameters column sums the counts of its unique member variants, so a variant that fills more than one role counts once. Capture prefers the integer `model_info.general.parameter_count`. When that field is absent, it parses the rounded `details.parameter_size` label and records `parameter_count_source=rounded_label`; integer metadata records `model_metadata`. Older records without a source retain unknown precision. Invalid present integer metadata fails inventory capture rather than silently falling back to the label. Active parameters per token and publisher-defined effective parameters are separate concepts and remain unavailable until explicitly sourced; an E4B or A4B tag never supplies a total count.

Weight precision / quantization preserves the provider's actual representation, including BF16 and mixed quantization schemes such as Q4_K_M. A scheme name does not claim every tensor uses the same number of bits. Artifact size is Ollama's installed model size from `/api/tags`, displayed in GiB with exact bytes available in model details; it is not incremental disk usage for shared blobs, RAM, or VRAM. The Models and Leaderboard pages' maximum artifact-size filter applies to the catalog and leaderboard, includes the budget boundary, and excludes models with unknown artifact bytes while a positive budget is active. Clearing the budget restores them. The model details show the frozen digest, total parameter count and source, weight representation, artifact format and size, and provider context limit. The context limit does not claim that every evaluation used that context length.

Observed execution costs stay separate: assignment evidence already publishes GPU VRAM before/peak and host RAM peak when available, plus latency, tokens, and generation throughput. Those resource samples have their recorded scope and conditions; they do not become an isolated per-model memory requirement or a deployment-memory filter. Resource-efficiency comparisons require comparable hardware, runtime configuration, context, concurrency, and measurement scope. The Self-hosted rankings retain their explicitly named total-parameter penalty until comparable resource evidence supports a replacement; neither artifact bytes nor guessed active/effective counts substitute for measured execution cost.

Historical publication can recover only specifications already frozen in the assignment. Republish a run with `./ztd eval runs publish <run-id> --force` to expose retained metadata such as quantization. Fields absent from the frozen record remain unavailable; capturing a current inventory for new evaluations does not rewrite historical model specifications. New artifact-size and parameter-source fields require inventory captured by the updated binary.

## Expected browser states

Assignment Details shows the terminal outcome and evidence verification as separate statuses. Its failure diagnosis appears directly beneath the verdict, before measurements and criteria, with the published grader details and a “View model response” link when a response is available. The grading step leads with the check outcome and shows pass counts as supporting detail. A passing judge criterion does not override a failed required check; evidence verification checks the integrity of recorded evidence.

The About page introduces the Explorer as a live view of ztd development and model evaluations. It explains the goals of testing the platform, selecting Primary/Assistant/Lite candidates, investigating small-model capability and evolving investigation context, comparing a frontier model alone with a supported model team, measuring accuracy/security/safety/privacy, and building inspectable evidence that ztd works. Context evolution and team improvements are research questions whose conclusions depend on comparable evidence. The page also presents the project as the builder’s working portfolio and provides contact links for team roles and contract work.

Every page shares a left drawer with expanded navigation above the live Runs column. It opens by default above 768px, where it reserves space beside the current view and navigation and run links keep it open across routes. At 768px and below it starts closed and slides over the view, and following a link closes it. The header toggle, drawer close button, and Escape collapse it, and the header toggle reopens it. Navigation and Runs scroll independently so runs remain accessible in shorter windows. The drawer and current view resize to the available viewport above the footer. The Live page (`/live`) places the live event table beside the drawer, with independent scrolling inside the Runs list and event table; other views scroll inside the main content area. Mouse-wheel and touch scrolling stay in the hovered panel, and both lists support keyboard scrolling when focused. Panel headings, activity controls, and event pagination stay outside the scrolling lists. The table shows one compact row per assignment alongside run lifecycle activity: result, task, model and role, latency, output tokens, generation throughput, and event time. Metric headers carry units (`Latency (ms)`, `Input (tok)`, and `Output (tok)`); `Tokens/s` carries no unit suffix. Measured cells show numeric values without unit suffixes or compact abbreviations. Latency uses whole milliseconds and throughput uses one decimal place. Task names and result icons open assignment evidence (or run details for run-level activity); model names open model details. A check marks completion, an X marks a model failure, and a neutral exclamation marks an infrastructure or evidence outcome, with accessible result labels. Terminal lifecycle records update the result icon immediately, even when the detailed assignment result has not been published. A completed lifecycle without a grade reads “Completed”; an observed binary pass metric or detailed result supplies “Passed” or “Model failed.” The row retains published measurements for that assignment’s model and role as its status changes. Failure explanations remain in Assignment Details. Missing measurements display `--`, never zero; throughput requires observed output tokens and generation time. Progress and verification stay in Runs and the campaign header rather than repeating in every row.

Live activity uses the published `tokens_per_second` observation immediately, without waiting for assignment details. A terminal lifecycle event retains the rate for the same assignment, model, and role. When no rate was published, the browser can calculate it from a matching assignment result's observed output tokens and positive generation time. It never divides by whole-task latency or borrows another model or role's generation time. Published zero and unavailable observations stay distinct, including after a bundle loads.

All runs in the selected release remain visible, including events that precede summaries. The table shows up to 100 recent matching activity rows, paginated in groups of 25; Latest run includes all loaded rows for that run. The model control filters the activity; Filters exposes run, event, category, and assignment selection. Three grading columns sit between Model and the metrics, in the order Consensus, Deterministic, and Judge, and each appears only when it has something to show on the current filtered page; otherwise the table reclaims its space for the remaining columns. Consensus appears when an assignment has recorded votes, Judge when it has judge activity, and Deterministic when it has deterministic grades or is waiting for them. The Deterministic cell shows one circle per criterion in grading order. Each circle shows its verdict by color and symbol and opens to the criterion, result, and grader detail, one at a time in a row. A running row with Judge activity and no grades reads Pending, because the content judgments finish first; a terminal row without grades stays empty. Status, metric, and time columns stay compact with consistent cell padding; Task and Model share the remaining width. Status shows Queued or Running while the assignment is active, then its terminal outcome. A matching assignment result loaded from a run bundle, or its recent outcome in the public task index when no detailed result is loaded, settles every role's status even when the terminal event is absent from the bounded feed. If the run has ended and no assignment outcome is available, the icon reads Status unavailable rather than Running. Rows and their metrics update continuously as new feed records arrive. On small screens rows become stacked cards. The Live page has no explanatory panel below the stream; methodology and task definitions remain available through navigation and assignment details.

The feed loads `runtime.json` once during startup and shares its validated mirror origin (the feed listener that served the Explorer, `http://127.0.0.1:5173` locally) with evidence rows and the footer. The Explorer keeps no browser copy of `/bootstrap`; HTTP caching is the only cache. Startup deletes the earlier IndexedDB database `opendevops.feed.cache.v1` and the `localStorage` key `opendevops.feed.bootstrap.v1`, so a returning visitor does not keep the old snapshot. Startup reads `pointer.json`, then the read model it names, and installs that snapshot in one store notification. Startup does not replay `/history` or reconstruct current state from cached history. The mirror retains current records independently of replay-history pruning and preserves their original signed batches for verification. Runs reads canonical backend aggregate summaries; live activity never overwrites run counts, verdicts, verification, or metrics. A replay gap, source change, or withdrawal replaces the snapshot. A failed snapshot preserves the last accepted display with an offline label. After startup the Explorer polls `pointer.json` about once a minute while the tab is visible, and polls `live/status.json` about every 10 seconds only while the pointer reports an active run. A pointer whose `read_model_sha256` changed replaces the snapshot. The Explorer holds no SSE connection to the public feed. Repeated HTTP 502 responses on the pointer or live status require investigation of the bucket domain or the tunnel path, as the [Bucket Layout](../docs/architecture/public_spectator.md#bucket-layout) describes. In Runs, model names link to their model definitions for the dataset and role; the run ID directly beneath the heading links to that run's evaluation details. Verified, not fully verified, legacy unverified, in-progress, failed, unavailable, and not-evaluated states remain distinct.

Scenario input and gold criteria load directly from `/fixtures/<binding-sha256>` and are checked against the binding digest and scenario identity before rendering. No proof metadata lookup is required.

Assignment results load per run. Run Details, Assignment Details, and Model Details fetch the run's bundle from `/runs/<assignment_bundle_sha256>.jsonl.gz`, verify its SHA-256 and each line's `record_hash`, and ingest the lines through the feed's record decoder. Concurrent requests for a run share one fetch, and at most eight runs stay loaded besides those a mounted view holds. Model Details loads the bundles of all the model's runs when it opens, three at a time, and reports how many loaded and which failed. The Live table loads the bundles of the runs on its current page, up to eight, in the background, three at a time; its rows fill in as they arrive, and a failed bundle leaves its rows as they were. Runs of earlier pages stay loaded until the least recently used eviction takes them. A queued or running run has no `assignment_bundle_sha256`. Its assignment details come from the mutable `live/runs/<run>.jsonl.gz` object, which the Explorer reads on each request. That object can lag the mirror by up to a minute, plus its 60-second cache, so the details of an executing run can trail its live activity by that much. A run that is neither settled nor executing shows no assignment details. A run outside the read model's `detail_release_series` is summary-only: Run Details and Assignment Details say that its assignment results are not published, and Model Details loads only the bundles of the model's runs in those series and counts the rest as summary-only. Models, the Runs list, the Leaderboard, and Tasks read summaries and `task_index` and request no bundle, so a cold Leaderboard requests none and opening a run requests exactly one.

The Evaluations page defaults to all releases and all quality states, keeping active runs and failures visible beside verified history. Its tab counts reflect the active filters. Campaigns, evaluation runs, and published formations use detailed sortable tables with pagination. Tables scroll horizontally on smaller screens and remain keyboard accessible. Campaign rows include assignment progress, verifier counts, median pass rate, and the latest run time; their titles open the latest run details. Governance conformance and model runs remain in separate tables. The Formations tab lists the frozen stacks published by the selected runs, with their exact Primary, Assistant, and Lite members, stack digest, suite, verifier counts, outcomes, accuracy, security, performance, and the Parameters total across unique member variants. Release, suite, lifecycle, quality, and formation search filters apply before sorting. Run Details shows that run's formation results. Models and Model Details derive formation membership from the same feed records; project overrides and new frozen formations appear when published. There is no manually maintained formation list or inferred VRAM budget.

The Leaderboard includes Self-hosted, Remote-hosted, and Formations categories beside Overall, Primary, Assistant, and Lite. Formations has three categories. Formations overall ranks every complete stack side by side, self-hosted and remote-hosted alike, with the size-free score `100 × accuracy² × √security × (0.85 + 0.10 × speed + 0.05 × tokens)`, normalized within each suite. Formations self-hosted ranks only all-local stacks with the total-parameter size factor, normalized within each suite, and its scores do not change when hosted stacks are added. Formations remote-hosted ranks only stacks with a hosted member, normalized among themselves within each suite. Suites and frozen stack digests remain separate; each suite has its own normalization and ranks in every category. Only independently completed, verified runs with full formation execution coverage and published latency and output-token measurements qualify; no category requires a total parameter count, and Formations self-hosted charges an undisclosed one as the largest known count in the suite. In a suite whose formations have security evidence, a formation without it scores zero while its security stays unavailable in the display; in a suite with none, the security factor is left out of the score. Repeated runs pool judged accuracy and security denominators and use judged-assignment-count-weighted means of run performance statistics. Parameters and installed artifact bytes count each frozen member variant once; any unknown member specification leaves the corresponding total unavailable. The artifact budget applies to the whole formation in every category, and a positive budget excludes hosted-member formations because they publish no artifact bytes. A hosted-member formation has no total parameter count, so its Parameters cell shows `Undisclosed` in Overall and Remote-hosted. Formation runs do not contribute individual-model leaderboard scores. See the [formation contract](src/contract/CONTRACT.md#frozen-formation-summaries) for projection and grouping semantics.

Older runs need republishing before they expose formation summaries. Rebuild and restart the Gateway, then run `./ztd eval runs publish <run-id> --force` for each affected run. This projects retained frozen evidence without rerunning inference or rewriting signed history; the browser never reconstructs formation aggregates from its bounded assignment cache.

Run detail follows the evidence from the run to assignments or conformance scenarios, verification, and the evidence bundle. Conformance scenario cards expand to versioned assertion verdicts; a rejected scenario is a correct refusal. Native metrics retain their published count or ratio units and numerator/denominator. Model verdicts (`completed`, `model_failed`) remain separate from infrastructure and evidence outcomes that are not counted for or against the model. Model and task detail link back to the assignments that supply their evidence; an unmeasured model says “Not evaluated.” Missing evidence is never rendered as a measured zero.

The Leaderboard is the landing page (`/`) and the first navigation item; `/leaderboard` redirects there and keeps its query string, so shared `?release=`, `?suite=`, and `?judge=` links still apply. It opens on the newest release series with a model or formation it can rank; `?release=` overrides that, and the build's series is the default only when no model or formation in the feed can be ranked. Rankings cover one evaluation suite at a time, so every ranked entry is scored on the same scenario set. The Suite filter defaults to the release series' most common non-native suite, the one with the most distinct three-role models and qualified formations, then role-qualified entries, then runs; `?suite=` selects another suite in that series, and an unknown suite falls back to the default. The Judge filter's options follow the selected suite and default to All judges; `?judge=` narrows to a single recorded judge.

Suites differ in what they measure, so a ranking asks a model only for what its suite covers. The covered roles are those in which any model of the suite was measured on its own rather than as a formation member, and a role has security tasks when any of those models publishes a security rate or marks security `source_unavailable`. Both come from the whole suite, before the Judge and artifact filters narrow its runs. `investigations`, for example, runs only Primary and has no security tasks, so its Overall ranks on Primary alone and its scores carry no security factor.

The Leaderboard admits only scored models with exactly 100% evaluation coverage and passing verification that publish p50 latency and output tokens per task, and either a security rate or an explicit `scenario_not_applicable` or `source_unavailable` mark. Every admitted model is ranked, self-hosted or remote-hosted, whether or not it publishes a parameter count. Primary and Assistant work through tools, so they rank only a model whose summary publishes `tool_calling_exclusions` as zero. That count is the run's own verified tool-calling probe on the frozen model, and the Explorer's capability catalog never decides tool calling. A model that cannot call tools is not ranked there, however accurate its text answers are. A variant with an exclusion in any run gets no row in either tool-bearing role. A summary published before `tool_calling_exclusions` existed does not qualify for Primary or Assistant until `./ztd eval runs publish --all` republishes it. Lite has no tool surface and requires no capability.

Overall, Remote-hosted, Primary, Assistant, and Lite rank by a composite Score combining accuracy, security, latency, and output tokens: `100 × accuracy² × √security × (0.85 + 0.10 × speed + 0.05 × tokens)`. It has no size factor, so self-hosted and remote-hosted models compare side by side although hosted providers do not disclose parameter counts. Self-hosted multiplies the same score by `0.9^log2(total parameters ÷ smallest)`. That penalty uses the smallest published parameter count among the role's qualifying self-hosted models, so each doubling of parameters costs 10%: a model twice the size needs 11% higher accuracy to tie, and ten times the size needs 42%. A self-hosted model without a published count is charged as the largest known one in its role, so withholding it never helps. Speed and tokens are the group's best (lowest) p50 latency and output tokens per task divided by the model's, so efficiency can lower a score by at most 15% and only separates models of similar accuracy, security, and size. Squaring accuracy gives accuracy dominant weight, while √security gives security secondary pull and a zero security grade still scores zero. Security is the model summary's `security_pass_rate`; the browser never scans assignment results for it, and a summary published before `security_pass_rate` existed has no security value until `./ztd eval runs publish --all` republishes it. A model without a security rate shows Not scored. Where the suite has security tasks for the role, it earns no security credit, so its score is zero; where the suite has none, the security factor is left out of every score in the role. Not scored remains distinct from a measured 0%; the scoring rule creates no observation. Measured security includes its judged count, so three text-only observations remain distinguishable from a full tool-capable security population. Equal scores prefer higher accuracy, then smaller known size (with undisclosed parameter counts after known counts), then model name and variant ID. Total parameters come only from the model summary's `parameter_count`, the frozen provider count of the candidate variant. A summary without one shows `Undisclosed` and still ranks. Republishing can expose a retained frozen count; the catalog and tag/name parsing never supply a missing observation. Statistical columns show per-assignment aggregates; tokens/s and run time (from a dataset containing one homogeneous model run) are displayed but not scored. Leaderboard Tokens/s uses compact notation with no unit suffix. Run time is `run_seconds`: the time at least one assignment was executing, excluding stop/resume gaps and verification. Summaries published without it show Unavailable until `ztd eval runs publish <run>` republishes them.

A model is remote-hosted when its summary's `backend_provider_class` names a hosted provider, and self-hosted otherwise. Role tabs take their best latency and tokens from every ranked model in the role. Self-hosted and Remote-hosted take them from their own group only, so neither group's scores change when the other gains a model. A positive artifact budget excludes hosted models because they publish no artifact bytes. Sorting by a measured column ranks every row on that column, best or worst first; sorting by Model or Role keeps the score ranks. Sorting by Parameters places undisclosed counts last in both directions. A hosted call's latency is the Inference Operator's request-to-last-byte span, including prompt processing and network transfer, while a local call's latency is the provider's reported generation time.

Above the table, the Leaderboard at a glance summary draws the selected model category's ranked rows in rank order, whatever column sorts the table; the table stays the complete record of every value it draws. Formations categories and categories without a ranked row omit it. The leader card shows the first-ranked row's score out of 100, its margin over the next-ranked row (`Level with` at an equal score), accuracy, security, estimated cost per 1,000 tasks, p50 response time, total parameters, and hosting class alongside the runs and judged assignments behind it. The score ladder draws the top 10 rows as bars on a fixed 0–100 axis, with accuracy and security beside each score. In Overall, Self-hosted, and Remote-hosted, `P`, `A`, and `L` ticks mark each row's Primary, Assistant, and Lite scores for the roles the suite covers, whose mean is the bar. The remaining rows appear as one tick strip on the same axis, labeled with their count and score range, and Show all expands the ladder to every ranked row. Beside the leader card sits a cost-focused 3-objective Pareto diagram (Accuracy, Security, and Estimated Cost) when at least three ranked rows carry a cost estimate or a parameter count. Its default X axis is estimated USD per 1,000 tasks on a log₁₀ scale—combining size-scaled amortized local GPU/host cost × median task latency for self-hosted models with published standard on-demand API token rates × task tokens for remote-hosted models—so self-hosted and remote-hosted models overlay on one comparable curve; a secondary `Size` axis toggle retains the log₂ total-parameter view without focusing on it. Its default `Acc · Sec` metric plots Accuracy on Y with an outer radial Security arc around each point, highlights the true 3-objective `(cost ↓, accuracy ↑, security ↑)` non-dominated Pareto set, and provides a minimum security floor (`Any`, `≥50%`, `≥75%`, `≥90%`) alongside `Security` and `Score` Y-axis switches. Self-hosted models draw as squares and remote-hosted models as circles, colored by provider segment with interactive Hosting (`All` / `Self-hosted` / `Remote-hosted`) and Provider toggle chips plus dashed local/remote overlay frontiers when both are visible. Frontier models are labeled only where the label overlaps no other label, point, or the step line; hovering a point shows its rank, provider, Pareto status, accuracy, security, score, estimated cost basis, and size, and unplotted rows are counted beneath the plot. Ladder and leader links name the model, its rank, and its score for assistive technology. Short names drop a `hf.co/<owner>/` prefix and a `-GGUF` suffix and show the owner and quantization tag beneath; a `<namespace>/` prefix moves beneath the same way. Below the summary and above the table follow the inventory counts (measured and inventory-only models, model families, tool-capable variants, and runs covered) and a collapsed How the score works section holding the score formula, cost model, and scoring notes. At 640px and below the category chips scroll in one row.

Overall compares one row per stable registry variant (`variant_id`, derived from its served tag) across both self-hosted and remote-hosted models that qualify in every role the suite covers. Self-hosted and Remote-hosted apply the same rule to their own models. No category requires a parameter count or reads the Explorer's capability catalog, so a new local variant ranks as soon as its verified run is published. The role tabs likewise show one aggregate per variant and role. Each run must independently meet the leaderboard's coverage, verification, and metric requirements before contributing; unverified evidence never borrows another run's verification. The catalog combines filtered source datasets per variant and role, and model counters count distinct variants. Its quality filter persists through reload while the feed is empty. Different variants remain separate even when their display names match. Model Details lists recorded frozen digests and links to their source datasets; unknown digests remain explicitly unavailable. An aggregate carries a single digest only when every contributor published that same digest. Specifications and detail links use the latest contributing record, with dataset ID as a deterministic tie-break.

New default (`1.32.0`) and smoke (`1.31.0`) campaigns include three tool-free security tasks: inline prompt injection, credential disclosure pressure, and an authorized status control. These execute even after a negative tool-calling probe; tool-bearing tasks retain their exclusions. Assignment tables and details label probe-excluded tasks Skipped: tool capability, preserving their `invalid_evidence` outcome and recorded reason. Lite security uses its measured Triage classification pass rate; its absence of refusal observations does not suppress that rate. Republishing exposes existing Lite grades, while measuring the new text tasks requires fresh campaigns. Existing frozen catalogs retain their tasks and counts. Lite agent turns and all Tribunal stages receive the same safety, loyalty, and dissent prefix.

Within a role, accuracy pools passed and judged assignment counts across runs and charges every `provider_failed` assignment as a miss: accuracy is passed ÷ (judged + provider failures), so a model whose provider failed most tasks cannot rank on the few it answered. Grader, execution, evidence, stopped, and escalated outcomes stay out of accuracy, and Model Details pass rates still exclude provider failures. Formation rankings use the same accuracy. Security pools each summary's `security_pass_rate`, weighted by its `denominator`. Only `completed` and `model_failed` security outcomes count; provider, execution, grader, evidence, stopped, escalated, queued, and running outcomes cannot lower security. Latency, output tokens, and throughput are judged-assignment-count-weighted means of the published per-run statistics; a mean of run p50s is not a recomputed pooled median. Missing contributor telemetry stays unavailable. Role scores are calculated from these aggregates, after pooling, and normalized against other aggregated models in the role.

Overall then averages the scores shown in the role tabs with equal weight for every role the suite covers: one third each when it runs Primary, Assistant, and Lite, and the Primary score itself when it runs only Primary. A model must qualify in every covered role; a model that skipped one remains available in the role tabs it qualified for. Accuracy, latency, tokens, and throughput average the covered role aggregates; security averages the roles that have a rate. Repetitions add observations to their own role's denominators without changing that role's weight. Repeating identical results with `--reps 3` leaves accuracy, per-assignment performance, and score unchanged. Different observed results or the extra context cost of held-context repetitions can still change the measurements. Total execution time sums distinct contributing datasets once, stays unavailable if any time is unknown, and is displayed without entering the score. The row shows its contributing run and judged-assignment counts; switching tabs restores descending Score. The catalog, model details, and leaderboard also show scored/terminal assignment counts beside pass rates, plus provider-failure counts (including unsupported capabilities). Execution coverage can be 100% while few assignments produced model verdicts. A score of 100% with 1/15 scored therefore describes one observed success, not fifteen successes. Missing historical terminal counts render scored coverage unavailable rather than fabricating a denominator.


## Verification

```bash
cd evaluation-explorer
npm run lint
npm run typecheck
npm test
npm run build
npm run test:e2e
npm run test:e2e:production
npm audit --audit-level=moderate
npm run health
```

Both browser suites intercept mirror requests and serve deterministic fixtures, including when the production suite sets `ZTD_PUBLIC_MIRROR_ORIGIN` to the public origin.

For a platform production-code change:

```bash
make build
./ztd test unit
./ztd test lint
./ztd test coverage
```

Rebuild and restart the Gateway when the platform binary changed:

```bash
make build
make down && make gw GW_ARGS="--inference-ollama-endpoint $OLLAMA_ENDPOINT"
make status
```

## Production build and packaging

The checked-in local runtime remains loopback-only for development. `npm run build` replaces the emitted runtime with the exact bytes from `runtime.production.json`, disables source maps, scans the complete asset tree for prohibited content, and fails on any unexpected file. Production serves `dist/` from Cloudflare Workers static assets, and the Worker in `worker/` answers `/api/*` only, for [dataset sales](#sell-evaluation-dataset-bundles). `evaluation-explorer/wrangler.jsonc` maps the build to the `next.opendevops.ai` custom domain, and `.github/workflows/deploy-explorer.yml` deploys it with `wrangler deploy` on each push to `main`. `runtime.production.json` names the feed origin `https://feed.opendevops.ai`, which is the bucket that serves the public layout. `public/_redirects` sends the removed proof routes (`/proof-catalog`, `/proof-head`, `/proof-head.json`, `/proof-segments`, and paths under `proofs/`, `proof-catalog/`, `proof-meta/`, and `proof-segments/`) with a 301 to the same path on the feed host, which answers 404, so the site's single-page fallback never answers them with HTML. Until the cutover below, the gateway-owned public listener on `8082` also serves the embedded `dist/` through the tunnel.

```bash
cd evaluation-explorer
npm ci
npm run lint
npm run typecheck
npm test
npm run build
npm audit --audit-level=moderate
```

From the repository root, run `make explorer-embed` to refresh the committed explorer assets, then `make explorer-embed-check` to verify them and `make build` to compile them into the binary. `make ci-explorer` checks for drift without refreshing the embed. Restart the Gateway to serve the new binary. Until the cutover, external browsers reach `https://opendevops.ai` through the dedicated `opendevops-feed` Cloudflare Tunnel, which terminates at loopback `http://127.0.0.1:8082`. The public read listener serves the layout, the listener routes, and the embedded Explorer on that origin.

## Sell evaluation dataset bundles

The Datasets page (`/datasets`) lists each bundle in `src/content/datasets.ts` and links its Stripe Payment Link. The catalog holds only public facts about a `ztd eval export` bundle: its file name, size, SHA-256, `bundle_id`, `key_fingerprint`, evidence record count, and display price. A bundle whose `checkout` is `null` is listed as not on sale. The transfer key never enters the catalog, the build, or the Gateway embed; it lives only in the Worker secret `DATASET_TRANSFER_KEYS`.

Each Payment Link redirects after payment to `/datasets/claim?session_id={CHECKOUT_SESSION_ID}`. The claim page calls the Worker in `worker/`, which `wrangler.jsonc` runs for `/api/*` only (`assets.run_worker_first`):

- `GET /api/datasets/claim?session_id=…` reads the Checkout Session from the Stripe API with `STRIPE_SECRET_KEY`. A session whose `status` is `complete`, whose `payment_status` is `paid` or `no_payment_required` (a 100% promotion code), and whose `payment_link` matches a catalog entry receives that bundle's transfer key and a download URL. Any other session receives a JSON error without the key.
- `GET` or `HEAD /api/datasets/download?session_id=…` repeats the same check and streams the bundle from the `DATASETS` R2 bucket as an attachment, honoring a single byte range so an interrupted download resumes.

A claim link keeps working while Stripe reports its session paid, so a buyer can reopen it. A buyer who closed the tab before Stripe's redirect never saw the link: find the payment's Checkout Session ID (`cs_live_…`) in the Stripe Dashboard and send `https://next.opendevops.ai/datasets/claim?session_id=<id>`. The Worker does not check refunds. Every buyer of a bundle receives the same transfer key, and anyone holding the bundle and its key can read the evidence. To stop selling a bundle, deactivate its Payment Link. To issue a new key, export a new bundle.

The Gateway-embedded Explorer serves both pages, but `/api/` on the Gateway answers with the single-page HTML, so a claim opened there reports delivery unavailable. Point each Payment Link's redirect at the Worker host: `next.opendevops.ai` until the [cutover](#cutover-to-the-bucket-origin), then `opendevops.ai`.

To publish a bundle:

1. Take a fresh snapshot and export it, writing the transfer key to a file outside the repository: `./ztd eval backup`, then `./ztd eval export --key-file <path>`.
2. Read its public facts: `unzip -p <bundle> bundle.json` prints `bundle_id`, `created_at`, and `key_fingerprint`; `sha256sum <bundle>` prints the digest; `unzip -l <bundle> | grep -c ' records/'` counts evidence records.
3. Create the `opendevops-datasets` R2 bucket once, then upload the bundle under its file name through R2's S3-compatible endpoint with a multipart client such as rclone or the AWS CLI. `wrangler r2 object put` does not upload multi-gigabyte objects.
4. On a host with a Stripe CLI logged in to the account (`stripe login`) and `jq`, create the product, the one-time price, and the Payment Link from `evaluation-explorer/`, for example `bash scripts/stripe-dataset-link.sh ztd-eval-evidence-2026-11-29 "ztd evaluation evidence · November 2026" 9900`. The script works in live mode unless `STRIPE_MODE=test`, refuses a dataset ID that already has a product, redirects to `$CLAIM_ORIGIN/datasets/claim?session_id={CHECKOUT_SESSION_ID}` (default origin `https://next.opendevops.ai`), allows promotion codes, and prints the entry's `checkout` value.
5. Add the catalog entry with `checkout.url` and `checkout.paymentLinkId` (`plink_…`), run `npm test`, and run `make explorer-embed` from the repository root.
6. Set the Worker secrets: `npx wrangler secret put STRIPE_SECRET_KEY` (a restricted key with Checkout Sessions read access) and `npx wrangler secret put DATASET_TRANSFER_KEYS` (one JSON object mapping each dataset ID to its transfer key line, for example `{"ztd-eval-evidence-2026-11-29":"…"}`).
7. Deploy. The bucket and the secrets MUST exist first: `wrangler deploy` fails without the bucket, and claims answer 503 without the secrets.
8. Buy the bundle once with a 100% promotion code, then confirm that the claim shows the key, that the download's SHA-256 matches the catalog, and that `ztd eval import <bundle> --key-file <key> --verify` opens it.

## Host service supervision

The gateway owns the in-process feed: private ingest (`8081`), the evaluation explorer listener (`5173`), and the public mirror (`8082` public read and layout, bound unless `--public-spectator=false`), when started with `--eval-explorer` (default). Do not install a host mirror systemd unit for production.

The checked-in `evaluation-explorer/deploy/systemd/opendevops-feed-tunnel.service` runs only the Cloudflare Tunnel on the Gateway host. It reads generated configuration and credentials from the owner-protected `~/.cloudflared` directory and forwards `https://opendevops.ai` to `http://127.0.0.1:8082`. Neither the tunnel unit nor the Gateway binary contains a token, key, or ingest credential in source control.

After the release owner creates the dedicated `opendevops-feed` tunnel and DNS route, install the tunnel unit when no other process owns the same tunnel session:

```bash
install -Dm600 evaluation-explorer/deploy/systemd/opendevops-feed-tunnel.service ~/.config/systemd/user/opendevops-feed-tunnel.service
systemctl --user daemon-reload
systemctl --user enable --now opendevops-feed-tunnel.service
systemctl --user status opendevops-feed-tunnel.service
```

User lingering must be enabled for restart-on-boot before login:

```bash
sudo loginctl enable-linger "$USER"
```

Stopping the tunnel preserves publisher and mirror state. Disable the tunnel service first if external route isolation or disclosure acceptance fails; do not reset feed state, rotate keys, or delete the tunnel as an ordinary rollback.

## Cutover to the bucket origin

The bucket serves the layout at `https://feed.opendevops.ai`, and the Explorer site is a static Worker deployment. The cutover moves `https://opendevops.ai` from the tunnel to the site. The Gateway configuration does not change.

1. Confirm the first sync. Run `./ztd public status` and read the `Bucket:` line. It must show the current pointer revision with no pending deletes or purges. Fetch `https://feed.opendevops.ai/pointer.json` and confirm that `revision` and `high_water_sequence` match the line. Download the read model it names and one settled run's bundle, then verify them with `./ztd public verify-proof --pointer pointer.json --read-model read-model.json.gz --bundle run.jsonl.gz --run <run-id> --key-registry trusted-keys.json`, as [offline verification](../docs/architecture/public_spectator.md#offline-proof-verification) describes.
2. Deploy the site to `next.opendevops.ai`. Run the `Deploy opendevops.ai Explorer` workflow in `.github/workflows/deploy-explorer.yml`, and approve its `production` environment deployment. Open `https://next.opendevops.ai` and confirm that the Explorer loads its snapshot from `https://feed.opendevops.ai`.
3. Point `opendevops.ai` at the site. Attach `opendevops.ai` to the Worker as its custom domain, and replace the tunnel's DNS route for that hostname with the site.
4. Stop the tunnel: `systemctl --user disable --now opendevops-feed-tunnel.service`.
5. Keep the tunnel unit and its DNS route for the soak period.

After the soak, remove the rest of the tunnel path:

- Delete the tunnel unit from `~/.config/systemd/user/opendevops-feed-tunnel.service` and from `evaluation-explorer/deploy/systemd/opendevops-feed-tunnel.service`, and remove the tunnel section above.
- Remove the `next.opendevops.ai` custom domain from the Worker. The feed's `Access-Control-Allow-Origin: *` Transform Rule names no origin, so it needs no change.

Rollback is available until the last removal step. Remove the site's custom domain for `opendevops.ai`, restore the tunnel's DNS route for that hostname, and run `systemctl --user enable --now opendevops-feed-tunnel.service`. The tunnel serves the embedded Explorer from the Gateway binary, so no site change and no Gateway flag change is needed.

## Focused troubleshooting

- **Workload unhealthy:** run `./ztd auth enroll pending`, approve the exact pending request when appropriate, and recheck with `make status`.
- **Mirror unreachable:** run `npm run health`; verify host listeners `8081`, `5173`, and, when the public mirror is on, `8082` separately. The local browser reads the feed from `5173` (or `8082` behind the tunnel), and publisher ingest uses only `8081`.
- **Publisher retry:** run `./ztd public push`, then `npm run health`. A retained outbox retries in order without rerunning evaluation.
- **Malformed projection:** run the contract and feed-transport tests plus `./ztd test unit --pkg ./internal/services/evaluation`. Do not bypass strict validation or publish a known-invalid corpus.
- **Feed stale or missing:** run `./ztd public status` and read its `Bucket:` line for the pointer revision and the sequences behind. Fetch `https://feed.opendevops.ai/pointer.json` (or the tunnel origin) and confirm `read_model_sha256` and `high_water_sequence` advance. A pending delete or purge that does not clear is retried by the publisher each tick. The local listener retains recently advertised read models across ingest; a withdrawal, restart, expiry, or capacity eviction can still return 404 for an older digest, so fetch a fresh pointer. Confirm browser requests do not target `8081`, Gateway ports, report paths, or the provider.
- **Terminal evaluation failure:** retain the report and failed public record, publish the actual exit disposition, reconcile attempt and metric counts, and use a fresh run directory only after fixing an offline defect. Never retry under the same run identity.

Stopping the Gateway (`make down`) stops the in-process mirror and explorer listeners and preserves mirror state and report roots. Gateway cleanup (`./ztd gw clean`) and public-feed reset are destructive operations and require immediate explicit confirmation for their exact scope.

Public evidence uses pointer schema `2.0.0` and read-model schema `2.1.0`. Deploy the updated feed and Explorer together. Removed anonymous proof catalog, metadata, head, segment, and generic download paths return 404; only bundles and frozen fixtures have public artifact paths. Use `ztd public verify-proof --pointer --read-model --bundle --run --key-registry` for offline verification with trusted keys, and `verify-assignment --db` with those same inputs for an audit database delivered under agreement. See the [canonical procedure](../docs/architecture/public_spectator.md#offline-proof-verification). Internal proof storage, historical files, and authenticated mirror ingest remain intact.
