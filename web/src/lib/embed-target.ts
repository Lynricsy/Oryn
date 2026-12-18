/**
 * M51「Agent 输出里的内嵌与引用」的目标规则（`docs/plan-m51.md` 契约 1）：助手正文里链接 / 图片的目标分成
 * 本地路径、http(s)、`oryn://` 控制面对象、Core 内部地址（同 `@` 提及）与其它；媒体按扩展名认。
 * 与 Go 侧 `internal/embedref` 同一套规则，两边须一致：
 *
 * - 目标字符串是 CommonMark 链接目的地的值（mdast 节点的 `url`：已去掉 `<…>`、已处理反斜杠转义与字符引用），
 *   不是渲染出的 href（后者被 `normalizeUri` 百分号编码过）。`Entry.embeds[].target` 也是它，快照按它精确对号。
 * - 本地路径：绝对路径、`~` / `~/…`、`file://`（主机为空或 localhost、路径绝对，百分号解码），或相对路径（相对会话
 *   的工作目录）。非 file: 的目标不做百分号解码；`?query` 与 `#fragment` 不算路径。
 * - 媒体扩展名（不区分大小写）：图片 png jpg jpeg gif webp avif svg；视频 mp4 m4v webm mov ogv；
 *   音频 mp3 wav ogg oga opus flac m4a aac。
 * - `oryn://<kind>/<id>`：kind 只认白名单；`thread/self`、`project/current` 是别名；`artifact` 可带 `?v=<版本>`；
 *   `model` 的 id 是含 `/` 的 selector。kind 不认得或 id 不合法时为 null（按普通链接文字显示，不可点）。
 */

export type MediaKind = "image" | "video" | "audio";

export interface MediaType {
	kind: MediaKind;
	mime: string;
}

const MEDIA: Readonly<Record<string, MediaType>> = {
	png: { kind: "image", mime: "image/png" },
	jpg: { kind: "image", mime: "image/jpeg" },
	jpeg: { kind: "image", mime: "image/jpeg" },
	gif: { kind: "image", mime: "image/gif" },
	webp: { kind: "image", mime: "image/webp" },
	avif: { kind: "image", mime: "image/avif" },
	svg: { kind: "image", mime: "image/svg+xml" },
	mp4: { kind: "video", mime: "video/mp4" },
	m4v: { kind: "video", mime: "video/mp4" },
	webm: { kind: "video", mime: "video/webm" },
	mov: { kind: "video", mime: "video/quicktime" },
	ogv: { kind: "video", mime: "video/ogg" },
	mp3: { kind: "audio", mime: "audio/mpeg" },
	wav: { kind: "audio", mime: "audio/wav" },
	ogg: { kind: "audio", mime: "audio/ogg" },
	oga: { kind: "audio", mime: "audio/ogg" },
	opus: { kind: "audio", mime: "audio/opus" },
	flac: { kind: "audio", mime: "audio/flac" },
	m4a: { kind: "audio", mime: "audio/mp4" },
	aac: { kind: "audio", mime: "audio/aac" },
};

/** 白名单媒体 MIME → 大类；普通文件等不在白名单里的类型返回 null。 */
export function mediaKindOfMime(mime: string): MediaKind | null {
	for (const m of Object.values(MEDIA)) if (m.mime === mime) return m.kind;
	return null;
}

/** 路径（不含 query / fragment）按扩展名的媒体类型；不是白名单媒体时 null。 */
export function mediaOf(path: string): MediaType | null {
	const base = path.slice(path.lastIndexOf("/") + 1);
	const dot = base.lastIndexOf(".");
	if (dot < 0) return null;
	const ext = base.slice(dot + 1).toLowerCase();
	// 只认表里自己的键：`__proto__` 这类扩展名不能读到原型上的东西
	return Object.hasOwn(MEDIA, ext) ? (MEDIA[ext] ?? null) : null;
}

/** 路径的最后一段（文件名）；路径以 `/` 结尾时取前一段。 */
export function fileNameOf(path: string): string {
	const trimmed = path.replace(/\/+$/, "");
	return trimmed.slice(trimmed.lastIndexOf("/") + 1) || path;
}

