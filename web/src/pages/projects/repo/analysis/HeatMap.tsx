/** 格子图：每行一块代码，每列一天（半年时一周），颜色深浅是改动多少。点一格看那几次合入，点名字进到里面一层。 */
import {
	type KeyboardEvent,
	type ReactNode,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../../../../components/ui/icons";
import { formatCount } from "../../../../lib/format";
import { Delta } from "../CommitStat";
import { useAnalysis } from "./context";
import { useFileDetail } from "./file-detail";
import { useColumnNames } from "./labels";
import {
	type Cell,
	cellSize,
	type Heat,
	LOOSE,
	levelOf,
	type Range,
} from "./model";
import { MergeLine, MORE } from "./parts";
import { Tip, tipProps } from "./tip";

const OPACITY = [0, 0.26, 0.48, 0.74, 1];
const GAP: Record<Range, string> = {
	w3: "gap-1",
	w6: "gap-[3px]",
	h1: "gap-1",
};

export interface Picked {
	/** 哪一块；空 = 那一列的全部 */
	row: string | null;
	/** 哪一列 */
	day: string | null;
}

export function HeatMap({
	heat,
	range,
	few,
	picked,
	onPick,
}: {
	heat: Heat;
	range: Range;
	/** 只有几天的小仓库：格子不拉宽，不写合计 */
	few: boolean;
	picked: Picked;
	onPick: (p: Picked) => void;
}): ReactNode {
	const { t } = useTranslation();
	const { cols, at, go, open, phone, colorOf } = useAnalysis();
	const detail = useFileDetail();
	const names = useColumnNames(range);
	const [all, setAll] = useState(false);
	const [focus, setFocus] = useState<[number, number]>([0, cols.length - 1]);
	const box = useRef<HTMLDivElement>(null);
	// 放不下时先看最近的
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了时间范围时重新滚到最右
	useLayoutEffect(() => {
		if (box.current) box.current.scrollLeft = box.current.scrollWidth;
	}, [cols]);

	const limit = phone ? 7 : 9;
	const rows =
		all || heat.rows.length <= limit + 1
			? heat.rows
			: heat.rows.slice(0, limit);
	const totals = !phone && !few;
	const full = cols.map(names.full);
	// 换了时间范围或目录后，原来的格子可能已经不在
	const at0 = Math.max(0, Math.min(focus[0], rows.length - 1));
	const at1 = Math.max(0, Math.min(focus[1], cols.length - 1));
	const label = (name: string) =>
		name === LOOSE ? t("projectRepo.analysis.loose") : name;

	const move = (e: KeyboardEvent) => {
		const step = {
			ArrowLeft: [0, -1],
			ArrowRight: [0, 1],
			ArrowUp: [-1, 0],
			ArrowDown: [1, 0],
		}[e.key];
		if (!step || !(e.target as HTMLElement).dataset.cell) return;
		e.preventDefault();
		const clamp = (v: number, max: number) => Math.max(0, Math.min(max, v));
		const next: [number, number] = [
			clamp(at0 + (step[0] ?? 0), rows.length - 1),
			clamp(at1 + (step[1] ?? 0), cols.length - 1),
		];
		setFocus(next);
		box.current
			?.querySelector<HTMLElement>(`[data-cell="${next[0]}-${next[1]}"]`)
			?.focus();
	};
	const tip = (name: string, col: string, cell?: Cell) => () => (
		<Tip title={name || t("projectRepo.analysis.everything")} note={col}>
			{cell ? (
				<>
					<p className="flex items-center gap-2">
						{t("projectRepo.analysis.times", {
							count: cell.merges.length,
							n: formatCount(cell.merges.length),
						})}
						<Delta additions={cell.add} deletions={cell.del} />
					</p>
					{cell.merges.slice(0, 3).map((m) => (
						<MergeLine key={m.commit.sha} merge={m} />
					))}
				</>
			) : (
				<p>{t("projectRepo.analysis.noChange")}</p>
			)}
		</Tip>
	);

	if (!rows.length)
		return (
			<section className="flex-1 rounded-lg border border-border bg-panel px-4 py-8 text-center text-faint text-sm">
				{t("projectRepo.analysis.noneInRange")}
			</section>
		);
	const min =
		range === "w6" ? (phone ? 20 : 9) : phone ? 28 : range === "h1" ? 24 : 16;
	return (
		<section
			data-testid="analysis-heat"
			aria-label={t("projectRepo.analysis.heat")}
			className="flex min-w-0 flex-1 flex-col rounded-lg border border-border bg-panel px-3 pt-2.5 pb-2.5 sm:px-4 sm:pt-3"
		>
			<div ref={box} className="overflow-x-auto pb-1 sm:-mx-1 sm:px-1">
				{/* biome-ignore lint/a11y/noStaticElementInteractions: 方向键在格子之间移动，焦点在里面的按钮上 */}
				<div
					className={`grid items-stretch ${GAP[range]} ${phone ? "w-max min-w-full" : ""}`}
					style={{
						gridTemplateColumns: `${phone ? 82 : few ? 108 : 124}px repeat(${cols.length}, minmax(${min}px, ${few ? 56 : "1fr"}${few ? "px" : ""}))${totals ? " auto" : ""}`,
					}}
					onKeyDown={move}
				>
					<span className="sticky left-0 z-10 bg-panel shadow-[0_0_0_4px_var(--panel)]" />
					{cols.map((c, i) => {
						const head = names.head(c, cols.length - 1 - i);
						return (
							<button
								key={c.key}
								type="button"
								aria-label={full[i]}
								aria-pressed={picked.row === null && picked.day === c.key}
								onClick={() => onPick({ row: null, day: c.key })}
								className="flex h-9 min-w-0 flex-col items-center justify-end gap-px rounded-md pb-1 text-muted hover:bg-hover aria-pressed:bg-active aria-pressed:text-fg"
								{...tipProps(tip("", full[i] ?? "", heat.all.get(c.key)))}
							>
								{head && (
									<>
										<b className="flex w-0 justify-center whitespace-nowrap font-mono font-semibold text-xs leading-tight">
											{head.day}
										</b>
										{head.week && (
											<small className="text-2xs text-faint leading-tight">
												{head.week}
											</small>
										)}
									</>
								)}
							</button>
						);
					})}
					{totals && (
						<span
							className="flex items-center justify-end gap-0.5 pl-2.5"
							title={t("projectRepo.analysis.scale")}
						>
							{OPACITY.slice(1).map((o) => (
								<span
									key={o}
									className="size-3 rounded-[3px] bg-muted"
									style={{ opacity: o }}
								/>
							))}
						</span>
					)}
					{rows.map((r, ri) => {
						const color = colorOf(
							at ? at : r.name === LOOSE || !r.dir ? "" : r.name,
						);
						return (
							<div key={r.name} className="contents">
								<button
									type="button"
									data-area={r.name}
									title={label(r.name)}
									onClick={() => {
										if (r.name === LOOSE) onPick({ row: LOOSE, day: null });
										else if (r.dir) go(at ? `${at}/${r.name}` : r.name);
										else
											open(
												detail(at ? `${at}/${r.name}` : r.name, r.total.merges),
											);
									}}
									aria-pressed={
										r.name === LOOSE
											? picked.row === LOOSE && picked.day === null
											: undefined
									}
									className="group sticky left-0 z-10 flex min-w-0 items-center gap-1.5 bg-panel pr-1 pl-1 text-left text-sm shadow-[0_0_0_4px_var(--panel)] sm:rounded-md sm:shadow-none hover:bg-hover aria-pressed:bg-active max-sm:text-xs"
								>
									<span
										aria-hidden
										className="size-2 shrink-0 rounded-[2.5px]"
										style={{ background: color }}
									/>
									<span className="truncate">{label(r.name)}</span>
									{r.dir && !phone && (
										<Icon
											name="chevronRight"
											size={11}
											aria-hidden
											className="shrink-0 text-ghost opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100"
										/>
									)}
								</button>
								{cols.map((c, ci) => {
									const cell = r.at.get(c.key);
									const level = levelOf(cell ? cellSize(cell) : 0, heat.cuts);
									const on = picked.row === r.name && picked.day === c.key;
									const where = `${label(r.name)}，${full[ci]}`;
									return (
										<button
											key={c.key}
											type="button"
											data-cell={`${ri}-${ci}`}
											data-level={level}
											tabIndex={at0 === ri && at1 === ci ? 0 : -1}
											aria-pressed={on}
											aria-label={
												cell
													? t("projectRepo.analysis.cell", {
															where,
															n: cell.merges.length,
															add: formatCount(cell.add),
															del: formatCount(cell.del),
														})
													: t("projectRepo.analysis.cellNone", { where })
											}
											onClick={() => {
												setFocus([ri, ci]);
												onPick(
													cell
														? { row: r.name, day: c.key }
														: { row: null, day: null },
												);
											}}
											className="relative h-7 min-w-0 rounded-[5px] bg-[color-mix(in_oklab,var(--inset)_80%,var(--panel))] hover:shadow-[0_0_0_1.5px_var(--text-faint)] aria-pressed:shadow-[0_0_0_2px_var(--panel),0_0_0_4px_var(--text)] max-sm:h-8"
											{...tipProps(tip(label(r.name), full[ci] ?? "", cell))}
										>
											{level > 0 && (
												<span
													aria-hidden
													className="absolute inset-0 rounded-[inherit]"
													style={{ background: color, opacity: OPACITY[level] }}
												/>
											)}
										</button>
									);
								})}
								{totals && (
									<span className="flex items-center justify-end pl-2.5">
										<Delta additions={r.total.add} deletions={r.total.del} />
									</span>
								)}
							</div>
						);
					})}
				</div>
			</div>
			{heat.rows.length > rows.length && (
				<button type="button" className={MORE} onClick={() => setAll(true)}>
					{t("projectRepo.analysis.moreAreas", {
						count: heat.rows.length - rows.length,
					})}
				</button>
			)}
		</section>
	);
}
