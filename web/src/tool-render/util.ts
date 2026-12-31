/**
 * Pure helpers shared by tool renderers. Host-agnostic; no DOM beyond
 * `globalThis` feature probes, no host package imports.
 */
import { normalizeLanguage } from "../lib/highlight";
import type {
	ToolResultAudio,
	ToolResultImage,
	ToolResultLike,
	ToolResultVideo,
} from "./types";

export function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** String passthrough; anything else (including null/undefined) → null. */
export function str(value: unknown): string | null {
	return typeof value === "string" ? value : null;
}

/** A trailing `:chunk` that reads as a selector: line ranges, `raw`, `conflicts`. */
const SEL_CHUNK_RE = /^(raw|conflicts|\d+(?:[-+]\d*)?(?:,\d+(?:[-+]\d*)?)*)$/i;

/** 音视频的扩展名（同 Core `utils/video.ts`、`utils/audio-preview.ts`）：选择器是帧号或时间，不是行号。 */
const MEDIA_EXT =
	"mp4|mov|mkv|webm|m4v|avi|wmv|mp3|wav|m4a|ogg|opus|flac|aac|aiff?|wma";
const MEDIA_PATH_RE = new RegExp(`\\.(?:${MEDIA_EXT})$`, "i");
/** `clip.mp4:412`（帧）、`clip.mp4:1:05`、`clip.mp4:90s-2m`。 */
const MEDIA_SEL_RE = new RegExp(
	`^(.+\\.(?:${MEDIA_EXT})):((?:f|frame)?[\\dhms.:]+(?:-[\\dhms.:]+)?)$`,
	"i",
);
/** `talk.mp3:transcript`、`talk.mp3:1:30-2:30:transcript`；网址可以没有扩展名。 */
const TRANSCRIPT_SEL_RE = /^(.+?):((?:[\dhms.:]+-[\dhms.:]+:)?transcript)$/i;

export const isMediaPath = (path: string): boolean => MEDIA_PATH_RE.test(path);

/** Split a `path:sel` argument (handles compound `:50-100:raw` selectors). */
export function splitPathSel(rawPath: string): {
	path: string;
	sel: string | null;
} {
	const media = TRANSCRIPT_SEL_RE.exec(rawPath) ?? MEDIA_SEL_RE.exec(rawPath);
	if (media) return { path: media[1] ?? "", sel: media[2] ?? null };
	let path = rawPath;
	const chunks: string[] = [];
	for (let i = 0; i < 2; i++) {
		const idx = path.lastIndexOf(":");
		if (idx <= 0 || !SEL_CHUNK_RE.test(path.slice(idx + 1))) break;
		chunks.unshift(path.slice(idx + 1));
		path = path.slice(0, idx);
	}
	return { path, sel: chunks.length > 0 ? chunks.join(":") : null };
}

/**
 * 工具调用的「主体」（右键菜单的复制命令 / 复制路径、在文件面板打开）：bash 取命令，带路径参数的取路径
 * （`read` 的 `path:选择器` 去掉选择器）；其余为 null。
 */
export function toolSubject(
	name: string,
	args: unknown,
): { kind: "command" | "path"; text: string } | null {
	if (!isRecord(args)) return null;
	const command = str(args.command);
	if (name === "bash" && command) return { kind: "command", text: command };
	const raw = str(args.path) ?? str(args.file_path);
	if (!raw) return null;
	const path = name === "read" ? splitPathSel(raw).path : raw;
	return path ? { kind: "path", text: path } : null;
}

export function num(value: unknown): number | null {
	return typeof value === "number" && Number.isFinite(value) ? value : null;
}

/** Coerce unknown to a display string ("" for null/undefined). */
export function display(value: unknown): string {
	if (value == null) return "";
	if (typeof value === "string") return value;
	if (typeof value === "number" || typeof value === "boolean")
		return String(value);
	try {
		return JSON.stringify(value) ?? "";
	} catch {
		return String(value);
	}
}

