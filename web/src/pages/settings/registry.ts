/**
 * 设置分区注册表：路由、导航、手机分组首页、命令面板共用这一份。顺序即显示顺序。
 * 按「用户来做什么」分 6 组，一组最多 6 页；同组共用一个颜色。分组规则与旧地址见 docs/design/settings-ia.md。
 */
import type { ParseKeys } from "i18next";
import type { IconName } from "../../components/ui/icons";

interface EntrySpec {
	id: string;
	icon: IconName;
	/** 只在桌面 App 里出现 */
	desktopOnly?: boolean;
	/** 页面不在设置里：目录不列，搜索仍找得到，打开这个地址 */
	to?: string;
}

interface GroupSpec {
	id: string;
	/** 图标底色，取 tokens.css 里已有的颜色 */
	hue: string;
	entries: readonly EntrySpec[];
}

const TREE = [
	{
		id: "personal",
		hue: "var(--info)",
		entries: [
			{ id: "account", icon: "user" },
			{ id: "appearance", icon: "palette" },
			{ id: "input", icon: "keyboard" },
			{ id: "notifications", icon: "bell" },
			{ id: "desktop", icon: "monitor", desktopOnly: true },
		],
	},
	{
		id: "models",
		hue: "var(--violet)",
		entries: [
			{ id: "provider-logins", icon: "cpu" },
			{ id: "agent-models", icon: "repeat" },
			{ id: "spending", icon: "gauge" },
		],
	},
	{
		id: "bots",
		hue: "var(--teal)",
		entries: [
			{ id: "bots", icon: "robot" },
			{ id: "assistant-gate", icon: "gatekeeper" },
			{ id: "assistant-memory", icon: "brain" },
			{ id: "automations", icon: "clock", to: "/automations" },
		],
	},
	{
		id: "agent",
		// 图表橙压深一档：白色图标压在上面才看得清
		hue: "color-mix(in oklab, var(--viz-5) 84%, black)",
		entries: [
			{ id: "agent-instructions", icon: "fileText" },
			{ id: "agent-subagents", icon: "tree" },
			{ id: "mcp", icon: "plugs" },
			{ id: "agent-extensions", icon: "wrench" },
			{ id: "agent-memory", icon: "archive" },
			{ id: "agent-config", icon: "file" },
		],
	},
	{
		id: "connections",
		hue: "var(--good)",
		entries: [
			{ id: "git", icon: "github" },
			{ id: "web-logins", icon: "browser" },
			{ id: "secrets", icon: "key" },
			{ id: "ssh", icon: "terminal" },
			{ id: "access-tokens", icon: "idCard" },
			{ id: "payments", icon: "coin" },
		],
	},
	{
		id: "system",
		hue: "var(--text-muted)",
		entries: [
			{ id: "compute", icon: "box" },
			{ id: "server", icon: "sliders" },
			{ id: "sharing", icon: "share" },
			{ id: "privacy", icon: "shield" },
			{ id: "about", icon: "info" },
		],
	},
] as const satisfies readonly GroupSpec[];

export type SettingsGroup = (typeof TREE)[number]["id"];
type Entry = (typeof TREE)[number]["entries"][number];
export type SettingsEntryId = Entry["id"];
/** 设置里有页面的分区。 */
export type SettingsSection = Exclude<
	SettingsEntryId,
	Extract<Entry, { to: string }>["id"]
>;

export interface SettingsEntry extends EntrySpec {
	id: SettingsEntryId;
	group: SettingsGroup;
	hue: string;
}

export const SETTINGS_GROUPS: readonly SettingsGroup[] = TREE.map((g) => g.id);

export const SETTINGS_ENTRIES: readonly SettingsEntry[] = TREE.flatMap((g) =>
	g.entries.map((e) => ({ ...e, group: g.id, hue: g.hue })),
);

export const SETTINGS_SECTIONS: readonly SettingsSection[] =
	SETTINGS_ENTRIES.filter((e) => !e.to).map((e) => e.id as SettingsSection);

/** 打开一个分区的地址。 */
export function settingsPath(e: SettingsEntry): string {
	return e.to ?? `/settings/${e.id}`;
}

/** 当前宿主下搜得到的分区（浏览器与移动壳里没有「桌面应用」）。 */
export function visibleEntries(desktop: boolean): readonly SettingsEntry[] {
	return SETTINGS_ENTRIES.filter((e) => !e.desktopOnly || desktop);
}

export function settingsEntry(id: SettingsSection): SettingsEntry {
	return SETTINGS_ENTRIES.find((e) => e.id === id) as SettingsEntry;
}

export interface SettingsTab {
	/** 接在 `/settings/<分区>` 后面的地址；第一个标签为空 */
	at: string;
	labelKey: ParseKeys;
}

/** 分成几个标签的分区。标签写进地址，能分享、能后退。 */
export const SETTINGS_TABS: Partial<
	Record<SettingsSection, readonly SettingsTab[]>
> = {
	input: [
		{ at: "", labelKey: "settings.tabs.input" },
		{ at: "?tab=shortcuts", labelKey: "settings.tabs.shortcuts" },
	],
	bots: [
		{ at: "", labelKey: "settings.tabs.allBots" },
		{ at: "/defaults", labelKey: "settings.tabs.botDefaults" },
	],
	"assistant-gate": [
		{ at: "", labelKey: "settings.tabs.gateSettings" },
		{ at: "?tab=log", labelKey: "settings.tabs.gateLog" },
	],
};

/** 地址现在停在哪个标签（`SettingsTab.at`）；没有标签的分区总是空。 */
export function settingsTabAt(
	section: SettingsSection,
	{ pathname, search }: { pathname: string; search: string },
): string {
	const here = `${pathname}?tab=${new URLSearchParams(search).get("tab")}`;
	return (
		SETTINGS_TABS[section]?.find(
			({ at }) => at && here.startsWith(`/settings/${section}${at}`),
		)?.at ?? ""
	);
}

/** 以前的分区地址 → 现在的地址（`/settings/` 之后的部分）；推送、文档、书签里的旧链接经路由重定向过来。 */
export const LEGACY_SECTIONS: Readonly<Record<string, string>> = {
	devices: "account",
	identity: "account",
	"agent-composer": "input",
	"selection-actions": "input",
	"agent-roles": "agent-models",
	"agent-skills": "agent-instructions",
	"agent-prompts": "agent-instructions",
	"agent-commands": "agent-instructions",
	"agent-ssh": "ssh",
	providers: "compute",
	runners: "compute",
	"git-identity": "git",
	github: "git",
	shares: "sharing",
	artifacts: "sharing",
	// 后端的后台研究通知仍发 /settings/assistant：已安装的手机 App 靠它认头像，不能换
	assistant: "bots/defaults",
	spotlight: "agent-extensions#spotlight-enabled",
	passwords: "web-logins#op-account",
	"browser-profiles": "web-logins",
	antigravity: "provider-logins?provider=antigravity",
};
