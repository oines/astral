---
title: "下载与安装"
description: "下载桌面版安装包，或一行命令把 Astral Server 部署到 Linux 服务器。"
---

初次使用建议直接装桌面版；想让 Bot 全天在线再看下方的 [Linux Server 安装](#部署到-linux-服务器)。

<span id="下载桌面版"></span>

## 下载桌面版

<p><span data-astral-release-status data-fallback-version="0.1.45" data-latest-prefix="最新发行版：" aria-live="polite">可用版本：v0.1.45</span> · <a data-astral-release-notes href="https://github.com/oines/astral/releases/tag/v0.1.45">发行说明与校验和</a> · <a href="https://github.com/oines/astral/releases/latest">GitHub 最新版</a></p>

<div class="astral-download-panel" data-astral-download-panel data-locale="zh-cn" data-pagefind-ignore hidden>
  <div class="astral-download-panel-head">
    <strong data-astral-panel-heading></strong>
    <p data-astral-panel-note></p>
  </div>
  <div class="astral-download-panel-actions">
    <a class="astral-download-primary" data-astral-panel-primary href="#下载桌面版"></a>
    <a class="astral-download-secondary" data-astral-panel-secondary href="#下载桌面版"></a>
  </div>
</div>

<label class="astral-mirror-toggle" data-astral-mirror-wrap data-pagefind-ignore hidden>
  <input type="checkbox" data-astral-mirror />
  <span>GitHub 下载慢或失败时，切换为第三方 GH-Proxy 镜像链接</span>
</label>

| 平台 | 架构 | 安装包 |
| --- | --- | --- |
| macOS | Apple 芯片（M 系列） | <a data-astral-download="mac-arm64-dmg" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-mac-arm64.dmg">DMG</a> |
| macOS | Intel | <a data-astral-download="mac-x64-dmg" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-mac-x64.dmg">DMG</a> |
| Windows | x64 | <a data-astral-download="win-x64-exe" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-win-x64.exe">EXE</a> |
| Windows | ARM64 | <a data-astral-download="win-arm64-exe" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-win-arm64.exe">EXE</a> |
| Linux | x86_64 | <a data-astral-download="linux-x64-appimage" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-x86_64.AppImage">AppImage</a> · <a data-astral-download="linux-x64-deb" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-amd64.deb">DEB</a> |
| Linux | ARM64 | <a data-astral-download="linux-arm64-appimage" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-arm64.AppImage">AppImage</a> · <a data-astral-download="linux-arm64-deb" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-arm64.deb">DEB</a> |

- **macOS**：打开 DMG 拖进“应用程序”。官方包已使用 Developer ID 签名并通过 Apple 公证。
- **Windows**：运行 EXE 安装。安装包暂未签名，系统可能弹出 SmartScreen 提示。
- **Linux**：AppImage 赋予可执行权限后直接运行，支持应用内更新；Debian/Ubuntu 也可用 DEB，升级时重新安装新包即可。Linux 安装包暂未签名。

打开桌面版后会直接进入首次引导，不需要先注册网页账号，接着看[首次配置](/zh-cn/docs/start/first-steps/)。

<span id="一键安装到-linux-vps"></span>

## 部署到 Linux 服务器

在支持 `systemd` 的 Linux（x86_64 / ARM64）服务器终端运行：

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh | bash
```

按提示设置网页管理员用户名和密码后即可通过浏览器登录。完整部署、HTTPS 反代、国内镜像和日常维护见[部署与运行 Server](/zh-cn/docs/hosting/server/)。

## GitHub 下载失败时

桌面版直接勾选上方的 GH-Proxy 镜像开关再点下载链接即可（也可以手动在 GitHub 下载链接前加上 `https://gh-proxy.org/`）。服务器版请使用[带镜像参数的安装命令](/zh-cn/docs/hosting/server/#无法直连-github)。

<script is:inline type="module" src="/scripts/release-downloads.js"></script>
