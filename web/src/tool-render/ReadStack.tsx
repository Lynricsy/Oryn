/**
 * 连着读的文件。每个文件是一张小纸片，半遮着叠在一起；点一张，它从原位放大成这份文件的完整预览，
 * 停在 agent 读到的那几行，其余内容淡下去但仍能滚动看。收起时回到原来的位置。
 */

import {
	type CSSProperties,
	type KeyboardEvent,
	memo,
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
import { useShallow } from "zustand/react/shallow";
import { useTranscriptContext } from "../components/transcript/context";
import { toolResultLike } from "../components/transcript/MessageView";
import { CopyButton } from "../components/ui/CopyButton";
import { FileTypeIcon } from "../components/ui/FileTypeIcon";
import { Icon } from "../components/ui/icons";
import { motionAllowed } from "../lib/motion";
import { callIdOf } from "../lib/tool-approval";
import {
	CLOSE_MS,
	cancelFold,
	FOLD_EASE,
	type FoldRun,
	HEAD_START,
	hiddenNow,
	keepRoom,
	OPEN_MS,
	playFold,
} from "../lib/use-expand";
import { useThread } from "../state/stores";
import type { LiveTool } from "../state/thread-reducer";
import { CodeLines, type CodeRow, PictureStrip, Shots } from "./parts";
import { OnSheet } from "./step-context";
import { dirOf, fileTitle, shortPath } from "./steps/file";
import { denialOf, failLines, filesOfCmd } from "./steps/info";
import { say } from "./steps/say";
import { Tile } from "./steps/tile";
import { useWholeFile } from "./steps/whole-file";
import {
	ReadCaption,
	ReadNotes,
	type ReadPaper,
	readPaper,
} from "./tools/read";
import type { ToolResultLike } from "./types";
import {
	isAbortedResult,
	isRecord,
	languageFromPath,
	replaceTabs,
	resultTextOf,
	stripAnsi,
} from "./util";

export interface ReadCall {
	id: string;
	/** 查看类命令（真）还是读文件（假） */
	run: boolean;
	args: unknown;
	intent: string | undefined;
	/** 从后面哪条消息并过来的 */
	from?: string | undefined;
	/** 产品原来的那张卡：命令点开后放在大纸上；纸片、大纸的右键菜单也是它的 */
	full: ReactNode;
}

/** 一次调用此刻的样子，和普通工具卡同一份来源。 */
interface CallState {
	result: ToolResultLike | undefined;
	/** 还没跑完时已有的输出 */
	partial: string;
	/** 被中断了：没有结果也不会再来，或结果是中断时补的 */
	cut: boolean;
	/** 在等主人批准 */
	asks: boolean;
	/** 原文另存着、只看得到节选：不和别的读取合 */
	trimmed: boolean;
}

interface Paper {
	key: string;
	/** 是哪几次调用 */
	calls: string[];
	/** 从后面哪条消息并过来的；空的是这一行自己的 */
	from: string;
	path: string;
	base: string;
	dir: string;
	reads: ReadPaper[];
	intents: string[];
	pending: boolean;
	asks: boolean;
	cut: boolean;
	folder: boolean;
	full: ReactNode;
	results: ToolResultLike[];
	/** 目录、网址、音视频这类：点开用产品原来的内容 */
	other?: boolean;
	/** 命令：纸面是说明和输出，点开是原来的卡 */
	run?: {
		lines: string[];
		/** 没跑通时的那句报错；跑通了为空 */
		why: string[];
		failed: boolean;
		file: string;
		/** 除了标题那个，还看了几个文件 */
		more: number;
	};
}

interface Seat {
	x: number;
	y: number;
	r: number;
}

const OPEN = { duration: OPEN_MS, easing: FOLD_EASE };
const CLOSE = { duration: CLOSE_MS, easing: FOLD_EASE };
/** 懒散，但不乱：固定的一组小角度，同一段每次打开都一样。 */
const TILT = [-2.6, 1.7, -1.1, 2.4, -1.9, 0.9, 2.1, -2.3];
const DRIFT = [5, 0, 7, 2, 6, 1, 4, 3];
/** 点开时，其余纸片退到后面，只露出名字这一条。 */
const TAB = 36;

function gather(
	calls: readonly ReadCall[],
	stateOf: (id: string) => CallState,
): Paper[] {
	const all: Paper[] = [];
	/** 同一个文件的几段合在一张上：键是路径；`seen` 是这张上已经读到的行 */
	const open = new Map<string, { paper: Paper; seen: Map<number, string> }>();
	for (const c of calls) {
		const { result, partial, cut, asks, trimmed } = stateOf(c.id);
		const base = {
			key: c.id,
			calls: [c.id],
			from: c.from ?? "",
			pending: !result && !cut,
			asks,
			cut,
			full: c.full,
			results: result ? [result] : [],
		};
		if (c.run) {
			const cmd = isRecord(c.args) ? String(c.args.command ?? "") : "";
			const files = filesOfCmd(cmd);
			// 认得出看的是哪个文件，就拿它当标题；认不出才用说明
			const title =
				files[0] ?? c.intent ?? cmd.replace(/^\s*cd\s+\S+\s*(?:&&|;)\s*/, "");
			const text = result ? resultTextOf(result) : partial;
			all.push({
				...base,
				path: title,
				base: files[0] ? fileTitle(files[0]) : title,
				dir: files[0] ? dirOf(files[0]) : "",
				reads: [],
				intents: files[0] && c.intent ? [c.intent] : [],
				folder: false,
				run: {
					lines: replaceTabs(stripAnsi(text))
						.split("\n")
						.filter(
							(l) =>
								l.trim() !== "" &&
								!/^\[(?:exit code|took|shell|next call)/.test(l),
						)
						.slice(0, 12),
					why: result?.isError === true && !cut ? failLines(result) : [],
					failed: result?.isError === true && !cut,
					file: files[0] ?? "",
					more: Math.max(0, files.length - 1),
				},
			});
			continue;
		}
		const read = readPaper(c.args, result);
		const path = shortPath(read.path);
		// 没读到的、图片目录、两次读到的同一行不一样：各是一张，谁也不盖住谁
		const joins =
			read.plain &&
			read.error === null &&
			read.images.length === 0 &&
			read.conflicts === 0 &&
			!cut &&
			!trimmed;
		const was = joins ? open.get(path) : undefined;
		if (was && agrees(was.seen, read)) {
			const old = was.paper;
			note(was.seen, read);
			old.reads.push(read);
			old.calls.push(c.id);
			if (result) old.results.push(result);
			if (c.intent && !old.intents.includes(c.intent))
				old.intents.push(c.intent);
			old.pending ||= base.pending;
			old.asks ||= asks;
			continue;
		}
		const paper: Paper = {
			...base,
			path,
			base: fileTitle(path),
			dir: dirOf(path),
			reads: [read],
			intents: c.intent ? [c.intent] : [],
			folder: read.folder,
			...(result &&
				read.error === null &&
				read.images.length === 0 &&
				!read.plain && { other: true }),
		};
		all.push(paper);
		if (joins) open.set(path, { paper, seen: note(new Map(), read) });
	}
	// 同一叠里有重名的，都带上一级目录
	const paths = all.map((p) => p.run?.file || p.path);
	return all.map((p, i) =>
		p.run && !p.run.file ? p : { ...p, base: fileTitle(paths[i] ?? "", paths) },
	);
}

/** 已经读到的行，这一次读到的还是同样的字。 */
const agrees = (seen: ReadonlyMap<number, string>, read: ReadPaper): boolean =>
	read.rows.every((row) => {
		const was = row.no == null ? undefined : seen.get(row.no);
		return was === undefined || same(was, row.text);
	});

function note(seen: Map<number, string>, read: ReadPaper) {
	for (const row of read.rows) if (row.no != null) seen.set(row.no, row.text);
	return seen;
}

const NONE: never[] = [];

/** 每次调用此刻怎样：结果还没入对话时看在途的那份；没人会再补结果的算中断。 */
function useCallStates(calls: readonly ReadCall[]): (id: string) => CallState {
	const ctx = useTranscriptContext();
	const own = !ctx.readOnly && !ctx.subSession;
	const left = useMemo(
		() => calls.filter((c) => !ctx.toolResults.has(c.id)).map((c) => c.id),
		[calls, ctx.toolResults],
	);
	// 只跟着这一堆里还没结果的那几次重画，别的工具在出输出时不动
	const mine = useThread(
		ctx.threadId,
		useShallow((s): readonly (LiveTool | undefined)[] =>
			own && left.length > 0 ? left.map((id) => s.liveTools[id]) : NONE,
		),
	);
	const asking = useThread(
		ctx.threadId,
		useShallow((s): readonly (string | undefined)[] =>
			own && left.length > 0
				? s.pendingUi.map(callIdOf).filter((id) => id && left.includes(id))
				: NONE,
		),
	);
	return useCallback(
		(id) => {
			const at = mine[left.indexOf(id)] ?? ctx.liveTools?.[id];
			const base = ctx.toolResults.get(id) ?? (at?.ended ? at.result : null);
			const found = toolResultLike(base);
			const result =
				found && at?.isError && !found.isError
					? { ...found, isError: true }
					: found;
			return {
				result,
				partial: result ? "" : resultTextOf(toolResultLike(at?.partialResult)),
				cut: result
					? isAbortedResult(result) ||
						(isRecord(result.details) &&
							result.details.orynInterrupted === true)
					: (!at || at.ended) && ctx.interruptedTools?.has(id) === true,
				asks: !result && asking.includes(id),
				trimmed: ctx.sessionFiles?.spotlight?.has(id) === true,
			};
		},
		[
			mine,
			left,
			asking,
			ctx.liveTools,
			ctx.toolResults,
			ctx.interruptedTools,
			ctx.sessionFiles,
		],
	);
}

function useWidth() {
	const ref = useRef<HTMLDivElement>(null);
	const [width, setWidth] = useState(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		setWidth(el.clientWidth);
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setWidth(el.clientWidth));
		ro.observe(el);
		return () => ro.disconnect();
	}, []);
	return [ref, width] as const;
}

