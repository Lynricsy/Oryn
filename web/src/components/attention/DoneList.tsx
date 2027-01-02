/**
 * 收件箱「做完了」：按谁派的分成几块，块头是那个 Space 或 Bot 自己的头像；一条一行看结论，点开就地看全文、回一句，看完收起。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type CSSProperties,
	memo,
	type ReactNode,
	type RefObject,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { Project, Thread } from "../../api/client";
import { useSpaces } from "../../api/space-queries";
import type { ThreadResult } from "../../api/thread-result-queries";
import { botPath, PRIMARY_BOT_ID, workThreadPath } from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import {
	canArchive,
	DONE_LONG,
	type DoneDay,
	type DoneFrom,
	doneDay,
	doneFrom,
	groupDone,
	type HeldWhy,
	leftOpen,
	pullFailing,
} from "../../lib/done-work";
import {
	formatClock,
	formatRelative,
	formatShortDateTime,
} from "../../lib/format";
import { activityOf, type InboxItem } from "../../lib/inbox";
import { LEAVE_ANIMATION, LEAVE_MS } from "../../lib/list-presence";
import { reducedMotion } from "../../lib/motion";
import { parseTitleCard } from "../../lib/title";
import { markThreads } from "../../state/actions";
import { showToast } from "../../state/toasts";
import { useBotName } from "../assistant/bot-name";
import { prIcon, prStatusText } from "../github/PrChip";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { threadPanel } from "../thread/thread-panel";
import { threadRowGroups } from "../thread/thread-row-menu";
import { Badge, ProjectBadge } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { describeError, type MenuItem } from "../ui/primitives";
import { UserAvatar } from "../ui/UserAvatar";
import { DoneBody, filesText, Lines } from "./DoneBody";
import { useBlocks } from "./use-blocks";
import "./done.css";

export type DoneItem = InboxItem & {
	leaving?: boolean;
	/** 已经不算做完没看的了，因为正开着才留在原处 */
	held?: HeldWhy;
};
type Motion = { className: string; style?: CSSProperties };

/** 圆角裁切用 clip 而不是 hidden：点开的那条行头要能贴住页面顶边（负的 top 抵掉 `PAGE_PAD` 的上边距，多 1 像素盖住小数位的缝）。 */
export const DONE_PANEL =
	"m-0 flex list-none flex-col divide-y divide-border overflow-clip rounded-lg border border-border bg-panel p-0";

const QUIET =
	"tap shrink-0 rounded-md px-2 font-medium text-faint text-xs transition-colors duration-150 min-h-8 pointer-coarse:min-h-11 hover:bg-hover hover:text-fg";

/** 标完（或没标上）才算完，按钮据此保持按下的样子。 */
export type MarkSeen = (threads: readonly Thread[]) => Promise<void>;

/** 看完：标为已读并能放回去。一次几条时有几条没标上就说原因，已经标上的照样能放回。 */
export function useMarkSeen(): MarkSeen {
	const { t } = useTranslation();
	const mark = async (ids: readonly string[], unread: boolean) => {
		const { done, error } = await markThreads(ids, unread);
		if (error !== undefined)
			showToast({ text: describeError(error, t), tone: "err" });
		return done;
	};
	return async (threads) => {
		const ids = await mark(
			threads.map((x) => x.id),
			false,
		);
		if (ids.length === 0) return;
		showToast({
			id: "inbox-seen",
			text: t("inbox.done.seenMany", { count: ids.length }),
			action: {
				label: t("inbox.done.putBack"),
				run: () => void mark(ids, true),
			},
		});
	};
}

