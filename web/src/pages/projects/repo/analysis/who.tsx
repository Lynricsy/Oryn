/** 「谁在做」这一组：每个 role（没有记录时是作者）主要在做哪块，以及一周里什么时候合入。 */
import { Fragment, type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatCount } from "../../../../lib/format";
import { CommitLead } from "../CommitLead";
import { useAnalysis } from "./context";
import { byHour, type Heat, LOOSE, type Merge, type Person } from "./model";
import { Block, MergeLine, MORE, useStops, useWho, useWidth } from "./parts";
import { showTip, Tip, tipProps } from "./tip";

const PEOPLE = 8;

export function PeopleByArea({
	people,
	heat,
}: {
	people: Person[];
	heat: Heat;
}): ReactNode {
	const { t } = useTranslation();
	const { at, phone, span, colorOf, avatar, open } = useAnalysis();
	const who = useWho();
	const areas = heat.rows.slice(0, phone ? 5 : 8);
	const [all, setAll] = useState(false);
	const rows = all ? people : people.slice(0, PEOPLE);
	const most = Math.max(
		1,
		...rows.flatMap((p) => areas.map((a) => p.at.get(a.name)?.length ?? 0)),
	);
	const size = phone ? 30 : 38;
	const label = (name: string) =>
		name === LOOSE ? t("projectRepo.analysis.loose") : name;
	const times = (n: number) =>
		t("projectRepo.analysis.who.merges", { count: n, n: formatCount(n) });
	return (
		<Block
			testId="analysis-people"
			title={t("projectRepo.analysis.who.title")}
			how={t("projectRepo.analysis.who.how", { span })}
		>
			<div
				className="grid items-center"
				style={{
					gridTemplateColumns: `${phone ? 92 : 132}px repeat(${areas.length}, minmax(0, 1fr))`,
				}}
			>
				<span />
				{areas.map((a) => (
					<span
						key={a.name}
						title={label(a.name)}
						className="truncate px-0.5 pb-1 text-center text-2xs text-muted"
					>
						{label(a.name)}
					</span>
				))}
				{rows.map((p) => (
					<Fragment key={p.who}>
						<span className="flex h-11 min-w-0 items-center gap-2 border-border border-t text-xs">
							<Face person={p} size={phone ? 22 : 26} avatar={avatar} />
							<span className="truncate" title={who(p.last)}>
								{who(p.last)}
							</span>
						</span>
						{areas.map((a) => {
							const list = p.at.get(a.name);
							const d = list
								? Math.max(6, Math.sqrt(list.length / most) * size)
								: 0;
							return (
								<span
									key={a.name}
									className="grid h-11 place-items-center border-border border-t"
								>
									{list && (
										<button
											type="button"
											aria-label={`${who(p.last)}，${label(a.name)}，${times(list.length)}`}
											onClick={() =>
												open({
													title: `${who(p.last)} · ${label(a.name)}`,
													facts: [times(list.length)],
													merges: list,
												})
											}
											className="group grid size-10 place-items-center [&>*]:[grid-area:1/1]"
											{...tipProps(() => (
												<Tip title={who(p.last)} note={label(a.name)}>
													<p>{times(list.length)}</p>
													{list.slice(0, 2).map((m) => (
														<MergeLine key={m.commit.sha} merge={m} />
													))}
												</Tip>
											))}
										>
											<span
												className="rounded-full opacity-55 [corner-shape:round] group-hover:opacity-90"
												style={{
													width: d,
													height: d,
													background: colorOf(at ? `${at}/${a.name}` : a.name),
												}}
											/>
											{d > 24 && (
												<small className="font-semibold text-2xs tabular-nums">
													{list.length}
												</small>
											)}
										</button>
									)}
								</span>
							);
						})}
					</Fragment>
				))}
			</div>
			{people.length > rows.length && (
				<button type="button" className={MORE} onClick={() => setAll(true)}>
					{t("projectRepo.analysis.moreItems", {
						count: people.length - rows.length,
					})}
				</button>
			)}
		</Block>
	);
}

/** 只放人的脸，不带提交类型。 */
function Face({
	person,
	size,
	avatar,
}: {
	person: Person;
	size: number;
	avatar: ReturnType<typeof useAnalysis>["avatar"];
}): ReactNode {
	const { subject: _s, title: _t, stat: _st, ...rest } = person.last.commit;
	return (
		<CommitLead
			commit={{ ...rest, subject: "" }}
			size={size}
			authorAvatar={avatar}
		/>
	);
}

const LEFT = 34;
const ROW_H = 38;