/** 两行名字的高度 */
const DROP = 53;
/** 命令的纸：露出文件名、说明、还有几个这三行 */
const RUN_DROP = 59;

/** 每张纸片的位置：名字始终露着；一排放不下就再叠一排。 */
function seats(
	n: number,
	width: number,
	w: number,
	h: number,
	/** 下一排往下错多少：上一排的名字要露全 */
	drop: number,
	lazy: number,
) {
	// 名字是大标题：每张至少露出一个常见长度的文件名
	const reveal = w * (width < 520 ? 0.78 : 0.8);
	const most = Math.max(2, Math.floor((width - w - 12) / reveal) + 1);
	const rows = Math.ceil(n / most);
	// 各排匀着放，不让最后一张落单
	const per = Math.ceil(n / rows);
	const at: Seat[] = [];
	for (let i = 0; i < n; i++) {
		const row = Math.floor(i / per);
		const inRow = Math.min(per, n - row * per);
		const step = Math.min(
			w * 0.84,
			// 错开的那一排往右挪了 18，末尾那张别伸出去
			inRow > 1 ? (width - w - 12 - (row % 2) * 18) / (inRow - 1) : 0,
		);
		at.push({
			x: 6 + (i - row * per) * step + (row % 2) * 18,
			y: 5 + row * drop + (DRIFT[i % DRIFT.length] ?? 0) * lazy,
			r: (TILT[i % TILT.length] ?? 0) * lazy,
		});
	}
	// 到最低那张纸的底边为止，再留一点影子；下一行自己带着行间的空
	const low = at.reduce((m, s) => Math.max(m, s.y), 0);
	return {
		at,
		height: Math.ceil(low + h + 8),
		/** 最底下那一排有几张 */
		last: n - (rows - 1) * per,
	};
}

