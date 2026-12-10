---
title: "Connect chats and groups"
description: "Connect Telegram, QQ, WeChat, or Feishu to a Bot and configure group context and participation."
---

Connecting a chat platform lets you send tasks from your phone or desktop messenger, have Astral run them on your authorized computers, and send results or attachments back to the same chat.

**Each connected chat gets its own Astral Session**, and you can open it in the web UI anytime to watch tool execution. The Astral host must stay running while chats are active—see [Run a Server](/docs/hosting/server/) for 24/7 operation.

## Supported platforms

Add accounts under **Settings → Bots → your Bot → Connect platform** (one Bot can hold multiple accounts):

| Platform | Connection method | Support | Setup guide |
| --- | --- | --- | --- |
| **Telegram** | BotFather token | Private chats, groups, forum topics | [Telegram](/docs/chat/telegram/) |
| **QQ** | Regular QQ account (NapCat) or Official QQ Bot | Private chats, groups | [QQ](/docs/chat/qq/) |
| **WeChat** | QR-code authorization | Private chats only | [WeChat](/docs/chat/weixin/) |
| **Feishu** | Enterprise self-built app bot | Private chats, groups | [Feishu](/docs/chat/feishu/) |

Read [Isolate public group chats](/docs/start/safe-use/#isolate-public-group-chats) before adding a Bot to a shared group.

## Setup flow and how replies work

1. **Connect the account:** Enter credentials or scan the QR code per the platform guide.
2. **Add chats:** New accounts default to **Only specified chats** (empty list). Let Astral discover a chat or look it up by Chat ID, add it under **Connected chats**, and bind it to a new or existing session. Switch to **All chats the bot can reach** only if you want automatic response to every new DM or first group mention/reply.
3. **Send a new message to test:** After adding a chat, send a fresh message in the chat app (in groups, use a real `@` mention or reply to the Bot; earlier discovery messages do not auto-run).

Two things worth knowing:

- **Internal work stays in the web UI:** Tool output and thinking text are not forwarded to chat—only explicit send calls (`send_message`) post back to the chat. If you want a document or summary delivered there, say so.
- **Model outage recovery:** If a model runs out of quota or credentials fail, Astral pauses execution while continuing to archive incoming messages. Once you fix or switch the model, waiting messages resume automatically.

## Group chat settings

Telegram, QQ, and Feishu support groups. Each group—and each Telegram forum topic—has its own session; Feishu threads share their parent chat session.

Under the account's **Connected chats**, each group has two controls:

- **Include group chat messages** (on by default): Ordinary messages delivered by the platform enter the session as context (including follow-up details while the Bot is working). Turn it off to archive ordinary chatter without adding it to context—only `@` mentions, replies, pokes, and the Bot's own messages enter the session. Re-enabling does not backfill messages from while it was off.
- **Reply mode** (available when group messages are included):
  - **Reply when mentioned** (default): Responds only on real `@` mentions, replies to the Bot, or pokes where supported.
  - **Participate proactively**: Also evaluates whether an idle Bot should chime in after 10 seconds of quiet or 60 seconds from the first pending message, using the Bot's [Group participation model](/docs/usage/bots/#group-participation-and-activity-summary-models).

The Bot only sees messages the platform delivers; earlier chat history before setup is not imported automatically.

## Everyday management

- **Remove a single chat:** Switch back to **Only specified chats** (existing entries and settings stay intact) and remove that chat.
- **Pause an account:** Toggle **Enable account** off to stop receiving new messages while preserving history (stop running computer tasks in the session).
- **Start a fresh context:** Use **Switch session**; both the old and target sessions stop active runs and keep their histories.
