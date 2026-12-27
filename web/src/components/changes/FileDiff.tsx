/**
 * 单个文件的 diff：`git/diff` → 虚拟滚动的 git patch 行（不折叠，只挂载视口附近的行；
 * 1MiB 的 patch 可达十几万行，全部挂载会卡住界面）；二进制 / 过大 / 截断各有说明行。
 * 主体 `PatchView` 与标题 `FileChangeLabel` 不依赖 GitTarget，项目仓库的提交详情（阶段 ②）复用它们。
 * 每行挂 `data-row`（= `diffRows` 的行下标）；`patchLines` 把行下标映射到新旧行号，选区与行评论都从补丁数据取，
 * 不读虚拟列表的 DOM 文本。单栏 / 并排、展开上下文只改排版（`patch-layout`），行下标与行号映射不变。选区 / 行的右键菜单有「解释这里」「请改这里」（带路径、新旧行号与 @@ 头插入输入框，
 * 不发送）与「评论这一行」（私有评审草稿，见 `state/review-drafts`）。
 */
import { useVirtualizer, type VirtualItem } from "@tanstack/react-virtual";
import {
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import i18n from "../../i18n";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import type { DomSelection } from "../../lib/context-menu/types";
import { textHash } from "../../lib/text-hash";
import { insertIntoComposer } from "../../state/composer-drafts";
import {
	contextOfComments,
	type FileFingerprint,
	quoteAnchor,
	quoteFence,
	type ReviewSide,
	type ReviewSidesAt,
	type SideLine,
	syncReviewFile,
	useReviewDraft,
} from "../../state/review-drafts";
import { type CommentTarget, editTarget } from "../../state/review-unsaved";
import { showToast } from "../../state/toasts";
import { diffRows } from "../../tool-render/parts";
import "../../tool-render/tool-render.css";
import { replaceTabs, stripAnsi } from "../../tool-render/util";
import { useWidthAtLeast } from "../files/hooks";
import { Callout } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import {
	describeError,
	ErrorText,
	IconButton,
	type MenuItem,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import {
	DIFF_SPLIT_MIN_WIDTH,
	DiffSplitToggle,
	useDiffSplit,
} from "./diff-view";
import {
	DIFF_CONTEXT,
	DIFF_CONTEXT_MAX,
	DIFF_CONTEXT_STEP,
	type GitFileChange,
	type GitFileDiff,
	type GitTarget,
	getGitDiff,
	isAbort,
} from "./git";
import {
	changePairs,
	type DisplayRow,
	displayIndex,
	displayRows,
	hiddenGaps,
	rowsWithinContext,
	samePatchRow,
} from "./patch-layout";
import { ReviewComments } from "./ReviewComments";
import {
	type CharRange,
	WORD_DIFF_BATCH_CELLS,
	type WordDiff,
	wordDiff,
} from "./word-diff";

// ---------------------------------------------------------------- 行号映射（U4 / U14 复用）

/** 补丁里一行的角色与新旧行号；数组下标即 `diffRows` 的行下标（PatchView 行上的 `data-row`）。 */
export interface PatchLine {
	kind: "meta" | "hunk" | "context" | "add" | "del" | "note";
	/** 旧文件行号：上下文行、删除行 */
	old?: number;
	/** 新文件行号：上下文行、新增行 */
	new?: number;
	/** 所在 hunk 头的行下标；文件头（meta）没有 */
	hunk?: number;
	/**
	 * 这一行之前两侧的「下一行」行号（插入点）。没有 `@@` 头的工具 diff（`toolPatchModel`）靠它定位只选了一侧时
	 * 另一侧的位置；有 hunk 头的补丁可以不给（从 hunk 头推算）。
	 */
	at?: { old: number; new: number };
}

const HUNK_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

/** 原始补丁行（不替换制表符），与 `diffRows(patch).lines` 一一对应。 */
export function patchRawLines(patch: string): string[] {
	return patch.replace(/\n+$/, "").split("\n");
}

/** hunk 头里两侧的「下一行」行号与行数：行数为 0 的一侧，git 写的是插入点前一行。 */
function hunkStart(
	line: string,
): { old: number; new: number; oldCount: number; newCount: number } | null {
	const m = HUNK_RE.exec(line);
	if (!m) return null;
	const oldCount = m[2] === undefined ? 1 : Number(m[2]);
	const newCount = m[4] === undefined ? 1 : Number(m[4]);
	return {
		old: Number(m[1]) + (oldCount === 0 ? 1 : 0),
		new: Number(m[3]) + (newCount === 0 ? 1 : 0),
		oldCount,
		newCount,
	};
}

/**
 * 行下标 → 新旧行号：删除行只有旧行号，新增行只有新行号，上下文行两者都有；
 * hunk 头、`\ No newline` 说明与文件头没有行号。按 hunk 头声明的行数消费，内容里以 `--- ` 开头的删除行不会误判为文件头。
 */
export function patchLines(raw: readonly string[]): PatchLine[] {
	let oldNo = 0;
	let newNo = 0;
	let oldLeft = 0;
	let newLeft = 0;
	let hunk: number | undefined;
	return raw.map((line, i): PatchLine => {
		const start = hunkStart(line);
		if (start) {
			oldNo = start.old;
			newNo = start.new;
			oldLeft = start.oldCount;
			newLeft = start.newCount;
			hunk = i;
			return { kind: "hunk", hunk };
		}
		if (hunk !== undefined && line.startsWith("\\"))
			return { kind: "note", hunk };
		const c = line[0];
		if (c === "+" && newLeft > 0) {
			newLeft--;
			return { kind: "add", new: newNo++, hunk };
		}
		if (c === "-" && oldLeft > 0) {
			oldLeft--;
			return { kind: "del", old: oldNo++, hunk };
		}
		if ((c === " " || c === undefined) && oldLeft > 0 && newLeft > 0) {
			oldLeft--;
			newLeft--;
			return { kind: "context", old: oldNo++, new: newNo++, hunk };
		}
		hunk = undefined;
		return { kind: "meta" };
	});
}

/** 某一侧出现在 diff 里的行（行号 + 去掉前缀的原文），按行号升序；`within` 给出时只取它认可的行。 */
export function patchSideLines(
	raw: readonly string[],
	lines: readonly PatchLine[],
	side: ReviewSide,
	within?: (row: number) => boolean,
): SideLine[] {
	const out: SideLine[] = [];
	lines.forEach((p, i) => {
		const line = side === "old" ? p.old : p.new;
		if (line !== undefined && (!within || within(i)))
			out.push({ line, text: (raw[i] ?? "").slice(1) });
	});
	return out;
}

/** 原始补丁行与逐行的新旧行号。 */
export interface PatchModel {
	raw: readonly string[];
	lines: readonly PatchLine[];
}

export function patchModel(patch: string): PatchModel {
	const raw = patchRawLines(patch);
	return { raw, lines: patchLines(raw) };
}

/**
 * 以 `context` 行上下文拉到的补丁，按任意不超过它的行数取两侧的行（重新定位评论用）。展开过又被截断的补丁不能用：
 * 末尾的改动可能是展开后才被挤掉的。
 */
function sidesAtOf(
	model: PatchModel | null,
	context: number,
	truncated: boolean,
): ReviewSidesAt {
	const cache = new Map<number, ReturnType<ReviewSidesAt>>();
	return (n) => {
		if (n > context || (truncated && context > DIFF_CONTEXT)) return null;
		if (!model) return { old: [], new: [] };
		let sides = cache.get(n);
		if (!sides) {
			const within =
				n === context ? undefined : rowsWithinContext(model.lines, n);
			sides = {
				old: patchSideLines(model.raw, model.lines, "old", within),
				new: patchSideLines(model.raw, model.lines, "new", within),
			};
			cache.set(n, sides);
		}
		return sides;
	};
}

/** 选中的一段补丁：两侧的行号范围、按选中行合成的 @@ 头与原始补丁行。 */
export interface PatchSelection {
	old?: [number, number];
	new?: [number, number];
	header: string;
	/** 原始补丁行：去掉文件头与选区首尾的 hunk 头（中间跨 hunk 的头保留） */
	lines: string[];
}

/** 选区里没有某一侧的行时，`@@` 头里写它的插入点前一行（行数 0，与 git 一致）；`first` 为选中的第一条内容行。 */
function lineBefore(
	raw: readonly string[],
	lines: readonly PatchLine[],
	first: number,
	side: ReviewSide,
): number {
	const at = lines[first]?.at;
	if (at) return (side === "old" ? at.old : at.new) - 1;
	const hunk = lines[first]?.hunk ?? 0;
	for (let i = first - 1; i > hunk; i--) {
		const n = side === "old" ? lines[i]?.old : lines[i]?.new;
		if (n !== undefined) return n;
	}
	const start = hunkStart(raw[hunk] ?? "");
	return (start ? (side === "old" ? start.old : start.new) : 1) - 1;
}

/**
 * 并排时只选了一侧：`[a, b]` 里只取这一侧有的行（上下文行与这一侧的改动行），另一侧的改动行不算选中。
 * 这一侧行号不连续处（跨 hunk）分段，每段按取到的行合成自己的 `@@` 头，行数与内容相符。
 */
function sideSelection(
	raw: readonly string[],
	lines: readonly PatchLine[],
	a: number,
	b: number,
	side: ReviewSide,
): PatchSelection | null {
	const segments: { rows: number[]; body: string[] }[] = [];
	const olds: number[] = [];
	const news: number[] = [];
	let prev: number | undefined;
	for (let i = a; i <= b; i++) {
		const p = lines[i];
		const no = p?.[side];
		if (!p || no === undefined) continue;
		if (prev === undefined || no !== prev + 1)
			segments.push({ rows: [], body: [] });
		prev = no;
		const seg = segments.at(-1);
		seg?.rows.push(i);
		seg?.body.push(raw[i] ?? "");
		// `\ No newline` 说明跟着它前面那一行；同全选时一样，选区末尾的不带
		if (lines[i + 1]?.kind === "note" && i + 1 < b)
			seg?.body.push(raw[i + 1] ?? "");
		if (p.old !== undefined) olds.push(p.old);
		if (p.new !== undefined) news.push(p.new);
	}
	const headerOf = (rows: number[]): string => {
		const span = (s: ReviewSide) => {
			const ns = rows.flatMap((i) => lines[i]?.[s] ?? []);
			return ns.length > 0
				? `${ns[0]},${ns.length}`
				: `${lineBefore(raw, lines, rows[0] ?? 0, s)},0`;
		};
		return `@@ -${span("old")} +${span("new")} @@`;
	};
	const [first, ...rest] = segments;
	if (!first) return null;
	const own = side === "old" ? olds : news;
	const other = side === "old" ? news : olds;
	const ownRange: [number, number] = [own[0] ?? 0, own.at(-1) ?? 0];
	// 另一侧的行号只在中间没有略过它的行时才写：否则这个范围会把没选中的行说成选中
	const otherRange: [number, number] | undefined =
		other.length > 0 &&
		(other.at(-1) ?? 0) - (other[0] ?? 0) + 1 === other.length
			? [other[0] ?? 0, other.at(-1) ?? 0]
			: undefined;
	return {
		old: side === "old" ? ownRange : otherRange,
		new: side === "new" ? ownRange : otherRange,
		header: headerOf(first.rows),
		lines: [
			...first.body,
			...rest.flatMap((s) => [headerOf(s.rows), ...s.body]),
		],
	};
}

/**
 * 行下标区间 `[from, to]`（任意顺序）→ 选中的补丁；区间里没有内容行时为 null。
 * `side` 给出时（并排、从一侧拖选）只取那一侧的行。
 */
export function patchSelection(
	raw: readonly string[],
	lines: readonly PatchLine[],
	from: number,
	to: number,
	side?: ReviewSide,
): PatchSelection | null {
	const a = Math.max(0, Math.min(from, to));
	const b = Math.min(lines.length - 1, Math.max(from, to));
	if (side) return sideSelection(raw, lines, a, b, side);
	let first = -1;
	let last = -1;
	for (let i = a; i <= b; i++) {
		const k = lines[i]?.kind;
		if (k === "add" || k === "del" || k === "context") {
			if (first < 0) first = i;
			last = i;
		}
	}
	if (first < 0) return null;
	const olds: number[] = [];
	const news: number[] = [];
	const body: string[] = [];
	for (let i = first; i <= last; i++) {
		const p = lines[i];
		if (!p || p.kind === "meta") continue;
		if (p.old !== undefined) olds.push(p.old);
		if (p.new !== undefined) news.push(p.new);
		body.push(raw[i] ?? "");
	}
	const span = (ns: number[], s: ReviewSide) =>
		ns.length > 0
			? `${ns[0]},${(ns.at(-1) ?? 0) - (ns[0] ?? 0) + 1}`
			: `${lineBefore(raw, lines, first, s)},0`;
	const range = (ns: number[]): [number, number] | undefined =>
		ns.length > 0 ? [ns[0] ?? 0, ns.at(-1) ?? 0] : undefined;
	return {
		old: range(olds),
		new: range(news),
		header: `@@ -${span(olds, "old")} +${span(news, "new")} @@`,
		lines: body,
	};
}

/** 行号区间的显示：`12` 或 `12–14`。 */
export function formatLineRange([a, b]: [number, number]): string {
	return a === b ? `${a}` : `${a}–${b}`;
}

/**
 * 精确引用的文本：首行「前缀 `路径` 新 a–b / 旧 c–d（仓库：…）」，之后是 ```diff 代码块（合成的 @@ 头 + 选中的原始补丁行）。
 */
export function formatPatchQuote({
	prefix,
	path,
	repo,
	sel,
}: {
	prefix: string;
	path: string;
	repo: string;
	sel: PatchSelection;
}): string {
	const sides = [
		sel.new && i18n.t("review.quote.new", { range: formatLineRange(sel.new) }),
		sel.old && i18n.t("review.quote.old", { range: formatLineRange(sel.old) }),
	].filter(Boolean);
	const block = [sel.header, ...sel.lines].join("\n");
	const f = quoteFence(block);
	return [
		`${prefix}\`${path}\` ${sides.join(" / ")}${i18n.t("review.quote.repo", { repo })}`,
		`${f}diff`,
		block,
		f,
	].join("\n");
}

/**
 * 已拉到的 diff 的内容标识（「已看」比较用）：服务端的 `contentVersion`，以及完整文本 patch 的哈希；
 * 二进制、过大、截断、空 patch 的 diff 没有可靠的 patch 哈希（内容换了 diff 也可能不变）。
 */
export function fileFingerprint(diff: GitFileDiff): FileFingerprint {
	return {
		v: diff.contentVersion,
		h:
			diff.kind === "text" && !diff.truncated && diff.patch !== ""
				? textHash(diff.patch)
				: undefined,
	};
}

/**
 * 用一个文件当前的 diff 同步评审草稿（取消过期的已看、重新定位评论），返回内容标识。
 * 给没打开的文件用（已看校验、交给 agent 前的重新定位）；打开的文件由 FileDiff 自己同步。
 * `context` 为拉这份 diff 时的上下文行数；不是缺省值时 patch 哈希不可比，只重新定位评论。
 */
export function syncReviewDiff(
	key: string,
	path: string,
	diff: GitFileDiff,
	context = DIFF_CONTEXT,
): FileFingerprint {
	const fp = fileFingerprint(diff);
	syncReviewFile(
		key,
		path,
		context === DIFF_CONTEXT ? fp : null,
		sidesAtOf(
			diff.kind === "text" ? patchModel(diff.patch) : null,
			context,
			diff.truncated,
		),
	);
	return fp;
}

/** 选区端点所在的 diff 行下标；不在行上（如容器的内边距）时为 null。 */
export function rowOf(el: Element): number | null {
	const row = el.closest("[data-row]")?.getAttribute("data-row");
	return row == null ? null : Number(row);
}

/** 选区覆盖的 diff 行：行下标区间；并排时从一侧拖选的带 `side`，只算那一侧。 */
export interface SelectedRows {
	from: number;
	to: number;
	side?: ReviewSide;
}

/**
 * 选区 → 覆盖的 diff 行；端点不在行上时为 null。并排时另一侧不进选区（CSS），但选区端点仍可能落在它的格子边界上，
 * 所以按那一侧真正选到字的格子取行，不看端点。
 */
export function selectedRows(sel: DomSelection): SelectedRows | null {
	const host = sel.startEl.closest<HTMLElement>(".tv-diff--split");
	const side = host?.dataset.selectSide;
	if (host && (side === "old" || side === "new")) {
		// 端点所在的行已被虚拟列表卸载（端点退到容器上）、或拖出了 diff：选了哪些行已不可知
		if (sel.startEl === host || sel.endEl === host || !host.contains(sel.endEl))
			return null;
		const rows = Array.from(
			host.querySelectorAll(`[data-row][data-side="${side}"]`),
		)
			.filter((el) => sel.covers(el))
			.map((el) => Number(el.getAttribute("data-row")));
		const [from] = rows;
		const to = rows.at(-1);
		return from === undefined || to === undefined ? null : { from, to, side };
	}
	const from = rowOf(sel.startEl);
	const to = rowOf(sel.endEl);
	return from === null || to === null ? null : { from, to };
}

/** 不是 `git/diff` 的 diff 来源（本轮快照对比）：`key` 区分结果，`repo` 为引用里的仓库名。 */
export interface DiffSource {
	key: string;
	repo: string;
	load(
		file: GitFileChange,
		signal: AbortSignal,
		context: number | undefined,
	): Promise<GitFileDiff>;
}

export function FileDiff({
	target,
	file,
	refresh,
	onBack,
	review,
	source,
	actions,
	onDiff,
}: {
	target: GitTarget;
	file: GitFileChange;
	/** `n` 变化时重新拉取；`bg` 为真表示由后台轮询 / agent 活动触发 */
	refresh: { n: number; bg: boolean };
	onBack?(): void;
	/**
	 * 评审草稿的键（`reviewKey`）与仓库显示名（主仓库或挂载名）；给出时有行评论，引用里写仓库。
	 * 评论框由调用方打开（`onComment`）：文件离开改动列表时本组件会卸载，正在写的内容不能放在这里
	 */
	review?: {
		key: string;
		repo: string;
		onComment(target: CommentTarget): void;
	};
	/** 换掉 diff 的来源；缺省按 `target` 请求 `git/diff` */
	source?: DiffSource;
	/** 标题行右侧的额外按钮（已看、下一个未审） */
	actions?: ReactNode;
	/** 每次拉到缺省上下文行数的 diff（含后台刷新）时回报其内容标识 */
	onDiff?(path: string, fp: FileFingerprint): void;
}): ReactNode {
	const { t } = useTranslation();
	const { orbId, threadId, root, mount, base, scope } = target;
	const scopeKey =
		scope.scope === "commit" ? `commit:${scope.sha}` : scope.scope;
	// 结果按「仓库 + 文件 + 范围 + 基线」记键：换文件 / 范围 / 基线时不显示旧 diff，同键刷新时不闪烁
	const key = `${orbId}|${threadId}|${mount ?? ""}|${root ?? ""}|${base ?? ""}|${scopeKey}|${source?.key ?? ""}|${file.oldPath ?? ""}|${file.path}`;
	const [loaded, setLoaded] = useState<{
		key: string;
		diff: GitFileDiff;
		/** 拉它时的上下文行数 */
		context: number;
	} | null>(null);
	const [error, setError] = useState<unknown>(null);
	const [attempt, setAttempt] = useState(0);
	const lastReq = useRef<{ key: string; n: number } | null>(null);
	const current = loaded?.key === key ? loaded : null;
	const shown = useRef(current);
	shown.current = current;

	const reviewKey = review?.key;
	const path = file.path;
	const draft = useReviewDraft(reviewKey ?? null);
	const comments = useMemo(
		() =>
			draft.comments
				.filter((c) => c.path === path)
				.toSorted((a, b) => a.line - b.line || a.side.localeCompare(b.side)),
		[draft, path],
	);
	// 写评论期间 diff 可能已经变了：新存进来的评论也要按手上的 diff 定位一次
	const commentIds = comments.map((c) => c.id).join();
	// 上下文行数：换文件 / 范围回到缺省；有评论写在展开出来的行上时，打开就展开到够定位它们
	const needed = contextOfComments(comments);
	const [ctx, setCtx] = useState({ key, n: needed });
	if (ctx.key !== key) setCtx({ key, n: needed });
	const context = Math.max(ctx.key === key ? ctx.n : 0, needed);

	// biome-ignore lint/correctness/useExhaustiveDependencies: key 涵盖 target、file 与 source；refresh.n 与 attempt 触发重新拉取
	useEffect(() => {
		const last = lastReq.current;
		const refreshed = last?.key !== key || last.n !== refresh.n;
		// 展开失败退回原来的行数时，手上的 diff 就是要的那份
		if (!refreshed && shown.current?.context === context) return;
		let cancelled = false;
		const ctl = new AbortController();
		setError(null);
		// 只有同一文件的后台刷新才用 bg；换文件 / 范围、展开上下文是用户操作
		const bg = refresh.bg && last?.key === key && refreshed;
		lastReq.current = { key, n: refresh.n };
		const asked = context === DIFF_CONTEXT ? undefined : context;
		(source
			? source.load(file, ctl.signal, asked)
			: // 关联仓库带 mount（服务端按挂载注入关联项目的基线），否则按目录
				getGitDiff(
					{ orbId, threadId, root, mount, base, scope },
					file,
					bg,
					ctl.signal,
					asked,
				)
		).then(
			(d) => {
				if (!cancelled) setLoaded({ key, diff: d, context });
			},
			(e) => {
				// 后台刷新的超时不打断已显示的 diff
				if (cancelled || (bg && isAbort(e))) return;
				const kept = shown.current;
				if (refreshed || !kept) {
					setError(e);
					return;
				}
				// 展开失败：保留已显示的 diff，退回原来的行数
				setCtx({ key, n: kept.context });
				showToast({
					tone: "err",
					text: t("changes.diff.expandFailed", { error: describeError(e, t) }),
				});
			},
		);
		return () => {
			cancelled = true;
			ctl.abort();
		};
	}, [key, refresh.n, context, attempt]);

	const diff = current?.diff ?? null;
	const diffContext = current?.context ?? context;
	const model = useMemo(() => {
		if (diff?.kind !== "text" || diff.patch === "") return null;
		const { raw, lines } = patchModel(diff.patch);
		return {
			raw,
			lines,
			sides: {
				old: patchSideLines(raw, lines, "old"),
				new: patchSideLines(raw, lines, "new"),
			},
		};
	}, [diff]);

	// 拉到新 diff：回报内容标识；评审草稿按它取消过期的「已看」、重新定位本文件的评论。
	// 展开过的 patch 与缺省行数的哈希不可比，不回报也不动「已看」（由面板按 status 的内容版本校验）
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在 diff 内容变化时同步；onDiff 是回调
	useEffect(() => {
		if (!diff) return;
		const fp = diffContext === DIFF_CONTEXT ? fileFingerprint(diff) : null;
		if (fp) onDiff?.(path, fp);
		if (reviewKey)
			syncReviewFile(
				reviewKey,
				path,
				fp,
				sidesAtOf(model, diffContext, diff.truncated),
			);
	}, [diff, diffContext, model, reviewKey, path, commentIds]);

	// 评论所在的行（有评论的行在 diff 里加标记，列表里可跳过去）
	const rowOfComment = useMemo(() => {
		if (!model) return () => null;
		const byOld = new Map<number, number>();
		const byNew = new Map<number, number>();
		model.lines.forEach((p, i) => {
			if (p.old !== undefined) byOld.set(p.old, i);
			if (p.new !== undefined) byNew.set(p.new, i);
		});
		return (c: { side: ReviewSide; line: number }) =>
			(c.side === "old" ? byOld : byNew).get(c.line) ?? null;
	}, [model]);
	const marks = useMemo(() => {
		const s = new Set<RowMark>();
		for (const c of comments) {
			if (c.status !== "open") continue;
			const r = rowOfComment(c);
			if (r !== null) s.add(`${c.side}:${r}`);
		}
		return s;
	}, [comments, rowOfComment]);
	const [scrollTo, setScrollTo] = useState<{
		key: string;
		row: number;
		n: number;
	} | null>(null);
	// 跳转只对当时的文件有效：换文件后从头显示
	if (scrollTo && scrollTo.key !== key) setScrollTo(null);

	/** 选中 / 右键的行区间对应的动作：两种精确引用 + 评论（锚在区间最后一个内容行）。 */
	const rowActions = ({ from, to, side }: SelectedRows): MenuItem[] => {
		if (!model) return [];
		const sel = patchSelection(model.raw, model.lines, from, to, side);
		if (!sel) return [];
		const repo = source?.repo ?? review?.repo ?? i18n.t("review.repoMain");
		const quote = (prefix: string) => () =>
			insertIntoComposer(
				target.threadId,
				formatPatchQuote({ prefix, path, repo, sel }),
			);
		const items: MenuItem[] = [
			{
				key: "explainHere",
				icon: "sparkle",
				label: t("review.explainHere"),
				onSelect: quote(t("review.quote.explainDiff")),
			},
			{
				key: "changeHere",
				icon: "edit",
				label: t("review.changeHere"),
				onSelect: quote(t("review.quote.changeDiff")),
			},
		];
		if (review) {
			let anchor: { side: ReviewSide; line: number } | null = null;
			for (let i = Math.max(from, to); i >= Math.min(from, to); i--) {
				const p = model.lines[i];
				if (side) {
					// 并排拖选：上下文行两侧都有，也按拖选的那一侧锚定，引用原文才不会带上另一栏的改动
					const line = p?.[side];
					if (line !== undefined) anchor = { side, line };
				} else if (p?.new !== undefined) anchor = { side: "new", line: p.new };
				else if (p?.old !== undefined) anchor = { side: "old", line: p.old };
				if (anchor) break;
			}
			const quoted =
				anchor && quoteAnchor(model.sides[anchor.side], anchor.line);
			if (anchor && quoted)
				items.push({
					key: "addComment",
					icon: "message",
					label: t("review.addComment"),
					onSelect: () =>
						review.onComment({
							...anchor,
							key: review.key,
							path,
							...quoted,
							...(diffContext === DIFF_CONTEXT ? {} : { context: diffContext }),
							body: "",
						}),
				});
		}
		return items;
	};

	const scrollRef = useRef<HTMLDivElement | null>(null);
	// diff 里的选区：以「改动面板里某文件的 diff」为来源接入旁路提问；端点所在行给出精确引用与评论
	const ctxRef = useContextTarget<HTMLDivElement>({
		selection: (sel, req) => {
			const rows = selectedRows(sel);
			return {
				threadId: req.askThreadId,
				text: sel.text,
				before: "",
				after: "",
				source: { kind: "diff", path },
				anchor: anchorOf(sel, req.x, req.y),
				actions: rows ? rowActions(rows) : [],
			};
		},
		// 没有选区时右键某一行：只针对这一行
		items: (req) => {
			const row = rowOf(req.target);
			if (row === null) return null;
			const items = rowActions({ from: row, to: row });
			return items.length > 0 ? [{ key: "diffRow", items }] : null;
		},
	});
	// 合并的 ref 必须稳定：每次渲染换新回调会先置空再挂回，子组件（虚拟列表）的布局副作用会读到 null
	const scrollHost = useCallback(
		(el: HTMLDivElement | null) => {
			scrollRef.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);
	const hostRef = useRef<HTMLDivElement>(null);
	const wide = useWidthAtLeast(
		hostRef,
		DIFF_SPLIT_MIN_WIDTH,
		DIFF_SPLIT_MIN_WIDTH,
	);
	const split = useDiffSplit() && wide;
	return (
		<div ref={hostRef} className="flex h-full min-h-0 flex-col">
			<div className="flex h-9 shrink-0 items-center gap-1.5 border-border border-b px-2">
				{onBack && (
					<IconButton icon="back" label={t("changes.back")} onClick={onBack} />
				)}
				<FileTypeIcon name={file.path} size={15} className="ml-1" />
				<FileChangeLabel file={file} />
				{wide && <DiffSplitToggle />}
				{actions}
			</div>
			{review && (
				<ReviewComments
					reviewKey={review.key}
					comments={comments}
					onEdit={(c) => review.onComment(editTarget(review.key, c))}
					onJump={(c) => {
						const row = rowOfComment(c);
						if (row !== null)
							setScrollTo((s) => ({ key, row, n: (s?.n ?? 0) + 1 }));
					}}
					canJump={(c) => rowOfComment(c) !== null}
				/>
			)}
			<div ref={scrollHost} className="min-h-0 flex-1 overflow-auto p-2">
				<PatchView
					diff={diff}
					error={error}
					onRetry={() => {
						lastReq.current = null;
						setAttempt((n) => n + 1);
					}}
					scrollRef={scrollRef}
					marks={marks}
					scrollTo={scrollTo}
					split={split}
					model={model}
					expand={{
						context: diffContext,
						busy: diff !== null && diffContext !== context,
						onExpand: () =>
							setCtx({
								key,
								n: Math.min(
									DIFF_CONTEXT_MAX,
									Math.max(context, diffContext) + DIFF_CONTEXT_STEP,
								),
							}),
					}}
				/>
			</div>
		</div>
	);
}

/** 文件路径（目录淡色、文件名加粗、重命名带旧路径）与 +x −y；放在 flex 行里，路径占满剩余宽度 */
export function FileChangeLabel({ file }: { file: GitFileChange }): ReactNode {
	const slash = file.path.lastIndexOf("/");
	const dir = file.path.slice(0, slash + 1);
	// 在同一个目录里改名：目录只写一次，窄屏也看得到新名字
	const inPlace =
		file.oldPath?.startsWith(dir) &&
		!file.oldPath.slice(dir.length).includes("/");
	return (
		<>
			<span
				className="min-w-0 flex-1 truncate font-mono text-xs"
				title={file.oldPath ? `${file.oldPath} → ${file.path}` : file.path}
			>
				{file.oldPath && (
					<span className="text-faint">{`${file.oldPath} → `}</span>
				)}
				{!inPlace && <span className="text-faint">{dir}</span>}
				<span className="font-medium text-fg">
					{file.path.slice(slash + 1)}
				</span>
			</span>
			{!file.binary &&
				(file.additions !== undefined || file.deletions !== undefined) && (
					<span className="shrink-0 font-mono text-2xs tabular-nums">
						{file.additions !== undefined && (
							<span className="text-ok">{`+${file.additions}`}</span>
						)}
						{file.deletions !== undefined && (
							<span className="ml-1.5 text-err">{`−${file.deletions}`}</span>
						)}
					</span>
				)}
		</>
	);
}

/** 「展开上下文」：当前的上下文行数、是否正在拉取、点按展开。 */
export interface PatchExpand {
	context: number;
	busy: boolean;
	onExpand(): void;
}

/**
 * diff 主体：错误 / 加载 / 二进制 / 过大 / 空 / 虚拟 patch + 截断说明。
 * scrollRef 是外层滚动容器（虚拟列表用），调用方把本组件放在该容器里。
 * 只给 `diff` / `error` / `scrollRef` 时是单栏只读的 patch；并排、展开上下文、评论标记都要显式给出。
 */
export function PatchView({
	diff,
	error,
	onRetry,
	scrollRef,
	marks,
	scrollTo,
	split,
	model,
	expand,
}: {
	diff: GitFileDiff | null;
	error: unknown;
	/** 重新读取；不给时只显示原因 */
	onRetry?(): void;
	scrollRef: RefObject<HTMLDivElement | null>;
	/** 加标记的行下标（有待改评论的行） */
	marks?: ReadonlySet<RowMark>;
	/** 把某行滚到视野中间（`n` 变化即再滚一次） */
	scrollTo?: { row: number; n: number } | null;
	/** 并排显示（左旧右新，带行号，长行折行） */
	split?: boolean;
	/** 已解析好的补丁；工具记录的带行号 diff 必须给（`toolPatchModel`），缺省按 git patch 解析 */
	model?: PatchModel | null;
	/** 给出时在藏着内容的地方显示「展开 20 行」 */
	expand?: PatchExpand;
}): ReactNode {
	const { t } = useTranslation();
	if (error)
		return onRetry ? (
			<LoadError query={{ error, isFetching: false, refetch: onRetry }} />
		) : (
			<ErrorText error={error} />
		);
	if (!diff)
		return (
			<div className="p-2">
				<Skeleton variant="text" count={8} />
			</div>
		);
	if (diff.kind === "binary")
		return (
			<Callout tone="neutral" icon="info">
				{t("changes.diff.binary")}
			</Callout>
		);
	if (diff.kind === "large")
		return (
			<Callout tone="neutral" icon="info">
				{t("changes.diff.large")}
			</Callout>
		);
	if (diff.patch === "")
		return (
			<Callout tone="neutral" icon="info">
				{t("changes.diff.empty")}
			</Callout>
		);
	return (
		// `.tv-card` 只为提供 `--tv-*` 配色变量；外框交给 `.tv-diff` 的内嵌井，
		// 且不能裁切：长行由外层滚动容器横向滚动。`contain: layout` 会让溢出不计入外层的滚动范围，要去掉
		<div
			className="tv-card flex flex-col gap-2"
			style={{
				margin: 0,
				border: 0,
				background: "transparent",
				overflow: "visible",
				contain: "none",
			}}
		>
			<VirtualPatch
				patch={diff.patch}
				truncated={diff.truncated}
				scrollRef={scrollRef}
				marks={marks}
				scrollTo={scrollTo}
				split={split ?? false}
				model={model ?? undefined}
				expand={expand}
			/>
			{diff.truncated && (
				<Callout tone="neutral" icon="info">
					{t("changes.diff.truncated")}
				</Callout>
			)}
		</div>
	);
}

/** 缺省字号下的行高；实际行高按 `.tv-diff` 的字号量出来（随「文字大小」缩放），绝对定位后行高必须确定。 */
export const DIFF_ROW_PX = 18;
/** 「展开上下文」行比文字行高出的部分（px），留出好点按的高度。 */
/** 有待改评论的行：补丁行号连同评论在哪一侧（并排时上下文行两侧都有）。 */
type RowMark = `${ReviewSide}:${number}`;

const EXPAND_EXTRA_PX = 10;
const OVERSCAN = 40;

/** 估最长行时每行最多看这么多字；更长的行挂载时自己把滚动范围撑开。 */
const WIDEST_SCAN_CHARS = 4000;

/** 显示出来最宽的一行与它占多少个字宽：等宽字体的字宽约 0.6em，全角字由后备字体显示、宽 1em，按 1.67 个字宽估。 */
export function widestLine(lines: readonly string[]): {
	text: string;
	columns: number;
} {
	let widest = "";
	let most = 0;
	for (const line of lines) {
		const n = Math.min(line.length, WIDEST_SCAN_CHARS);
		if (n * 1.67 <= most) continue;
		let columns = n;
		for (let i = 0; i < n; i++)
			if (line.charCodeAt(i) > 0x10ff) columns += 0.67;
		if (columns <= most) continue;
		most = columns;
		widest = line;
	}
	return { text: widest.slice(0, WIDEST_SCAN_CHARS), columns: most };
}

/** 量 `1.5em` 的探针得到行高；字号变化时跟着变。没有布局（jsdom）时用缺省值。 */
export function useRowPx(probe: RefObject<HTMLElement | null>): number {
	const [px, setPx] = useState(DIFF_ROW_PX);
	useLayoutEffect(() => {
		const el = probe.current;
		if (!el) return;
		const read = () => {
			if (el.offsetHeight > 0) setPx(el.offsetHeight);
		};
		read();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(read);
		ro.observe(el);
		return () => ro.disconnect();
	}, [probe]);
	return px;
}

/** 一次排版的结果；`id` 每次排版都不同，并排时用来区分各次排版量到的行高。 */
interface PatchLayout {
	id: number;
	lines: readonly PatchLine[];
	rows: DisplayRow[];
	/** 补丁行下标 → 显示行下标 */
	at: Int32Array;
	/** 单行的行高；变了即重新排版（并排的行随之重新测量） */
	rowPx: number;
}

let layoutSeq = 0;

/** 显示行对应的补丁行（并排时取右侧）；「展开上下文」行没有。 */
function patchRowOf(r: DisplayRow | undefined): number | null {
	if (!r || r.kind === "expand") return null;
	return r.kind === "line" ? r.row : (r.right ?? r.left);
}

/** 换排版后保持阅读位置：视口里第一条在新排版里还在的内容行（文件头、hunk 头不算），移动了多少像素。 */
function anchorShift(
	prev: { layout: PatchLayout; items: readonly VirtualItem[] },
	next: { layout: PatchLayout; items: readonly VirtualItem[] },
	top: number,
	height: number,
): number {
	for (const item of prev.items) {
		if (item.end <= top) continue;
		if (item.start > top + height) break;
		const row = patchRowOf(prev.layout.rows[item.index]);
		if (row === null) continue;
		const to = samePatchRow(prev.layout.lines, row, next.layout.lines);
		const at = to === null ? undefined : next.items[next.layout.at[to] ?? -1];
		if (at) return at.start - item.start;
	}
	return 0;
}

/** 把改动的字符区间包上高亮；`offset` 为行首前缀（`+`、行号）的长度。 */
function highlight(
	text: string,
	ranges: readonly CharRange[] | undefined,
	offset: number,
): ReactNode {
	if (!ranges || ranges.length === 0) return text;
	const out: ReactNode[] = [];
	let at = 0;
	for (const [from, to] of ranges) {
		out.push(text.slice(at, from + offset));
		at = to + offset;
		out.push(
			<span key={from} className="tv-diff-word">
				{text.slice(from + offset, at)}
			</span>,
		);
	}
	out.push(text.slice(at));
	return out;
}

/**
 * git patch 行的虚拟列表：滚动容器是外层的 diff 区域。单栏时行高固定、横向溢出也由外层滚动，
 * 宽度按全文最宽的一行定（`data-widest`），纵向滚动换了挂载的行也不变，横向位置不会跳回；
 * 并排时长行折行，行高逐行测量。换补丁（展开上下文、刷新）或换排版时保持阅读位置。
 */
function VirtualPatch({
	patch,
	truncated,
	scrollRef,
	marks,
	scrollTo,
	split,
	model,
	expand,
}: {
	patch: string;
	truncated: boolean;
	scrollRef: RefObject<HTMLDivElement | null>;
	marks?: ReadonlySet<RowMark>;
	scrollTo?: { row: number; n: number } | null;
	split: boolean;
	model?: PatchModel;
	expand?: PatchExpand;
}): ReactNode {
	const { t } = useTranslation();
	const { lines, classes } = useMemo(() => diffRows(patch, true), [patch]);
	const parsed = useMemo(() => model ?? patchModel(patch), [model, patch]);
	const context = expand?.context;
	const probe = useRef<HTMLDivElement>(null);
	const rowPx = useRowPx(probe);
	const layout = useMemo<PatchLayout>(() => {
		const gaps =
			context === undefined ? undefined : hiddenGaps(parsed.lines, context);
		const rows = displayRows(
			parsed.lines,
			split,
			// 被截断的补丁末尾不是文件末尾，再展开只会挤掉更多改动
			gaps && truncated ? { ...gaps, tail: false } : gaps,
		);
		return {
			id: ++layoutSeq,
			lines: parsed.lines,
			rows,
			at: displayIndex(rows, parsed.lines.length),
			rowPx,
		};
	}, [parsed, split, context, truncated, rowPx]);
	const { rows } = layout;
	const widest = useMemo(
		() => (split ? undefined : widestLine(lines).text),
		[lines, split],
	);

	const pairs = useMemo(() => changePairs(parsed.lines), [parsed]);
	/** 一行去掉前缀后的内容，与 `diffRows` 同样换掉制表符与 ANSI 转义 */
	const contentOf = (row: number) =>
		replaceTabs(stripAnsi((parsed.raw[row] ?? "").slice(1)));
	// 只对挂载到的行求单词级差异，按删除行记下结果（来回切换单栏 / 并排不重算）。
	// 每次渲染只算一批，没轮到的行先整行着色，下面的 effect 再安排一次渲染接着算
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换补丁即清空
	const words = useMemo(() => new Map<number, WordDiff | null>(), [parsed]);
	const batch = { left: WORD_DIFF_BATCH_CELLS, deferred: false };
	const wordsOf = (row: number): readonly CharRange[] | undefined => {
		const other = pairs.get(row);
		if (other === undefined) return undefined;
		const isDel = parsed.lines[row]?.kind === "del";
		const [d, a] = isDel ? [row, other] : [other, row];
		let w = words.get(d);
		if (w === undefined && !batch.deferred) {
			w = wordDiff(contentOf(d), contentOf(a), batch);
			if (w === undefined) batch.deferred = true;
			else words.set(d, w);
		}
		return isDel ? w?.del : w?.add;
	};

	const sizeOf = (i: number) =>
		rows[i]?.kind === "expand" ? rowPx + EXPAND_EXTRA_PX : rowPx;
	const getItemKey = useCallback(
		(i: number) => {
			const r = layout.rows[i];
			// 展开钮按次序认：展开之后焦点留在原处
			if (r?.kind === "expand") return `x${r.id}`;
			return split ? `${layout.id}:${i}` : i;
		},
		[layout, split],
	);
	const virtualizer = useVirtualizer<HTMLDivElement, HTMLDivElement>({
		count: rows.length,
		getScrollElement: () => scrollRef.current,
		estimateSize: sizeOf,
		getItemKey,
		measureElement: (el) => el.offsetHeight || sizeOf(Number(el.dataset.index)),
		overscan: OVERSCAN,
	});
	const total = virtualizer.getTotalSize();

	const placed = useRef<{
		layout: PatchLayout;
		items: readonly VirtualItem[];
	} | null>(null);
	const [, repaint] = useState(0);
	useLayoutEffect(() => {
		const prev = placed.current;
		const next = { layout, items: virtualizer.measurementsCache };
		placed.current = next;
		const el = scrollRef.current;
		if (!prev || !el || prev.layout === layout) return;
		// 用虚拟列表记着的偏移：内容变短时元素的 scrollTop 此刻可能已被钳住
		const top = virtualizer.scrollOffset ?? el.scrollTop;
		// 停在顶端时换字号（含首次量到行高）仍停在顶端
		if (top <= 0 && prev.layout.rowPx !== rowPx) return;
		const shift = anchorShift(prev, next, top, el.clientHeight);
		if (shift === 0) return;
		el.scrollTop = Math.max(0, top + shift);
		// 等滚动事件要到下一帧：先按新位置再画一次，不闪空白
		virtualizer.scrollOffset = el.scrollTop;
		repaint((n) => n + 1);
	});

	useEffect(() => {
		if (!batch.deferred) return;
		const id = setTimeout(() => repaint((n) => n + 1));
		return () => clearTimeout(id);
	});

	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在请求序号变化时滚动
	useEffect(() => {
		if (scrollTo)
			virtualizer.scrollToIndex(layout.at[scrollTo.row] ?? 0, {
				align: "center",
			});
	}, [scrollTo?.n]);

	/** 并排的一格：行号与增删号在伪元素里（不进选区），正文去掉前缀。 */
	const cell = (row: number | null, side: ReviewSide): ReactNode => {
		if (row === null)
			return <div className="tv-diff-cell tv-diff-cell--void" />;
		const p = parsed.lines[row];
		const kind = p?.kind;
		const no = side === "old" ? p?.old : p?.new;
		return (
			<div
				data-row={row}
				data-side={side}
				data-no={
					no === undefined
						? ""
						: `${no} ${kind === "add" ? "+" : kind === "del" ? "−" : " "}`
				}
				// 上下文行两侧都显示：标记画在评论所在的那一侧
				data-comment={marks?.has(`${side}:${row}`) ? "" : undefined}
				data-ctx-touch=""
				className={`tv-diff-cell${kind === "add" || kind === "del" ? ` tv-diff-row--${kind}` : kind === "note" ? " tv-diff-row--hunk" : ""}`}
			>
				{kind === "note"
					? lines[row]
					: highlight(contentOf(row), wordsOf(row), 0) || " "}
			</div>
		);
	};

	return (
		<div className="tv-out relative">
			{/* 行高探针：借 `.tv-diff` 的字号，放在行容器外面（它的子元素都是显示行） */}
			<div
				ref={probe}
				aria-hidden
				className="tv-diff pointer-events-none invisible absolute"
				style={{ height: "1.5em", padding: 0 }}
			/>
			{/* 并排时按下记住从哪一侧开始拖选，另一侧不进选区 */}
			<div
				className={`tv-diff${split ? " tv-diff--split" : ""}`}
				data-testid="diff-rows"
				data-rows={lines.length}
				data-widest={widest}
				onPointerDown={
					split
						? (e) => {
								if (e.button !== 0 || !(e.target instanceof Element)) return;
								const side = e.target
									.closest("[data-side]")
									?.getAttribute("data-side");
								if (side) e.currentTarget.dataset.selectSide = side;
								else delete e.currentTarget.dataset.selectSide;
							}
						: undefined
				}
				style={{
					position: "relative",
					overflow: "visible",
					height: total + 10,
				}}
			>
				{virtualizer.getVirtualItems().map((v) => {
					const r = rows[v.index];
					if (!r) return null;
					const place = {
						position: "absolute",
						top: 5,
						left: 0,
						transform: `translateY(${v.start}px)`,
					} as const;
					if (r.kind === "expand")
						return expand ? (
							<div
								key={v.key}
								data-index={v.index}
								className="tv-diff-expand"
								style={{ ...place, width: "100%", height: v.size }}
							>
								<button
									type="button"
									data-diff-expand=""
									disabled={expand.busy || expand.context >= DIFF_CONTEXT_MAX}
									onClick={expand.onExpand}
								>
									{expand.context >= DIFF_CONTEXT_MAX
										? t("changes.diff.expandMax", { n: DIFF_CONTEXT_MAX })
										: t("changes.diff.expand", {
												n: Math.min(
													DIFF_CONTEXT_STEP,
													DIFF_CONTEXT_MAX - expand.context,
												),
											})}
								</button>
								{r.hidden !== null && (
									<span>{t("changes.diff.hidden", { n: r.hidden })}</span>
								)}
							</div>
						) : null;
					if (r.kind === "pair")
						return (
							<div
								key={v.key}
								ref={virtualizer.measureElement}
								data-index={v.index}
								className="tv-diff-pair"
								style={{
									...place,
									width: "100%",
									minHeight: rowPx,
									lineHeight: `${rowPx}px`,
								}}
							>
								{cell(r.left, "old")}
								{cell(r.right, "new")}
							</div>
						);
					const cls = classes[r.row] ?? "";
					const text = lines[r.row] ?? "";
					const marked =
						marks?.has(`old:${r.row}`) || marks?.has(`new:${r.row}`);
					return (
						<div
							key={v.key}
							ref={split ? virtualizer.measureElement : undefined}
							data-index={v.index}
							data-row={r.row}
							data-comment={marked ? "" : undefined}
							data-ctx-touch=""
							className={`tv-diff-row${cls ? ` tv-diff-row${cls}` : ""}`}
							style={{
								...place,
								...(split
									? {
											width: "100%",
											minHeight: rowPx,
											whiteSpace: "pre-wrap",
											overflowWrap: "anywhere",
										}
									: {
											minWidth: "100%",
											width: "max-content",
											height: rowPx,
										}),
								lineHeight: `${rowPx}px`,
								// 有待改评论的行：左侧一道强调色
								boxShadow: marked
									? "inset 3px 0 0 var(--color-accent)"
									: undefined,
							}}
						>
							{highlight(
								text,
								wordsOf(r.row),
								text.length - contentOf(r.row).length,
							) || " "}
						</div>
					);
				})}
			</div>
		</div>
	);
}
