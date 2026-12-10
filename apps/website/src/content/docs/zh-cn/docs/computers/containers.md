---
title: "容器电脑"
description: "用 Docker 容器为 Bot 提供独立的 Linux 运行环境。"
---

**容器电脑**在 Astral 里是一台独立的 Linux 电脑，有自己的文件系统和预装软件，与宿主机日常文件隔开，适合配给公开群聊的专用 Bot（隔离原则见[权限与隐私](/zh-cn/docs/start/safe-use/#公开群聊隔离)）。

如果你只是想直接处理电脑里现成的本地文件，[连接那台电脑](/zh-cn/docs/computers/connect/)更直接；宿主机文件不会自动出现在容器里。

## 1. 准备 Docker 环境

在准备跑容器的宿主机上安装并启动 Docker 兼容环境：

- **macOS**：Docker Desktop、OrbStack、Colima，或 Docker 后端的 Rancher Desktop。
- **Linux**：Docker Engine（含 Rootless Docker）或 Docker Desktop。
- **Windows**：Docker Desktop（Linux 容器模式；直接在 Astral 和 PowerShell 中使用即可，不需要进 WSL）。

运行 Astral 的系统账号需要有权直接执行 `docker` 命令，并且处于本地 Docker context（“使用本机容器”不支持远程 Docker context）。

## 2. 创建容器电脑

打开 **设置 → 电脑 → 添加电脑**，界面会自动检测 Server 主机的 Docker 环境：

- **在 Server 本机创建**：选**使用本机容器**（“本机”指 Server 所在主机，不一定是打开浏览器的电脑）。
- **在其他机器创建**：选**连接其他机器**并勾选**使用容器**，把命令复制到目标宿主机终端执行。

首次创建会拉取基于 Ubuntu 24.04 的镜像（已预装常用开发、文档、媒体、OCR、浏览器工具和中文字体，之后复用）。上线后到目标 Bot 的**电脑权限**里勾选授权即可使用。

## 持久化、更新与清理

- 容器日常会保留工作文件和 Bot 安装的软件。
- **更新 Daemon** 或升级 Astral 不会重建已有容器，也不会清空里面的文件；要换基础镜像，先备份文件再建新容器。
- 在 Astral 里撤销连接或删除登记**不会自动删掉宿主机上的容器**，需要去宿主机的容器管理器或 `docker rm` 自行清理。

## Linux Server 的 Docker 权限配置

如果 Linux Server 上已装好 Docker，但页面提示权限不足，用**运行 Astral Server 的系统账号**确认 `docker info` 能不加 `sudo` 执行：

```sh
id -un && id -nG && docker context show && docker info
```

按你的安全偏好二选一：

**方式 A：使用 Rootless Docker（权限更小，推荐）**

按 [Docker Rootless 指南](https://docs.docker.com/engine/security/rootless/)在同账号下安装后执行：

```sh
docker context use rootless
systemctl --user enable --now docker.service
docker info
```

确认安全选项里包含 `rootless`，且该账号已启用 `loginctl enable-linger <用户名>`。

**方式 B：加入 `docker` 组**（注意：`docker` 组等同宿主机 root 权限）

```sh
sudo usermod -aG docker <运行Server的用户名>
```

组变更需要重新登录或重启 `user@<UID>.service`（或重启机器）才能对已在运行的 systemd 用户服务生效，完成后回页面点**重新检测**。

## 常见问题

| 现象 | 处理方法 |
| --- | --- |
| 未检测到 `docker` 或引擎不可达 | 启动 Docker Desktop / Docker 服务，确认运行 Astral 的账号能找到本地 `docker`。 |
| 容器连不上本机 Server | 本机容器直接走宿主机路由连 Server，检查 Server 监听地址、本机防火墙与容器网络互通。 |
| 浏览器所在电脑装了 Docker 但入口不可用 | 页面检测的是 Server 主机；要在浏览器这台电脑建容器，改选“连接其他机器”并勾选使用容器。 |
