---
title: "Connect QQ"
description: "Connect a regular QQ account via NapCat or an official QQ Open Platform bot."
---

QQ supports two connection modes:

- **[QQ NapCat](#qq-napcat):** Use a regular QQ account in DMs and groups (no QQ Open Platform account required).
- **[Official QQ Bot](#official-qq-bot):** Connect a bot created on QQ Open Platform with an App ID and App Secret.

## QQ NapCat

Prepare one QQ account for Astral and a **second QQ account to send test messages** (messages sent by the NapCat account itself do not wake the Bot).

### 1. Sign in to NapCat

Reuse an existing NapCat instance if one is already running for that account rather than logging in twice. To install from scratch, follow the [NapCat installation guide](https://napneko.github.io/guide/boot/Shell).

Find the WebUI address (usually `http://127.0.0.1:6099/webui/`) and password in NapCat's startup log, sign in, log into the QQ account, and change the default WebUI password.

:::note[WebUI credentials do not go into Astral]
WebUI is only NapCat's admin dashboard. Next, create two OneBot services inside it and give those to Astral.
:::

### 2. Enable HTTP Server and Forward WebSocket Server

In NapCat WebUI under **Network config**, enable both an **HTTP Server** (for sending/queries) and a **WebSocket Server (forward WebSocket)** (for receiving events). Do not use client or reverse WebSocket modes, and do not rely on the HTTP form's “Enable WebSocket” toggle in place of a separate WebSocket Server.

Reference values when running on the same host:

| Field | HTTP Server | WebSocket Server |
| --- | --- | --- |
| Name | `astral-http` | `astral-ws` |
| Host | `127.0.0.1` | `127.0.0.1` |
| Port | `3000` | `3001` |
| Message format (`messagePostFormat`) | `Array` / `array` | `Array` / `array` |
| Token | Choose an Access Token | Use the **exact same** Token |
| Enabled | On | On |

Leave heartbeat interval at default; “report self messages” can stay off.

### 3. Enable attachment downloads

Under NapCat's **OneBot config**, turn on **Enable local file to URL** (`enableLocalFile2Url`) and save. Without this, Astral cannot retrieve local files saved by NapCat.

### 4. Connect NapCat in Astral

Open **Settings → Bots → your Bot → Connect platform → QQ**, choose **QQ NapCat**, and enter:

- **NapCat HTTP URL:** `http://127.0.0.1:3000` (no endpoint path like `/get_login_info`)
- **NapCat Forward WebSocket URL:** `ws://127.0.0.1:3001` (no `/api` suffix)
- **Access Token:** The shared token from Step 2 (value only, no `Bearer ` prefix)

`127.0.0.1` refers to the **host running Astral**. If NapCat is in Docker or on another machine, see [NapCat in Docker or on another host](#napcat-in-docker-or-on-another-host).

### 5. Add a chat and test

Make sure the QQ account is friends with your test account or in the target group, then add the chat under **Connected chats** (or search by Chat ID):

- Direct chat: `private:<peer_qq_number>`
- Group chat: `group:<group_number>`

Send a test message from your **second QQ account** (in groups, use QQ's `@` picker—typing a nickname as plain text does not count). NapCat sends plain text, so Markdown shows verbatim; messages missed while disconnected are not backfilled.

## NapCat in Docker or on another host

Astral **only allows plaintext `http://` and `ws://` on loopback (`127.0.0.1`)**. Any LAN IP, hostname, or Docker service name requires `https://` and `wss://` with a trusted certificate, WebSocket upgrade support, and forwarded `Authorization` headers.

### NapCat in Docker on the same host as Astral

Publish the ports to `127.0.0.1` on the host in your existing Compose file:

```yaml
services:
  napcat:
    ports:
      - "127.0.0.1:6099:6099" # WebUI
      - "127.0.0.1:3000:3000" # HTTP
      - "127.0.0.1:3001:3001" # Forward WebSocket
```

Set both services' Host inside NapCat WebUI to `0.0.0.0`, then enter `http://127.0.0.1:3000` and `ws://127.0.0.1:3001` in Astral.

### NapCat on another machine (SSH forwarding)

Keep NapCat listening on its own `127.0.0.1`, and run local port forwarding on the **host running Astral**:

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:13000:127.0.0.1:3000 \
  -L 127.0.0.1:13001:127.0.0.1:3001 \
  USER@NAPCAT_HOST
```

Enter `http://127.0.0.1:13000` and `ws://127.0.0.1:13001` in Astral while the tunnel stays open. Forward `6099` the same way if you need remote access to NapCat WebUI.

## Official QQ Bot

No NapCat needed:

1. Create or open your bot on [QQ Open Platform](https://q.qq.com/), copy its **App ID** and **App Secret**, and configure test users/groups and messaging permissions.
2. In **Settings → Bots → your Bot → Connect platform → QQ**, choose **Official QQ Bot** and connect (keep the default gateway URLs; no public webhook needed).
3. Send a message from an allowed user or group so Astral discovers the chat, then add it under **Connected chats** (if entering manually, use the app-specific `private:<user_openid>` or `group:<group_openid>`, not QQ numbers).
4. Send a fresh message to verify (use a real `@` mention in groups).

Supports DMs and authorized groups (not QQ Guild/Channels), without emoji reactions; Markdown, templates, and file sends depend on your app's QQ platform permissions.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| WebUI opens, Astral fails to connect | Verify both HTTP and Forward WebSocket services are enabled; do not use the WebUI port. |
| `401` / `403` or invalid token | Confirm HTTP, WS, and Astral share the same OneBot Token (not WebUI password) and proxies preserve `Authorization`. |
| WebSocket fails or no events arrive | Confirm a Forward WebSocket **Server** with `array` format, no `/api` path, and QQ signed in. |
| Services belong to different accounts | Check port mappings/proxies so both URLs reach the same NapCat instance and QQ account. |
| Connected, but ignores messages | Confirm the chat is added under **Connected chats**, test with a second QQ account, and use a real `@` in groups. |
| Text works, files/images fail | Enable `enableLocalFile2Url` and verify file URLs are reachable from the Astral host. |
