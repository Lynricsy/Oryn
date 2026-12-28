/**
 * 设置行索引：设置搜索按这张表命中页内的某一行（或某一组），跳到 `settingsRowPath`。行换了页，旧链接里的锚点也按它找到新位置。
 * `id` 同时是那一行的 DOM id（workbench 的 `GroupRow` / `Group` 的 `id`，类型取自这里，写错编译不过）；
 * 名称取界面文案 `labelKey`，`keywords` 是不翻译的中英文叫法，空格分隔。只收固定存在的行，逐条数据不进表。
 */
import {
	SETTINGS_ENTRIES,
	type SettingsEntry,
	type SettingsEntryId,
	settingsPath,
} from "../pages/settings/registry";

interface RowSpec {
	id: string;
	page: SettingsEntryId;
	/** 行在分区的某个标签或子页里：接在 `/settings/<page>` 后面的地址 */
	at?: string;
	labelKey: string;
	keywords: string;
}

export const SETTINGS_ROWS = [
	{
		id: "user-avatar",
		page: "account",
		labelKey: "appearance.userAvatar",
		keywords: "头像 我 avatar photo",
	},
	{
		id: "connection",
		page: "account",
		labelKey: "account.connection",
		keywords: "服务器 地址 退出登录 server sign out logout",
	},
	{
		id: "devices",
		page: "account",
		labelKey: "devices.title",
		keywords: "设备 吊销 移除 devices revoke",
	},
	{
		id: "pair-device",
		page: "account",
		labelKey: "devices.pairTitle",
		keywords: "配对 扫码 二维码 批准 浏览器扩展 pair qr code extension relay",
	},
	{
		id: "passkeys",
		page: "account",
		labelKey: "account.passkeys.title",
		keywords: "通行密钥 指纹 passkey webauthn",
	},
	{
		id: "password-login",
		page: "account",
		labelKey: "account.password.title",
		keywords: "密码 验证器 两步 password totp authenticator",
	},
	{
		id: "recovery-codes",
		page: "account",
		labelKey: "account.recovery.title",
		keywords: "恢复码 一次性 recovery codes",
	},
	{
		id: "access-token-audit",
		page: "access-tokens",
		labelKey: "accessTokens.audit.title",
		keywords: "审计 记录 调用 audit log",
	},
	{
		id: "theme-mode",
		page: "appearance",
		labelKey: "appearance.mode",
		keywords: "明暗 深色 浅色 夜间 黑暗 dark light mode",
	},
	{
		id: "accent-color",
		page: "appearance",
		labelKey: "appearance.accent",
		keywords: "主题色 强调色 颜色 配色 accent color",
	},
	{
		id: "wallpaper",
		page: "appearance",
		labelKey: "appearance.wallpaper",
		keywords: "壁纸 背景 图片 wallpaper background",
	},
	{
		id: "text-scale",
		page: "appearance",
		labelKey: "appearance.textScale",
		keywords: "文字大小 字号 字体 放大 缩小 终端 代码 font text size zoom",
	},
	{
		id: "conv-width",
		page: "appearance",
		labelKey: "appearance.convWidth",
		keywords: "对话宽度 宽屏 全宽 正文 输入框 conversation width wide full",
	},
	{
		id: "motion",
		page: "appearance",
		labelKey: "appearance.motion",
		keywords:
			"动效 动画 减少动态效果 晕动 无障碍 reduce motion animation accessibility",
	},
	{
		id: "transparency",
		page: "appearance",
		labelKey: "appearance.transparency",
		keywords:
			"透明 毛玻璃 模糊 实色 无障碍 reduce transparency blur glass accessibility",
	},
	{
		id: "language",
		page: "appearance",
		labelKey: "language.title",
		keywords: "语言 中文 英文 language chinese english",
	},
	{
		id: "reset-layout",
		page: "appearance",
		labelKey: "appearance.resetLayout",
		keywords: "重置 布局 侧栏 面板 reset layout sidebar",
	},
	{
		id: "send-key",
		page: "input",
		labelKey: "inputSettings.sendKey.title",
		keywords: "发送 回车 换行 enter send key",
	},
	{
		id: "predictions",
		page: "input",
		labelKey: "inputSettings.predictions.title",
		keywords: "预测 补全 建议 候选 prediction suggestion autocomplete",
	},
	{
		id: "new-thread-target",
		page: "input",
		labelKey: "identity.newThreadTitle",
		keywords: "新对话默认对象 bot 助手 new thread default target",
	},
	{
		id: "shortcuts",
		page: "input",
		at: "?tab=shortcuts",
		labelKey: "inputSettings.shortcuts.title",
		keywords: "快捷键 键盘 按键 shortcuts keyboard hotkey",
	},
	{
		id: "phrases",
		page: "input",
		labelKey: "composerSettings.title",
		keywords: "常用语 习惯 学习 清空 phrases habits learning",
	},
	{
		id: "selection-actions",
		page: "input",
		labelKey: "selectionActions.title",
		keywords: "选区 右键 划词 动作 selection actions context menu",
	},
	{
		id: "push",
		page: "notifications",
		labelKey: "notifySettings.device.push",
		keywords: "推送 后台 订阅 push background",
	},
	{
		id: "notify-channels",
		page: "notifications",
		labelKey: "notifySettings.channels",
		keywords: "渠道 telegram webhook ntfy bark 邮件 channel",
	},
	{
		id: "notify-recent",
		page: "notifications",
		labelKey: "notifySettings.recent",
		keywords: "最近 历史 失败 recent history",
	},
	{
		id: "notify-summary",
		page: "notifications",
		labelKey: "notifySettings.summary.title",
		keywords: "摘要 总结 模型 超时 summary model timeout",
	},
	{
		id: "budget",
		page: "spending",
		labelKey: "notifySettings.budget.title",
		keywords: "预算 花费 费用 上限 告警 时区 budget cost limit alert",
	},
	{
		id: "local-agent",
		page: "desktop",
		labelKey: "desktop.localAgent",
		keywords: "本机 电脑 运行线程 local agent runner",
	},
	{
		id: "auto-update",
		page: "desktop",
		labelKey: "desktop.autoUpdate",
		keywords: "更新 升级 重启 update upgrade",
	},
	{
		id: "autostart",
		page: "desktop",
		labelKey: "desktop.autostart",
		keywords: "开机 启动 autostart login launch",
	},
	{
		id: "start-hidden",
		page: "desktop",
		labelKey: "desktop.startHidden",
		keywords: "隐藏 启动 hidden start",
	},
	{
		id: "close-to-tray",
		page: "desktop",
		labelKey: "desktop.closeToTray",
		keywords: "托盘 关闭 最小化 tray close minimize",
	},
	{
		id: "quick-reset",
		page: "desktop",
		labelKey: "desktop.quickReset",
		keywords: "快速提问 小窗 空闲 新对话 quick window idle",
	},
	{
		id: "token-store",
		page: "desktop",
		labelKey: "desktop.tokenStore",
		keywords: "令牌 钥匙串 安全 token keychain",
	},
	{
		id: "assistant-model",
		page: "bots",
		at: "/defaults",
		labelKey: "assistantSettings.modelTitle",
		keywords: "模型 思考档位 model thinking",
	},
	{
		id: "assistant-prompt",
		page: "bots",
		at: "/defaults",
		labelKey: "assistantSettings.promptTitle",
		keywords: "系统提示词 自定义 system prompt",
	},
	{
		id: "turn-titles",
		page: "bots",
		at: "/defaults",
		labelKey: "assistantSettings.turnTitles",
		keywords: "时间线 标题 主线 timeline titles",
	},
	{
		id: "web-access",
		page: "bots",
		at: "/defaults",
		labelKey: "assistantSettings.webAccess",
		keywords: "联网 搜索 网页 web access internet",
	},
	{
		id: "assistant-computer",
		page: "bots",
		at: "/defaults",
		labelKey: "assistantSettings.computerTitle",
		keywords: "电脑 orb provider 类型 computer",
	},
	{
		id: "research",
		page: "bots",
		at: "/bot_primary",
		labelKey: "settings.research.title",
		keywords: "后台研究 研究员 花费 偏好 research",
	},
	{
		id: "gate-mode",
		page: "assistant-gate",
		labelKey: "gateSettings.mode.title",
		keywords: "模式 审查 放行 确认 mode review allow",
	},
	{
		id: "gate-stats",
		page: "assistant-gate",
		at: "?tab=log",
		labelKey: "gateSettings.stats.title",
		keywords: "统计 最近 7 天 拦下 stats week",
	},
	{
		id: "gate-reviews",
		page: "assistant-gate",
		at: "?tab=log",
		labelKey: "gateSettings.reviews.title",
		keywords: "审查记录 历史 日志 review log history",
	},
	{
		id: "gate-limits",
		page: "assistant-gate",
		labelKey: "gateSettings.limits.title",
		keywords: "限额 次数 limits quota",
	},
	{
		id: "gate-about",
		page: "assistant-gate",
		labelKey: "gateSettings.about.title",
		keywords: "身份 环境 描述 identity environment",
	},
	{
		id: "gate-model",
		page: "assistant-gate",
		labelKey: "gateSettings.model.title",
		keywords: "模型 model",
	},
	{
		id: "payment-alipay",
		page: "payments",
		labelKey: "payments.alipay.title",
		keywords: "支付宝 钱包 alipay wallet",
	},
	{
		id: "payment-link",
		page: "payments",
		labelKey: "payments.link.title",
		keywords: "stripe 钱包 wallet",
	},
	{
		id: "op-cli",
		page: "web-logins",
		labelKey: "onePassword.cli.title",
		keywords: "op 命令行 安装 cli install",
	},
	{
		id: "op-account",
		page: "web-logins",
		labelKey: "onePassword.account.title",
		keywords: "账号 登录 主密码 account sign in",
	},
	{
		id: "agent-identity",
		page: "agent-models",
		labelKey: "identity.agentTitle",
		keywords: "默认 agent 身份 头像 名字 default agent identity avatar name",
	},
	{
		id: "default-thinking",
		page: "agent-models",
		labelKey: "agentPages.roles.thinking",
		keywords: "思考 推理 档位 thinking reasoning effort",
	},
	{
		id: "role-cycle",
		page: "agent-models",
		labelKey: "agentPages.roles.cycleTitle",
		keywords: "轮换 循环 顺序 ctrl+p cycle order",
	},
	{
		id: "other-roles",
		page: "agent-models",
		labelKey: "agentPages.roles.othersTitle",
		keywords: "其他角色 模型 other roles model",
	},
	{
		id: "provider-models",
		page: "provider-logins",
		labelKey: "providerLogins.models",
		keywords: "模型 功能 models features",
	},
	{
		id: "provider-accounts",
		page: "provider-logins",
		labelKey: "providerLogins.accounts",
		keywords: "账号 配额 额度 登录 accounts quota sign in",
	},
	{
		id: "spotlight-enabled",
		page: "agent-extensions",
		labelKey: "spotlightSettings.enabled",
		keywords:
			"精简工具输出 实验功能 启用 开关 trim tool output experimental enable experiment",
	},
	{
		id: "spotlight-options",
		page: "agent-extensions",
		labelKey: "spotlightSettings.options",
		keywords: "参数 阈值 options holdout timeout",
	},
	{
		id: "subagents-bundled",
		page: "agent-subagents",
		labelKey: "agentPages.subagents.bundledTitle",
		keywords: "内置 模型 覆盖 bundled override",
	},
	{
		id: "subagents-custom",
		page: "agent-subagents",
		labelKey: "agentPages.subagents.customTitle",
		keywords: "自定义 新建 custom create",
	},
	{
		id: "prompt-files",
		page: "agent-instructions",
		labelKey: "agentPages.context.title",
		keywords: "agents.md rules.md system.md 上下文 context",
	},
	{
		id: "skills",
		page: "agent-instructions",
		labelKey: "agentPages.skills.title",
		keywords: "技能 skill",
	},
	{
		id: "commands",
		page: "agent-instructions",
		labelKey: "agentPages.commands.title",
		keywords: "命令 斜杠 slash command",
	},
	{
		id: "rules",
		page: "agent-instructions",
		labelKey: "agentPages.rules.title",
		keywords: "规则 rule",
	},
	{
		id: "prompt-templates",
		page: "agent-instructions",
		labelKey: "agentPages.prompts.title",
		keywords: "提示词 模板 prompt template",
	},
	{
		id: "instructions",
		page: "agent-instructions",
		labelKey: "agentPages.instructions.title",
		keywords: "指令 instruction",
	},
	{
		id: "generative-ui",
		page: "agent-extensions",
		labelKey: "agentPages.code.views.title",
		keywords: "视图 生成式 render view ui",
	},
	{
		id: "auto-resume",
		page: "agent-extensions",
		labelKey: "agentPages.code.autoResume.title",
		keywords: "崩溃 续跑 恢复 crash resume",
	},
	{
		id: "memory-connection",
		page: "agent-memory",
		labelKey: "memoryPage.connection.title",
		keywords: "hindsight 地址 启用 开关 connection url enable",
	},
	{
		id: "memory-models",
		page: "agent-memory",
		labelKey: "memoryPage.models.title",
		keywords: "模型 抽取 models",
	},
	{
		id: "memory-endpoints",
		page: "agent-memory",
		labelKey: "memoryPage.endpoints.title",
		keywords: "嵌入 重排 embedding rerank",
	},
	{
		id: "memory-global",
		page: "agent-memory",
		labelKey: "memoryPage.global.title",
		keywords: "全局 global",
	},
	{
		id: "memory-export",
		page: "agent-memory",
		labelKey: "memoryPage.export.title",
		keywords: "导出 归档 备份 export backup archive",
	},
	{
		id: "system-jobs",
		page: "automations",
		at: "?view=system",
		labelKey: "automation.jobs.title",
		keywords: "后台 作业 jobs background",
	},
	{
		id: "action-log",
		page: "automations",
		at: "?view=system",
		labelKey: "automation.log",
		keywords: "操作 记录 日志 log history",
	},
	{
		id: "providers",
		page: "compute",
		labelKey: "providers.title",
		keywords: "provider docker e2b 节点 orb",
	},
	{
		id: "runners",
		page: "compute",
		labelKey: "runner.title",
		keywords: "runner 自托管 节点 self hosted",
	},
	{
		id: "idle-reclaim",
		page: "server",
		labelKey: "serverSettings.groups.idle",
		keywords: "空闲 离开时长 冻结 停机 回收 idle away after freeze stop",
	},
	{
		id: "data-retention",
		page: "server",
		labelKey: "serverSettings.groups.retention",
		keywords: "保留期 清理 retention cleanup",
	},
	{
		id: "disk-limits",
		page: "server",
		labelKey: "serverSettings.groups.disk",
		keywords: "磁盘 快照 镜像 上限 disk snapshot image",
	},
	{
		id: "workspace-reclaim",
		page: "server",
		labelKey: "serverSettings.groups.workspace",
		keywords: "工作区 回收 workspace",
	},
	{
		id: "secrets",
		page: "secrets",
		labelKey: "secrets.title",
		keywords: "密钥 环境变量 secret env",
	},
	{
		id: "chat-secrets",
		page: "secrets",
		labelKey: "chatSecrets.title",
		keywords: "对话密钥 @s chat secret",
	},
	{
		id: "ssh-keys",
		page: "ssh",
		labelKey: "sshPage.keys.title",
		keywords: "钥匙 私钥 公钥 key",
	},
	{
		id: "ssh-audit",
		page: "ssh",
		labelKey: "sshPage.audit.title",
		keywords: "审计 记录 audit log",
	},
	{
		id: "git-identity",
		page: "git",
		labelKey: "gitIdentity.title",
		keywords: "提交者 名字 邮箱 git author name email commit",
	},
	{
		id: "github-automation",
		page: "git",
		labelKey: "github.automation.title",
		keywords: "自动化 账号 automation account",
	},
	{
		id: "github-accounts",
		page: "git",
		labelKey: "github.identity.title",
		keywords: "github 账号 授权 account authorize",
	},
	{
		id: "github-user",
		page: "git",
		labelKey: "github.identity.user",
		keywords: "github 我的账号 连接 授权 connect account",
	},
	{
		id: "github-agent",
		page: "git",
		labelKey: "github.identity.agent",
		keywords: "github agent 账号 连接 授权 connect account",
	},
	{
		id: "github-oauth",
		page: "git",
		labelKey: "github.oauth.title",
		keywords: "client id secret 回调 oauth app callback",
	},
	{
		id: "github-webhooks",
		page: "git",
		labelKey: "github.hooks.title",
		keywords: "仓库 webhook repository",
	},
	{
		id: "browser-proxies",
		page: "web-logins",
		labelKey: "browserProfiles.proxy.title",
		keywords: "代理 出口 socks proxy egress",
	},
	{
		id: "artifact-publishing",
		page: "sharing",
		labelKey: "artifacts.share.settings.title",
		keywords: "发布 自动发布 publish artifacts",
	},
	{
		id: "artifact-grants",
		page: "sharing",
		labelKey: "artifacts.settings.granted",
		keywords: "授权 权限 grant permission artifacts",
	},
	{
		id: "ai-consent",
		page: "privacy",
		labelKey: "privacy.aiTitle",
		keywords: "同意 数据 第三方 撤回 consent data sharing",
	},
	{
		id: "health-data",
		page: "privacy",
		labelKey: "healthData.title",
		keywords: "健康 睡眠 步数 心率 苹果 health healthkit sleep steps iphone",
	},
	{
		id: "push-privacy",
		page: "privacy",
		labelKey: "privacy.pushTitle",
		keywords: "推送 网关 push gateway",
	},
	{
		id: "privacy-policy",
		page: "privacy",
		labelKey: "privacy.policyTitle",
		keywords: "隐私政策 policy",
	},
	{
		id: "server-info",
		page: "about",
		labelKey: "about.server",
		keywords: "版本 服务器 version server",
	},
	{
		id: "coordinator",
		page: "about",
		labelKey: "coordinator.title",
		keywords: "协调宿主 omp 隔离 coordinator isolation",
	},
	{
		id: "shared-threads",
		page: "sharing",
		labelKey: "share.settings.threads",
		keywords: "公开 链接 线程 public link threads",
	},
	{
		id: "shared-files",
		page: "sharing",
		labelKey: "share.settings.files",
		keywords: "公开 文件 链接 public files",
	},
	{
		id: "github-audit",
		page: "git",
		labelKey: "github.audit.title",
		keywords: "操作记录 审计 github audit log",
	},
	{
		id: "mcp-servers",
		page: "mcp",
		labelKey: "mcpServers.globalTitle",
		keywords: "服务器 全局 mcp servers",
	},
	{
		id: "mcp-oauth",
		page: "mcp",
		labelKey: "mcpOAuth.title",
		keywords: "授权 登录 oauth authorize",
	},
	{
		id: "browser-profiles",
		page: "web-logins",
		labelKey: "browserProfiles.title",
		keywords: "登录网站 登录态 浏览器 cookie browser profile",
	},
	{
		id: "project-secrets",
		page: "secrets",
		labelKey: "secrets.projects",
		keywords: "项目密钥 环境变量 project secrets",
	},
	{
		id: "desktop-update",
		page: "desktop",
		labelKey: "desktop.groups.update",
		keywords: "更新 版本 升级 update version",
	},
	{
		id: "desktop-window",
		page: "desktop",
		labelKey: "desktop.groups.window",
		keywords: "窗口 托盘 window tray",
	},
	{
		id: "gate-tools",
		page: "assistant-gate",
		labelKey: "gateSettings.tools.title",
		keywords: "工具 覆盖 免审 tools override",
	},
	{
		id: "gate-oryn",
		page: "assistant-gate",
		labelKey: "gateSettings.oryn.title",
		keywords: "oryn 操作 actions",
	},
	{
		id: "gate-allow",
		page: "assistant-gate",
		labelKey: "gateSettings.allow.title",
		keywords: "允许 放行 说明 allow instructions",
	},
	{
		id: "gate-block",
		page: "assistant-gate",
		labelKey: "gateSettings.block.title",
		keywords: "禁止 拦截 说明 block instructions",
	},
	{
		id: "memory-status",
		page: "agent-memory",
		labelKey: "memoryPage.status.title",
		keywords: "状态 hindsight status health",
	},
	{
		id: "memory-projects",
		page: "agent-memory",
		labelKey: "memoryPage.projects.title",
		keywords: "项目 开关 projects",
	},
	{
		id: "memory-browse",
		page: "agent-memory",
		labelKey: "memoryPage.browse.title",
		keywords: "浏览 删除 忘掉 browse delete forget",
	},
	{
		id: "memory-candidates",
		page: "agent-memory",
		labelKey: "memoryPage.candidates.title",
		keywords: "待批准 审批 candidates approve",
	},
	{
		id: "memory-mental",
		page: "agent-memory",
		labelKey: "memoryPage.mental.title",
		keywords: "心智模型 mental models",
	},
	{
		id: "memory-usage",
		page: "agent-memory",
		labelKey: "memoryPage.usage.title",
		keywords: "用量 花费 usage cost",
	},
	{
		id: "owner-status",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.status.title",
		keywords: "状态 整理 status",
	},
	{
		id: "owner-topics",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.topics.title",
		keywords: "主题 简介 topics",
	},
	{
		id: "owner-changes",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.changes.title",
		keywords: "整理记录 撤销 changes undo",
	},
	{
		id: "owner-facts",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.facts.title",
		keywords: "事实 facts",
	},
	{
		id: "owner-sources",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.sources.title",
		keywords: "来源 忘掉 删除 sources forget",
	},
	{
		id: "owner-exclusions",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.exclusions.title",
		keywords: "排除 恢复 exclusions restore",
	},
	{
		id: "owner-explicit",
		page: "assistant-memory",
		labelKey: "memoryPage.owner.explicit.title",
		keywords: "记住 明确 explicit remember",
	},
	{
		id: "ssh-hosts",
		page: "ssh",
		labelKey: "sshPage.hosts.title",
		keywords: "主机 服务器 机器 hosts servers",
	},
	{
		id: "code-extensions",
		page: "agent-extensions",
		labelKey: "agentPages.code.extensions.title",
		keywords: "扩展 插件 extensions plugins",
	},
	{
		id: "code-hooks",
		page: "agent-extensions",
		labelKey: "agentPages.code.hooks.title",
		keywords: "钩子 hooks",
	},
	{
		id: "code-tools",
		page: "agent-extensions",
		labelKey: "agentPages.code.tools.title",
		keywords: "自定义工具 custom tools",
	},
] as const satisfies readonly RowSpec[];

