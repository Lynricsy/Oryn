/**
 * 改动面板的私有评审草稿（T04 行级评论、T14「已看」）：只存在本机 localStorage，不跨设备、不上传服务器，
 * 也绝不发到 GitHub。草稿按「线程 + 仓库 + 比较范围 + 基线 / 提交」隔离，键见 `reviewKey`。
 *
 * - `fileSeen[path]`：标为已看时该文件的内容标识（`SeenMark`）。有 `contentVersion`（git blob ID）时只按它判断：
 *   前后两次都有且相等才算未变，任一缺失都当作变了。拿不到版本的文件（删除、读取失败、过大）只在本次会话的内存里
 *   记已看（`temp`，不写 localStorage），以完整文本 patch 的哈希校验；连 patch 都没有的在前台刷新时作废。
 *   旧数据只有 diff 哈希：文本文件继续按哈希校验（版本一致时升级为版本记录），二进制 / 过大 / 空 patch 的旧记录读入时作废。
 * - 评论锚在某一侧（old / new）的某一行，带该行上下各 2 行原文（`quote`）；diff 刷新后按 `quote`
 *   在同一侧重新定位（`locateQuote`）：相邻行变了但这一行没变的跟着走，找不到、或有几处分不清是哪处的标 `stale`。引用原文按写评论时 diff 的上下文行数（`context`）取，
 *   重新定位也按同样的行数比对：之后展开上下文或回到缺省行数，都不会把评论误判为过期。
 * - 「交给 agent」把各视图里未处理、未交付过的评论按仓库、文件汇总成一条消息放进输入框（不自动发送），并记下 `sentAt`。
 *   已过期或这次没能核对位置的也一并交付，写明原来的行号、原文和「该位置可能已变化」，不写成当前行号。
 * - 评论的新增、修改、删除没写进 localStorage 就整个撤回并告诉调用方，不留下看着已保存、刷新就没了的评论。
 *
 * 读取走模块内缓存（首次读时从 localStorage 取），写入同时落盘并递增版本号通知订阅者。
 */
import { useMemo } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { type ChangeScope, DIFF_CONTEXT } from "../components/changes/git";
import i18n from "../i18n";
import { insertIntoComposer } from "./composer-drafts";

export type ReviewSide = "old" | "new";
export type ReviewStatus = "open" | "done" | "stale";

/** 写下（或上次定位到）时引用的情况。 */
export interface QuoteAnchor {
	/** 评论的那一行是 `quote` 里的第几行（从 0 起）；diff 边缘的引用不足 5 行 */
	at: number;
	/** 这一侧有几处与引用完全相同（含自己） */
	quotes: number;
	/** 自己是其中从上往下第几处（从 0 起） */
	nth: number;
	/** 这一侧有几行与评论的那一行相同（含自己） */
	lines: number;
}

export interface ReviewComment {
	id: string;
	/** 仓库内的相对路径 */
	path: string;
	side: ReviewSide;
	/** 该侧的行号（删除侧为旧行号，新增 / 上下文为新行号或旧行号，取决于 side） */
	line: number;
	/** 该行及上下各 2 行原文（只含该侧出现在 diff 里的行），换行分隔 */
	quote: string;
	/** 重新定位用；旧数据没有 */
	anchor?: QuoteAnchor;
	/** 写评论时 diff 的上下文行数；缺省 = `DIFF_CONTEXT`（只在展开过时记） */
	context?: number;
	body: string;
	status: ReviewStatus;
	createdAt: number;
	/** 最近一次「交给 agent」的时间；修改正文后清除 */
	sentAt?: number;
}

/**
 * 一次拿到的文件内容标识：`v` = 服务端的 `contentVersion`；`h` = 完整文本 patch 的哈希
 * （二进制、过大、patch 被截断时没有：截断的 patch 不覆盖全部内容）。
 */
export interface FileFingerprint {
	v?: string;
	h?: string;
}

/** 「已看」记录：有 `v` 时只按版本判断；否则按 `h`。`temp` = 拿不到版本，只在本次会话内存里有效。 */
export interface SeenMark extends FileFingerprint {
	temp?: true;
}

