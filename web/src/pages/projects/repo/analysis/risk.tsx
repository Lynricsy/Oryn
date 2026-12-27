/** 「容易出问题」这一组：又大又常改、反复修、总是一起改、很久没人动。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { FileTypeIcon } from "../../../../components/ui/FileTypeIcon";
import { Segmented } from "../../../../components/ui/Segmented";
import {
	formatCount,
	formatDateTime,
	formatShort,
} from "../../../../lib/format";
import { useAnalysis } from "./context";
import { useFileDetail } from "./file-detail";
import { type Churn, dirChurn, type Pair, type Quiet } from "./model";
import { Block, baseName, dirName, MergeLine, MORE, useWidth } from "./parts";
import { Tip, tipProps } from "./tip";

const ROW =
	"-mx-2 grid min-h-10 w-[calc(100%+1rem)] items-center gap-3 rounded-md px-2 text-left hover:bg-hover pointer-coarse:min-h-11 max-sm:gap-2";

export function HotFiles({ files }: { files: Churn[] }): ReactNode {
	const { t } = useTranslation();
	const { model, phone, span, colorOf, open } = useAnalysis();
	const detail = useFileDetail();
	const [ref, width] = useWidth<HTMLDivElement>();
	const height = phone ? 260 : 330;
	const dots = files.map((f) => ({
		f,
		lines: Math.max(10, model.files[f.file]?.lines ?? 0),
		n: f.merges.length,
		r: 4 + Math.sqrt(f.fixes) * 2,
	}));
	const lo = Math.log10(Math.min(...dots.map((d) => d.lines)));
	const hi = Math.log10(Math.max(...dots.map((d) => d.lines)));
	const most = Math.max(...dots.map((d) => d.n));
	const x = (lines: number) =>
		34 + ((Math.log10(lines) - lo) / Math.max(0.2, hi - lo)) * (width - 60);
	const y = (n: number) =>
		height -
		26 -
		((Math.sqrt(n) - 1.4) / Math.max(0.3, Math.sqrt(most) - 1.4)) *
			(height - 46);

	// 只给又大又常改的写名字，挤在一起的跳过
	const named: {
		d: (typeof dots)[number];
		left: number;
		w: number;
		y: number;
		flip: boolean;
	}[] = [];
	const weight = (d: (typeof dots)[number]) => Math.log(d.lines) * d.n;
	for (const d of [...dots]
		.sort((a, b) => weight(b) - weight(a))
		.slice(0, phone ? 5 : 11)) {
		const w = baseName(d.f.path).length * 6.4;
		const at = x(d.lines);
		const flip = at + w + 14 > width;
		const left = flip ? at - w - 12 : at + 10;
		if (left < 34) continue;
		const top = y(d.n);
		if (
			named.some(
				(q) =>
					Math.abs(q.y - top) < 15 && left < q.left + q.w && q.left < left + w,
			)
		)
			continue;
		named.push({ d, left, w, y: top, flip });
	}
	const facts = (f: Churn) =>
		t("projectRepo.analysis.hot.facts", {
			lines: formatCount(model.files[f.file]?.lines ?? 0),
			n: formatCount(f.merges.length),
			fixes: formatCount(f.fixes),
		});
	return (
		<Block
			testId="analysis-hot"
			title={t("projectRepo.analysis.hot.title")}
			how={t("projectRepo.analysis.hot.how", { span })}
		>
			<div ref={ref} className="relative" style={{ height }}>
				{width > 0 && (
					<>
						<svg width={width} height={height} aria-hidden className="block">
							{[5, 10, 20, 40, 80, 160]
								.filter((v) => v < most)
								.map((v) => (
									<g key={v}>
										<path
											d={`M34 ${y(v)}H${width}`}
											className="fill-none stroke-[color-mix(in_oklab,var(--text)_14%,transparent)] [stroke-dasharray:2_4]"
										/>
										<text x={0} y={y(v) + 4} className="fill-faint text-2xs">
											{t("projectRepo.analysis.times", { count: v, n: v })}
										</text>
									</g>
								))}
							{[30, 100, 300, 1000, 3000, 10_000]
								.filter((v) => Math.log10(v) >= lo && Math.log10(v) <= hi)
								.map((v) => (
									<text
										key={v}
										x={x(v)}
										y={height - 4}
										textAnchor="middle"
										className="fill-faint text-2xs"
									>
										{t("projectRepo.analysis.lines", {
											count: v,
											n: formatShort(v),
										})}
									</text>
								))}
						</svg>
						{dots.map((d) => (
							<button
								key={d.f.path}
								type="button"
								tabIndex={named.some((q) => q.d === d) ? 0 : -1}
								aria-label={`${d.f.path}，${facts(d.f)}`}
								onClick={() => open(detail(d.f.path, d.f.merges))}
								className="absolute rounded-full [corner-shape:round] bg-[color-mix(in_oklab,var(--dot)_26%,transparent)] shadow-[inset_0_0_0_1px_var(--dot)] hover:z-10 hover:bg-[var(--dot)] focus-visible:z-10"
								style={{
									left: x(d.lines) - d.r,
									top: y(d.n) - d.r,
									width: d.r * 2,
									height: d.r * 2,
									["--dot" as string]: colorOf(d.f.path),
								}}
								{...tipProps(() => (
									<Tip title={baseName(d.f.path)}>
										<p className="font-mono text-2xs text-faint [overflow-wrap:anywhere]">
											{dirName(d.f.path)}
										</p>
										<p>{facts(d.f)}</p>
									</Tip>
								))}
							/>
						))}
						{named.map(({ d, y: top, flip }) => (
							<span
								key={d.f.path}
								aria-hidden
								className="pointer-events-none absolute whitespace-nowrap text-2xs leading-4 [text-shadow:0_0_3px_var(--panel),0_0_3px_var(--panel),0_0_3px_var(--panel)]"
								style={{
									top: top - 8,
									...(flip
										? { right: width - x(d.lines) + d.r + 4 }
										: { left: x(d.lines) + d.r + 4 }),
								}}
							>
								{baseName(d.f.path)}
							</span>
						))}
					</>
				)}
			</div>
		</Block>
	);
}

/** 每列一根：往上是修复（深色是刚加完功能又修的），往下是新功能。 */
function Beat({ item, most }: { item: Churn; most: number }): ReactNode {
	const { cols } = useAnalysis();
	const tall = (n: number, room: number) =>
		n ? Math.max(1.5, Math.sqrt(n / most) * room) : 0;
	return (
		<svg
			viewBox={`0 0 ${cols.length * 4} 30`}
			preserveAspectRatio="none"
			aria-hidden
			className="block h-[30px] w-full"
		>
			<path
				d={`M0 20H${cols.length * 4}`}
				className="fill-none stroke-border-strong [vector-effect:non-scaling-stroke]"
			/>
			{cols.map((c, i) => {
				const own = item.merges.filter((m) => m.ts >= c.start && m.ts < c.end);
				const fixes = own.filter((m) => m.fix);
				const quick = fixes.filter((m) => item.quick.has(m)).length;
				const up = tall(fixes.length, 19);
				const dark = fixes.length ? (up * quick) / fixes.length : 0;
				const down = tall(own.filter((m) => m.feat).length, 9);
				const bar = { x: i * 4 + 0.5, width: 3 };
				return (
					<g key={c.key}>
						<rect
							{...bar}
							y={19.5 - up}
							height={up}
							className="fill-[color-mix(in_oklab,var(--bad)_42%,var(--panel))]"
						/>
						<rect {...bar} y={19.5 - dark} height={dark} className="fill-err" />
						<rect
							{...bar}
							y={20.5}
							height={down}
							className="fill-[color-mix(in_oklab,var(--brand)_62%,var(--panel))]"
						/>
					</g>
				);
			})}
		</svg>
	);
}