export type SettingsRow = (typeof SETTINGS_ROWS)[number];
export type SettingsRowId = SettingsRow["id"];

export function isSettingsRow(id: string): id is SettingsRowId {
	return SETTINGS_ROWS.some((r) => r.id === id);
}

/** 按空白拆开的搜索词：全部命中才算，不分先后。 */
export function searchTerms(query: string): string[] {
	return query.toLocaleLowerCase().split(/\s+/).filter(Boolean);
}

/** 行所在的地址，带锚点。 */
export function settingsRowPath(row: SettingsRow): string {
	const at = "at" in row ? row.at : "";
	const entry = SETTINGS_ENTRIES.find((e) => e.id === row.page);
	return `${settingsPath(entry as SettingsEntry)}${at}#${row.id}`;
}

/**
 * 地址里的锚点是某一行、但那一行不在这个地址上（换过分区，或在另一个标签里）时，返回它现在的地址；
 * 其余查询参数照带（OAuth 回调的 `?connected=` 等）。
 */
export function movedRowPath({
	pathname,
	search,
	hash,
}: {
	pathname: string;
	search: string;
	hash: string;
}): string | null {
	const row = SETTINGS_ROWS.find((r) => `#${r.id}` === hash);
	if (!row) return null;
	const to = new URL(settingsRowPath(row), "http://x");
	const params = new URLSearchParams(search);
	const tab = to.searchParams.get("tab");
	if (to.pathname === pathname && tab === params.get("tab")) return null;
	params.delete("tab");
	if (tab) params.set("tab", tab);
	const query = params.toString();
	return `${to.pathname}${query && `?${query}`}${hash}`;
}

/** 后台研究的设置：主 Bot 详情里的那一组。 */
export const RESEARCH_PATH = settingsRowPath(
	SETTINGS_ROWS.find((r) => r.id === "research") as SettingsRow,
);