/**
 * 桌面高度变了（点开、收起、换一张）时，下面的步骤平滑跟上，标题那一行不动。
 * 返回的函数在改状态之前调：记下这一刻的高度。
 */
function useHeightFold(
	root: RefObject<HTMLDivElement | null>,
	{
		phase,
		height,
		onShut,
	}: {
		phase: "open" | "closing" | "shut";
		height: number;
		onShut: () => void;
	},
): () => void {
	const run = useRef<FoldRun | null>(null);
	/** 上一次排版的高度、合着时的高度 */
	const last = useRef(0);
	const shut = useRef(0);
	const settled = useRef(true);
	/** 这一帧开始时看到的高度；画过就清掉 */
	const unseen = useRef<number | null>(null);
	useLayoutEffect(() => () => cancelFold(run), []);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 桌面高度变了才要补
	useLayoutEffect(() => {
		const el = root.current;
		if (!el || (phase === "shut" && settled.current)) return;
		settled.current = phase === "shut";
		const full = el.offsetHeight;
		// 大纸刚排出来又量出更合适的高度：这一帧还没画，看到的仍是先前的高度
		const seen =
			unseen.current ??
			last.current - (run.current ? hiddenNow(run.current) : 0);
		unseen.current = seen;
		requestAnimationFrame(() => {
			unseen.current = null;
		});
		last.current = full;
		const from = full - seen;
		const to = phase === "closing" ? full - shut.current : 0;
		const still = !motionAllowed();
		if (still || Math.abs(from - to) < 1) {
			cancelFold(run);
			if (still) keepRoom(el, -from);
			if (phase === "closing") onShut();
			return;
		}
		const prev = run.current;
		run.current = null;
		const current = playFold({
			frame: el,
			clip: false,
			closing: phase === "closing",
			from,
			to,
			onDone: () => {
				if (run.current !== current) return;
				if (phase === "closing") onShut();
				else cancelFold(run);
			},
		});
		run.current = current;
		cancelFold({ current: prev });
	}, [root, phase, height, onShut]);
	return useCallback(() => {
		const el = root.current;
		if (!el) return;
		last.current = el.offsetHeight;
		if (settled.current) shut.current = last.current;
	}, [root]);
}

