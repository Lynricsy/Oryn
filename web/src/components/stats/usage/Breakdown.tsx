/** 用量明细：分组与主图同步，颜色一致；点一行就只看这一项。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { UsageStat } from "../../../api/stats-queries";
import { ModelLogo } from "../../ui/ModelLogo";
import { Segmented } from "../../ui/Segmented";
import {
	formatMetric,
	metricOf,
	OTHER_KEY,
	statCost,
	statCount,
	tokensOf,
	unpricedKey,
} from "../format";
import { ShareCard } from "../ShareCard";
import { BYS, type ByKey, type MetricKey } from "../statsParams";
import { headOf, type Named } from "./series";

export function Breakdown({
	by,
	picked,
	metric,
	groups,
	names,
	colorOf,
	hot,
	onHot,
	onBy,
	onOpen,
	dimmed,
}: {
	/** `groups` 的分组 */
	by: ByKey;
	/** 选中的分组；新数据到之前可能和 `by` 不同 */
	picked: ByKey;
	metric: MetricKey;
	/** 已按指标排好，折叠的「其他」在最后 */
	groups: UsageStat[];
	names: Map<string, Named>;
	colorOf: (key: string) => string;
	hot: string | null;
	onHot: (key: string | null) => void;
	onBy: (by: ByKey) => void;
	/** 只看这一项；用途不能筛 */
	onOpen?: (key: string) => void;
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const sum = (list: UsageStat[], of: (g: UsageStat) => number) =>
		list.reduce((a, g) => a + of(g), 0);
	const top = headOf(groups).length;
	const rest = groups.slice(top);
	const main = (list: UsageStat[]) => {
		const none = metric === "cost" && unpricedKey(list);
		return none
			? t(`stats.detail.${none}`)
			: formatMetric(
					metric,
					sum(list, (g) => metricOf(metric, g)),
				);
	};
	const second = (list: UsageStat[]) =>
		metric !== "tokens"
			? statCount(sum(list, tokensOf))
			: unpricedKey(list)
				? "–"
				: statCost(sum(list, (g) => g.costUsd));
	const logo = (key: string) =>
		key === OTHER_KEY ? undefined : by === "model" ? (
			<ModelLogo model={key} size={14} />
		) : by === "provider" ? (
			<ModelLogo provider={key} size={14} />
		) : undefined;
	return (
		<ShareCard
			testId="stats-breakdown"
			action={
				<Segmented<ByKey>
					label={t("stats.by.label")}
					value={picked}
					options={BYS}
					attr="data-by"
					text={(k) => t(`stats.by.${k}`)}
					onChange={onBy}
				/>
			}
			columns={[
				t(`stats.by.${by}`),
				t(`stats.metric.${metric}`),
				t(metric === "tokens" ? "stats.metric.cost" : "stats.metric.tokens"),
			]}
			items={groups.map((g) => {
				const n = names.get(g.key);
				const value = metricOf(metric, g);
				return {
					key: g.key,
					name: n?.name,
					title: n?.title,
					extra: n?.extra,
					logo: logo(g.key),
					value,
					cells: [main([g]), second([g])],
					none: metric === "cost" && unpricedKey([g]) !== undefined,
				};
			})}
			top={top}
			rest={[main(rest), second(rest)]}
			restNone={metric === "cost" && unpricedKey(rest) !== undefined}
			big={formatMetric(
				metric,
				sum(groups, (g) => metricOf(metric, g)),
			)}
			colorOf={colorOf}
			hot={hot}
			onHot={onHot}
			onOpen={onOpen}
			dimmed={dimmed}
		/>
	);
}
