---
doc_id: connect_frontend_to_gateway
title: Connect Frontend to Gateway
audience: frontend developers integrating with ztd
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - docs/guides/connect_frontend_to_gateway.md
  - internal/services/gateway/
related:
  - docs/guides/build_frontend.md
  - docs/guides/lovable.md
  - docs/guides/cloudflare_tunnel.md
  - docs/architecture/auth.md
  - docs/architecture/gateway.md
when_to_read: Connecting a browser-based frontend application to the ztd Gateway via WebAuthn passkeys, CORS, SSE, and session authentication.
do_not_use_for:
  - Building a frontend from scratch (docs/guides/build_frontend.md)
  - Gateway deployment topology (docs/guides/build_gateway.md)
  - Application-to-gateway connectivity (docs/guides/connect_apps_to_gateway.md)
---

# Connect Frontend to Gateway

## Purpose

This guide describes how browser-hosted, JavaScript-based frontend applications authenticate with the ztd Gateway via WebAuthn passkeys, establish HTTPS connections, receive Server-Sent Events (SSE), approve suspended transactions, and manage credentials.

For zero-CORS, zero-proxy static web apps, host the frontend directly on the Gateway under `/apps/<name>/` via `./ztd gw ui install <name> <dir>` and import the embedded browser SDK from `/.well-known/ztd/client.js` (`createZtdClient`); same-origin apps share the Gateway HTTPS origin so passkeys, HttpOnly cookies, and SSE work without CORS or third-party cookie configuration (see [Zero-Friction Same-Origin UI Apps](build_frontend.md#zero-friction-same-origin-ui-apps)).

For cross-origin single-origin local development, the `./ztd gw connect <frontend-origin>` workflow automates CORS and passkey configuration, certificate trust installation, and HTTPS verification. Advanced deployments use `./ztd gw start` flags for multi-origin scenarios. For public-tunnel exposure, see [Cloudflare Tunnel Integration](cloudflare_tunnel.md) and `./ztd gw tunnel`.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

### API routing and authentication (`INV-FE-AUTH`)

| ID | Rule |
| :--- | :--- |
| INV-FE-AUTH-01 | Browser-accessible routes requiring web sessions MUST use `GET /api/v1/users/me`, `GET /api/v1/auth/sessions/me`, `GET /api/v1/auth/passkeys`, `DELETE /api/v1/auth/passkeys/{credentialId}`, `GET /api/v1/approvals`, `GET /api/v1/approvals/{txHash}/challenge`, `POST /api/v1/approvals/{txHash}/verify`, `GET /api/v1/sse/stream`, and `GET /api/v1/sse/events`. The SSE routes also accept CLI mTLS callers (`RouteAuthDual`); Operator and application certificates are rejected at the mTLS identity route allowlist. |
| INV-FE-AUTH-02 | Public endpoints (no auth required) MUST include console passkey registration and authentication challenges and verifies, enrollment passkey registration challenge and verify, bootstrap status, enrollment token validation, logout, and the CLI recovery request, status, and complete routes. The CLI recovery approve route requires a web session. |
| INV-FE-AUTH-03 | Every WebSession-authenticated call MUST include `credentials: 'include'` in the fetch options so the Gateway's `ztd_web_session_cookie` is sent. |
| INV-FE-AUTH-04 | API responses MUST be interpreted through HTTP status codes: 200 (success), 401 (not authenticated, redirect to login), 403 (forbidden by policy), 404 (not found), 409 (conflict), 410 (expired token), 5xx (server error). |

### Cookie and CORS behavior (`INV-FE-CORS`)

| ID | Rule |
| :--- | :--- |
| INV-FE-CORS-01 | The Gateway sets `ztd_web_session_cookie` after successful passkey verification. The cookie is always `HttpOnly` and `Secure`. |
| INV-FE-CORS-02 | When no cross-origin origins are configured, the cookie uses `SameSite=Lax`. When `--cors-origin` is non-empty, the cookie uses `SameSite=None`. |
| INV-FE-CORS-03 | The Gateway CORS middleware reflects a request origin in `Access-Control-Allow-Origin` and sets `Access-Control-Allow-Credentials: true` when it matches the allowed set. Matching is case-insensitive and ignores a trailing slash, and `Vary: Origin` is always set. |
| INV-FE-CORS-04 | The CORS-origin list is configured at Gateway startup via `--cors-origin`. Changes require a Gateway restart. |

### WebAuthn flows (`INV-FE-WA`)

| ID | Rule |
| :--- | :--- |
| INV-FE-WA-01 | WebAuthn challenges are base64url-encoded by the Gateway; the frontend MUST decode them to `ArrayBuffer` before calling browser credential APIs. Responses MUST be re-encoded before sending to Gateway verify endpoints. |
| INV-FE-WA-02 | The RP ID MUST be the hostname of the frontend page's origin or a registrable parent domain of it that is not a public suffix, or browser ceremonies fail. Loopback origins use `localhost`. Derivation and validation live in `internal/cli/browserorigin/origin.go`. |
| INV-FE-WA-03 | The console registration route permits only the first credential per user. Subsequent credentials MUST be added via the CLI token-gated enrollment flow (`ztd auth enroll user`). |
| INV-FE-WA-04 | Approval WebAuthn ceremonies (for suspended transactions) do NOT create a new WebSession; they issue an `EventReceipt` that resumes execution. |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Browser credential flows | `internal/services/gateway/passkey_service_http.go` | Register and authenticate challenges, WebAuthn verification |
| CORS and session cookie behavior | `internal/services/gateway/gateway_http_cors.go`, `internal/services/gateway/passkey_service_http.go` | CORS headers, cookie attributes, and SameSite mode |
| Web session routes | `internal/services/gateway/gateway_http_router.go`, `internal/services/gateway/gateway_auth.go` | Route registration and route classification |
| SSE endpoints | `internal/services/gateway/gateway_http_router.go`, `internal/services/gateway/sse_controller.go` | Live stream and backfill delivery |

## Procedures

### Configure the Gateway for Your Frontend Origin

For a single-origin local frontend, use the guided workflow:

```bash
./ztd gw connect https://localhost:3000
```

This command validates the origin, derives the RP ID, starts or restarts the Gateway with matching CORS and passkey settings, installs local certificate trust with consent, and verifies HTTPS and CORS against the running process.

For multi-origin or public deployments, use explicit `gw start` flags:

```bash
./ztd gw start \
  --passkey-rp-id example.com \
  --passkey-rp-name "ztd Console" \
  --passkey-rp-origin https://app.example.com \
  --cors-origin https://app.example.com
```

### Browser SDK or Centralized Fetch Wrapper

Prefer importing `createZtdClient` from the Gateway's embedded ES module (`/.well-known/ztd/client.js`, passing `{ baseUrl: 'https://gateway-host:8443' }` for cross-origin apps) over writing custom WebAuthn and SSE wrappers; see [Embedded Browser SDK](build_frontend.md#embedded-browser-sdk-well-knownztdclientjs). When writing a custom cross-origin client, include `credentials: 'include'` on all API calls:

```javascript
const API_BASE = 'https://gateway-host:8443';

async function gatewayFetch(path, options = {}) {
  const url = new URL(path, API_BASE);
  const mergedOptions = {
    ...options,
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      ...options.headers,
    },
  };
  const response = await fetch(url, mergedOptions);
  if (response.status === 401) {
    window.location.href = '/login';
  }
  return response;
}
```

### Check Authentication State

```javascript
async function initAuth() {
  const bootstrapResp = await gatewayFetch('/api/v1/auth/bootstrap/status');
  const bootstrap = await bootstrapResp.json();
  const hasOwner = bootstrap.bootstrapped;

  try {
    const userResp = await gatewayFetch('/api/v1/users/me');
    if (userResp.status === 200) {
      const user = await userResp.json();
      return { authenticated: true, user, hasOwner };
    }
  } catch (e) {
    // Unauthenticated
  }
  return { authenticated: false, hasOwner };
}
```

### WebAuthn Ceremonies and Approvals

First-time bootstrap registration (`/api/v1/auth/passkeys/console/register/*`), returning-user sign-in (`/api/v1/auth/passkeys/console/authenticate/*`), and suspended transaction approval (`/api/v1/approvals/{txHash}/challenge` and `/verify`) follow the canonical base64url WebAuthn payloads documented in [WebAuthn Flow Requirements](build_frontend.md#webauthn-flow-requirements). On registration and authentication verification, check `success: true` in the JSON body because verification failures also return HTTP 200 with `success: false`.

### SSE Live Audit Stream

Connect using native `EventSource` with credentials:

```javascript
const source = new EventSource('https://gateway-host:8443/api/v1/sse/stream', { withCredentials: true });

source.addEventListener('message', (event) => {
  const envelope = JSON.parse(event.data);
  console.log('Received audit event:', envelope);
});

source.addEventListener('error', () => {
  console.error('SSE connection error; reconnecting...');
});
```

The Gateway derives the user and WebSession from the cookie; the query string carries only `since_id`. Do not pass `user_id` or WebSession IDs in URL query parameters.

`/api/v1/sse/stream` is the live push route. `/api/v1/sse/events` is the paged JSON backfill route (`since_id` and `limit`) for catching up on missed events.

## Anti-patterns

- Omitting `credentials: 'include'` on authenticated fetch requests, causing 401 Unauthorized responses.
- Hard-coding Gateway URLs as relative paths (`/api/`) in a **cross-origin** frontend instead of the absolute HTTPS origin (relative paths work only when the app is hosted same-origin under `/apps/<name>/` via `ztd gw ui`).
- Retrying enrollment-token registration with a consumed token. The token is consumed when the verify request is accepted, before the WebAuthn attestation is checked, so a failed ceremony needs a new token (`internal/services/gateway/passkey_service_http.go`).
- Passing `user_id` or WebSession IDs in SSE stream query parameters instead of relying on the authenticated cookie.
- Dismissing certificate warnings instead of installing local root CA trust.

## Links out

- [Build a ztd-Compatible Frontend](build_frontend.md) — Comprehensive frontend building reference.
- [Connect a Lovable App](lovable.md) — Guided local Lovable development setup.
- [Cloudflare Tunnel Integration](cloudflare_tunnel.md) — Expose Gateway to public internet.
- [Connect Applications to Gateway](connect_apps_to_gateway.md) — Application SDK and agent connectivity.
- [Authentication Architecture](../architecture/auth.md) — WebAuthn passkey architecture.