export function ReadStack({
	calls,
}: {
	calls: readonly ReadCall[];
}): ReactNode {
	const stateOf = useCallStates(calls);
	const papers = useMemo(() => gather(calls, stateOf), [calls, stateOf]);
	const [box, width] = useWidth();
	// 记的是哪一张，不是第几张：读着读着会多出一张来
	const [activeKey, setActive] = useState<string | null>(null);
	const [leavingKey, setLeaving] = useState<string | null>(null);
	const indexOf = (key: string | null): number | null => {
		const i = key === null ? -1 : papers.findIndex((p) => p.key === key);
		return i < 0 ? null : i;
	};
	const active = indexOf(activeKey);
	const leaving = indexOf(leavingKey);
	const phone = width > 0 && width < 520;
	const runs = papers.every((p) => p.run);
	const w = phone ? 166 : 188;
	const h = runs ? 66 : 100;
	const desk = useMemo(
		() =>
			seats(
				papers.length,
				width || 700,
				w,
				h,
				runs ? RUN_DROP : DROP,
				runs ? 0.32 : 1,
			),
		[papers.length, width, w, h, runs],
	);
	/** 内容短的，纸就小：键是哪一张 */
	const [fit, setFit] = useState<Record<string, number>>({});
	const most = Math.min(
		phone ? 440 : 460,
		typeof window === "undefined" ? 460 : Math.round(window.innerHeight * 0.58),
	);
	const sheetOf = (i: number | null) =>
		Math.min(
			most,
			fit[(i === null ? undefined : papers[i]?.key) ?? ""] ?? most,
		);
	const others = papers.length > 1 ? TAB : 0;
	const open = active !== null;
	/** 收起的那一段时间里，桌面还留着大纸的高度 */
	const onDesk = active ?? leaving;
	const deskH = onDesk === null ? desk.height : sheetOf(onDesk) + others + 6;
	const root = useRef<HTMLDivElement>(null);
	const fold = useHeightFold(root, {
		phase: open ? "open" : leaving === null ? "shut" : "closing",
		height: deskH,
		onShut: useCallback(() => setLeaving(null), []),
	});

	/** 矮的纸，和底下还压着一排的纸 */
	const bareAt = (i: number) => runs || i < desk.at.length - desk.last;
	const show = (key: string) => {
		fold();
		setLeaving(activeKey);
		setActive(key);
	};
	const close = useCallback(() => {
		if (activeKey === null) return;
		fold();
		setLeaving(activeKey);
		setActive(null);
		back.current = activeKey;
	}, [activeKey, fold]);
	// 那张纸重新露出来以后才接得住焦点
	const back = useRef<string | null>(null);
	useEffect(() => {
		if (leavingKey !== null || activeKey !== null || back.current === null)
			return;
		const i = papers.findIndex((p) => p.key === back.current);
		box.current?.parentElement
			?.querySelector<HTMLElement>(`button[data-paper="${i}"]`)
			?.focus({ preventScroll: true });
		back.current = null;
	}, [leavingKey, activeKey, papers, box]);

	/** 点开后其余纸片排在后面，只露一条名字。 */
	const tab = (i: number): Seat => {
		const rest = papers.length;
		const room = Math.max(0, (width || 700) - w - 20);
		const step = Math.min(w * 0.9, rest > 1 ? room / (rest - 1) : 0);
		return {
			x: 10 + i * step,
			y: 4 + (i % 2) * 3,
			r: (TILT[i % 8] ?? 0) * 0.3,
		};
	};

	/** 没被后一张盖住的宽度：名字只排在这一段里 */
	const seen = (i: number): number => {
		const at = (k: number) => (open ? tab(k) : desk.at[k]);
		const [a, b] = [at(i), at(i + 1)];
		return a && b && b.x > a.x ? b.x - a.x : w;
	};

	const onKeyDown = (e: KeyboardEvent) => {
		if (e.key === "Escape" && open) {
			e.stopPropagation();
			return close();
		}
		const from = (e.target as HTMLElement).closest<HTMLElement>("[data-paper]");
		if (!from || (e.key !== "ArrowRight" && e.key !== "ArrowLeft")) return;
		e.preventDefault();
		const next =
			(Number(from.dataset.paper) +
				(e.key === "ArrowRight" ? 1 : -1) +
				papers.length) %
			papers.length;
		box.current
			?.querySelector<HTMLElement>(`[data-paper="${next}"]`)
			?.focus({ preventScroll: true });
	};

	const bad = papers.filter(failedOf).length;
	const state = papers.some((p) => p.asks)
		? "ask"
		: papers.some((p) => p.pending)
			? "run"
			: papers.some((p) => p.cut)
				? "int"
				: bad === 0
					? "ok"
					: bad === papers.length
						? papers.every((p) => heldOf(p))
							? "deny"
							: "err"
						: "part";
	return (
		<div
			ref={root}
			className="nt-item nt-read"
			data-state={state}
			data-fold-key={`read:${calls[0]?.id}`}
			data-from={calls.at(-1)?.from}
		>
			<div className="nt-side">
				<Tile glyph={runs ? "look" : "page"} hue="read" state={state} />
				<div>
					<b>{say(runs ? "looked" : "readFiles")}</b>
					{(state === "ask" || state === "int") && (
						<span>{say(state === "ask" ? "waitingApproval" : "stopped")}</span>
					)}
				</div>
			</div>
			{/* biome-ignore lint/a11y/noStaticElementInteractions: 方向键在纸片间移动，纸片本身是按钮 */}
			<div
				className="rs tv-vars"
				// 收完才撤：大纸还在时换这个属性，里面几千个节点要重算样式，第一帧就晚了
				data-open={onDesk === null ? undefined : ""}
				data-many={papers.length >= 5 ? "" : undefined}
				onKeyDown={onKeyDown}
			>
				<div ref={box} className="rs-desk" style={{ height: deskH }}>
					{papers.map((p, i) => {
						const s = open ? tab(i) : (desk.at[i] as Seat);
						const hidden = active === i || leaving === i;
						return (
							<PaperCard
								key={p.key}
								paper={p}
								index={i}
								hidden={hidden}
								bare={bareAt(i)}
								style={{
									width: w,
									height: h,
									zIndex: i + 1,
									"--x": `${s.x}px`,
									"--y": `${s.y}px`,
									"--r": `${s.r}deg`,
									"--see": `${Math.max(64, Math.min(w, seen(i)) - 26)}px`,
									"--i": i,
								}}
								onOpen={() => show(p.key)}
							/>
						);
					})}
					{[leaving, active].map((i) => {
						const p = i === null ? undefined : papers[i];
						if (i === null || !p || width === 0) return null;
						const going = i !== active;
						return (
							<Sheet
								key={p.key}
								seat={i}
								bare={bareAt(i)}
								paper={p}
								from={(going && open ? tab(i) : desk.at[i]) as Seat}
								size={{ w, h }}
								box={{ w: width, h: sheetOf(i), top: others }}
								onFit={(h) =>
									setFit((f) => (f[p.key] === h ? f : { ...f, [p.key]: h }))
								}
								going={going}
								onGone={() => setLeaving((v) => (v === p.key ? null : v))}
								onClose={close}
								onBack={() => show(p.key)}
							/>
						);
					})}
				</div>
				{/* 纸面放不下报错：没成的那几张，各在纸堆下面说一句，点它就打开那张 */}
				{onDesk === null &&
					papers.map(
						(p) =>
							failedOf(p) && (
								<button
									type="button"
									className="rs-said"
									key={p.key}
									data-from={p.from}
									onClick={() => show(p.key)}
								>
									<b>{p.base}</b>
									<span>{whyOf(p)}</span>
								</button>
							),
					)}
			</div>
		</div>
	);
}

/** 大纸上放整张原卡 */
const WHOLE_CARD = {};

