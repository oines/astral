---
title: "常见问题排查"
description: "按常见症状快速定位登录、模型、电脑、容器和聊天平台问题。"
---

## 网页打不开或无法登录

### 浏览器连接失败

在 Linux 服务器终端检查服务状态：

```sh
systemctl --user status astral-server.service
```

- 未运行：执行 `systemctl --user start astral-server.service`，失败时用 `journalctl --user -u astral-server.service` 看报错。
- 已运行：在服务器本机执行 `curl http://127.0.0.1:4545/health`。本机能通但浏览器打不开，检查服务器防火墙、云安全组、反向代理以及是否误填了 `127.0.0.1`。
- 桌面版默认不开放远程网页管理，需在 **设置 → 安全与访问** 中手动开启。

### 登录报错

| 现象 | 处理方法 |
| --- | --- |
| 提示尚未设置网页登录 | 在服务器执行 `astral auth setup --username admin` 初始化账号。 |
| 忘记密码或验证器不可用 | 用恢复码登录，或按[账户恢复](/zh-cn/docs/hosting/security/#无法登录时恢复)执行 `astral auth reset`。 |
| Passkey 不可用 | 确认通过绑定时的真实 HTTPS 域名访问。 |
| `403 unrecognized management host` | 在服务器执行 `astral config hostnames disable` 关闭误配的[主机名限制](/zh-cn/docs/hosting/security/#主机名限制)。 |

## 模型没回复或工具调用报错

- **完全没有文字回复**：看会话报错，检查 API Key、账号额度、模型是否启用，以及 **Astral 所在主机**能否连通自定义模型地址。
- **能聊文字，读不了文件或跑不了命令**：检查当前选中的电脑是否在线、Bot 是否有权使用它，以及所选模型是否支持工具调用（Tool Use）。
- **执行到一半报错**：展开该条工具记录，看具体命令、目标电脑和终端错误。

## 电脑一直离线

先确认目标电脑未休眠、能访问 Astral Server 地址，再在**那台电脑**上查看状态与日志：

```sh
astral computer status
astral computer service status
astral computer service logs
```

- 接入命令过期时，回到 **设置 → 电脑 → 添加电脑** 重新生成。
- 更换过 Server 地址后，已有远程电脑仍会连旧地址，需要重新接入或检查旧地址连通性。
- 容器电脑先在 Docker 宿主机检查容器是否处于运行状态。

## 聊天账号已连上，但 Bot 不回复

1. 先在 Astral 网页里给同一个 Bot 发一句任务，排除模型和电脑问题。
2. 检查该聊天是否已添加到账号的 **已接入聊天**（群聊测试请真正 `@` Bot 或回复它的消息）。
3. 打开 Astral 里对应的聊天会话：
   - **没收到消息**：多半是平台接收权限、事件订阅或隐私模式没配好。
   - **已处理但原聊天没收到**：展开执行记录看发送报错，或确认任务里有明确要求把结果发回聊天。

各平台专项排查见 [Telegram](/zh-cn/docs/chat/telegram/)、[QQ](/zh-cn/docs/chat/qq/)、[微信](/zh-cn/docs/chat/weixin/)、[飞书](/zh-cn/docs/chat/feishu/)。

## 用户服务管理器连接失败

在 Linux 终端运行 `systemctl --user` 报 `Failed to connect to bus` 时，通常是因为 `sudo -i` 或非登录 Shell 缺少用户总线环境变量。确认当前是安装 Astral 的同一账号后执行：

```sh
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$XDG_RUNTIME_DIR/bus"
systemctl --user status astral-server.service
```

如果对应目录下没有 `bus`，检查系统的 systemd 用户会话与 D-Bus 组件。

## 仍未解决

到 **设置 → 关于与诊断** 查看版本号，附上操作系统、桌面版或 Server 方式、复现步骤与完整报错（先抹掉密码、API Key、Token 和隐私记录），提交到 [GitHub Issues](https://github.com/oines/astral/issues)。