/** Replace `/Users/<x>` / `/home/<x>` prefix with `~` for display. */
export function shortenPath(p: string): string {
	for (const prefix of ["/Users/", "/home/"]) {
		if (p.startsWith(prefix)) {
			const rest = p.slice(prefix.length);
			const slash = rest.indexOf("/");
			return slash < 0 ? "~" : `~${rest.slice(slash)}`;
		}
	}
	return p;
}

/**
 * Search scope for display: the current `path` argument (else the legacy
 * `paths`), normalized from a single string, a JSON-encoded string array
 * (`'["a.ts","b.ts"]'`), or an actual array into a flat `string[]`. Mirrors the
 * coding-agent `toPathList` so web cards render the same scope the tool searched.
 */
export function scopePaths(args: Record<string, unknown>): string[] {
	const raw = args.path ?? args.paths;
	if (typeof raw === "string") {
		const trimmed = raw.trim();
		if (trimmed.startsWith("[") && trimmed.endsWith("]")) {
			try {
				const parsed: unknown = JSON.parse(trimmed);
				if (
					Array.isArray(parsed) &&
					parsed.every((p): p is string => typeof p === "string")
				) {
					return parsed;
				}
			} catch {
				// Not valid JSON — treat the whole string as one path.
			}
		}
		return [raw];
	}
	if (Array.isArray(raw))
		return raw.filter((p): p is string => typeof p === "string");
	return [];
}

export function truncate(s: string, maxLen = 100): string {
	return s.length <= maxLen ? s : `${s.slice(0, maxLen)}…`;
}

/** Collapse all whitespace runs to single spaces (for one-line summaries). */
export function normalizeWs(s: string): string {
	return s.replace(/\s+/g, " ").trim();
}

export function replaceTabs(s: string): string {
	return s.replace(/\t/g, "   ");
}

/**
 * 运行中的已用时长（头部计时、等待时长）：一分钟内 `8s`，之后时钟式 `1:05`、`1:02:03`。
 * 每秒走动的读数用时钟式，宽度稳定、不在单位之间跳动。
 */
export function formatElapsed(ms: number): string {
	const total = Math.max(0, Math.floor(ms / 1000));
	if (total < 60) return `${total}s`;
	const s = total % 60;
	const m = Math.floor(total / 60) % 60;
	const h = Math.floor(total / 3600);
	const ss = String(s).padStart(2, "0");
	return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
}

/** 网址的主机名（去掉 `www.`）；不是合法网址时为空串。 */
export function hostOf(url: string): string {
	try {
		return new URL(url).hostname.replace(/^www\./, "");
	} catch {
		return "";
	}
}

/** 地址的路径段，按搜索结果页的习惯写成 `a › b › c`（最多三段，再多以 `…` 收尾）。 */
export function crumbsOf(url: string): string {
	let path: string;
	try {
		path = new URL(url).pathname;
	} catch {
		return "";
	}
	const segs = path
		.split("/")
		.filter(Boolean)
		.map((s) => {
			try {
				return decodeURIComponent(s);
			} catch {
				return s;
			}
		});
	if (segs.length > 3) return `${segs.slice(0, 3).join(" › ")} › …`;
	return segs.join(" › ");
}

// Control Sequence Introducer + OSC escapes.
const ANSI_RE = /\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))/g;

export function stripAnsi(s: string): string {
	return s.replace(ANSI_RE, "");
}

/** 没有（或不靠）扩展名识别的文件名。 */
const BASENAME_TO_LANG: Record<string, string> = {
	dockerfile: "dockerfile",
	containerfile: "dockerfile",
	makefile: "makefile",
	gnumakefile: "makefile",
	"cmakelists.txt": "cmake",
	".bashrc": "bash",
	".bash_profile": "bash",
	".profile": "bash",
	".zshrc": "bash",
	".envrc": "bash",
	pkgbuild: "bash",
	".env": "properties",
	".gitconfig": "ini",
	".editorconfig": "ini",
	gemfile: "ruby",
	rakefile: "ruby",
	"go.mod": "go",
	"nginx.conf": "nginx",
	"flake.lock": "json",
};

