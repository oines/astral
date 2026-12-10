---
title: "技能与项目说明"
description: "用 SKILL.md 沉淀可复用的工作方法，用 AGENTS.md 写清目录约定，并在多台电脑间同步共享技能。"
---

重复使用的工作流程可以存成**技能（`SKILL.md`）**，只属于某个文件夹的项目约定写进 **`AGENTS.md`**。

| 文件 | 放什么 | 生效范围 |
| --- | --- | --- |
| `SKILL.md` | 可复用的方法、步骤、模板或配套脚本 | 当前项目、本机用户，或同一 Bot 下的多台电脑 |
| `AGENTS.md` | 当前目录的背景、目录结构与注意事项 | **仅当前工作目录**（不向上查找父目录） |

## 内置技能

运行新版 Daemon 的电脑会自动同步 Astral 内置技能，让 Bot 可以直接帮你整理技能、检索历史会话、创建计划任务和事件端点。其中涉及调用 Astral API 的能力，需要该电脑打开[**启用 Astral API**](/zh-cn/docs/computers/connect/#控制电脑能否调用-astral-api)（辅助脚本依赖 Python 3.8+）。

更新 Astral 会覆盖内置技能目录里的本地改动，想自定义请另存为用户技能或项目技能。

## 创建技能

确认当前电脑和目录后，自己建文件或直接让 Bot 创建都可以：

- **仅当前项目生效**：`<工作目录>/.agents/skills/<技能名>/SKILL.md`
- **本机该用户共用**：`~/.agents/skills/<技能名>/SKILL.md`

示例（`.agents/skills/release-check/SKILL.md`）：

```md
---
name: release-check
description: 发版前检查 CHANGELOG、版本号与测试状态。
---

1. 检查 git 工作区是否干净。
2. 核对 CHANGELOG 是否包含本次改动。
3. 运行项目测试并汇报失败项，不要自行推送代码。
```

文件开头的 `name` 和 `description` 必填，Bot 会根据描述决定何时读取全文；配套脚本或模板放在同一个技能目录里。使用第三方技能前先检查 `SKILL.md` 和附带脚本，见[权限与隐私](/zh-cn/docs/start/safe-use/#外来文件与第三方技能)。

## 添加 `AGENTS.md`

在项目根目录放一个 `AGENTS.md`，写清楚目录约定、常用命令和禁忌。注意 Astral 只读取**当前工作目录**下的 `AGENTS.md`——如果会话切进了子目录，不会自动加载上级目录的 `AGENTS.md`。

## 跨电脑同步：共享技能

想让同一个 Bot 在所有常驻电脑上共用某项技能，可以使用**共享技能**（每个 Bot 独立维护自己的发布清单）：

1. 让 Bot 在当前电脑创建或修改共享技能，并在本机试跑确认没问题。
2. 确认当前电脑已打开[**启用 Astral API**](/zh-cn/docs/computers/connect/#控制电脑能否调用-astral-api)，再请 Bot **发布**。
3. 该 Bot 获准使用的其他常驻电脑会自动同步发布版本（离线电脑重连后自动补同步；同步会覆盖目标技能目录）。
4. 要移除共享技能，在开启 Astral API 的电脑上让同一个 Bot 按名称删除即可。

如果 Bot 找不到刚建的技能，依次核对四项：当前选中的电脑和目录是否正确、文件名是否为 `SKILL.md`、开头是否包含完整的 `---` 和非空的 `name` / `description`、远程电脑的 Daemon 是否需要更新。
