---
doc_id: cloud_deployment
title: Cloud VM Deployment Guide
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - examples/deploy/cloud_gateway/
  - internal/cli/cmd/gw/
  - internal/services/gateway/
  - internal/services/network/
related:
  - docs/devs/devs.md
  - docs/devs/troubleshooting.md
  - docs/architecture/gateway.md
  - docs/architecture/network.md
  - docs/architecture/public_spectator.md
  - docs/guides/cloudflare_tunnel.md
when_to_read: Deploying, configuring, automating, or operating the ztd Governance Gateway on public cloud virtual machines (GCP, AWS, DigitalOcean, Hetzner) and hosting the public spectator mirror.
do_not_use_for:
  - Gateway internal control-plane architecture and L1-L3 pipeline (docs/architecture/gateway.md)
  - SPIFFE PKI hierarchy and workload identity specifications (docs/architecture/network.md)
  - Local workstation Cloudflare Tunnel configuration (docs/guides/cloudflare_tunnel.md)
---

# Cloud VM Deployment Guide

## Purpose

Defines the architecture, requirements, and deployment procedures for running the ztd Governance Gateway (`ztd gw`) on dedicated public cloud virtual machines (e.g., Google Cloud Platform Compute Engine, AWS EC2, DigitalOcean, or Hetzner Cloud). Documents why edge serverless isolates (e.g., Cloudflare Workers) cannot host the Gateway binary directly, specifies network ingress topology and DNS requirements, provides automated Terraform infrastructure definitions, and documents how to host the public spectator mirror on a cloud VM.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Hosting and Storage Requirements (`INV-DEPLOY-HOST`)](#hosting-and-storage-requirements-inv-deploy-host)
  - [Network Ingress and TLS Integrity (`INV-DEPLOY-NET`)](#network-ingress-and-tls-integrity-inv-deploy-net)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Automated Infrastructure Provisioning (Terraform)](#automated-infrastructure-provisioning-terraform)
  - [Manual Cloud VM Provisioning (GCP CLI Example)](#manual-cloud-vm-provisioning-gcp-cli-example)
  - [Firewall and Ingress Port Configuration](#firewall-and-ingress-port-configuration)
  - [Headless Linux Keystore and Master Key Initialization](#headless-linux-keystore-and-master-key-initialization)
  - [Binary Build and Deployment](#binary-build-and-deployment)
  - [Systemd Service Supervision (Self-Healing)](#systemd-service-supervision-self-healing)
  - [Public Mirror and Spectator Ingress](#public-mirror-and-spectator-ingress)
  - [DNS and Edge Routing (Cloudflare Unproxied)](#dns-and-edge-routing-cloudflare-unproxied)
  - [Remote Owner CLI Enrollment (Dev and Production Separation)](#remote-owner-cli-enrollment-dev-and-production-separation)
  - [Remote Operator Connection](#remote-operator-connection)
  - [Ephemeral Cloud Operators (Daytona)](#ephemeral-cloud-operators-daytona)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Hosting and Storage Requirements (`INV-DEPLOY-HOST`)

| ID | Rule |
| :--- | :--- |
| INV-DEPLOY-HOST-01 | The Gateway host environment MUST provide a persistent, POSIX-compliant local filesystem for the runtime state directory (`.ztd/`). Ephemeral container runtimes or serverless execution layers (e.g., standard Cloudflare Workers) that lack persistent disk MUST NOT host the Gateway, as state loss destroys the internal PKI root, SQLite audit history, and incremental Merkle state roots. |
| INV-DEPLOY-HOST-02 | Production Gateway deployments on Linux VMs SHOULD be supervised by a process manager (such as `systemd`) configured with `Restart=always` and executing `ztd gw start --follow` to ensure process recovery, log streaming to `journalctl`, and clean signal handling. |
| INV-DEPLOY-HOST-03 | The host VM MUST provide a minimum of 2 vCPUs and 2 GB RAM (e.g., GCP `e2-small` or `e2-medium`, AWS `t4g.small` or `t3.small`) to support concurrent Operator pub/sub WebSocket streams, cryptographic signature verification, and Merkle tree state tracking. |
| INV-DEPLOY-HOST-04 | On headless Linux cloud VMs lacking desktop Secret Service D-Bus, the Gateway host MUST provision a persistent `ssh-agent` and host Ed25519 key (managed via systemd `ExecStartPre` or session bootstrap) to satisfy the OS keystore master key seal (`INV-ENC-STORE-01`). |

### Network Ingress and TLS Integrity (`INV-DEPLOY-NET`)

| ID | Rule |
| :--- | :--- |
| INV-DEPLOY-NET-01 | Cloud VM firewall rules MUST allow inbound ingress on TCP port `8443` (the single post-quantum TLS 1.3 HTTPS listener: discovery, health probes, enrollment bootstrap, API, Console web UI, MCP, and mTLS pub/sub streams). TCP port `8082` (or a dedicated TLS reverse proxy forwarding only to `127.0.0.1:8082`) SHOULD be opened only when anonymous public spectator ingress is enabled on the host. Port `22` (SSH) MUST be restricted or protected according to organizational security policy. |
| INV-DEPLOY-NET-02 | When using third-party DNS management (such as Cloudflare DNS), the Gateway record MUST be configured in DNS-only mode (unproxied / grey cloud). Upstream TLS-terminating reverse proxies MUST NOT terminate client connections on port `8443`, as this strips the client certificates required for mutual TLS (mTLS) authentication between Governed Operators and the Gateway and breaks end-to-end post-quantum TLS 1.3 (`X25519MLKEM768`) negotiation. |
| INV-DEPLOY-NET-03 | When deploying with a public IP or custom domain, `ztd gw start` MUST be invoked with `--listen-host 0.0.0.0` and `--cert-mode full`, alongside `--public-base-url https://<GATEWAY_DOMAIN_OR_PUBLIC_IP>:8443` (plus `--passkey-rp-id <GATEWAY_DOMAIN>` and `--passkey-rp-origin https://<GATEWAY_DOMAIN>:8443` when using a DNS hostname) and a matching `/etc/hosts` entry so the Gateway's serving certificate includes every routable public IP and DNS Subject Alternative Name (SAN). |
| INV-DEPLOY-NET-04 | When hosting the public spectator mirror on a cloud VM, the private ingest listener (`127.0.0.1:8081`) MUST remain unconditionally loopback-isolated (`INV-SPEC-ISO-03`). The automated Terraform startup script defaults to `--public-spectator=false` so port `8082` stays closed until explicitly enabled; when enabled, the public read listener (`:8082`) MAY be exposed directly (`0.0.0.0:8082` with `--public-spectator-allow-container-bind`) or fronted by a dedicated HTTPS reverse proxy or edge tunnel targeting `127.0.0.1:8082` without compromising the Gateway's direct unproxied mTLS port (`8443`). |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Automated Cloud Deployment | `examples/deploy/cloud_gateway/` | `terraform -chdir=examples/deploy/cloud_gateway validate` |
| Gateway startup and flags | `internal/cli/cmd/gw/gateway.go` | `./ztd gw start --help` |
| Network identity detection | `internal/services/network/identity.go` | `./ztd test unit --pkg ./internal/services/network` |
| Route authentication policy | `internal/services/gateway/gateway_auth.go` | `./ztd test unit --pkg ./internal/services/gateway --run 'TestRouteAuthRegistry\|TestAuthService\|TestAuthMiddleware'` |
| Public spectator runtime | `internal/services/gateway/public_spectator_runtime.go` | `./ztd test integration --pkg ./internal/services/gateway --run TestPublicSpectator` |
| Public mirror TLS proxy template | `examples/deploy/cloud_gateway/Caddyfile.example` | Loopback `:8082` reverse proxy with `flush_interval -1` for live `GET /stream` SSE |
| Ephemeral Daytona Operator launcher | `scripts/daytona_operator.py`, `scripts/tests/test_daytona_operator.py` | `python3 -m unittest scripts/tests/test_daytona_operator.py` |
| Systemd service specification | `examples/deploy/cloud_gateway/startup.sh`, `docs/devs/cloud_deployment.md` | Verification via unit tests and integration suites |

## Procedures

### Automated Infrastructure Provisioning (Terraform)

The recommended production approach defines infrastructure declaratively in `examples/deploy/cloud_gateway/`:

1. **Initialize Terraform**:
   ```bash
   cd examples/deploy/cloud_gateway
   terraform init
   ```

2. **Provision Infrastructure**:
   ```bash
   terraform apply \
     -var="project_id=<PROJECT_ID>" \
     -var="zone=us-central1-a" \
     -var="public_hostname=gateway.example.com" \
     -var="gateway_posture=doctrine"
   ```
   This creates:
   - Reserved static external IPv4 address (prevents SAN and DNS drift).
   - Firewall rules allowing SSH (`22`), HTTPS reverse proxy (`80`, `443`), and Gateway mTLS (`8443`), keeping loopback public mirror port `8082` closed externally.
   - Compute Engine Debian 12 instance (`e2-standard-4` with `150 GB pd-balanced` default boot disk for active concurrent evaluation waves; override `machine_type` down to `e2-medium` or `e2-standard-2` for read-only/idle hosting while keeping `pd-balanced`) with metadata attributes `enable-oslogin`, `ztd-public-hostname`, `ztd-gateway-posture`, `ztd-policy-guard`, `ztd-policy-guard-profile`, and `ztd-public-spectator` (default `false`), configured by `startup.sh`.
   - Automated systemd service configuration with self-healing keystore SSH agent initialization.
   - `startup.sh` reads the GCP metadata external IP and optional `ztd-public-hostname`, writes `<PUBLIC_IP> <PUBLIC_HOSTNAME> ztd-gateway-public` to `/etc/hosts` so `--cert-mode full` includes both the IP and DNS hostname in the serving certificate SANs (`internal/services/network/identity.go`), and passes `--public-base-url`, `--passkey-rp-id`, and `--passkey-rp-origin` accordingly. When `ztd-public-spectator=true`, it binds the public mirror on `127.0.0.1:8082` (with `--public-spectator-trusted-proxy-cidr 127.0.0.1/32`) for fronting by an unbuffered TLS reverse proxy such as Caddy (`flush_interval -1` for live `GET /stream` SSE); otherwise it passes `--public-spectator=false`.

3. **Deploy the Gateway Binary**:
   ```bash
   make deploy PROJECT_ID=<PROJECT_ID> PUBLIC_HOSTNAME=gateway.example.com
   ```
   Pass `SSH_KEY_FILE=/path/to/key` if OS Login uses a dedicated SSH key. The `deploy` target in `examples/deploy/cloud_gateway/Makefile` builds `bin/ztd-linux-amd64` (`make -C ../../.. build`), transfers it to `/usr/local/bin/ztd`, and restarts `ztd-gateway`. Because the Gateway enforces post-quantum TLS 1.3 (`X25519MLKEM768`, FIPS 203), older `curl` or OpenSSL builds without ML-KEM fail the TLS handshake (`tls: no key exchanges supported by both client and server`); verify liveness with the `ztd` CLI, a modern PQ-capable browser, or a Go 1.24+ TLS 1.3 client.

### Manual Cloud VM Provisioning (GCP CLI Example)

Alternatively, provision a Compute Engine instance manually using `gcloud`:

```bash
PROJECT_ID="<PROJECT_ID>"
ZONE="us-central1-a"
INSTANCE_NAME="ztd-gateway"

gcloud services enable compute.googleapis.com --project="${PROJECT_ID}"

gcloud compute instances create "${INSTANCE_NAME}" \
    --project="${PROJECT_ID}" \
    --zone="${ZONE}" \
    --machine-type=e2-standard-4 \
    --image-family=debian-12 \
    --image-project=debian-cloud \
    --boot-disk-type=pd-balanced \
    --boot-disk-size=150GB \
    --tags=ztd-gateway
```

### Firewall and Ingress Port Configuration

The Gateway exposes one HTTPS/mTLS port, `8443`. When hosting the public spectator mirror behind a local TLS reverse proxy (such as Caddy on ports `80` and `443` forwarding to `127.0.0.1:8082`), keep port `8082` closed externally. Configure network firewall rules to permit inbound traffic:

```bash
gcloud compute firewall-rules create allow-ztd-gateway \
    --project="${PROJECT_ID}" \
    --network=default \
    --allow=tcp:22,tcp:80,tcp:443,tcp:8443,icmp \
    --source-ranges=0.0.0.0/0 \
    --target-tags=ztd-gateway \
    --description="Allow SSH, HTTPS reverse proxy (80/443), and ztd Gateway HTTPS/mTLS (8443)"
```

### Headless Linux Keystore and Master Key Initialization

Per `INV-ENC-STORE-01`, ztd seals platform secrets (CA keys, vault key, spectator signing keys) under a 32-byte master key stored in an OS-protected store. Headless Linux servers lack desktop Secret Service D-Bus; they require an **ssh-agent seal**:

1. **For Interactive Testing in an SSH Session**:
   If executing `ztd gw start` directly from a shell session on the VM:
   ```bash
   # Ensure host has an Ed25519 identity
   if [ ! -f ~/.ssh/id_ed25519 ]; then
       ssh-keygen -t ed25519 -N "" -f ~/.ssh/id_ed25519 -C "ztd-gateway-keystore"
   fi

   # Start agent and load identity
   eval "$(ssh-agent -s)"
   ssh-add ~/.ssh/id_ed25519

   # First start prints a recovery key and waits for it to be typed back.
   /usr/local/bin/ztd gw start --public-spectator --listen-host=0.0.0.0 --capabilities data
   ```

2. **For Automated Daemon Execution**:
   Under systemd supervision, the service unit manages its own private ssh-agent socket at `/run/ztd/ssh-agent.sock` via `ExecStartPre`. The unit passes `--accept-unrecoverable` because systemd has no terminal. That keeps the only copy of the master key in this VM's OS key store. Losing the VM's ssh-agent key destroys the gateway. To keep an offline recovery key, run the first `ztd gw start` from an SSH terminal and save the key it prints before enabling the unit. See [Recovery key](../architecture/encryption.md#recovery-key).

### Binary Build and Deployment

1. On the local development machine, compile the static `linux/amd64` binary at `bin/ztd-linux-amd64` (on a `linux/amd64` host, `make build` produces the same file):
   ```bash
   make build-target GOOS=linux GOARCH=amd64
   ```

2. Transfer the executable to the cloud VM:
   ```bash
   gcloud compute scp bin/ztd-linux-amd64 "${INSTANCE_NAME}":/tmp/ztd \
       --zone="${ZONE}" \
       --project="${PROJECT_ID}"
   ```

3. Install the binary on the VM:
   ```bash
   gcloud compute ssh "${INSTANCE_NAME}" --zone="${ZONE}" --project="${PROJECT_ID}" \
       --command="sudo mv /tmp/ztd /usr/local/bin/ztd && sudo chmod +x /usr/local/bin/ztd"
   ```

### Systemd Service Supervision (Self-Healing)

To ensure the Gateway runs continuously as a system daemon and recovers automatically after reboots, create `/etc/systemd/system/ztd-gateway.service`:

```ini
[Unit]
Description=ztd Governance Gateway
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=/root
Environment=SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock
RuntimeDirectory=ztd

# Ensure host identity exists and launch dedicated ssh-agent socket for keystore seal
ExecStartPre=/bin/sh -c 'if [ ! -f /root/.ssh/id_ed25519 ]; then ssh-keygen -t ed25519 -N "" -f /root/.ssh/id_ed25519 -C "ztd-gateway-keystore"; fi'
# pkill runs alone. The agent command also contains the socket path, and a
# combined command line matches the pattern and SIGTERMs this script.
ExecStartPre=/bin/sh -c 'pkill -u root -f "ssh-agent -a /run/ztd/ssh-agent.soc[k]" || true; rm -f /run/ztd/ssh-agent.sock'
ExecStartPre=/bin/sh -c 'ssh-agent -a /run/ztd/ssh-agent.sock && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock ssh-add /root/.ssh/id_ed25519'

ExecStart=/usr/local/bin/ztd gw start \
    --follow \
    --accept-unrecoverable \
    --listen-host 0.0.0.0 \
    --https-port 8443 \
    --public-base-url https://<GATEWAY_DOMAIN>:8443 \
    --passkey-rp-id <GATEWAY_DOMAIN> \
    --passkey-rp-origin https://<GATEWAY_DOMAIN>:8443 \
    --cert-mode full \
    --public-spectator=false \
    --posture doctrine

Restart=always
RestartSec=5s
LimitNOFILE=65536

StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
```

Enable and start the service:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now ztd-gateway

# Verify daemon status and logs:
sudo systemctl status ztd-gateway
sudo journalctl -u ztd-gateway -f
```

Verify service responsiveness and serving certificate SANs on the VM:

```bash
# Confirm DNS and IP Subject Alternative Names in the Gateway serving certificate
sudo openssl x509 -in /root/.ztd/pki/issued/hub/operator-gateway.crt -noout -subject -ext subjectAltName

# Bootstrap a headless owner CLI session on the VM (mTLS-only; run ./ztd auth enroll user --help for interactive WebAuthn options)
sudo sh -c 'cd /root && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock /usr/local/bin/ztd auth enroll user --headless --persist-cli-key'
```

External HTTP probes to `https://<GATEWAY_DOMAIN>:8443/api/v1/health` require a TLS 1.3 client that supports `X25519MLKEM768` (such as the `ztd` CLI, Go 1.24+, or a modern browser). System `curl` builds linked against OpenSSL without ML-KEM support fail during TLS handshake negotiation.

### Public Mirror and Spectator Ingress

The cloud Gateway hosts the public mirror and Evaluation Explorer in-process (`--eval-explorer` enabled by default). The public read listener is bound unless `--public-spectator=false`; with it off, the explorer listener (`--eval-explorer-listen`) still serves the feed and no `8082` listener or bucket publisher starts.
- **Private Ingest**: `127.0.0.1:8081` (authenticated loopback-only ingestion per `INV-SPEC-ISO-03`)
- **Public Read & Evaluation Explorer SPA**: `127.0.0.1:8082` fronted by a local TLS reverse proxy on `:443` (recommended, keeping `:8082` closed externally), or `0.0.0.0:8082` for direct VM ingress (`INV-DEPLOY-NET-04`)

#### Ingress Topology

```text
Campaign Host (Local Workstation)
       │
       ▼ (mTLS owner push)
POST https://<GATEWAY_DOMAIN>:8443/api/v1/public-feed/batches
       │
       ▼
Cloud VM Gateway Process
 ├─ Private Ingest: 127.0.0.1:8081 (Strict Loopback Only)
 └─ Public Read:   127.0.0.1:8082 (Behind TLS Reverse Proxy on :443)
       ▲
       │ Caddy / Nginx (:443, flush_interval -1 for GET /stream SSE)
       │
 Public Anonymous Browser & Remote Mirror Probes
 https://<PUBLIC_MIRROR_DOMAIN>
```

1. **Exposing the Public Mirror**:
   - **Loopback + TLS Reverse Proxy (Recommended)**: Set `enable_public_spectator = true` (metadata `ztd-public-spectator=true`) so `startup.sh` binds `--public-spectator-public-listen 127.0.0.1:8082 --public-spectator-trusted-proxy-cidr 127.0.0.1/32`, and front `127.0.0.1:8082` with an HTTPS reverse proxy on `:443` (for example Caddy with `flush_interval -1` so `GET /stream` SSE flushes immediately). Keep TCP `8082` closed in cloud firewall rules.
   - **Direct Cloud VM Ingress**: Pass `--public-spectator-public-listen 0.0.0.0:8082 --public-spectator-allow-container-bind` and permit TCP `8082` in cloud firewall rules (`allow-ztd-gateway`). Private ingest remains strictly bound to `127.0.0.1:8081`.
   - **Optional Edge Tunnel**: Point `cloudflared` to `http://127.0.0.1:8082` if edge DDoS mitigation or custom CDN caching is desired (`INV-DEPLOY-NET-04`).
   - **Bucket Publication (Optional)**: Configure `ztd public config set --bucket-*` on the Gateway to publish the public layout to an S3-compatible bucket served from a custom domain. The bucket publisher reads the colocated mirror, so a bucket configuration on a Gateway whose mirror origin is not local is refused with an error. Bucket publishing requires `--public-spectator` (default `true`). The Gateway reads the configuration at start. The public read listener continues to serve the same layout objects. Setup is in [Public Spectator Operations Guide](../guides/public_spectator.md#publish-the-layout-to-a-bucket).
   - **Remote Mirror Pointers**: A mirror that does not hold the feed's signing key serves `pointer.json` unsigned, and `ztd public verify-proof --pointer` rejects an unsigned pointer. Verify a pointer offline only from a Gateway whose colocated publisher signed it, using `--read-model`, `--bundle`, `--run`, and independently trusted `--key-registry` or `--public-key` inputs. Anonymous proof-log and generic artifact routes are removed; cloud consumers use `runs/` and `fixtures/`. Private authenticated proof transport is unchanged.
2. **Publishing Runs and Restoring from Local Workstations**:
   Campaigns run on local development machines publish batches, probe mirror dataset presence, and read mirror bootstrap status over single-port mTLS HTTPS using the `-e / --endpoint` flag (`GET /api/v1/public-feed/snapshot?dataset=...` and `GET /api/v1/public-feed/bootstrap`), so TCP `8082` stays loopback-only behind the HTTPS reverse proxy without requiring `--mirror-origin`. Pass `--mirror-origin https://<PUBLIC_MIRROR_DOMAIN>` only when you explicitly want to probe an external public mirror origin instead of the Gateway:
   ```bash
   # Status probing over single-port HTTPS/mTLS
   ztd -e <GATEWAY_DOMAIN> public status

   # Publish or restore over single-port HTTPS/mTLS
   ztd -e <GATEWAY_DOMAIN> eval runs publish <RUN_ID>
   ztd -e <GATEWAY_DOMAIN> public restore --queue
   ```

### DNS and Edge Routing (Cloudflare Unproxied)

If using Cloudflare for domain DNS management:

1. Create a DNS `A` or `AAAA` record pointing to the VM's public IP:
   - **Type**: `A`
   - **Name**: `gateway` (e.g., `gateway.zerotrustdata.io`)
   - **IPv4 address**: `<GATEWAY_PUBLIC_IP>`
2. **Set Proxy Status to DNS only (Grey Cloud)**:
   - **MUST NOT** enable Cloudflare Proxy (Orange Cloud) for the Gateway port 8443. Cloudflare's edge proxy terminates TLS using public edge certificates, which strips the client certificate during the TLS 1.3 handshake and breaks Operator mutual authentication (`spiffe://ztd.local/`).

### Remote Owner CLI Enrollment (Dev and Production Separation)

Because `ztd` scopes both `.ztd/` state and the CLI key store (`runtimeIdentityID`) by working directory, keep a dedicated production working directory (separate from your local development repository directory) so production and local development CLI credentials never collide.

When a Cloud Gateway was bootstrapped headlessly on the VM, enroll your workstation as that same first-user owner via CLI recovery:

1. Mint a one-time Device Link Key on the Cloud Gateway host:
   ```bash
   sudo sh -c 'cd /root && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock /usr/local/bin/ztd auth link-key --quiet'
   ```
2. From a dedicated local production directory, initiate headless CLI recovery pinned to the Device Link Key (pass `--persist-cli-key` on headless Linux hosts if you want the sealed key to persist across workstation reboots):
   ```bash
   mkdir -p ~/ztd-prod && cd ~/ztd-prod
   ztd login cli --endpoint <GATEWAY_DOMAIN> --link-key <LINK_KEY>
   ```
3. Approve the printed recovery token from the Cloud Gateway host:
   ```bash
   sudo sh -c 'cd /root && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock /usr/local/bin/ztd auth approve-recovery <RECOVERY_TOKEN>'
   ```
4. Verify owner CLI access from `~/ztd-prod`:
   ```bash
   ztd -e <GATEWAY_DOMAIN> operator list
   ztd -e <GATEWAY_DOMAIN> auth link-key --quiet
   ```
5. *(Optional)* To also register a WebAuthn passkey for browser Console access on that same owner account, run `ztd login web --endpoint <GATEWAY_DOMAIN>` inside `~/ztd-prod`; it reuses the enrolled owner CLI identity, installs the Gateway Root CA into the OS trust store, and launches the passkey ceremony.

### Remote Operator Connection

Governed Operators (PEPs) establish outbound-only post-quantum mTLS WebSocket connections to the Gateway's pub/sub stream at `/api/v1/pubsub/stream` on port `8443`. Because the cloud Gateway has a public IP and unproxied DNS record, Operators on local developer workstations or remote clusters connect directly without requiring inbound ports or ingress tunnels.

1. Mint a short-lived, one-time Device Link Key on the Gateway host (pins the Gateway Root CA fingerprint during TLS 1.3 handshake; see [Connect Operator to Gateway](../guides/connect_operator_to_gateway.md)):
   ```bash
   sudo sh -c 'cd /root && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock /usr/local/bin/ztd auth link-key --quiet'
   ```
2. Start the remote Operator from any workstation or target host with that Device Link Key:
   ```bash
   ztd operator start --endpoint <GATEWAY_DOMAIN> --link-key <LINK_KEY> --capabilities data
   ```
3. Approve the pending enrollment request from an enrolled owner CLI (`ztd auth enroll pending`, then `ztd auth enroll approve <REQUEST_ID>`) or the Console, then verify governed execution with `ztd operator list` and `ztd operator run`.

All command dispatches, health heartbeats, and signed event receipts flow across the persistent outbound mTLS WebSocket channel.

### Ephemeral Cloud Operators (Daytona)

Because Governed Operators connect strictly outbound over PQ mTLS without opening inbound ports, ephemeral cloud sandboxes (such as Daytona) serve as burst execution targets for isolated CPU Data Operator fleets (`fleet_operations`, `containment`, red-team missions), isolated per-provider Hosted Inference/Judge Operators (`--role hosted --provider <provider>`), and GPU or CPU Inference Operators (`ztd-engine`, `llamacpp`, or `ollama`) while keeping the stateful Gateway on its dedicated cloud VM (`INV-DEPLOY-HOST-01`).

`scripts/daytona_operator.py` (PEP 723 `uv run --script`) automates sandbox creation, binary upload, ephemeral in-memory `ssh-agent` sealing, one-time Device Link Key and single-provider API key transfer (mode `0600` files deleted before `exec`), enrollment approval, and teardown:

```bash
# Provision and enroll one disposable CPU Data Operator (auto-stops after 30m idle)
uv run --script scripts/daytona_operator.py \
  --api-key-file /path/to/daytona.key \
  up --role data --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod --auto-approve

# Provision an isolated CPU Hosted Provider Operator (one provider API key per sandbox)
uv run --script scripts/daytona_operator.py \
  --api-key-file /path/to/daytona.key \
  up --role hosted --provider meta --provider-key-file /path/to/provider.env \
  --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod --auto-approve

# Provision an Inference Operator using built-in ZTD Engine (in-process, no external llama-server binary)
uv run --script scripts/daytona_operator.py \
  --api-key-file /path/to/daytona.key \
  up --role inference --gpu 1 --gpu-type RTX-4090 --backend ztd-engine \
  --gguf-file /path/to/model.gguf \
  --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod --auto-approve

# Provision a GPU Inference Operator with Ollama (GPU sandboxes default --auto-delete 0)
uv run --script scripts/daytona_operator.py \
  --api-key-file /path/to/daytona.key \
  up --role inference --gpu 1 --gpu-type RTX-4090 --backend ollama --pull-model gemma4:e2b \
  --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod --auto-approve

# Keep sandboxes alive during multi-hour eval waves while keeping auto-stop/auto-delete enabled
# (refreshes Daytona activity only while Operators are active and eval runs are running/queued;
# if the wave ends or the workstation crashes, Daytona auto-stop/auto-delete reclaims them automatically)
uv run --script scripts/daytona_operator.py --api-key-file /path/to/daytona.key \
  keepalive --all --interval 300 --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod --while-runs-active

# List active Daytona Operator sandboxes and cleanly terminate + delete them
uv run --script scripts/daytona_operator.py --api-key-file /path/to/daytona.key list
uv run --script scripts/daytona_operator.py --api-key-file /path/to/daytona.key \
  down --all --endpoint <GATEWAY_DOMAIN> --prod-dir ~/ztd-prod
```

Run `uv run --script scripts/daytona_operator.py up --help` for supported `--provider` values (`meta`, `openai`, `mistral`, `gemini`, `anthropic`, `nebius`, `openrouter`, `baseten`, `xai`), `--backend ztd-engine` (native in-process ZTD Engine requiring no external `llama-server` binary) and `--backend llamacpp` GGUF and System One decision-model flags (`--gguf-file`, `--gguf-url`, `--decision-only`, `--decision-model`), fleet `--count`, and idle auto-stop/auto-delete options. Because Daytona's idle timer only tracks control-plane/SDK activity and does not observe outbound-only PQ mTLS traffic, keep `--auto-stop` enabled (default `30` minutes) and run `keepalive` during active waves (or pass `--while-pid <runner_pid>`) instead of disabling auto-stop with `--auto-stop 0 --auto-delete -1`. Never pass API keys in shell history when a key file or environment variable (`DAYTONA_API_KEY`) is available (`INV-PY-SEC-03`).

## Anti-patterns

- **Hosting Gateway in Ephemeral Serverless Environments**: Running `ztd gw` inside standard Cloudflare Workers, ephemeral containers, or stateless micro-VMs without persistent local block storage causes state-root and PKI loss on container recycling.
- **Enabling Edge Proxying (Orange Cloud) on Port 8443**: Terminating TLS at an upstream CDN/edge proxy breaks end-to-end mTLS authentication for Governed Operators and CLIs.
- **Neglecting Headless Keystore Initialization**: Running `ztd gw` on a headless Linux host without `ssh-agent` or with missing SSH identity causes immediate startup failure with `ErrKeyStoreOSKeyringRequired`.
- **Conflating Gateway Ingress with Mirror Ingress**: Exposing port 8443 through an ingress proxy strips mTLS, but exposing the anonymous public mirror port 8082 through a Cloudflare Tunnel MAY be used for CDN caching and DDoS mitigation (`INV-DEPLOY-NET-04`).
- **Hardcoding Loopback in Public Deployments**: Omitting `--listen-host 0.0.0.0` or using `--cert-mode localhost` on a public server prevents remote Operators from establishing secure TLS connections.
- **Disabling Daytona Auto-Stop Instead of Running `keepalive`**: Passing `--auto-stop 0 --auto-delete -1` to `scripts/daytona_operator.py up` removes Daytona's idle reclamation safety net so crashed, rebooted, or abandoned runs keep billing indefinitely; keep `--auto-stop` enabled (default `30` minutes) and run `scripts/daytona_operator.py keepalive` during active waves.

## Links out

- [Gateway Architecture](../architecture/gateway.md) — Comprehensive specification of the Gateway PDP, routes, and operational modes.
- [Public Spectator Architecture](../architecture/public_spectator.md) — Isolated public mirror, public bundle and fixture layout, and Evaluation Explorer delivery.
- [Network Architecture](../architecture/network.md) — Detailed explanation of the SPIFFE PKI hierarchy, single-port HTTPS/mTLS topology, and post-quantum TLS transport.
- [Cloudflare Tunnel Guide](../guides/cloudflare_tunnel.md) — Operational instructions for running local gateways behind NAT using `ztd gw tunnel`.
- [Troubleshooting Guide](troubleshooting.md) — Remediation steps for network drift, certificate mismatches, and vault unlock failures.