/** 块头：谁派的，用各自的头像。 */
function FromHead({ from }: { from: DoneFrom }): ReactNode {
	const { t } = useTranslation();
	const spaces = useSpaces().data?.spaces;
	const bot = from.kind === "bot" ? from.id : null;
	const botName = useBotName(bot ?? PRIMARY_BOT_ID, bot !== null);
	if (from.kind === "own")
		return (
			<span className="flex min-w-0 items-center gap-2.5 font-semibold text-fg text-sm">
				<UserAvatar size={24} />
				<span className="min-w-0 truncate">{t("inbox.done.own")}</span>
			</span>
		);
	const space =
		from.kind === "space" ? spaces?.find((s) => s.id === from.id) : undefined;
	const name = bot ? botName : (space?.name ?? "Space");
	return (
		<Link
			to={bot ? botPath(bot) : `/space/${from.id}`}
			className="tap flex min-w-0 items-center gap-2.5 font-semibold text-fg text-sm hover:underline"
		>
			{bot ? (
				<AssistantAvatar botId={bot} size={24} shape="circle" />
			) : (
				<ProjectBadge name={name} icon={space?.icon} size={24} />
			)}
			<span className="min-w-0 truncate">{name}</span>
		</Link>
	);
}

/** 「看完了」：一圈细边的小圆钮，按下填实，到这一行收起为止。 */
function SeenKey({
	title,
	small = false,
	sealed,
	onPress,
}: {
	title: string;
	small?: boolean;
	/** 已经按下或正在收起 */
	sealed: boolean;
	onPress: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			data-done-check=""
			aria-label={t("inbox.done.seenOne", { title })}
			title={t("inbox.done.seen")}
			onClick={onPress}
			className={`group/seen relative z-10 grid shrink-0 place-items-center self-center rounded-full outline-none pointer-coarse:h-11 pointer-coarse:w-11 ${small ? "h-8 w-9" : "h-9 w-9"}`}
		>
			<span
				className={`grid place-items-center rounded-full border transition-[background-color,border-color,color,scale] duration-150 group-focus-visible/seen:outline-2 group-focus-visible/seen:outline-[var(--ring)] group-focus-visible/seen:outline-offset-2 group-active/seen:scale-90 ${small ? "h-[22px] w-[22px]" : "h-7 w-7"} ${
					sealed
						? "done-seal border-ok bg-ok text-raised"
						: "border-fg/20 bg-panel text-muted group-hover/seen:border-ok group-hover/seen:bg-ok/12 group-hover/seen:text-ok group-active/seen:border-ok group-active/seen:bg-ok group-active/seen:text-raised"
				}`}
			>
				<Icon name="check" size={small ? 11 : 14} weight="bold" aria-hidden />
			</span>
		</button>
	);
}

