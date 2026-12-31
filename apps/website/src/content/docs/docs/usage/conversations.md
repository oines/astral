---
title: "Sessions and subagents"
description: "Queue or steer active runs, delegate background work to subagents, and archive, mark private, or clean up sessions."
---

A **Session** holds one continuous line of work with a Bot. You can follow up, switch computers, or spin off background subagents inside it; start a new session when moving to an unrelated topic.

To trace a decision across several sessions or pick up earlier work in a new one, open the [Work graph](/docs/usage/work-graph/).

## Follow-ups, steering, and stopping

You can send messages while a Bot is still working:

- **Queue (default):** Runs after the current turn finishes. You can edit, reorder, or delete queued messages before they are picked up.
- **Steer now** (switch send mode, or press `Cmd/Ctrl + Enter`): Injects your correction into the active run as soon as possible.

The activity line shows what the Bot is doing or waiting for. When the Bot works on several files at once, the line can group them into a single update. Expand it to see individual commands, tool output, image previews, and message delivery details.

The ↓ count shows output tokens for the current run in the main session. The ≈ symbol marks an estimate. While a command is running, the timer can keep moving even if the token count stays still. Open **Context usage** in the composer to check remaining context space, or **Settings → Model usage** to compare Bots and models.

While a build or test runs, the Bot can end its turn and return to the same session to check the result. It resumes automatically only if it requested a notification when starting the command. **Stop** cancels that wake-up. The command may still be running on the computer.

Clicking **Stop** halts the active run, but already modified files or sent external messages are not rolled back. When a session shows **Continue**, you can resume directly or add a clarifying message first.

## Interactive charts and diagrams

To give a Bot instructions for creating interactive charts, select it in Settings and turn on **Generative UI** under **Models**. It’s off by default. Astral Web and Desktop still display interactive charts when it’s off.

Try a slider or switch options as soon as they appear, even while the Bot is still writing. Images can come from [files the Bot can access](/docs/usage/files/) or from external websites. Your device loads external images directly from those sites.

Timers in a reply can count down on their own. The display stops updating when you switch tabs or scroll the timer out of view. For an alert at a specific time, use your device’s alarm.

Interactions stay on the current page. Reopening the session restores the initial values. To have the Bot use your choices, include them in your next message. Chat apps can’t display the interactive controls, so ask the Bot to share the conclusions as text.

## Subagents

For slow or parallel tasks (such as auditing frontend and backend separately), the Bot can delegate work to background **subagents**, or you can ask it to do so:

- **Non-blocking:** Subagents run in the background while you keep chatting in the root session.
- **Inspect live:** Click a subagent row in the session to open its full transcript and tool steps in the right-hand panel (grouped into running and finished).
- **Control from the root session:** The subagent view is read-only. To redirect, change a single subagent's model, or stop it, tell the Bot in the root session. Stopping the root session does not stop running subagents.
- **Reuse and files:** Subagents keep their history across turns and inherit the root session's current computer and directory—assign separate folders if multiple subagents edit files concurrently.
- **Model updates:** Changing the model or reasoning level in the root session's composer updates all existing subagents for that session (and new subagents inherit the updated choice). To override just one subagent, ask the Bot in the root session.

## Find and organize sessions in the sidebar

Search at the top of the sidebar by session title, group name, or linked chat name. For quick access, open a session’s **···** menu and choose **Pin session**. Unpin it to return it to its group.

Hover over **Groups** in the sidebar and select **＋** to create a group. To start a session in that group, hover over its folder and select the pencil in a square. On a touchscreen, both buttons are always visible.

Drag folders to reorder them. Drag the **Groups** heading to move all your folders together, for example below **Recent**. To add an existing session, drag it into the folder or choose **Move to group** from its menu.

Drop a session on a collapsed group to add it there. To choose a position, pause over the group until it expands, then drop the session in the gap. Press Esc to cancel. On a touchscreen, drag from the space, photo, or icon to the left of the session title.

Connected chats show the group or contact photo, or the platform icon if the photo is unavailable. Overlapping pictures mean several chats share a session. The number on the right shows how many. Hover over the session to see their names and platforms. Moving a session can change its group instructions and keeps its chat connections intact.

**Group instructions** apply to every session in the group, including pinned sessions. Each session keeps its own conversation history. Moving a session out stops those instructions from applying. Deleting the group keeps its sessions.

To continue a conversation across chat apps, [share a session across chats](/docs/chat/overview/#share-a-session-across-chats). These sessions appear under **Linked chats** by default. You can also pin them or move them into a group.

While sessions are running, a count appears at the top of the sidebar. Select it to see active sessions across all Bots, then select a title to jump to that session.

**Recent** follows your own activity. After switching a chat to a different session, search the sidebar for the previous session’s title. For a scheduled task that creates a new session each time, choose **Past sessions** on the scheduled tasks page to find earlier results. Pin the task to open its latest session directly from the sidebar.

## Archive, fork, and private sessions

- **Archive:** Removes an ordinary session from the sidebar, stops the session and its subagents, and pauses schedules and wake endpoints targeting it. Archived sessions remain readable and forkable by link, and can be restored from the page or under **Settings → Data & storage** (resume tasks and re-enable schedules manually after restoring).
- **Fork (Branch from here):** Copies history up to a chosen message into an independent session. Changes do not sync afterward, and schedules are not copied.
- You can rename a **linked session** in Astral without changing the group’s name in the chat app. You can archive it once all chats have been unlinked. To start fresh and keep the same chats, choose **Switch session → Start a new session**.

### Private sessions

If one Bot handles both personal work and shared group chats, mark personal sessions **Private** from the sidebar menu. Private sessions—along with their linked chats, subagents, forks, and associated schedules—cannot be discovered or read by other sessions under the same Bot. See [Permissions and privacy](/docs/start/safe-use/) for full boundaries.

## Context compaction and timezone

As the session approaches the model’s context limit, Astral summarizes earlier messages. You can also choose **Compact context** from the context usage menu. In either case, click **Context compacted** in the conversation to read the summary.

If you [allow proactive compaction](/docs/usage/bots/#let-a-bot-compact-its-own-context), the Bot can write its own summary and continue the same task. Click **Context organized** to see what it carried forward. You can still read the full conversation above either divider.

To change the timezone used for timestamps and schedules, open **Settings → General → Timezone**. “Follow system” uses the Astral host's timezone. If your Server runs in another region, you can select your own timezone here.

## Storage cleanup

Open **Settings → Data & storage** to search and sort sessions or chats by estimated size:

- **Delete ordinary sessions:** Must be archived and unbound first. Permanently removes the session, subagents, history, and schedules, leaving computer files and forks untouched.
- **Clear chat archive / retention:** Deletes processed local chat archives or limits retention to 30, 90, or 180 days without touching session history or messages on the chat platform.
- **Reset chat session** stops active work, permanently deletes the current session, subagents, and schedules, and starts a new session with the same privacy setting. If several chats share the session, split off the chat you want to reset first.