/** 由文件路径推断 highlight.js 语言（扩展名经 `normalizeLanguage` 的别名表归一）；未知返回 null。 */
export function languageFromPath(filePath: string): string | null {
	const base = (filePath.split("/").pop() ?? "").toLowerCase();
	if (Object.hasOwn(BASENAME_TO_LANG, base))
		return BASENAME_TO_LANG[base] ?? null;
	if (base.startsWith("dockerfile.")) return "dockerfile";
	if (base.startsWith(".env.")) return "properties";
	const dot = base.lastIndexOf(".");
	return dot > 0 ? normalizeLanguage(base.slice(dot + 1)) : null;
}

/** 路径末尾的读取选择器（`:50-100`、`:raw`）不属于文件名。 */
const SEL_SUFFIX_RE = /:(?:\d[\d,+-]*|raw|conflicts)$/i;

/**
 * 一组路径共同的高亮语言（`;` 分隔的多路径逐个算）；任一路径认不出语言或语言不一时为 null：
 * 混合语言的搜索输出不高亮。
 */
export function sharedLanguage(paths: readonly string[]): string | null {
	let lang: string | null = null;
	for (const entry of paths) {
		for (const part of entry.split(";")) {
			const p = part.trim().replace(SEL_SUFFIX_RE, "");
			if (!p) continue;
			const l = languageFromPath(p);
			if (l === null || (lang !== null && l !== lang)) return null;
			lang = l;
		}
	}
	return lang;
}

/** 搜索结果命中的文件：`details.files`，否则 `details.fileMatches[].path`。 */
export function resultFiles(result: ToolResultLike | undefined): string[] {
	const details = detailsRecord(result);
	if (!details) return [];
	const files: string[] = [];
	if (Array.isArray(details.files)) {
		for (const f of details.files) if (typeof f === "string") files.push(f);
	}
	if (files.length === 0 && Array.isArray(details.fileMatches)) {
		for (const m of details.fileMatches) {
			const p = isRecord(m) ? str(m.path) : null;
			if (p) files.push(p);
		}
	}
	return files;
}

const ASK_INTERRUPTED = "Ask interrupted by message";

/** 提问（`ask`）得到了主人的回答：至少一题有内容。点了「不回答」或超时时带回的是预选的默认值，不算。 */
export function askAnswered(result: ToolResultLike | undefined): boolean {
	const details = isRecord(result?.details) ? result.details : undefined;
	const answers = details?.answers;
	return (
		result?.isError !== true &&
		details?.timedOut !== true &&
		Array.isArray(answers) &&
		answers.some((a) => isRecord(a) && !!a.answer)
	);
}

/**
 * 提问（`ask`）是不是被一条消息结束的，是谁的：`owner` 主人改用消息回答；`message` 别的线程、协调者等自动消息先到，主人没来得及
 * 回答。来源由宿主按紧跟着的消息补（`state/transcript.ts` 的 `markAskEnded`），消息还没到时按 `owner`。不是这种情况为 null。
 */
export function askEndedBy(
	result: ToolResultLike | undefined,
): "owner" | "message" | null {
	if (
		result?.isError !== true ||
		!resultTextOf(result).startsWith(ASK_INTERRUPTED)
	)
		return null;
	return isRecord(result.details) && result.details.orynAskEnded === "message"
		? "message"
		: "owner";
}

/**
 * 出错的结果其实是调用被停下（主人按了中断、插话打断了这一批）：不是命令自己失败。Core 有标记的按标记认
 * （`__interrupted`、合成结果的 `source`），直接抛错的没有标记，按它写的正文认（`ToolAbortError` 的默认文案、
 * `[aborted]` / `[cancelled]` 标记、还没开始就停下）。
 */
