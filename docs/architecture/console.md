---
doc_id: console
title: Console Architecture and Development Guide
audience: maintainers and coding agents
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - web/console/
  - internal/services/gateway/console/
  - internal/services/gateway/apps_handler.go
  - internal/services/gateway/operator_browser.go
  - internal/services/gateway/operator_controller.go
  - internal/services/gateway/eval_manage_controller.go
  - internal/services/gateway/eval_manage_events.go
  - internal/services/gateway/eval_manage_service.go
  - internal/cli/cmd/eval/manage_catalog.go
  - internal/models/eval_manage.go
  - internal/tools/constgen/generate_console.go
related:
  - docs/architecture/gateway.md
  - docs/architecture/auth.md
  - docs/architecture/sse.md
  - docs/guides/build_frontend.md
  - docs/devs/devs.md
  - docs/devs/docs.md
when_to_read: Understanding, developing, testing, or changing the ztd Console — the Gateway-embedded browser frontend for passkey authentication, L3 and recovery approvals, Operator inventory and binding, and the API reference — its trust boundaries, source layout, local dev, and embed workflows.
do_not_use_for:
  - WebAuthn cryptography and session internals (see auth.md)
  - SSE persistence and replay internals (see sse.md)
  - Third-party or generated observe frontends (see docs/guides/build_observe_frontend.md)
---

# Console Architecture and Development Guide

## Purpose

The ztd Console is the platform's browser frontend. It is a React and TypeScript single-page application built from `web/console/` and embedded in the single static `ztd` binary; the Gateway serves it at `/console/` on its HTTPS port.

The console shares the Gateway's origin, communicating exclusively with the Gateway over HTTPS without CORS configuration, using a first-party `SameSite=Lax` session cookie. It does not call Operators or expose a standalone browser service.

The console covers core platform administrative operations:
- **Authentication**: First-owner passkey enrollment, passkey sign-in, and CLI-initiated passkey enrollment (`#enroll=1&token=…`).
- **Approvals**: L3 Notary approval of suspended transactions (`#approve=…`), CLI recovery approval (`#recovery=…`), and platform workload enrollment review (`#platform-enrollment=…`).
- **Operator Inventory**: List of Operators with type (`embedded` vs `remote`), capabilities, and advertised `inference_hosted_providers`, deploy commands, web session binding/unbinding, and remote Operator stop. Liveness is rendered dynamically from the Gateway's `stale_at` calculation.
- **Evaluations**: Owner-only management control plane (`?view=eval`) with dedicated Overview, Runs (results matrix, case checks, sealed transcripts, run comparison), Campaigns, Models, Suites, and Activity views backed by `web/console/src/lib/eval/` and `EvalDataProvider`, plus the full allowlisted `ztd eval` command catalog and `CommandRunner` under **Advanced**.
- **API Reference**: Native, browsable reference for the Gateway's OpenAPI 2.0 specification (`?view=api`).
- **Account**: User identity, registered passkeys, and passkey revocation.

## Quick index

