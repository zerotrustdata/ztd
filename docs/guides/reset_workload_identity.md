---
doc_id: reset_workload_identity
title: Reset Workload Identity
audience: platform operators, administrators, developers
status: current
version: v1.19.0
last_updated: 2026-12-29
owners:
  - docs/guides/reset_workload_identity.md
  - internal/cli/cmd/operator
  - internal/cli/cmd/gw
  - internal/cli/identityreset
related:
  - docs/guides/connect_operator_to_gateway.md
  - docs/guides/unified_stack.md
  - docs/architecture/auth.md
  - docs/architecture/operator.md
when_to_read: Recovering Operator and CLI workload credentials after a Gateway CA or identity reset, or clearing stale local enrollment credentials.
do_not_use_for:
  - Operator initial bootstrap and connection (docs/guides/connect_operator_to_gateway.md)
  - Gateway reset and cleanup commands (docs/guides/build_gateway.md)
  - Authentication architecture and protocol details (docs/architecture/auth.md)
---

# Reset Workload Identity

## Overview

`./ztd gw clean` and `./ztd gw reset` stop running ztd services, offer an evaluation-evidence backup first (skip with `--skip-backup`), remove ztd root CA anchors from the OS trust store, and rename the `.ztd/` runtime directory to `.ztd-<MMDDHHMM>`. The next Gateway start generates a fresh Certificate Authority (CA). CLI credentials become invalid. Before cleaning, `gw clean` lists recorded local Operator working directories that hold a cached Gateway trust bundle and require `ztd operator reset-identity`.

`make clean` removes `bin/`, `.ztd-test-tmp/`, `.ztd-harness-*/`, test and coverage outputs, and the Go build cache. It does not remove `.ztd/` runtime directories.

## Reset a Stale Operator Identity

To reset an affected Operator working directory explicitly:

```bash
./ztd operator reset-identity --working-dir ~/.ztd-inference --yes
```

Omit `--yes` to review the actions interactively before confirmation.

The command:
1. Stops local Operators running from that directory.
2. Removes CLI session credentials, the CLI certificate and private key (including the sealed CLI identity key at `.ztd/secrets/.cli_identity.sealed`), and the cached Gateway trust bundle.
3. Preserves SQLite databases, vault keys, model files, local configuration, and logs.

Operator process discovery for reset is supported on Linux, macOS, and Windows. It targets the current user's inspectable Operator processes in the specified working directory; processes owned by another user or inaccessible to the current process are skipped. If a matching process cannot be stopped, the reset fails before removing credentials. Gateway runtime directories and symlinked identity paths are refused. An explicit reset clears local state only; it does not communicate revocation to a remote Gateway.

## Re-enroll and Start the Operator

After resetting local identities, sign in to the new Gateway instance. The Gateway MUST already be running (`./ztd gw start`):

```bash
./ztd login
```

Bare `./ztd login` creates an mTLS-only CLI identity that cannot authenticate to the Console. On headless Linux without an OS keyring, the CLI private key stays in memory inside the `SO_PEERCRED`-verified `ztd auth key-agent` session process by default; pass `--persist-cli-key` to seal the CLI identity seed at `.ztd/secrets/.cli_identity.sealed` instead. Run `./ztd login web` to install the Gateway root CA and register a passkey for the Console.

If a CLI session expires while its mTLS certificate is still valid against the same Gateway, extend the session in place with `./ztd auth refresh` instead of resetting identity. If a headless CLI loses its local credentials on an already-bootstrapped Gateway, approve its recovery request from another enrolled CLI with `./ztd auth approve-recovery <token>`, or on the Gateway host itself with `./ztd auth approve-recovery <token> --gateway-host` using proof of possession of the Gateway's keystore-sealed Root CA key. Run `./ztd auth --help` for full recovery options.

Mint a one-time Device Link Key on the Gateway host (`./ztd operator link-key`), set `LINK_KEY` to the printed `ztd_dlk_...` value, and restart the Operator with its required capabilities and working directory. `operator start` requires `--link-key` and fails closed with `ErrDeviceLinkKeyRequired` when omitted:

```bash
LINK_KEY=$(./ztd operator link-key -q)
./ztd operator start --endpoint localhost --link-key "$LINK_KEY" --capabilities inference --working-dir ~/.ztd-inference
```

From another terminal, list the pending request and approve it by request ID with `./ztd auth enroll approve <request-id> --yes`:

```bash
./ztd auth enroll pending
```

Verify connection status:

```bash
./ztd operator list
```

## Trust for Remote Operators

For a remote Operator connecting to a newly reset Gateway:

1. On the new Gateway host, mint a fresh one-time Device Link Key with `./ztd operator link-key` (or `./ztd auth link-key`). Each key embeds the new Gateway Root CA SHA-256 fingerprint and pins the TLS 1.3 handshake without copying a CA bundle first.
2. Start the remote Operator with `--endpoint <gateway-host> --link-key <key>`. A key minted on the old Gateway fails the TLS handshake with `ErrDeviceLinkKeyCAMismatch`.
3. Optionally, to pin an explicit CA bundle in addition to the Device Link Key, copy the new Gateway's `.ztd/pki/trust/ztdg-ca-bundle.pem` through a channel you trust and pass `--trust-bundle /path/to/ztdg-ca-bundle.pem`. The explicit bundle is read-only, never persisted, and overrides the bundle delivered at enrollment.

Remote working directories are never modified or reset by the local Gateway.

## Links out

- [Connect Operator to Gateway](connect_operator_to_gateway.md) — Operator enrollment and connection workflow.
- [Unified Stack Guide](unified_stack.md) — Single-host execution topology.
- [Authentication Architecture](../architecture/auth.md) — Workload identity and PKI hierarchy.
- [Operator Architecture](../architecture/operator.md) — Operator memory model and local storage.
