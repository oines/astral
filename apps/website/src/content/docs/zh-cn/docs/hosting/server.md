---
title: "部署与运行 Server"
description: "在 Linux 服务器部署 24 小时在线的 Astral Server，配置 HTTPS 反向代理和常用启动参数。"
---

把 Astral Server 部署到长期在线的 Linux 服务器后，电脑合上也能通过浏览器随时访问，保持聊天连接与定时任务持续运行。

## 准备条件

- 一台支持 `systemd` 的 Linux（x86_64 或 ARM64）服务器，带有 `bash`、`curl`、`python3`、`sha256sum`、`flock`、`systemctl`、`loginctl`。
- 用你打算运行 Astral 的系统账号登录 SSH（推荐普通账号；以 `root` 运行会让 Bot 在这台服务器上拥有 root 权限）。

## 1. 一键安装

在服务器终端执行（无法直连 GitHub 看下方[无法直连 GitHub](#无法直连-github)）：

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh | bash
```

按提示输入网页管理员用户名和密码（独立于 SSH 账号；忘记密码可按[账户恢复](/zh-cn/docs/hosting/security/#无法登录时恢复)重置）。看到 `Astral Server … is ready` 表示后台服务已启动并设为开机自启，此时可以关闭 SSH。

在浏览器打开 `http://<服务器IP>:4545` 登录，接着完成[首次配置](/zh-cn/docs/start/first-steps/)。

## 2. 管理后台服务、升级与卸载

以**当初安装 Astral 的同一系统账号**执行：

| 操作 | 命令 |
| --- | --- |
| 查看状态 / 日志 | `systemctl --user status astral-server.service` / `journalctl --user -u astral-server.service` |
| 启动 / 停止 / 重启 | `systemctl --user start\|stop\|restart astral-server.service` |
| 开关开机自启 | `systemctl --user enable\|disable astral-server.service` |

若提示 `Failed to connect to bus`，见[用户服务管理器连接失败](/zh-cn/docs/hosting/troubleshooting/#用户服务管理器连接失败)。

- **升级**：等当前任务结束，到 **设置 → 关于与诊断** 点**更新并重启**，或用原账号重跑安装命令（使用过自定义 `--root` 时带上原目录）。账户、会话与电脑配置全部保留。
- **卸载**：停止运行中的任务后用原账号执行（会保留全部数据、会话和工作文件，只移除程序与服务）：

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh -o install-server.sh
bash install-server.sh --uninstall
```

## 通过 HTTPS 反向代理访问

公网长期访问建议配域名与 HTTPS（Passkey 登录也要求真实 HTTPS）。以 [Caddy](https://caddyserver.com/docs/install) 为例，先解析域名并开放 `80`/`443` 端口，再写入 `/etc/caddy/Caddyfile`：

```text title="Caddyfile"
astral.example.com {
    reverse_proxy 127.0.0.1:4545
}
```

重载配置生效：

```sh
sudo systemctl reload caddy
```

若反向代理和 Astral 不在同一台机器，需通过 `--trusted-proxy <代理IP或CIDR>`（或环境变量 `ASTRAL_TRUSTED_PROXIES`）声明可信代理，并确保代理保留 `Host`、支持 WebSocket 并及时转发 SSE。若开启了主机名限制，记得先[放行该域名](/zh-cn/docs/hosting/security/#主机名限制)。

要用[短命令连接电脑](/zh-cn/docs/computers/connect/#在另一台电脑上手动输入命令)，请将 `/s/` 和 `/w/` 下的请求直接转发给 Astral，保留原始 `Host`，并由代理为 HTTPS 请求设置 `X-Forwarded-Proto: https`。这些路径包含一次性配对码，请关闭缓存并从访问日志中排除这些路径。若代理要求先网页登录，请改用完整命令。

## 常用安装选项

先下载 `install-server.sh`，再按需附加参数：

- **改端口或仅监听本机**：`bash install-server.sh --listen 127.0.0.1:4545`（或 `--listen 0.0.0.0:4546`）
- **改安装与数据目录**：`bash install-server.sh --root /srv/my-astral`（之后升级和卸载都需带上同一个 `--root`）
- **关闭直接远程管理**：`bash install-server.sh --allow-remote-management=false`（仍可通过本机反代或 SSH 转发访问；不影响电脑连接）
- **自定义 systemd 参数**：用 `systemctl --user edit astral-server.service` 写 drop-in 覆盖，避免升级覆盖基础服务文件。

目前没有官方 Server Docker 镜像；文档中的 Ubuntu 镜像仅用于[容器电脑](/zh-cn/docs/computers/containers/)。

## 无法直连 GitHub

通过第三方 [GH-Proxy](https://gh-proxy.com/docs/github-accelerator/) 代理安装脚本和程序下载（下载文件仍做完整校验；之后要取消代理可重跑安装器加 `--github-proxy ''`）：

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://gh-proxy.org/https://github.com/oines/astral/releases/latest/download/install-server.sh \
  | bash -s -- --github-proxy https://gh-proxy.org/
```
