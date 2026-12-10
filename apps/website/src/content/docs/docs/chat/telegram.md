---
title: "Connect Telegram"
description: "Create a Telegram bot, find its Chat ID, and connect private chats, groups, or forum topics."
---

The host running Astral must be able to reach the Telegram API (phone access alone is not enough).

## 1. Create a bot and copy the token

1. Open [@BotFather](https://t.me/BotFather) in Telegram, send `/newbot`, and set a display name and username.
2. Copy the **Bot Token** it returns.

If you reuse an existing bot, stop any other service polling it and remove any configured webhook—Astral uses long polling, and an active webhook blocks it.

## 2. Connect the account in Astral

Go to **Settings → Bots → your Bot → Connect platform → Telegram**, paste the Bot Token (leave the default API URL), and connect. Then open a DM with the bot or add it to your target group.

## 3. Find the Chat ID and add the chat

You do not need to dig into Telegram internals—send this command directly in the target chat:

- **Private chat:** `/chat_id`
- **Group chat:** `/chat_id@your_bot_username` (for example, `/chat_id@my_astral_bot`)

Astral replies with the **Chat ID** (and **Topic ID** inside forum topics) without calling a model or authorizing the chat.

Back in Astral under **Connected chats**, select the discovered chat (or search by Chat ID; include both parent Chat ID and Topic ID for forum topics) and bind it to a session. Then send a fresh test message in Telegram—in a group, reply directly to the Bot's `/chat_id` message first so it works even with default Privacy Mode on.

## 4. Group Privacy Mode and forum topics

Telegram bots have Group Privacy enabled by default, so they only receive commands, replies to themselves, or messages when they are admins. To let the Bot read ordinary group discussion and mentions:

- Disable **Group Privacy** for the bot in [@BotFather](https://t.me/BotFather), then remove and re-add the bot to the group (or grant it admin role).

Once ordinary messages arrive, whether the Bot joins unprompted is controlled in Astral under [Group chat settings](/docs/chat/overview/#group-chat-settings). Individual forum topics can be added with separate sessions.

## Media and group actions

You can send images, original files, quotes, and forwards, and ask the Bot directly to pin messages, manage topics, or look up known members (receiving group reactions requires admin permissions).

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Cannot connect account | Verify the token, confirm the Astral host can reach Telegram, and stop any previous bot/webhook. |
| `/chat_id` gets no reply | Check the account is enabled, the bot is in the chat with permission to post, and group commands include `@username`. |
| Got Chat ID, but tasks do nothing | Add and bind the chat under **Connected chats**, then send a new message; verify Topic ID for topics. |
| DM works, group ignores messages | Test by replying to a Bot message first, then check BotFather Group Privacy and group authorization in Astral. |
| Processed in Astral, nothing in Telegram | Confirm the Bot was asked to send back to chat and inspect send errors in the session (channels require post permission). |
