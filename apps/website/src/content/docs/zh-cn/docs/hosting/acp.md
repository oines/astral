---
title: "连接兼容客户端（ACP）"
description: "将支持 WebSocket ACP 的编辑器或客户端连接到指定 Bot，与 Astral 共享实时会话。"
---

如果你使用支持 WebSocket 传输的 ACP 客户端或编辑器，可以直接连到 Astral 的某个 Bot，在客户端和 Astral 网页里同步查看与继续同一个会话。

## 获取地址与创建令牌

1. 打开 **设置 → Bot → 目标 Bot → 基本设置 → 外部接入**，复制 **ACP WebSocket 地址**（`/acp` 路径，所有 Bot 共用地址，由令牌区分目标 Bot）。
2. 点**创建令牌**，用途选择 **ACP**，按客户端或设备命名。关闭窗口前先复制保存。
3. 在客户端里填写 `/acp` 地址，并在升级请求头配置 `Authorization: Bearer <token>`（公网访问用 [HTTPS 部署](/zh-cn/docs/hosting/server/#通过-https-反向代理访问)的 `wss://` 地址，反向代理需转发 WebSocket 升级与 `Authorization` 请求头）。

仅支持本地 `stdio` 的 ACP 客户端需要配合 WebSocket 适配器使用。

## 权限与安全提醒

- ACP 令牌允许访问该 Bot 的普通、未归档且非私密会话，也允许客户端切换会话模型、归档会话，以及挂载可由 Astral Server 访问的远程 HTTP/SSE MCP 工具。
- 只把令牌交给可信客户端，并为不同设备单独签发；怀疑泄露时直接在**外部接入**撤销即可立刻断开连接。
- 协议细节与客户端实现请直接参考 Astral 源码与 [ACP v1 规范](https://agentclientprotocol.com/protocol/v1/session-setup)。
