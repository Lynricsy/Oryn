/**
 * 连续审阅：几组文件的改动连成一页，从头滚到尾。整页一个虚拟列表，只挂视口附近的行；内容滚到附近才取。
 * 文件头吸顶、能单独收起；锁文件、生成的文件和改动太多的先收着。展开上下文、上面的文件加载完时阅读位置不动。
 * 数据由 `DiffSource` 给（本轮快照、某个提交……），这里只读。
 */
import {
	defaultRangeExtractor,
	useVirtualizer,
	type VirtualItem,
} from "@tanstack/react-virtual";
import {
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import { highlightLinesSync, useLanguagesReady } from "../../lib/highlight";
import { useBreakpoint } from "../../lib/viewport";
import { insertIntoComposer } from "../../state/composer-drafts";
import type { ReviewSide } from "../../state/review-drafts";
import {
	languageFromPath,
	replaceTabs,
	stripAnsi,
} from "../../tool-render/util";
import "../../tool-render/tool-render.css";
import { showToast } from "../../state/toasts";
import { useWidthAtLeast } from "../files/hooks";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import {
	Button,
	describeError,
	IconButton,
	Menu,
	type MenuItem,
} from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import {
	changeStarts,
	foldedByDefault,
	markHtml,
	type PatchParts,
	type SideTexts,
	type StackBody,
	type StackRow,
	sameNameDirs,
	sideTexts,
	stackRowKey,
	stackRows,
} from "./diff-stack";
import {
	DIFF_SPLIT_MIN_WIDTH,
	DiffSplitToggle,
	useDiffSplit,
} from "./diff-view";
import {
	type DiffSource,
	formatPatchQuote,
	patchModel,
	patchSelection,
	type SelectedRows,
	selectedRows,
	useRowPx,
	widestLine,
} from "./FileDiff";
import { FileLane } from "./FileLane";
import {
	DIFF_CONTEXT,
	DIFF_CONTEXT_MAX,
	DIFF_CONTEXT_STEP,
	type GitFileChange,
	type GitFileDiff,
	isAbort,
} from "./git";
import { PopNote } from "./PopNote";
import { changePairs } from "./patch-layout";
import { StatusWord } from "./TurnChangesCard";
import {
	type CharRange,
	WORD_DIFF_BATCH_CELLS,
	type WordDiff,
	wordDiff,
} from "./word-diff";

export interface DiffGroup {
	source: DiffSource;
	files: readonly GitFileChange[];
	/** 文件太多，没有全列出来 */
	truncated?: boolean;
	/** 文件名后面的标记（已撤回……） */
	badge?(file: GitFileChange): ReactNode;
}

interface StackFile {
	key: string;
	group: DiffGroup;
	file: GitFileChange;
}

const HEAD_PX = 40;
const NOTE_PX = 40;
const GAP_PX = 28;
/** 窗口上下多挂这么多行。 */
const OVERSCAN = 30;
/** 滚动停下这么久才取经过的文件：拖着滚动条掠过的不取。 */
const LOAD_DELAY_MS = 80;
/** 同时最多取几个文件。 */
const MAX_LOADING = 4;
/** 这么宽才在旁边一直列出文件。 */
const LIST_MIN_WIDTH = 860;
/** 显示新旧两列行号的宽度；更窄只显示一列。 */
const TWO_NUMBERS_WIDTH = 640;
/** 文件数写全的宽度；更窄只写「1 / 34」。 */
const ROOMY_WIDTH = 560;
/** 抬头里的操作带文字的宽度；更窄只留图标。 */
const ACTION_LABEL_WIDTH = 400;

const NO_LINES: PatchParts["lines"] = [];

interface Loaded {
	diff: GitFileDiff;
	parts: PatchParts | null;
	/** 最长一行占几个字宽 */
	columns: number;
	context: number;
}

/** 各文件的内容：按需取，展开上下文时换成更宽的一份。 */
function useStackDiffs(files: readonly StackFile[]) {
	const { t } = useTranslation();
	const [state, setState] = useState<
		ReadonlyMap<string, Loaded | { error: unknown }>
	>(() => new Map());
	const live = useRef(new Map<string, AbortController>());
	const queue = useRef<string[]>([]);
	const byKey = useMemo(() => new Map(files.map((f) => [f.key, f])), [files]);
	const latest = useRef({ byKey, state, t });
	latest.current = { byKey, state, t };
	useEffect(() => {
		const all = live.current;
		return () => {
			for (const c of all.values()) c.abort();
			all.clear();
		};
	}, []);

	const start = useCallback((key: string, context: number) => {
		const f = latest.current.byKey.get(key);
		if (!f) return;
		live.current.get(key)?.abort();
		const ctl = new AbortController();
		live.current.set(key, ctl);
		const settle = (v: Loaded | { error: unknown }) => {
			if (live.current.get(key) !== ctl) return;
			live.current.delete(key);
			setState((s) => new Map(s).set(key, v));
		};
		f.group.source
			.load(f.file, ctl.signal, context === DIFF_CONTEXT ? undefined : context)
			.then(
				(diff) => {
					const parts =
						diff.kind === "text" && diff.patch !== ""
							? patchModel(diff.patch)
							: null;
					const columns = parts ? widestLine(shownLines(parts)).columns : 0;
					settle({ diff, parts, columns, context });
				},
				(error) => {
					if (ctl.signal.aborted && isAbort(error)) return;
					const { state, t } = latest.current;
					const kept = state.get(key);
					if (!kept || !("diff" in kept)) return settle({ error });
					// 展开失败：留着手上的内容
					live.current.delete(key);
					showToast({
						tone: "err",
						text: t("changes.diff.expandFailed", {
							error: describeError(error, t),
						}),
					});
				},
			);
	}, []);
	const pump = useCallback(() => {
		while (live.current.size < MAX_LOADING) {
			const key = queue.current.shift();
			if (key === undefined) return;
			if (!live.current.has(key) && !latest.current.state.has(key))
				start(key, DIFF_CONTEXT);
		}
	}, [start]);
	// 取完一个，接着取排在后面的
	// biome-ignore lint/correctness/useExhaustiveDependencies: state 变了就是取完了一个
	useEffect(pump, [state, pump]);
	/** 换成现在要看的这几个；还没轮到的旧请求不再取。 */
	const want = useCallback(
		(keys: readonly string[]) => {
			queue.current = [...keys];
			pump();
		},
		[pump],
	);
	const retry = useCallback(
		(key: string) => {
			setState((s) => {
				const next = new Map(s);
				next.delete(key);
				return next;
			});
			start(key, DIFF_CONTEXT);
		},
		[start],
	);
	return { state, want, start, retry };
}

/** 取过的文件里着色、单词差异的缓存；换了补丁就是新的一份。 */
class Paint {
	readonly pairs: Map<number, number>;
	readonly words = new Map<number, WordDiff | null>();
	#sides: { ready: number; old: string[] | null; new: string[] | null } | null =
		null;
	#texts: SideTexts | null = null;
	readonly parts: PatchParts;
	readonly lang: string | null;
	constructor(parts: PatchParts, lang: string | null) {
		this.parts = parts;
		this.lang = lang;
		this.pairs = changePairs(parts.lines);
	}
	text(row: number): string {
		return replaceTabs(stripAnsi((this.parts.raw[row] ?? "").slice(1)));
	}
	/** 着好色的一行；语言没加载、认不出或太长时为 null。 */
	html(row: number, ready: number): string | null {
		this.#texts ??= sideTexts(this.parts, (i) => this.text(i));
		const t = this.#texts;
		if (this.#sides?.ready !== ready)
			this.#sides = {
				ready,
				old: highlightLinesSync(t.old, this.lang),
				new: highlightLinesSync(t.new, this.lang),
			};
		const at = t.at.get(row);
		return at ? (this.#sides[at[0]]?.[at[1]] ?? null) : null;
	}
	/** 这一行里真正改动的字；`batch` 用完时先不标，等下一次渲染。 */
	ranges(
		row: number,
		batch: { left: number; deferred: boolean },
	): readonly CharRange[] | undefined {
		const other = this.pairs.get(row);
		if (other === undefined) return undefined;
		const isDel = this.parts.lines[row]?.kind === "del";
		const [d, a] = isDel ? [row, other] : [other, row];
		let w = this.words.get(d);
		if (w === undefined && !batch.deferred) {
			w = wordDiff(this.text(d), this.text(a), batch);
			if (w === undefined) batch.deferred = true;
			else this.words.set(d, w);
		}
		return isDel ? w?.del : w?.add;
	}
}

const ESCAPES: Record<string, string> = {
	"&": "&amp;",
	"<": "&lt;",
	">": "&gt;",
};
const escapeHtml = (s: string) => s.replace(/[&<>]/g, (c) => ESCAPES[c] ?? c);

export function DiffStack({
	groups,
	initial,
	threadId,
	lead,
	bar,
	countHint,
	action,
	menu,
	notice,
	intro,
	footer,
	empty,
}: {
	groups: readonly DiffGroup[];
	/** 打开时先看的文件，`repo` 同 `DiffSource.repo`；换一个时由调用方换 `key` 重挂 */
	initial?: { repo?: string; path: string };
	/** 给出时，选中或右键代码可以引用到这个对话的输入框 */
	threadId?: string;
	/** 抬头最左边：返回、标题；`compact` 时放不下长标题 */
	lead?: ReactNode | ((compact: boolean) => ReactNode);
	/** 外面那一行里留给抬头的位置：放进去，自己不再占一行 */
	bar?: HTMLElement | null;
	/** 文件数的说明，点一下弹出来 */
	countHint?: string;
	/** 抬头右边的操作；`compact` 时放不下文字 */
	action?(compact: boolean): ReactNode;
	/** 「更多」菜单里追加的项 */
	menu?: MenuItem[];
	/** 抬头与代码之间的提示 */
	notice?: ReactNode;
	/** 第一个文件上面的内容（提交标题与说明），跟代码一起滚；没有文件时也显示 */
	intro?: ReactNode;
	/** 手机底部的操作，和上一处、下一处排成一条 */
	footer?: ReactNode;
	/** 一个文件也没有时显示 */
	empty?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const hostRef = useRef<HTMLDivElement>(null);
	const scrollRef = useRef<HTMLDivElement | null>(null);
	const introRef = useRef<HTMLDivElement>(null);
	const introPx = useHeight(introRef);
	const probe = useRef<HTMLDivElement>(null);
	const rowPx = useRowPx(probe);
	const listed = useWidthAtLeast(hostRef, LIST_MIN_WIDTH, LIST_MIN_WIDTH);
	const paneRef = useRef<HTMLDivElement>(null);
	const splitFits = useWidthAtLeast(
		paneRef,
		DIFF_SPLIT_MIN_WIDTH,
		DIFF_SPLIT_MIN_WIDTH,
	);
	const twoNumbers = useWidthAtLeast(paneRef, TWO_NUMBERS_WIDTH);
	/** 手机宽度全给代码；行号仍能从引用里带出 */
	const numbers = !phone;
	const split = useDiffSplit() && splitFits;
	const labelled = useWidthAtLeast(
		hostRef,
		ACTION_LABEL_WIDTH,
		ACTION_LABEL_WIDTH,
	);
	const roomy = useWidthAtLeast(hostRef, ROOMY_WIDTH, ROOMY_WIDTH);
	const [listOpen, setListOpen] = useState(false);

	const files = useMemo(
		() =>
			groups.flatMap((group) =>
				group.files.map(
					(file): StackFile => ({
						key: `${group.source.key}\0${group.source.repo}\0${file.path}`,
						group,
						file,
					}),
				),
			),
		[groups],
	);
	const startAt = initial
		? files.findIndex(
				(f) =>
					f.file.path === initial.path &&
					(initial.repo === undefined || f.group.source.repo === initial.repo),
			)
		: -1;
	const [folds, setFolds] = useState<Readonly<Record<string, boolean>>>(() => {
		const f = files[startAt];
		return f ? { [f.key]: false } : {};
	});
	const isFolded = (f: StackFile) =>
		folds[f.key] ?? (f.file.binary || foldedByDefault(f.file));
	const { state, want, start, retry } = useStackDiffs(files);

	const bodies = files.map((f): StackBody => {
		if (isFolded(f)) return { state: "folded" };
		const s = state.get(f.key);
		if (!s) return { state: "loading" };
		return "error" in s
			? { state: "error", error: s.error }
			: { state: "ready", ...s };
	});
	// 没变的文件用回上一次的行，几十个文件时来一个只重排一个
	const cache = useRef(
		new Map<
			string,
			{
				f: number;
				split: boolean;
				sig: unknown;
				rows: StackRow[];
				keys: string[];
			}
		>(),
	);
	const parts = files.map((f, i) => {
		const body = bodies[i] as StackBody;
		const sig = body.state === "ready" ? state.get(f.key) : body.state;
		const hit = cache.current.get(f.key);
		if (hit && hit.f === i && hit.split === split && hit.sig === sig)
			return hit;
		const rows = stackRows(i, body, split);
		const lines = body.state === "ready" ? body.parts?.lines : undefined;
		const made = {
			f: i,
			split,
			sig,
			rows,
			keys: rows.map((r) => stackRowKey(r, f.key, lines)),
		};
		cache.current.set(f.key, made);
		return made;
	});
	const lastParts = useRef<typeof parts>([]);
	const same =
		parts.length === lastParts.current.length &&
		parts.every((p, i) => p === lastParts.current[i]);
	const flat = useRef<{ rows: StackRow[]; keys: string[]; heads: number[] }>({
		rows: [],
		keys: [],
		heads: [],
	});
	if (!same) {
		const rows = parts.flatMap((p) => p.rows);
		const heads: number[] = [];
		rows.forEach((r, i) => {
			if (r.kind === "head") heads.push(i);
		});
		flat.current = { rows, keys: parts.flatMap((p) => p.keys), heads };
		lastParts.current = parts;
	}
	const { rows, keys, heads } = flat.current;

	const paints = useRef(new Map<string, Paint>());
	const paintOf = (f: number): Paint | null => {
		const file = files[f];
		const s = file && state.get(file.key);
		if (!file || !s || !("parts" in s) || !s.parts) return null;
		const hit = paints.current.get(file.key);
		if (hit?.parts === s.parts) return hit;
		const made = new Paint(s.parts, languageFromPath(file.file.path));
		paints.current.set(file.key, made);
		return made;
	};

	const sizeOf = (i: number): number => {
		const r = rows[i];
		if (!r) return rowPx;
		if (r.kind === "head") return HEAD_PX;
		if (r.kind === "gap") return GAP_PX;
		if (r.kind !== "note") return rowPx;
		if (r.note !== "loading") return NOTE_PX;
		// 还没取到：按增减行数估，滚动条不会差太多
		const f = files[r.f]?.file;
		const n = (f?.additions ?? 0) + (f?.deletions ?? 0);
		return Math.max(4, Math.min(n + 8, 400)) * rowPx;
	};
	const getItemKey = useCallback((i: number) => keys[i] ?? i, [keys]);
	const stuck = useRef(-1);
	const virtualizer = useVirtualizer<HTMLDivElement, HTMLDivElement>({
		count: rows.length,
		getScrollElement: () => scrollRef.current,
		estimateSize: sizeOf,
		getItemKey,
		measureElement: (el) => el.offsetHeight || sizeOf(Number(el.dataset.index)),
		overscan: OVERSCAN,
		scrollPaddingStart: HEAD_PX,
		scrollMargin: introPx,
		initialRect: { width: 0, height: 600 },
		// 正在看的文件的头一直挂着，吸在顶上
		rangeExtractor: (range) => {
			stuck.current = heads.findLast((h) => h <= range.startIndex) ?? -1;
			const list = defaultRangeExtractor(range);
			return stuck.current >= 0 && !list.includes(stuck.current)
				? [stuck.current, ...list]
				: list;
		},
	});
	// 字号变了：整页重排
	// biome-ignore lint/correctness/useExhaustiveDependencies: rowPx 变了才重排
	useLayoutEffect(() => virtualizer.measure(), [rowPx, virtualizer]);
	// 上面的内容变高变矮（重新折行、图片加载完）：正在读的代码留在原处
	const introWas = useRef(introPx);
	useLayoutEffect(() => {
		const el = scrollRef.current;
		const was = introWas.current;
		introWas.current = introPx;
		if (el && was > 0 && el.scrollTop >= was) el.scrollTop += introPx - was;
	}, [introPx]);
	const items = virtualizer.getVirtualItems();
	const measured = virtualizer.measurementsCache;

	// 行变了（上面的文件加载完、展开、收起、换排版）：视口里第一条还在的行留在原处
	const placed = useRef<{ keys: string[]; starts: typeof measured }>({
		keys: [],
		starts: [],
	});
	/** 收起时对着文件头，不跟着被收掉的代码走 */
	const holdKey = useRef<string | null>(null);
	useLayoutEffect(() => {
		const el = scrollRef.current;
		const prev = placed.current;
		placed.current = { keys, starts: virtualizer.measurementsCache };
		if (!el || prev.keys.length === 0 || prev.keys === keys) return;
		const at = new Map(keys.map((k, i) => [k, i]));
		const top = el.scrollTop;
		const hold = holdKey.current;
		holdKey.current = null;
		if (top <= 0) return;
		if (hold !== null) {
			const i = at.get(hold);
			const s = i === undefined ? undefined : placed.current.starts[i]?.start;
			// 文件头正吸在顶上时，收起后让它回到自己的位置
			if (s !== undefined && s < top) el.scrollTop = s;
			return;
		}
		for (let i = 0; i < prev.keys.length; i++) {
			const was = prev.starts[i];
			if (!was || was.end <= top + HEAD_PX) continue;
			const k = prev.keys[i] as string;
			const loading = k.endsWith("\0loading");
			// 只露出占位的尾巴（往上滚时）：跟着它下面那一行
			if (loading && was.start < top && was.end < top + el.clientHeight)
				continue;
			// 停在占位上：内容从占位的开头往下长，跟着它的文件头
			const from = loading ? i - 1 : i;
			const j = at.get(prev.keys[from] ?? "");
			const now = j === undefined ? undefined : placed.current.starts[j];
			if (!now) continue;
			const by = now.start - (prev.starts[from]?.start ?? now.start);
			if (by !== 0) el.scrollTop = top + by;
			return;
		}
	});

	// 取视口前后各一屏的文件，再多取后面一个
	const view = scrollRef.current?.clientHeight || 600;
	const at = virtualizer.scrollOffset ?? 0;
	const near = [
		...new Set(
			items
				.filter((v) => v.end > at - view && v.start < at + view * 2)
				.map((v) => rows[v.index]?.f ?? 0),
		),
	];
	const ahead = files.findIndex(
		(f, i) => i > (near.at(-1) ?? -1) && !isFolded(f),
	);
	const wanted = [...near, ...(ahead >= 0 ? [ahead] : [])]
		.filter((i) => bodies[i]?.state === "loading")
		.map((i) => files[i]?.key ?? "");
	const wantedKey = wanted.join("\n");
	// biome-ignore lint/correctness/useExhaustiveDependencies: wantedKey 即 wanted 的内容
	useEffect(() => {
		if (wanted.length === 0) return;
		const id = setTimeout(() => want(wanted), LOAD_DELAY_MS);
		return () => clearTimeout(id);
	}, [wantedKey, want]);

	const ready = useLanguagesReady(
		near.map((i) => languageFromPath(files[i]?.file.path ?? "")),
	);

	const goFile = useCallback(
		(i: number) => {
			const f = files[i];
			if (!f) return;
			setFolds((s) => ({ ...s, [f.key]: false }));
			setListOpen(false);
			// 展开后再滚：行已经排好
			requestAnimationFrame(() => {
				const at = flat.current.heads[i];
				if (at !== undefined)
					virtualizer.scrollToOffset(
						virtualizer.measurementsCache[at]?.start ?? 0,
					);
			});
		},
		[files, virtualizer],
	);
	// 只在打开时跳一次；它所在的仓库晚一点才列出来时，列出来再跳
	const went = useRef(false);
	useEffect(() => {
		if (went.current || startAt < 0) return;
		went.current = true;
		goFile(startAt);
	}, [startAt, goFile]);

	const starts = useMemo(
		() =>
			changeStarts(rows, (f) => {
				const s = files[f] && state.get(files[f].key);
				return s && "parts" in s ? (s.parts?.lines ?? NO_LINES) : undefined;
			}),
		[rows, files, state],
	);
	/** 上次跳到的地方：到底了滚不动时，接着它往下数 */
	const jumped = useRef<{ key: string; top: number } | null>(null);
	const jump = (dir: 1 | -1) => {
		const el = scrollRef.current;
		if (!el) return;
		const last = jumped.current;
		const from =
			last && Math.abs(last.top - el.scrollTop) < 2
				? keys.indexOf(last.key)
				: -1;
		const pos = (i: number) => measured[i]?.start ?? 0;
		// 代码停在文件头下面几行，留一点上文
		const lead = HEAD_PX + rowPx * 3;
		const edge = el.scrollTop > 0 ? el.scrollTop + lead + 1 : HEAD_PX;
		const to =
			from >= 0
				? dir > 0
					? starts.find((i) => i > from)
					: starts.findLast((i) => i < from)
				: dir > 0
					? starts.find((i) => pos(i) >= edge)
					: starts.findLast((i) => pos(i) < edge);
		if (to === undefined) return;
		const head = rows[to]?.kind === "head";
		const top = Math.max(0, pos(to) - (head ? 0 : lead));
		el.scrollTop = top;
		jumped.current = { key: keys[to] ?? "", top: el.scrollTop };
		setMark(keys[to] ?? null);
	};
	/** 刚跳到的那一行闪一下 */
	const [mark, setMark] = useState<string | null>(null);
	useEffect(() => {
		if (mark === null) return;
		const id = setTimeout(() => setMark(null), 1200);
		return () => clearTimeout(id);
	}, [mark]);

	const fold = (f: StackFile, v: boolean) => {
		holdKey.current = `${f.key}\0head`;
		setFolds((s) => ({ ...s, [f.key]: v }));
	};

	const quoteActions = (f: number, sel: SelectedRows): MenuItem[] => {
		const file = files[f];
		const s = file && state.get(file.key);
		if (!threadId || !file || !s || !("parts" in s) || !s.parts) return [];
		const picked = patchSelection(
			s.parts.raw,
			s.parts.lines,
			sel.from,
			sel.to,
			sel.side,
		);
		if (!picked) return [];
		const put = (prefix: string) => () =>
			insertIntoComposer(
				threadId,
				formatPatchQuote({
					prefix,
					path: file.file.path,
					repo: file.group.source.repo,
					sel: picked,
				}),
			);
		return [
			{
				key: "explainHere",
				icon: "sparkle",
				label: t("review.explainHere"),
				onSelect: put(t("review.quote.explainDiff")),
			},
			{
				key: "changeHere",
				icon: "edit",
				label: t("review.changeHere"),
				onSelect: put(t("review.quote.changeDiff")),
			},
		];
	};
	const fileAt = (el: Element) => {
		const f = el.closest<HTMLElement>("[data-f]")?.dataset.f;
		return f === undefined ? null : Number(f);
	};
	const ctxRef = useContextTarget<HTMLDivElement>({
		selection: (sel, req) => {
			const f = fileAt(sel.startEl);
			const rows = f !== null && f === fileAt(sel.endEl) && selectedRows(sel);
			return {
				threadId: req.askThreadId,
				text: sel.text,
				before: "",
				after: "",
				source: { kind: "diff", path: files[f ?? -1]?.file.path ?? "" },
				anchor: anchorOf(sel, req.x, req.y),
				// 跨文件的选区只能复制
				actions: rows && f !== null ? quoteActions(f, rows) : [],
			};
		},
		items: (req) => {
			const f = fileAt(req.target);
			const row = req.target.closest("[data-row]")?.getAttribute("data-row");
			if (f === null || !row) return null;
			const list = quoteActions(f, { from: Number(row), to: Number(row) });
			return list.length > 0 ? [{ key: "diffRow", items: list }] : null;
		},
	});
	const scrollHost = useCallback(
		(el: HTMLDivElement | null) => {
			scrollRef.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);

	/** 单栏时这个文件最长一行要多宽；并排时折行，不横向滚动 */
	const wideOf = (f: number): string | undefined => {
		const s = files[f] && state.get(files[f].key);
		return !split && s && "parts" in s && s.parts
			? `${s.columns + gutterCh + 2}ch`
			: undefined;
	};
	/** 各文件横向滑到哪了 */
	const offsets = useRef(new Map<string, number>());

	const batch = { left: WORD_DIFF_BATCH_CELLS, deferred: false };
	const [, again] = useState(0);
	useEffect(() => {
		if (batch.deferred) again((n) => n + 1);
	});
	const code = (f: number, row: number) => {
		const p = paintOf(f);
		if (!p) return "";
		const html = p.html(row, ready) ?? escapeHtml(p.text(row));
		return markHtml(html, p.ranges(row, batch)) || " ";
	};
	const lineOf = (f: number, row: number | null) => {
		const s = files[f] && state.get(files[f].key);
		return row !== null && s && "parts" in s ? s.parts?.lines[row] : undefined;
	};
	const sign = (kind: string | undefined) =>
		kind === "add" ? "+" : kind === "del" ? "−" : " ";
	/** 行号与增删号在伪元素里，不进选区 */
	const gutter = (f: number, row: number) => {
		const p = lineOf(f, row);
		const pad = (n: number | undefined) => String(n ?? "").padStart(4);
		if (!numbers) return ` ${sign(p?.kind)} `;
		return twoNumbers
			? `${pad(p?.old)} ${pad(p?.new)} ${sign(p?.kind)} `
			: `${pad(p?.new ?? p?.old)} ${sign(p?.kind)} `;
	};
	const gutterCh = numbers ? (twoNumbers ? 12 : 7) : 3;
	const tint = (kind: string | undefined) =>
		kind === "add" || kind === "del" || kind === "note"
			? ` tv-stack--${kind}`
			: "";

	const cell = (f: number, row: number | null, side: ReviewSide) => {
		if (row === null)
			return <div className="tv-diff-cell tv-diff-cell--void" />;
		const p = lineOf(f, row);
		const no = side === "old" ? p?.old : p?.new;
		return (
			<div
				data-row={row}
				data-side={side}
				data-no={no === undefined ? "" : `${no} ${sign(p?.kind)}`}
				data-ctx-touch=""
				className={`tv-diff-cell${tint(p?.kind)}`}
				// biome-ignore lint/security/noDangerouslySetInnerHtml: 着色输出，原文已转义
				dangerouslySetInnerHTML={{ __html: code(f, row) }}
			/>
		);
	};

	const head = (i: number) => {
		const f = files[i];
		if (!f) return null;
		const folded = bodies[i]?.state === "folded";
		const slash = f.file.path.lastIndexOf("/");
		return (
			<div className="sticky left-0 flex h-full w-[var(--stack-w)] items-center gap-1 border-border border-y bg-panel pr-3 pl-1.5 font-sans">
				<button
					type="button"
					aria-expanded={!folded}
					title={
						f.file.oldPath ? `${f.file.oldPath} → ${f.file.path}` : f.file.path
					}
					className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-sm px-1 text-left text-sm focus-visible:outline-2 focus-visible:outline-ring focus-visible:-outline-offset-2"
					onClick={() => fold(f, !folded)}
				>
					<Icon
						name="chevronDown"
						size={12}
						aria-hidden
						className={`shrink-0 text-faint transition-transform duration-150 ${folded ? "-rotate-90" : ""}`}
					/>
					<FileTypeIcon name={f.file.path} size={16} className="shrink-0" />
					<span className="min-w-0 shrink-[1] truncate font-medium text-fg">
						{f.file.path.slice(slash + 1)}
					</span>
					<StatusWord change={f.file} />
					{f.group.badge?.(f.file)}
					<span className="min-w-0 flex-1 shrink-[99] truncate text-faint text-xs">
						{groups.length > 1 && `${f.group.source.repo} · `}
						{f.file.path.slice(0, Math.max(0, slash))}
					</span>
				</button>
				<span className="flex shrink-0 gap-1.5 font-medium font-mono text-2xs tabular-nums">
					{f.file.binary ? (
						<span className="text-faint">{t("turnCard.binary")}</span>
					) : (
						<>
							{f.file.additions ? (
								<span className="text-ok">{`+${f.file.additions}`}</span>
							) : null}
							{f.file.deletions ? (
								<span className="text-err">{`−${f.file.deletions}`}</span>
							) : null}
						</>
					)}
				</span>
			</div>
		);
	};

	const note = (r: Extract<StackRow, { kind: "note" }>) => {
		const f = files[r.f];
		const body = bodies[r.f];
		if (r.note === "loading")
			return (
				<div className="p-3">
					<Skeleton variant="rows" count={3} />
				</div>
			);
		return (
			<div className="sticky left-0 flex h-full w-[var(--stack-w)] items-center gap-2 px-4 font-sans text-muted text-xs">
				<span className="min-w-0 truncate">
					{r.note === "error"
						? describeError(body?.state === "error" ? body.error : null, t)
						: r.note === "empty"
							? (modeChange(body) ??
								t(
									f?.file.status === "renamed"
										? "turnCard.renameOnly"
										: "turnCard.noText",
								))
							: r.note === "truncated"
								? t("changes.diff.truncated")
								: t(
										r.note === "binary"
											? "turnCard.binaryHint"
											: "turnCard.large",
									)}
				</span>
				{r.note === "error" && f && (
					<Button size="sm" variant="ghost" onClick={() => retry(f.key)}>
						{t("loadState.retry")}
					</Button>
				)}
			</div>
		);
	};

	const gap = (r: Extract<StackRow, { kind: "gap" }>, top: boolean) => {
		const f = files[r.f];
		const s = f && state.get(f.key);
		const context = s && "context" in s ? s.context : DIFF_CONTEXT;
		const max = context >= DIFF_CONTEXT_MAX;
		return (
			<button
				type="button"
				data-diff-expand=""
				disabled={max}
				className="tv-stack-gap sticky left-0 flex h-full w-[var(--stack-w)] items-center gap-2 px-3 text-left font-sans text-faint text-xs enabled:hover:bg-hover enabled:hover:text-fg"
				onClick={() =>
					f &&
					start(f.key, Math.min(DIFF_CONTEXT_MAX, context + DIFF_CONTEXT_STEP))
				}
			>
				<Icon name="unfold" size={12} aria-hidden />
				{t("changes.diff.expand", {
					// 两处改动之间的从两头各展开一截
					n: Math.min(
						r.hidden ?? DIFF_CONTEXT_STEP,
						DIFF_CONTEXT_STEP * (top || r.hidden === null ? 1 : 2),
					),
				})}
			</button>
		);
	};

	const width = useClientWidth(paneRef);
	const current = rows[stuck.current]?.f ?? 0;
	const dirs = useMemo(
		() => groups.map((g) => sameNameDirs(g.files.map((f) => f.path))),
		[groups],
	);
	const list = (
		<nav aria-label={t("diffStack.files")} className="py-1.5">
			{groups.map((g, gi) => (
				<section
					key={`${g.source.key}\0${g.source.repo}`}
					aria-label={g.source.repo}
					className="px-1.5"
				>
					{groups.length > 1 && (
						<h3 className="truncate px-2 py-1 font-medium text-2xs text-muted">
							{g.source.repo}
						</h3>
					)}
					<ul>
						{files.map((f, i) =>
							f.group === groups[gi] ? (
								<li key={f.key} data-stack-file={f.file.path}>
									<button
										type="button"
										aria-current={i === current}
										title={f.file.path}
										className={`flex h-8 pointer-coarse:h-10 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left text-sm transition-colors duration-150 ${i === current ? "bg-hover text-fg" : "text-muted hover:bg-hover/60 hover:text-fg"}`}
										onClick={() => goFile(i)}
									>
										<FileTypeIcon
											name={f.file.path}
											size={15}
											className="shrink-0"
										/>
										<span className="min-w-0 truncate">
											{f.file.path.slice(f.file.path.lastIndexOf("/") + 1)}
										</span>
										{dirs[gi]?.get(f.file.path) && (
											<span className="min-w-0 truncate text-faint text-xs">
												{dirs[gi].get(f.file.path)}
											</span>
										)}
										<StatusWord change={f.file} />
										<span className="ml-auto flex shrink-0 gap-1.5 font-mono text-2xs tabular-nums">
											{f.file.additions ? (
												<span className="text-ok">{`+${f.file.additions}`}</span>
											) : null}
											{f.file.deletions ? (
												<span className="text-err">{`−${f.file.deletions}`}</span>
											) : null}
										</span>
									</button>
								</li>
							) : null,
						)}
					</ul>
				</section>
			))}
		</nav>
	);

	/** 文件头放在整页里（要吸顶），代码按文件分到各自能左右滑的一层 */
	const stacked: (
		| { head: VirtualItem }
		| { f: number; top: number; height: number; items: VirtualItem[] }
	)[] = [];
	for (const v of items) {
		const r = rows[v.index];
		if (!r) continue;
		if (r.kind === "head") {
			stacked.push({ head: v });
			continue;
		}
		const last = stacked.at(-1);
		if (last && "f" in last && last.f === r.f) {
			last.items.push(v);
			continue;
		}
		const top = measured[(heads[r.f] ?? 0) + 1]?.start ?? v.start;
		const next = heads[r.f + 1];
		const end =
			next === undefined
				? introPx + virtualizer.getTotalSize()
				: (measured[next]?.start ?? v.end);
		stacked.push({ f: r.f, top, height: end - top, items: [v] });
	}
	const headRow = (v: VirtualItem) => {
		const r = rows[v.index];
		if (!r) return null;
		const pinned = v.index === stuck.current;
		const place = pinned
			? undefined
			: {
					position: "absolute" as const,
					top: 0,
					left: 0,
					transform: `translateY(${v.start - introPx}px)`,
				};

		return (
			<div
				key={v.key}
				data-index={v.index}
				data-stack-head={files[r.f]?.file.path}
				className={pinned ? "sticky top-0 z-10" : "z-[11]"}
				style={{ ...place, width: "100%", height: HEAD_PX }}
			>
				{head(r.f)}
			</div>
		);
	};
	const codeRow = (v: VirtualItem, from: number) => {
		const r = rows[v.index];
		if (!r || r.kind === "head") return null;
		const place = {
			position: "absolute" as const,
			top: 0,
			left: 0,
			transform: `translateY(${v.start - from}px)`,
		};
		if (r.kind === "gap" || r.kind === "note")
			return (
				<div
					key={v.key}
					data-index={v.index}
					data-stack-note={r.kind === "note" ? r.note : undefined}
					style={{ ...place, width: "100%", height: v.size }}
				>
					{r.kind === "gap"
						? gap(r, rows[v.index - 1]?.kind === "head")
						: note(r)}
				</div>
			);
		const here = mark !== null && keys[v.index] === mark ? "" : undefined;
		if (r.kind === "pair")
			return (
				<div
					key={v.key}
					ref={virtualizer.measureElement}
					data-index={v.index}
					data-f={r.f}
					data-here={here}
					className="tv-diff-pair"
					style={{
						...place,
						width: "100%",
						minHeight: rowPx,
						lineHeight: `${rowPx}px`,
					}}
				>
					{cell(r.f, r.left, "old")}
					{cell(r.f, r.right, "new")}
				</div>
			);
		const kind = lineOf(r.f, r.row)?.kind;
		return (
			<div
				key={v.key}
				data-index={v.index}
				data-f={r.f}
				data-row={r.row}
				data-here={here}
				data-gutter={gutter(r.f, r.row)}
				data-ctx-touch=""
				className={`tv-stack-row${tint(kind)}`}
				style={{
					...place,
					width: "100%",
					height: rowPx,
					lineHeight: `${rowPx}px`,
				}}
				// biome-ignore lint/security/noDangerouslySetInnerHtml: 着色输出，原文已转义
				dangerouslySetInnerHTML={{ __html: code(r.f, r.row) }}
			/>
		);
	};
	const anyOpen = bodies.some((b) => b.state !== "folded");
	const jumps = (
		<>
			<IconButton
				icon="chevronUp"
				label={t("diffStack.prev")}
				className={phone ? "size-11" : ""}
				onClick={() => jump(-1)}
			/>
			<IconButton
				icon="chevronDown"
				label={t("diffStack.next")}
				className={phone ? "size-11" : ""}
				onClick={() => jump(1)}
			/>
		</>
	);
	const count =
		files.length > 1
			? t("diffStack.at", { n: current + 1, count: files.length })
			: t("runReview.compare.summary", { count: 1 });
	const shortCount =
		!roomy && files.length > 1 ? `${current + 1} / ${files.length}` : count;
	const more: MenuItem[] = [
		...(files.length > 0
			? [
					{
						key: "fold",
						icon: anyOpen ? ("fold" as const) : ("unfold" as const),
						label: t(anyOpen ? "diffStack.foldAll" : "diffStack.unfoldAll"),
						onSelect: () => {
							const f = files[current];
							holdKey.current = f ? `${f.key}\0head` : null;
							setFolds(Object.fromEntries(files.map((x) => [x.key, anyOpen])));
						},
					},
				]
			: []),
		...(menu ?? []),
	];
	const toolbar = (
		<div
			role="toolbar"
			aria-label={t("diffStack.toolbar")}
			className={`flex shrink-0 items-center gap-0.5 ${bar ? "" : "h-11 border-border border-b pr-1.5 pl-2"}`}
		>
			{typeof lead === "function" ? lead(!roomy) : lead}
			{files.length > 0 &&
				(countHint ? (
					<PopNote
						align={bar ? "end" : "start"}
						trigger={(p) => (
							<button
								type="button"
								title={countHint}
								aria-label={count}
								className={`rounded-sm px-1.5 text-muted text-xs tabular-nums hover:text-fg ${phone ? "h-11" : "h-8"}`}
								{...p}
							>
								{shortCount}
							</button>
						)}
					>
						{countHint}
					</PopNote>
				) : (
					<span className="shrink-0 px-1.5 text-muted text-xs tabular-nums">
						{shortCount}
					</span>
				))}
			{!bar && <span className="flex-1" />}
			{!phone && files.length > 0 && jumps}
			{splitFits && files.length > 0 && <DiffSplitToggle />}
			{!listed && files.length > 1 && (
				<IconButton
					icon="sidebar"
					label={t("diffStack.files")}
					active={listOpen}
					aria-expanded={listOpen}
					onClick={() => setListOpen((v) => !v)}
				/>
			)}
			{!phone && action?.(!labelled)}
			{more.length > 0 && (
				<Menu
					trigger={(p) => (
						<IconButton {...p} icon="more" label={t("diffStack.more")} />
					)}
					items={more}
				/>
			)}
		</div>
	);
	return (
		<div
			ref={hostRef}
			data-diff-stack=""
			className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
		>
			{bar ? createPortal(toolbar, bar) : toolbar}
			{notice}
			<div className="relative flex min-h-0 flex-1">
				{listed && (
					<div className="w-64 shrink-0 overflow-y-auto border-border border-r">
						{list}
					</div>
				)}
				{!listed && listOpen && (
					<div className="absolute inset-0 z-20 overflow-y-auto bg-panel">
						{list}
					</div>
				)}
				<div ref={paneRef} className="min-w-0 flex-1">
					{files.length === 0 && !intro && empty}
					<div
						ref={scrollHost}
						data-diff-scroll=""
						hidden={files.length === 0 && !intro}
						className="relative h-full overflow-y-auto overflow-x-hidden [overflow-anchor:none]"
						style={{ ["--stack-w" as string]: `${width}px` }}
					>
						<div
							ref={probe}
							aria-hidden
							className="tv-diff pointer-events-none invisible absolute"
							style={{ height: "1.5em", padding: 0 }}
						/>
						{intro && <div ref={introRef}>{intro}</div>}
						{files.length === 0 && intro && empty}
						<div
							data-testid="diff-rows"
							className={`tv-card tv-diff tv-stack${split ? " tv-diff--split" : ""}`}
							style={{
								height: virtualizer.getTotalSize(),
								["--gutter" as string]: `${gutterCh}ch`,
							}}
							onPointerDown={
								split
									? (e) => {
											if (e.button !== 0 || !(e.target instanceof Element))
												return;
											const side = e.target
												.closest("[data-side]")
												?.getAttribute("data-side");
											if (side) e.currentTarget.dataset.selectSide = side;
											else delete e.currentTarget.dataset.selectSide;
										}
									: undefined
							}
						>
							{stacked.map((g) =>
								"head" in g ? (
									headRow(g.head)
								) : (
									<FileLane
										key={files[g.f]?.key}
										name={files[g.f]?.key ?? ""}
										top={g.top - introPx}
										height={g.height}
										content={wideOf(g.f)}
										offsets={offsets.current}
									>
										{g.items.map((v) => codeRow(v, g.top))}
									</FileLane>
								),
							)}
						</div>
						{groups.some((g) => g.truncated) && (
							<p className="sticky left-0 w-[var(--stack-w)] px-4 py-3 text-muted text-xs">
								{t("runReview.compare.truncated")}
							</p>
						)}
					</div>
				</div>
			</div>
			{phone && (footer || files.length > 0) && (
				<div className="flex min-h-12 shrink-0 items-center gap-1 border-border border-t px-3 py-1.5">
					<div className="flex min-w-0 flex-1 items-center">{footer}</div>
					{files.length > 0 && jumps}
				</div>
			)}
		</div>
	);
}

/** 要显示的行：不含原始文件头与 `@@`。 */
function shownLines({ raw, lines }: PatchParts): string[] {
	return raw.filter((_, i) => {
		const kind = lines[i]?.kind;
		return kind !== "meta" && kind !== "hunk";
	});
}

/** 只改了权限的文件：`100644 → 100755`。 */
function modeChange(body: StackBody | undefined): string | undefined {
	if (body?.state !== "ready") return undefined;
	const mode = (which: string) =>
		body.parts?.raw.find((l) => l.startsWith(which))?.slice(which.length);
	const from = mode("old mode ");
	const to = mode("new mode ");
	return from && to ? `${from} → ${to}` : undefined;
}

/** 元素的高度，没有内容时是 0。 */
function useHeight(ref: { current: HTMLElement | null }): number {
	const [h, setH] = useState(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const read = () => setH(el.offsetHeight);
		read();
		const ro = new ResizeObserver(read);
		ro.observe(el);
		return () => ro.disconnect();
	}, [ref]);
	return h;
}

/** 可见宽度：代码横向滚动时，文件头与说明留在原处。 */
function useClientWidth(ref: { current: HTMLElement | null }): number {
	const [w, setW] = useState(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		setW(el.clientWidth);
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setW(el.clientWidth));
		ro.observe(el);
		return () => ro.disconnect();
	}, [ref]);
	return w;
}
