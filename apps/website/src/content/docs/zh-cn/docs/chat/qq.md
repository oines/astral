---
title: "连接 QQ"
description: "通过 NapCat 接入普通 QQ 号，或通过 QQ 开放平台接入官方 Bot。"
---

QQ 支持两种接入方式：

- **[QQ NapCat](#qq-napcat)**：用普通 QQ 号和好友、群成员对话（不需要 QQ 开放平台账号）。
- **[QQ 官方 Bot](#qq-官方-bot)**：用 QQ 开放平台创建的官方机器人（App ID / App Secret）。

## QQ NapCat

准备一个给 Astral 用的 QQ 号，以及**另一个用于发测试消息的 QQ 号**（登录在 NapCat 上的账号自己发的消息不会唤醒 Bot）。

### 1. 登录 NapCat

如果电脑上已有 NapCat 实例，直接复用，不要把同一个 QQ 号重复登录两套实例。尚未安装可参考 [NapCat 官方安装指南](https://napneko.github.io/guide/boot/Shell)。

从启动日志里找到 WebUI 地址（常见为 `http://127.0.0.1:6099/webui/`）和登录密码，登录后扫码上线目标 QQ 号，并修改默认 WebUI 密码。

:::note[WebUI 密码不是接入 Token]
WebUI 只是 NapCat 的管理后台，它的地址和登录 Token **不要**填进 Astral。下面要在 WebUI 里新建两个 OneBot 服务。
:::

### 2. 开启 HTTP 与正向 WebSocket 两个服务

在 NapCat WebUI 的 **网络配置** 中，同时启用一个 **HTTP 服务端**（发送与查询）和一个 **WebSocket 服务端（正向 WebSocket）**（接收消息）。不要选客户端或反向 WebSocket；HTTP 表单里的“启用 Websocket”也不能替代独立的正向 WebSocket 服务。

同机直接运行时的参考配置：

| 配置项 | HTTP 服务端 | WebSocket 服务端 |
| --- | --- | --- |
| 名称 | `astral-http` | `astral-ws` |
| Host | `127.0.0.1` | `127.0.0.1` |
| Port | `3000` | `3001` |
| 消息格式（`messagePostFormat`） | `Array` / `array` | `Array` / `array` |
| Token | 设置一个 Access Token | 填与左边**完全相同**的 Token |
| 启用 | 开启 | 开启 |

心跳间隔留默认即可，“上报自身消息”可关闭。

### 3. 开启附件读取

在 NapCat 的 **OneBot 配置** 中开启 **启用本地文件到 URL**（`enableLocalFile2Url`）并保存。不开启这一项时，Astral 拿不到 NapCat 落盘的本地附件。

### 4. 连接到 Astral

在 **设置 → Bot → 目标 Bot → 连接平台 → QQ** 中选 **QQ NapCat**，填入刚才配好的两个地址和共同 Token：

- **NapCat HTTP 地址**：`http://127.0.0.1:3000`（不要加 `/get_login_info` 等路径）
- **NapCat 正向 WebSocket 地址**：`ws://127.0.0.1:3001`（不要加 `/api`）
- **Access Token**：上面两个服务共用的 Token（只填值，不加 `Bearer `）

这里的 `127.0.0.1` 指**运行 Astral 的机器**。如果 NapCat 跑在 Docker 或另一台机器上，看下方[跨容器或跨电脑连接 NapCat](#跨容器或跨电脑连接-napcat)。

### 5. 添加聊天并测试

先在 QQ 里让这个账号加好测试好友或加入目标群。再到 Astral 账号的 **已接入聊天** 添加（找不到时用 Chat ID 查找）：

- 私聊：`private:<对方QQ号>`
- 群聊：`group:<群号>`

添加后，用**另一个 QQ 号**发一条消息测试（群里要用 QQ 的 `@` 选择器真正提及它，手打昵称不算）。NapCat 发出去的是纯文本，Markdown 标记会原样显示；断线期间漏掉的消息恢复后不会补推。

## 跨容器或跨电脑连接 NapCat

Astral **只允许本机回环地址使用明文 `http://` / `ws://`**；填写局域网 IP、域名或 Docker 服务名时，必须走 `https://` / `wss://`（带受信任证书，代理需支持 WebSocket 升级并保留 `Authorization` 请求头）。常见三种部署方式：

### NapCat 在 Docker，Astral 在同一宿主机

在已有 NapCat Compose 配置里把端口发布到宿主机 `127.0.0.1`：

```yaml
services:
  napcat:
    ports:
      - "127.0.0.1:6099:6099" # WebUI
      - "127.0.0.1:3000:3000" # HTTP
      - "127.0.0.1:3001:3001" # 正向 WebSocket
```

在容器内 NapCat WebUI 把两个服务的 Host 改为 `0.0.0.0`，Astral 里依然填 `http://127.0.0.1:3000` 和 `ws://127.0.0.1:3001`。

### NapCat 在另一台机器（SSH 转发）

NapCat 保持只监听自己的 `127.0.0.1`，在**运行 Astral 的机器**上做本地端口转发：

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:13000:127.0.0.1:3000 \
  -L 127.0.0.1:13001:127.0.0.1:3001 \
  USER@NAPCAT_HOST
```

保持该连接在线，Astral 里填 `http://127.0.0.1:13000` 和 `ws://127.0.0.1:13001`。需要打开远程 WebUI 时，同理转发 `6099` 端口到本机即可。

## QQ 官方 Bot

不需要 NapCat，直接用 QQ 开放平台创建的机器人：

1. 在 [QQ 开放平台](https://q.qq.com/) 拿到应用的 **App ID** 和 **App Secret**，并配置好测试用户/群与所需收发权限。
2. 在 **设置 → Bot → 目标 Bot → 连接平台 → QQ** 选择 **QQ 官方 Bot** 填入连接（默认网关地址无需改动，无需公网 webhook）。
3. 从获准的 QQ 用户或群发一条消息让 Astral 发现聊天，再到 **已接入聊天** 添加（手工填写时使用应用实际收到的 `private:<user_openid>` 或 `group:<group_openid>`，不是 QQ 号或群号）。
4. 添加后重新发一条消息验证（群里真正 `@` 机器人）。

目前仅接入私聊和获准群聊（不含 QQ 频道），不支持消息表情回应；Markdown、模板与文件发送受 QQ 开放平台权限限制。

## 常见问题

| 现象 | 排查方向 |
| --- | --- |
| WebUI 能开，Astral 连不上 | 确认 HTTP 和正向 WebSocket 两个服务都已启用，不要填 WebUI 端口。 |
| `401` / `403` 或 Token 错误 | 核对 HTTP、WS 与 Astral 三处填的是同一个 OneBot Token（不是 WebUI 密码），反代需透传 `Authorization`。 |
| WebSocket 连不上或收不到消息 | 确认建的是正向 WebSocket **服务端**、格式为 `array`、地址不带 `/api`，且 QQ 在线。 |
| 提示两个服务对应不同账号 | 检查端口映射或代理，确认两条连接指向同一个 NapCat 实例和 QQ 号。 |
| 已连接但不触发任务 | 确认聊天已添加到**已接入聊天**，NapCat 需用另一个 QQ 号发消息，群里需真正 `@`。 |
| 文字正常，收不到文件/图片 | 开启 `enableLocalFile2Url`，检查文件 URL 从 Astral 所在主机可达。 |
