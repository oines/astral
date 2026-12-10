---
title: "Connect computers"
description: "Connect your host machine, other permanent computers, or temporary session-only computers, and authorize them for Bots."
---

Making a computer available to a Bot takes two steps: **1. Connect the computer → 2. Grant the Bot access**. Connected computers do not appear in a session until authorized for that Bot.

## Method 1: Use the host machine

Open **Settings → Computers → Add computer** and choose **Use the server host machine**:

- **Desktop:** Your local machine running the desktop app.
- **Standalone Server:** The Linux host running Astral Server, not the device running your browser.

## Method 2: Connect another permanent computer

Open **Settings → Computers → Add computer → Connect another machine** to generate a pairing command, then run it on the **target computer** (Shell on macOS/Linux, PowerShell on Windows).

Before generating the command, verify:

- **Server address:** Must be reachable from the target computer (LAN IP, VPN address, or domain—`127.0.0.1` points to the target computer itself).
- **Operating system:** Match the machine running the command.
- **Download source:** Switch to a preset mirror or custom HTTPS prefix if the target machine cannot reach GitHub directly.

Run the command under the OS account whose file permissions you want the Bot to have. The installer downloads the lightweight `astral-daemon` and registers a user-level background service (LaunchAgent on macOS, user `systemd` on Linux, Task Scheduler on Windows). Pairing tokens are temporary and single-use; the computer connects outbound to Astral over an encrypted, verified channel.

## Method 3: Temporary computer (current session only)

When you want to work on a lab machine, shared computer, or short-lived VM without installing a background service, open the computer menu in a root session's composer and click **Connect temporary computer**:

1. Set the server address, expiration (2, 4, or 8 hours), target OS, and download source, then generate the command.
2. Run it in the folder you want to work in on the target computer (check **Already have binary** if `astral-daemon` is already present).

How temporary computers differ from permanent ones:

- **Zero installation:** Runs in the foreground from a temp folder without modifying `PATH`, requiring admin rights, or saving persistent credentials, and cleans up on exit.
- **Starts in your current folder:** Whatever directory you run the command from becomes its initial working directory.
- **Scoped to one session:** Visible only to the root session and its subagents; **Astral API** is permanently disabled and shared skills are not synced.
- **Auto-removed:** Pressing `Ctrl+C`, closing the terminal, reaching expiration, archiving/deleting the session, or clicking **Disconnect** removes the computer cleanly while keeping conversation history intact.

## Grant Bot access

Once the computer shows online, go to **Settings → Bots → your Bot → Computer access** and check it (optionally set it as the **Default computer** for new sessions). See [Permissions and privacy](/docs/start/safe-use/) for OS permission boundaries and public-group isolation.

## Control Astral API access

You can toggle **Enable Astral API** when adding a computer or anytime in its details:

- **Build machines or file/command-only targets:** Keep **off** (default for remote computers and remote containers).
- **Trusted machines that search Astral history, publish shared skills, or send event wake-ups:** Turn **on** (default for host machine and local containers).

Turning it off blocks Astral API requests and new event wake-ups from that machine without affecting normal commands or file operations.

## Updating Daemons and GitHub mirrors

The host machine's Daemon updates alongside Desktop or Server. For remote computers, open **Daemon maintenance** in computer details and click **Update Daemon** (restarts the service and interrupts active commands on that machine while keeping files and credentials). If the computer is offline or remote update fails, run the manual update command from the same section on that machine.

If a target machine cannot reach GitHub, pick a **Download source** mirror directly in the add/temporary/update screens (mirrors are used only for downloads, verified with SHA-256; runtime traffic connects directly to your Server). For manual commands, you can also set `ASTRAL_GITHUB_PROXY=https://gh-proxy.org/`.

## Disconnect or uninstall

Stop any active tasks first, then choose the level you need:

- **Revoke one Bot:** Uncheck the machine in that Bot's **Computer access**.
- **Disconnect all Bots:** Click **Revoke connection** in computer details, and delete the registration if no longer needed.
- **Stop or remove the background service** (run on the target computer as the same OS user):

```sh
astral computer service stop      # Pause (use start to resume, status to inspect)
astral computer service uninstall # Remove background service
```

Deleting a computer registration also removes its event wake-up endpoints, but **never deletes your work files** or stops/removes Docker containers.

## Common issues

| Symptom | What to check |
| --- | --- |
| Stuck waiting to connect | Check terminal output on the target computer and confirm it can reach the Server address. |
| Online, but missing from session | Authorize the machine in that Bot's **Computer access**. |
| Cannot read a file | Verify the file exists on that computer and the OS account running the Daemon can read it. |
| Command state unclear after disconnect | Active commands stop once disconnect is confirmed and do not auto-restart on reconnect; check file state before retrying. |
| Multiple instances on one host | Run `astral computer service` to pick interactively, or pass `--root <dir>`. |
