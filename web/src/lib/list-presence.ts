/**
 * 列表条目的进出（收件箱的行、「Bot 等你的」卡片）：离开的条目再留 LEAVE_MS，带 `leaving` 播收起动画（`.inbox-leave`）、留在原位；
 * 新到的条目（上一次提交里没有这个键）记入 `arrived`，ARRIVE_MS 内带 `.inbox-arrive`。
 * 离场记录按键唯一：同键回来就撤销离场，再次离开记到新一批的计时器上（旧的到点时认不出它，删不到新一轮）。
 * 计时器只在键回来或卸载时清：`items` 随时间重算（如每分钟的 `now`），不能因此取消收起。
 * 首次挂载不算新到（首次出场由页面自己负责）。`keyOf` 与 `order` 须是稳定的函数（模块级），它们不进依赖。
 */
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

/** 离开的条目收起的时长，与 index.css 的 `.inbox-leave` 一致。 */
export const LEAVE_MS = 180;
/** 动画晚一两帧才起步：到点再多留一会儿，收到底了才拿掉，不然最后几像素会跳一下。 */
const LEAVE_SLACK_MS = 60;
/** 新到的条目保留 `.inbox-arrive` 的时长（≥ 动画 220ms）：期间重渲染不会摘掉类名把动画截断。 */
export const ARRIVE_MS = 300;

/**
 * 眼前这一帧的时刻。页面卡住时，计时器到点了画面可能还停在卡住之前：收起的那行没收完就拿掉，下面的会跳一下。
 * 没有时间线（单测）或页面在后台时没有帧可等。
 */
const frameTime = (): number => {
	const t = document.hidden ? null : document.timeline?.currentTime;
	return typeof t === "number" ? t : Number.POSITIVE_INFINITY;
};

/** 等画面走到收起的最后一帧，最多再等这么久 */
const FRAME_WAIT_MS = 1000;

export type Leaving<T> = T & { leaving?: boolean };

export function useListPresence<T extends object>(
	items: readonly T[],
	keyOf: (item: T) => string,
	/** 离开的条目插回原位用的排序（与 `items` 的顺序一致） */
	order: (a: T, b: T) => number,
): { live: Leaving<T>[]; arrived: ReadonlySet<string> } {
	const prev = useRef<readonly T[] | null>(null);
	// 键 → 它所在那一批的计时器：一起离开的一起拿掉，几百条只重画一次
	const timers = useRef(new Map<string, number>());
	const frames = useRef(new Set<number>());
	const arrivals = useRef(new Map<string, number>());
	const [gone, setGone] = useState<ReadonlyMap<string, T>>(() => new Map());
	// 渲染时就要知道谁是新到的（它的第一帧就得带动效类）；对照的是上一次提交的条目
	const keys = items.map(keyOf);
	const t0 = Date.now();
	if (prev.current) {
		const before = new Set(prev.current.map(keyOf));
		for (const k of keys)
			if (!before.has(k) && !arrivals.current.has(k))
				arrivals.current.set(k, t0);
	}
	const arrived = new Set<string>();
	for (const [k, at] of arrivals.current)
		if (t0 - at < ARRIVE_MS) arrived.add(k);
	// 画面更新前就记下离开的：晚一步，下一次渲染会先少掉它们一帧
	// biome-ignore lint/correctness/useExhaustiveDependencies: keyOf 是稳定的模块级函数
	useLayoutEffect(() => {
		const keep = new Set(items.map(keyOf));
		for (const [k, at] of arrivals.current)
			if (!keep.has(k) || Date.now() - at >= ARRIVE_MS)
				arrivals.current.delete(k);
		for (const k of timers.current.keys())
			if (keep.has(k)) timers.current.delete(k);
		const left = (prev.current ?? []).filter((i) => !keep.has(keyOf(i)));
		prev.current = items;
		setGone((g) => {
			let next: Map<string, T> | null = null;
			for (const k of g.keys())
				if (keep.has(k)) {
					next ??= new Map(g);
					next.delete(k);
				}
			for (const i of left) {
				next ??= new Map(g);
				next.set(keyOf(i), i);
			}
			return next ?? g;
		});
		if (left.length === 0) return;
		// 动画从下一帧才开始走，页面可能正卡在这中间：起点取那一帧的时刻，不取现在的
		const behind = !Number.isFinite(frameTime());
		let from = Number.POSITIVE_INFINITY;
		const first = requestAnimationFrame(() => {
			frames.current.delete(first);
			from = frameTime();
		});
		frames.current.add(first);
		const drop = () => {
			// 中途回来过的不归这一批管：它的记录已经撤掉，或换成了后一批的
			const over = left
				.map(keyOf)
				.filter((k) => timers.current.get(k) === batch);
			for (const k of over) timers.current.delete(k);
			setGone((g) => {
				const next = new Map(g);
				for (const k of over) next.delete(k);
				return next.size === g.size ? g : next;
			});
		};
		const batch = window.setTimeout(() => {
			// 在后台开始收的没有起点可比
			if (behind || !Number.isFinite(frameTime())) return drop();
			const until = performance.now() + FRAME_WAIT_MS;
			// 画出来的那一帧已经收到底了才拿掉
			const wait = () => {
				const id = requestAnimationFrame(() => {
					frames.current.delete(id);
					if (frameTime() < from + LEAVE_MS && performance.now() < until)
						wait();
					else drop();
				});
				frames.current.add(id);
			};
			wait();
		}, LEAVE_MS + LEAVE_SLACK_MS);
		for (const i of left) timers.current.set(keyOf(i), batch);
	}, [items]);
	useEffect(() => {
		const pending = timers.current;
		const waiting = frames.current;
		return () => {
			for (const t of pending.values()) clearTimeout(t);
			for (const id of waiting) cancelAnimationFrame(id);
		};
	}, []);
	// biome-ignore lint/correctness/useExhaustiveDependencies: keyOf / order 是稳定的模块级函数
	const live = useMemo(() => {
		const keep = new Set(items.map(keyOf));
		const away = new Map(gone);
		// 刚离开的这一次渲染就留在原处：少渲染一次，那一行会被拆掉重建，做到一半的动画也断了
		for (const i of prev.current ?? [])
			if (!keep.has(keyOf(i))) away.set(keyOf(i), i);
		const leaving = [...away.entries()]
			.filter(([k]) => !keep.has(k))
			.map(([, i]) => ({ ...i, leaving: true }));
		if (leaving.length === 0) return [...items];
		return [...items, ...leaving].sort(order);
	}, [items, gone]);
	return { live, arrived };
}
