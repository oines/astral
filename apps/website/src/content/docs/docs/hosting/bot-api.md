---
title: "External apps (Bot API)"
description: "Copy a Bot's HTTP API URL, create or revoke access tokens, and connect external scripts or apps."
---

To let an external script or HTTP application interact with a specific Bot, issue a **Bot API** token from that Bot's settings.

## Copy the URL and create a token

1. Open **Settings → Bots → your Bot → Basic settings → External access** and copy the **Bot API URL** (ends with `/api/v1/bot`, sharing Astral's port).
2. Click **Create token**, choose **Bot API**, and name it after the app or script. Copy the token before closing the dialog—it is shown only once.
3. Send `Authorization: Bearer <token>` with requests. Use HTTPS over a network and make sure your reverse proxy forwards the `Authorization` header.

Create a separate token for each app so you can revoke one independently from **External access** (revocation immediately rejects requests and closes active streams).

## Scope and API schema

- A token only accesses ordinary, unarchived, non-private sessions of that Bot and can use the Bot's authorized computers—review **Computer access** before issuing tokens.
- For complete endpoint and payload schemas when building an integration, fetch `GET /api/v1/bot/openapi.json` with your Bearer token or inspect the Astral source repository.
