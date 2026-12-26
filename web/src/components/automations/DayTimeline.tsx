/**
 * 接下来 24 小时会跑哪些：左边是最近的一件，右边一条时间轴，圆点是时刻，颜色跟来源项目的图标走。
 * 接口只给每条定时的下一次，所以数的是件数，不是次数。名字分两行错开，放不下的只留圆点；24 小时内没有就不显示。
 */
import {
	type CSSProperties,
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schedule } from "../../api/schedule-queries";
import { useSharedClock } from "../../lib/clock";
import { clockOf, formatUntil } from "../../lib/schedule-state";

const DAY = 86_400_000;

export interface Upcoming {
	schedule: Schedule;
	title: string;
	/** 圆点的色相 */
	hue: number;
}

/** 24 小时内要跑的，近的在前。 */
export function dueWithinDay(
	list: readonly Upcoming[],
	now: number,
): (Upcoming & { at: number })[] {
	return list
		.flatMap((u) => {
			const at = u.schedule.enabled ? u.schedule.nextRunAt : undefined;
			return at !== undefined && at - now < DAY
				? [{ ...u, at: Math.max(at, now) }]
				: [];
		})
		.sort((a, b) => a.at - b.at);
}

/** 估一个标签在 12px 字号下的宽度：时刻约 40px，汉字 12px，其余 6.6px。 */
function labelWidth(title: string): number {
	let w = 48;
	for (const ch of title) w += ch.charCodeAt(0) > 255 ? 12 : 6.6;
	return w;
}

/** 摆圆点与名字：圆点至少隔 14px；名字挑两行里先空出来的一行，都不空就不写。 */
export function layoutDay(
	items: readonly { at: number; title: string }[],
	now: number,
	width: number,
	/** 字号放大的倍数 */
	scale = 1,
): { x: number; label?: { x: number; lane: 0 | 1 } }[] {
	const gap = 14 * scale;
	const xs: number[] = [];
	for (const { at } of items)
		xs.push(Math.max(((at - now) / DAY) * width, (xs.at(-1) ?? -gap) + gap));
	// 挤出右端的往回让，仍旧一个挨一个
	for (let i = xs.length - 1, max = width; i >= 0; i--, max -= gap)
		xs[i] = Math.min(xs[i] ?? 0, max);
	const free = [-Infinity, -Infinity];
	return items.map(({ title }, i) => {
		const x = xs[i] ?? 0;
		const w = labelWidth(title) * scale;
		const left = Math.max(0, Math.min(x, width - w));
		const lane = free.findIndex((end) => end + 8 <= left);
		if (lane < 0 || w > width) return { x };
		free[lane] = left + w;
		return { x, label: { x: left, lane: lane as 0 | 1 } };
	});
}

export function DayTimeline({
	items,
	onOpen,
}: {
	items: readonly Upcoming[];
	onOpen: (s: Schedule) => void;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(30_000);
	const ref = useRef<HTMLDivElement>(null);
	const [{ width, scale }, setSize] = useState({ width: 0, scale: 1 });
	const due = dueWithinDay(items, now);
	const shown = due.length > 0;
	useEffect(() => {
		const el = ref.current;
		if (!shown || !el || typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(([entry]) => {
			if (entry)
				setSize({
					width: Math.round(entry.contentRect.width),
					scale: Number.parseFloat(getComputedStyle(el).fontSize) / 12 || 1,
				});
		});
		ro.observe(el);
		return () => ro.disconnect();
	}, [shown]);
	const [first] = due;
	if (!first) return null;
	const spots = layoutDay(due, now, width, scale);
	// 刻度落在本地的 0、4、8……点
	const ticks: number[] = [];
	const tick = new Date(now);
	tick.setHours(Math.floor(tick.getHours() / 4) * 4 + 4, 0, 0, 0);
	for (; tick.getTime() - now < DAY; tick.setHours(tick.getHours() + 4))
		ticks.push(tick.getTime());
	return (
		<section
			data-testid="automation-next"
			aria-label={t("automation.next24")}
			className="grid items-center gap-x-6 gap-y-1 rounded-lg bg-raised px-3.5 py-2.5 md:grid-cols-[auto_minmax(0,1fr)] md:px-[18px]"
		>
			<div className="flex min-w-0 flex-wrap items-baseline gap-x-2 md:max-w-[230px] md:flex-col md:gap-0">
				<span className="w-full text-muted text-xs">
					{t("automation.next24")}
					<span className="ml-2 tabular-nums">
						{t("automation.items", { count: due.length })}
					</span>
				</span>
				<b className="font-semibold text-[19px]/[1.35] tabular-nums">
					{formatUntil(first.at - now, t)}
				</b>
				<span className="min-w-0 max-w-full truncate text-sm">
					{first.title}
				</span>
			</div>
			<div ref={ref} className="relative isolate h-[6em] text-xs">
				<span
					aria-hidden
					className="absolute inset-x-0 bottom-[1.58em] h-0.5 rounded-full bg-border-strong before:absolute before:-bottom-1 before:left-0 before:h-2.5 before:w-[3px] before:rounded-full before:bg-accent"
				/>
				{width > 0 &&
					ticks.map((at) => {
						const x = ((at - now) / DAY) * width;
						// 贴着两端的刻度会伸出去
						if (x < 14 * scale || x > width - 14 * scale) return null;
						const h = new Date(at).getHours();
						return (
							<span
								key={at}
								aria-hidden
								className="absolute -bottom-px -translate-x-1/2 whitespace-nowrap text-2xs text-faint tabular-nums"
								style={{ left: x }}
							>
								{h === 0 ? t("automation.day.tomorrow") : `${h}:00`}
							</span>
						);
					})}
				{width > 0 &&
					due.map((d, i) => {
						const spot = spots[i];
						if (!spot) return null;
						const hue = { "--h": d.hue } as CSSProperties;
						const name = `${clockOf(d.at)} ${d.title}`;
						return (
							<span key={d.schedule.id} className="contents">
								<button
									type="button"
									title={name}
									aria-label={name}
									data-next={d.schedule.id}
									onClick={() => onOpen(d.schedule)}
									className="thread-mark absolute bottom-[1.25em] h-2.5 w-2.5 -translate-x-1/2 rounded-full ring-2 ring-raised transition-[scale] duration-150 after:absolute after:-inset-x-0.5 after:-inset-y-2 hover:scale-125"
									style={{ ...hue, left: spot.x }}
								/>
								{spot.label && (
									<button
										type="button"
										tabIndex={-1}
										aria-hidden
										onClick={() => onOpen(d.schedule)}
										className={`absolute flex items-center gap-1.5 whitespace-nowrap rounded pr-1 text-xs hover:bg-hover ${spot.label.lane === 0 ? "bottom-[2.3em]" : "bottom-[3.9em]"}`}
										style={{ ...hue, left: spot.label.x }}
									>
										<span className="thread-mark h-3 w-0.5 rounded-full" />
										<b className="font-semibold text-muted tabular-nums">
											{clockOf(d.at)}
										</b>
										{d.title}
									</button>
								)}
							</span>
						);
					})}
			</div>
		</section>
	);
}
