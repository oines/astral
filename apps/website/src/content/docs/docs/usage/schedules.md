---
title: "Schedules and events"
description: "Run tasks on a schedule or wake a session from local scripts and services via an event endpoint."
---

Beyond manual messages, Astral can trigger work on a timer (**Schedules**) or when a local script or service reports an event (**Event wake-ups**).

The host running Astral must be powered on and running at trigger time. Missed schedules while Desktop is quit or the host is offline are not run retroactively.

## Schedules

All schedules use the global timezone under **Settings → General → Timezone**. You can create them two ways:

- **In the UI:** Open **Schedules** in the Bot sidebar, choose whether to run in a **specific session** (keeping context) or a **new session each time**, write the task prompt, and pick a recurring rule or 5-field cron expression (such as `0 9 * * *`). Check the calculated next run time after saving.
- **Ask the Bot directly:** Tell the Bot what to run, when, and whether to target the current session or a new one (subagents cannot be targeted), then verify the entry under **Schedules**.

Key behavior:

- Sessions with a fixed schedule or event endpoint appear in the sidebar's **Scheduled** section (clock icon for schedules, lightning icon for event wake-ups).
- If a scheduled task should post its output to Telegram, QQ, WeChat, or Feishu, say so explicitly in the prompt.
- Pausing or deleting a schedule only prevents future runs; stop an already running job inside its session. Archiving a session pauses its schedules until you restore and re-enable them.
- Changing the global timezone keeps one-time schedules at their original absolute moment and recalculates recurring schedules in the new timezone.

## Event wake-ups

To let a local script, build job, or monitor wake a Bot when something happens, ask the Bot inside an ordinary root session to register an **event wake-up endpoint** on the target computer.

Created endpoints appear under **Schedules → Event wake-ups**, where you can edit the name, handling instructions, and maintenance notes, or pause and delete them. The receiving computer and target session are fixed at creation.

From the **receiving computer**, send a POST request to the `localhost` URL shown in the endpoint details:

```bash
curl --fail-with-body '<endpoint URL from details>' \
  -H 'Content-Type: application/json' \
  --data-raw '{"event_id":"build-1842","text":"Build failed. Inspect the log and fix it."}'
```

- `event_id` deduplicates retries (the same ID is ignored for 7 days); you can optionally include structured JSON in `data`. A `202` response confirms the event was accepted.
- Bursts of events are batched over a 1-second window. If events flood the buffer, the endpoint is temporarily muted for 60 seconds and returns `429` to prevent runaway calls.

:::caution[Localhost only]
Event endpoints listen on a local loopback port without credentials. Never expose them to the internet through a reverse proxy, port forward, or tunnel.
:::

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Wrong next run time | Check **Settings → General → Timezone** and the cron/recurrence rule. |
| Marked as **Missed** | Confirm the Astral host was running at trigger time; update one-time tasks to a future time and re-enable. |
| Delivered, but no result | Open the target session to check for model errors, offline computers, or permissions. |
| Result in session, nothing in chat | Confirm the prompt instructs the Bot to send back to chat and check the send step. |
