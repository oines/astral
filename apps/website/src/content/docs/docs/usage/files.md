---
title: "Files and multiple computers"
description: "Upload files, preview and download results, and work across multiple computers in a single session."
---

In Astral, **files always stay on the computer where they live**. The browser is only a window into your machines.

For example, if you open a remote Server from your laptop browser while the session is pointed at “Office PC”, uploaded attachments and generated files land on Office PC.

## Giving the Bot files

- **Local originals in Desktop** — When the session uses this computer, selecting, dropping or pasting an existing file adds an original file reference. The Bot receives the local path and can edit the original. Moving, deleting or replacing it can break the reference. Make a copy first if you want to keep the original untouched.
- **Uploaded attachments** — The browser, Desktop with another computer selected, and clipboard screenshots without a file path send a copy to the selected computer. A hosting provider may limit the size of each upload.
- **Point to paths on a computer:** Provide the file's absolute or relative path on that computer (Windows accepts native `C:\...` as well as `/c/...` and `/mnt/c/...`).

Vision models can see common images such as PNGs and JPEGs directly. Conversation history keeps the image the model received. Astral sends formats such as SVG and HEIC as files so the Bot can work with the originals. For local images larger than 20 MiB, the Bot gets the file path.

Built-in file tools read or write up to 32 MiB per call. For larger files, ask the Bot to process them with command-line tools.

## Preview, browse, and download

- **Images:** Click any image in the session to zoom or download.
- **Documents and code:** Click a file link from the Bot to preview, copy, or download in the right-hand workspace pane. Use **Refresh preview** after edits.
- **File explorer:** Open the **Files** tab on the right to browse the computer's directories (on Desktop with a local computer, right-click also reveals files in Finder / File Explorer). Browsing does not change the Bot's working directory.

If a file link fails to open, check three things: the source computer is online (**Settings → Computers**), the Bot still has access to it, and the file still exists at that path.

To revise a file, choose **Reference in chat** in its preview and add your instructions. You can reuse a saved attachment directly. For a live file, Astral adds the computer and path to your draft. Ask the Bot to save revisions as separate files if you want to compare them later.

## Work across computers

One session can span multiple computers authorized for the same Bot—for example, running a script on a Linux server and then generating charts on your desktop, all in one thread.

You can switch computers in the composer while the session is idle, and the Bot can switch between its authorized computers automatically during a task.

What happens when you switch computers:

| Item | After switching computers |
| --- | --- |
| **Messages and execution trace** | Stay together in the same session. |
| **Earlier file links** | Still point to the computer that originally produced them. |
| **Running processes** | Keep running on the machine that started them until they finish, stop, or disconnect. |
| **Files, installed tools, environment** | Stay on each machine—**nothing syncs automatically**. Ask the Bot to copy files across or use Git when needed. |

Identical paths on two computers are completely separate files. If a source computer goes offline, past conversation history stays readable, while opening original files requires that computer to reconnect.

## Files in chat apps

In Telegram, QQ, WeChat, and Feishu, you can send images and files to the Bot or ask it to send generated files back.

- Files created on a computer are **not sent to chat automatically**—ask the Bot to send the result back to the chat.
- Incoming chat images use a lightweight preview by default; when fine text in a screenshot matters, ask the Bot to download and inspect the original image.
- Outbound attachments stream directly from the source computer—do not move or delete the file while it is sending.
