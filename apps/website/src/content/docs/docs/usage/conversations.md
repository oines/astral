---
title: "Sessions and subagents"
description: "Queue or steer active runs, delegate background work to subagents, and archive, mark private, or clean up sessions."
---

A **Session** holds one continuous line of work with a Bot. You can follow up, switch computers, or spin off background subagents inside it; start a new session when moving to an unrelated topic.

## Follow-ups, steering, and stopping

You can send messages while a Bot is still working:

- **Queue (default):** Runs after the current turn finishes. You can edit, reorder, or delete queued messages before they are picked up.
- **Steer now** (switch send mode, or press `Cmd/Ctrl + Enter`): Injects your correction into the active run as soon as possible.

While the Bot works, the activity line shows live progress and settles into an action summary once done. Expand any step to inspect commands, output, image previews, and chat sends. To configure the model generating those summaries, see [Activity summary model](/docs/usage/bots/#group-participation-and-activity-summary-models).

The ↓ count shows output tokens for the current run in the main session. The ≈ symbol marks an estimate. While a command is running, the timer can keep moving even if the token count stays still. Open **Context usage** in the composer to check remaining context space, or **Settings → Model usage** to compare Bots and models.

Clicking **Stop** halts the active run, but already modified files or sent external messages are not rolled back. When a session shows **Continue**, you can resume directly or add a clarifying message first.

## Subagents

For slow or parallel tasks (such as auditing frontend and backend separately), the Bot can delegate work to background **subagents**, or you can ask it to do so:

- **Non-blocking:** Subagents run in the background while you keep chatting in the root session.
- **Inspect live:** Click a subagent row in the session to open its full transcript and tool steps in the right-hand panel (grouped into running and finished).
- **Control from the root session:** The subagent view is read-only. To redirect, change a single subagent's model, or stop it, tell the Bot in the root session. Stopping the root session does not stop running subagents.
- **Reuse and files:** Subagents keep their history across turns and inherit the root session's current computer and directory—assign separate folders if multiple subagents edit files concurrently.
- **Model updates:** Changing the model or reasoning level in the root session's composer updates all existing subagents for that session (and new subagents inherit the updated choice). To override just one subagent, ask the Bot in the root session.

## Archive, fork, and private sessions

- **Archive:** Removes an ordinary session from the sidebar, stops the session and its subagents, and pauses schedules and wake endpoints targeting it. Archived sessions remain readable and forkable by link, and can be restored from the page or under **Settings → Data & storage** (resume tasks and re-enable schedules manually after restoring).
- **Fork (Branch from here):** Copies history up to a chosen message into an independent session. Changes do not sync afterward, and schedules are not copied.
- **Chat-bound sessions:** Take the chat name and cannot be renamed or archived. To start fresh for a chat, use **Switch session** in the chat account settings.

### Private sessions

If one Bot handles both personal work and shared group chats, mark personal sessions **Private** from the sidebar menu. Private sessions—along with their bound chat, subagents, forks, and associated schedules—cannot be discovered or read by other sessions under the same Bot. See [Permissions and privacy](/docs/start/safe-use/) for full boundaries.

## Context compaction and timezone

- **Compaction:** As a session approaches the model's context window, Astral automatically summarizes earlier history while keeping the full transcript viewable. You can also trigger **Compact context** manually from the context-usage menu without blocking other sessions.
- **Global timezone:** Set under **Settings → General → Timezone** for timestamps and all schedules. “Follow system” uses the Astral host's timezone—set an explicit timezone if your Server runs in a different region.

## Storage cleanup

Open **Settings → Data & storage** to search and sort sessions or chats by estimated size:

- **Delete ordinary sessions:** Must be archived and unbound first. Permanently removes the session, subagents, history, and schedules, leaving computer files and forks untouched.
- **Clear chat archive / retention:** Deletes processed local chat archives or limits retention to 30, 90, or 180 days without touching session history or messages on the chat platform.
- **Reset chat session:** Stops active work, permanently deletes the chat's current session, subagents, and schedules, and creates a clean session inheriting the previous privacy setting.