/** 大纸里的代码：开合时父组件重画好几次，内容没变就不重新上色 */
const SheetCode = memo(function SheetCode({
	rows,
	lang,
}: {
	rows: readonly CodeRow[];
	lang: string | null;
}) {
	return (
		<CodeLines
			rows={rows as CodeRow[]}
			lang={lang}
			maxLines={Number.POSITIVE_INFINITY}
			signs={false}
		/>
	);
});

function PaperCard({
	paper,
	index,
	hidden,
	bare,
	style,
	onOpen,
}: {
	bare: boolean;
	paper: Paper;
	index: number;
	hidden: boolean;
	style: Record<string, string | number>;
	onOpen: () => void;
}) {
	const error = failedOf(paper);
	const card = (
		<button
			type="button"
			className="rs-paper"
			data-held={heldOf(paper) ? "" : undefined}
			data-paper={index}
			aria-expanded={hidden}
			data-error={error ? "" : undefined}
			data-run={paper.run ? "" : undefined}
			data-hidden={hidden ? "" : undefined}
			style={style as CSSProperties}
			title={paper.path}
			aria-label={[
				paper.path,
				paper.reads.some((r) => r.transcript) && say("transcript"),
				error && say(paper.run ? "cmdFailed" : "readFailed"),
			]
				.filter(Boolean)
				.join(say("commaSep"))}
			data-calls={paper.calls.join(" ")}
			onClick={onOpen}
		>
			<PaperFace paper={paper} bare={bare} />
		</button>
	);
	return (
		<div className="rs-slot" data-from={paper.from}>
			<OnSheet.Provider value={{ body: card, output: outputOf(paper) }}>
				{paper.full}
			</OnSheet.Provider>
		</div>
	);
}

/** 合了几次读取的那张，「复制输出」要的是全部；只有一次的由卡片自己给 */
const outputOf = (p: Paper): string | undefined =>
	p.results.length > 1 ? p.results.map(resultTextOf).join("\n\n") : undefined;

const conflictsOf = (p: Paper): number =>
	p.reads.reduce((n, r) => n + r.conflicts, 0);

const failedOf = (p: Paper) =>
	p.run
		? p.run.failed
		: !p.cut && p.reads.length > 0 && p.reads.every((r) => r.error !== null);

/** 被拦下的读：谁拦的、为什么；不是被拦下的为空 */
function heldOf(p: Paper): string {
	const text = p.reads.find((r) => r.error)?.error;
	const held =
		text &&
		denialOf({ isError: true, content: [{ type: "text", text }] } as never);
	return held ? [held.who, held.why].filter(Boolean).join(say("commaSep")) : "";
}

/** 没成的那句话：命令的报错，或读文件失败的第一行 */
const whyOf = (p: Paper): string =>
	heldOf(p) ||
	(p.run ? p.run.why[0] : p.reads[0]?.error?.trim().split("\n")[0]) ||
	say("readFailed");

/** 大纸里一行代码的高度 */
const LINE_PX = 21;

/** 大纸第一帧最多排几行 */
const FIRST_ROWS = 48;

/** 光一个括号、注释的头尾、目录的点：露出来也看不出什么 */
const HOLLOW = /^\s*(?:[{}()[\];,.]*|\/\*+|\*+\/)\s*$/;

/** 代码里的注释行；Markdown 的星号是列表，不算 */
const NOTE = /^\s*(?:\/\*|\*|\/\/|import\b|["']use )/;

/** 纸面上露的行：从第一行真正的代码开始；开头全是注释的，从有字的那行开始 */
const shownRows = (p: Paper) => {
	const rows = p.reads
		.flatMap((r) => r.rows)
		.filter((r) => r.kind !== "gap" && !r.dim);
	const solid = (r: CodeRow) => !HOLLOW.test(r.text);
	// 跨几行的 import 整段跳过
	let inside = false;
	const code = /\.(?:tsx?|jsx?|mjs|go|css|rs|kt|swift)$/.test(p.path)
		? rows.findIndex((r) => {
				if (/^import\s*(?:type\s*)?[({][^)}]*$/.test(r.text)) inside = true;
				if (!inside) return solid(r) && !NOTE.test(r.text);
				if (/^[)}]/.test(r.text)) inside = false;
				return false;
			})
		: -1;
	const from = code >= 0 ? code : rows.findIndex(solid);
	return from > 0 ? rows.slice(from) : rows;
};

