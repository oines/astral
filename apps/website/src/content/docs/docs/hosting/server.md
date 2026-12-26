---
title: "Run a Server"
description: "Deploy Astral Server on an always-on Linux host, configure HTTPS reverse proxy access, and manage the service."
---

Running Astral Server on an always-on Linux host lets you open it from any browser even when your laptop is closed, keeping chat platforms and schedules online around the clock.

## Prerequisites

- A Linux (`x86_64` or `ARM64`) host using `systemd`, with `bash`, `curl`, `python3`, `sha256sum`, `flock`, `systemctl`, and `loginctl`.
- Sign in over SSH as the OS user you want Astral to run under (a normal user is recommended; running as `root` gives Bots root permissions on that machine).

## 1. Install with one command

Run on the server (see [When GitHub is unreachable](#when-github-is-unreachable) if you need a proxy mirror):

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh | bash
```

Enter a web admin username and password when prompted (separate from your SSH password; see [Recover when locked out](/docs/hosting/security/#recover-when-locked-out) if forgotten). Once you see `Astral Server … is ready`, the background service is running with auto-start enabled and you can close SSH.

Open `http://<server-ip>:4545` in your browser to sign in, then complete [First-time setup](/docs/start/first-steps/).

## 2. Manage, upgrade, and uninstall

Run as the **same OS user** that installed Astral:

| Action | Command |
| --- | --- |
| Status / logs | `systemctl --user status astral-server.service` / `journalctl --user -u astral-server.service` |
| Start / stop / restart | `systemctl --user start\|stop\|restart astral-server.service` |
| Auto-start on boot | `systemctl --user enable\|disable astral-server.service` |

If `systemctl --user` prints `Failed to connect to bus`, see [User service manager connection failed](/docs/hosting/troubleshooting/#user-service-manager-connection-failed).

- **Upgrade:** Wait for active tasks to finish, then click **Update and restart** under **Settings → About & diagnostics**, or re-run the install command as the same user (pass the original `--root` if customized). Accounts, sessions, and computers are preserved.
- **Uninstall:** Stop active tasks and run as the original user (removes only the program and service; all data, sessions, and work files stay intact):

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh -o install-server.sh
bash install-server.sh --uninstall
```

## Use an HTTPS reverse proxy

For public access, put Astral behind a domain with HTTPS (Passkey sign-in also requires real HTTPS). With [Caddy](https://caddyserver.com/docs/install), point your domain's DNS to the server, open ports `80`/`443`, and add to `/etc/caddy/Caddyfile`:

```text title="Caddyfile"
astral.example.com {
    reverse_proxy 127.0.0.1:4545
}
```

Reload Caddy:

```sh
sudo systemctl reload caddy
```

If the reverse proxy runs on a different machine, pass `--trusted-proxy <IP-or-CIDR>` (or `ASTRAL_TRUSTED_PROXIES`) to Astral and configure the proxy to preserve `Host`, support WebSockets, and stream SSE without buffering. If hostname restriction is enabled, [allow the domain](/docs/hosting/security/#hostname-restriction) first.

To [pair a computer with a short command](/docs/computers/connect/#typing-the-command-on-another-computer), forward requests under `/s/` and `/w/` directly to Astral. Preserve the original `Host` and have the proxy set `X-Forwarded-Proto: https` for HTTPS requests. These paths contain one-time codes, so disable caching and exclude them from access logs. If your proxy requires a browser sign-in, use the full command instead.

## Common installer options

Download `install-server.sh` first, then pass options as needed:

- **Custom port or loopback only:** `bash install-server.sh --listen 127.0.0.1:4545` (or `--listen 0.0.0.0:4546`)
- **Custom install & data root:** `bash install-server.sh --root /srv/my-astral` (pass the same `--root` on future upgrades and uninstalls)
- **Disable direct remote web access:** `bash install-server.sh --allow-remote-management=false` (local reverse proxies, SSH forwarding, and computers still work)
- **Custom systemd overrides:** Use `systemctl --user edit astral-server.service` so upgrades do not overwrite your overrides.

There is currently no official Docker image for Astral Server; the Ubuntu image mentioned in the docs is only for [Container computers](/docs/computers/containers/).

## When GitHub is unreachable

Use the third-party [GH-Proxy](https://gh-proxy.com/en/docs/github-accelerator/) mirror for the installer and release downloads (checksums are still verified; pass `--github-proxy ''` later to return to direct downloads):

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://gh-proxy.org/https://github.com/oines/astral/releases/latest/download/install-server.sh \
  | bash -s -- --github-proxy https://gh-proxy.org/
```