export interface ReviewDraft {
	fileSeen: Record<string, SeenMark>;
	comments: ReviewComment[];
}

/** 一个评审视图：线程 + 仓库（关联仓库挂载名或目录）+ 比较范围 + 基线。 */
export interface ReviewView {
	threadId: string;
	/** 关联仓库挂载名；有它时不看 root */
	mount?: string;
	/** 改动面板选定的仓库目录；缺省 = 线程工作目录 */
	root?: string;
	scope: ChangeScope;
	/** 手动指定的基线分支；缺省 / 空 = 服务端推定 */
	base?: string;
}

/** diff 里某一侧的一行：行号与去掉 `+` / `-` / 空格前缀后的原文。 */
export interface SideLine {
	line: number;
	text: string;
}

/** 一份 diff 两侧出现的行。 */
export type ReviewSides = Record<ReviewSide, readonly SideLine[]>;
/** 按上下文行数取两侧的行；这份 diff 覆盖不到那么多行时为 null。 */
export type ReviewSidesAt = (context: number) => ReviewSides | null;

const PREFIX = "oryn.review.";
const QUOTE_AROUND = 2;
const EMPTY: ReviewDraft = Object.freeze({
	fileSeen: Object.freeze({}) as Record<string, SeenMark>,
	comments: Object.freeze([]) as unknown as ReviewComment[],
});

// ---------------------------------------------------------------- 键

/** 仓库段：关联仓库 `m:<mount>`，否则 `r:<去掉末尾 / 的 root>`（root 为空时 `r:.`）。 */
export function reviewRepo({
	mount,
	root,
}: Pick<ReviewView, "mount" | "root">): string {
	if (mount) return `m:${mount}`;
	if (!root) return "r:.";
	return `r:${root.replace(/\/+$/, "") || "/"}`;
}

/**
 * 结构化编码的存储键（JSON 数组，路径或分支名里的点号不会互相碰撞）：
 * `[threadId, repo, scope, base ?? null, sha ?? null]`；commit 范围 base 恒为 null，其它范围 sha 恒为 null。
 */
export function reviewKey(view: ReviewView): string {
	const commit = view.scope.scope === "commit" ? view.scope.sha : null;
	const base = commit === null && view.base ? view.base : null;
	return (
		PREFIX +
		JSON.stringify([
			view.threadId,
			reviewRepo(view),
			view.scope.scope,
			base,
			commit,
		])
	);
}

/** `reviewKey` 的逆：取回视图；不是评审键时为 null。 */
export function parseReviewKey(key: string): ReviewView | null {
	if (!key.startsWith(PREFIX)) return null;
	let parts: unknown;
	try {
		parts = JSON.parse(key.slice(PREFIX.length));
	} catch {
		return null;
	}
	if (!Array.isArray(parts) || parts.length !== 5) return null;
	const [threadId, repo, scope, base, sha] = parts as unknown[];
	if (typeof threadId !== "string" || typeof repo !== "string") return null;
	const view: ReviewView = { threadId, scope: { scope: "all" } };
	if (repo.startsWith("m:")) view.mount = repo.slice(2);
	else if (repo.startsWith("r:")) {
		const root = repo.slice(2);
		if (root !== ".") view.root = root;
	} else return null;
	if (scope === "commit") {
		if (typeof sha !== "string") return null;
		view.scope = { scope: "commit", sha };
	} else if (scope === "all" || scope === "uncommitted") {
		view.scope = { scope };
		if (typeof base === "string") view.base = base;
	} else return null;
	return view;
}

// ---------------------------------------------------------------- 纯函数

/** diff 文本的哈希（cyrb53，非加密；只用来判断「内容变没变」）。 */
export function diffHash(text: string): string {
	let h1 = 0xdeadbeef;
	let h2 = 0x41c6ce57;
	for (let i = 0; i < text.length; i++) {
		const c = text.charCodeAt(i);
		h1 = Math.imul(h1 ^ c, 2654435761);
		h2 = Math.imul(h2 ^ c, 1597334677);
	}
	h1 =
		Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^
		Math.imul(h2 ^ (h2 >>> 13), 3266489909);
	h2 =
		Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^
		Math.imul(h1 ^ (h1 >>> 13), 3266489909);
	return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36);
}

