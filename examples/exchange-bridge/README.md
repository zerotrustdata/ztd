# ztd Exchange Gateway Bridge

A thin adapter connecting a `ztd` Gateway (over native ML-DSA-65 TLS 1.3 mTLS) to **ztd Exchange** using the standard `ztd` **Device Link Key (`--link-key`)** enrollment flow — zero special-case inference bypasses:

1. **Real-Time Enrollment & Operator Status Sync:** Streams Gateway SSE events (`ztd.v1.platform.approvals.changed`, `ztd.v1.operator.status.updated.*`, `ztd.v1.operator.heartbeat.received`) + periodic reconciliation and pushes `enrollment.pending` and `operator.status` updates (including `external_binding_id`, live status, models, and hardware telemetry) to `POST https://ztd-exchange.lovable.app/api/public/gateway/bridge-sync`.
2. **Server-to-Server Exchange API (`--proxy-listen`, `X-Bridge-Secret`):**
   - `GET /health`
   - `POST /v1/link-keys` — calls Gateway's standard `POST /api/v1/auth/device-link-keys` (scoped to `component_kind=operator`, requested marketplace capabilities, and `external_binding_id=<listing_id>`, 5-minute single-use TTL) and returns a ready-to-paste `ztd operator start -e ... --link-key ztd_dlk_...` command. Every enrollment still goes through standard Gateway owner approval.
   - `POST /v1/inference/chat` — forwards governed inference requests over the enrolled `ztd-exchange` App mTLS identity to Gateway `POST /api/v1/inference/dispatch` and returns verified L5 `EventReceipt` metadata.
   - `POST /v1/rentals/revoke` — immediately cancels any in-flight generation for `rental_id`.

## Security Properties

- **Owner-CLI trust boundary:** The bridge authenticates to the Gateway with the owner's enrolled CLI mTLS identity so it can stream read-only status/pending SSE events and mint scoped, short-TTL Device Link Keys (`POST /api/v1/auth/device-link-keys`). Run the bridge only on a host trusted by the Gateway owner; it never auto-approves enrollments.
- **Standard zero-trust enrollment:** Uses the exact same TLS 1.3 Root-CA-pinned one-time `ztd_dlk_...` Device Link Key and owner approval workflow (`ztd auth enroll approve` / Console) for every Operator capability (`inference`, `provenance`, `observer`).
- **Capability guard & strict input validation:** `POST /v1/link-keys` permits only marketplace capabilities (`inference`, `provenance`, `observer`), refuses `data` or `web`, enforces `Content-Type: application/json` and bounded body read deadlines on all POST routes, and rejects unsafe `models_dir` values (leading `-`, `..`, shell metacharacters) and unsafe endpoints.
- **Cryptographic listing correlation (`external_binding_id`):** The Gateway stamps `external_binding_id` from the consumed Device Link Key onto both the pending enrollment and the persisted `OperatorDocument`, eliminating fragile hostname matching.
- **Least-privileged inference dispatch:** Buyer inference executes via the separate enrolled `ztd-exchange` application identity (`POST /api/v1/inference/dispatch`), revocable independently on the Gateway, and marks receipts verified only when signed with `EXECUTION_STATUS_COMPLETED` and a matching `transaction_id`.
- **Transport security:** Both `--bridge-url` and `--notify-webhook` require `https://` (`http://localhost` / `127.0.0.1` / `::1` are allowed only when `--allow-insecure-local` is explicitly set).

## Quick Start

```bash
# 1. Enroll the app identity once (from your Gateway CLI directory)
./ztd -e enroll.opendevops.ai auth enroll app ztd-exchange

# 2. Build and run the bridge
go build -o bin/ztd-exchange-bridge ./examples/exchange-bridge
export GATEWAY_BRIDGE_SECRET="your-shared-secret"
./bin/ztd-exchange-bridge \
  --project-root "$HOME/ztd-prod" \
  --endpoint enroll.opendevops.ai \
  --proxy-listen 127.0.0.1:8787 \
  --app-name ztd-exchange
```

## Provider Onboarding Flow (1 Copy-Paste Command + Standard Approval)

1. Provider clicks **Connect Operator** in ztd Exchange → Lovable calls `POST https://bridge.g8e.ai/v1/link-keys` with `{"external_binding_id": "<listing_id>", "capabilities": ["inference"], "engine": "ztd-engine"}`.
2. Provider copies and pastes the single returned command:
   ```bash
   ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_... --inference-engine --inference-llamacpp-model-root ~/models
   ```
3. Operator connects over TLS 1.3 using the pinned link-key → Gateway creates a pending enrollment stamped with `external_binding_id` → Bridge pushes `enrollment.pending` to Lovable + notifies the owner webhook.
4. Owner approves via standard `ztd auth enroll approve <request_id> --yes` (or Console) → Operator receives its ML-DSA-65 cert → Bridge pushes `operator.status: online` → Exchange UI flips to **Online & Verified**.