/** 修复少于这么多次的不列：说明不了什么 */
export const FIX_MIN = 3;
const FIX_ROWS = 7;

export function RepeatFixes({ files }: { files: Churn[] }): ReactNode {
	const { t } = useTranslation();
	const { model, at, cols, span, open } = useAnalysis();
	const detail = useFileDetail();
	const [by, setBy] = useState<"dir" | "file">("dir");
	const [shown, setShown] = useState(FIX_ROWS);
	const items = useMemo(
		() =>
			(by === "dir" ? dirChurn(files, at) : files)
				.filter((c) => c.fixes >= FIX_MIN)
				.sort((a, b) => b.fixes - a.fixes || b.quick.size - a.quick.size),
		[by, files, at],
	);
	const rows = items.slice(0, shown);
	const most = Math.max(
		1,
		...rows.flatMap((c) =>
			cols.flatMap((col) => {
				const own = c.merges.filter((m) => m.ts >= col.start && m.ts < col.end);
				return [
					own.filter((m) => m.fix).length,
					own.filter((m) => m.feat).length,
				];
			}),
		),
	);
	const facts = (c: Churn) => [
		t("projectRepo.analysis.changed", {
			count: c.merges.length,
			n: formatCount(c.merges.length),
			span,
		}),
		t("projectRepo.analysis.fixes", { count: c.fixes, n: c.fixes }),
		...(c.quick.size
			? [t("projectRepo.analysis.fix.quick", { count: c.quick.size })]
			: []),
	];
	return (
		<Block
			testId="analysis-fixes"
			title={t("projectRepo.analysis.fix.title")}
			how={`${t(model.typed ? "projectRepo.analysis.fix.typed" : "projectRepo.analysis.fix.untyped")}${t("projectRepo.analysis.fix.how", { min: FIX_MIN })}`}
			actions={
				<Segmented
					label={t("projectRepo.analysis.fix.by")}
					value={by}
					options={["dir", "file"] as const}
					attr="data-by"
					text={(v) => t(`projectRepo.analysis.fix.${v}`)}
					onChange={(v) => {
						setBy(v);
						setShown(FIX_ROWS);
					}}
				/>
			}
		>
			<ul>
				{rows.map((c) => {
					const name =
						by === "file"
							? baseName(c.path)
							: at
								? c.path.slice(at.length + 1)
								: c.path;
					return (
						<li key={c.path}>
							<button
								type="button"
								className={`${ROW} grid-cols-[minmax(0,9.25rem)_minmax(0,1fr)_1.75rem] max-sm:grid-cols-[minmax(0,7.75rem)_minmax(0,1fr)_1.75rem]`}
								onClick={() =>
									open(
										by === "file"
											? detail(c.path, c.merges)
											: {
													title: c.path,
													path: c.path,
													kind: "dir",
													facts: facts(c),
													merges: c.merges.filter((m) => m.fix),
													ask: t("projectRepo.analysis.ask.dir", {
														path: c.path,
														span,
														n: c.merges.length,
														fixes: c.fixes,
														quick: c.quick.size,
													}),
												},
									)
								}
								{...tipProps(() => (
									<Tip title={c.path}>
										{facts(c).map((f) => (
											<p key={f}>{f}</p>
										))}
									</Tip>
								))}
							>
								<span className="flex min-w-0 items-center gap-1.5 text-xs">
									<FileTypeIcon
										name={c.path}
										kind={by === "file" ? "file" : "dir"}
										size={15}
									/>
									<span
										className="truncate text-left"
										dir={by === "dir" ? "rtl" : undefined}
									>
										<bdi>{name}</bdi>
									</span>
								</span>
								<Beat item={c} most={most} />
								<b className="text-right font-semibold text-sm tabular-nums">
									{c.fixes}
								</b>
							</button>
						</li>
					);
				})}
			</ul>
			{items.length > shown && (
				<button
					type="button"
					className={MORE}
					onClick={() => setShown((n) => n + 12)}
				>
					{t("projectRepo.analysis.moreItems", { count: items.length - shown })}
				</button>
			)}
		</Block>
	);
}

