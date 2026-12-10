---
title: "连接 Telegram"
description: "创建 Telegram 机器人，获取 Chat ID，并接入私聊、群聊或论坛话题。"
---

运行 Astral 的电脑或服务器必须能访问 Telegram API（仅手机能打开 Telegram 不够）。

## 1. 创建机器人并拿到 Token

1. 在 Telegram 打开官方 [@BotFather](https://t.me/BotFather)，发送 `/newbot`，按提示设好名称和用户名。
2. 复制返回的 **Bot Token**。

如果复用已有机器人，先停掉原先占用它的其他程序；若之前配过 webhook，也要先移除，因为 Astral 使用长轮询接收消息，活动 webhook 会阻止连接。

## 2. 在 Astral 连接账号

打开 **设置 → Bot → 目标 Bot → 连接平台 → Telegram**，粘贴 Bot Token（服务器地址通常留默认）并连接。然后到 Telegram 打开机器人私聊，或把它拉进目标群。

## 3. 获取 Chat ID 并添加聊天

不需要去查后台，直接在目标聊天里发送命令：

- **私聊**：发送 `/chat_id`
- **群聊**：发送 `/chat_id@你的Bot用户名`（例如 `/chat_id@my_astral_bot`）

Astral 会直接回复 **Chat ID**（在论坛话题中还会附带 **Topic ID**）。这一步不调用模型，也不会自动授权聊天。

回到 Astral 该账号的 **已接入聊天**，选择刚发现的聊天（或按 Chat ID 查找；论坛话题需同时填父群 Chat ID 和 Topic ID）并绑定会话。完成后回到 Telegram **重新发送一条消息**测试（群里先直接回复刚才那条返回 Chat ID 的消息，确保在默认隐私模式下也能收到）。

## 4. 群聊隐私模式与论坛话题

Telegram 机器人默认开启群隐私模式，只能收到命令、被回复的消息或发给管理员的消息。想让 Bot 读取普通群消息和普通提及：

- 在 [@BotFather](https://t.me/BotFather) 里关闭该机器人的 **Group Privacy**，然后将机器人移出群再重新拉回群（或者给它授予群管理员权限）。

收到普通消息后，是否主动插话仍由 Astral 中该群的[群聊设置](/zh-cn/docs/chat/overview/#群聊设置参考消息与主动参与)控制。论坛里的每个话题可以分别添加并绑定独立会话。

## 图片、文件与群操作

支持直接收发图片、原始文档、引用和转发内容，也可以直接让 Bot 处理置顶、管理话题、查已知成员等群操作（接收群表情回应需要机器人为群管理员）。

## 常见问题

| 现象 | 排查方向 |
| --- | --- |
| 账号连不上 | 检查 Token、Astral 所在主机能否访问 Telegram，以及旧程序和 webhook 是否已停用。 |
| `/chat_id` 没反应 | 确认账号已启用、机器人在群内且有发言权限；群里必须带 `@Bot用户名`。 |
| 能拿到 Chat ID，发任务没反应 | 先到 Astral 的**已接入聊天**添加并绑定会话，再重新发消息；论坛话题核对 Topic ID。 |
| 私聊正常，群里不理人 | 先直接回复 Bot 发过的消息测试，再检查 BotFather 的 Group Privacy 设置和 Astral 群授权。 |
| Astral 已处理，Telegram 没收到 | 确认要求它把结果发回聊天，检查会话中的平台发送报错；频道需授予发言权限。 |
