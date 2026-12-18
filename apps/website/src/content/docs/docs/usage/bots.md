---
title: "Configure Bots"
description: "Set a Bot's persona, model priority and fallback, the group participation model, and computer access."
---

A **Bot** is a persistent assistant with its own persona, model policy, computer permissions, and chat accounts. Astral includes a default **Astral** Bot for everyday use; create additional Bots when you need separate trust levels (such as personal work vs. public group chats).

Open the Bot switcher in the sidebar and select **Manage Bot**, or go to **Settings → Bots → your Bot**.

## Basic settings and persona

Model providers and web search are configured globally under [Models and web search](/docs/usage/models/); here you pick which ones this Bot uses.

Use **Persona** for standing preferences that apply across this Bot's work (leave empty if not needed). Click **Apply persona** so subsequent requests—including active subagents and group participation checks—pick up the updated text. Clear and apply again to remove it.

## Model priority and fallback

Under **Basic settings → Models**, place your preferred model first and add backups below it. Each row keeps its own reasoning setting. Drag the handle on the left to reorder the list. Astral saves the changes automatically.

When Astral falls back to a backup model, the conversation context is sent to that provider too—only list models you trust with this Bot's tasks.

- **When fallback triggers:** Quota, auth, disabled model/provider, or context-limit errors move immediately to the next available candidate. Transient network or server errors retry up to 5 times (including the first attempt) on the same model before moving on. Subagents follow the same rules.
- **Per-session model override:** Picking a model in a session's composer changes only that session's preferred model; the rest of the Bot's list stays available as backups. For example, if the Bot's list is `A → B → C` and you select `B` in a session, that session tries `B → A → C`. While on a backup model, clicking that active backup again in the composer promotes it to the session's preferred model.
- **Apply to all sessions:** Updates the preferred model for every unarchived session and its subagents to the first entry in the list (busy sessions switch once idle; archived sessions and manually stopped tasks stay as they are).
- **Automatically restore preferred model** (off by default):
  - **Off:** Once a session falls back to a backup, later turns continue using that backup. If every candidate fails, the task pauses until you fix a model and click continue.
  - **On:** While a task is running on a backup or waiting for a model, Astral sends a minimal probe to the preferred model every 60 seconds (or notices when another session succeeds on it) and switches back at the next safe boundary. Idle sessions do not poll; when a new run starts after cooldown, Astral probes before resuming. Probes are real model calls and may incur charges.

If Astral confirms that a model is unavailable because of a quota, rate limit, or service outage, other Bots, sessions, and subagents on the same server temporarily skip that model configuration and share recovery checks. Each Bot still decides whether to switch back based on its own settings. Separate configurations for the same model stay independent. A context limit error affects only the task that hit it.

## Let a Bot compact its own context

When a long task moves from research to implementation, a Bot can summarize its findings, decisions, and next steps to make room for the rest of the work. To let it choose when to do this, turn on **Allow proactive context compaction** under **Basic settings → Models**. This setting is off by default and applies to all of the Bot's sessions and subagents.

Each session manages its own context and can keep recent messages alongside the summary. You can still read the full history. With either setting, Astral automatically compacts context as it approaches the limit, and you can [compact it manually](/docs/usage/conversations/#context-compaction-and-timezone) at any time.

## Group participation model

For group chats with **Join discussions** enabled, the **Participation model** decides whether the Bot should join in. Under **Basic settings → Models**, the default is **Follow the current conversation model**. This uses the session's active model and reasoning level, including any backup in use. You can also choose a fixed model for these decisions.

Astral makes one request per batch of messages. If that request fails, the Bot skips that batch. The main conversation keeps its current model.

## Computer access, chat accounts, and external access

- **Computer access:** Check the machines this Bot is allowed to use and set an optional **Default computer** for new sessions (revoking access to the default computer clears it). See [Connect computers](/docs/computers/connect/) to add machines.
- **Platforms & accounts:** Click **Connect platform** to attach Telegram, QQ, WeChat, or Feishu accounts. One Bot can hold multiple accounts—see [Connect chats and groups](/docs/chat/overview/).
- **External access:** To connect external scripts or compatible editors to this Bot, see [External apps (Bot API)](/docs/hosting/bot-api/) and [Compatible clients (ACP)](/docs/hosting/acp/).

## Disable or delete

- Pause a chat platform: toggle off that platform account; history stays intact.
- Remove a machine: uncheck it under **Computer access**.

:::caution[Deleting a Bot is permanent]
Deleting a Bot permanently removes all of its sessions, schedules, platform credentials, and local chat archives, and disconnects its external access tokens. Messages on external chat platforms and files on your computers are untouched.
:::
