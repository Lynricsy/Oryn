# 设置页索引

「设置」的 29 个分区与项目设置的 8 个分组：名称、地址、管什么、对应的指南。

在线版（带截图）：https://docs.oryn.best/reference/ui/settings/

设置页内导航、手机上的分组首页和命令面板使用同一份分区列表，顺序与下表一致。「搜索设置」按分区名称和分区内各项设置的叫法匹配，不区分大小写；下表「管什么」一列即取自这些叫法。

## 设置分区

地址都以 `/settings/` 开头，例如 `https://oryn.example.com/settings/secrets`。

### 个人

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 账户与设备 | `/settings/account` | 登录方式、恢复码、设备配对与吊销、更换服务器、退出登录 | [浏览器：登录、设备与外观](skill://oryn-docs/guide/clients/web.md) |
| 外观 | `/settings/appearance` | 明暗主题、主题色、壁纸、图标、文字大小、语言、布局与侧栏 | [浏览器：登录、设备与外观](skill://oryn-docs/guide/clients/web.md) |
| 输入与快捷键 | `/settings/input` | 发送键、常用语、消息预测、选区动作；「快捷键」标签列出全部按键 | [输入框](skill://oryn-docs/guide/threads/composer.md)、[选区动作与右键菜单](skill://oryn-docs/guide/threads/selection-actions.md)、[键盘快捷键](skill://oryn-docs/reference/ui/shortcuts.md) |
| 通知 | `/settings/notifications` | 此设备的推送，以及 Telegram、Webhook、ntfy、Bark 渠道 | [通知渠道](skill://oryn-docs/guide/automation/notifications.md) |
| 桌面应用 | `/settings/desktop` | 自动更新、托盘、全局快捷键、开机自启；只在桌面 App 里出现 | [桌面 App](skill://oryn-docs/guide/clients/desktop.md) |

### 模型与花费

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 供应商登录 | `/settings/provider-logins` | 登录模型订阅，看账号和剩余额度 | [模型与密钥](skill://oryn-docs/guide/agent/models-and-keys.md) |
| 模型与角色 | `/settings/agent-models` | 角色（role）与轮换顺序、头像、标签、默认身份、思考档位 | [模型角色与思考档位](skill://oryn-docs/guide/agent/roles.md) |
| 花费提醒 | `/settings/spending` | 日上限、月上限、预警线与时区 | [成本统计与预算](skill://oryn-docs/guide/automation/stats.md) |

### 助手与 Bot

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| Bot | `/settings/bots` | 每个 Bot 的模型、每日回顾等；「通用设置」标签是全部 Bot 共用的模型、提示词、联网与助手的电脑 | [认识全局助手](skill://oryn-docs/guide/assistant/overview.md)、[主线与每日回顾](skill://oryn-docs/guide/assistant/mainline.md) |
| 守门人 | `/settings/assistant-gate` | Bot 对外发消息、改东西之前先过的审查，与它的记录 | [认识全局助手](skill://oryn-docs/guide/assistant/overview.md) |
| 助手记忆 | `/settings/assistant-memory` | 全局助手记住的关于你的事 | [助手记忆](skill://oryn-docs/guide/assistant/owner-memory.md) |
| 自动化 | `/settings/automations` | 定时任务、后台作业和操作记录 | [定时任务](skill://oryn-docs/guide/automation/schedules.md) |

### 工作 Agent

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 技能与指令 | `/settings/agent-instructions` | 技能、提示词与上下文文件（`AGENTS.md`、`RULES.md`、`SYSTEM.md`）、命令、规则 | [技能、规则与指令](skill://oryn-docs/guide/agent/instructions.md) |
| 子 agent | `/settings/agent-subagents` | 子 Agent 的启停与模型覆盖 | [子 Agent](skill://oryn-docs/guide/agent/subagents.md) |
| MCP 服务器 | `/settings/mcp` | 接进来的外部工具：谁能用、怎么授权 | [扩展、工具与 MCP](skill://oryn-docs/guide/agent/extensions-mcp.md) |
| 工具与行为 | `/settings/agent-extensions` | 生成式 UI、崩溃后自动续跑、扩展、hook、自定义工具和实验功能 | [扩展、工具与 MCP](skill://oryn-docs/guide/agent/extensions-mcp.md) |
| 项目记忆 | `/settings/agent-memory` | Hindsight 记忆、嵌入与重排模型、导出 | [记忆](skill://oryn-docs/guide/agent/memory.md) |
| 配置文件 | `/settings/agent-config` | `config.yml`、`models.yml`、`mcp.json` 等原始配置文件 | [模型与密钥](skill://oryn-docs/guide/agent/models-and-keys.md) |

### 连接与凭据

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| Git 与 GitHub | `/settings/git` | Git 提交身份、GitHub OAuth、仓库、Webhook | [GitHub：仓库绑定、PR 与回流](skill://oryn-docs/guide/automation/github.md) |
| 网站登录 | `/settings/web-logins` | 保存登录态的浏览器 Profile、出口代理、1Password | [浏览器 Profile](skill://oryn-docs/guide/workbench/browser-profiles.md) |
| 密钥与环境变量 | `/settings/secrets` | 全局密钥与环境变量 | [密钥与环境变量](skill://oryn-docs/guide/projects/secrets.md) |
| SSH 主机 | `/settings/ssh` | SSH 主机、钥匙、审计 | [SSH 主机](skill://oryn-docs/guide/automation/ssh-hosts.md) |
| 访问令牌 | `/settings/access-tokens` | 外部集成用的访问令牌（`oat_…`）：新建、列表、吊销、审计；只能在浏览器里已登录的网页上管理 | [令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md)、[API 使用约定](skill://oryn-docs/reference/api-guide.md) |
| 支付 | `/settings/payments` | Bot 付款用的钱包 | — |

### 系统

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 运行节点 | `/settings/compute` | Provider、Runner、令牌、执行环境（orb）类型 | [在自己的机器上跑线程](skill://oryn-docs/guide/environments/runner.md)、[接入 Docker Provider](skill://oryn-docs/admin/install/docker-provider.md) |
| 回收与存储 | `/settings/server` | 空闲冻结与停机、回收与保留期、磁盘、快照、镜像、各项上限 | [配置控制面](skill://oryn-docs/admin/install/control-plane.md) |
| 分享与公开 | `/settings/sharing` | 公开过的线程与文件、Artifacts 的自动发布与页面能力授权 | [公开分享线程](skill://oryn-docs/guide/threads/sharing.md)、[发布 Artifact 与页面能力](skill://oryn-docs/guide/artifacts/publishing.md) |
| 隐私与数据 | `/settings/privacy` | 第三方 AI 接收方与同意时间、撤回同意、推送网关、隐私政策 | [隐私政策](skill://oryn-docs/privacy/index.md) |
| 关于 | `/settings/about` | 服务器和 App 的版本、协调宿主 | [协调宿主](skill://oryn-docs/admin/components/coordinator.md) |

## 旧地址

分区重排前的地址会重定向到新分区：

| 旧地址 | 现在的分区 |
|---|---|
| `/settings/devices`、`/settings/identity` | 账户与设备 |
| `/settings/agent-composer`、`/settings/selection-actions` | 输入与快捷键 |
| `/settings/agent-roles` | 模型与角色 |
| `/settings/agent-skills`、`/settings/agent-prompts`、`/settings/agent-commands` | 技能与指令 |
| `/settings/agent-ssh` | SSH 主机 |
| `/settings/providers`、`/settings/runners` | 运行节点 |
| `/settings/git-identity`、`/settings/github` | Git 与 GitHub |
| `/settings/shares`、`/settings/artifacts` | 分享与公开 |
| `/settings/assistant` | Bot 的「通用设置」 |
| `/settings/browser-profiles`、`/settings/passwords` | 网站登录 |
| `/settings/antigravity` | 供应商登录 |
| `/settings/spotlight` | 工具与行为 |
| `/settings/projects` | 项目总览 `/projects` |

## 项目设置

地址是 `/projects/<项目 id>/settings/<分组>`。宽屏左边是分组导航、右边是内容；窄屏先显示分组列表，点进去看内容。

| 名称 | 分组 | 管什么 | 指南 |
|---|---|---|---|
| 概览 | `overview` | 名称、图标、描述、仓库地址与基线分支、git 作者；「仓库镜像」卡（外部仓库）或「托管仓库」卡；「危险操作」里的归档 / 取消归档与删除项目 | [创建与管理项目](skill://oryn-docs/guide/projects/manage.md)、[托管仓库](skill://oryn-docs/guide/projects/hosted-repo.md) |
| 环境 | `environment` | 默认模型供应商、环境类型、浏览器 Profile、浅克隆、setup 与 resume 脚本；最近一次环境 setup 的结果；「快照与预热」；「外部触发线程可用的凭据」（不可信线程可用的密钥、Git 主机、MCP 与记忆，默认全不勾） | [环境配置](skill://oryn-docs/guide/projects/environment.md)、[协调沙箱与不可信输入](skill://oryn-docs/security/sandbox-untrusted.md) |
| Agent | `agent` | 项目级 Agent 配置、项目记忆开关与「agent 崩溃后自动续跑」的项目覆盖（继承全局 / 开 / 关） | [项目级 Agent 配置](skill://oryn-docs/guide/agent/project-config.md)、[记忆](skill://oryn-docs/guide/agent/memory.md) |
| GitHub | `github` | 仓库绑定、事件回流、触发规则与推送门禁；仓库不在 GitHub 上时只给出改仓库地址的入口 | [GitHub：仓库绑定、PR 与回流](skill://oryn-docs/guide/automation/github.md)、[GitHub 自动化](skill://oryn-docs/guide/automation/github-automation.md) |
| 关联项目 | `linked` | 线程可以一起挂载哪些别的项目、挂载名与默认挂载 | [创建与管理项目](skill://oryn-docs/guide/projects/manage.md) |
| 定时任务 | `schedules` | 本项目的定时任务 | [定时任务](skill://oryn-docs/guide/automation/schedules.md) |
| SSH 主机 | `ssh` | 限定到本项目的 SSH 主机 | [SSH 主机](skill://oryn-docs/guide/automation/ssh-hosts.md) |
| 密钥与环境变量 | `secrets` | 只注入本项目环境的环境变量与 Git 令牌 | [密钥与环境变量](skill://oryn-docs/guide/projects/secrets.md) |