/** 按谁派的分块列出；只有自己开的那几件时不写块头。 */
export function DoneGroups({
	items,
	row,
	onSeen,
	open,
	now,
}: {
	items: readonly DoneItem[];
	row: (item: DoneItem, brief: boolean, when?: string) => ReactNode;
	onSeen: MarkSeen;
	open: string | null;
	now: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { blocks: groups, brief } = useBlocks(
		(seen) => groupDone(items, seen),
		(g) => g.items,
	);
	// 按天隔开以后，看到只剩三十件也不中途换排法
	const longs = useRef(new Set<string>());
	useLayoutEffect(() => {
		for (const g of groups)
			if (g.items.length > DONE_LONG) longs.current.add(g.key);
	});
	return (
		<div className="flex flex-col gap-4">
			{groups.map((g) => {
				const here = g.items.filter(live);
				const long = here.length > DONE_LONG || longs.current.has(g.key);
				const full = g.items.filter((i) => !brief.has(i.thread.id));
				const rest = g.items.filter((i) => brief.has(i.thread.id));
				const days = long
					? DAYS.map((day) => ({
							day,
							items: rest.filter(
								(i) => doneDay(activityOf(i.thread), now) === day,
							),
						})).filter((d) => d.items.length > 0)
					: [];
				const head = groups.length > 1 || g.from.kind !== "own";
				const all = (threads: readonly DoneItem[], label: string) => {
					const list = threads.filter(live).map((i) => i.thread);
					return (
						list.length > 1 && (
							<button
								type="button"
								data-done-all={label}
								className={QUIET}
								onClick={() => void onSeen(list)}
							>
								{t("inbox.done.groupAll")}
							</button>
						)
					);
				};
				return (
					<section
						key={g.key}
						data-done-group={g.key}
						aria-labelledby={head ? `done-${g.key}` : undefined}
						className={DONE_PANEL}
					>
						{head && (
							<div
								className={`flex min-h-11 items-center gap-2 py-1 pr-2 pl-3.5 ${
									// 往下翻时块头贴顶，知道在看谁的；里面点开了一条时让给那条的行头
									here.some((i) => i.thread.id === open)
										? ""
										: "sticky -top-[calc(var(--spacing)*4+1px)] z-20 bg-panel sm:-top-[calc(var(--spacing)*6+1px)]"
								}`}
							>
								<span id={`done-${g.key}`} className="flex min-w-0">
									<FromHead from={g.from} />
								</span>
								<span className="mr-auto shrink-0 font-medium text-faint text-xs tabular-nums">
									{here.length}
								</span>
								{all(g.items, "group")}
							</div>
						)}
						<ul className="m-0 flex list-none flex-col divide-y divide-border p-0">
							{/* 放进同一个数组：一件从一行补成三行时还是原来那一行，不拆掉重建 */}
							{[
								...full.map((i) => row(i, false)),
								...(long ? [] : rest.map((i) => row(i, true))),
								...days.flatMap((d) => [
									<DayHead
										key={d.day}
										day={d.day}
										leaving={d.items.every((i) => i.leaving)}
									>
										{t(`inbox.done.days.${d.day}`)}
										<span className="mr-auto text-faint tabular-nums">
											{d.items.filter(live).length}
										</span>
										{all(d.items, d.day)}
									</DayHead>,
									// 天已经写在上面了，行里写钟点；「几小时前」会和日历上的哪天对不上
									...d.items.map((i) => {
										const at = activityOf(i.thread);
										return row(
											i,
											true,
											d.day === "earlier"
												? formatShortDateTime(at)
												: formatClock(at, i18n.language),
										);
									}),
								]),
							]}
						</ul>
					</section>
				);
			})}
		</div>
	);
}

/** 真正还没看的：不算正在收起的，和因为开着才留下的。 */
export const live = (i: DoneItem): boolean => !i.leaving && !i.held;

const DAYS = ["today", "yesterday", "earlier"] as const;

/**
 * 收起、补成三行、天的标题挪动共用一个节奏，起点也钉在同一帧：一边矮多少，另一边就高多少，
 * 下面的行才不会先被推开。各用各的 CSS 动画时会差一两帧。减少动效时直接到位。
 */
function settle(
	el: HTMLElement,
	frames: Keyframe[],
	more: KeyframeAnimationOptions = {},
): void {
	const a = el.animate?.(frames, {
		duration: reducedMotion() ? 0 : LEAVE_MS,
		easing: "cubic-bezier(0.2, 0.8, 0.2, 1)",
		...more,
	});
	if (a) a.startTime = document.timeline.currentTime;
}

const heightOf = (el: Element) => el.getBoundingClientRect().height;

/** 这一条离开时从当下的高度（连同行间那条线）收到底。 */
function useFold(ref: RefObject<HTMLElement | null>, leaving: boolean): void {
	useLayoutEffect(() => {
		const el = ref.current;
		if (!leaving || !el) return;
		const height = `${heightOf(el)}px`;
		// 画面更新前再动手：几百条一起走时先量完所有的高度，不然每量一条都要重新排一遍版
		queueMicrotask(() =>
			settle(
				el,
				[
					// 行间那条线一开始就去掉：边框不足 1 像素也占 1 像素，收到底时会把下面的行顶一下
					{ height, borderBottomWidth: "0px", opacity: 1, overflow: "clip" },
					{
						height: "0px",
						borderBottomWidth: "0px",
						opacity: 0,
						overflow: "clip",
					},
				],
				{ fill: "both", id: LEAVE_ANIMATION },
			),
		);
	}, [ref, leaving]);
}

/** 某一天的标题。下面的一件升到它上面写完整时，标题从原来的位置滑过去，不被顶一下。 */
function DayHead({
	day,
	leaving,
	children,
}: {
	day: DoneDay;
	leaving: boolean;
	children: ReactNode;
}): ReactNode {
	const ref = useRef<HTMLLIElement>(null);
	const below = useRef<ReadonlySet<Element>>(new Set());
	useFold(ref, leaving);
	// 每次提交都要看：谁从下面挪到了上面
	useLayoutEffect(() => {
		const li = ref.current;
		if (!li) return;
		let crossed = 0;
		for (
			let up = li.previousElementSibling;
			up && below.current.has(up);
			up = up.previousElementSibling
		)
			crossed += heightOf(up);
		if (crossed > 0)
			settle(
				li,
				[{ transform: `translateY(${-crossed}px)` }, { transform: "none" }],
				// 连着升上去几件时叠加，不打断前一段
				{ composite: "add" },
			);
		const next = new Set<Element>();
		for (let el = li.nextElementSibling; el; el = el.nextElementSibling)
			next.add(el);
		below.current = next;
	});
	return (
		<li
			ref={ref}
			data-done-day={day}
			inert={leaving}
			className="relative z-10 bg-panel"
		>
			<div className="flex min-h-9 items-center gap-2 bg-inset/60 pr-2 pl-3.5 font-medium text-muted text-xs">
				{children}
			</div>
		</li>
	);
}

/** 这么久以内做完的，结论可能还在路上。 */
const FRESH_MS = 15_000;

/** 一行里要回到页面去做的事。 */
export interface RowActs {
	open(thread: Thread, open: boolean): void;
	seen: MarkSeen;
	/** 回一句：开始发是 true，没发出去是 false */
	sending(thread: Thread, on: boolean): void;
	archive(thread: Thread): void;
}

/** 引用一直不变、做的总是最近一次渲染给的：不让回调换新带着几百行一起重画。 */
export function useRowActs(acts: RowActs): RowActs {
	const latest = useRef(acts);
	useLayoutEffect(() => {
		latest.current = acts;
	});
	const [fixed] = useState<RowActs>(() => ({
		open: (...a) => latest.current.open(...a),
		seen: (...a) => latest.current.seen(...a),
		sending: (...a) => latest.current.sending(...a),
		archive: (...a) => latest.current.archive(...a),
	}));
	return fixed;
}

interface RowProps {
	item: DoneItem;
	/** 缩成一行 */
	brief: boolean;
	/** 代替「几分钟前」的时间 */
	when?: string | undefined;
	motion: Motion;
	result: ThreadResult | undefined;
	/** 没有记录时用完成通知的正文 */
	preview: string | undefined;
	/** 行里要写的项目；块里都是同一个项目时不写 */
	project: Project | undefined;
	/** 按项目分组时在行里写谁派的 */
	showFrom: boolean;
	now: number;
	open: boolean;
	acts: RowActs;
}

/** 别的线程有变化时清单会重算，条目与动效是新对象、内容没变的行不用重画。 */
function sameRow(a: RowProps, b: RowProps): boolean {
	const { item: ai, motion: am, ...ap } = a;
	const { item: bi, motion: bm, ...bp } = b;
	return (
		ai.thread === bi.thread &&
		ai.leaving === bi.leaving &&
		ai.held === bi.held &&
		am.className === bm.className &&
		(am.style as Record<string, unknown> | undefined)?.["--i"] ===
			(bm.style as Record<string, unknown> | undefined)?.["--i"] &&
		(Object.keys(ap) as (keyof typeof ap)[]).every((k) => ap[k] === bp[k])
	);
}

export const DoneRow = memo(function DoneRow({
	item,
	brief,
	when,
	motion,
	result,
	preview,
	project,
	showFrom,
	now,
	open,
	acts,
}: RowProps): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { thread } = item;
	const face = useThreadFace(thread);
	const li = useRef<HTMLLIElement>(null);
	const more = useRef<HTMLDivElement>(null);
	const on = open && !item.leaving;
	const small = brief && !on;
	// 从一行补成三行时，整行从原来的高度长起，和收起的那件同时到
	const from = useRef<number | null>(null);
	useLayoutEffect(() => {
		const row = li.current?.querySelector<HTMLElement>("[data-inbox-row]");
		if (!row) return;
		if (small) {
			from.current = heightOf(row);
			return;
		}
		const h = from.current;
		from.current = null;
		if (h === null || on) return;
		settle(row, [
			{ height: `${h}px`, overflow: "clip" },
			{ height: `${heightOf(row)}px`, overflow: "clip" },
		]);
		if (more.current) settle(more.current, [{ opacity: 0 }, { opacity: 1 }]);
	}, [small, on]);
	useFold(li, item.leaving === true);
	const [pressed, setPressed] = useState(false);
	const press = () => {
		setPressed(true);
		// 键盘标完接着落在下一条上；这一条马上收走，留着焦点会掉到页面开头
		const row = li.current;
		if (row?.contains(document.activeElement)) {
			const rows = Array.from(
				row
					.closest("[data-inbox-scroll]")
					?.querySelectorAll<HTMLElement>("[data-done-row]:not([inert])") ?? [],
			);
			const at = rows.indexOf(row);
			(rows[at + 1] ?? rows[at - 1])
				?.querySelector<HTMLElement>("[data-done-check]")
				?.focus({ preventScroll: true });
		}
		void acts.seen([thread]).finally(() => setPressed(false));
	};
	const queryClient = useQueryClient();
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: () =>
			// 看完和归档走这一行自己的：点开着的也当场收走，计数和动画与点圆钩一样
			threadRowGroups(thread, {
				to: workThreadPath(thread),
				navigate,
				queryClient,
				t,
			}).map((g) => ({
				...g,
				items: g.items.flatMap((i): MenuItem[] => {
					if (i.key === "unread" && thread.unread)
						return [{ ...i, onSelect: () => void acts.seen([thread]) }];
					if (i.key === "archive" && !thread.archivedAt)
						return canArchive(item.held)
							? [{ ...i, onSelect: () => acts.archive(thread) }]
							: [];
					return [i];
				}),
			})),
		panel: () => threadPanel(thread, t),
	});
	const title = parseTitleCard(thread.title).text || t("thread.untitled");
	// 有这次的记录就只认它：停下时没说话的，完成通知里留着的是上一轮的话
	const say = result ? result.excerpt : preview;
	const changes = result?.changes;
	const unresolved = leftOpen(thread);
	// 结论常比「做完了」晚几秒。画出来时还没有的，到了也不让这一行长高：刚做完的先留出两行，
	// 早就做完的不超过当时画了几行，一行都没有时写进「谁做的」那行的空处。点开或缩成一行以后重新算
	const words = useRef<HTMLParagraphElement>(null);
	const slot = useRef<{ lines: number } | null>(null);
	if (!small && !on && !slot.current && !result)
		slot.current = {
			lines: Date.now() - thread.stateChangedAt < FRESH_MS ? 2 : 0,
		};
	const kept = small || on ? null : slot.current;
	useLayoutEffect(() => {
		if (small || on) slot.current = null;
		else if (!result && slot.current && slot.current.lines < 2 && words.current)
			slot.current.lines = Math.round(
				heightOf(words.current) /
					Number.parseFloat(getComputedStyle(words.current).lineHeight),
			);
	});
	const pull = thread.pulls?.[0];
	// 点开前这一行在屏幕上的高度；点开后按它对齐，别的那条同时收起也不挪动
	const clickedAt = useRef<number | null>(null);
	const toggle = () => {
		clickedAt.current = on
			? null
			: (li.current?.getBoundingClientRect().top ?? null);
		refocus.current = true;
		acts.open(thread, !on);
	};
	// 一行和三行的标题是两个按钮，换过去时把焦点带上
	const refocus = useRef(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 开合之后才看
	useLayoutEffect(() => {
		if (refocus.current)
			li.current
				?.querySelector<HTMLElement>("button[aria-expanded]")
				?.focus({ preventScroll: true });
		refocus.current = false;
	}, [on]);
	// 收起、看完、换一条点开，都回到点开前的滚动位置。放在清理里：先于新点开那条的对齐
	useLayoutEffect(() => {
		const row = li.current;
		const pane = row?.closest<HTMLElement>("[data-inbox-scroll]");
		if (!on || !row || !pane) return;
		if (clickedAt.current !== null)
			pane.scrollTop += row.getBoundingClientRect().top - clickedAt.current;
		const before = pane.scrollTop;
		return () => {
			pane.scrollTop = before;
		};
	}, [on]);
	const time = (
		<time className="shrink-0 text-2xs text-faint tabular-nums">
			{when ?? formatRelative(activityOf(thread), now)}
		</time>
	);
	const titleClass =
		"text-left text-fg text-sm leading-5 outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:outline-[var(--ring)] focus-visible:after:-outline-offset-2";
	return (
		<li
			ref={li}
			data-done-row={thread.id}
			data-brief={small || undefined}
			data-open={on || undefined}
			className={item.leaving ? undefined : motion.className}
			style={motion.style}
			inert={item.leaving}
			aria-hidden={item.leaving}
		>
			<div
				className={`transition-colors duration-150 ${on ? "bg-raised" : ""}`}
			>
				<div
					ref={ctxRef}
					data-ctx-touch=""
					data-inbox-row={thread.id}
					data-inbox-state="ready"
					className={`relative flex pr-2 pl-3.5 transition-colors duration-150 ${small ? "min-h-9 items-center gap-3 pointer-coarse:min-h-11" : "items-start gap-3 pt-3"} ${on ? "done-stick sticky -top-[calc(var(--spacing)*4+1px)] z-20 bg-raised pb-1 sm:-top-[calc(var(--spacing)*6+1px)]" : `hover:bg-hover active:bg-active/70 ${small ? "" : "pb-3"}`}`}
				>
					<span
						className={`grid w-[34px] shrink-0 place-items-center ${small ? "" : "mt-0.5"}`}
					>
						<ThreadFace thread={thread} size={small ? 22 : 34} />
					</span>
					{small ? (
						<>
							<span className="flex min-w-0 flex-1 items-baseline gap-2.5">
								<button
									type="button"
									aria-expanded={false}
									onClick={toggle}
									className={`min-w-0 truncate font-medium sm:max-w-[60%] sm:shrink-0 ${titleClass}`}
								>
									{title}
								</button>
								{/* 宽屏一行里还放得下结论的开头 */}
								<span className="hidden min-w-0 flex-1 truncate text-faint text-xs sm:block">
									{say}
								</span>
							</span>
							{time}
						</>
					) : (
						<div className="min-w-0 flex-1">
							<div className="flex items-baseline gap-3">
								<button
									type="button"
									aria-expanded={on}
									onClick={toggle}
									className={`min-w-0 flex-1 font-semibold ${titleClass} ${on ? "" : "truncate"}`}
								>
									{title}
								</button>
								{time}
							</div>
							<div ref={more}>
								{!on &&
								(kept && result ? kept.lines > 0 : say || kept?.lines) ? (
									<p
										ref={words}
										data-inbox-preview=""
										className={`m-0 mt-0.5 break-words text-muted text-sm leading-[1.45] ${
											kept && result && kept.lines === 1
												? "line-clamp-1"
												: "line-clamp-2"
										} ${kept?.lines === 2 ? "min-h-[2.9em]" : ""}`}
									>
										{say}
									</p>
								) : null}
								<div
									className={`flex min-w-0 items-center gap-x-2.5 gap-y-1 text-faint text-xs ${on ? "mt-0.5" : "mt-1.5"} ${kept ? "min-h-5 overflow-hidden" : "flex-wrap"}`}
								>
									<span className="max-w-full truncate font-medium text-muted">
										{face.name}
									</span>
									{showFrom ? (
										<RowFrom thread={thread} />
									) : (
										project && (
											<span className="inline-flex min-w-0 items-center gap-1.5">
												<ProjectBadge
													name={project.name}
													icon={project.icon}
													size={14}
												/>
												<span className="min-w-0 truncate">{project.name}</span>
											</span>
										)
									)}
									{item.held && (
										<span role="status" className="inline-flex">
											<Badge tone={item.held === "error" ? "err" : "accent"}>
												{t(`inbox.done.held.${item.held}`)}
											</Badge>
										</span>
									)}
									{/* 点开后这几样在下面各有一块，行头不再写 */}
									{!on && changes && changes.files > 0 && (
										<span
											data-done-changes=""
											className="inline-flex shrink-0 items-center gap-1.5 tabular-nums"
										>
											{filesText(changes, t)}
											<Lines add={changes.additions} del={changes.deletions} />
										</span>
									)}
									{!on && pull && (
										<span
											title={prStatusText(pull, t)}
											className="inline-flex shrink-0 items-center gap-1 tabular-nums"
										>
											<Icon
												name={prIcon(pull)}
												size={12}
												aria-label={prStatusText(pull, t)}
												className={
													pull.state === "merged"
														? "text-accent-ink"
														: pull.state === "open"
															? "text-ok"
															: ""
												}
											/>
											#{pull.number}
										</span>
									)}
									{!on && unresolved > 0 && (
										<Badge tone="warn">
											{t("inbox.done.open", { count: unresolved })}
										</Badge>
									)}
									{!on && pullFailing(thread) && (
										<Badge tone="err">{t("inbox.done.checksFailed")}</Badge>
									)}
									{result?.outcome === "stopped" && (
										<Badge>{t("inbox.done.stopped")}</Badge>
									)}
									{kept?.lines === 0 && result && say && (
										<span
											data-inbox-preview=""
											title={say}
											className="min-w-0 flex-1 truncate text-muted"
										>
											{say}
										</span>
									)}
								</div>
							</div>
						</div>
					)}
					{/* 点开后底下有「看完了」，这里换成收起 */}
					{on ? (
						<span
							aria-hidden
							className="grid h-9 w-9 shrink-0 place-items-center text-faint pointer-coarse:w-11"
						>
							<Icon name="chevronUp" size={14} />
						</span>
					) : (
						<SeenKey
							title={title}
							small={small}
							sealed={pressed || item.leaving === true}
							onPress={press}
						/>
					)}
				</div>
				{on && (
					<div className="px-3.5 pt-3 pb-3.5 sm:pr-4 sm:pl-[60px]">
						<DoneBody
							thread={thread}
							result={result}
							preview={preview}
							held={item.held}
							onSeen={press}
							onClose={toggle}
							onSending={(x) => acts.sending(thread, x)}
							onArchive={() => acts.archive(thread)}
							onReplied={() =>
								showToast({
									text: t("inbox.done.replied", { name: face.name }),
								})
							}
						/>
					</div>
				)}
			</div>
		</li>
	);
}, sameRow);

/** 按项目分组时行里的来处：派它的 Space 或 Bot，头像加名字。 */
function RowFrom({ thread }: { thread: Thread }): ReactNode {
	const from = doneFrom(thread);
	const spaces = useSpaces().data?.spaces;
	const bot = from.kind === "bot" ? from.id : null;
	const botName = useBotName(bot ?? PRIMARY_BOT_ID, bot !== null);
	if (from.kind === "own") return null;
	const space =
		from.kind === "space" ? spaces?.find((s) => s.id === from.id) : undefined;
	const name = bot ? botName : (space?.name ?? "Space");
	return (
		<span className="inline-flex min-w-0 items-center gap-1.5">
			{bot ? (
				<AssistantAvatar botId={bot} size={14} shape="circle" />
			) : (
				<ProjectBadge name={name} icon={space?.icon} size={14} />
			)}
			<span className="min-w-0 truncate">{name}</span>
		</span>
	);
}