function FileName({ path }: { path: string }): ReactNode {
	return (
		<span className="flex min-w-0 items-center gap-1.5 whitespace-nowrap text-xs">
			<FileTypeIcon name={path} kind="file" size={15} />
			<span className="max-w-[80%] shrink-0 truncate font-medium">
				{baseName(path)}
			</span>
			<span className="truncate text-faint">{dirName(path)}</span>
		</span>
	);
}

export function CoChanges({ items }: { items: Pair[] }): ReactNode {
	const { t } = useTranslation();
	const { span, colorOf, open } = useAnalysis();
	const [shown, setShown] = useState(5);
	return (
		<Block
			testId="analysis-pairs"
			title={t("projectRepo.analysis.pairs.title")}
			how={t("projectRepo.analysis.pairs.how", { span })}
		>
			<ul>
				{items.slice(0, shown).map(({ a, b, merges }) => {
					const [less, more] =
						a.merges.length <= b.merges.length ? [a, b] : [b, a];
					const ratio = Math.sqrt(b.merges.length / a.merges.length);
					const ra = 13 / Math.max(1, ratio);
					const rb = ra * ratio;
					// 两个圆重叠得越多，越是一起改
					const share = merges.length / less.merges.length;
					const gap = Math.max(3, (ra + rb) * (1 - share * 0.72));
					return (
						<li key={`${a.path}|${b.path}`}>
							<button
								type="button"
								className={`${ROW} min-h-14 grid-cols-[50px_minmax(0,1fr)_auto]`}
								onClick={() =>
									open({
										title: t("projectRepo.analysis.pairs.both", {
											a: baseName(a.path),
											b: baseName(b.path),
										}),
										facts: [
											t("projectRepo.analysis.pairs.together", {
												count: merges.length,
												span,
											}),
										],
										merges,
										ask: t("projectRepo.analysis.ask.pair", {
											a: a.path,
											b: b.path,
											span,
											n: merges.length,
										}),
									})
								}
								{...tipProps(() => (
									<Tip
										title={baseName(less.path)}
										note={t("projectRepo.analysis.changed", {
											count: less.merges.length,
											n: less.merges.length,
											span: "",
										})}
									>
										<p>
											{t("projectRepo.analysis.pairs.also", {
												count: merges.length,
												file: baseName(more.path),
											})}
										</p>
									</Tip>
								))}
							>
								<svg width="50" height="30" viewBox="0 0 50 30" aria-hidden>
									<circle
										cx={25 - gap / 2}
										cy="15"
										r={ra}
										fillOpacity=".42"
										style={{ fill: colorOf(a.path) }}
									/>
									<circle
										cx={25 + gap / 2}
										cy="15"
										r={rb}
										fillOpacity=".42"
										style={{ fill: colorOf(b.path) }}
									/>
								</svg>
								<span className="flex min-w-0 flex-col gap-1">
									<FileName path={a.path} />
									<FileName path={b.path} />
								</span>
								<b className="text-right font-semibold text-sm tabular-nums">
									{merges.length}
									<small className="font-normal text-faint">
										{" "}
										/ {less.merges.length}
									</small>
								</b>
							</button>
						</li>
					);
				})}
			</ul>
			{items.length > shown && (
				<button
					type="button"
					className={MORE}
					onClick={() => setShown((n) => n + 8)}
				>
					{t("projectRepo.analysis.moreItems", { count: items.length - shown })}
				</button>
			)}
		</Block>
	);
}