/** 标为已看时记下的内容：有版本只记版本；没有版本的只在本次会话有效（`temp`）。 */
export function seenMarkOf(fp: FileFingerprint): SeenMark {
	if (fp.v !== undefined) return { v: fp.v };
	return fp.h !== undefined ? { h: fp.h, temp: true } : { temp: true };
}

/**
 * 已看记录对当前内容是否仍然成立：有版本的记录要求当前也有且相等；没有版本的（旧数据、`temp`）要求
 * 两边都有完整 patch 哈希且相等。任何一方缺少可比较的标识都当作内容变了。
 */
export function seenStillValid(mark: SeenMark, fp: FileFingerprint): boolean {
	if (mark.v !== undefined) return fp.v !== undefined && fp.v === mark.v;
	return mark.h !== undefined && fp.h !== undefined && fp.h === mark.h;
}

/**
 * 按当前内容更新一条已看记录：失效 → null；按哈希确认未变且当前有版本 → 升级为版本记录（可持久化）；否则原样。
 */
function nextSeenMark(mark: SeenMark, fp: FileFingerprint): SeenMark | null {
	if (!seenStillValid(mark, fp)) return null;
	return mark.v === undefined && fp.v !== undefined ? { v: fp.v } : mark;
}

/** `line` 及上下各 2 行（只取该侧出现在 diff 里的行）；`line` 本身不在时为 null。 */
export function quoteAround(
	lines: readonly SideLine[],
	line: number,
	byLine: ReadonlyMap<number, string> = new Map(
		lines.map((l) => [l.line, l.text]),
	),
): string | null {
	if (!byLine.has(line)) return null;
	const out: string[] = [];
	for (let n = line - QUOTE_AROUND; n <= line + QUOTE_AROUND; n++) {
		const text = byLine.get(n);
		if (text !== undefined) out.push(text);
	}
	return out.join("\n");
}

/** 有字母或数字的行才认得出是哪一行；空行、单独的括号到处都是。 */
const TELLING = /[\p{L}\p{N}]/u;

/** `line` 的引用与它在这一侧的唯一程度；`line` 不在时为 null。 */
export function quoteAnchor(
	lines: readonly SideLine[],
	line: number,
	byLine: ReadonlyMap<number, string> = new Map(
		lines.map((l) => [l.line, l.text]),
	),
): { quote: string; anchor: QuoteAnchor } | null {
	const quote = quoteAround(lines, line, byLine);
	if (quote === null) return null;
	const at = quoteOffset(byLine, line);
	const alike = lines.filter((l) => l.text === byLine.get(line));
	const same = alike.filter(
		(l) =>
			quoteAround(lines, l.line, byLine) === quote &&
			quoteOffset(byLine, l.line) === at,
	);
	const nth = same.findIndex((l) => l.line === line);
	return {
		quote,
		anchor: { at, quotes: same.length, nth, lines: alike.length },
	};
}

/** `line` 在它的引用（`quoteAround`）里是第几行。 */
function quoteOffset(
	byLine: ReadonlyMap<number, string>,
	line: number,
): number {
	let n = 0;
	for (let l = line - QUOTE_AROUND; l < line; l++) if (byLine.has(l)) n++;
	return n;
}

/**
 * 在同一侧重新定位；认不准是哪一行时为 null，不取「最近的一处」。
 * - 引用原文整段还在：只有一处就是它；写评论时就有几处相同的，只在份数没变、原行号上仍是其中同一次序的那处时认。
 * - 整段不在了，但评论的那一行本身没变（相邻行被改）：要求它是唯一一处还对得上某行上下文的；
 *   上下文全变了时，只认写评论时与现在都只出现一次的行。比写评论时少了几处的，剩下的可能不是它。
 */
