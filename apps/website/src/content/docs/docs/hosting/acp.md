---
title: "Compatible clients (ACP)"
description: "Connect WebSocket-capable ACP editors or clients to a Bot and share live sessions with Astral."
---

If you use an editor or client that supports ACP over WebSockets, you can connect it to a Bot and share live sessions side-by-side with the Astral web UI.

## Copy the URL and create a token

1. Open **Settings → Bots → your Bot → Basic settings → External access** and copy the **ACP WebSocket URL** (`/acp`; shared across Bots, with the token selecting the target Bot).
2. Click **Create token**, choose **ACP**, and name it for the client or device. Copy it before closing the dialog.
3. Configure your client to connect to `/acp` with `Authorization: Bearer <token>` on the upgrade request (use `wss://` behind [HTTPS](/docs/hosting/server/#use-an-https-reverse-proxy), and configure your reverse proxy to forward WebSocket upgrades and the `Authorization` header).

Clients that only spawn local `stdio` ACP commands require a WebSocket adapter.

## Scope and security

- An ACP token grants access to that Bot's ordinary, unarchived, non-private sessions, lets the client switch models or archive sessions, and allows mounting remote HTTP/SSE MCP servers reachable from Astral Server.
- Share tokens only with trusted clients and issue one per device; revoke compromised tokens under **External access** to disconnect them immediately.
- For protocol details and client implementation, refer directly to the Astral source code and the [ACP v1 specification](https://agentclientprotocol.com/protocol/v1/session-setup).
