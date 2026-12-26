/** 圆环图：各项占比。指着一段时中间写它的占比。图本身对读屏隐藏，数字在旁边的表里。 */
import type { ReactNode } from "react";

export interface DonutPart {
	key: string;
	value: number;
	/** CSS 变量名 */
	color: string;
}

const SIZE = 96;
const R = 39;
const STROKE = 14;
/** 两段之间的缝（占一圈的比例） */
const GAP = 0.006;

function arc(a: number, b: number): string {
	const p = (t: number) =>
		`${(Math.sin(t * 2 * Math.PI) * R).toFixed(2)} ${(-Math.cos(t * 2 * Math.PI) * R).toFixed(2)}`;
	const end = Math.min(b, a + 0.9999);
	return `M${p(a)}A${R} ${R} 0 ${end - a > 0.5 ? 1 : 0} 1 ${p(end)}`;
}

export function Donut({
	parts,
	active,
	center,
	onActive,
	onOpen,
}: {
	parts: DonutPart[];
	active: string | null;
	/** 指着某一段时中间的字 */
	center: string;
	onActive: (key: string | null) => void;
	onOpen: (key: string) => void;
}): ReactNode {
	const seen = parts.filter((p) => p.value > 0);
	const total = seen.reduce((a, p) => a + p.value, 0);
	const gap = seen.length > 1 ? GAP : 0;
	let at = 0;
	return (
		<div className="relative shrink-0" style={{ width: SIZE, height: SIZE }}>
			<svg
				aria-hidden
				width={SIZE}
				height={SIZE}
				viewBox={`${-SIZE / 2} ${-SIZE / 2} ${SIZE} ${SIZE}`}
			>
				{total === 0 && (
					<circle r={R} fill="none" stroke="var(--line)" strokeWidth={STROKE} />
				)}
				{seen.map((p) => {
					const share = p.value / total;
					const from = at + gap / 2;
					const to = at + Math.max(share - gap / 2, gap / 2 + 0.002);
					at += share;
					return (
						// biome-ignore lint/a11y/noStaticElementInteractions: 同样的操作在旁边的表格行按钮上
						<path
							key={p.key}
							data-part={p.key}
							d={arc(from, to)}
							fill="none"
							stroke={`var(${p.color})`}
							strokeWidth={active === p.key ? STROKE + 3 : STROKE}
							opacity={active !== null && active !== p.key ? 0.3 : 1}
							className="cursor-pointer transition-[opacity,stroke-width] duration-150"
							onPointerEnter={() => onActive(p.key)}
							onPointerLeave={() => onActive(null)}
							onClick={() => onOpen(p.key)}
						/>
					);
				})}
			</svg>
			<span
				aria-hidden
				className="pointer-events-none absolute inset-0 grid place-items-center font-semibold text-sm tabular-nums"
			>
				{center}
			</span>
		</div>
	);
}