export function locateQuote(
	lines: readonly SideLine[],
	{
		quote,
		line: near,
		anchor,
	}: Pick<ReviewComment, "quote" | "line" | "anchor">,
): number | null {
	const byLine = new Map(lines.map((l) => [l.line, l.text]));
	const full = lines.filter(
		({ line }) =>
			quoteAround(lines, line, byLine) === quote &&
			(!anchor || quoteOffset(byLine, line) === anchor.at),
	);
	const here = full.findIndex((l) => l.line === near);
	if (full.length > 0) {
		if (
			here >= 0 &&
			(!anchor || (full.length === anchor.quotes && here === anchor.nth))
		)
			return near;
		const only = full.length === 1 && (!anchor || anchor.quotes === 1);
		return only ? (full[0]?.line ?? null) : null;
	}
	if (anchor && anchor.quotes > 1) return null;
	const quoted = quote.split("\n");
	// 旧数据没记位置：引用满 5 行时评论的是正中那行，不满时不知道是哪行
	const at =
		anchor?.at ??
		(quoted.length === 2 * QUOTE_AROUND + 1 ? QUOTE_AROUND : undefined);
	if (at === undefined) return null;
	const text = quoted[at];
	const alike = lines.filter((l) => l.text === text);
	if (alike.length < (anchor?.lines ?? 1)) return null;
	const kept = alike.filter(({ line }) =>
		quoted.some(
			(q, i) => i !== at && TELLING.test(q) && byLine.get(line + i - at) === q,
		),
	);
	if (kept.length === 1) return kept[0]?.line ?? null;
	const unique =
		kept.length === 0 &&
		alike.length === 1 &&
		anchor?.lines === 1 &&
		TELLING.test(text ?? "");
	return unique ? (alike[0]?.line ?? null) : null;
}

/**
 * 按某个文件当前的 diff 重新定位它的评论（已处理的、这份 diff 的上下文不够比对的不动）；没有任何变化时返回原数组。
 */
export function relocateComments(
	comments: ReviewComment[],
	path: string,
	sides: ReviewSides | ReviewSidesAt,
): ReviewComment[] {
	let changed = false;
	const next = comments.map((c): ReviewComment => {
		if (c.path !== path || c.status === "done") return c;
		const at =
			typeof sides === "function" ? sides(c.context ?? DIFF_CONTEXT) : sides;
		if (!at) return c;
		const line = locateQuote(at[c.side], c);
		// 相邻行变了时引用跟着更新：交付的原文与行号都是现在的
		const now = line === null ? null : quoteAnchor(at[c.side], line);
		if (line === null || !now) {
			if (c.status === "stale") return c;
			changed = true;
			return { ...c, status: "stale" };
		}
		if (
			line === c.line &&
			c.status === "open" &&
			now.quote === c.quote &&
			(!c.anchor ||
				(now.anchor.quotes === c.anchor.quotes &&
					now.anchor.lines === c.anchor.lines))
		)
			return c;
		const moved: ReviewComment = { ...c, ...now, line, status: "open" };
		changed = true;
		return moved;
	});
	return changed ? next : comments;
}

