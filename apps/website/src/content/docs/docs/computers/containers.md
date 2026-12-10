---
title: "Containers"
description: "Run a Bot inside an isolated Ubuntu Docker container instead of exposing your host filesystem."
---

A **Container computer** appears in Astral like an independent Linux machine with its own filesystem and preinstalled tools—isolated from your host files, and ideal for public-group Bots (see [Isolate public group chats](/docs/start/safe-use/#isolate-public-group-chats)).

If you want to work directly on files already on your computer, [Connect computers](/docs/computers/connect/) is simpler; host files do not automatically appear inside a container.

## 1. Prepare Docker on the host

Install and start a Docker-compatible runtime on the host where the container will run:

- **macOS:** Docker Desktop, OrbStack, Colima, or Rancher Desktop (Docker backend).
- **Linux:** Docker Engine (including Rootless Docker) or Docker Desktop.
- **Windows:** Docker Desktop in Linux containers mode (use Astral and PowerShell directly—no need to work inside WSL).

The OS account running Astral must be able to run `docker` against a local Docker context (“Use local container” does not support remote Docker contexts).

## 2. Create a container computer

Open **Settings → Computers → Add computer**. Astral automatically checks Docker availability on the Server host:

- **On the Server host:** Choose **Use local container** (“local” means the host running Astral Server, not necessarily your browser's device).
- **On another host:** Choose **Connect another machine**, check **Use container**, and run the command on the target Docker host.

First-time creation pulls an Ubuntu 24.04 image preloaded with common dev, document, media, OCR, and browser tools (reused afterward). Once online, check it in your Bot's **Computer access**.

## Persistence, updates, and cleanup

- Work files and software installed inside the container persist during normal use.
- **Updating the Daemon** or upgrading Astral does not recreate existing containers or wipe their files. To switch to a fresh base image, back up your files and create a new container.
- Revoking or deleting a container computer in Astral **does not delete the Docker container on your host**—remove it in Docker when you no longer need it.

## Docker permissions on Linux Server

If Docker is installed on your Linux Server but Astral reports insufficient permissions, check whether the **OS account running Astral Server** can run `docker info` without `sudo`:

```sh
id -un && id -nG && docker context show && docker info
```

Choose one of two setups:

**Option A: Rootless Docker (least privilege, recommended)**

Install Rootless Docker under that same user following the [Docker Rootless guide](https://docs.docker.com/engine/security/rootless/), then run:

```sh
docker context use rootless
systemctl --user enable --now docker.service
docker info
```

Verify `rootless` appears in security options and lingering is enabled (`loginctl enable-linger <user>`).

**Option B: Add the user to the `docker` group** (note: the `docker` group grants root-equivalent access to the host)

```sh
sudo usermod -aG docker <server-user>
```

Re-login or restart `user@<UID>.service` (or reboot) so the running systemd user manager picks up the new group, then click **Recheck** in Astral.

## Common issues

| Symptom | Fix |
| --- | --- |
| `docker` not found or engine unreachable | Start Docker Desktop / the Docker daemon and make sure the Astral user's PATH includes `docker`. |
| Container cannot reach local Server | Local containers route directly to the host Server; check the Server listen address, host firewall, and container networking. |
| Docker installed on your laptop, but button disabled | The page inspects the Server host; to run a container on your laptop instead, use **Connect another machine** with **Use container**. |
