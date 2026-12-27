/** 占比明细：圆环加表格。先列前几项，其余并成「其他」，可以展开；点一行由调用方决定去哪。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Donut } from "../charts/Donut";
import { formatShare, OTHER_KEY } from "./format";
import { MoreButton, ROW, StatsCard, Swatch } from "./StatsCard";

const GRID = "grid grid-cols-[minmax(0,1fr)_60px_48px_36px] items-center gap-2";

const HAS = "font-medium text-fg";
const NONE = "text-muted";

export interface ShareItem {
	key: string;
	name?: string;
	/** 悬停提示里的全名 */
	title?: string;
	/** 名字下面的小字 */
	extra?: string;
	logo?: ReactNode;
	value: number;
	/** 中间两列：这一项的数、旁边那个参考数 */
	cells: [string, string];
	/** 算不出这一项的数：字写淡一些，占比写「–」 */
	none?: boolean;
}

export function ShareCard({
	testId,
	action,
	columns,
	items,
	top,
	rest,
	restNone,
	big,
	colorOf,
	hot,
	onHot,
	onOpen,
	dimmed,
}: {
	testId: string;
	action: ReactNode;
	columns: [string, string, string];
	/** 从大到小；服务端折叠的「其他」在最后 */
	items: ShareItem[];
	/** 前几项单独列 */
	top: number;
	/** 其余各项合起来的两列 */
	rest: [string, string];
	/** 其余各项都算不出 */
	restNone?: boolean;
	/** 圆环旁的合计 */
	big: string;
	colorOf: (key: string) => string;
	hot: string | null;
	onHot: (key: string | null) => void;
	onOpen?: (key: string) => void;
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const total = items.reduce((a, x) => a + x.value, 0);
	const head = items.slice(0, top);
	const tail = items.slice(top);
	const tailValue = tail.reduce((a, x) => a + x.value, 0);
	const folded = tail.some((x) => x.key === OTHER_KEY);
	const parts = [
		...head.map((x) => ({
			key: x.key,
			value: x.value,
			color: colorOf(x.key),
		})),
		...(tail.length > 0
			? [{ key: OTHER_KEY, value: tailValue, color: "--viz-other" }]
			: []),
	];
	const open = (key: string) =>
		onOpen && key !== OTHER_KEY ? () => onOpen(key) : undefined;
	const hotValue = parts.find((p) => p.key === hot)?.value;
	const hotNone =
		head.find((x) => x.key === hot)?.none ?? (hot === OTHER_KEY && restNone);
	return (
		<StatsCard
			testId={testId}
			title={t("stats.detail.title")}
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""}`}
			action={action}
		>
			<div className="flex items-center gap-4 py-1.5">
				<Donut
					parts={parts}
					active={parts.some((p) => p.key === hot) ? hot : null}
					center={
						hotNone
							? "–"
							: hotValue === undefined
								? ""
								: formatShare(hotValue, total)
					}
					onActive={onHot}
					onOpen={(k) => open(k)?.()}
				/>
				<div className="min-w-0">
					<p className="font-semibold text-xl tracking-tight">{big}</p>
					<p className="text-muted text-xs">
						{t("stats.detail.count", {
							n: folded ? `${items.length - 1}+` : items.length,
						})}
					</p>
				</div>
			</div>
			<div className="flex flex-col text-xs">
				<div className={`${GRID} h-7 text-faint`}>
					<span>{columns[0]}</span>
					<span className="text-right">{columns[1]}</span>
					<span className="text-right">{columns[2]}</span>
					<span className="text-right">{t("stats.detail.share")}</span>
				</div>
				{(all ? items : head).map((x) => {
					const onClick = open(x.key);
					const Row = onClick ? "button" : "div";
					return (
						<Row
							key={x.key}
							{...(onClick ? { type: "button" as const, onClick } : {})}
							data-group={x.key}
							title={x.title}
							onPointerEnter={() => onHot(x.key)}
							onPointerLeave={() => onHot(null)}
							data-on={hot === x.key}
							className={`${ROW} ${GRID} min-h-8 border-border border-t text-left`}
						>
							<span className="flex min-w-0 items-center gap-1.5">
								<Swatch color={colorOf(x.key)} />
								{x.logo}
								<span className="min-w-0 py-1">
									<span className="block truncate text-fg text-sm">
										{x.name}
									</span>
									{x.extra && (
										<span className="-mt-0.5 block truncate text-[11px] text-faint">
											{x.extra}
										</span>
									)}
								</span>
							</span>
							<span className={`text-right ${x.none ? NONE : HAS}`}>
								{x.cells[0]}
							</span>
							<span className="text-right text-muted">{x.cells[1]}</span>
							<span className="text-right text-muted">
								{x.none ? "–" : formatShare(x.value, total)}
							</span>
						</Row>
					);
				})}
				{!all && tail.length > 0 && (
					<div className={`${GRID} min-h-8 border-border border-t`}>
						<span className="flex items-center gap-1.5 text-muted text-sm">
							<Swatch color="--viz-other" />
							{t("stats.detail.rest", {
								n: folded ? `${tail.length - 1}+` : tail.length,
							})}
						</span>
						<span className={`text-right ${restNone ? NONE : HAS}`}>
							{rest[0]}
						</span>
						<span className="text-right text-muted">{rest[1]}</span>
						<span className="text-right text-muted">
							{restNone ? "–" : formatShare(tailValue, total)}
						</span>
					</div>
				)}
			</div>
			{tail.length > 1 && (
				<MoreButton
					open={all}
					label={
						all
							? t("stats.detail.less")
							: t("stats.detail.all", { n: items.length })
					}
					onClick={() => setAll((v) => !v)}
				/>
			)}
		</StatsCard>
	);
}
