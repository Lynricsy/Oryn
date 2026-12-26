/**
 * 每天一格的活动图：一列一周（周一在上）。所选范围内用主题色，其余用灰色；还没有记录的日子只画框。
 * 方向键移动、回车打开那天；读数由调用方写在标题行（`onSelect`）。
 */
import { type ReactNode, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { useElementWidth } from "../files/hooks";
import type { Selection } from "./StackedBars";

export interface HeatDay {
	start: number;
	/** null = 那天还没有记录 */
	value: number | null;
}

const LEFT = 32;
const TOP = 18;
const GAP = 3;
const QUANTILES = [0.3, 0.62, 0.88];

/** 有用量的日子按分位分四档，免得一天的高点把其余全压成最浅。 */
export function heatLevels(
	values: readonly (number | null)[],
): (v: number | null) => number {
	const sorted = values
		.filter((v): v is number => v !== null && v > 0)
		.sort((a, b) => a - b);
	const cuts = QUANTILES.map((q) => sorted[Math.floor(sorted.length * q)] ?? 0);
	return (v) => (v && v > 0 ? 1 + cuts.filter((c) => v > c).length : 0);
}

export function Heatmap({
	days,
	from,
	to,
	selected,
	onSelect,
	onOpen,
	ariaLabel,
	describe,
}: {
	/** 从周一开始、逐日相连 */
	days: HeatDay[];
	/** 所选范围 */
	from: number;
	to: number;
	selected: Selection | null;
	onSelect: (s: Selection | null) => void;
	onOpen: (day: HeatDay) => void;
	ariaLabel: string;
	describe: (day: HeatDay) => string;
}): ReactNode {
	const { i18n } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	const pointer = useRef("mouse");
	const width = useElementWidth(ref, 600);
	const cols = Math.max(1, Math.ceil(days.length / 7));
	const pitch = Math.min((width - LEFT + GAP) / cols, 15 + GAP);
	const size = Math.max(1, pitch - GAP);
	const level = useMemo(() => heatLevels(days.map((d) => d.value)), [days]);
	const { months, weekdays } = useMemo(() => {
		const month = new Intl.DateTimeFormat(i18n.language, { month: "short" });
		const wd = new Intl.DateTimeFormat(i18n.language, { weekday: "short" });
		const out: { x: number; text: string }[] = [];
		let last = -1;
		for (let c = 0; c < cols; c++) {
			// 这一周里有 1 号才标，标在 1 号所在的那一列
			const first = days
				.slice(c * 7, c * 7 + 7)
				.find((d) => new Date(d.start).getDate() === 1);
			if (!first) continue;
			if (last >= 0 && (c - last) * pitch < 30) continue;
			last = c;
			out.push({ x: LEFT + c * pitch, text: month.format(first.start) });
		}
		return {
			months: out,
			weekdays: [0, 2, 4].map((r) => ({
				r,
				text: days[r] ? wd.format(days[r].start) : "",
			})),
		};
	}, [days, cols, pitch, i18n.language]);
	const cur = selected ? days[selected.i] : undefined;
	const at = (e: { target: EventTarget }) => {
		const i = (e.target as Element).getAttribute?.("data-i");
		return i === null || i === undefined ? -1 : Number(i);
	};
	const move = (d: number) => {
		const next = Math.min(
			days.length - 1,
			Math.max(0, (selected?.i ?? days.length - 1) + (selected ? d : 0)),
		);
		onSelect({ i: next, pinned: true });
	};
	return (
		// biome-ignore lint/a11y/useSemanticElements: 不是 fieldset，是可聚焦的图表控件（方向键选日）
		<div
			ref={ref}
			role="group"
			aria-label={ariaLabel}
			// biome-ignore lint/a11y/noNoninteractiveTabindex: 要能聚焦才能用方向键
			tabIndex={0}
			data-testid="stats-heatmap"
			className="w-full select-none rounded-md focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-4"
			onPointerDown={(e) => {
				pointer.current = e.pointerType;
			}}
			onPointerMove={(e) => {
				if (e.pointerType === "touch") return;
				const i = at(e);
				if (i !== (selected?.i ?? -1))
					onSelect(i < 0 ? null : { i, pinned: false });
			}}
			onPointerLeave={(e) => {
				if (e.pointerType !== "touch") onSelect(null);
			}}
			onClick={(e) => {
				const i = at(e);
				const day = days[i];
				if (!day || day.value === null) return onSelect(null);
				if (pointer.current === "touch" && selected?.i !== i)
					return onSelect({ i, pinned: true });
				onOpen(day);
			}}
			onKeyDown={(e) => {
				const d = { ArrowLeft: -7, ArrowRight: 7, ArrowUp: -1, ArrowDown: 1 }[
					e.key
				];
				if (d !== undefined) {
					e.preventDefault();
					move(d);
				} else if (e.key === "Enter" && cur && cur.value !== null) {
					e.preventDefault();
					onOpen(cur);
				} else if (e.key === "Escape" && selected) {
					e.preventDefault();
					onSelect(null);
				}
			}}
			onBlur={() => selected?.pinned && onSelect(null)}
		>
			<svg
				aria-hidden
				width={width}
				height={TOP + 7 * pitch}
				viewBox={`0 0 ${width} ${TOP + 7 * pitch}`}
				className="block text-[11px]"
				fill="var(--text-faint)"
			>
				{months.map((m) => (
					<text key={m.x} x={m.x} y={9}>
						{m.text}
					</text>
				))}
				{weekdays.map((w) => (
					<text key={w.r} x={0} y={TOP + w.r * pitch + size / 2 + 4}>
						{w.text}
					</text>
				))}
				{days.map((d, i) => {
					const lv = level(d.value);
					const on = d.start >= from && d.start < to;
					const none = d.value === null;
					return (
						<rect
							key={d.start}
							data-i={i}
							data-day={none ? undefined : d.start}
							x={LEFT + Math.floor(i / 7) * pitch + (none ? 0.5 : 0)}
							y={TOP + (i % 7) * pitch + (none ? 0.5 : 0)}
							width={size - (none ? 1 : 0)}
							height={size - (none ? 1 : 0)}
							rx={Math.min(3, size / 3.4)}
							fill={
								none
									? "none"
									: lv === 0
										? "var(--stats-heat-0)"
										: `var(--stats-${on ? "heat" : "past"}-${lv})`
							}
							stroke={
								i === selected?.i
									? "var(--text)"
									: none
										? "var(--line)"
										: "none"
							}
							strokeWidth={i === selected?.i ? 1.5 : 1}
							className={none ? "" : "cursor-pointer"}
						/>
					);
				})}
			</svg>
			<span className="sr-only" aria-live="polite">
				{selected?.pinned && cur ? describe(cur) : ""}
			</span>
		</div>
	);
}
