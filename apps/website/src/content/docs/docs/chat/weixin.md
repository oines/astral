---
title: "Connect WeChat"
description: "Link WeChat via QR code authorization for private chats with a Bot."
---

WeChat currently supports **private chats only** (groups are not supported). Astral connects directly via ClawBot / iLink QR authorization without installing OpenClaw; account eligibility is determined by WeChat's service.

## Connect and add a chat

1. Open **Settings → Bots → your Bot → Connect platform → WeChat**, scan the QR code in WeChat, and confirm any verification prompt.
2. Have the person who will chat with the Bot send it a first message (such as “hi”) so Astral receives their contact info. You cannot manually add a WeChat ID that has never messaged the Bot.
3. Add the discovered chat under **Connected chats** and bind it to a session.
4. Send a fresh message in WeChat to confirm the Bot replies.

## Capabilities and limits

- Supports text, images, files, videos, and supported voice messages. Text and attachments may arrive as separate messages; sizes and formats follow WeChat limits.
- Outbound quoted replies, message edits, and read receipts are not currently supported.

## Expired login or error `-14`

When authorization expires or returns `-14`, click **Re-authorize with QR code** on the existing account using the same Bot identity to preserve existing chats (create a new account connection if switching to a different identity). Connected chats stay bound across Astral restarts.
