#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# Startup and self-healing bootstrap script for ztd Governance Gateway on Cloud VMs.
# Executed by Compute Engine metadata_startup_script on instance boot.

set -euo pipefail

echo "[ztd-init] Initializing cloud gateway host environment..."

# 1. Ensure swapfile for memory stability (INV-DEPLOY-HOST-03)
if [ ! -f /swapfile ]; then
    echo "[ztd-init] Provisioning 1GB swapfile..."
    fallocate -l 1G /swapfile 2>/dev/null || dd if=/dev/zero of=/swapfile bs=1M count=1024
    chmod 600 /swapfile
    mkswap /swapfile
    swapon /swapfile
    echo '/swapfile none swap sw 0 0' >> /etc/fstab
fi

# 2. Prepare directories and permissions
mkdir -p /run/ztd /root/.ssh
chmod 700 /root/.ssh
chmod 755 /run/ztd

# 3. Provision dedicated host Ed25519 key for OS keystore seal (INV-ENC-STORE-01)
if [ ! -f /root/.ssh/id_ed25519 ]; then
    echo "[ztd-init] Generating host Ed25519 key for keystore master key seal..."
    ssh-keygen -t ed25519 -N "" -f /root/.ssh/id_ed25519 -C "ztd-gateway-keystore"
fi

# 4. GCP NAT addresses are not assigned to a local interface, so cert-mode full
# never sees them. Record the metadata external IP (and configured public DNS
# hostname) in /etc/hosts and pin the public base URL and passkey RP config
# (INV-DEPLOY-NET-03).
PUBLIC_IP=""
PUBLIC_HOSTNAME=""
GATEWAY_POSTURE="doctrine"
POLICY_GUARD="false"
POLICY_GUARD_PROFILE="devops"
PUBLIC_SPECTATOR="false"
if command -v curl >/dev/null 2>&1; then
    PUBLIC_IP="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/network-interfaces/0/access-configs/0/external-ip" || true)"
    PUBLIC_HOSTNAME="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/attributes/ztd-public-hostname" || true)"
    METADATA_POSTURE="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/attributes/ztd-gateway-posture" || true)"
    if [ -n "$METADATA_POSTURE" ]; then
        GATEWAY_POSTURE="$METADATA_POSTURE"
    fi
    METADATA_POLICY_GUARD="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/attributes/ztd-policy-guard" || true)"
    if [ "$METADATA_POLICY_GUARD" = "true" ]; then
        POLICY_GUARD="true"
    fi
    METADATA_POLICY_GUARD_PROFILE="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/attributes/ztd-policy-guard-profile" || true)"
    if [ -n "$METADATA_POLICY_GUARD_PROFILE" ]; then
        POLICY_GUARD_PROFILE="$METADATA_POLICY_GUARD_PROFILE"
    fi
    METADATA_SPECTATOR="$(curl -fsS -m 2 -H "Metadata-Flavor: Google" \
        "http://metadata.google.internal/computeMetadata/v1/instance/attributes/ztd-public-spectator" || true)"
    if [ "$METADATA_SPECTATOR" = "true" ]; then
        PUBLIC_SPECTATOR="true"
    fi
fi

PUBLIC_HOST_ARGS=""
if [[ "$PUBLIC_IP" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
    sed -i '/[[:space:]]ztd-gateway-public$/d' /etc/hosts
    if [ -n "$PUBLIC_HOSTNAME" ]; then
        echo "[ztd-init] Recording external IP ${PUBLIC_IP} and hostname ${PUBLIC_HOSTNAME} for certificate SANs"
        printf '%s %s ztd-gateway-public\n' "$PUBLIC_IP" "$PUBLIC_HOSTNAME" >> /etc/hosts
        PUBLIC_HOST_ARGS="--public-base-url https://${PUBLIC_HOSTNAME}:8443 --passkey-rp-id ${PUBLIC_HOSTNAME} --passkey-rp-origin https://${PUBLIC_HOSTNAME}:8443"
    else
        echo "[ztd-init] Recording external IP ${PUBLIC_IP} for certificate SANs"
        printf '%s ztd-gateway-public\n' "$PUBLIC_IP" >> /etc/hosts
        PUBLIC_HOST_ARGS="--public-base-url https://${PUBLIC_IP}:8443"
    fi
else
    echo "[ztd-init] No GCP external IP detected; serving certificate uses local identity only"
    PUBLIC_IP=""
fi

# One argv line. An unquoted heredoc discards backslash-newline continuations.
# systemd has no terminal, so this unit does not print a recovery key.
# Losing this VM's OS key store destroys the gateway. To keep an offline copy,
# run the first `ztd gw start` from an SSH terminal and save the key it prints.
EXEC_START="/usr/local/bin/ztd gw start --follow --accept-unrecoverable --listen-host 0.0.0.0 --https-port 8443 --cert-mode full"
if [ -n "$PUBLIC_HOST_ARGS" ]; then
    EXEC_START="${EXEC_START} ${PUBLIC_HOST_ARGS}"
fi
if [ "$PUBLIC_SPECTATOR" = "true" ]; then
    EXEC_START="${EXEC_START} --public-spectator=true --public-spectator-public-listen 127.0.0.1:8082 --public-spectator-private-listen 127.0.0.1:8081 --public-spectator-trusted-proxy-cidr 127.0.0.1/32"
else
    EXEC_START="${EXEC_START} --public-spectator=false"
fi
EXEC_START="${EXEC_START} --posture ${GATEWAY_POSTURE}"
if [ "$POLICY_GUARD" = "true" ]; then
    EXEC_START="${EXEC_START} --policy-guard --policy-guard-profile ${POLICY_GUARD_PROFILE}"
fi

# 5. Install self-healing systemd service
echo "[ztd-init] Writing systemd unit /etc/systemd/system/ztd-gateway.service..."
cat << EOF > /etc/systemd/system/ztd-gateway.service
[Unit]
Description=ztd Governance Gateway
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=/root
Environment=SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock
RuntimeDirectory=ztd

# Ensure host key exists and launch persistent ssh-agent socket for keystore master key seal
ExecStartPre=/bin/sh -c 'if [ ! -f /root/.ssh/id_ed25519 ]; then ssh-keygen -t ed25519 -N "" -f /root/.ssh/id_ed25519 -C "ztd-gateway-keystore"; fi'
# pkill runs alone. The agent command also contains the socket path, and a
# combined command line matches the pattern and SIGTERMs this script.
ExecStartPre=/bin/sh -c 'pkill -u root -f "ssh-agent -a /run/ztd/ssh-agent.soc[k]" || true; rm -f /run/ztd/ssh-agent.sock'
ExecStartPre=/bin/sh -c 'ssh-agent -a /run/ztd/ssh-agent.sock && SSH_AUTH_SOCK=/run/ztd/ssh-agent.sock ssh-add /root/.ssh/id_ed25519'

ExecStart=${EXEC_START}

Restart=always
RestartSec=5s
LimitNOFILE=65536

StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable ztd-gateway

# 6. Start service immediately if binary is already present
if [ -x /usr/local/bin/ztd ]; then
    echo "[ztd-init] ztd binary detected at /usr/local/bin/ztd, restarting service..."
    systemctl restart ztd-gateway
else
    echo "[ztd-init] ztd binary not yet installed at /usr/local/bin/ztd; service enabled for start upon deployment."
fi

echo "[ztd-init] Cloud gateway initialization complete."

