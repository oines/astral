---
title: "Updates, backups, and storage"
description: "Upgrade Desktop, Server, and remote Daemons, back up and restore your data directory, and reclaim storage."
---

Wait for important tasks to finish or stop them before upgrading. Accounts, sessions, and computer identities live in your data directory and are preserved across upgrades.

## Upgrading

When an in-app update is available, use the round button to the right of **Settings** at the bottom of the sidebar. You can dismiss the notice with **×** and use the button later. Astral stays available during the download and restarts automatically after verification.

- **Desktop:** Check for updates under **Settings → About & diagnostics** (in-app updates work on macOS DMG, Windows EXE, and Linux AppImage; for Linux DEB, install the newer package from [Download and install](/docs/start/get-astral/)).
- **Linux Server:** Click **Update and restart** under **Settings → About & diagnostics**, or re-run the [install command](/docs/hosting/server/#1-install-with-one-command) as the same OS user (keep `--root` if customized).
- **Remote computers and containers:** Open **Settings → Computers → target computer → Daemon maintenance** and click **Update Daemon**, or run the manual update command shown there (updating a container's Daemon preserves its files).

## Data directories

| Installation | Default data directory |
| --- | --- |
| Official Linux Server | `${XDG_DATA_HOME:-$HOME/.local/share}/astral-server/data/` (contains `server/` and `computers/`) |
| macOS Desktop | `~/Library/Application Support/astral/schema-3-core-11/` |
| Windows Desktop | `%APPDATA%\astral\schema-3-core-11\` |
| Linux Desktop | `~/.config/astral/schema-3-core-11/` |

When passing `--data` to recovery or maintenance commands, point to the **`server/` subdirectory**.

## Backup and restore (official Linux Server)

**Do not copy a live database while Astral is running.** Stop the service first, then copy the entire `data/` directory (it contains `master.key` and computer identities—store it safely):

```sh
# 1. Stop Server and confirm MainPID=0 and ActiveState=inactive
systemctl --user stop astral-server.service
systemctl --user show astral-server.service --property=ActiveState,MainPID

# 2. Copy data/ and install metadata (adjust the first line if using --root)
astral_install_root="${XDG_DATA_HOME:-$HOME/.local/share}/astral-server"
astral_backup_dir="$HOME/astral-backups/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$astral_backup_dir" && chmod 700 "$astral_backup_dir"
cp -a "$astral_install_root/data" "$astral_backup_dir/data"
cp -a "$astral_install_root/installation.json" "$astral_backup_dir/installation.json"
astral version > "$astral_backup_dir/program-version.txt"

# 3. Start Server again
systemctl --user start astral-server.service
```

Work files on remote computers and Docker volumes live outside the Server directory and must be backed up separately. For Desktop, quit the app completely before copying its data directory.

To restore, stop the service, rename the current `data/` folder aside, copy the backed-up `data/` folder back intact (never merge old and new folders), preserve ownership and permissions, then start Astral and verify sign-in, history, and connected computers.

## Storage cleanup and database vacuum

Open **Settings → Data & storage** to check disk usage, clear “Cache & old backups” (keeps backups needed for recovery and pending updates), and delete archived sessions or chat archives.

After large deletions, SQLite space is reclaimed gradually in the background. To compact the database offline immediately, back up and stop Astral first, then run:

```sh
astral maintenance vacuum --data /path/to/server/data-dir
```