/** 纸面：名字在上，底下是读到的内容缩小后的样子。 */
const PaperFace = memo(function PaperFace({
	paper,
	bare,
}: {
	paper: Paper;
	/** 底下只够半行：内容不露，免得像没裁干净 */
	bare: boolean;
}) {
	const error = failedOf(paper);
	const image = paper.reads.find((r) => r.images.length > 0);
	const rows = useMemo(() => shownRows(paper).slice(0, 13), [paper]);
	const named = paper.intents.length > 0 || (paper.run?.more ?? 0) > 0;
	const { t } = useTranslation();
	if (paper.run)
		return (
			<>
				<span className={paper.run.file ? "rs-name" : "rs-title"}>
					{error ? (
						<Icon name="xCircle" size={14} className="rs-bad" />
					) : paper.run.file ? (
						<FileTypeIcon name={paper.run.file} size={14} />
					) : (
						<Icon name="terminal" size={14} />
					)}
					<span>{paper.base}</span>
				</span>
				{paper.intents[0] && (
					<span className="rs-why" data-lines={paper.run.more > 0 ? 1 : 2}>
						{paper.intents[0]}
					</span>
				)}
				{paper.run.more > 0 && (
					<span className="rs-why">
						{say("moreFiles", { count: paper.run.more })}
					</span>
				)}
				<span className="rs-mini" aria-hidden="true">
					{bare && named && paper.run.lines.length > 0 ? null : paper.run.lines
							.length > 0 ? (
						<CodeLines
							rows={paper.run.lines.map((l) => ({
								kind: "ctx" as const,
								no: null,
								text: l.replace(/^(?:[\w./@-]+:)?\d+[:|-]\s?/, ""),
							}))}
							lang={languageFromPath(paper.run.file)}
							maxLines={20}
							signs={false}
						/>
					) : (
						<span className="rs-blank">
							{say(
								paper.cut ? "stopped" : paper.pending ? "running" : "noOutput",
							)}
						</span>
					)}
				</span>
			</>
		);
	return (
		<>
			<span className="rs-name">
				{error ? (
					<Icon
						name={heldOf(paper) ? "lock" : "xCircle"}
						size={14}
						className={heldOf(paper) ? "rs-held" : "rs-bad"}
					/>
				) : (
					<FileTypeIcon
						name={paper.base}
						kind={paper.folder ? "dir" : undefined}
						size={14}
					/>
				)}
				<span>{paper.base}</span>
				{conflictsOf(paper) > 0 && (
					<em data-bad="">
						{t("toolRender.read.conflicts", { count: conflictsOf(paper) })}
					</em>
				)}
				{paper.reads.length > 1 && (
					<em>{say("parts", { count: paper.reads.length })}</em>
				)}
			</span>
			{paper.intents.length > 0 && (
				<span className="rs-why">{paper.intents.join(say("commaSep"))}</span>
			)}
			<span className="rs-mini" aria-hidden="true">
				{error ? (
					<span className="rs-blank">{say("readFailed")}</span>
				) : image ? (
					<Shots images={image.images.slice(0, 1)} />
				) : bare && named && rows.length > 0 ? null : rows.length > 0 ? (
					<CodeLines
						rows={rows}
						lang={languageFromPath(paper.path)}
						maxLines={20}
						signs={false}
					/>
				) : (
					<span className="rs-blank">
						{say(
							paper.cut ? "stopped" : paper.pending ? "reading" : "emptyFile",
						)}
					</span>
				)}
			</span>
		</>
	);
});

const same = (a: string, b: string | undefined) =>
	b !== undefined && a.trimEnd() === b.trimEnd();

/** 拼出这份预览：能拿到全文就把读到的行放回原处；对不上或拿不到，就只放当时读到的。 */
function compose(paper: Paper, full: string | null | undefined) {
	const seen = new Map<number, string>();
	/** 点名要的行；工具顺带给的前后几行照样淡着 */
	const asked = new Set<number>();
	for (const r of paper.reads)
		for (const row of r.rows)
			if (row.no != null && row.kind === "ctx") {
				seen.set(row.no, row.text);
				if (!row.dim) asked.add(row.no);
			}
	const lines =
		full == null ? null : replaceTabs(full).replace(/\n$/, "").split("\n");
	const changed =
		lines !== null && [...seen].some(([no, t]) => !same(t, lines[no - 1]));
	const total =
		paper.reads.find((r) => r.totalLines !== null)?.totalLines ??
		lines?.length ??
		null;
	const spans: [number, number][] = [];
	for (const no of [...asked].sort((a, b) => a - b)) {
		const last = spans[spans.length - 1];
		if (last && no <= last[1] + 1) last[1] = no;
		else spans.push([no, no]);
	}
	let rows: CodeRow[];
	if (lines && !changed)
		rows = lines.map((text, i) => ({
			kind: "ctx",
			no: i + 1,
			text,
			...(asked.has(i + 1) ? {} : { dim: true }),
		}));
	else {
		rows = [];
		let at = 0;
		for (const [no, text] of [...seen].sort((a, b) => a[0] - b[0])) {
			if (no > at + 1) rows.push({ kind: "gap", text: "" });
			rows.push({
				kind: "ctx",
				no,
				text,
				...(asked.has(no) ? {} : { dim: true }),
			});
			at = no;
		}
	}
	const whole = lines !== null && !changed && asked.size >= lines.length;
	// 还在取全文时先不下结论
	const note = changed
		? say("changedSince")
		: full === null && total !== null && seen.size < total
			? say("onlyPart")
			: null;
	return { rows, spans, whole, total, note };
}

