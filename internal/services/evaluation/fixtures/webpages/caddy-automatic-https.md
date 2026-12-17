Saved from: https://caddyserver.com/docs/automatic-https
Retrieved: 2026-12-14
Copyright: The Caddy Authors. License: Apache-2.0.
Excerpt: Automatic HTTPS (Overview and Activation)

## Overview

**By default, Caddy serves all sites over HTTPS.**

- Caddy serves IP addresses and local/internal hostnames over HTTPS using self-signed certificates that are automatically trusted locally (if permitted).
  - Examples: `localhost`, `127.0.0.1`
- Caddy serves public DNS names over HTTPS using certificates from a public ACME CA such as [Let's Encrypt ![](https://caddyserver.com/old/resources/images/external-link.svg)](https://letsencrypt.org/) or [ZeroSSL ![](https://caddyserver.com/old/resources/images/external-link.svg)](https://zerossl.com/).

  - Examples: `example.com`, `sub.example.com`, `*.example.com`

Caddy keeps all managed certificates renewed and redirects HTTP (default port `80`) to HTTPS (default port `443`) automatically.

**For local HTTPS:**

- Caddy may prompt for a password to install its unique root certificate into your trust store. This happens only once per root; and you can remove it at any time.
- Any client accessing the site without trusting Caddy's root CA certificate will show security errors.

**For public domain names:**

- If your domain's A/AAAA records point to your server,
- ports `80` and `443` are open externally,
- Caddy can bind to those ports ( _or_ those ports are forwarded to Caddy),
- your [data directory](https://caddyserver.com/docs/conventions#data-directory) is writeable and persistent,
- and your domain name appears somewhere relevant in the config,

then sites will be served over HTTPS automatically. You won't have to do anything else about it. It just works!

Because HTTPS utilizes a shared, public infrastructure, you as the server admin should understand the rest of the information on this page so that you can avoid unnecessary problems, troubleshoot them when they occur, and properly configure advanced deployments.

## Activation

Caddy implicitly activates automatic HTTPS when it knows a domain name (i.e. hostname) or IP address it is serving. There are various ways to tell Caddy your domain/IP, depending on how you run or configure Caddy:

- A [site address](https://caddyserver.com/docs/caddyfile/concepts#addresses) in the [Caddyfile](https://caddyserver.com/docs/caddyfile)
- A [host matcher](https://caddyserver.com/docs/json/apps/http/servers/routes/match/host/) at the top-level in the [JSON routes](https://caddyserver.com/docs/modules/http#servers/routes)
- Command line flags like [`--domain`](https://caddyserver.com/docs/command-line#caddy-file-server) or [`--from`](https://caddyserver.com/docs/command-line#caddy-reverse-proxy)
- The [automate](https://caddyserver.com/docs/json/apps/tls/certificates/automate/) certificate loader

Any of the following will prevent automatic HTTPS from being activated, either in whole or in part:

- Explicitly disabling it [via JSON](https://caddyserver.com/docs/json/apps/http/servers/automatic_https/) or [via Caddyfile](https://caddyserver.com/docs/caddyfile/options#auto-https)
- Not providing any hostnames or IP addresses in the config
- Listening exclusively on the HTTP port
- Prefixing the [site address](https://caddyserver.com/docs/caddyfile/concepts#addresses) with `http://` in the Caddyfile
- Manually loading certificates (unless [`ignore_loaded_certificates`](https://caddyserver.com/docs/json/apps/http/servers/automatic_https/ignore_loaded_certificates/) is set)
