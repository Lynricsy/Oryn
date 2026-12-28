/**
 * 统计页的堆叠柱图。与 `StackedBars` 不同，读数不用浮层：选中的桶由调用方持有（{@link Selection}），数值写到图例里，
 * 图上只在柱顶标合计、在横轴标日期，所以旁边几天始终看得见。
 * 鼠标移动、方向键选桶；鼠标点击或回车打开这一桶（`onOpen`）；触屏第一下选中，再点同一桶打开。
 */
import { type ReactNode, useMemo, useRef } from "react";
import { useElementHeight, useElementWidth } from "../files/hooks";
import type { ChartSeries, Selection } from "./StackedBars";
import { stepSelection } from "./StackedBars";
import { niceScale } from "./scale";

export interface Bucket {
	key: string;
	/** 横轴短标签 */
	label: string;
	/** 选中时横轴上的写法与读屏用的全称 */
	long: string;
	weekend?: boolean;
}

const LEFT = 46;
const RIGHT = 2;
const TOP = 28;
const BOTTOM = 22;
/** 比这更薄的一层并进「其他」色，免得柱子里全是细纹 */
const THIN = 1.5;

const f1 = (n: number) => n.toFixed(1);

/** 估算文字宽度（11px）：中日韩字符约 11，其余约 6.2。 */
export function textWidth(s: string): number {
	let w = 0;
	for (const c of s) w += c.charCodeAt(0) > 0x2e7f ? 11 : 6.2;
	return w;
}

function clipText(s: string, max: number): string {
	if (textWidth(s) <= max) return s;
	let out = "";
	for (const c of s) {
		if (textWidth(out + c) > max - 8) break;
		out += c;
	}
	return `${out.trimEnd()}…`;
}

