/** 提交列表顶上的小柱图：近 30 天每天合入几次，正在看的那天是主题色，点一下跳到那天。左边是那天的次数与增删。 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../api/client";
import { dayKey, formatShort } from "../../../lib/format";
import { useDayTitle } from "./day-title";

type Day = Schemas["ProjectRepoActivityDay"];

const DAYS = 30;

export function CommitDays({
	days,
	at,
	merges,
	analysis,
	onPick,
}: {
	/** 有合入的日子，新到旧 */
	days: readonly Day[];
	/** 正在看的那天；缺省是最近有合入的一天 */
	at?: string;
	/** 有合并提交的仓库说「合入」，否则说「提交」 */
	merges: boolean;
	/** 分析页的地址：点那天的数字过去 */
	analysis: string;
	onPick: (date: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const title = useDayTitle();
	const newest = days[0]?.date;
	const bars = useMemo(() => {
		if (!newest) return [];
		const known = new Map(days.map((d) => [d.date, d]));
		const [y = 0, m = 1, d = 1] = newest.split("-").map(Number);
		return Array.from({ length: DAYS }, (_, i): Day => {
			const date = dayKey(+new Date(y, m - 1, d - (DAYS - 1 - i)));
			return known.get(date) ?? { date, count: 0, additions: 0, deletions: 0 };
		});
	}, [days, newest]);
	if (!newest) return null;
	const cur = days.find((d) => d.date === at) ?? days[0];
	const max = Math.max(...bars.map((d) => d.count));
	const kind = merges ? "merges" : "commits";
	const size = (d: Day) =>
		d.additions === undefined
			? ""
			: `  +${formatShort(d.additions)} −${formatShort(d.deletions ?? 0)}`;
	return (
		<div data-testid="repo-commit-days" className="flex items-end gap-3.5">
			<Link
				to={analysis}
				title={t("projectRepo.nav.analysis")}
				className="-m-1.5 grid min-w-24 shrink-0 grid-cols-[auto_1fr] items-baseline gap-x-1.5 rounded-md p-1.5 hover:bg-hover"
			>
				<b className="font-semibold text-2xl leading-none tracking-tight tabular-nums">
					{cur?.count}
				</b>
				<span className="truncate text-muted text-xs">
					{cur &&
						t(`projectRepo.commits.day.${kind}`, {
							day: title(cur.date).short,
						})}
				</span>
				<span className="col-span-2 mt-1.5 min-h-4 font-mono text-2xs text-faint tabular-nums">
					{cur && size(cur).trim()}
				</span>
			</Link>
			<div className="flex h-11 min-w-0 flex-1 items-end gap-0.5">
				{bars.map((d) => {
					const label = `${title(d.date).date} ${t("projectRepo.commits.times", { count: d.count })}${size(d)}`;
					return (
						<button
							key={d.date}
							type="button"
							disabled={d.count === 0}
							aria-current={d.date === cur?.date || undefined}
							title={label}
							aria-label={label}
							onClick={() => onPick(d.date)}
							className="group flex h-full min-w-0 flex-1 items-end"
						>
							<span
								className={`block w-full rounded-[2.5px] transition-colors duration-150 ${d.date === cur?.date ? "bg-[var(--brand)]" : "bg-[color-mix(in_oklab,var(--text)_20%,var(--panel))] group-enabled:group-hover:bg-[color-mix(in_oklab,var(--brand)_55%,var(--panel))]"}`}
								style={{
									height: d.count
										? `${Math.max(7, (d.count / max) * 100)}%`
										: 2,
								}}
							/>
						</button>
					);
				})}
			</div>
		</div>
	);
}
