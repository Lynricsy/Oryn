# 设置页索引

「设置」的 23 个分区与项目设置的 7 个分组：名称、地址、管什么、对应的指南。

在线版（带截图）：https://docs.oryn.best/reference/ui/settings/

设置页内导航、手机上的分组首页和命令面板使用同一份分区列表，顺序与下表一致。「搜索设置」按分区名称和分区内各项设置的叫法匹配，不区分大小写；下表「管什么」一列即取自这些叫法。

## 设置分区

地址都以 `/settings/` 开头，例如 `https://oryn.example.com/settings/secrets`。

### 个人

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 账户与设备 | `/settings/account` | 头像、设备配对与吊销、退出登录、更换服务器、Passkey、恢复码 | [浏览器：登录、设备与外观](skill://oryn-docs/guide/clients/web.md) |
| 访问令牌 | `/settings/access-tokens` | 外部集成用的访问令牌（`oat_…`）：新建（作用域、项目、有效期）、列表、吊销、审计；只能在浏览器里已登录的网页上管理 | [令牌、设备与单向信任](skill://oryn-docs/security/tokens-trust.md)、[API 使用约定](skill://oryn-docs/reference/api-guide.md) |
| 外观 | `/settings/appearance` | 明暗主题、主题色、壁纸、图标、语言、布局与侧栏 | [浏览器：登录、设备与外观](skill://oryn-docs/guide/clients/web.md) |
| 输入与快捷键 | `/settings/input` | 发送键、快捷键一览、消息预测、新对话默认对象、选区动作 | [输入框](skill://oryn-docs/guide/threads/composer.md)、[选区动作与右键菜单](skill://oryn-docs/guide/threads/selection-actions.md)、[键盘快捷键](skill://oryn-docs/reference/ui/shortcuts.md) |
| 通知与预算 | `/settings/notifications` | 推送渠道（Telegram、Webhook、ntfy、Bark 等）、花费预算与告警 | [通知渠道](skill://oryn-docs/guide/automation/notifications.md)、[成本统计与预算](skill://oryn-docs/guide/automation/stats.md) |
| 桌面应用 | `/settings/desktop` | 自动更新、托盘、全局快捷键、开机自启；只在桌面 App 里出现 | [桌面 App](skill://oryn-docs/guide/clients/desktop.md) |

### 助手与 Agent

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 全局助手 | `/settings/assistant` | 助手的身份与头像、模型与思考档位、系统提示词、联网、MCP、后台研究、助手的电脑、助手记忆 | [认识全局助手](skill://oryn-docs/guide/assistant/overview.md)、[后台研究与跟进](skill://oryn-docs/guide/assistant/research.md) |
| 模型与角色 | `/settings/agent-models` | 角色（role）与轮换顺序、头像、标签、默认身份、思考档位 | [模型角色与思考档位](skill://oryn-docs/guide/agent/roles.md) |
| 子 agent | `/settings/agent-subagents` | 子 Agent 的启停与模型覆盖 | [子 Agent](skill://oryn-docs/guide/agent/subagents.md) |
| 技能与指令 | `/settings/agent-instructions` | 技能、提示词与上下文文件（`AGENTS.md`、`RULES.md`、`SYSTEM.md`）、命令、规则 | [技能、规则与指令](skill://oryn-docs/guide/agent/instructions.md) |
| 扩展与工具 | `/settings/agent-extensions` | 扩展、工具、hook；生成式 UI 与崩溃后自动续跑开关 | [扩展、工具与 MCP](skill://oryn-docs/guide/agent/extensions-mcp.md) |
| 记忆 | `/settings/agent-memory` | Hindsight 记忆、嵌入与重排模型、导出 | [记忆](skill://oryn-docs/guide/agent/memory.md) |
| 配置文件 | `/settings/agent-config` | `config.yml`、`models.yml`、`mcp.json` 等原始配置文件（高级） | [模型与密钥](skill://oryn-docs/guide/agent/models-and-keys.md) |

### 工作区

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 自动化 | `/settings/automations` | 定时任务 | [定时任务](skill://oryn-docs/guide/automation/schedules.md) |
| 算力 | `/settings/compute` | Provider、Runner、令牌、执行环境（orb）类型 | [在自己的机器上跑线程](skill://oryn-docs/guide/environments/runner.md)、[接入 Docker Provider](skill://oryn-docs/admin/install/docker-provider.md) |
| 控制面 | `/settings/server` | 空闲冻结与停机、回收与保留期、磁盘、快照、镜像、各项上限 | [配置控制面](skill://oryn-docs/admin/install/control-plane.md) |
| 密钥 | `/settings/secrets` | 全局密钥与环境变量 | [密钥与环境变量](skill://oryn-docs/guide/projects/secrets.md) |
| SSH 主机 | `/settings/ssh` | SSH 主机、钥匙、审计 | [SSH 主机](skill://oryn-docs/guide/automation/ssh-hosts.md) |
| Git 与 GitHub | `/settings/git` | Git 提交身份、GitHub OAuth、仓库、Webhook | [GitHub：仓库绑定、PR 与回流](skill://oryn-docs/guide/automation/github.md) |
| 浏览器 Profile | `/settings/browser-profiles` | 保存登录态的浏览器 Profile | [浏览器 Profile](skill://oryn-docs/guide/workbench/browser-profiles.md) |

### 其它

| 名称 | 地址 | 管什么 | 指南 |
|---|---|---|---|
| 分享与 Artifacts | `/settings/sharing` | 公开分享链接、Artifacts 的自动发布与页面能力授权 | [公开分享线程](skill://oryn-docs/guide/threads/sharing.md)、[发布 Artifact 与页面能力](skill://oryn-docs/guide/artifacts/publishing.md) |
| 隐私与数据 | `/settings/privacy` | 第三方 AI 接收方与同意时间、撤回同意、推送网关、隐私政策 | [隐私政策](skill://oryn-docs/privacy/index.md) |
| 关于 | `/settings/about` | 版本、协调宿主 | [协调宿主](skill://oryn-docs/admin/components/coordinator.md) |

## 旧地址

分区重排前的地址会重定向到新分区：

| 旧地址 | 现在的分区 |
|---|---|
| `/settings/devices`、`/settings/identity` | 账户与设备 |
| `/settings/agent-composer`、`/settings/selection-actions` | 输入与快捷键 |
| `/settings/agent-roles` | 模型与角色 |
| `/settings/agent-skills`、`/settings/agent-prompts`、`/settings/agent-commands` | 技能与指令 |
| `/settings/agent-ssh` | SSH 主机 |
| `/settings/providers`、`/settings/runners` | 算力 |
| `/settings/git-identity`、`/settings/github` | Git 与 GitHub |
| `/settings/shares`、`/settings/artifacts` | 分享与 Artifacts |
| `/settings/projects` | 项目总览 `/projects` |

## 项目设置

地址是 `/projects/<项目 id>/settings/<分组>`。宽屏左边是分组导航、右边是内容；窄屏先显示分组列表，点进去看内容。

| 名称 | 分组 | 管什么 | 指南 |
|---|---|---|---|
| 概览 | `overview` | 名称、图标、描述、仓库地址与基线分支、git 作者；「仓库镜像」卡（外部仓库）或「托管仓库」卡；「危险操作」里的归档 / 取消归档与删除项目 | [创建与管理项目](skill://oryn-docs/guide/projects/manage.md)、[托管仓库](skill://oryn-docs/guide/projects/hosted-repo.md) |
| 环境 | `environment` | 默认模型供应商、环境类型、浏览器 Profile、浅克隆、setup 与 resume 脚本；最近一次环境 setup 的结果；「快照与预热」；「外部触发线程可用的凭据」（不可信线程可用的密钥、Git 主机、MCP 与记忆，默认全不勾） | [环境配置](skill://oryn-docs/guide/projects/environment.md)、[协调沙箱与不可信输入](skill://oryn-docs/security/sandbox-untrusted.md) |
| Agent | `agent` | 项目级 Agent 配置、项目记忆开关与「agent 崩溃后自动续跑」的项目覆盖（继承全局 / 开 / 关） | [项目级 Agent 配置](skill://oryn-docs/guide/agent/project-config.md)、[记忆](skill://oryn-docs/guide/agent/memory.md) |
| GitHub | `github` | 仓库绑定、事件回流、触发规则与推送门禁；仓库不在 GitHub 上时只给出改仓库地址的入口 | [GitHub：仓库绑定、PR 与回流](skill://oryn-docs/guide/automation/github.md)、[GitHub 自动化](skill://oryn-docs/guide/automation/github-automation.md) |
| 定时任务 | `schedules` | 本项目的定时任务 | [定时任务](skill://oryn-docs/guide/automation/schedules.md) |
| SSH 主机 | `ssh` | 限定到本项目的 SSH 主机 | [SSH 主机](skill://oryn-docs/guide/automation/ssh-hosts.md) |
| 密钥与环境变量 | `secrets` | 只注入本项目环境的环境变量与 Git 令牌 | [密钥与环境变量](skill://oryn-docs/guide/projects/secrets.md) |
