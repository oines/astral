---
title: "Permissions and privacy"
description: "Computer access boundaries, public group isolation, where your data goes, and how to stop a task."
---

Using Astral safely comes down to three boundaries: **which computers a Bot can reach, who can trigger it, and where your data is sent**.

## Computer access and OS permissions

When a Bot runs commands or accesses files on a computer, it has the full permissions of the **OS user account running that computer's daemon**.

A working directory is only a default starting path—**it is not a sandbox**. Anything that OS account can read or modify is reachable by the Bot, and running as `root` gives the Bot `root` privileges. For real filesystem isolation, use a restricted OS account, a dedicated machine, or a [Docker container](/docs/computers/containers/).

You can grant or revoke machines anytime under **Settings → Bots → your Bot → Computer access**. Setting a default computer only picks the starting machine for new sessions; the Bot can still switch to any other authorized computer.

## Isolate public group chats

Once a group chat is connected, **anyone in that group can give the Bot tasks**. Astral has no per-member whitelist and does not prompt for approval before each command. If the chat account itself has group admin rights, the Bot can use them too.

Before connecting a public or shared group:

1. **Create a dedicated Bot** instead of reusing your personal assistant.
2. **Authorize only a dedicated machine or [Docker container](/docs/computers/containers/).** Make sure your personal computer is unchecked, and never mount your home directory, SSH keys, or Docker socket into the container.
3. **Keep the chat account on “Only specified chats”**, add only the intended group, and limit the account's admin rights on the chat platform.

## Separate personal work from shared chats

Sessions under the same Bot can search each other's history and may share default directories on the same computer.

- The cleanest boundary is separate Bots with separate computers.
- When sharing one Bot, mark personal sessions as [private](/docs/usage/conversations/#private-sessions) so other sessions under that Bot cannot discover or read them (the Web admin can still view them, and local files still require OS/directory separation).

In the [Work graph](/docs/usage/work-graph/), a Bot can see a record only when the current session can read its sources and supporting evidence. A session connected to a chat can see work from that chat and its accessible subagents. You may be able to open a record on the web but lack permission to reference it in a group chat.

## Where your data goes

| Data | Destination | Notes |
| --- | --- | --- |
| Messages, files/images read by the Bot, command output | **Your configured model providers** | Files stay on your computer, but anything loaded into context is sent to the active model (including private sessions and fallback models). |
| Work graph | **Your configured model providers** | The Bot and its subagents can receive titles and links between accessible records, then look up descriptions and original messages as needed. |
| Web search queries | **Your configured search provider** | Sent only when the Bot runs a web search. |
| Group messages | **Astral local archive** | Also enters the group session when “Include group chat messages” is enabled; when disabled, ordinary chat stays in the archive only. |

## Untrusted files and third-party skills

Web pages, external attachments, and third-party repositories can contain prompt-injection text, and third-party skills can include executable scripts. Inspect a skill's `SKILL.md` and scripts before installing it. Persona text and `AGENTS.md` are guidance, not security controls—rely on computer permissions and OS/container isolation for actual enforcement.

## Stopping a bad run

Stopping a task or revoking access prevents further actions, but already modified files or sent messages must be reverted separately:

1. Click **Stop** in the session and wait for the run to end.
2. Expand the execution trace to see which commands ran, which files changed, and what messages were sent.
3. If the task came from a chat platform, disable that chat account to block incoming messages.
4. Revoke the Bot's computer access or [disconnect the computer](/docs/computers/connect/#disconnect-or-uninstall) if needed.

## Credentials and backups

- The **Web admin account** controls every Bot, computer, and private session—do not share it as a restricted member account, and put public servers behind [HTTPS](/docs/hosting/server/#use-an-https-reverse-proxy).
- Treat **API keys, platform tokens, recovery codes, and pairing commands** as secrets; scrub them before sharing logs or screenshots.
- Full **Server backups** include chat history and credential decryption keys; store them encrypted or offline.
