---
title: "Troubleshooting"
description: "Diagnose sign-in, model, computer, container, and chat platform issues by symptom."
---

## The page will not open or sign-in fails

### Browser cannot connect

Check the service on your Linux server:

```sh
systemctl --user status astral-server.service
```

- Not running: run `systemctl --user start astral-server.service`, and inspect errors with `journalctl --user -u astral-server.service`.
- Running: test `curl http://127.0.0.1:4545/health` on the server itself. If local curl succeeds while your browser fails, check your server firewall, cloud security group, reverse proxy, and make sure you are not opening `127.0.0.1` in a remote browser.
- Desktop disables direct remote web access by default; enable it under **Settings → Security & access** if needed.

### Sign-in errors

| Symptom | Fix |
| --- | --- |
| Web sign-in not set up yet | Run `astral auth setup --username admin` on the server. |
| Forgotten password or lost 2FA device | Use a recovery code or run `astral auth reset` per [Recover when locked out](/docs/hosting/security/#recover-when-locked-out). |
| Passkey unavailable | Open the exact HTTPS domain where the Passkey was registered. |
| `403 unrecognized management host` | Run `astral config hostnames disable` on the server (see [Hostname restriction](/docs/hosting/security/#hostname-restriction)). |

## Model does not reply or tool calls fail

- **No text reply at all:** Read the session error and check the API key, quota, enabled state, and whether the **Astral host** can reach custom provider URLs.
- **Text works, but files/commands fail:** Confirm the selected computer is online, authorized for this Bot, and the model supports tool calling.
- **Fails partway through:** Expand the failing tool step to see the exact command, computer, and error output.

## Computer stays offline

Verify the target computer is awake and can reach your Astral Server, then inspect status and logs on **that computer**:

```sh
astral computer status
astral computer service status
astral computer service logs
```

- Expired pairing command: generate a new one under **Settings → Computers → Add computer**.
- Changed Server URL: existing remote computers still point at their saved URL—re-pair or keep the old URL reachable.
- Container computer: check on the Docker host whether the container is running.

## Chat account connected, but Bot does not reply

1. Send a task to the same Bot in the Astral web UI first to rule out model or computer problems.
2. Confirm the chat is added under **Connected chats** (in groups, use a real `@` mention or reply to the Bot).
3. Open that chat's session in Astral:
   - **Message never arrived:** Check platform permissions, event subscriptions, or group privacy settings.
   - **Processed, but nothing appeared in chat:** Expand the execution trace for send errors, or confirm you asked the Bot to post the result back to chat.

Platform-specific checklists: [Telegram](/docs/chat/telegram/), [QQ](/docs/chat/qq/), [WeChat](/docs/chat/weixin/), [Feishu](/docs/chat/feishu/).

## User service manager connection failed

If `systemctl --user` reports `Failed to connect to bus` on Linux (common inside `sudo -i` or non-login shells), verify you are logged in as the user that installed Astral and export the user bus environment:

```sh
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$XDG_RUNTIME_DIR/bus"
systemctl --user status astral-server.service
```

If no `bus` socket exists in that directory, check the system's `systemd` user session and D-Bus setup.

## Still stuck

Note your version from **Settings → About & diagnostics** and open a [GitHub Issue](https://github.com/oines/astral/issues) with your OS, Desktop vs. Server setup, steps to reproduce, and exact error text (remove passwords, API keys, tokens, and private chat logs first).