export function isAbortedResult(result: ToolResultLike | undefined): boolean {
	const d = result?.details;
	// 宿主按「这一批之后回合就以中断结束」补的标记（`state/transcript.ts` 的 `markStoppedResults`）
	if (isRecord(d) && d.orynStopped === true) return true;
	if (result?.isError !== true) return false;
	if (
		isRecord(d) &&
		(d.__interrupted === true ||
			d.source === "assistant_stop_aborted" ||
			d.source === "interrupt_skipped")
	)
		return true;
	if (askEndedBy(result) === "message") return true;
	const text = resultTextOf(result).trim();
	return (
		text === "Ask input was cancelled" ||
		text === "Ask tool was cancelled by the user" ||
		text.endsWith("[aborted]") ||
		text.startsWith("[cancelled]") ||
		text === "Operation aborted" ||
		text.startsWith("Tool was not executed because the run was aborted")
	);
}

/** Joined text blocks of a tool result ("" when absent). */
export function resultTextOf(result: ToolResultLike | undefined): string {
	if (!result) return "";
	const parts: string[] = [];
	for (const block of result.content) {
		if (
			block.type === "text" &&
			typeof (block as { text?: unknown }).text === "string"
		) {
			parts.push((block as { text: string }).text);
		}
	}
	return parts.join("\n");
}

export function isResultImage(block: unknown): block is ToolResultImage {
	return (
		isRecord(block) &&
		block.type === "image" &&
		typeof block.data === "string" &&
		typeof block.mimeType === "string"
	);
}

export function resultImagesOf(
	result: ToolResultLike | undefined,
): ToolResultImage[] {
	return result?.content.filter(isResultImage) ?? [];
}

/** 只接受 POSIX 或 Windows 盘符绝对路径，排除外链、UNC 和混合双分隔符。 */
export function isLocalMediaPath(path: unknown): path is string {
	return typeof path === "string" && /^(?:\/|[A-Za-z]:[\\/])[^\\/]/.test(path);
}

export function hasEvalMediaPaths(details: unknown): boolean {
	return (
		isRecord(details) &&
		Array.isArray(details.mediaPaths) &&
		details.mediaPaths.some(isLocalMediaPath)
	);
}

/** 结果里的音频块（`data`、`mimeType` 为字符串的）。 */
export function resultAudiosOf(
	result: ToolResultLike | undefined,
): ToolResultAudio[] {
	if (!result) return [];
	const out: ToolResultAudio[] = [];
	for (const block of result.content) {
		const a = block as Partial<ToolResultAudio>;
		if (
			block.type === "audio" &&
			typeof a.data === "string" &&
			typeof a.mimeType === "string"
		)
			out.push(a as ToolResultAudio);
	}
	return out;
}

/** 结果里的视频引用块（`videoId`、`sourcePath` 为字符串的）。 */
export function resultVideosOf(
	result: ToolResultLike | undefined,
): ToolResultVideo[] {
	if (!result) return [];
	const out: ToolResultVideo[] = [];
	for (const block of result.content) {
		const v = block as Partial<ToolResultVideo>;
		if (
			block.type === "video" &&
			typeof v.videoId === "string" &&
			typeof v.sourcePath === "string"
		)
			out.push(v as ToolResultVideo);
	}
	return out;
}

/** `result.details` when it is a plain object; renderers narrow field-by-field. */
export function detailsRecord(
	result: ToolResultLike | undefined,
): Record<string, unknown> | null {
	return result && isRecord(result.details) ? result.details : null;
}

/** Compact one-line JSON digest of arbitrary args (generic summary fallback). */
export function argsDigest(args: unknown, maxLen = 96): string {
	if (args == null) return "";
	if (isRecord(args) && Object.keys(args).length === 0) return "";
	return truncate(normalizeWs(display(args)), maxLen);
}
