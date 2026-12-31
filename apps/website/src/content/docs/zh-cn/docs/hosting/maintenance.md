---
title: "升级、备份与存储"
description: "升级桌面版、Server 与远程 Daemon，备份和恢复数据目录，以及清理本地存储。"
---

升级前先等重要任务完成或手动停止；账户、会话历史与电脑身份都保存在数据目录里，升级不会清空它们。

## 升级

有可直接安装的新版时，点击侧边栏底部“设置”右侧的圆形按钮即可更新。想稍后再更新，可以点 **×** 关闭这次提示，按钮会保留。下载期间可以继续使用 Astral，校验通过后会自动重启。

- **桌面版**：在 **设置 → 关于与诊断** 检查更新并重启（macOS DMG、Windows EXE、Linux AppImage 支持应用内更新；Linux DEB 从[下载页](/zh-cn/docs/start/get-astral/)装新包覆盖）。
- **Linux Server**：在 **设置 → 关于与诊断** 点**更新并重启**，或用原账号重跑[安装命令](/zh-cn/docs/hosting/server/#1-一键安装)（自定义 `--root` 时保留原路径）。
- **远程电脑与容器**：到 **设置 → 电脑 → 目标电脑 → Daemon 维护** 点**更新 Daemon**；离线或失败时复制同区域的手动更新命令执行（更新容器里的 Daemon 不会清空容器文件）。

## 数据目录位置

| 安装方式 | 默认数据目录 |
| --- | --- |
| 官方 Linux Server | `${XDG_DATA_HOME:-$HOME/.local/share}/astral-server/data/`（内含 `server/` 与 `computers/`） |
| macOS 桌面版 | `~/Library/Application Support/astral/schema-3-core-11/` |
| Windows 桌面版 | `%APPDATA%\astral\schema-3-core-11\` |
| Linux 桌面版 | `~/.config/astral/schema-3-core-11/` |

需要给恢复或维护命令传 `--data` 时，指向其中的 **`server/` 子目录**。

## 备份与恢复（官方 Linux Server）

**不要直接复制正在运行的数据库。** 先停服务再备份整份 `data/` 目录（其中包含解密凭据的 `master.key` 与电脑身份，注意妥善保管）：

```sh
# 1. 停止服务并确认 MainPID=0、ActiveState=inactive
systemctl --user stop astral-server.service
systemctl --user show astral-server.service --property=ActiveState,MainPID

# 2. 复制整个 data/ 目录与安装信息（自定义 --root 时替换第一行）
astral_install_root="${XDG_DATA_HOME:-$HOME/.local/share}/astral-server"
astral_backup_dir="$HOME/astral-backups/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$astral_backup_dir" && chmod 700 "$astral_backup_dir"
cp -a "$astral_install_root/data" "$astral_backup_dir/data"
cp -a "$astral_install_root/installation.json" "$astral_backup_dir/installation.json"
astral version > "$astral_backup_dir/program-version.txt"

# 3. 恢复启动服务
systemctl --user start astral-server.service
```

远程电脑上的工作文件和 Docker 数据卷不在 Server 目录里，需要按各自机器另行备份。桌面版备份同理：先彻底退出应用，再复制对应数据目录。

恢复时，先停服并把当前 `data/` 改名留底，再把备份里的 `data/` 完整拷回原位置（不要合并新旧目录），保持文件归属与权限不变，然后启动服务核对登录、历史与电脑在线状态。

## 清理存储与压缩数据库

在 **设置 → 数据与存储** 可以查看磁盘占用、清理“缓存与旧备份”（会保留恢复和待安装更新所需的备份），以及清理归档会话和聊天归档。

删除大量记录后，SQLite 空闲空间会由 Astral 后台逐步回收；如需立即离线压缩数据库，先备份并停服，再执行：

```sh
astral maintenance vacuum --data /实际的/server/数据目录
```
