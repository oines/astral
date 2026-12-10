---
title: "Connect Feishu"
description: "Create a Feishu self-built enterprise app, import permissions, enable long-connection events, and connect chats."
---

Feishu requires an **enterprise self-built app** with the Bot capability enabled (group custom webhook bots are one-way only and cannot be used). Permissions and releases may need workspace admin approval—add yourself and testers to the app's availability scope first.

Follow the steps in order: **create app → import permissions & publish v1 → connect in Astral → enable long-connection events & publish v2 → add chats**. Astral must be connected before Feishu allows saving the long-connection event subscription.

## 1. Create the app and copy credentials

1. Open the [Feishu Developer Console](https://open.feishu.cn/app) and create a custom enterprise app.
2. Under **Add Features**, enable **Bot**.
3. Copy the **App ID** and **App Secret** from **Credentials & Basic Info** (once you enter the App ID in Astral, you can also click **Configure Feishu app** to jump directly to its permissions page).

## 2. Import permissions and publish v1

Open **Permissions & Scopes → Batch Import/Export**, paste the JSON below, and request the permissions:

```json
{
  "scopes": {
    "tenant": [
      "im:chat:readonly",
      "im:message:readonly",
      "im:message.p2p_msg:readonly",
      "im:message.group_msg",
      "im:message:send_as_bot",
      "im:resource",
      "im:message.reactions:write_only"
    ],
    "user": []
  }
}
```

What each scope covers:

| Scope | Purpose |
| --- | --- |
| `im:message.p2p_msg:readonly` | Receive direct messages |
| `im:message.group_msg` | Receive group messages and mentions; read group messages and quotes (sensitive scope) |
| `im:message:readonly` | Read message content, download attachments, and read reactions |
| `im:message:send_as_bot` | Send and recall Bot messages |
| `im:resource` | Upload images and files |
| `im:chat:readonly` | Read chat metadata such as group names |
| `im:message.reactions:write_only` | Add and remove the Bot's own reactions |

Next, open **Version Management & Release**, create a version, add yourself and test users to **Availability**, and complete publishing/approval. Permissions marked “pending release” are not active yet.

## 3. Connect the app in Astral

Go to **Settings → Bots → your Bot → Connect platform → Feishu**, enter the App ID and App Secret (keep the default server URL), and connect. Keep Astral running for the next step.

## 4. Enable long-connection events and publish v2

Back in the Feishu Developer Console under **Events & Callbacks → Event Configuration**:

1. Switch the subscription method to **Receive events through persistent connection (long connection)** and save. Astral connects outbound to Feishu—no public webhook is needed, but Astral must already be online.
2. Add three events:
   - `im.message.receive_v1` (receive messages)
   - `im.message.reaction.created_v1` (reaction added)
   - `im.message.reaction.deleted_v1` (reaction removed)
3. Return to **Version Management & Release**, create and publish a new version so the event subscription and permissions take effect.

## 5. Add a chat and verify

Send a DM from an authorized user—or add the Bot to a group and `@` mention it—so Astral discovers the chat. Add it under **Connected chats** and bind a session (manual lookups use the `oc_…` Chat ID; Feishu threads share their parent chat's session).

Send a fresh message in Feishu to confirm replies. Images can be combined with text and mentions; ordinary files send separately from text.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Astral says the bot is not activated | Complete the initial release, enablement, and admin approval in Step 2. |
| Cannot save long-connection mode | Connect the account in Astral first and verify the Astral host can reach Feishu. |
| Cannot find the app or DM it | Add the user to **Availability**, publish the version, and check it is not disabled by an admin. |
| Connected, but chats are not discovered | Confirm `im.message.receive_v1`, message scopes, and the Step 4 version are all published. |
| Only Chat ID shows, no group name | Verify `im:chat:readonly` is active in the published version. |
| Text works, attachments or quotes fail | Verify `im:message:readonly` (plus `im:message.group_msg` for groups) is published. |
