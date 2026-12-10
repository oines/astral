---
title: "Sign-in and security"
description: "Set up web admin sign-in, two-factor authentication, Passkeys, hostname restrictions, and lockout recovery."
---

Browser access to Astral requires the admin account. Desktop does not require signing in when opened locally—set web credentials only if you enable browser access.

## Set up web sign-in

- **Official Linux installer:** Credentials are created during installation.
- **Desktop:** Go to **Settings → Security & access → Web sign-in** to set a username and password.
- **Uninitialized standalone Server:** Sign in to the server as the OS user running Astral and run (add `--data <server-data-dir>` if customized):

```sh
astral auth setup --username admin
```

## Two-factor authentication and recovery codes

Under **Settings → Security & access → Sign-in protection**, add an authenticator app (TOTP) or a **Passkey** (Passkeys require a real [HTTPS domain](/docs/hosting/server/#use-an-https-reverse-proxy) and bind to that exact domain).

After enabling 2FA, generate and save **recovery codes** offline so losing your phone does not lock you out (each code works once). Use **Signed-in devices** to revoke unfamiliar sessions anytime.

## Recover when locked out

Astral has no email password reset. If you forget your password or lose your second factor:

- **With Desktop access:** Reset directly under **Settings → Security & access**.
- **On a standalone Server:** SSH in as the OS user running Astral and run:

```sh
astral auth reset --username admin
```

Resetting clears existing TOTP/Passkeys and signs out all web sessions so you can sign in with the new password and re-enroll 2FA; all Bots, sessions, and connected computers remain intact.

## Hostname restriction

To restrict the web UI to specific domains or IPs, enable **Restrict access hostnames** under **Settings → Security & access** and enter bare hostnames or IPs (for example `astral.example.com`—no `https://`, port, or path), keeping your current address in the list.

If a mistake causes `403 unrecognized management host`, inspect or disable the restriction from the server terminal (takes effect immediately while running without deleting the saved list):

```sh
astral config hostnames show
astral config hostnames disable
```

If the command reports that flags or environment variables control the list, update your service configuration and restart. For Bot computer and group chat boundaries, see [Permissions and privacy](/docs/start/safe-use/).