/** 能包住 `text` 的代码围栏（比其中最长的反引号串多一个，至少三个）。 */
export function quoteFence(text: string): string {
	const runs = text.match(/`{3,}/g) ?? [];
	const n = Math.max(3, ...runs.map((r) => r.length + 1));
	return "`".repeat(n);
}

/**
 * 仓库段的显示名：关联仓库用挂载名；手动选定了目录的写出目录（不同目录下的同名文件才分得清）；
 * 线程工作目录用「主仓库」。
 */
export function reviewRepoLabel({
	mount,
	root,
}: Pick<ReviewView, "mount" | "root">): string {
	if (mount) return mount;
	if (root) return i18n.t("review.repoDir", { root });
	return i18n.t("review.repoMain");
}

/** 视图标题：仓库名，非缺省的范围 / 基线附在后面；`full` 时「全部改动」也写出来。 */
export function reviewViewLabel(view: ReviewView, full = false): string {
	const parts = [reviewRepoLabel(view)];
	if (full && view.scope.scope === "all")
		parts.push(i18n.t("changes.scope.all"));
	if (view.scope.scope === "commit")
		parts.push(
			i18n.t("review.handoff.commit", { sha: view.scope.sha.slice(0, 7) }),
		);
	else if (view.scope.scope === "uncommitted")
		parts.push(i18n.t("review.handoff.uncommitted"));
	if (view.scope.scope !== "commit" && view.base)
		parts.push(i18n.t("review.handoff.base", { base: view.base }));
	return parts.join(" · ");
}

/** 一条评论的 @@ 头：旧侧 `@@ -12 @@`，新侧 `@@ +12 @@`。 */
export function commentHunk(c: Pick<ReviewComment, "side" | "line">): string {
	return `@@ ${c.side === "old" ? "-" : "+"}${c.line} @@`;
}

/** 一条评论的 Markdown 列表项：位置、引用原文与正文。`moved` = 现在的行号不可信，写明是原来的位置。 */
function commentLines(c: ReviewComment, moved: boolean): string[] {
	const at = i18n.t(
		c.side === "old" ? "review.side.oldLine" : "review.side.newLine",
		{ line: c.line },
	);
	const f = quoteFence(c.quote);
	return [
		moved
			? `- ${i18n.t("review.handoff.moved", { at })}`
			: `- ${commentHunk(c)} ${at}`,
		`  ${f}`,
		...c.quote.split("\n").map((l) => `  ${l}`),
		`  ${f}`,
		...c.body
			.trim()
			.split("\n")
			.map((l, i) =>
				i === 0 ? `  ${i18n.t("review.handoff.comment")}${l}` : `  ${l}`,
			),
	];
}

const NO_IDS: ReadonlySet<string> = new Set();

/** 现在的行号不可信：已过期，或这次没能核对位置。 */
export function isMoved(
	c: ReviewComment,
	unlocated: ReadonlySet<string>,
): boolean {
	return c.status === "stale" || unlocated.has(c.id);
}

/** 单条评论的可复制文本：来自哪个视图、哪个文件，以及位置、引用与正文。 */
export function formatComment(
	view: ReviewView,
	c: ReviewComment,
	unlocated = NO_IDS,
): string {
	return [
		i18n.t("review.handoff.repo", { repo: reviewViewLabel(view, true) }),
		"",
		`### \`${c.path}\``,
		"",
		...commentLines(c, isMoved(c, unlocated)),
	].join("\n");
}

/**
 * 汇总消息：按仓库（视图）、文件分组，每条写 @@ 头、侧别、行号、引用原文与评论正文；已过期的和 `unlocated` 里的
 * （没能按当前 diff 核对位置）写原来的位置与「可能已变化」。
 * `groups` 里没有评论的视图 / 文件被忽略；全部为空时返回 null。
 */
export function formatHandoff(
	groups: readonly { view: ReviewView; comments: readonly ReviewComment[] }[],
	unlocated = NO_IDS,
): string | null {
	const total = groups.reduce((n, g) => n + g.comments.length, 0);
	if (total === 0) return null;
	const out = [i18n.t("review.handoff.title", { n: total })];
	for (const { view, comments } of groups) {
		if (comments.length === 0) continue;
		out.push(
			"",
			i18n.t("review.handoff.repo", { repo: reviewViewLabel(view) }),
		);
		for (const [path, list] of commentsByPath(comments)) {
			out.push("", `### \`${path}\``);
			for (const c of list)
				out.push("", ...commentLines(c, isMoved(c, unlocated)));
		}
	}
	return out.join("\n");
}

/** 按文件分组（路径排序），组内按侧别、行号排序。 */
export function commentsByPath(
	comments: readonly ReviewComment[],
): [string, ReviewComment[]][] {
	const byPath = new Map<string, ReviewComment[]>();
	for (const c of comments) {
		const list = byPath.get(c.path);
		if (list) list.push(c);
		else byPath.set(c.path, [c]);
	}
	return [...byPath]
		.sort(([a], [b]) => a.localeCompare(b))
		.map(([path, list]) => [
			path,
			list.sort((a, b) => a.side.localeCompare(b.side) || a.line - b.line),
		]);
}

// ---------------------------------------------------------------- 存储

const cache = new Map<string, ReviewDraft>();
const version = createStore<{ n: number }>(() => ({ n: 0 }));
const bump = () => version.setState((s) => ({ n: s.n + 1 }));

/**
 * 不代表内容的「哈希」，读入时作废：旧版按种类记的二进制 / 过大文件，以及空 patch（无 patch 的文本 diff）
 * 的哈希——它们在内容换了之后仍然相同，会被误判为未变并升级成任意新版本。
 */
const CONTENTLESS_HASHES = new Set([
	diffHash("\0binary"),
	diffHash("\0large"),
	diffHash(""),
]);

/** 读入已看记录：旧版字符串（diff 哈希）迁移为 `{ h }`，不代表内容的哈希作废；新版只认 `v` / `h` 字符串。 */
function parseSeen(raw: unknown): Record<string, SeenMark> {
	const out: Record<string, SeenMark> = {};
	if (!raw || typeof raw !== "object") return out;
	for (const [path, m] of Object.entries(raw)) {
		if (typeof m === "string") {
			if (!CONTENTLESS_HASHES.has(m)) out[path] = { h: m };
		} else if (m && typeof m === "object") {
			const { v, h } = m as Record<string, unknown>;
			if (typeof v === "string") out[path] = { v };
			else if (typeof h === "string" && !CONTENTLESS_HASHES.has(h))
				out[path] = { h };
		}
	}
	return out;
}

function parseDraft(raw: string | null): ReviewDraft {
	if (!raw) return EMPTY;
	try {
		const v = JSON.parse(raw) as Partial<ReviewDraft>;
		return {
			fileSeen: parseSeen(v.fileSeen),
			comments: Array.isArray(v.comments) ? v.comments : [],
		};
	} catch {
		return EMPTY;
	}
}

/** 这些评论重新定位所需的上下文行数（至少为缺省值；已处理的不算）。 */
export function contextOfComments(
	comments: readonly Pick<ReviewComment, "context" | "status">[],
): number {
	return comments.reduce(
		(n, c) => (c.status === "done" ? n : Math.max(n, c.context ?? 0)),
		DIFF_CONTEXT,
	);
}

/** 当前草稿（只读；没有时为共享的空草稿）。 */
export function getReviewDraft(key: string): ReviewDraft {
	let d = cache.get(key);
	if (!d) {
		let raw: string | null = null;
		try {
			raw = localStorage.getItem(key);
		} catch {
			// 不可读时视为空
		}
		d = parseDraft(raw);
		cache.set(key, d);
	}
	return d;
}

/** 返回是否已写进 localStorage（没写进时仍在内存里）。 */
function writeDraft(key: string, d: ReviewDraft): boolean {
	cache.set(key, d);
	let ok = true;
	try {
		// 只在本次会话有效的已看（拿不到内容版本）不落盘
		const fileSeen = Object.fromEntries(
			Object.entries(d.fileSeen).filter(([, m]) => !m.temp),
		);
		if (Object.keys(fileSeen).length === 0 && d.comments.length === 0)
			localStorage.removeItem(key);
		else localStorage.setItem(key, JSON.stringify({ ...d, fileSeen }));
	} catch {
		// 不可写（隐私模式、配额）时只保留在内存
		ok = false;
	}
	bump();
	return ok;
}

/** 返回是否已写进 localStorage（没有变化也算）。 */
function update(key: string, fn: (d: ReviewDraft) => ReviewDraft): boolean {
	const prev = getReviewDraft(key);
	const next = fn(prev);
	return next === prev || writeDraft(key, next);
}

/** 改评论：没写进 localStorage 就撤回到改之前，返回 false。 */
function updateComments(
	key: string,
	fn: (comments: ReviewComment[]) => ReviewComment[],
): boolean {
	const prev = getReviewDraft(key);
	if (update(key, (d) => ({ ...d, comments: fn(d.comments) }))) return true;
	cache.set(key, prev);
	bump();
	return false;
}

export function useReviewDraft(key: string | null): ReviewDraft {
	useStore(version, (s) => s.n);
	return key ? getReviewDraft(key) : EMPTY;
}

/** 这个线程在本机存过草稿的全部视图键（含只在内存里的）。 */
export function reviewKeysOf(threadId: string): string[] {
	const keys = new Set<string>();
	try {
		for (let i = 0; i < localStorage.length; i++) {
			const k = localStorage.key(i);
			if (k?.startsWith(PREFIX)) keys.add(k);
		}
	} catch {
		// 不可读时只看内存
	}
	for (const k of cache.keys()) keys.add(k);
	return [...keys]
		.filter((k) => parseReviewKey(k)?.threadId === threadId)
		.sort();
}

/** 还没标为已处理的评论。 */
export function isUnresolved(c: ReviewComment): boolean {
	return c.status !== "done";
}

/** 待交付的评论：未处理且未交给过 agent；已过期的也要交付，只是写明位置可能已变化。 */
export function isPending(c: ReviewComment): boolean {
	return isUnresolved(c) && c.sentAt === undefined;
}

/** 一个评审视图里保存的评论。 */
export interface ReviewGroup {
	key: string;
	view: ReviewView;
	comments: readonly ReviewComment[];
}

/** 这个线程各视图里保存的全部评论，不论文件是否还在改动列表里；没有评论的视图不列。 */
export function reviewGroups(threadId: string): ReviewGroup[] {
	return reviewKeysOf(threadId).flatMap((key) => {
		const view = parseReviewKey(key);
		const { comments } = getReviewDraft(key);
		return view && comments.length > 0 ? [{ key, view, comments }] : [];
	});
}

export function useReviewGroups(threadId: string): ReviewGroup[] {
	const n = useStore(version, (s) => s.n);
	// biome-ignore lint/correctness/useExhaustiveDependencies: n 是存储的版本号，变化时重新读取
	return useMemo(() => reviewGroups(threadId), [threadId, n]);
}

/** 标记 / 取消已看；`mark` 为 null 时取消。 */
export function setFileSeen(
	key: string,
	path: string,
	mark: SeenMark | null,
): void {
	update(key, (d) => {
		const fileSeen = { ...d.fileSeen };
		if (mark === null) {
			if (!(path in fileSeen)) return d;
			delete fileSeen[path];
		} else fileSeen[path] = mark;
		return { ...d, fileSeen };
	});
}

/** 按 `next` 逐条更新已看记录（返回 null 即删除）；没有变化时返回原对象。 */
function mapSeen(
	seen: Record<string, SeenMark>,
	next: (path: string, mark: SeenMark) => SeenMark | null,
): Record<string, SeenMark> {
	let changed = false;
	const out: Record<string, SeenMark> = {};
	for (const [path, mark] of Object.entries(seen)) {
		const m = next(path, mark);
		if (m !== mark) changed = true;
		if (m !== null) out[path] = m;
	}
	return changed ? out : seen;
}

/**
 * 某个文件拿到了最新 diff：已看记录对当前内容不再成立则取消（哈希确认未变且有了版本的升级为版本记录）；
 * 按新 diff 重新定位它的评论。都没变时不写存储。`fp` 为 null（展开了上下文的 diff，patch 哈希不可比）时不动已看，
 * 由 status 的内容版本与缺省行数的 diff 校验。
 */
export function syncReviewFile(
	key: string,
	path: string,
	fp: FileFingerprint | null,
	sides: ReviewSides | ReviewSidesAt,
): void {
	update(key, (d) => {
		const fileSeen = fp
			? mapSeen(d.fileSeen, (p, m) => (p === path ? nextSeenMark(m, fp) : m))
			: d.fileSeen;
		const comments = relocateComments(d.comments, path, sides);
		if (fileSeen === d.fileSeen && comments === d.comments) return d;
		return { fileSeen, comments };
	});
}

/**
 * 按 git status 里的内容版本校验有版本的已看记录（不用拉 diff）：列表里的文件版本缺失或不同即取消已看；
 * 不在列表里的文件不动。`dropUnverifiable` 时一并作废既没有版本也没有 patch 哈希的会话内记录（前台刷新）。
 */
export function syncSeenVersions(
	key: string,
	files: readonly { path: string; contentVersion?: string }[],
	dropUnverifiable = false,
): void {
	const versions = new Map(files.map((f) => [f.path, f]));
	update(key, (d) => {
		const fileSeen = mapSeen(d.fileSeen, (path, m) => {
			if (m.v === undefined)
				return dropUnverifiable && m.h === undefined ? null : m;
			const f = versions.get(path);
			return !f || seenStillValid(m, { v: f.contentVersion }) ? m : null;
		});
		return fileSeen === d.fileSeen ? d : { ...d, fileSeen };
	});
}

/** 评论的 id（非安全上下文与旧 WebView 没有 `crypto.randomUUID`）。 */
export function newReviewId(): string {
	return typeof crypto !== "undefined" && "randomUUID" in crypto
		? crypto.randomUUID()
		: `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
}

/** 新增一条评论，返回它的 id；没写进 localStorage 时不新增，返回 null。 */
export function addReviewComment(
	key: string,
	input: Pick<
		ReviewComment,
		"path" | "side" | "line" | "quote" | "anchor" | "context" | "body"
	> & { id?: string },
	now = Date.now(),
): string | null {
	const id = input.id ?? newReviewId();
	const saved = updateComments(key, (list) => [
		...list,
		{ ...input, id, status: "open", createdAt: now },
	]);
	return saved ? id : null;
}

/** 改正文（清除 sentAt，改过的要重新交付）或状态；没写进 localStorage 时不改，返回 false。 */
export function updateReviewComment(
	key: string,
	id: string,
	patch: Partial<Pick<ReviewComment, "body" | "status">>,
): boolean {
	return updateComments(key, (list) =>
		list.map((c) => {
			if (c.id !== id) return c;
			const next = { ...c, ...patch };
			if (patch.body !== undefined && patch.body !== c.body) delete next.sentAt;
			return next;
		}),
	);
}

/** 删除一条评论；没写进 localStorage 时不删，返回 false。 */
export function removeReviewComment(key: string, id: string): boolean {
	return updateComments(key, (list) => list.filter((c) => c.id !== id));
}

/**
 * 「交给 agent」：把线程各视图里待交付的评论汇总成一条消息插入输入框（不发送），并记下 sentAt。`unlocated` 为没能核对
 * 当前位置的评论；`again` 时把已交付过、未处理的也再交一次（输入框里的内容被清掉之后）。
 * `n` 为交付的条数（0 = 没有可交付的，不动输入框），其中 `moved` 条写明了位置可能已变化；`recorded` 为假表示 sentAt
 * 没写进 localStorage，只在这次会话里记得已交付。
 */
export function handOffReview(
	threadId: string,
	{
		now = Date.now(),
		unlocated = NO_IDS,
		again = false,
	}: { now?: number; unlocated?: ReadonlySet<string>; again?: boolean } = {},
): { n: number; moved: number; recorded: boolean } {
	const groups = reviewGroups(threadId).map((g) => ({
		...g,
		comments: g.comments.filter(again ? isUnresolved : isPending),
	}));
	const text = formatHandoff(groups, unlocated);
	if (text === null) return { n: 0, moved: 0, recorded: true };
	insertIntoComposer(threadId, text);
	let recorded = true;
	for (const g of groups) {
		if (g.comments.length === 0) continue;
		const ids = new Set(g.comments.map((c) => c.id));
		const ok = update(g.key, (d) => ({
			...d,
			comments: d.comments.map((c) =>
				ids.has(c.id) ? { ...c, sentAt: now } : c,
			),
		}));
		recorded &&= ok;
	}
	const all = groups.flatMap((g) => g.comments);
	return {
		n: all.length,
		moved: all.filter((c) => isMoved(c, unlocated)).length,
		recorded,
	};
}

/** 仅测试用：丢弃内存缓存（localStorage 由测试自己清理）。 */
export function resetReviewDrafts(): void {
	cache.clear();
	bump();
}

if (typeof window !== "undefined")
	// 其它标签页改了草稿：丢掉缓存，下次读取时重新从 localStorage 取
	window.addEventListener("storage", (e) => {
		if (e.key === null) cache.clear();
		else if (e.key.startsWith(PREFIX)) cache.delete(e.key);
		else return;
		bump();
	});
