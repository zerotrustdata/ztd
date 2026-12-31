# ztd Exchange Gateway Bridge

A thin, **single-identity** adapter connecting a `ztd` Gateway (over native ML-DSA-65 TLS 1.3 mTLS) to **ztd Exchange** using one enrolled application identity (`./ztd auth enroll app ztd-exchange`) — **zero owner CLI credentials required on the bridge host**, **zero manual per-node approvals**, and **zero fragile hostname matching**:

1. **Inference Operator Status Sync:** Polls Gateway `GET /api/v1/inference/operators` over app mTLS and pushes `operator.status` updates (with cryptographically bound `external_binding_id`, live status, models, and hardware telemetry) to `POST https://ztd-exchange.lovable.app/api/public/gateway/bridge-sync`.
2. **Server-to-Server Exchange API (`--proxy-listen`, `X-Bridge-Secret`):**
   - `GET /health`
   - `POST /v1/invites` — calls Gateway `POST /api/v1/inference/invites` (hard-clamped by the Gateway to `component_kind=operator`, `capabilities=["inference"]`, `auto_approve=true`, `external_binding_id=<node_id>`) and returns a ready-to-paste `ztd operator join ztd_inv1_... --models ~/models` command.
   - `POST /v1/inference/chat` — forwards governed inference requests to Gateway `POST /api/v1/inference/dispatch` and returns verified L5 `EventReceipt` metadata.
   - `POST /v1/rentals/revoke` — immediately cancels any in-flight generation for `rental_id`.

## Security Properties

- **Single least-privileged app identity:** Uses only the enrolled `ztd-exchange` application certificate. Gateway strictly refuses non-inference capabilities (`data`, `observer`, `provenance`) on `/api/v1/inference/invites`, filters `/api/v1/inference/operators` to remote `inference`-capable Operators only, and still executes the full L1–L5 `PLATFORM_ENROLLMENT_CREATE` → `DECIDE` → `ISSUE` → `CREATE_SESSION` audit saga on every auto-admitted GPU node.
- **Cryptographic node correlation (`external_binding_id`):** The Gateway stamps `external_binding_id` from the consumed invite onto the persisted `OperatorDocument`, eliminating hostname collisions.
- **One-command revocation:** Revoking the `ztd-exchange` app on the Gateway immediately cuts off invite minting, operator listing, and inference dispatch.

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

## Provider Onboarding Flow (5 Seconds, Zero Back-and-Forth)

1. Provider clicks **Connect My GPU** in ztd Exchange → Lovable calls `POST https://bridge.opendevops.ai/v1/invites` with `{"external_binding_id": "<node_id>"}`.
2. Provider pastes the single returned command:
   ```bash
   ztd operator join ztd_inv1_... --models ~/models
   ```
3. Gateway verifies the Root CA pin + one-time key + `capabilities == ["inference"]`, executes the full L1–L5 enrollment saga automatically, stamps `external_binding_id`, and delivers the ML-DSA-65 cert.
4. Bridge syncs `operator.status` (`online`, `external_binding_id`, models, hardware) within 5 seconds → Exchange UI flips to **Online & Verified**.
