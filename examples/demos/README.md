# Fictional organizations

Maintained, runnable target infrastructure for learning and demonstrating ztd. Each organization contains synthetic business records, related systems, sensitive data, and repeatable operational scenarios. Integration snippets live in [examples](../README.md); model evaluation fixtures live in [eval](../../eval/README.md).

Start with [Zero Trust Paper Company](zero-trust-paper-company/README.md), a small paper distributor with nine Python services sharing SQLite. Its [scenario guide](zero-trust-paper-company/SCENARIOS.md) covers a delivery investigation, purchasing, collections, HR, and retrieval boundaries.

Run the demonstration checks from the repository root:

```bash
make demos-test
```

## Guided release-cycle demo pipeline (`zerotrustdata.io/demos/`)

`make demos-record` (implemented in `scripts/demo-pipeline.py`) automatically produces all eight guided Zero Trust Paper Company feature videos displayed on `https://zerotrustdata.io/demos/`—with no external LLM API keys required:

1. **Isolated Gateway + Fresh Seed**: Spins up an ephemeral local `ztd` Gateway (`--gateway isolated`, doctrine posture) and resets Zero Trust Paper Company to its deterministic seed date so every release produces clean, reproducible evidence.
2. **Smooth 5-Act Choreography (`1600×960 @ 30fps`)**: Branded intro card → live Zero Trust Paper Company **Office Hub Web UI** (`http://127.0.0.1:9100/ui/`, "before" state) → smoothly paced VHS terminal walkthrough (`TypingSpeed 36ms`, pre-Enter and post-output reading pauses, pre-rendered step headers) → live Office Hub Web UI ("after" state reflecting actual SQLite updates) → verified outro card with the real audit chain head, joined with `ffmpeg` crossfades (`+faststart` H.264).
3. **Standard Release Cycle Automation**: `.github/workflows/release-demos.yml` and `scripts/release-demos.sh` record all eight episodes on every `v*` release tag and publish `<id>.mp4`, `<id>-poster.png`, and `demos-manifest.json` to Cloudflare R2 under `v<version>/demos/` (served by `web/website/worker.js` at `/demos/media/` with HTTP `Range` seeking).

Common commands:

```bash
make paper-ui                              # Browse the Office Hub UI locally at http://127.0.0.1:9100/ui/
make paper-ztd-app                         # Install the ztd-connected Paper Company UI at https://localhost:8443/apps/paper-co/
make demos-dry-run                         # Validate all 8 episodes and generate VHS tapes without recording
make demos-record                          # Record all 8 episodes against an isolated ephemeral Gateway
make demos-record ONLY="priya-finance"     # Record one episode
make demos-stage                           # Record and stage MP4s, posters, and demos-manifest.json
```

Episode 05 (`drew-notary-dispatch`) also automatically drives `examples/demos/zero-trust-paper-company/ztd-app/` in headless Chromium via `scripts/demo-browser-record.mjs` (CDP virtual CTAP2 WebAuthn authenticator) against an ephemeral `--posture ratify` Gateway, recording live passkey enrollment, SSE-pushed L3 Notary approval, live SQLite dispatch updates, and in-browser cryptographic audit chain verification.

## Recording a live Claude Code demo video

