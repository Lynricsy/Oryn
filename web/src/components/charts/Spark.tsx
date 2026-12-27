/** 小图：一排柱子（`SparkBars`）与一条折线（`SparkLine`）。只示意走势，读数由旁边的文字承担，所以对读屏隐藏。 */
import type { ReactNode } from "react";

/** 柱数多于 `max` 时相邻几格相加。 */
export function condense(values: readonly number[], max: number): number[] {
	const k = Math.max(1, Math.ceil(values.length / max));
	if (k === 1) return [...values];
	const out: number[] = [];
	for (let i = 0; i < values.length; i += k)
		out.push(values.slice(i, i + k).reduce((a, b) => a + b, 0));
	return out;
}

export function SparkBars({
	values,
	height,
	strong,
	highlight,
	className = "w-full",
}: {
	values: readonly number[];
	height: number;
	/** 深一档（所在的卡片被选中） */
	strong?: boolean;
	/** 用主题色画的那一根（今天） */
	highlight?: number;
	className?: string;
}): ReactNode {
	const max = Math.max(...values, 0) || 1;
	return (
		<span
			aria-hidden
			className={`flex items-end ${values.length > 40 ? "gap-px" : "gap-[2px]"} ${className}`}
			style={{ height }}
		>
			{values.map((v, i) => (
				<span
					// biome-ignore lint/suspicious/noArrayIndexKey: 按位置对齐的序列
					key={i}
					className="min-w-0 max-w-[14%] flex-1 rounded-t-[2px]"
					style={{
						height: v > 0 ? Math.max(2, (v / max) * height) : 1,
						background:
							v <= 0
								? "var(--line)"
								: i === highlight
									? "var(--brand)"
									: strong
										? "var(--stats-bar-on)"
										: "var(--stats-bar)",
					}}
				/>
			))}
		</span>
	);
}

export function SparkLine({
	values,
	width = 78,
	height = 26,
}: {
	/** null = 这一段没有数据 */
	values: readonly (number | null)[];
	width?: number;
	height?: number;
}): ReactNode {
	const known = values.filter((v) => v !== null);
	if (known.length < 3) return <span aria-hidden style={{ width }} />;
	const lo = Math.min(...known);
	const span = Math.max(...known) - lo || 1;
	const pts = values.flatMap((v, i) =>
		v === null
			? []
			: [
					[
						2 + (i / (values.length - 1)) * (width - 5),
						height - 3 - ((v - lo) / span) * (height - 6),
					] as const,
				],
	);
	const end = pts[pts.length - 1];
	return (
		<svg
			aria-hidden
			width={width}
			height={height}
			viewBox={`0 0 ${width} ${height}`}
			className="block shrink-0"
		>
			<polyline
				points={pts.map((p) => p.map((c) => c.toFixed(1)).join()).join(" ")}
				fill="none"
				stroke="var(--stats-bar-on)"
				strokeWidth={1.5}
				strokeLinejoin="round"
				strokeLinecap="round"
			/>
			{end && <circle cx={end[0]} cy={end[1]} r={2.2} fill="var(--brand)" />}
		</svg>
	);
}