export function QuietDirs({ items }: { items: Quiet[] }): ReactNode {
	const { t } = useTranslation();
	const { model, open } = useAnalysis();
	const [shown, setShown] = useState(6);
	const first = model.merges.at(-1)?.ts ?? model.now;
	const whole = Math.max(1, model.now - first);
	return (
		<Block
			testId="analysis-quiet"
			title={t("projectRepo.analysis.quiet.title")}
			how={t("projectRepo.analysis.quiet.how")}
		>
			<ul>
				{items.slice(0, shown).map((q) => {
					const lines = t("projectRepo.analysis.lines", {
						count: q.lines,
						n: formatCount(q.lines),
					});
					const files = t("projectRepo.analysis.files", {
						count: q.files,
						n: formatCount(q.files),
					});
					return (
						<li key={q.path}>
							<button
								type="button"
								className={`${ROW} grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_3rem]`}
								onClick={() =>
									open({
										title: q.path,
										path: q.path,
										kind: "dir",
										facts: [
											lines,
											files,
											t("projectRepo.analysis.quiet.since", { count: q.days }),
										],
										merges: [q.last],
										ask: t("projectRepo.analysis.ask.quiet", {
											path: q.path,
											lines: formatCount(q.lines),
											n: q.days,
										}),
									})
								}
								{...tipProps(() => (
									<Tip title={q.path} note={`${lines}，${files}`}>
										<MergeLine merge={q.last} />
										<p>{formatDateTime(q.last.ts)}</p>
									</Tip>
								))}
							>
								<span className="flex min-w-0 items-center gap-1.5 text-xs">
									<FileTypeIcon name={q.path} kind="dir" size={15} />
									<span className="truncate text-left" dir="rtl">
										<bdi>{q.path}</bdi>
									</span>
									<small className="shrink-0 text-2xs text-faint">
										{formatShort(q.lines)}
									</small>
								</span>
								<span
									aria-hidden
									className="relative h-3.5 before:absolute before:inset-x-0 before:top-1/2 before:h-px before:bg-border"
								>
									<span
										className="absolute top-1/2 right-0 border-ghost border-t-2 border-dashed"
										style={{ left: `${((q.last.ts - first) / whole) * 100}%` }}
									>
										<span className="absolute -top-1.5 -left-1 size-2.5 rounded-full bg-muted [corner-shape:round]" />
									</span>
								</span>
								<b className="whitespace-nowrap text-right font-semibold text-sm tabular-nums">
									{t("projectRepo.analysis.days", { count: q.days })}
								</b>
							</button>
						</li>
					);
				})}
			</ul>
			{items.length > shown && (
				<button
					type="button"
					className={MORE}
					onClick={() => setShown((n) => n + 10)}
				>
					{t("projectRepo.analysis.moreItems", { count: items.length - shown })}
				</button>
			)}
		</Block>
	);
}
