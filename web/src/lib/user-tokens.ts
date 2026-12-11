/**
 * 用户消息里的「原子」识别：输入区发送时把占位展开成 Core 认的文本（见 `local://paste-design.md` 第 2 节），
 * 转录据此把它们认回来，渲染成与输入框占位同款的药丸（字形、配色见 `lib/token-style.ts`）。只识别、不改写：
 * 每个记号带着它在原文里的范围与原文，渲染层据此保证「选中复制得到原文」。
 *
 * 识别规则与 Core 一致：
 * - 密钥 `@s:<id>`：`atoms/parse.ts` 的 `SECRET_MENTION_RE`；
 * - 提及 `agent:// session:// git:// pr:// issue:// mcp:// ssh://`：`atoms/parse.ts` 的 `MENTION_URL_RE` 与 `mentionAtom` 的校验；
 *   另认 Oryn 的线程提及 `thread://<线程 id>`（Core 不认，标签取线程的现标题）；
 *   `pr://` / `issue://` 另认 Oryn `#` 引用菜单写出的 `[主机/]owner/repo/N`（`RefMenu`）；
 * - 模型 `^<selector>`：`session/model-mention-syntax.ts` 的 `MODEL_MENTION_RE`（Core 只认已知模型；这里没有模型表，
 *   只认 richText 里出现过的选择器，或形如 `provider/id` 的）；
 * - 文件 `@path`：`utils/file-mentions.ts` 的 `FILE_MENTION_REGEX`（Core 只认存在的路径；这里只认像路径的：含 `/` 或带扩展名）；
 * - Oryn 输入区的 `[Image #n]`、`[Attachment #n: 名字]` 与包成块的粘贴 `<ATT id="N">\n原文\n</ATT>`（Core `formatWireXmlTag`）。
 *
 * Core 写进会话的 user 消息：`content` 是 `richTextToPlainCopy(richText)`——命名密钥是 `@s:<id>`，
 * 线程级（ephemeral）密钥是空串（只在 `richText` 里有 `{type:"secret", id, n, ephemeral:true}`）。
 * 所以有 `richText` 时以它为准还原出原文（`userSource`），并把 Core 给的显示信息（密钥编号、模型名、提及标签）作为提示带上。
 */
import { fileGlyph, GLYPH, modelGlyph } from "./composer-glyphs";
import { diffLabel, type MentionLabels } from "./mentions";
import { modelBrand, shortModelName } from "./model-brand";
import { sentMentionLabel, sentSecretNumber } from "./sent-token-labels";
import type { TokenCategory, TokenKind } from "./token-style";
import { type UserMdSegment, userMarkdown } from "./user-markdown";

export type UserTokenKind =
	| "secret"
	| "image"
	| "attachment"
	| "mention"
	| "model"
	| "file";

export interface UserToken {
	from: number;
	to: number;
	kind: UserTokenKind;
	/** 原文（复制时还原） */
	raw: string;
	glyph: string;
	/** 短标签；密钥没有可显示的名字或编号时为空串，由界面补「密钥」 */
	label: string;
	/** 配色（`tokenPillClass` 的参数） */
	tone: TokenKind;
	category?: TokenCategory;
	/** 悬停提示：完整地址 / 路径 / 选择器 */
	title?: string;
	/** 可点开的网页地址（PR / issue） */
	href?: string;
}

/** 从 Core `richText` 得到的显示信息。 */
export interface UserTokenHints {
	/** 密钥 id → 线程级编号 */
	secrets?: ReadonlyMap<string, { n?: number; ephemeral?: boolean }>;
	/** 没有 id 的密钥占位（`$$…$$` 原样） */
	refs?: ReadonlySet<string>;
	/** 模型选择器 → 显示名 */
	models?: ReadonlyMap<string, string>;
	/** 提及 URL → 标签 */
	mentions?: ReadonlyMap<string, string>;
}

