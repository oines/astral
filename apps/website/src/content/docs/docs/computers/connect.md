---
title: "Connect computers"
description: "Connect a computer for regular use by a Bot, or use one temporarily in a single session."
---

For a computer you use regularly, connect it in Settings and [grant your Bot access](#grant-bot-access). For a one-off task, connect a temporary computer from the current session.

## Method 1: Use the host machine

Open **Settings → Computers → Add computer** and choose **Use the server host machine**:

- **Desktop:** Your local machine running the desktop app.
- **Standalone Server:** The Linux host running Astral Server, not the device running your browser.

## Method 2: Connect another permanent computer

Open **Settings → Computers → Add computer → Connect another machine** to generate a pairing command, then run it on the **target computer** (Shell on macOS/Linux, PowerShell on Windows). For a [remote container](/docs/computers/containers/), run the command on the Docker host.

Before generating the command, verify:

- **Server address:** Must be reachable from the target computer (LAN IP, VPN address, or domain—`127.0.0.1` points to the target computer itself).
- **Operating system:** Match the machine running the command.
- **Download source:** Switch to a preset mirror or custom HTTPS prefix if the target machine cannot reach GitHub directly.

Run the command under the OS account whose file permissions you want the Bot to have. The installer downloads the lightweight `astral-daemon` and registers a user-level background service (LaunchAgent on macOS, user `systemd` on Linux, Task Scheduler on Windows).

## Method 3: Temporary computer (current session only)

When you want to work on a lab machine, shared computer, or short-lived VM without installing a background service, open the computer menu in a root session's composer and click **Connect temporary computer**:

1. Choose a server address the computer can reach, a duration (2, 4, or 8 hours), and the target OS. If you already have the program on that computer, choose **Daemon source → Use existing astral-daemon**.
2. Generate the command and run it in the folder you want to work in on the target computer. Leave the terminal open and switch to the computer from the session's computer menu when you need it.

How temporary computers differ from permanent ones:

- **Runs in the foreground.** A temporary connection needs no admin rights, leaves `PATH` unchanged, and stores no persistent credentials. If Astral downloads the program, it removes the temporary copy on normal exit.
- **Starts in your current folder:** Whatever directory you run the command from becomes its initial working directory.
- **Scoped to one session:** Visible only to the root session and its subagents; **Astral API** is permanently disabled and shared skills are not synced.
- **Auto-removed:** Pressing `Ctrl+C`, closing the terminal, reaching expiration, archiving/deleting the session, or clicking **Disconnect** removes the computer cleanly while keeping conversation history intact.

## Typing the command on another computer

If you're pairing from your phone, choose an HTTPS Server address to get a **Short command** you can type by hand. It runs a script from your Server that fetches the official installer from your selected download source. Use it only if you trust the domain and its [reverse proxy](/docs/hosting/server/#use-an-https-reverse-proxy). Otherwise, choose **Full command**. With an HTTP address or an existing binary, Astral shows the full command directly.

The six-character code at the end of the URL lasts up to 10 minutes. Fetching the script uses up the code. Keep both commands private and avoid opening the URL in a browser. The duration of a temporary connection starts when pairing succeeds.

If the code expires, choose **Generate new short command**. If the script ran but a download failed, retry with **Full command**. Use the updated command if you change the download source. If pairing itself has expired, start a new pairing.

## Grant Bot access

Once a permanent computer shows online, go to **Settings → Bots → your Bot → Computer access** and check it (optionally set it as the **Default computer** for new sessions). See [Permissions and privacy](/docs/start/safe-use/) for OS permission boundaries and public-group isolation.

## Control Astral API access

You can toggle **Enable Astral API** when adding a computer or anytime in its details:

- **Build machines or file/command-only targets:** Keep **off** (default for remote computers and remote containers).
- **Trusted machines that search Astral history, publish shared skills, or send event wake-ups:** Turn **on** (default for host machine and local containers).

Turning it off blocks Astral API requests and new event wake-ups from that machine without affecting normal commands or file operations.

## Updating Daemons and GitHub mirrors

The host machine's Daemon updates alongside Desktop or Server. For remote computers, open **Daemon maintenance** in computer details and click **Update Daemon** (restarts the service and interrupts active commands on that machine while keeping files and credentials). If the computer is offline or remote update fails, run the manual update command from the same section on that machine.

If the computer cannot reach GitHub, change **Download source** when adding or updating the computer, or **Daemon source** for a temporary connection. Pick a mirror you trust because it serves both the installer script and the program. The installer checks the program's SHA-256 checksum. The computer still communicates directly with your Server.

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
| Online, but missing from session | Grant access to permanent computers in the Bot's **Computer access**. For temporary computers, return to the session that connected them. |
| Cannot read a file | Verify the file exists on that computer and the OS account running the Daemon can read it. |
| Command state unclear after disconnect | Active commands stop once disconnect is confirmed and do not auto-restart on reconnect; check file state before retrying. |
| Multiple instances on one host | Run `astral computer service` to pick interactively, or pass `--root <dir>`. |
