/**
 * 分区模型（M9.6）：线程 / 助手 / 项目 / 更多。当前分区完全由路由决定（`sectionOf`），不另存状态；
 * 底栏按钮只是「导航到该分区记住的路径」。分区记忆存 sessionStorage（每个标签页 / 窗口各一份，刷新保留）。
 * 纯函数，不依赖 React 与 store；`kindOf` 由调用方注入（一律取索引里线程的 `kind`）。
 */
import { MORE_ENTRIES } from "../components/layout/more-entries";

export type SectionId = "threads" | "assistant" | "projects" | "more";

/** 底栏顺序 = 侧栏轨道顺序 = Ctrl/⌘+1…4 */
export const SECTION_ORDER: readonly SectionId[] = [
	"threads",
	"assistant",
	"projects",
	"more",
];

/**
 * 各分区名字的 i18n 键（底栏、原生底栏 / 竖栏与侧栏 pane 的 `aria-label` 共用）。助手分区叫「Bots」；
 * `tabBar.assistant`（「全局助手」）是主 Bot 的默认名，不是分区名。
 */
export const SECTION_LABEL_KEYS = {
	threads: "tabBar.threads",
	assistant: "tabBar.bots",
	projects: "tabBar.projects",
	more: "tabBar.more",
} as const satisfies Record<SectionId, string>;

/** sessionStorage 键：`Partial<Record<SectionId, string>>` 的 JSON。 */
export const SECTION_PATHS_KEY = "oryn.sections.paths";

/** 线程种类；`bot` = Bot 线程（`botOnly` 的工作线程），线程页会把它的 `/t/<id>` 重定向到派出它的 Bot 下。 */
export type ThreadKindOf = (
	threadId: string,
) => "work" | "space" | "assistant" | "bot" | undefined;

/** 去掉 search 与 hash，只留 pathname。 */
export function pathOnly(path: string): string {
	const cut = path.search(/[?#]/);
	return cut < 0 ? path : path.slice(0, cut);
}

/** 按整段的前缀匹配：`/projects` 匹配 `/projects` 与 `/projects/x`，不匹配 `/projectsx`。 */
function under(path: string, base: string): boolean {
	return path === base || path.startsWith(`${base}/`);
}

/** 以单个 "/" 开头（排除 `//host` 这类协议相对路径）。 */
function isLocalPath(path: unknown): path is string {
	return (
		typeof path === "string" && path.startsWith("/") && !path.startsWith("//")
	);
}

/** `/assistant…` → assistant；`/projects…` → projects；`/settings…`、`/stats…`、`/artifacts…`、`/boxes…`、`/providers…` → more；其余（`/`、`/t/…`、`/space/…`、`/inbox`）→ threads。 */
export function sectionOf(pathname: string): SectionId {
	const p = pathOnly(pathname);
	if (under(p, "/assistant")) return "assistant";
	if (under(p, "/projects")) return "projects";
	if (
		under(p, "/settings") ||
		under(p, "/stats") ||
		under(p, "/artifacts") ||
		under(p, "/boxes") ||
		under(p, "/automations") ||
		under(p, "/providers")
	)
		return "more";
	return "threads";
}

/** threads → "/"；assistant → "/assistant"；projects → "/projects"；more → MORE_ENTRIES[0].to */
export function defaultSectionPath(section: SectionId): string {
	switch (section) {
		case "threads":
			return "/";
		case "assistant":
			return "/assistant";
		case "projects":
			return "/projects";
		case "more":
			return MORE_ENTRIES[0]?.to ?? "/settings";
	}
}

/** `/t/<id>` 且该线程是协调对话或 Bot 线程（会被线程页重定向到别处）→ false；分享进来的中转页 `/intake`（一次性）→ false；其余 true。 */
export function settles(path: string, kindOf: ThreadKindOf): boolean {
	const p = pathOnly(path);
	if (p === "/intake") return false;
	const m = /^\/t\/([^/]+)\/?$/.exec(p);
	if (!m?.[1]) return true;
	const kind = kindOf(m[1]);
	return kind !== "assistant" && kind !== "space" && kind !== "bot";
}

/** 记住的路径仍合法（以单个 "/" 开头、属于该分区、settles）就用它，否则用缺省路径。 */
export function sectionTarget(
	section: SectionId,
	remembered: string | undefined,
	kindOf: ThreadKindOf,
): string {
	if (
		isLocalPath(remembered) &&
		sectionOf(remembered) === section &&
		settles(remembered, kindOf)
	)
		return remembered;
	return defaultSectionPath(section);
}

/** 读 sessionStorage；逐项校验（字符串、以单个 "/" 开头、sectionOf 与键一致），坏项丢弃。 */
export function loadSectionPaths(): Partial<Record<SectionId, string>> {
	let raw: unknown;
	try {
		const text = globalThis.sessionStorage?.getItem(SECTION_PATHS_KEY);
		if (!text) return {};
		raw = JSON.parse(text);
	} catch {
		return {};
	}
	if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return {};
	const out: Partial<Record<SectionId, string>> = {};
	for (const id of SECTION_ORDER) {
		const v = (raw as Record<string, unknown>)[id];
		if (isLocalPath(v) && sectionOf(v) === id) out[id] = v;
	}
	return out;
}
