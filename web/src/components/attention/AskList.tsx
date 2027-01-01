/**
 * 「等你的」一列卡：收件箱和手机首页共用。答掉的原地换成一行结果，停 {@link HOLD_MS} 再收起，下面的卡这时才往上走；
 * 列表一动按钮就可能换到手指下面，刚变过的 {@link SETTLE_MS} 内不接点击。
 */
import {
	type MouseEvent,
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { cardId, type WaitingEntry } from "../../lib/inbox";
import { type Leaving, useListPresence } from "../../lib/list-presence";
import { SETTLE_MS } from "../ui/twice";
import { AskCard } from "./AskCard";
import { HOLD_MS } from "./AskVerdict";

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
	const shown = useMemo(() => {
		const ids = new Set(queue.map(cardId));
		const held = [...settled.values()]
			.map((h) => h.entry)
			.filter((e) => !ids.has(cardId(e)));
		if (held.length === 0) return queue.slice(0, max);
		// 同一条线程还有下一个请求：等这张收起再露出来，不两张叠着
		const keys = new Set(held.map((e) => e.key));
		return [...held, ...queue.filter((e) => !keys.has(e.key))]
			.sort(order)
			.slice(0, max);
	}, [queue, settled, max]);
	const { live, arrived } = useListPresence(shown, cardId, order);
	return { items: live, arrived, settled, hold, release, settle };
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
	const { t } = useTranslation();
	const { items, arrived, settled, hold, release, settle } = list;
	const shown = items
		.filter((e) => !e.leaving)
		.map(cardId)
		.join("|");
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
						{/* 间隔放在里面，收起时一起收掉，不会最后跳一下 */}
						<div className="pb-2.5">
							<AskCard
								entry={e}
								now={now}
								where={where}
								settled={settled.get(id)?.text}
								onSending={(on) => (on ? hold(e) : release(e))}
								onSettled={(text, elsewhere) =>
									settle(e, elsewhere ? t("attention.quick.gone") : text)
								}
								{...(onLater ? { onLater: () => onLater(e) } : {})}
							/>
						</div>
					</li>
				);
			})}
		</ul>
	);
}
