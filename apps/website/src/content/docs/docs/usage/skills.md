---
title: "Skills and AGENTS.md"
description: "Save reusable workflows as SKILL.md, document directory conventions in AGENTS.md, and sync shared skills across computers."
---

Save repeatable procedures as **Skills (`SKILL.md`)**, and put directory-specific rules in **`AGENTS.md`**.

| File | Purpose | Scope |
| --- | --- | --- |
| `SKILL.md` | Reusable procedures, checklists, templates, and helper scripts | Project, local user, or all permanent computers of one Bot |
| `AGENTS.md` | Project layout, conventions, and constraints | **Exact current working directory only** (does not search parent directories) |

## Built-in skills

Computers running a current Daemon automatically receive Astral's built-in skills so a Bot can create skills, search past sessions, and manage schedules or event wake-ups. Capabilities that call the Astral API require [**Enable Astral API**](/docs/computers/connect/#control-astral-api-access) on that computer (helper scripts require Python 3.8+).

Astral updates overwrite edits inside the built-in skills directory; copy a skill to your user or project skills directory if you want to customize it.

## Create a skill

Confirm your session's computer and working directory, then create the file yourself or ask the Bot to write it:

- **Project-only:** `<working-dir>/.agents/skills/<skill-name>/SKILL.md`
- **All projects for this user on this computer:** `~/.agents/skills/<skill-name>/SKILL.md`

Example (`.agents/skills/release-check/SKILL.md`):

```md
---
name: release-check
description: Verify CHANGELOG, version metadata, and tests before cutting a release.
---

1. Check that the git working tree is clean.
2. Confirm CHANGELOG covers the changes in this release.
3. Run the test suite and report any failures without pushing.
```

`name` and `description` in the frontmatter are required so the Bot knows when to load the full instructions. Place companion scripts or templates in the same skill folder. Inspect third-party skills before using them—see [Untrusted files and third-party skills](/docs/start/safe-use/#untrusted-files-and-third-party-skills).

## Add `AGENTS.md`

Place an `AGENTS.md` in a project directory to document layout, commands, and constraints. Astral only loads `AGENTS.md` from the **current working directory**; if a session moves into a subdirectory, the parent directory's `AGENTS.md` is not loaded automatically.

## Sync skills across computers (Shared skills)

To use the same skill across all permanent computers authorized for a Bot, use **shared skills** (each Bot has its own published list):

1. Ask the Bot to create or edit a shared skill and test it locally first.
2. Make sure the current computer has [**Enable Astral API**](/docs/computers/connect/#control-astral-api-access) enabled, then ask the Bot to **publish** it.
3. Other permanent computers authorized for that Bot automatically sync the published version (offline machines catch up when reconnecting; syncing replaces that skill's folder).
4. To remove a published skill, ask the same Bot to delete it by name from an Astral-API-enabled computer.

If a Bot does not see a skill you just created, check four things: the active computer and working directory, the exact filename `SKILL.md`, valid `---` frontmatter with non-empty `name` and `description`, and whether the computer's Daemon needs an update.
