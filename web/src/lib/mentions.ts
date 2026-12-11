/**
 * `@` 提及调色板的纯逻辑（无 I/O）：触发词解析、作用域（scope）、Core 候选 → 列表行 / 输入框占位描述的映射、
 * 各作用域下的列表组装。界面与数据获取在 `components/composer/MentionMenu.tsx`。
 *
 * 对照 omp `autocomplete/mentions/{parse,scopes,style}.ts`：
 * - 作用域栏 Files / Models / Chat / Git / MCP / SSH / Secrets，顺序即 Tab 轮换顺序；
 * - Files 是裸 `@查询`（没有命名空间，靠调色板「钉住」），其它作用域是 `@m:` / `@chat:` / `@git:` / `@mcp:` / `@ssh:` / `@s:`；
 * - 语法本身也能落进某个作用域：`@"…`、`@./`、`@../`、`@~/`、`@/`、`@C:\` 是 Files，`@#12` 是 Git。
 *
 * 触发边界（同 `RefMenu` 的 `#` 规则）：`@` 须在行首、空白、`"` `'` `` ` `` `(` `<` `=` 之后，或紧跟非 ASCII 字符
 * （中文里不用先敲空格）；`a@b.com`、`foo/@bar`、`user@host` 不算。`@` 之后到光标不能有空白、`@` 与引号
 * （`@"带空格的路径` 例外：未闭合的双引号里可以有空格）。只看光标所在行。
 */
import type { TFunction } from "i18next";
import type { Thread } from "../api/client";
import { PRIMARY_BOT_ID } from "./bots";
import { GLYPH, modelGlyph } from "./composer-glyphs";
import type { MentionTokenSpec } from "./composer-tokens";
import { modelBrand, shortModelName } from "./model-brand";
import type { TokenCategory } from "./token-style";

/** Core `get_mention_candidates` 的一条候选（`group` 即 omp 的提及类别）。 */
export interface MentionCandidate {
	value: string;
	label: string;
	description?: string;
	group: string;
}

/** 作用域栏上的一个作用域。 */
export type MentionScopeId =
	| "files"
	| "models"
	| "chat"
	| "git"
	| "mcp"
	| "ssh"
	| "secrets";

export interface MentionScopeDef {
	id: MentionScopeId;
	/** 草稿里的 `@<namespace>:`；Files 没有 */
	namespace?: string;
	category: TokenCategory;
	glyph: string;
}

/** 全部作用域，顺序即 Tab 轮换顺序（同 omp `MENTION_SCOPES`）。 */
export const MENTION_SCOPES: readonly MentionScopeDef[] = [
	{ id: "files", category: "files", glyph: GLYPH.mentionFile },
	{ id: "models", namespace: "m", category: "models", glyph: GLYPH.model },
	{ id: "chat", namespace: "chat", category: "chat", glyph: GLYPH.session },
	{ id: "git", namespace: "git", category: "vcs", glyph: GLYPH.branch },
	{ id: "mcp", namespace: "mcp", category: "mcp", glyph: GLYPH.mcp },
	{ id: "ssh", namespace: "ssh", category: "ssh", glyph: GLYPH.ssh },
	{ id: "secrets", namespace: "s", category: "secrets", glyph: GLYPH.secret },
];

const SCOPE_BY_ID = new Map(MENTION_SCOPES.map((s) => [s.id, s]));
const SCOPE_BY_NAMESPACE = new Map(
	MENTION_SCOPES.filter((s) => s.namespace).map((s) => [s.namespace, s]),
);
const SCOPE_BY_CATEGORY = new Map(MENTION_SCOPES.map((s) => [s.category, s]));

export function mentionScope(id: MentionScopeId): MentionScopeDef {
	return SCOPE_BY_ID.get(id) as MentionScopeDef;
}

