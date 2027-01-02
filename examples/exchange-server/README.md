# ztd Exchange Server

First-party HTTP backend serving `/api/exchange/*` alongside a `ztd` Gateway (behind a loopback reverse proxy such as Caddy) for the Evaluation Explorer `/join` workflow (see [Examples README](../README.md) and [Evaluation Explorer Runbook](../../web/evaluation-explorer/RUNBOOK.md)). Connects to the Gateway over native post-quantum ML-DSA-65 TLS 1.3 mTLS:

- **Owner CLI mTLS:** Streams Gateway SSE events (`ztd.v1.platform.approvals.changed`, `ztd.v1.operator.heartbeat.received`, and `ztd.v1.operator.status.updated.*`) with periodic reconciliation and mints single-use, short-TTL Device Link Keys (`POST /api/v1/auth/device-link-keys`) scoped to `component_kind=operator` and `external_binding_id=<listing_id>`.
- **Enrolled App mTLS (`ztd-exchange`):** Forwards rate-limited playground chat completions to Gateway `POST /api/v1/inference/dispatch` and returns verified L5 `EventReceipt` metadata.
- **Local SQLite Store:** Persists listings, hashed per-listing ownership tokens, seeded flags, and reconciled `operator_id` bindings.

## Endpoints

| Method & Path | Description |
| :--- | :--- |
| `GET /api/exchange/health` | Returns Gateway connectivity, app enrollment status, passcode requirement, online Operator count, and listings count (`503` if the local SQLite store is unavailable). |
| `GET /api/exchange/listings` | Lists persisted listings (bounded to 500 newest rows) enriched with live Gateway pending enrollment and Operator status. |
| `POST /api/exchange/listings` | Creates a listing after minting a one-time Device Link Key (`application/json` required). Returns the ready-to-paste `ztd operator start` command and a one-time 32-byte hex `owner_token`. |
| `GET /api/exchange/listings/{id}` | Returns one listing enriched with live Gateway state. |
| `POST /api/exchange/listings/{id}/link-key` | Mints a fresh one-time Device Link Key for an existing non-seeded listing. Requires `X-Exchange-Owner-Token` matching the listing's stored SHA-256 token hash (plus provider passcode if configured). |
| `POST /api/exchange/chat` | Dispatches a governed chat completion to an online inference-capable listing over enrolled app mTLS (`application/json` required). |

## Security Model

- **Provider Passcode (`--provider-passcode` / `EXCHANGE_PROVIDER_PASSCODE`):** Optional shared passcode checked in constant time (`X-Exchange-Passcode` header or JSON `passcode` field) on listing creation and link-key regeneration. When unset, the server logs a prominent startup warning to stderr; set a strong passcode for any internet-facing deployment.
- **Per-Listing Ownership Token (`owner_token` / `X-Exchange-Owner-Token`):** Each newly created listing generates a 32-byte cryptographically random hex `owner_token`, stores only its SHA-256 hex digest in SQLite (`listings.owner_token_hash`), and returns `owner_token` **once** in the `201 Created` response. Regenerating a link key via `POST /api/exchange/listings/{id}/link-key` requires a matching `X-Exchange-Owner-Token` header verified with `subtle.ConstantTimeCompare`. Seeded/featured listings (`--seed-operator`) have no owner token and always return `403 Forbidden` on link-key regeneration.
- **Owner-CLI Trust Boundary:** Like `exchange-bridge`, `exchange-server` uses the owner's enrolled CLI mTLS identity for read-only Gateway sync and Device Link Key minting. Run it only on a host trusted by the Gateway owner; enrollments still require explicit Gateway owner approval (`ztd auth enroll approve <request_id> --yes` or Console).
- **Reverse Proxy (Caddy) & Rate Limiting:** Bind `--listen` to loopback (`127.0.0.1:8788`) behind Caddy. `clientIP` ignores `X-Forwarded-For` from non-loopback peers and, for loopback proxy hops, reads the rightmost valid non-loopback IP in `X-Forwarded-For` (never the spoofable leftmost value). Fixed-window per-IP rate limiters periodically sweep expired entries and enforce a hard 10,000-bucket cap (failing closed with `429 Too Many Requests` when saturated).
- **CSRF, Headers, & Input Hardening:** All JSON POST routes enforce `Content-Type: application/json`, bounded body sizes, and 15-second read deadlines. All JSON responses include `Cache-Control: no-store` and `X-Content-Type-Options: nosniff`. Capability allowlisting restricts listings to `inference`, `provenance`, and `observer`. `models_dir`, `--public-endpoint`, and pending `request_id` values are strictly validated to prevent CLI flag or shell injection.
- **Verified L5 Receipts:** `receipt.verified` is `true` only when the returned `EventReceipt` is non-nil, signed, carries `EXECUTION_STATUS_COMPLETED`, and matches the response `transaction_id`.

## Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--listen` | `127.0.0.1:8788` | HTTP listen address behind reverse proxy (`/api/exchange/*`) |
| `--project-root` | cwd | Path to the `ztd` project root holding `.ztd/` |
| `--db-path` | `<project-root>/.ztd/exchange.db` | Path to the SQLite listings database |
| `--endpoint` | `enroll.opendevops.ai` | `ztd` Gateway mTLS endpoint to dial (may be `127.0.0.1` when co-resident with the Gateway) |
| `--public-endpoint` | `enroll.opendevops.ai` | Public Gateway hostname printed in `ztd operator start` commands and returned as `gateway_endpoint` |
| `--allow-loopback-public-endpoint` | `false` | Permit loopback/unspecified `--public-endpoint` values for local development (fails closed by default) |
| `--port` | `0` | Optional Gateway HTTPS/mTLS port override |
| `--app-name` | `ztd-exchange` | Enrolled `ztd` app identity name for governed inference dispatch |
| `--sync-interval` | `10s` | Periodic Gateway reconciliation interval |
| `--inference-timeout` | `2m` | Per-request inference timeout |
| `--provider-passcode` | `$EXCHANGE_PROVIDER_PASSCODE` | Passcode required to create listings or mint link keys |
| `--seed-operator` | none | Repeatable `operator_id|name|model` seed for featured Operators |
| `--verbose` | `false` | Enable debug logging |

## Build and Run

```bash
# 1. Enroll the application identity once from your Gateway CLI directory
./ztd -e enroll.opendevops.ai auth enroll app ztd-exchange

# 2. Build and start exchange-server behind Caddy
go build -o bin/ztd-exchange-server ./examples/exchange-server
export EXCHANGE_PROVIDER_PASSCODE="your-strong-passcode"
./bin/ztd-exchange-server \
  --project-root "$HOME/ztd-prod" \
  --listen 127.0.0.1:8788 \
  --endpoint enroll.opendevops.ai \
  --public-endpoint enroll.opendevops.ai \
  --app-name ztd-exchange
```