- [Purpose](#purpose)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Source Layout](#source-layout)
- [Trust Boundaries](#trust-boundaries)
- [Approvals and L3 Ceremony](#approvals-and-l3-ceremony)
- [Operator Inventory and Binding](#operator-inventory-and-binding)
- [Evaluations Control Plane](#evaluations-control-plane)
- [Native API Reference View](#native-api-reference-view)
- [Same-Origin UI Apps and Browser SDK](#same-origin-ui-apps-and-browser-sdk)
- [Event Delivery and Liveness](#event-delivery-and-liveness)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number within each group; do not renumber.

### Console Operations (`INV-CONSOLE`)

| ID | Rule |
| --- | --- |
| INV-CONSOLE-01 | The console MUST be served exclusively by the Gateway at `/console/` from the embedded `internal/services/gateway/console/static` build. Its source is `web/console/`; `make console-embed` builds and refreshes the embed (including `static/ztd-client.js`), and `make console-embed-check` MUST fail when it is stale. |
| INV-CONSOLE-02 | The console MUST call only Gateway routes classified `RouteAuthNone`, `RouteAuthWebSession`, or `RouteAuthDual` in `internal/services/gateway/gateway_auth.go`. The browser MUST talk only to the Gateway. Route path strings MUST live in `web/console/src/lib/paths.ts`. |
| INV-CONSOLE-03 | The console MUST NOT send user or web-session identity as routing input. The Gateway MUST derive user and web session from the HttpOnly cookie. Operator bind and unbind requests MUST name only `operator_ids`. |
| INV-CONSOLE-04 | Every request MUST use `credentials: 'include'`; the SSE stream MUST use `EventSource` with `withCredentials: true` and MUST carry only the non-secret `since_id` cursor. |
| INV-CONSOLE-05 | Secret-bearing URL fragments (enrollment and recovery tokens) MUST be read once and cleared with `history.replaceState` before the first render. A one-time token or deep-linked approval MUST be attempted at most once per page load. |
| INV-CONSOLE-06 | The Gateway MUST serve the console with a `Content-Security-Policy` of `'self'` for default, script, style, and connect sources, `object-src 'none'`, and `frame-ancestors 'none'`. The console MUST NOT use inline scripts or `innerHTML`. |
| INV-CONSOLE-07 | Event type strings MUST come from `web/console/src/generated/events.ts`, generated by `make constants-generate` from `protocol/constants/events.json`. Unknown event types MUST be ignored. |

### Console Development (`INV-CONSOLE-DEV`)

| ID | Rule |
| --- | --- |
| INV-CONSOLE-DEV-01 | Gateway route strings MUST live only in `src/lib/paths.ts`; event type strings MUST come only from `src/generated/events.ts` through `src/lib/events.ts`. |
| INV-CONSOLE-DEV-02 | Wire-protocol logic (WebAuthn encoding, SSE normalization and reconnect, Operator liveness, fragment intents, OpenAPI reading) MUST stay in pure modules under `src/lib/` with unit tests. Components MUST hold presentation and wiring only. |
| INV-CONSOLE-DEV-03 | A change to `web/console/` MUST ship with a refreshed embed (`make console-embed`) in the same commit; the `console-tests` job in `.github/workflows/build-and-test.yml` fails when a fresh build differs from the embed. |
| INV-CONSOLE-DEV-04 | The console MUST add runtime dependencies only when the platform cannot reasonably do without them. Current runtime dependencies are `react` and `react-dom`. |

## Owned surfaces

| Claim | Path | Verify |
| --- | --- | --- |
| Console source | `web/console/src/` | `make console-lint console-test` |
| Console package and linter config | `web/console/package.json`, `web/console/.oxlintrc.json` | `make console-lint` (`tsc --noEmit` + `oxlint --deny-warnings`) |
| Standalone browser SDK | `web/console/src/sdk/client.ts`, `web/console/vite.sdk.config.ts`, `internal/services/gateway/console/console.go` (`ClientJSHandler`) | `make console-test` and `make console-embed-check` |
| Same-origin UI apps handler | `internal/services/gateway/apps_handler.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestAppsHandler` |
| Unit and component tests | `web/console/src/**/*.test.ts(x)`, `web/console/tests/` | `make console-test` |
| Embed target and drift check | `Makefile` (`console-embed`, `console-embed-check`) | `make console-embed-check` |
| Event registry generator | `internal/tools/constgen/generate_console.go` | `make constants-check` |
| Embedded build and handler | `internal/services/gateway/console/` | `./ztd test unit --pkg ./internal/services/gateway/console` |
| Generated event registry | `web/console/src/generated/events.ts` | `make constants-check` |
| Browser Operator routes | `internal/services/gateway/operator_browser.go`, `operator_controller.go` | `./ztd test unit --pkg ./internal/services/gateway --run TestOperator` |
| Eval management control plane | `internal/services/gateway/eval_manage_controller.go`, `eval_manage_events.go`, `eval_manage_service.go`, `internal/cli/cmd/eval/manage_catalog.go`, `internal/models/eval_manage.go`, `web/console/src/lib/eval/`, `web/console/src/features/evals/` | `./ztd test unit --pkg ./internal/services/gateway --run TestEvalManage` and `make console-test` |
| API reference view | `web/console/src/features/api/`, `web/console/src/lib/openapi.ts` | `make console-test` |

## Source Layout

```text
web/console/
  src/
    main.tsx              Reads URL-fragment intents, mounts providers and App
    App.tsx               Signed-out vs signed-in shell, navigation, views
    lib/                  Pure modules: paths, api (credentialed fetch), webauthn,
                          sse (normalize + GatewayStream), liveness, fragment,
                          events, enrollmentOutcome, openapi (Swagger 2.0 reader),
                          eval/* (evalClient, evalHelpers, evalTypes, typed eval
                          queries, actions, activity, results, setup, route, cache), types
    sdk/                  Standalone ES module browser SDK (client.ts) built via vite.sdk.config.ts into static/ztd-client.js
    state/                React providers: session, stream (SSE), operators,
                          approvals, eval, evalData, toast
    features/             auth (AuthScreen), operators (OperatorsView, DeployPanel),
                          approvals (ApprovalsView, ApprovedEnrollment, RecoveryCard),
                          evals (EvalsView, OverviewPage, RunsPage, RunDetail, RunCompare,
                          CaseDetail, CampaignsPage, ModelsPage, SuitesPage, ActivityPage,
                          EvalView, CommandRunner, and Advanced section views),
                          api (ApiView), account (AccountView)
    components/ui.tsx     Shared UI primitives (status pills, empty states, code lines) and formatting helpers
    styles.css            Global stylesheet
    generated/events.ts   Generated by `make constants-generate`; do not edit
  tests/                  Component tests driving App against fake Gateway
    setup.ts              Vitest `setupFiles` entry (`web/console/vite.config.ts`); loads jest-dom matchers
```

## Trust Boundaries

The console is an untrusted presentation layer with zero cryptographic keys or standing authority:

- **Authentication**: Verified by the Gateway. WebAuthn ceremonies execute in the browser; the Gateway verifies assertions and issues an HttpOnly, Secure `ztd_web_session_cookie` with `SameSite=Lax` (`SameSite=None` when the Gateway configures `AllowedOrigins`).
- **Authority**: Resides in the Gateway's governance pipeline (L1-L3) and executing Operators (L4-L5). State-changing console actions are authenticated HTTP requests evaluated by the Gateway's policy gates.

## Approvals and L3 Ceremony

The Approvals view handles human-in-the-loop decisions:

- `#approve=<tx_hash>`: Deep link that initiates a WebAuthn assertion ceremony over the suspended transaction hash. The console reads the request options from `GET /api/v1/approvals/{tx_hash}/challenge` and posts the assertion to `POST /api/v1/approvals/{tx_hash}/verify`.
- The verify request returns only after the approved transaction executes. The browser runs one WebAuthn ceremony at a time, so the view locks every decision only during a ceremony. Once the assertion is signed, the view marks that transaction `Executing…` and keeps the others approvable, because its execution may suspend another transaction, such as a Tribunal command's contextual review inference ([AI Agents](agents.md#production-tribunal-intent-deliberation-pipeline)).
- **Deny** on a suspended transaction posts `{approval_id, approved: false}` to `POST /api/v1/approvals/respond`. Denial does not prompt for a fresh WebAuthn assertion, but requires an authenticated caller; under `ratify` or `notary`, a web caller must have a registered passkey and a CLI caller must use mTLS. The Gateway resubmits the denial marker to the executing Operator; L4 rejects it with `GOVERNANCE_REJECTION_CODE_L3_DENIED`, L5 signs the rejection receipt, and the Gateway returns and publishes that receipt. Approval itself requires a WebAuthn assertion through the verify route.
- `#recovery=<token>`: Reviews a CLI recovery request (`POST /api/v1/auth/cli/recovery/approve`).
- `#platform-enrollment=<id>`: Owner review of pending workload enrollment requests (`POST /api/v1/auth/platform-enrollments/decision`). After approval, `ApprovalsView` renders an `ApprovedEnrollment` tracker that polls `GET /api/v1/auth/platform-enrollments/receipts` and `GET /api/v1/auth/platform-enrollments/enrolled` every `2s` for up to `120s` (`web/console/src/lib/enrollmentOutcome.ts`) to report whether the workload enrolled or why issuance failed.

## Operator Inventory and Binding

- **Binding**: Attaches an Operator to the browser's web session via `POST /api/v1/operators/bind` and `POST /api/v1/operators/unbind`. The Gateway updates the `bound_web_session_id` on the Operator document. Binding an Operator held by another session of the same user moves it to the current session.
- **Capabilities & Hosted Providers**: `OperatorsView` (`web/console/src/features/operators/OperatorsView.tsx`) renders Operator capabilities and, when `runtime_config.inference_hosted_providers` is non-empty, displays the Operator's advertised hosted inference providers in the inventory table. `operatorHostedProviders` trims and de-duplicates the values, and the table labels the known ids `gemini`, `anthropic`, and `openai` as `Gemini`, `Anthropic`, and `OpenAI`; any other value renders as its raw identifier.
- **Deploy**: `DeployPanel` (`web/console/src/features/operators/DeployPanel.tsx`) offers a platform selector that shows a binary download link and a matching download-and-`ztd operator start -e <host>` command. Binaries download from the console's own HTTPS origin through the public `/.well-known/ztd/bin/` route; `-p <port>` is added only when the console port is not 8443. **Generate Device Link Key** calls `POST /api/v1/auth/device-link-keys` (first user only), shows the single-use key with its expiry and TTL, and appends `--link-key <key>` to the command.
- **Remote Stop**: Calls `POST /api/v1/operators/{operator_id}/stop` over browser session auth. The Gateway accepts the request only for an active remote Operator with a live Operator session. It dispatches `ztd.v1.operator.shutdown.requested` to that session and then marks the Operator stopped. Embedded Operators cannot be stopped from the console. Termination (`POST /api/v1/operators/{operator_id}`) is not called by the console; `ztd operator terminate` calls it. The route is handled by `handleTerminateOperator`, and a POST authenticated only by a web session is rejected with 403; the request must also carry a client certificate. The owner is the authenticated caller, never a body `user_id`, and the embedded Operator cannot be terminated.
- **Dynamic Liveness**: The Gateway stamps `stale_at` on each active remote Operator record at read time and removes it from other Operators. The console derives liveness locally in `web/console/src/lib/liveness.ts` for an Operator that carries `stale_at`. Operators without `stale_at` show their stored status.
  $$\text{status} = \begin{cases} \text{active} & \text{if } \text{now} \le \text{stale\_at} \\ \text{stale} & \text{if } \text{now} > \text{stale\_at} \end{cases}$$
  A single client timer arms for the earliest future `stale_at`, avoiding polling loops.

## Evaluations Control Plane

The Evaluations view (`?view=eval`, `web/console/src/features/evals/EvalView.tsx`) provides owner-only management over the Gateway's `ztd eval` control plane (`EvalManageController` and `EvalManageService` in `internal/services/gateway/`):

- **Allowlisted Command Catalog**: At Gateway startup (`gateway.go`), `BuildManageCatalog()` (`internal/cli/cmd/eval/manage_catalog.go`) inspects the canonical `ztd eval` Cobra tree and builds a typed `models.EvalCommandCatalog` listing every visible group, leaf command, flag, destructive/long-running/stdin flags, and inline-file slots (`suites create`, `suites update`, `missions import`, `jobs check`, `query`). `GET /api/v1/eval/manage/catalog` returns this catalog; unknown commands or flags fail closed (`ErrEvalManageCommandUnknown`, `ErrEvalManageFlagUnknown`).
- **Owner-Only Authorization**: Every `/api/v1/eval/manage/*` route is classified `RouteAuthDual` in `gateway_auth.go` (accepting browser session cookie or mTLS CLI cert; app and Operator certs are excluded by route allowlists) and requires an active first-owner user (`requireActiveFirstUser`).
- **Synchronous vs Background Tasks**: `POST /api/v1/eval/manage/exec` executes short commands synchronously (default timeout `90s`, capped at `5m`), while `POST /api/v1/eval/manage/tasks` starts long-running workflows (runs, rollouts, missions, model pulls/training, backups, restores, exports, imports, compaction, conformance) asynchronously. `GET /api/v1/eval/manage/tasks`, `GET /api/v1/eval/manage/tasks/{id}`, `POST /api/v1/eval/manage/tasks/{id}/cancel`, and `DELETE /api/v1/eval/manage/tasks/{id}` track, interrupt/kill, and clean up up to 100 retained tasks, capping captured stdout/stderr at `2 MiB` per stream and inline file uploads at 8 files of `4 MiB` each.
- **Console Sections**: `EvalsView` (`web/console/src/features/evals/EvalsView.tsx`) renders URL-backed **Overview**, **Runs**, **Campaigns**, **Models**, **Suites**, **Activity**, and **Advanced** tabs backed by `EvalDataProvider` (`web/console/src/state/evalData.tsx`), `EvalProvider` (`web/console/src/state/eval.tsx`), and `web/console/src/lib/eval/`. The **Advanced** tab embeds `EvalView` (`web/console/src/features/evals/EvalView.tsx`) and `CommandRunner` for the full allowlisted command catalog (workflows, rollouts, missions, training, traces, checks, storage, and all commands).
- **Working Directory**: `EvalManageService` runs allowlisted `ztd eval` commands from the Gateway project root (parent of `.ztd/` resolved via `RuntimeFileService`) rather than the embedded Operator's isolated execution directory (`cfg.WorkDir`), falling back to `cfg.WorkDir` only when `FileSvc` is unavailable.

## Native API Reference View

The API view (`?view=api`) renders the Gateway's OpenAPI 2.0 specification (`GET /swagger/doc.json`, `RouteAuthDual`) grouped by tag with text filtering and expandable schemas under strict `'self'` CSP without external scripts.

## Same-Origin UI Apps and Browser SDK

The Gateway hosts static user- and model-built UIs same-origin under `/apps/<name>/` (`internal/services/gateway/apps_handler.go`) and serves the standalone browser SDK ES module at `/.well-known/ztd/client.js` (`console.ClientJSHandler()` in `internal/services/gateway/console/console.go`):

- **SDK Build**: `web/console/package.json` compiles `web/console/src/sdk/client.ts` through `web/console/vite.sdk.config.ts` into `static/ztd-client.js` during `make console-embed`, exporting audited WebAuthn, L3 approval, SSE, and audit-verification helpers for same-origin `/apps/<name>/` and cross-origin browser apps.
- **App Sandbox and Validation**: `newAppsHandler` enforces lowercase slug validation (`^[a-z0-9][a-z0-9-]{0,63}$`), path-traversal and symlink rejection, an allowlisted static MIME extension map (`.html`, `.js`, `.mjs`, `.css`, `.json`, `.svg`, `.png`, `.ico`, `.webp`, `.txt`), a `10 MiB` per-asset size cap, a strict `Content-Security-Policy` (sandboxed SVG CSP for `.svg` assets), and `Permissions-Policy`.

## Event Delivery and Liveness

The console opens a single SSE stream to `/api/v1/sse/stream`:
- Initial connection requests live events (`since_id=0`) and loads state over HTTP.
- Reconnections resume from the highest durable event ID with exponential backoff (1s to 30s + jitter).
- Ephemeral events (heartbeats, approval invalidations, and evaluation invalidations) carry no `id:` line and do not advance the resume cursor.
- Heartbeats (`ztd.v1.operator.heartbeat.received`) update `last_heartbeat_at` and `stale_at` in place without a request.
- Operator status events (`ztd.v1.operator.status.updated.<state>`) trigger a debounced re-list of the Operator inventory.
- Approval invalidations (`ztd.v1.platform.approvals.changed`) trigger debounced re-listing of pending transactions and enrollments. Pending approvals are also re-fetched each time the stream opens, because ephemeral events are not replayed.
- Evaluation invalidations (`ztd.v1.platform.evaluations.changed`, published by `EvaluationsChangePublisher` in `internal/services/gateway/eval_manage_events.go`) name `subject: "tasks"` or `"runs"` so `EvalDataProvider` and `ActivityPage` reload live managed tasks and run summaries without polling.

## Procedures

### Development Setup

```bash
cd web/console && npm ci
```

### Developing Against a Running Gateway

```bash
make console-embed && make build && ./ztd gw restart
```

### Running Tests

```bash
# Typecheck (tsc --noEmit) and lint (Oxlint --deny-warnings)
make console-lint

# Vitest unit and component tests
make console-test

# Gateway embedded build test
./ztd test unit --pkg ./internal/services/gateway/console
```

### Shipping Changes

1. Run `make console-embed` to build the frontend and update `internal/services/gateway/console/static/`.
2. Commit the updated static assets alongside source changes.
3. Verify with `make console-embed-check`.

## Anti-patterns

- **Direct edits to embedded assets**: Editing `internal/services/gateway/console/static/` directly instead of running `make console-embed` (`INV-CONSOLE-01`).
- **Hardcoding API paths**: Defining route strings outside `src/lib/paths.ts` (`INV-CONSOLE-DEV-01`).
- **Injecting inline scripts or `innerHTML`**: Violating CSP policies (`INV-CONSOLE-06`).
- **Polling for state changes**: Implementing periodic intervals instead of relying on SSE events (see [Event Delivery and Liveness](#event-delivery-and-liveness)). No invariant ID covers this rule.
- **Parsing wire protocols in UI components**: Bypassing pure modules in `src/lib/` (`INV-CONSOLE-DEV-02`).

## Links out

- [Gateway Architecture](gateway.md): Gateway services and protocol surfaces.
- [Authentication Architecture](auth.md): WebAuthn passkeys, sessions, and route classification.
- [SSE Streaming](sse.md): SSE event bridge and streaming protocol.
- [Developer Guidelines](../devs/devs.md): Code invariants and standards.
- [Documentation Guide](../devs/docs.md): Documentation rules and procedures.