export function BarChart({
	buckets,
	series,
	values,
	format,
	formatAxis = format,
	whole = false,
	minHeight,
	elapsed = buckets.length,
	average,
	marks,
	notes = [],
	now,
	nowLabel,
	dim,
	selected,
	onSelect,
	onOpen,
	ariaLabel,
	animationKey,
}: {
	buckets: Bucket[];
	series: ChartSeries[];
	/** values[桶][系列] */
	values: number[][];
	format: (v: number) => string;
	formatAxis?: (v: number) => string;
	/** 数的是个数：刻度不落在半个上 */
	whole?: boolean;
	/** 最矮多高；所在的格子更高时跟着撑满 */
	minHeight: number;
	/** 已经开始的桶数；之后的还没发生，不画也不能选 */
	elapsed?: number;
	/** 每桶平均（虚线） */
	average?: number;
	/** 前一段同位置的值（柱上短横线） */
	marks?: (number | undefined)[];
	/** 标在柱顶的高点：数值与一行小字 */
	notes?: { i: number; text?: string }[];
	/** 「现在」落在第几个桶（可以是小数） */
	now?: number;
	nowLabel?: string;
	/** 只突出这个系列，其余变淡 */
	dim?: string | null;
	selected: Selection | null;
	onSelect: (s: Selection | null) => void;
	onOpen?: (i: number) => void;
	ariaLabel: string;
	/** 变化时重放入场动效 */
	animationKey: string;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	const pointer = useRef("mouse");
	const width = useElementWidth(ref, 600);
	const height = useElementHeight(ref, minHeight);
	const n = buckets.length;
	const { totals, max, step } = useMemo(() => {
		const tot = values.map((v) => v.reduce((a, x) => a + Math.max(x, 0), 0));
		const top = Math.max(0, ...tot, ...(marks ?? []).map((v) => v ?? 0));
		const s = Math.max(whole ? 1 : 0, niceScale(top, 4).step);
		return { totals: tot, step: s, max: Math.max(1, Math.ceil(top / s)) * s };
	}, [values, marks, whole]);
	const plotW = Math.max(0, width - LEFT - RIGHT);
	const plotH = height - TOP - BOTTOM;
	const slot = n > 0 ? plotW / n : 0;
	const bw = Math.min(30, Math.max(2, slot * (n > 26 ? 0.72 : 0.66)));
	const x = (i: number) => LEFT + slot * i + (slot - bw) / 2;
	const y = (v: number) => TOP + plotH - (v / max) * plotH;
	const floor = TOP + plotH;
	const cur = selected && selected.i < elapsed ? selected.i : null;

	const at = (e: { clientX: number }) => {
		const r = ref.current?.getBoundingClientRect();
		if (!r || slot === 0) return -1;
		const i = Math.floor((e.clientX - r.left - LEFT) / slot);
		return i >= 0 && i < elapsed ? i : -1;
	};

	const bars = useMemo(
		() =>
			values.slice(0, elapsed).map((row, i) => {
				const px = (v: number) => (Math.max(v, 0) / max) * plotH;
				let parts = series
					.map((s, k) => ({ key: s.key, color: s.color, h: px(row[k] ?? 0) }))
					.filter((p) => p.h > 0);
				const thin = parts.filter((p) => p.h < THIN);
				const rest = thin.reduce((a, p) => a + p.h, 0);
				const first = parts[0];
				parts = parts.filter((p) => p.h >= THIN);
				if (rest >= 1) parts.push({ key: "", color: "--viz-other", h: rest });
				if (parts.length === 0 && first) parts = [{ ...first, h: THIN }];
				let base = floor;
				const X = LEFT + slot * i + (slot - bw) / 2;
				return parts.map((p, j) => {
					const top = j === parts.length - 1;
					const gap = top || p.h < 3 ? 0 : 1.2;
					const h = Math.max(1, p.h - gap);
					const yy = base - h;
					base -= p.h;
					const r = top ? Math.min(3, bw / 3, h) : 0;
					return {
						key: `${p.key}:${j}`,
						series: p.key,
						color: p.color,
						d: `M${f1(X)} ${f1(yy + h)}V${f1(yy + r)}Q${f1(X)} ${f1(yy)} ${f1(X + r)} ${f1(yy)}H${f1(X + bw - r)}Q${f1(X + bw)} ${f1(yy)} ${f1(X + bw)} ${f1(yy + r)}V${f1(yy + h)}Z`,
					};
				});
			}),
		[values, series, elapsed, max, plotH, slot, bw, floor],
	);

	/** 横轴标签：等距抽稀，最后一个已开始的桶总要标；彼此不碰 */
	const labels = useMemo(() => {
		const widest = Math.max(1, ...buckets.map((b) => textWidth(b.label)));
		const every = Math.max(1, Math.ceil((widest + 18) / Math.max(slot, 1)));
		const last = Math.min(elapsed, n) - 1;
		const out: number[] = [];
		for (let i = last; i >= 0; i -= every) out.push(i);
		for (let i = last + every; i < n; i += every) out.push(i);
		return out;
	}, [buckets, slot, elapsed, n]);

	const anchor = (cx: number, w: number) =>
		Math.min(width - RIGHT - w / 2, Math.max(LEFT + w / 2, cx));
	const reading = cur === null ? "" : (buckets[cur]?.long ?? "");
	const total = cur === null ? 0 : (totals[cur] ?? 0);
	return (
		// biome-ignore lint/a11y/useSemanticElements: 不是 fieldset，是可聚焦的图表控件（方向键选桶）
		<div
			ref={ref}
			role="group"
			aria-label={ariaLabel}
			// biome-ignore lint/a11y/noNoninteractiveTabindex: 图表要能聚焦才能用方向键选桶
			tabIndex={0}
			data-testid="stats-chart"
			style={{ minHeight }}
			className={`relative h-full w-full touch-pan-y select-none rounded-md focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-4 ${onOpen && cur !== null ? "cursor-pointer" : ""}`}
			onPointerDown={(e) => {
				pointer.current = e.pointerType;
			}}
			onPointerMove={(e) => {
				if (e.pointerType === "touch") return;
				const i = at(e);
				if (i !== (selected?.i ?? -1) || selected?.pinned)
					onSelect(i < 0 ? null : { i, pinned: false });
			}}
			onPointerLeave={(e) => {
				if (e.pointerType !== "touch") onSelect(null);
			}}
			onClick={(e) => {
				const i = at(e);
				if (i < 0) return onSelect(null);
				if (pointer.current === "touch" && selected?.i !== i)
					return onSelect({ i, pinned: true });
				onOpen?.(i);
			}}
			onKeyDown={(e) => {
				if (e.key === "Enter" && cur !== null) {
					e.preventDefault();
					onOpen?.(cur);
				} else stepSelection(e, elapsed, selected, onSelect);
			}}
			onBlur={() => selected?.pinned && onSelect(null)}
		>
			<svg
				key={animationKey}
				width={width}
				height={height}
				viewBox={`0 0 ${width} ${height}`}
				className="absolute inset-0 block text-[11px]"
				aria-hidden
			>
				{slot > 0 &&
					buckets.map(
						(b, i) =>
							b.weekend && (
								<rect
									key={b.key}
									x={LEFT + slot * i}
									y={TOP - 4}
									width={slot + 0.3}
									height={plotH + 4}
									fill="var(--stats-weekend)"
								/>
							),
					)}
				{Array.from({ length: Math.round(max / step) + 1 }, (_, g) => {
					const v = g * step;
					return (
						<g key={v}>
							<line
								x1={LEFT}
								x2={width - RIGHT}
								y1={y(v)}
								y2={y(v)}
								stroke={g ? "var(--line)" : "var(--line-strong)"}
								strokeOpacity={g ? 0.7 : 1}
							/>
							<text
								x={LEFT - 8}
								y={y(v) + 3.5}
								textAnchor="end"
								fill="var(--text-faint)"
							>
								{g ? formatAxis(v) : "0"}
							</text>
						</g>
					);
				})}
				{cur !== null && (
					<rect
						x={LEFT + slot * cur}
						y={TOP - 4}
						width={slot}
						height={plotH + 4}
						rx={Math.min(4, slot / 4)}
						fill="var(--hover)"
					/>
				)}
				{bars.map((parts, i) => (
					<g
						key={buckets[i]?.key}
						data-bucket={buckets[i]?.key}
						style={{ "--i": Math.min(i, 40) } as React.CSSProperties}
						className="stats-rise"
					>
						{parts.map((p) => (
							<path
								key={p.key}
								data-series={p.series}
								d={p.d}
								fill={`var(${p.color})`}
								opacity={dim != null && p.series !== dim ? 0.16 : 1}
								className="transition-opacity duration-150"
							/>
						))}
					</g>
				))}
				{marks?.map(
					(v, i) =>
						v !== undefined && (
							<line
								// biome-ignore lint/suspicious/noArrayIndexKey: 按桶的位置对齐
								key={i}
								x1={x(i) - 1}
								x2={x(i) + bw + 1}
								y1={y(v)}
								y2={y(v)}
								stroke="var(--text-muted)"
								strokeWidth={1.5}
								strokeOpacity={0.65}
							/>
						),
				)}
				{average !== undefined && average > 0 && (
					<line
						x1={LEFT}
						x2={width - RIGHT}
						y1={y(average)}
						y2={y(average)}
						stroke="var(--text-muted)"
						strokeOpacity={0.7}
						strokeDasharray="4 3"
					/>
				)}
				{now !== undefined && (
					<>
						<line
							x1={LEFT + slot * now}
							x2={LEFT + slot * now}
							y1={TOP - 8}
							y2={floor}
							stroke="var(--text-faint)"
							strokeDasharray="2 3"
						/>
						<text
							x={LEFT + slot * now + 5}
							y={TOP - 1}
							fill="var(--text-faint)"
						>
							{nowLabel}
						</text>
					</>
				)}
				{cur === null &&
					notes.map(({ i, text }) => {
						const value = format(totals[i] ?? 0);
						const sub = text ? clipText(text, 150) : "";
						const w = Math.max(textWidth(value), textWidth(sub));
						const cx = anchor(x(i) + bw / 2, w);
						const top = y(totals[i] ?? 0);
						return (
							<g
								key={i}
								textAnchor="middle"
								paintOrder="stroke"
								stroke="var(--stats-card)"
								strokeWidth={5}
								strokeLinejoin="round"
							>
								<text
									x={cx}
									y={top - (sub ? 18 : 6)}
									fill="var(--text)"
									fontWeight={600}
								>
									{value}
								</text>
								{sub && (
									<text x={cx} y={top - 6} fill="var(--text-faint)">
										{sub}
									</text>
								)}
							</g>
						);
					})}
				{cur !== null && (
					<text
						x={anchor(x(cur) + bw / 2, textWidth(format(total)))}
						y={y(Math.max(total, marks?.[cur] ?? 0)) - 6}
						textAnchor="middle"
						fill="var(--text)"
						fontWeight={600}
						paintOrder="stroke"
						stroke="var(--stats-card)"
						strokeWidth={5}
						strokeLinejoin="round"
					>
						{format(total)}
					</text>
				)}
				{labels.map((i) => {
					const b = buckets[i];
					if (!b) return null;
					const w = textWidth(b.label);
					const cx = anchor(x(i) + bw / 2, w);
					const hidden =
						cur !== null &&
						Math.abs(cx - anchor(x(cur) + bw / 2, textWidth(reading))) <
							(w + textWidth(reading)) / 2 + 8;
					return hidden ? null : (
						<text
							key={b.key}
							x={cx}
							y={height - 5}
							textAnchor="middle"
							fill={i === elapsed - 1 ? "var(--text)" : "var(--text-faint)"}
						>
							{b.label}
						</text>
					);
				})}
				{cur !== null && (
					<text
						x={anchor(x(cur) + bw / 2, textWidth(reading))}
						y={height - 5}
						textAnchor="middle"
						fill="var(--text)"
						fontWeight={600}
					>
						{reading}
					</text>
				)}
			</svg>
			<span className="sr-only" aria-live="polite">
				{selected?.pinned && cur !== null
					? `${reading} ${format(total)} ${series
							.map((s, k) => [s.label, values[cur]?.[k] ?? 0] as const)
							.filter(([, v]) => v > 0)
							.map(([l, v]) => `${l} ${format(v)}`)
							.join("，")}`
					: ""}
			</span>
		</div>
	);
}
