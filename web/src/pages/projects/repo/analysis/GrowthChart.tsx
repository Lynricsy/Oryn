/** 代码量随时间的增长，按目录或语言分层；点一层进到那个目录。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Segmented } from "../../../../components/ui/Segmented";
import { dayKey, formatCount, formatShort } from "../../../../lib/format";
import { useDayTitle } from "../day-title";
import { useAnalysis } from "./context";
import { growth, inside, LOOSE, OTHER } from "./model";
import { Block, useWidth } from "./parts";
import { showTip, Tip, TipRow } from "./tip";

const GREY = "oklch(0.66 0.012 230)";
const LANGUAGE_HUES: Readonly<Record<string, number>> = {
	Go: 205,
	TypeScript: 260,
	JavaScript: 85,
	Markdown: 60,
	SQL: 25,
	JSON: 110,
	CSS: 320,
	Kotlin: 290,
	Swift: 40,
	YAML: 150,
	Shell: 100,
	Python: 235,
	Rust: 30,
};
const hash = (s: string) => {
	let n = 7;
	for (const ch of s) n = (n * 31 + (ch.codePointAt(0) ?? 0)) % 360;
	return n;
};

/** 右边的层名两行一组，至少隔这么远 */
const LABEL = 31;

export function GrowthChart(): ReactNode {
	const { t } = useTranslation();
	const day = useDayTitle();
	const { model, at, fold, phone, colorOf, go } = useAnalysis();
	const [by, setBy] = useState<"dir" | "lang">("dir");
	const [ref, width] = useWidth<HTMLDivElement>();
	const [hover, setHover] = useState<number | null>(null);
	const most = at && !phone ? 8 : 5;
	const g = useMemo(
		() => growth(model, at, by, fold, most),
		[model, at, by, fold, most],
	);

	const height = phone ? 200 : 296;
	const side = phone ? 72 : 100;
	const w = Math.max(10, width - side);
	const n = g.times.length;
	const totals = g.times.map((_, i) =>
		g.layers.reduce((s, l) => s + (l.values[i] ?? 0), 0),
	);
	const max = Math.max(1, ...totals) * 1.04;
	const x = (i: number) => (i / Math.max(1, n - 1)) * w;
	const y = (v: number) => height - (v / max) * height;
	const nameOf = (key: string) =>
		key === OTHER
			? t("projectRepo.analysis.other")
			: key === LOOSE
				? t("projectRepo.analysis.loose")
				: key;
	const colorAt = (key: string, i: number) => {
		if (key === OTHER || key === LOOSE) return GREY;
		if (by === "lang")
			return `oklch(0.68 0.115 ${LANGUAGE_HUES[key] ?? hash(key)})`;
		if (!at) return colorOf(key);
		return `color-mix(in oklab, ${colorOf(at)} ${Math.max(28, 100 - i * 10)}%, var(--panel))`;
	};
	const isDir = (key: string) =>
		by === "dir" &&
		key !== OTHER &&
		key !== LOOSE &&
		model.files.some(
			(f) =>
				f.lines >= 0 &&
				f.path !== (at ? `${at}/${key}` : key) &&
				inside(f.path, at ? `${at}/${key}` : key),
		);

	let floor = g.times.map(() => 0);
	const layers = g.layers.map((l, i) => {
		const top = floor.map((b, k) => b + (l.values[k] ?? 0));
		const line = (vs: number[]) =>
			vs.map((v, k) => `${x(k).toFixed(1)} ${y(v).toFixed(1)}`);
		const d = `M${line(top).join("L")}L${line(floor).reverse().join("L")}Z`;
		const mid = y(((top.at(-1) ?? 0) + (floor.at(-1) ?? 0)) / 2);
		floor = top;
		return {
			key: l.key,
			name: nameOf(l.key),
			color: colorAt(l.key, i),
			now: l.values.at(-1) ?? 0,
			values: l.values,
			dir: isDir(l.key),
			d,
			at: mid,
		};
	});
	// 层名从上往下排开，挤出底边的再往上推
	const labels = layers
		.filter((l) => l.now > 0)
		.map((l) => ({ ...l }))
		.sort((a, b) => a.at - b.at);
	labels.forEach((l, i) => {
		const prev = labels[i - 1];
		l.at = Math.max(l.at, prev ? prev.at + LABEL : 14);
	});
	for (let i = labels.length - 1; i >= 0; i--) {
		const l = labels[i];
		const next = labels[i + 1];
		if (l) l.at = Math.min(l.at, next ? next.at - LABEL : height - 12);
	}

	const raw = max / 3.4;
	const mag = 10 ** Math.floor(Math.log10(raw));
	const step = mag * ([1, 2, 5, 10].find((q) => q * mag >= raw) ?? 10);
	const ticks = [1, 2, 3, 4].map((q) => q * step).filter((v) => v < max * 0.97);
	const dates = [
		...new Set([
			0,
			Math.round((n - 1) / 3),
			Math.round(((n - 1) * 2) / 3),
			n - 1,
		]),
	];
	const dateAt = (i: number) => day(dayKey(g.times[i] ?? model.now)).date;
	const lines = (v: number) =>
		t("projectRepo.analysis.lines", { count: v, n: formatCount(v) });

	return (
		<Block
			testId="analysis-growth"
			title={t("projectRepo.analysis.growth.title")}
			how={t("projectRepo.analysis.growth.how")}
			actions={
				<Segmented
					label={t("projectRepo.analysis.growth.by")}
					value={by}
					options={["dir", "lang"] as const}
					attr="data-by"
					text={(v) => t(`projectRepo.analysis.growth.${v}`)}
					onChange={setBy}
				/>
			}
		>
			<div ref={ref} className="relative" style={{ height: height + 22 }}>
				{width > 0 && (
					<>
						<svg
							width={w}
							height={height}
							role="img"
							aria-label={layers
								.map((l) => `${l.name} ${lines(l.now)}`)
								.join("，")}
							className="block"
							onPointerMove={(e) => {
								if (e.pointerType === "touch") return;
								const box = e.currentTarget.getBoundingClientRect();
								const i = Math.max(
									0,
									Math.min(
										n - 1,
										Math.round(((e.clientX - box.left) / w) * (n - 1)),
									),
								);
								setHover(i);
								showTip({
									x: e.clientX,
									y: e.clientY,
									body: (
										<Tip title={lines(totals[i] ?? 0)} note={dateAt(i)}>
											{layers.map((l) => (
												<TipRow
													key={l.key}
													color={l.color}
													label={l.name}
													value={formatCount(l.values[i] ?? 0)}
												/>
											))}
										</Tip>
									),
								});
							}}
							onPointerLeave={() => {
								setHover(null);
								showTip(null);
							}}
						>
							{layers.map((l) => (
								// biome-ignore lint/a11y/noStaticElementInteractions: 键盘从格子图的目录名进去，这里是指针的捷径
								<path
									key={l.key}
									d={l.d}
									fill={l.color}
									className={l.dir ? "cursor-pointer hover:brightness-105" : ""}
									onClick={() => l.dir && go(at ? `${at}/${l.key}` : l.key)}
								/>
							))}
							<g className="pointer-events-none">
								{ticks.map((v) => (
									<g key={v}>
										<path
											d={`M0 ${y(v)}H${w}`}
											className="fill-none stroke-[color-mix(in_oklab,var(--text)_14%,transparent)] [stroke-dasharray:2_4]"
										/>
										<text x={4} y={y(v) - 4} className="fill-faint text-2xs">
											{formatShort(v)}
										</text>
									</g>
								))}
								{hover !== null && (
									<path
										d={`M${x(hover)} 0V${height}`}
										className="stroke-fg [stroke-opacity:.5]"
									/>
								)}
							</g>
						</svg>
						{labels.map((l) => (
							<span
								key={l.key}
								className="absolute flex flex-col text-xs leading-tight"
								style={{ top: l.at - 15, left: w + 8, width: side - 8 }}
							>
								<b
									className="flex min-w-0 items-center gap-1.5 font-medium"
									title={l.name}
								>
									<span
										aria-hidden
										className="size-2 shrink-0 rounded-[2px]"
										style={{ background: l.color }}
									/>
									<span className="truncate">{l.name}</span>
								</b>
								<small className="text-2xs text-faint tabular-nums">
									{formatShort(l.now)}
								</small>
							</span>
						))}
						{dates.map((i) => (
							<time
								key={i}
								className="absolute bottom-0 whitespace-nowrap text-2xs text-faint"
								style={{
									left: x(i),
									transform:
										i === 0
											? undefined
											: `translateX(${i === n - 1 ? -100 : -50}%)`,
								}}
							>
								{dateAt(i)}
							</time>
						))}
					</>
				)}
			</div>
		</Block>
	);
}