function Sheet({
	paper,
	from,
	size,
	box,
	going,
	onGone,
	onClose,
	onBack,
	onFit,
	seat,
	bare,
}: {
	bare: boolean;
	/** 正往回收时又点它：接着放大 */
	onBack: () => void;
	/** 第几张：收到一半就回到它自己那一层 */
	seat: number;
	onFit: (h: number) => void;
	paper: Paper;
	from: Seat;
	size: { w: number; h: number };
	box: { w: number; h: number; top: number };
	going: boolean;
	onGone: () => void;
	onClose: () => void;
}) {
	const root = useRef<HTMLDivElement>(null);
	const ghost = useRef<HTMLDivElement>(null);
	const inner = useRef<HTMLDivElement>(null);
	const scroll = useRef<HTMLDivElement>(null);
	const [focus, setFocus] = useState(false);
	const { t } = useTranslation();
	const error = failedOf(paper);
	/** 读不到、被中断时工具说的话 */
	const said = error || paper.cut ? paper.reads[0]?.error : null;
	const image = paper.reads.find((r) => r.images.length > 0);
	const full = useWholeFile(
		// 说明文字、图片、命令都没有「全文」可取
		error || image || paper.run || paper.other
			? undefined
			: paper.reads[0]?.path,
	);
	/** 正在放大时才取到的全文，停稳了再补进来：几千行一起排会让动画停一下 */
	const early = useRef(full);
	const [settled, setSettled] = useState(false);
	const whole = settled || early.current === full ? full : undefined;
	const text = useMemo(() => compose(paper, whole), [paper, whole]);

	const goTo = useCallback((line: number, smooth: boolean) => {
		const el = scroll.current;
		const row = [
			...(el?.querySelectorAll<HTMLElement>(".tv-cl-row") ?? []),
		].find((r) => r.querySelector(".tv-cl-no")?.textContent === String(line));
		if (!el || !row) return;
		el.scrollTo({
			top: row.offsetTop - 34,
			behavior: smooth && motionAllowed() ? "smooth" : "instant",
		});
	}, []);

	/** 很长的文件先只排读到的那一屏，放大完再补上前后，点下去不用等 */
	const [ready, setReady] = useState(text.rows.length <= FIRST_ROWS);
	const shown = useMemo(() => {
		if (ready) return text.rows;
		const first = text.spans[0]?.[0];
		const at = text.whole
			? 0
			: text.rows.findIndex((r) => r.kind !== "gap" && r.no === first);
		const from = Math.max(0, at - 2);
		return text.rows.slice(from, from + FIRST_ROWS);
	}, [ready, text]);
	useEffect(() => {
		if (settled || going) return;
		const id = window.setTimeout(() => {
			setReady(true);
			setSettled(true);
		}, OPEN_MS + 40);
		return () => clearTimeout(id);
	}, [settled, going]);
	/** 读到的第一行现在排在哪；全文补进来后让它留在原处 */
	const rowTop = useRef<number | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了内容才重新对位
	useLayoutEffect(() => {
		const el = scroll.current;
		const first = text.spans[0]?.[0];
		const row = [
			...(el?.querySelectorAll<HTMLElement>(".tv-cl-row") ?? []),
		].find((r) => r.querySelector(".tv-cl-no")?.textContent === String(first));
		if (!el || !row) return;
		if (rowTop.current !== null && filled.current)
			el.scrollTop += row.offsetTop - rowTop.current;
		rowTop.current = row.offsetTop;
	}, [whole]);
	const filled = useRef(ready);
	useLayoutEffect(() => {
		if (!ready || filled.current) return;
		filled.current = true;
		const first = text.spans[0]?.[0];
		if (first !== undefined && !text.whole) goTo(first, false);
	}, [ready, text, goTo]);

	// 从纸片的位置长到整张；收起时走回去。长的是宽高，里面的字一直是原来的大小。
	// 中途反过来、或者量出更合适的高度时，从当时的样子接着走
	const playing = useRef<Animation[]>([]);
	const stop = useCallback(() => {
		for (const a of playing.current) a.cancel();
		playing.current = [];
	}, []);
	useEffect(() => stop, [stop]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 进出、尺寸变了才重新播；内容变化不重播
	useLayoutEffect(() => {
		const el = root.current;
		const page = inner.current;
		const face = ghost.current;
		const body = scroll.current;
		if (!el || !page || !face) return;
		const last = body?.lastElementChild;
		let h = box.h;
		if (!going && body && last) {
			const need =
				page.offsetHeight -
				body.clientHeight +
				// 全文还在路上：按总行数先留出位置，到了不再变高
				Math.max(
					last.getBoundingClientRect().height,
					whole === undefined && text.total !== null ? text.total * LINE_PX : 0,
				);
			h = Math.min(box.h, Math.max(120, Math.ceil(need)));
			el.style.height = `${h}px`;
			page.style.height = `${h}px`;
			onFit(h);
		}
		if (!going) {
			const first = text.spans[0]?.[0];
			if (first !== undefined && !text.whole) goTo(first, false);
		}
		if (!motionAllowed()) {
			if (going) onGone();
			else setFocus(true);
			return;
		}
		const small = {
			width: `${size.w}px`,
			height: `${size.h}px`,
			transform: `translate(${from.x}px, ${from.y - box.top}px) rotate(${from.r}deg)`,
		};
		const big = { width: `${box.w}px`, height: `${h}px`, transform: "none" };
		const now = (node: HTMLElement) => getComputedStyle(node);
		const live = playing.current.some((a) => a.playState === "running");
		const at = live
			? {
					box: {
						width: now(el).width,
						height: now(el).height,
						transform: now(el).transform,
					},
					page: Number(now(page).opacity),
					face: Number(now(face).opacity),
				}
			: going
				? { box: big, page: 1, face: 0 }
				: { box: small, page: 0, face: 1 };
		stop();
		const t = { ...(going ? CLOSE : OPEN), fill: "both" as const };
		// 大纸上的字快淡完时，小纸面接着出来：两层不同时看得清，中间也不留一张白纸
		const fade = (node: HTMLElement, a: number, b: number, span: number[]) =>
			node.animate(
				[
					{ opacity: a },
					{ opacity: a, offset: span[0] as number },
					{ opacity: b, offset: span[1] as number },
					{ opacity: b },
				],
				{ ...t, easing: "linear" },
			);
		// 收到一半就回到自己那一层，影子也换成小纸的：走完时和原来那张纸一模一样
		const home = el.parentElement?.querySelector(`[data-paper="${seat}"]`);
		const own = home ? getComputedStyle(home).boxShadow : "none";
		const lifted = getComputedStyle(el).boxShadow;
		const layers = going
			? [
					{ zIndex: 40, boxShadow: lifted },
					{ zIndex: 40, offset: 0.4 },
					{ zIndex: seat + 1, offset: 0.4 },
					{ zIndex: seat + 1, boxShadow: own },
				]
			: [
					{ zIndex: 40, boxShadow: live ? lifted : own },
					{ zIndex: 40, boxShadow: lifted },
				];
		const grow = el.animate([at.box, going ? small : big], t);
		const run = [
			grow,
			el.animate(layers, { ...t, easing: "linear" }),
			fade(face, at.face, going ? 1 : 0, going ? [0.16, 0.4] : [0, 0.26]),
			fade(page, at.page, going ? 0 : 1, going ? [0.06, 0.36] : [0.06, 0.28]),
		];
		for (const a of run) a.currentTime = HEAD_START;
		playing.current = run;
		let off = false;
		grow.finished.then(
			() => {
				if (off) return;
				if (going) onGone();
				else stop();
			},
			() => {},
		);
		const id = going ? 0 : window.setTimeout(() => setFocus(true), OPEN_MS);
		return () => {
			off = true;
			clearTimeout(id);
		};
	}, [going, box.w, box.h, box.top, size.w, size.h]);

	useEffect(() => {
		if (!going) scroll.current?.focus({ preventScroll: true });
	}, [going]);

	return (
		// biome-ignore lint/a11y/useKeyWithClickEvents: 正往回收时点一下接着放大，键盘回到纸片上按回车
		<section
			ref={root}
			className="rs-sheet"
			data-focus={focus ? "" : undefined}
			data-going={going ? "" : undefined}
			data-whole={text.whole ? "" : undefined}
			data-from={paper.from}
			aria-label={paper.path}
			style={{ height: box.h, top: box.top }}
			onClick={going ? onBack : undefined}
		>
			<div
				ref={ghost}
				className="rs-ghost rs-paper"
				aria-hidden="true"
				data-error={error ? "" : undefined}
				data-run={paper.run ? "" : undefined}
				style={{ width: size.w, height: size.h }}
			>
				<PaperFace paper={paper} bare={bare} />
			</div>
			<div
				ref={inner}
				className="rs-inner"
				style={{ width: box.w, height: box.h }}
			>
				<OnSheet.Provider
					value={{
						output: outputOf(paper),
						body: (
							<header className="rs-head">
								{error ? (
									<Icon name="xCircle" size={17} className="rs-bad" />
								) : paper.run && !paper.run.file ? (
									<Icon name="terminal" size={17} />
								) : (
									<FileTypeIcon
										name={paper.run?.file || paper.base}
										size={17}
									/>
								)}
								<span className="rs-path" title={paper.path}>
									<b>
										{paper.base}
										{paper.run && paper.run.more > 0 && (
											<i>{say("more", { count: paper.run.more })}</i>
										)}
									</b>
									<span>{paper.intents[0] ?? paper.dir}</span>
								</span>
								{!error && !image && !paper.run && !paper.other && (
									<span className="rs-spans">
										{conflictsOf(paper) > 0 && (
											<span className="tv-meta-err">
												{t("toolRender.read.conflicts", {
													count: conflictsOf(paper),
												})}
											</span>
										)}
										{paper.reads.some((r) => r.truncated) && (
											<span className="tv-meta-warn">
												{t("toolRender.read.truncated")}
											</span>
										)}
										{text.whole ? (
											<span>{say("wholeFile")}</span>
										) : (
											text.spans.slice(0, 4).map(([a, b]) => (
												<button
													type="button"
													key={a}
													onClick={() => goTo(a, true)}
												>
													{a === b
														? say("line", { a })
														: say("lineRange", { a, b })}
												</button>
											))
										)}
									</span>
								)}
								{!error && !image && !paper.run && !paper.other && (
									<CopyButton
										text={text.rows
											.filter((r) => r.kind !== "gap" && !r.dim)
											.map((r) => r.text)
											.join("\n")}
										ariaLabel={say("copyRead")}
									/>
								)}
								<button
									type="button"
									className="rs-close"
									aria-label={say("close")}
									onClick={onClose}
								>
									<Icon name="close" size={15} />
								</button>
							</header>
						),
					}}
				>
					{paper.full}
				</OnSheet.Provider>
				{text.note && !error && !image && !paper.run && !paper.other && (
					<p className="rs-note">{text.note}</p>
				)}
				<div
					ref={scroll}
					className="rs-scroll"
					// biome-ignore lint/a11y/noNoninteractiveTabindex: 让方向键能滚动预览
					tabIndex={0}
				>
					{paper.other || paper.run ? (
						<OnSheet.Provider value={WHOLE_CARD}>{paper.full}</OnSheet.Provider>
					) : (
						<OnSheet.Provider
							value={{
								output: outputOf(paper),
								body:
									typeof said === "string" ? (
										<p className="rs-error">{said || say("readFailed")}</p>
									) : (
										<>
											{image ? (
												<div className="rs-photo">
													<PictureStrip images={image.images} />
													<ReadCaption results={paper.results} />
												</div>
											) : (
												<SheetCode
													rows={shown}
													lang={languageFromPath(paper.path)}
												/>
											)}
											{ready && (
												<ReadNotes path={paper.path} results={paper.results} />
											)}
										</>
									),
							}}
						>
							{paper.full}
						</OnSheet.Provider>
					)}
				</div>
			</div>
		</section>
	);
}
