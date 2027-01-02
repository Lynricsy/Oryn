/**
 * 「等你的」一列卡：收件箱和手机首页共用。答掉的原地换成一行结果，停 {@link HOLD_MS} 再收起，下面的卡这时才往上走；
 * 还能撤回的留在原处，送到了才收（`Held.tsx`）。列表一动按钮就可能换到手指下面，刚变过的 {@link SETTLE_MS} 内不接点击。
 */
import {
	type MouseEvent,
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
import { askLine, askViewOf } from "../../lib/ask-view";
import { type Held, heldOf, isActive, leftovers } from "../../lib/held";
import { cardId, type WaitingEntry, waitingEntryHref } from "../../lib/inbox";
import { type Leaving, useListPresence } from "../../lib/list-presence";
import { motionAllowed } from "../../lib/motion";
import { plainSnippet } from "../../lib/plain-snippet";
import {
	dismissHeld,
	useDismissedHeld,
	useHeldAnswers,
} from "../../state/held-answers";
import { useIndex } from "../../state/stores";
import { SETTLE_MS } from "../ui/twice";
import { AskCard } from "./AskCard";
import { HOLD_MS } from "./AskVerdict";
import { AskFace } from "./ask-who";
import { goneText } from "./gone-text";
import { HeldRow, useHeldPhase } from "./Held";
import { useAskKeys } from "./use-ask-keys";

const order = (a: WaitingEntry, b: WaitingEntry) =>
	a.since - b.since || a.key.localeCompare(b.key);

export interface AskItems {
	items: readonly Leaving<WaitingEntry>[];
	arrived: ReadonlySet<string>;
	/** 正在交（没有 `text`）和刚答完、还停着的那几张：从清单里消失了也先留在原处 */
	settled: ReadonlyMap<
		string,
		{ entry: WaitingEntry; text?: string | undefined }
	>;
	hold(entry: WaitingEntry): void;
	release(entry: WaitingEntry): void;
	settle: (entry: WaitingEntry, text: string) => void;
	/** 还在清单里等着答的，按卡 */
	waiting: ReadonlySet<string>;
	/** 不确定送到没有、主人要再答一次的，按卡 */
	again: ReadonlySet<string>;
	reopen(entry: WaitingEntry): void;
	/** 没送出去、要单独说一声的，新的在前 */
	unsent: readonly Held[];
}

/** 没送出去、要单独说一声的。归档的线程是主人收起来的，不再提。 */
function useLeftovers(queue: readonly WaitingEntry[]): Held[] {
	const records = useHeldAnswers();
	const dismissed = useDismissedHeld();
	const threads = useIndex((s) => s.threads);
	return useMemo(
		() =>
			leftovers(records.values(), queue, dismissed).filter(
				({ answer }) => !threads[answer.threadId]?.archivedAt,
			),
		[records, queue, dismissed, threads],
	);
}

/** 排在最前的 `max` 张；刚答完的先占着原来的位置。 */
export function useAskItems(
	queue: readonly WaitingEntry[],
	max = Number.POSITIVE_INFINITY,
): AskItems {
	const [settled, setSettled] = useState<AskItems["settled"]>(() => new Map());
	const timers = useRef(new Set<number>());
	useEffect(() => {
		const pending = timers.current;
		return () => {
			for (const id of pending) clearTimeout(id);
		};
	}, []);
	const hold = useCallback((entry: WaitingEntry, text?: string) => {
		setSettled((m) => new Map(m).set(cardId(entry), { entry, text }));
	}, []);
	const release = useCallback((entry: WaitingEntry) => {
		setSettled((m) => {
			const next = new Map(m);
			next.delete(cardId(entry));
			return next;
		});
	}, []);
	const settle = useCallback(
		(entry: WaitingEntry, text: string) => {
			hold(entry, text);
			const timer = window.setTimeout(() => {
				timers.current.delete(timer);
				release(entry);
			}, HOLD_MS);
			timers.current.add(timer);
		},
		[hold, release],
	);
	const [again, setAgain] = useState<ReadonlySet<string>>(() => new Set());
	const reopen = useCallback((entry: WaitingEntry) => {
		setAgain((s) => new Set(s).add(cardId(entry)));
	}, []);
	const records = useHeldAnswers();
	const unsent = useLeftovers(queue);
	const waiting = useMemo(() => new Set(queue.map(cardId)), [queue]);
	const shown = useMemo(() => {
		// 这台设备上答的，送到之前、没送出去没关掉的，都留在原处
		const own = [
			...[...records.values()].filter((h) => isActive(h.answer)),
			...unsent,
		].flatMap((h) => h.mine?.entry ?? []);
		const held = [
			...new Map(
				[...own, ...[...settled.values()].map((h) => h.entry)].map((e) => [
					cardId(e),
					e,
				]),
			).values(),
		].filter((e) => !waiting.has(cardId(e)));
		if (held.length === 0) return queue.slice(0, max);
		// 同一条线程还有下一个请求：等这张收起再露出来，不两张叠着
		const keys = new Set(held.map((e) => e.key));
		return [...held, ...queue.filter((e) => !keys.has(e.key))]
			.sort(order)
			.slice(0, max);
	}, [queue, waiting, settled, records, unsent, max]);
	const { live, arrived } = useListPresence(shown, cardId, order);
	return {
		items: live,
		arrived,
		settled,
		hold,
		release,
		settle,
		waiting,
		again,
		reopen,
		unsent,
	};
}

export function AskList({
	list,
	now,
	where,
	enter,
	onLater,
}: {
	list: AskItems;
	now: number;
	where: "page" | "home";
	/** 首次进入页面时依次出场 */
	enter?: () => { className: string; style?: React.CSSProperties };
	/** 首页放不下的：打开弹窗，从这件答起 */
	onLater?: (entry: WaitingEntry) => void;
}): ReactNode {
	const { items, arrived } = list;
	const shown = items
		.filter((e) => !e.leaving)
		.map(cardId)
		.join("|");
	const box = useRef<HTMLUListElement>(null);
	useAskKeys(box, where === "page");
	const changedAt = useRef(Number.NEGATIVE_INFINITY);
	const last = useRef(shown);
	useLayoutEffect(() => {
		if (last.current === shown) return;
		last.current = shown;
		changedAt.current = performance.now();
	}, [shown]);
	const guard = (e: MouseEvent) => {
		if (performance.now() - changedAt.current >= SETTLE_MS) return;
		e.preventDefault();
		e.stopPropagation();
	};
	return (
		<ul
			ref={box}
			data-ask-list=""
			onClickCapture={guard}
			className="m-0 flex list-none flex-col p-0"
		>
			{items.map((e) => {
				const id = cardId(e);
				const motion = e.leaving
					? { className: "inbox-leave" }
					: arrived.has(id)
						? { className: "inbox-arrive" }
						: (enter?.() ?? { className: "" });
				return (
					<li key={id} {...motion} inert={e.leaving} aria-hidden={e.leaving}>
						{/* 间隔放在里面再隔一层，收起时才收得到 0，不会最后跳一下 */}
						<div>
							<div className="pb-2.5">
								<AskItem
									entry={e}
									list={list}
									now={now}
									where={where}
									{...(onLater ? { onLater: () => onLater(e) } : {})}
								/>
							</div>
						</div>
					</li>
				);
			})}
		</ul>
	);
}

/** 上面那张卡在原处变高时，正在写的、鼠标或手指底下的那一处留在原位：把多出来的滚上去。 */
function keepPlace(card: HTMLElement, by: number): void {
	const typing = document.activeElement;
	const at = typing?.matches("textarea, input")
		? typing
		: [...document.querySelectorAll(":hover")].at(-1);
	const below = Node.DOCUMENT_POSITION_FOLLOWING;
	if (!at || card.contains(at)) return;
	if (!(card.compareDocumentPosition(at) & below)) return;
	let pane = card.parentElement;
	while (pane && !/auto|scroll/.test(getComputedStyle(pane).overflowY))
		pane = pane.parentElement;
	if (pane?.contains(at)) pane.scrollTop += by;
}

/** 一张卡；答了还没送到、没送出去的缩成一行。 */
function AskItem({
	entry,
	list,
	now,
	where,
	onLater,
}: {
	entry: WaitingEntry;
	list: AskItems;
	now: number;
	where: "page" | "home";
	onLater?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { settled, waiting, again, hold, release, settle, reopen } = list;
	const id = cardId(entry);
	const threads = useIndex((s) => s.threads);
	const records = useHeldAnswers();
	const held = useMemo(() => heldOf(records.values(), entry), [records, entry]);
	const live = useHeldPhase(held && isActive(held.answer) ? held : undefined);
	// 送到了：保持收走前的样子，缩成一行的不再变回整张卡
	const last = useRef(live);
	if (live) last.current = live;
	const phase =
		live ?? (held?.answer.state === "sent" ? last.current : undefined);
	// 不确定送到没有的，提问多半还在等：先缩成一行让他去对话里看，点了「再答一次」才摊开，免得顺手又送一份
	const unsure =
		held?.answer.state === "failed" && held.answer.reason === "unconfirmed";
	const open = again.has(id) || (waiting.has(id) && !unsure);
	const row =
		held !== undefined &&
		!open &&
		(phase === "sending" || held.answer.state === "failed");
	const box = useRef<HTMLDivElement>(null);
	useShrink(box, row);
	// 一行和整张卡之间刚换过：「再答一次」连点的第二下不能落在选项上
	const swapped = useRef({ row, at: Number.NEGATIVE_INFINITY });
	useLayoutEffect(() => {
		if (swapped.current.row !== row)
			swapped.current = { row, at: performance.now() };
	}, [row]);
	return (
		<div
			ref={box}
			onClickCapture={(e) => {
				if (performance.now() - swapped.current.at >= SETTLE_MS) return;
				e.preventDefault();
				e.stopPropagation();
			}}
		>
			{row ? (
				<HeldRow
					held={held}
					face={<AskFace entry={entry} size={32} />}
					title={plainSnippet(askLine(askViewOf(entry, t, now)).text).text}
					href={waitingEntryHref(entry, threads)}
					onAgain={() => reopen(entry)}
				/>
			) : (
				<AskCard
					entry={entry}
					now={now}
					where={where}
					settled={settled.get(id)?.text}
					lost={!waiting.has(id) && again.has(id)}
					onSwap={keepPlace}
					onSending={(on) => (on ? hold(entry) : release(entry))}
					onHeld={() => release(entry)}
					onSettled={(text, elsewhere) => {
						// 作为消息再发过去了，不用再提醒
						if (held?.answer.state === "failed") dismissHeld(held.answer.id);
						settle(entry, elsewhere ? goneText(entry, t) : text);
					}}
					{...(onLater ? { onLater } : {})}
				/>
			)}
		</div>
	);
}

/** 卡片和一行之间换时，高度平滑过去，下面的卡不会一下跳开。 */
function useShrink(box: RefObject<HTMLDivElement | null>, row: boolean): void {
	const before = useRef<number>(undefined);
	useLayoutEffect(() => {
		const el = box.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => {
			before.current = el.offsetHeight;
		});
		ro.observe(el);
		return () => ro.disconnect();
	}, [box]);
	const was = useRef(row);
	useLayoutEffect(() => {
		const el = box.current;
		if (!el || was.current === row) return;
		was.current = row;
		const from = before.current;
		if (from === undefined || !motionAllowed()) return;
		el.animate(
			[
				{ height: `${from}px`, overflow: "clip" },
				{ height: `${el.offsetHeight}px`, overflow: "clip" },
			],
			{ duration: 220, easing: "cubic-bezier(0.2, 0.8, 0.2, 1)" },
		);
	}, [box, row]);
}