const SECRET_RE =
	/(^|[\s"'`(<=])@s:([a-z0-9][a-z0-9._-]{0,63})(?![a-z0-9._-])/g;
const MENTION_URL_RE =
	/(^|[\s"'`(<=])((?:agent|session|thread|git|pr|issue|mcp|ssh):\/\/[^\s"'`()<>\p{Cc}]+)/gu;
/** Oryn 线程 id（`T-<uuidv7>`），`thread://` 提及的主体 */
const THREAD_ID_RE =
	/^T-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const MODEL_RE = /(^|\s)\^([^\s^]+)(?=\s|$)/g;
const FILE_RE = /@(?:"([^"]+)"|'([^']+)'|([^\s@]+))/g;
const FILE_BOUNDARY = /[\s([{<"'`]/;
const FILE_TRAILING = /[)\]}>.,;:!?"'`]+$/;
const IMAGE_RE = /\[Image #([1-9]\d*)\]/g;
const ATTACHMENT_RE = /\[Attachment #([1-9]\d*): ([^\]\n]+)\]/g;
const PLACEHOLDER_RE = /\$\$(?:[A-Z0-9]+_)?[A-Z0-9]{4,}(?::[ULCM])?\$\$/g;
/** 形如 `provider/id[:effort][:speed]` 的模型选择器 */
const SELECTOR_RE = /^[A-Za-z0-9][\w.-]*\/[\w.@-]+(?::[\w.-]+)*$/;
/** 线程级密钥的 id（同 omp `gLe`） */
const EPHEMERAL_ID_RE = /^e-[0-9a-z]{6}$/;
/** 引用地址的一段（主机 / owner / repo） */
const REF_PART_RE = /^[\w.-]+$/;
const PROSE_PUNCT = ".,;:!?";

/** Core `isLocalExecutionDraft`：`!` / `$` 开头的本地执行草稿不认提及与模型。 */
function isLocalExecutionDraft(text: string): boolean {
	const s = text.trimStart();
	if (s.startsWith("!")) return true;
	if (s[0] !== "$" || s[1] === "{") return false;
	const next = s[s[1] === "$" ? 2 : 1];
	return next === undefined || /[ \t\n\r]/.test(next);
}

export type MentionView = Pick<UserToken, "glyph" | "label" | "href"> & {
	category: TokenCategory;
	/** 标签取自当前数据（线程的现标题）：优先于发送时记下的标签 */
	live?: boolean;
};

/**
 * `pr://` / `issue://` 的视图：`N`、`owner/repo/N` 或 `主机/owner/repo/N`。
 * 与 `repo`（当前项目绑定仓库的 `owner/repo`）相同时标签只写 `#N`，否则 `仓库名#N`；能推出网页地址时给 `href`。
 */
function refView(
	scheme: "pr" | "issue",
	rest: string,
	repo: string | undefined,
): MentionView | null {
	const parts = rest.split("/");
	const n = parts.at(-1) ?? "";
	if (!/^[1-9]\d*$/.test(n) || ![1, 3, 4].includes(parts.length)) return null;
	if (!parts.slice(0, -1).every((p) => REF_PART_RE.test(p))) return null;
	const glyph = scheme === "pr" ? GLYPH.pr : GLYPH.issue;
	const page = scheme === "pr" ? "pull" : "issues";
	if (parts.length === 1)
		return {
			glyph,
			label: `#${n}`,
			category: "vcs",
			href: repo ? `https://github.com/${repo}/${page}/${n}` : undefined,
		};
	const [host, owner, name] =
		parts.length === 4 ? parts : ["github.com", ...parts];
	const same =
		host === "github.com" &&
		repo?.toLowerCase() === `${owner}/${name}`.toLowerCase();
	return {
		glyph,
		label: `${same ? "" : name}#${n}`,
		category: "vcs",
		href: `https://${host}/${owner}/${name}/${page}/${n}`,
	};
}

/** 提及的图标、标签与类别；Core 不认的 URL 返回 null（照常是正文）。助手正文里的 Core 内部地址（M51）也用它。 */
export function mentionView(
	url: string,
	repo: string | undefined,
	labels: MentionLabels | undefined,
	threadTitle: ((id: string) => string | undefined) | undefined,
): MentionView | null {
	const sep = url.indexOf("://");
	const scheme = url.slice(0, sep);
	const rest = url.slice(sep + 3);
	if (!rest) return null;
	switch (scheme) {
		case "agent": {
			if (rest === "all") return null;
			const [head, id, extra] = rest.split("/");
			if (!head || extra !== undefined) return null;
			if (!/^\d+$/.test(head))
				return id === undefined
					? { glyph: GLYPH.agent, label: head, category: "chat" }
					: null;
			const pid = Number(head);
			if (!Number.isSafeInteger(pid)) return null;
			return {
				glyph: GLYPH.agent,
				label: `pid ${pid}${id ? `/${id}` : ""}`,
				category: "chat",
			};
		}
		case "session":
			return rest.includes("/")
				? null
				: { glyph: GLYPH.session, label: rest.slice(0, 8), category: "chat" };
		case "thread": {
			// Oryn 的线程提及（Core 不认这个 scheme，由控制面应答 `read thread://`）：标签是线程的现标题，不在索引里时写 id 前缀
			const id = rest.replace(/\/+$/, "");
			if (!THREAD_ID_RE.test(id)) return null;
			// 与输入框占位同一上限（`mentions.ts` 的 28 字）
			const full = threadTitle?.(id)?.replace(/\s+/g, " ").trim();
			const title = full && full.length > 28 ? `${full.slice(0, 27)}…` : full;
			return title
				? { glyph: GLYPH.session, label: title, category: "chat", live: true }
				: { glyph: GLYPH.session, label: id.slice(2, 10), category: "chat" };
		}
		case "git": {
			const slash = rest.indexOf("/");
			const ref = slash === -1 ? "" : rest.slice(slash + 1);
			const kind = slash === -1 ? rest : rest.slice(0, slash);
			if (kind === "diff")
				return {
					glyph: GLYPH.diff,
					label: diffLabel(ref, labels),
					category: "vcs",
				};
			if (!ref) return null;
			if (kind === "branch")
				return { glyph: GLYPH.branch, label: ref, category: "vcs" };
			if (kind === "tag")
				return { glyph: GLYPH.tag, label: ref, category: "vcs" };
			if (kind === "commit")
				return { glyph: GLYPH.commit, label: ref.slice(0, 7), category: "vcs" };
			return null;
		}
		case "pr":
		case "issue":
			return refView(scheme, rest, repo);
		case "mcp":
			return {
				glyph: GLYPH.mcp,
				label: rest.replace(/\/+$/, "").split("/").at(-1) || rest,
				category: "mcp",
			};
		case "ssh": {
			const slash = rest.indexOf("/");
			let remote = slash === -1 ? rest : rest.slice(0, slash);
			try {
				const decoded = decodeURIComponent(remote);
				if (!/[\s\p{Cc}]/u.test(decoded)) remote = decoded;
			} catch {
				// 非法转义：照原样显示
			}
			const path = slash === -1 ? "" : rest.slice(slash + 1);
			return remote
				? {
						glyph: GLYPH.ssh,
						label: `${remote}${path ? `:${path}` : ""}`,
						category: "ssh",
					}
				: null;
		}
		default:
			return null;
	}
}

/**
 * 目录里没有显示名时由模型 id 规整出一个：连字符分词，相邻的纯数字段用 `.` 接成版本号，
 * 字母开头的词首字母大写（`claude-opus-5-5` → `Claude Opus 5.5`）。
 */
function humanizeModelId(id: string): string {
	const words: string[] = [];
	let prevNumeric = false;
	for (const part of id.split(/[-_\s]+/).filter(Boolean)) {
		const numeric = /^\d+$/.test(part);
		if (numeric && prevNumeric) words[words.length - 1] += `.${part}`;
		else
			words.push(
				/^[a-z]/.test(part) ? part[0]?.toUpperCase() + part.slice(1) : part,
			);
		prevNumeric = numeric;
	}
	return words.join(" ") || id;
}

/**
 * 模型药丸的标签：显示名（richText 给的 → 模型目录里的 → 由 id 规整的）去掉品牌系列名（`shortModelName`），
 * 再接上选择器末尾的 `:effort` / `:speed`。
 */
export function modelLabel(selector: string, name: string | undefined): string {
	const tail = selector.slice(selector.lastIndexOf("/") + 1);
	const [id = tail, ...modifiers] = tail.split(":");
	const short = shortModelName(
		name || humanizeModelId(id),
		modelBrand(selector),
	);
	return [short, ...modifiers].join(" · ");
}

/** 渲染环境：认记号时用到的、消息之外的信息。 */
export interface UserTokenEnv {
	/** 当前项目绑定仓库的 `owner/repo`：同仓库的 PR / issue 标签只写 `#N` */
	repo?: string;
	/** 模型选择器（可带 `:级别` 后缀）→ 目录里的显示名；没有目录或找不到时 undefined */
	modelName?: (selector: string) => string | undefined;
	/** Git 改动提及的短标签文案（同输入框占位）；缺省英文 */
	labels?: MentionLabels;
	/** 线程 id → 现标题（`thread://` 提及的标签）；不在索引里时 undefined */
	threadTitle?: (id: string) => string | undefined;
}

/** 认出 `text` 里的全部记号，按位置排序、互不重叠（同 Core：先到先得，同起点取长的）。 */
export function userTokens(
	text: string,
	hints: UserTokenHints = {},
	env: UserTokenEnv = {},
): UserToken[] {
	const { repo, labels } = env;
	const out: UserToken[] = [];
	const add = (
		from: number,
		raw: string,
		kind: UserTokenKind,
		view: Omit<UserToken, "from" | "to" | "kind" | "raw">,
	) => out.push({ from, to: from + raw.length, kind, raw, ...view });
	const local = isLocalExecutionDraft(text);

	if (text.includes("@s:"))
		for (const m of text.matchAll(SECRET_RE)) {
			const id = m[2] ?? "";
			const info = hints.secrets?.get(id);
			// 编号：Core 的 richText 给的，没有时用发送时记下的
			const n = info?.n ?? sentSecretNumber(id);
			const label =
				info?.ephemeral || EPHEMERAL_ID_RE.test(id)
					? n
						? `#${n}`
						: ""
					: `#${id}`;
			add(m.index + (m[1] ?? "").length, `@s:${id}`, "secret", {
				glyph: GLYPH.secret,
				label,
				tone: "secret",
			});
		}
	if (hints.refs?.size && text.includes("$$"))
		for (const m of text.matchAll(PLACEHOLDER_RE))
			if (hints.refs.has(m[0]))
				add(m.index, m[0], "secret", {
					glyph: GLYPH.secret,
					label: "",
					tone: "secret",
				});
	if (!local && text.includes("://"))
		for (const m of text.matchAll(MENTION_URL_RE)) {
			const url = (m[2] ?? "").replace(/[.,;:!?]+$/, "");
			const found = mentionView(url, repo, labels, env.threadTitle);
			if (!found) continue;
			const { live, ...view } = found;
			add(m.index + (m[1] ?? "").length, url, "mention", {
				...view,
				label: live
					? view.label
					: hints.mentions?.get(url) || sentMentionLabel(url) || view.label,
				tone: "mention",
				title: url,
			});
		}
	if (!local && text.includes("^"))
		for (const m of text.matchAll(MODEL_RE)) {
			let selector = m[2] ?? "";
			// 同 Core `resolveModelMentionToken`：完整的认不出时逐个去掉句末标点再试
			const known = (s: string) => hints.models?.has(s) || SELECTOR_RE.test(s);
			while (!known(selector) && PROSE_PUNCT.includes(selector.at(-1) ?? "x"))
				selector = selector.slice(0, -1);
			if (!selector || !known(selector)) continue;
			add(m.index + (m[1] ?? "").length, `^${selector}`, "model", {
				glyph: modelGlyph(selector),
				label: modelLabel(
					selector,
					hints.models?.get(selector) ?? env.modelName?.(selector),
				),
				tone: "mention",
				category: "models",
				title: selector,
			});
		}
	if (text.includes("@"))
		for (const m of text.matchAll(FILE_RE)) {
			if (m.index > 0 && !FILE_BOUNDARY.test(text[m.index - 1] ?? "")) continue;
			const quoted = m[1] ?? m[2];
			let path: string;
			let raw: string;
			if (quoted !== undefined) {
				path = quoted.trim();
				raw = m[0];
			} else {
				const body = m[3] ?? "";
				// 带命名空间的（`@s:`、`@m:` …）与 URL 不是文件
				if (/^[a-z]+:/i.test(body)) continue;
				path = body.replace(FILE_TRAILING, "");
				raw = `@${path}`;
			}
			if (
				!path ||
				path.includes("://") ||
				!(path.includes("/") || /\.[A-Za-z][A-Za-z0-9]{0,7}$/.test(path))
			)
				continue;
			const dir = path.endsWith("/");
			const base = path.replace(/\/+$/, "").split("/").at(-1) || path;
			add(m.index, raw, "file", {
				glyph: dir ? GLYPH.folder : GLYPH.mentionFile,
				label: dir ? `${base}/` : base,
				tone: "mention",
				category: "files",
				title: path,
			});
		}
	if (text.includes("[Image #"))
		for (const m of text.matchAll(IMAGE_RE))
			add(m.index, m[0], "image", {
				glyph: GLYPH.image,
				label: `#${m[1]}`,
				tone: "image",
			});
	if (text.includes("[Attachment #"))
		for (const m of text.matchAll(ATTACHMENT_RE))
			add(m.index, m[0], "attachment", {
				glyph: fileGlyph(m[2] ?? ""),
				label: `#${m[1]}`,
				tone: "file",
				title: m[2],
			});

	out.sort((a, b) => a.from - b.from || b.to - a.to);
	let count = 0;
	for (const tok of out) {
		const prev = out[count - 1];
		if (!prev || tok.from >= prev.to) out[count++] = tok;
	}
	out.length = count;
	return out;
}

/** 渲染片段：Markdown 片段（按原子范围切开）或一个原子。 */
export type UserPiece =
	| { token: UserToken }
	| { text: string; from: number; seg: UserMdSegment };

/**
 * 一段正文的渲染片段：Markdown 片段按原子范围切开，原子范围里的字符换成一个原子（跨片段的原子只在起点出一次）。
 * 用户气泡与排队条共用。
 */
export function userPieces(
	text: string,
	hints?: UserTokenHints,
	env?: UserTokenEnv,
): UserPiece[] {
	const tokens = userTokens(text, hints, env);
	const out: UserPiece[] = [];
	let at = 0;
	let ti = 0;
	for (const seg of userMarkdown(text)) {
		const end = at + seg.text.length;
		let pos = at;
		while (pos < end) {
			const tok = tokens[ti];
			if (tok && tok.to <= pos) {
				ti++;
				continue;
			}
			if (tok && tok.from <= pos) {
				if (tok.from === pos) out.push({ token: tok });
				pos = Math.min(end, tok.to);
				continue;
			}
			const stop = tok ? Math.min(end, tok.from) : end;
			out.push({ text: text.slice(pos, stop), from: pos, seg });
			pos = stop;
		}
		at = end;
	}
	return out;
}

export type UserBlock =
	| { kind: "text"; text: string }
	| {
			kind: "att";
			/** `<ATT id="N">` 的编号 */
			id: string;
			body: string;
			/** 整块原文（含首尾标记） */
			raw: string;
	  };

const ATT_RE = /<ATT id="([1-9]\d*)">\n([\s\S]*?)\n<\/ATT>/g;

/** 按 `<ATT>` 块切开：块外是正文，块内是包成块的粘贴。 */
export function splitAttBlocks(text: string): UserBlock[] {
	if (!text.includes("<ATT id=")) return [{ kind: "text", text }];
	const out: UserBlock[] = [];
	let at = 0;
	for (const m of text.matchAll(ATT_RE)) {
		if (m.index > at) out.push({ kind: "text", text: text.slice(at, m.index) });
		out.push({ kind: "att", id: m[1] ?? "", body: m[2] ?? "", raw: m[0] });
		at = m.index + m[0].length;
	}
	if (at < text.length) out.push({ kind: "text", text: text.slice(at) });
	return out;
}

/** Core `RichText` 的一部分（只读需要的字段；其它种类按 Core 的纯文本复制处理）。 */
type RichPart = string | { type?: unknown; [key: string]: unknown };

const str = (v: unknown): string => (typeof v === "string" ? v : "");
const num = (v: unknown): number | undefined =>
	typeof v === "number" && Number.isFinite(v) ? v : undefined;

/**
 * user 消息的原文：有 `richText` 时由它还原（密钥 → `@s:<id>` 或 `$$…$$`、包成块的粘贴 → `<ATT>`、模型 → `^selector`、
 * 提及 → URL），并给出显示提示；没有时就是 `fallback`（`content` 的文本）。
 */
export function userSource(
	richText: unknown,
	fallback: string,
): { text: string; hints?: UserTokenHints } {
	if (!Array.isArray(richText)) return { text: fallback };
	const secrets = new Map<string, { n?: number; ephemeral?: boolean }>();
	const refs = new Set<string>();
	const models = new Map<string, string>();
	const mentions = new Map<string, string>();
	const walk = (value: unknown): string => {
		if (Array.isArray(value)) return value.map(walk).join("");
		if (typeof value === "string") return value;
		if (!value || typeof value !== "object") return "";
		const p = value as Exclude<RichPart, string>;
		switch (p.type) {
			case "md":
				return str(p.data);
			case "secret": {
				const id = str(p.id);
				if (id) {
					secrets.set(id, {
						n: num(p.n),
						ephemeral: p.ephemeral === true,
					});
					return `@s:${id}`;
				}
				const ref = str(p.ref);
				if (!ref) return "";
				refs.add(`$$${ref}$$`);
				return `$$${ref}$$`;
			}
			case "image": {
				const n = num(p.ref) ?? num(p.n);
				return n ? `[Image #${n}]` : "";
			}
			case "paste": {
				const content = walk(p.content);
				const n = num(p.ref) ?? num(p.n);
				return p.wrapped === true && n
					? `<ATT id="${n}">\n${content}\n</ATT>`
					: content;
			}
			case "model": {
				const selector = str(p.selector);
				if (!selector) return "";
				if (str(p.name)) models.set(selector, str(p.name));
				return `^${selector}`;
			}
			case "skill":
				return `/skill:${str(p.name)}`;
			case "mention": {
				const url = str(p.url);
				if (url && str(p.label)) mentions.set(url, str(p.label));
				return url;
			}
			default:
				return "";
		}
	};
	return {
		text: walk(richText),
		hints: { secrets, refs, models, mentions },
	};
}
