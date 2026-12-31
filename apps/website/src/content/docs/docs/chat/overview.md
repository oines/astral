---
title: "Connect chats and groups"
description: "Connect Telegram, QQ, WeChat, or Feishu to a Bot and configure group context and participation."
---

Connecting a chat platform lets you send tasks from your phone or desktop messenger, have Astral run them on your authorized computers, and send results or attachments back to the same chat.

Each chat starts with a separate Astral session by default. You can link several chats on the same Bot to one session and join the conversation from Astral Web. The Astral host must stay running while chats are active—see [Run a Server](/docs/hosting/server/) for 24/7 operation.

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
2. **Add chats:** New accounts default to **Only specified chats** (empty list). Let Astral discover a chat or look it up by Chat ID, add it under **Connected chats**, and bind it to a new or existing session. With **All chats the account can access**, anyone who can message the Bot privately or mention or reply to it in a group can give it tasks.
3. **Send a new message to test:** After adding a chat, send a fresh message in the chat app (in groups, use a real `@` mention or reply to the Bot; earlier discovery messages do not auto-run).

## Share a session across chats

To let the Bot draw on a QQ discussion when answering questions on Telegram, open **··· → Add chat** on the QQ session and select the group under your Telegram account. To start from a regular session, choose **··· → Link chat**.

The sidebar only offers chats listed under **Connected chats** for this Bot’s accounts. If a group is missing, open the platform account in the Bot’s settings and check that the group is connected.

A chat can belong to one session at a time. New messages go to the session you choose. Earlier messages stay in the original session. The Bot can use the destination session’s existing context, so check for private information before linking.

Astral doesn’t forward messages between groups automatically. Web replies and tool activity stay in Astral. To share something, tell the Bot what to send and which group should receive it.

- To move just one chat, choose **Manage chats**, select the chat, then choose **Start a separate session**. It stays connected and starts with an empty session. Choose **Move to an existing session** to continue an existing conversation.
- To switch all linked chats together, open the sidebar session menu and choose **Switch session → Start a new session** or **Choose another session**. Switching stops active work in the source and destination sessions. Use **View all history** to read earlier sessions without changing where new messages go.

## Group chat settings

Telegram, QQ, and Feishu support groups. Groups and Telegram forum topics keep their own reply settings even when they share a session. Feishu threads follow their parent chat.

Under the account's **Connected chats**, each group has two controls:

- **Include group chat messages** (on by default): Ordinary messages delivered by the platform enter the session as context (including follow-up details while the Bot is working). Turn it off to archive ordinary chatter without adding it to context—only `@` mentions, replies, pokes, and the Bot's own messages enter the session. Re-enabling does not backfill messages from while it was off.
- **Reply mode** (available when group messages are included):
  - **Reply when mentioned** (default): Responds only on real `@` mentions, replies to the Bot, or pokes where supported.
  - **Participate proactively**: Also evaluates whether an idle Bot should chime in after 10 seconds of quiet or 60 seconds from the first pending message, using the Bot's [Group participation model](/docs/usage/bots/#group-participation-model).

The Bot only sees messages the platform delivers; earlier chat history before setup is not imported automatically.

## Everyday management

- **Remove a single chat:** Switch back to **Only specified chats** (existing entries and settings stay intact) and remove that chat.
- **Pause an account:** Toggle **Enable account** off to stop receiving new messages while preserving history (stop running computer tasks in the session).

## If the Bot loses track of an earlier conversation

Sometimes ordinary group messages build up until even the text needed to summarize the history exceeds the model’s context window. When the session is idle, Astral can automatically start a fresh session for all linked chats. Find earlier conversations under **Switch session → View all history**.

If the model runs out of quota or its credentials expire, Astral pauses processing and keeps archiving incoming messages. Fix the credentials or choose an available model, then continue the task from the session.
