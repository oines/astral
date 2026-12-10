---
title: "认识 Astral"
description: "Astral 是什么、三个核心概念，以及桌面版和 Server 怎么选。"
---

Astral 是一个直接操作你电脑的开源个人 AI 助手。你可以用自己的笔记本、台式机、Linux 服务器或 Docker 容器给它当工作环境，也可以把它接进 Telegram、QQ、微信或飞书，在手机上派活、收结果。

## 三个基本概念

- **Bot**：你配置好的助手，有自己的人格说明、模型列表、电脑权限和聊天账号。默认自带一个 **Astral** Bot；只有当你需要把私人工作和公开群聊彻底隔离，或者做不同分工时，才需要新建 Bot。
- **会话（Session）**：围绕一件事展开的连续对话。一个会话里可以随时切换不同的电脑，历史和上下文都连在一起。
- **电脑（Computer）**：实际存文件、跑命令的机器——可以是当前本机、其他电脑，也可以是 Docker 容器。文件始终留在它原本所在的电脑上，不会自动同步。

## 它是怎么工作的

<figure class="astral-diagram" data-pagefind-ignore>
  <svg viewBox="0 0 720 250" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="Astral 工作方式示意图：入口连接到 Astral，由 Bot 在已授权的电脑或容器中执行任务，并调用你连接的模型服务">
    <defs>
      <marker id="astral-arr-zh" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
        <path d="M 1 2 L 8 5 L 1 8" fill="none" stroke="var(--subtle)" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
      </marker>
    </defs>
    <text x="108" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">入口</text>
    <text x="360" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">Astral</text>
    <text x="612" y="22" text-anchor="middle" fill="var(--muted)" font-size="11.5">执行与文件位置</text>
    <rect x="20" y="38" width="176" height="54" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="108" y="61" text-anchor="middle" fill="var(--ink)" font-size="13" font-weight="500">桌面版 / 浏览器</text>
    <text x="108" y="80" text-anchor="middle" fill="var(--muted)" font-size="11">对话、看过程与文件</text>
    <rect x="20" y="108" width="176" height="54" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="108" y="131" text-anchor="middle" fill="var(--ink)" font-size="13" font-weight="500">聊天软件</text>
    <text x="108" y="150" text-anchor="middle" fill="var(--muted)" font-size="11">Telegram · QQ · 微信 · 飞书</text>
    <rect x="256" y="46" width="208" height="108" rx="8" fill="var(--surface)" stroke="var(--subtle)" />
    <text x="360" y="77" text-anchor="middle" fill="var(--ink)" font-size="14" font-weight="600">Astral</text>
    <text x="360" y="97" text-anchor="middle" fill="var(--muted)" font-size="11.5">桌面版 或 Linux Server</text>
    <line x1="278" y1="112" x2="442" y2="112" stroke="var(--line)" />
    <text x="360" y="133" text-anchor="middle" fill="var(--muted)" font-size="11">Bot · 会话 · 权限 · 定时与唤醒</text>
    <rect x="524" y="34" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="59" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">安装所在主机</text>
    <rect x="524" y="84" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="109" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">其他已连接电脑</text>
    <rect x="524" y="134" width="176" height="40" rx="7" fill="var(--page)" stroke="var(--line)" />
    <text x="612" y="159" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">Docker 容器</text>
    <rect x="236" y="194" width="248" height="42" rx="7" fill="var(--page)" stroke="var(--line)" stroke-dasharray="4 3" />
    <text x="360" y="213" text-anchor="middle" fill="var(--ink)" font-size="12.5" font-weight="500">你的模型服务</text>
    <text x="360" y="228" text-anchor="middle" fill="var(--muted)" font-size="10.5">API Key · 账号登录 · 自定义接口</text>
    <path d="M 196 65 L 250 86" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-zh)" />
    <path d="M 196 135 L 250 116" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-zh)" />
    <path d="M 464 82 L 518 56" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-zh)" />
    <path d="M 464 104 L 518 104" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-zh)" />
    <path d="M 464 126 L 518 152" fill="none" stroke="var(--subtle)" stroke-width="1.25" marker-end="url(#astral-arr-zh)" />
    <path d="M 360 154 L 360 189" fill="none" stroke="var(--subtle)" stroke-width="1.25" stroke-dasharray="3 3" marker-end="url(#astral-arr-zh)" />
  </svg>
  <figcaption>无论从桌面端、浏览器还是聊天软件发任务，请求都由 Astral 调度到对应电脑或容器执行；模型请求由 Astral 所在主机直接发往你配置的模型服务。</figcaption>
</figure>

Astral 不自带模型额度，你需要连上自己已有的模型服务（API Key、支持的账号登录或自建兼容服务）。

## 选桌面版还是 Server

- **先在自己电脑上用**：装[桌面版](/zh-cn/docs/start/get-astral/)。自带本地服务，不用配登录账号，打开直接引导配置。合上电脑或退出应用后，定时任务和聊天连接会暂停。
- **需要 24 小时在线、随时用手机或浏览器访问**：把 [Server 部署到 Linux 服务器](/zh-cn/docs/hosting/server/)。浏览器只负责显示界面，任务默认跑在服务器上；想顺手操作笔记本，再把笔记本[连接进来](/zh-cn/docs/computers/connect/)即可。

装好后跟着[首次配置](/zh-cn/docs/start/first-steps/)连上模型和电脑就能用。如果你打算把 Bot 放进公开群聊，先读[权限与隐私](/zh-cn/docs/start/safe-use/)。