`make vhs SCENARIO=priya-finance` records a one-shot Claude Code session against the Zero Trust Paper Company with [VHS](https://github.com/charmbracelet/vhs) and writes `build/demos/<time>-<scenario>/demo.mp4`. The video is the real terminal, in three scenes:

1. A title card, then the typed command `ztd mcp agent run claude -- -p "<prompt>" 2>&1 | transcript`. `scripts/demo-transcript.py` renders Claude Code's event stream as it arrives: the launcher's status lines, the session header (model, the connected ztd MCP server, the governed tool count, and whether the client's own shell, file, and web tools are off), each governed tool call and its result, and the answer. Values the Gateway scrubbed before the model saw them are shown as their `{{UEI_...}}` tokens, with the scrubbed field names.
2. This take's signed receipts from `ztd audit event-receipts` for the `claude` app, and `ztd audit verify` over the events this recording added.
3. `ztd tui` on the same Gateway.

`make vhs PROMPT="I am Priya in finance. Which invoice is past due?"` records an ad hoc prompt (`TITLE="..."` sets its title card). `MODEL=<alias or ID>` picks the Claude model; the default is Claude Code's own.

Prerequisites:

- A Gateway already running from the repository root (`ztd gw start`) with an enrolled CLI. The recorder never starts or stops one, and it runs every `ztd` command from the repository root.
- Claude Code signed in. The recorder uses `CLAUDE_BIN`, then `claude` on `PATH`, then the newest VS Code extension's native binary. Claude runs headless with no settings, `CLAUDE.md`, memory, or session persistence, and only the ztd MCP tools are allowed.
- `vhs`, `ttyd`, `ffmpeg`, `python3`, and a Chromium or Chrome for VHS (`ROD_BROWSER_BIN` chooses one; otherwise VHS downloads one on first run). On Debian or Ubuntu, `sudo apt install -y ttyd`. That package also starts a `ttyd` service serving a login shell on loopback port 7681, which VHS does not use; `sudo systemctl disable --now ttyd` stops it. On Ubuntu 24.04 and later, AppArmor blocks the unprivileged user namespaces Chromium's sandbox needs, so the browser exits at startup: allow them with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`, or run the recorder with `VHS_NO_SANDBOX=true`.

The recorder resets the paper company to its opening data and reuses its server if one is already up. Before the take it verifies the whole Gateway audit chain off camera, so the on-camera check only covers what the take added. A take counts when Claude finished, made at least one governed tool call, and left a signed receipt; otherwise it is retried (`DEMO_ATTEMPTS`, default 3). Whether the answer is good is for you to judge. Each take directory also holds `stream.jsonl` (the raw event stream), `receipts.json` (this take's signed receipts), and `recording.json`, which binds the video's sha256 to the prompt, model, governed tool calls (and any client-side tool calls, which never reach the Gateway), answer, receipt transaction IDs, and audit chain head.

### Writing a scenario

`examples/demos/vhs-scenarios.json` holds the scenarios. Its top-level `brief` is appended to Claude's system prompt for every take: it describes the company, how to call its API through `run_shell_command`, how to treat scrubbed values, and the answer format. Add a scenario as one entry:

- `id`, `persona`, `role`, `domain`: what it is called and who is asking.
- `title`: the title card.
- `prompt`: the one-shot user message, in the persona's voice.
- `calls`: the endpoints the brief names for this take (`method`, `path`, `role`). Each must be answerable from the seeded data; `python3 examples/demos/zero-trust-paper-company/paper.py call GET / --role admin` lists every path.
- `model` (optional): a Claude model alias or ID for this scenario.
- `shows`: what a good take shows, for the reviewer.

`make vhs-scenarios` records every scenario in file order, or `ONLY="priya-finance morgan-compliance"` records some. It writes `build/demos/scenarios-<time>/INDEX.md` (persona, domain, link to each video, model, attempts, governed tool calls, signed receipts, audit chain head, wall time, prompt, answer, and what a good take shows) and one `<n>-<id>/` directory per take. Watch them, keep the good ones, delete the rest.

Both are local only. No CI or release workflow runs them, and they are not part of `make test`.

## Adding an organization

Give each organization a stable directory slug, its own README, fixture sources, explicit initialization/reset commands, ignored local state, and tests. Keep startup offline and dependencies small. Document the fictional business, identities, initial problems, expected effects, and limitations. Use reserved example domains and unmistakably synthetic account references; never copy production records or credentials.

Related systems must share stable record identifiers and preserve business invariants across mutations. Keep money in integer minor units, validate requests, commit related changes atomically, and make mutation retries safe. Seed dates should be relative to an explicit day so collections and scheduling exercises remain useful over time.

Application permissions and ztd governance are separate boundaries. Every organization must describe how its scripts are invoked through a supported ztd ingress, which host owns the target data, and which direct access paths remain outside that ingress. Business logs must never be presented as cryptographic ztd receipts. Keep organization state outside ztd runtime directories.

Add each organization's tests to `make demos-test`, keep them independent of a live Gateway, and update this index and the [documentation catalog](../../docs/devs/docs.md#documentation-catalog). Extract shared infrastructure only after another organization needs the same behavior.
