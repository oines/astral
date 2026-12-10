---
title: "连接飞书"
description: "创建飞书企业自建应用、配置权限与长连接事件，把私聊和群聊接入 Astral。"
---

飞书需要通过**企业自建应用**的机器人能力接入（群里的自定义 webhook 机器人只能单向推消息，不能用）。权限与版本发布可能需要企业管理员审批，先把自己和测试成员加入应用可用范围即可。

整个配置有严格先后顺序：**创建应用 → 导权限并首次发布 → 连接 Astral → 配长连接事件并再次发布 → 添加聊天**。必须先在 Astral 连上应用，飞书后台才允许保存“长连接接收事件”。

## 1. 创建应用并获取凭证

1. 打开[飞书开发者后台](https://open.feishu.cn/app)，新建企业自建应用。
2. 在**添加应用能力**里启用**机器人**。
3. 到**凭证与基础信息**复制 **App ID** 和 **App Secret**（在 Astral 表单里填完 App ID 后，也可直接点**配置飞书应用**跳去权限页）。

## 2. 批量导入权限并首次发布

打开应用的 **开发配置 → 权限管理 → 批量导入/导出权限**，粘贴下面这段 JSON 并申请开通：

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

权限对应关系：

| 权限 | 作用 |
| --- | --- |
| `im:message.p2p_msg:readonly` | 接收私聊消息 |
| `im:message.group_msg` | 接收群消息与 `@`，读取群消息和群内引用（敏感权限，按企业流程申请） |
| `im:message:readonly` | 读取消息内容、下载收到的附件和表情回应 |
| `im:message:send_as_bot` | 发送和撤回 Bot 消息 |
| `im:resource` | 上传图片与文件 |
| `im:chat:readonly` | 读取群名等聊天信息 |
| `im:message.reactions:write_only` | 添加和移除 Bot 自己的表情回应 |

接着进入 **版本管理与发布**，创建版本、将自己和测试成员加入**可用范围**并完成发布审核。权限处于“待发布”状态时尚未生效。

## 3. 在 Astral 连接应用

打开 **设置 → Bot → 目标 Bot → 连接平台 → 飞书**，填入 App ID 和 App Secret 连接（默认服务器地址无需修改）。保持 Astral 运行，继续下一步。

## 4. 开启长连接事件并再次发布

回到飞书开发者后台，打开 **事件与回调 → 事件配置**：

1. 将订阅方式改为 **使用长连接接收事件** 并保存（Astral 主动连飞书，无需公网 webhook；保存时 Astral 必须已在线连接）。
2. 添加三个事件：
   - `im.message.receive_v1`（接收消息）
   - `im.message.reaction.created_v1`（新增表情回应）
   - `im.message.reaction.deleted_v1`（移除表情回应）
3. 返回 **版本管理与发布**，创建并发布新版本，让事件配置与新权限生效。

## 5. 添加聊天并测试

用可用范围内的账号给机器人发私聊，或把机器人拉进群后真正 `@` 它发一条消息，让 Astral 发现聊天。随后在 Astral 该账号的 **已接入聊天** 中添加并绑定会话（手工查找使用 `oc_…` 形式的 Chat ID；飞书线程与父聊天共用会话）。

添加完成后，回到飞书重新发一条消息验证回复。图片可与文字、提及组合发送；普通文件会与文字分开发送。

## 常见问题

| 现象 | 检查项 |
| --- | --- |
| Astral 提示机器人未激活 | 完成第 2 步的首次发布、启用与管理员审批。 |
| 保存长连接失败 | 先在 Astral 连上账号并保持运行，确认 Astral 主机能访问飞书。 |
| 飞书里搜不到应用或发不了私聊 | 检查用户是否在应用**可用范围**内、版本已发布且未被管理员禁用。 |
| 账号已连上，但发现不了聊天 | 检查 `im.message.receive_v1`、消息权限和第 4 步的新版本是否都已发布生效。 |
| 只有 Chat ID 没有群名 | 检查 `im:chat:readonly` 是否已生效。 |
| 能收文字，附件或引用读不到 | 检查 `im:message:readonly`（群内还需 `im:message.group_msg`）并发布生效。 |