export const ORYN_KINDS = [
	"thread",
	"artifact",
	"secret",
	"project",
	"box",
	"item",
	"model",
] as const;

export type OrynKind = (typeof ORYN_KINDS)[number];

export interface OrynRef {
	kind: OrynKind;
	/** 规范前的 id（别名 `self` / `current` 原样） */
	id: string;
	/** `artifact/<id>?v=N` 的版本 */
	version?: number;
	/** 请求 `refs/resolve` 时用的原文 */
	ref: string;
}

const ID_RE: Readonly<Record<OrynKind, RegExp>> = {
	thread: /^(?:self|T-[0-9A-Za-z][0-9A-Za-z-]*)$/,
	artifact: /^art_[0-9A-Za-z]+$/,
	secret: /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/,
	project: /^(?:current|prj_[0-9A-Za-z]+)$/,
	box: /^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/,
	item: /^[1-9]\d{0,9}$/,
	// provider/id[:级别]；id 本身可含 `/`（openrouter/anthropic/claude-…）
	model: /^[A-Za-z0-9][\w.-]*\/[\w.@-]+(?:\/[\w.@-]+)*(?::[\w.-]+)*$/,
};

/** 解析 `oryn://<kind>/<id>[?v=N]`；不是 `oryn://`、kind 不认得或 id 不合法时 null。 */
export function parseOrynRef(raw: string): OrynRef | null {
	const m = /^oryn:\/\/([a-z]+)\/([^?#\s]+)(?:\?v=([1-9]\d{0,8}))?$/.exec(raw);
	if (!m) return null;
	const kind = m[1] as OrynKind;
	const id = m[2] ?? "";
	if (!(ORYN_KINDS as readonly string[]).includes(kind)) return null;
	if (!ID_RE[kind].test(id)) return null;
	if (m[3] !== undefined && kind !== "artifact") return null;
	return {
		kind,
		id,
		...(m[3] !== undefined ? { version: Number(m[3]) } : {}),
		ref: raw,
	};
}

/** Core 内部地址的 scheme（同 `@` 提及，`lib/user-tokens` 的 `MENTION_URL_RE`）。 */
export const CORE_SCHEMES = [
	"agent",
	"issue",
	"pr",
	"session",
	"git",
	"mcp",
	"ssh",
] as const;

/** sanitize 与 urlTransform 额外放行的 scheme（href）；src 只额外放行 `file`。 */
export const EMBED_HREF_SCHEMES = ["oryn", ...CORE_SCHEMES, "file"] as const;

export type EmbedTarget =
	| {
			kind: "local";
			/** 去掉 query / fragment（file: 已解码）的路径；相对路径原样（由 `resolveLocalPath` 按工作目录解析） */
			path: string;
			name: string;
			media: MediaType | null;
	  }
	| { kind: "http"; url: string; media: MediaType | null }
	| { kind: "oryn"; ref: OrynRef | null }
	| { kind: "core"; url: string }
	| { kind: "other" };

const SCHEME_RE = /^([A-Za-z][A-Za-z0-9+.-]*):/;

/** file: URL 的路径（百分号解码）；主机不是空或 localhost、路径不是绝对路径、解码失败时 null。 */
function filePath(target: string): string | null {
	const m = /^file:\/\/([^/?#]*)(\/[^?#]*)?/i.exec(target);
	if (!m) return null;
	const host = (m[1] ?? "").toLowerCase();
	if (host !== "" && host !== "localhost") return null;
	const raw = m[2];
	if (!raw) return null;
	try {
		const p = decodeURIComponent(raw);
		return p.includes("\0") ? null : p;
	} catch {
		return null;
	}
}

/** 目标分类（契约 1）。空目标、锚点（`#…`）、只有查询（`?…`）与协议相对地址（`//…`）都是其它。 */
export function classifyTarget(target: string): EmbedTarget {
	const t = target.trim();
	if (!t || t.includes("\0")) return { kind: "other" };
	const scheme = SCHEME_RE.exec(t)?.[1]?.toLowerCase();
	if (scheme !== undefined) {
		if (scheme === "http" || scheme === "https") {
			const path = t.replace(/[?#].*$/, "").replace(/^[a-z]+:\/\/[^/]*/i, "");
			return { kind: "http", url: t, media: mediaOf(path) };
		}
		if (scheme === "file") {
			const p = filePath(t);
			return p
				? { kind: "local", path: p, name: fileNameOf(p), media: mediaOf(p) }
				: { kind: "other" };
		}
		if (scheme === "oryn") return { kind: "oryn", ref: parseOrynRef(t) };
		if ((CORE_SCHEMES as readonly string[]).includes(scheme))
			return { kind: "core", url: t };
		return { kind: "other" };
	}
	if (t.startsWith("#") || t.startsWith("?") || t.startsWith("//"))
		return { kind: "other" };
	// 主线文件库引用按完整文件名匹配，文件名可以带 # 或 ?。
	const path = t.startsWith("~/library/") ? t : t.replace(/[?#].*$/, "");
	if (!path) return { kind: "other" };
	return { kind: "local", path, name: fileNameOf(path), media: mediaOf(path) };
}

/** POSIX 路径规整：去掉 `.`、空段，`..` 回退（绝对路径不越过根）。 */
export function normalizePath(path: string): string {
	const abs = path.startsWith("/");
	const out: string[] = [];
	for (const seg of path.split("/")) {
		if (!seg || seg === ".") continue;
		if (seg === "..") {
			if (out.length > 0 && out[out.length - 1] !== "..") out.pop();
			else if (!abs) out.push("..");
		} else out.push(seg);
	}
	const joined = out.join("/");
	return abs ? `/${joined}` : joined || ".";
}

/**
 * 本地路径的解析：绝对路径规整；`~` / `~/…` 原样（orbd 认 `~/…`，按 orb 的 home 展开）；相对路径接在 `cwd`
 * （会话的工作目录）之后。相对路径而 `cwd` 不是绝对路径时 null（还不知道基准）。
 */
export function resolveLocalPath(path: string, cwd?: string): string | null {
	if (path === "~") return "~/";
	if (path.startsWith("~/")) return `~/${normalizePath(path.slice(2))}`;
	if (path.startsWith("/")) return normalizePath(path);
	if (!cwd?.startsWith("/")) return null;
	return normalizePath(`${cwd}/${path}`);
}

/** `$$IMG1$$` 等回指用户消息原子的令牌（同 Core `atoms/wire-reference.ts`）。 */
export type AtomKind = "IMG" | "VID" | "ATT" | "MDL" | "SEC";

export const ATOM_TOKEN_RE = /\$\$(IMG|VID|ATT|MDL|SEC)([1-9][0-9]*)\$\$/g;

/** `IMG1` → `{kind: "IMG", n: 1}`；不是令牌名时 null。 */
export function parseAtomName(
	name: string,
): { kind: AtomKind; n: number } | null {
	const m = /^(IMG|VID|ATT|MDL|SEC)([1-9][0-9]*)$/.exec(name);
	if (!m) return null;
	const n = Number(m[2]);
	return Number.isSafeInteger(n) ? { kind: m[1] as AtomKind, n } : null;
}

/**
 * 流式中途藏起 `$$` 令牌未闭合的尾巴（同 Core `stripPendingSecretPlaceholderSuffix`）：末尾的 `$`、`$$`、`$$I`、
 * `$$IMG1`、`$$ABC_DEF:` 等先不显示，等下一个增量补齐。末尾的 `$$` 是闭合前面一个 `$$`（完整令牌或公式）时不藏：
 * 它之前的 `$$` 是奇数个。
 */
export function stripPendingTokenSuffix(text: string): string {
	const m = /(?:\$\$(?:[A-Z0-9]+_)?[A-Z0-9]*(?::[ULCM]?)?|\$)$/.exec(text);
	if (!m) return text;
	const before = text.slice(0, m.index);
	if (m[0] === "$$" && before.split("$$").length % 2 === 0) return text;
	return before;
}
