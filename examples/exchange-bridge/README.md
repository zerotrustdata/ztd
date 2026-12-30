# ztd Exchange Gateway Bridge

A lightweight local bridge that connects a running `ztd` Gateway (over native ML-DSA-65 TLS 1.3 mTLS) to **ztd Exchange**:

1. **Read-only Enrollment & Operator Reporter** (owner CLI mTLS identity): pushes `enrollment.pending` and `operator.status` updates to `POST https://ztd-exchange.lovable.app/api/public/gateway/bridge-sync`. Never mints Device Link Keys and never approves enrollments.
2. **Optional Server-to-Server Inference Proxy** (`--proxy-listen`, enrolled App mTLS identity via `ztd auth enroll app`): serves `GET /health`, `POST /v1/inference/chat`, and `POST /v1/rentals/revoke` (authenticated with `X-Bridge-Secret`) and forwards governed inference requests to Gateway `POST /api/v1/inference/dispatch` with verified L5 `EventReceipt` metadata.

## Security Properties

- **Two-identity separation:** The reporter uses your read-only owner CLI mTLS session (`GET /api/v1/sse/stream`, `GET /api/v1/auth/platform-enrollments/pending`, `GET /api/v1/operators`), while the inference proxy uses a dedicated platform-enrolled application identity (`ztd auth enroll app ztd-exchange`), matching `gateway_auth.go` allowlists.
- **No direct browser exposure:** Buyers authenticate to ztd Exchange; only Exchange backend functions call the inference proxy using `X-Bridge-Secret`.
- **Automatic 7-day CLI cert renewal:** Runs `auth.CLIRenewalLoop` in the background.
- **Instant kill-switch:** `POST /v1/rentals/revoke` cancels any in-flight generation context for `rental_id` immediately.

## Prerequisites

1. A running `ztd` Gateway (`./ztd gw status`).
2. An enrolled owner CLI identity on this host (`./ztd auth enroll user`).
3. `GATEWAY_BRIDGE_SECRET` configured identically in Lovable Secrets and this host's environment.
4. *(For `--proxy-listen` inference forwarding)* An enrolled application workload identity:
   ```bash
   ./ztd -e enroll.opendevops.ai auth enroll app ztd-exchange
   ```
   *(Run from your Gateway CLI project directory; approve with `./ztd -e enroll.opendevops.ai auth enroll approve <REQUEST_ID> --yes` if required by your Gateway posture.)*

## Quick Start

### 1. Dry-run reporter (inspect mapped JSON payloads without sending)

```bash
go run ./examples/exchange-bridge --project-root "$HOME/ztd-prod" --endpoint enroll.opendevops.ai --dry-run --once
```

### 2. Build standalone binary

```bash
go build -o bin/ztd-exchange-bridge ./examples/exchange-bridge
```

### 3. Run Reporter + Inference Proxy together

```bash
export GATEWAY_BRIDGE_SECRET="your-shared-secret"
# Optional: instant alert on Slack/Discord/ntfy.sh when an Operator requests enrollment
# export OWNER_NOTIFY_WEBHOOK_URL="https://discord.com/api/webhooks/..."

./bin/ztd-exchange-bridge \
  --project-root "$HOME/ztd-prod" \
  --endpoint enroll.opendevops.ai \
  --proxy-listen 127.0.0.1:8787 \
  --app-name ztd-exchange
```

### 4. Expose the Inference Proxy over HTTPS

Put `127.0.0.1:8787` behind HTTPS (never expose plaintext HTTP to the internet):
- **Quick test tunnel:** `cloudflared tunnel --url http://127.0.0.1:8787`
- **Production:** Cloudflare Tunnel or Caddy/Nginx reverse proxy at `https://bridge.opendevops.ai` → `127.0.0.1:8787`.

Set `GATEWAY_INFERENCE_BRIDGE_URL` in Lovable Secrets to that HTTPS base URL (no trailing slash).

## Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--bridge-url` | `https://ztd-exchange.lovable.app/api/public/gateway/bridge-sync` | Exchange bridge-sync HTTPS URL |
| `--endpoint` | *(from `.ztd` config)* | Optional Gateway endpoint override (`host` or `host:port`) |
| `--port` | *(from `.ztd` config)* | Optional Gateway HTTPS/mTLS port override |
| `--project-root` | *(current directory)* | Directory holding `.ztd/` CLI and app credentials |
| `--sync-interval` | `30s` | Periodic reconciliation interval (catches derived `stale` status per `INV-OP-STALE-01`) |
| `--notify-webhook` | `$OWNER_NOTIFY_WEBHOOK_URL` | Optional webhook URL alerted on new `enrollment.pending` requests |
| `--proxy-listen` | `""` *(disabled)* | Optional HTTP listen address for the inference proxy (e.g. `127.0.0.1:8787`) |
| `--app-name` | `ztd-exchange` | Enrolled ztd app identity used by `--proxy-listen` |
| `--inference-timeout` | `5m` | Per-request timeout for forwarded inference calls |
| `--once` | `false` | Run one `pending` + `operators` sync pass and exit |
| `--dry-run` | `false` | Print JSON payloads to stdout without calling the Exchange |
| `--verbose` | `false` | Enable debug logging |

## Running as a systemd User Service (Linux)

Store `GATEWAY_BRIDGE_SECRET` in an owner-only env file (`chmod 600 ~/.config/ztd-exchange-bridge.env`):

```ini
GATEWAY_BRIDGE_SECRET=your-shared-secret
# OWNER_NOTIFY_WEBHOOK_URL=https://...
```

Create `~/.config/systemd/user/ztd-exchange-bridge.service`:

```ini
[Unit]
Description=ztd Exchange Gateway Bridge
After=network-online.target

[Service]
Type=simple
WorkingDirectory=%h/ztd
EnvironmentFile=%h/.config/ztd-exchange-bridge.env
ExecStart=%h/ztd/bin/ztd-exchange-bridge --project-root %h/ztd-prod --endpoint enroll.opendevops.ai --proxy-listen 127.0.0.1:8787
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

Enable and start:

```bash
systemctl --user daemon-reload
systemctl --user enable --now ztd-exchange-bridge
journalctl --user -u ztd-exchange-bridge -f
```