/** 认得的类别；Core 将来新增的类别按文件处理（只影响图标与颜色）。 */
export function mentionCategory(group: string): TokenCategory {
	return SCOPE_BY_CATEGORY.has(group as TokenCategory)
		? (group as TokenCategory)
		: "files";
}

/** 光标前正在输入的 `@` 提及。 */
export interface MentionTrigger {
	/** `@` 的位置 */
	start: number;
	/** 光标位置（替换范围是 `[start, end)`） */
	end: number;
	/** `@` 到光标的原文，即发给 Core 的 token */
	raw: string;
	/** `@<namespace>:` 的 namespace（小写） */
	namespace?: string;
	/** 命名空间之后输入的部分（`@m:opus` → `opus`，`@src` → `src`） */
	typed: string;
	/** 语法本身指明的作用域（命名空间、路径语法、`@#`）；裸 `@查询` 没有 */
	scope?: MentionScopeId;
}

const UNQUOTED_RE = /(?:^|[^\x21-\x7e]|["'`(<=])@([^\s@"'`]{0,200})$/;
const QUOTED_RE = /(?:^|[^\x21-\x7e]|['`(<=])@("[^"\n]{0,200})$/;
const EXPLICIT_PATH_RE = /^(?:\.{0,2}\/|~\/|[A-Za-z]:[\\/])/;

/** 光标前的 `@` 提及（规则见文件头）；没有时返回 null。 */
export function mentionTrigger(
	text: string,
	caret: number,
): MentionTrigger | null {
	const before = text.slice(0, caret);
	const m = UNQUOTED_RE.exec(before) ?? QUOTED_RE.exec(before);
	if (!m) return null;
	const body = m[1] ?? "";
	const start = caret - body.length - 1;
	const out: MentionTrigger = {
		start,
		end: caret,
		raw: `@${body}`,
		typed: body,
	};
	const colon = body.indexOf(":");
	const ns = colon > 0 ? body.slice(0, colon).toLowerCase() : "";
	const def = SCOPE_BY_NAMESPACE.get(ns);
	if (def) {
		out.namespace = ns;
		out.typed = body.slice(colon + 1);
		out.scope = def.id;
	} else if (body.startsWith('"') || EXPLICIT_PATH_RE.test(body)) {
		out.scope = "files";
	} else if (body.startsWith("#")) {
		out.scope = "git";
	}
	return out;
}

/** 作用域 `scope`（undefined：不限）下输入了 `typed` 的提及在草稿里的写法。 */
export function mentionScopeToken(
	scope: MentionScopeId | undefined,
	typed: string,
): string {
	const ns = scope && SCOPE_BY_ID.get(scope)?.namespace;
	return ns ? `@${ns}:${typed}` : `@${typed}`;
}

/**
 * Tab（`step` 1）/ Shift+Tab（-1）的下一个作用域：不限时 Tab 进第一个、Shift+Tab 进最后一个，两端回绕。
 * `available` 给出时跳过不可用的作用域（首页只有 Secrets）；全不可用时原样按顺序走。
 */
export function nextMentionScope(
	scope: MentionScopeId | undefined,
	step: 1 | -1,
	available?: (id: MentionScopeId) => boolean,
): MentionScopeId {
	const n = MENTION_SCOPES.length;
	const at = MENTION_SCOPES.findIndex((s) => s.id === scope);
	let next = at === -1 ? (step === 1 ? 0 : n - 1) : (at + step + n) % n;
	for (let i = 0; available && i < n; i++) {
		if (available((MENTION_SCOPES[next] as MentionScopeDef).id)) break;
		next = (next + step + n) % n;
	}
	return (MENTION_SCOPES[next] as MentionScopeDef).id;
}

/** 占位标签里需要翻译的几个短语（缺省英文；调用方传 i18n 文案）。 */
export interface MentionLabels {
	uncommitted: string;
	staged: string;
	unstaged: string;
	diffVs: (base: string) => string;
}

export const DEFAULT_MENTION_LABELS: MentionLabels = {
	uncommitted: "uncommitted",
	staged: "staged",
	unstaged: "unstaged",
	diffVs: (base) => `vs ${base}`,
};

/** 按 i18n 取标签；调色板与转录药丸共用同一组文案。 */
export function mentionLabels(t: TFunction): MentionLabels {
	return {
		uncommitted: t("mentions.diff.uncommitted"),
		staged: t("mentions.diff.staged"),
		unstaged: t("mentions.diff.unstaged"),
		diffVs: (base) => t("mentions.diff.vs", { base }),
	};
}

/** `git://diff[/参数]` 的短标签（输入框占位与转录药丸共用）：无参数 = 未提交改动，`staged` / `unstaged`，其余按对比基准。 */
export function diffLabel(
	arg: string,
	labels: MentionLabels = DEFAULT_MENTION_LABELS,
): string {
	if (arg === "") return labels.uncommitted;
	if (arg === "staged") return labels.staged;
	if (arg === "unstaged") return labels.unstaged;
	return clip(labels.diffVs(arg));
}

const LABEL_MAX = 28;
const PATH_MAX = 40;

function clip(s: string, max = LABEL_MAX): string {
	const one = s.replace(/\s+/g, " ").trim();
	return one.length > max ? `${one.slice(0, max - 1)}…` : one;
}

/** 候选 value 去掉 Core 补的尾随空格。 */
export function candidateValue(c: MentionCandidate): string {
	return c.value.replace(/\s+$/, "");
}

/** 目录候选：选中后不插占位，而是把查询换成它继续浏览。 */
export function isDirectoryCandidate(c: MentionCandidate): boolean {
	return c.group === "files" && candidateValue(c).endsWith("/");
}

/** `@m:` 这类跳转行（Core 在不限作用域的混排里给出）：选中即切到该作用域。 */
export function shortcutScope(c: MentionCandidate): MentionScopeId | null {
	const m = /^@([a-z]+):$/.exec(candidateValue(c));
	return (m && SCOPE_BY_NAMESPACE.get(m[1] ?? "")?.id) || null;
}

/** 文件候选的相对路径（去掉 `@` 与引号；保留 `:行号`）。 */
function filePath(value: string): string {
	return value.replace(/^@/, "").replace(/^"|"$/g, "");
}

/** 模型候选：选择器、厂商、显示名与修饰（思考级别、速度）。 */
function modelParts(c: MentionCandidate): {
	selector: string;
	provider: string;
	name: string;
	mods: string[];
} {
	const selector = candidateValue(c).replace(/^\^/, "");
	const slash = selector.indexOf("/");
	const provider = slash > 0 ? selector.slice(0, slash) : "";
	const rest = slash > 0 ? selector.slice(slash + 1) : selector;
	// Core 的 description 是 `显示名 · high · fast`（modelMentionName）
	const desc = c.description?.split(" · ").map((s) => s.trim()) ?? [];
	if (desc[0])
		return { selector, provider, name: desc[0], mods: desc.slice(1) };
	const [id = rest, ...mods] = rest.split(":");
	return { selector, provider, name: id, mods };
}

function vcsSpec(
	value: string,
	c: MentionCandidate,
	labels: MentionLabels,
): { glyph: string; label: string } {
	const git = /^git:\/\/(branch|commit|tag|diff)(?:\/(.+))?$/.exec(value);
	if (git) {
		const [, kind, arg = ""] = git;
		if (kind === "branch") return { glyph: GLYPH.branch, label: clip(arg) };
		if (kind === "commit")
			return { glyph: GLYPH.commit, label: arg.slice(0, 7) };
		if (kind === "tag") return { glyph: GLYPH.tag, label: clip(arg) };
		return { glyph: GLYPH.diff, label: diffLabel(arg, labels) };
	}
	const gh = /^(pr|issue):\/\/(?:.*\/)?(\d+)$/.exec(value);
	if (gh)
		return {
			glyph: gh[1] === "pr" ? GLYPH.pr : GLYPH.issue,
			label: `#${gh[2]}`,
		};
	return { glyph: GLYPH.branch, label: clip(c.label) };
}

/** 候选 → 输入框占位描述（每个类别的字形与短标签规则见各分支）。 */
export function mentionTokenSpec(
	c: MentionCandidate,
	labels: MentionLabels = DEFAULT_MENTION_LABELS,
): MentionTokenSpec {
	const value = candidateValue(c);
	const category = mentionCategory(c.group);
	const spec = (glyph: string, label: string): MentionTokenSpec => ({
		kind: "mention",
		glyph,
		label,
		value,
		category,
	});
	switch (category) {
		case "files": {
			// 相对路径够短就写全，太长只留文件名（行号后缀随文件名保留）
			const path = filePath(value);
			const dir = path.endsWith("/");
			const trimmed = path.replace(/\/$/, "");
			const label =
				path.length <= PATH_MAX
					? path
					: `${trimmed.slice(trimmed.lastIndexOf("/") + 1)}${dir ? "/" : ""}`;
			return spec(dir ? GLYPH.folder : GLYPH.mentionFile, label);
		}
		case "models": {
			const { selector, provider, name, mods } = modelParts(c);
			const brand = modelBrand(selector, provider);
			const short = shortModelName(name, brand);
			return spec(
				modelGlyph(selector, provider),
				[clip(short, 24), ...mods].join(" · "),
			);
		}
		case "chat":
			return spec(
				value.startsWith("agent://") ? GLYPH.agent : GLYPH.session,
				clip(c.label),
			);
		case "vcs": {
			const v = vcsSpec(value, c, labels);
			return spec(v.glyph, v.label);
		}
		case "mcp":
			return spec(GLYPH.mcp, clip(c.label));
		case "ssh": {
			const host = /^ssh:\/\/([^/]+)/.exec(value)?.[1];
			let name = c.label;
			if (host) {
				try {
					name = decodeURIComponent(host);
				} catch {
					name = host;
				}
			}
			return spec(GLYPH.ssh, clip(name));
		}
		case "secrets":
			return spec(GLYPH.secret, value.replace(/^@s:/, ""));
	}
}

/** 菜单里一行候选的展示：字形、主标题、灰色补充说明、是否等宽。 */
export interface MentionRowView {
	glyph: string;
	title: string;
	detail?: string;
	mono: boolean;
	category: TokenCategory;
}

export function mentionRowView(c: MentionCandidate): MentionRowView {
	const token = mentionTokenSpec(c);
	const category = token.category;
	if (category === "files") {
		const path = filePath(token.value).replace(/\/$/, "");
		const slash = path.lastIndexOf("/");
		return {
			glyph: token.glyph,
			title: c.label,
			detail: slash > 0 ? path.slice(0, slash) : undefined,
			mono: true,
			category,
		};
	}
	if (category === "models") {
		const { selector, name, mods } = modelParts(c);
		return {
			glyph: token.glyph,
			title: [name, ...mods].join(" · "),
			detail: selector,
			mono: false,
			category,
		};
	}
	return {
		glyph: token.glyph,
		title: c.label,
		detail: c.description || undefined,
		mono: category !== "chat" && category !== "mcp",
		category,
	};
}

/** Oryn 的对话密钥（`GET /api/v1/chat-secrets`，不含值）中调色板用到的字段。 */
export interface MentionSecret {
	id: string;
	scope: string;
	label?: string;
	updatedAt: number;
}

/** 密钥 → 候选（value `@s:<id>`）；`describe` 给出灰色说明（种类、作用域）。 */
export function secretCandidate<T extends MentionSecret>(
	s: T,
	describe: (s: T) => string | undefined,
): MentionCandidate {
	return {
		value: `@s:${s.id}`,
		label: s.id,
		description: describe(s),
		group: "secrets",
	};
}

/**
 * 可提及的密钥，按输入过滤：id 或种类名包含查询（不区分大小写），id 前缀命中的排前，其余保持原顺序（接口按更新时间降序）。
 * 与当前项目的项目级密钥同名的全局密钥不列：两者都写成同一个 `@s:<id>`，服务端解析时项目优先，选了「全局」实际用的是项目值。
 */
export function filterSecrets<T extends MentionSecret>(
	secrets: readonly T[],
	typed: string,
): T[] {
	const project = new Set(
		secrets.filter((s) => s.scope === "project").map((s) => s.id),
	);
	const usable = secrets.filter(
		(s) => !(s.scope === "global" && project.has(s.id)),
	);
	const q = typed.trim().toLowerCase();
	if (!q) return usable;
	const hit = usable.filter(
		(s) =>
			s.id.toLowerCase().includes(q) ||
			(s.label ?? "").toLowerCase().includes(q),
	);
	return [
		...hit.filter((s) => s.id.toLowerCase().startsWith(q)),
		...hit.filter((s) => !s.id.toLowerCase().startsWith(q)),
	];
}

/** 列表的一项：候选，或 Secrets 作用域顶部固定的「新建密钥…」。 */
export type MentionEntry =
	| { kind: "candidate"; key: string; candidate: MentionCandidate }
	| { kind: "create"; key: string; nameHint?: string };

/** 不限作用域、线程里混排时最多附几条密钥（Core 不知道 Oryn 的密钥）。 */
export const MIXED_SECRET_CAP = 3;
/** 不限作用域、线程里混排时最多附几条线程。 */
export const MIXED_THREAD_CAP = 3;
/** 线程作用域最多列几条。 */
export const THREAD_LIST_CAP = 50;

/**
 * 输入框所在线程能提及的线程（Chat 作用域；数据来自侧栏同一份线程索引，不问 Core：omp 的会话是单机的，
 * 套到 Oryn 上天然为空）。规则与控制面的读取范围对齐（`thread://` 由控制面应答，见 docs/protocol.md「线程提及」）：
 * - 工作线程：同一项目或同一 Space 的工作线程，以及父线程与子线程；runner 线程不列（读不到）；
 * - Space 协调对话：本 Space 的工作线程（runner 线程同样不列）；
 * - 全局助手（主 Bot）的对话：全部工作线程；其它 Bot 的对话：它派出的工作线程（`originBotId`）。
 * 都不含自己、已归档的线程与协调对话；按最近活动排序，`typed` 按标题过滤（不区分大小写），最多 `limit` 条。
 */
export function mentionableThreads(
	threads: Readonly<Record<string, Thread>>,
	self: Thread | undefined,
	typed: string,
	limit = THREAD_LIST_CAP,
): Thread[] {
	if (!self) return [];
	const kind = self.kind ?? "work";
	const bot = self.botId ?? PRIMARY_BOT_ID;
	const allowed = (t: Thread): boolean => {
		if (kind === "assistant")
			return bot === PRIMARY_BOT_ID || t.originBotId === bot;
		if (t.cwd) return false;
		if (kind === "space") return !!self.spaceId && t.spaceId === self.spaceId;
		return (
			(!!self.projectId && t.projectId === self.projectId) ||
			(!!self.spaceId && t.spaceId === self.spaceId) ||
			t.parentThreadId === self.id ||
			self.parentThreadId === t.id
		);
	};
	const q = typed.trim().toLowerCase();
	const out: Thread[] = [];
	for (const t of Object.values(threads)) {
		if (t.id === self.id || (t.kind ?? "work") !== "work" || t.archivedAt)
			continue;
		if (q && !t.title.toLowerCase().includes(q)) continue;
		if (allowed(t)) out.push(t);
	}
	const at = (t: Thread) => t.lastMessageAt ?? t.updatedAt;
	out.sort((a, b) => at(b) - at(a));
	return out.slice(0, limit);
}

/** 线程 → 候选（value `thread://<id>`，标签为标题）；`describe` 给出灰色说明（状态、最近活动）。 */
export function threadCandidate(
	t: Thread,
	describe?: (t: Thread) => string | undefined,
): MentionCandidate {
	return {
		value: `thread://${t.id}`,
		label: t.title.trim() || t.id,
		description: describe?.(t),
		group: "chat",
	};
}

/** 当前作用域需要哪些数据源（`threads`：输入框所在线程能提及的线程，见 {@link mentionableThreads}）。 */
export function mentionSources(o: {
	inThread: boolean;
	scope: MentionScopeId | undefined;
	typed: string;
}): { core: boolean; secrets: boolean; threads: boolean } {
	if (o.scope === "secrets")
		return { core: false, secrets: true, threads: false };
	if (!o.inThread)
		return { core: false, secrets: o.scope === undefined, threads: false };
	if (o.scope === "chat") return { core: false, secrets: false, threads: true };
	const mixed = o.scope === undefined && o.typed.trim() !== "";
	return { core: true, secrets: mixed, threads: mixed };
}

/**
 * 组装列表：
 * - Secrets 作用域：顶部固定「新建密钥…」（`canCreate` 时），其下是匹配的密钥；
 * - Chat 作用域：能提及的线程（`threads`）；
 * - 线程里其它作用域：Core 候选（Files 作用域只留文件类，Core 对非空的裸 `@查询` 会混排）；Core 的 chat 类候选
 *   （orb 上的 omp 会话与本机 agent，在 Oryn 里没有意义）一律不列，`@chat:` 跳转行保留；
 *   不限作用域且有输入时再附最多 {@link MIXED_THREAD_CAP} 条线程与 {@link MIXED_SECRET_CAP} 条密钥；
 * - 首页（不在线程里）：不限作用域列匹配的密钥，其它作用域为空（界面提示「进入线程后可用」）。
 */
export function buildMentionEntries(o: {
	inThread: boolean;
	scope: MentionScopeId | undefined;
	typed: string;
	core: readonly MentionCandidate[] | undefined;
	secrets: readonly MentionCandidate[] | undefined;
	threads?: readonly MentionCandidate[];
	canCreate: boolean;
}): MentionEntry[] {
	const out: MentionEntry[] = [];
	const cand = (c: MentionCandidate): MentionEntry => ({
		kind: "candidate",
		key: `${c.group}:${c.value}`,
		candidate: c,
	});
	if (o.scope === "secrets") {
		if (o.canCreate) {
			const hint = o.typed.trim();
			out.push({
				kind: "create",
				key: "create-secret",
				...(hint ? { nameHint: hint } : {}),
			});
		}
		for (const s of o.secrets ?? []) out.push(cand(s));
		return out;
	}
	if (!o.inThread) {
		if (o.scope === undefined)
			for (const s of o.secrets ?? []) out.push(cand(s));
		return out;
	}
	if (o.scope === "chat") {
		for (const c of o.threads ?? []) out.push(cand(c));
		return out;
	}
	const want = o.scope && mentionScope(o.scope).category;
	const seen = new Set<string>();
	for (const c of o.core ?? []) {
		if (want && mentionCategory(c.group) !== want) continue;
		if (mentionCategory(c.group) === "chat" && !shortcutScope(c)) continue;
		const e = cand(c);
		if (seen.has(e.key)) continue;
		seen.add(e.key);
		out.push(e);
	}
	if (o.scope === undefined && o.typed.trim() !== "") {
		for (const c of (o.threads ?? []).slice(0, MIXED_THREAD_CAP))
			out.push(cand(c));
		for (const s of (o.secrets ?? []).slice(0, MIXED_SECRET_CAP))
			out.push(cand(s));
	}
	return out;
}