export function MergeHours({ merges }: { merges: Merge[] }): ReactNode {
	const { t, i18n } = useTranslation();
	const { open } = useAnalysis();
	const [ref, width] = useWidth<HTMLDivElement>();
	const week = useMemo(() => byHour(merges), [merges]);
	const days = useMemo(() => {
		const f = new Intl.DateTimeFormat(i18n.language, { weekday: "short" });
		// 2024-01-01 是周一
		return Array.from({ length: 7 }, (_, i) =>
			f.format(new Date(2024, 0, 1 + i)),
		);
	}, [i18n.language]);
	const most = Math.max(1, ...week.flat().map((c) => c.length));
	const slots = week.flatMap((row, d) =>
		row.flatMap((list, h) => (list.length ? [{ d, h, list }] : [])),
	);
	const { stop, setStop, onKeyDown } = useStops(slots.length);
	const w = width - LEFT;
	const height = ROW_H * 7 + 48;
	const base = (d: number) => 56 + d * ROW_H;
	const x = (h: number) => LEFT + (h / 24) * w;
	const times = (n: number) =>
		t("projectRepo.analysis.who.merges", { count: n, n: formatCount(n) });
	const slot = (d: number, h: number) =>
		t("projectRepo.analysis.hours.slot", { day: days[d], from: h, to: h + 1 });
	/** 每天一条起伏线：相邻两个钟头各带一点，免得锯齿 */
	const ridge = (row: Merge[][], d: number) => {
		const n = (h: number) => row[(h + 24) % 24]?.length ?? 0;
		const ys = row.map(
			(_, h) =>
				base(d) - ((n(h - 1) + 2 * n(h) + n(h + 1)) / 4 / most) * ROW_H * 1.5,
		);
		let path = `M${LEFT} ${base(d)}L${LEFT} ${ys[0]}`;
		ys.forEach((to, h) => {
			const from = ys[Math.max(0, h - 1)] ?? to;
			const x0 = h ? x(h - 0.5) : LEFT;
			const x1 = x(h + 0.5);
			const mid = (x0 + x1) / 2;
			path += `C${mid} ${from} ${mid} ${to} ${x1} ${to}`;
		});
		return `${path}L${width} ${ys[23]}L${width} ${base(d)}Z`;
	};
	return (
		<Block
			testId="analysis-hours"
			title={t("projectRepo.analysis.hours.title")}
			how={t("projectRepo.analysis.hours.how")}
		>
			<div ref={ref} className="relative" style={{ height }}>
				{width > 0 && (
					<svg
						width={width}
						height={height}
						className="block"
						onKeyDown={onKeyDown}
					>
						<title>{t("projectRepo.analysis.hours.title")}</title>
						{[0, 6, 12, 18].map((h) => (
							<g key={h} aria-hidden>
								<path
									d={`M${x(h)} 8V${height - 20}`}
									className="fill-none stroke-[color-mix(in_oklab,var(--text)_14%,transparent)] [stroke-dasharray:2_4]"
								/>
								<text x={x(h)} y={height - 4} className="fill-faint text-2xs">
									{t("projectRepo.analysis.hours.clock", { h })}
								</text>
							</g>
						))}
						{week.map((row, d) => (
							<g key={days[d]} aria-hidden>
								<path
									d={ridge(row, d)}
									className="fill-[color-mix(in_oklab,var(--brand)_30%,var(--panel))] stroke-accent [fill-opacity:.9] [stroke-width:1.5]"
								/>
								<text x={0} y={base(d) - 2} className="fill-muted text-2xs">
									{days[d]}
								</text>
							</g>
						))}
						{slots.map(({ d, h, list }, i) => {
							const show = () => {
								setStop(i);
								showTip(null);
								open({
									title: slot(d, h),
									facts: [times(list.length)],
									merges: list,
								});
							};
							return (
								// biome-ignore lint/a11y/useSemanticElements: 画在 SVG 里的热区
								<rect
									key={slot(d, h)}
									role="button"
									data-stop={i}
									tabIndex={stop === i ? 0 : -1}
									aria-label={`${slot(d, h)}，${times(list.length)}`}
									x={x(h)}
									y={base(d) - ROW_H}
									width={w / 24}
									height={ROW_H}
									className="cursor-pointer fill-transparent hover:fill-[color-mix(in_oklab,var(--text)_9%,transparent)]"
									onClick={show}
									onKeyDown={(e) => {
										if (e.key !== "Enter" && e.key !== " ") return;
										e.preventDefault();
										show();
									}}
									{...tipProps(() => (
										<Tip title={slot(d, h)}>
											<p>{times(list.length)}</p>
										</Tip>
									))}
								/>
							);
						})}
					</svg>
				)}
			</div>
		</Block>
	);
}
