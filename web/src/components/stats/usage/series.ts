/** 主图与明细共用的整理：按所选指标排名、取前几名、其余并成「其他」。 */
import type { TFunction } from "i18next";
import type { UsageStat, UsageStats } from "../../../api/stats-queries";
import { providerLabel } from "../../../lib/model-picker";
import { type GroupDim, groupName, metricOf, OTHER_KEY } from "../format";
import type { MetricKey } from "../statsParams";

/** 单独显示的项数，其余并成「其他」 */
export const TOP = 5;

/** 单独列出的几项。只多出一项时也直接列出来，不写成「其他 1 项」。 */
export function headOf(groups: readonly UsageStat[]): UsageStat[] {
	const own = groups.filter((g) => g.key !== OTHER_KEY);
	return own.slice(0, groups.length === TOP + 1 ? TOP + 1 : TOP);
}

export interface Named {
	key: string;
	name: string;
	title: string;
	/** 同名的模型来自两家供应商时，用来区分的供应商名 */
	extra?: string;
}

/** 给一批分组起名：模型同名时带上供应商。 */
export function nameGroups(
	dim: GroupDim,
	groups: readonly { key: string; label?: string }[],
	t: TFunction,
): Map<string, Named> {
	const names = groups.map((g) => ({ key: g.key, ...groupName(dim, g, t) }));
	const count = new Map<string, number>();
	for (const n of names) count.set(n.name, (count.get(n.name) ?? 0) + 1);
	return new Map(
		names.map((n) => [
			n.key,
			dim === "model" && n.key.includes("/") && (count.get(n.name) ?? 0) > 1
				? {
						...n,
						extra: providerLabel(n.key.slice(0, n.key.indexOf("/"))),
					}
				: n,
		]),
	);
}

/** 按指标从大到小（并列按花费）；服务端折叠的「其他」总在最后。 */
export function rankGroups(data: UsageStats, metric: MetricKey): UsageStat[] {
	const own = data.groups
		.filter((g) => g.key !== OTHER_KEY)
		.sort(
			(a, b) =>
				metricOf(metric, b) - metricOf(metric, a) || b.costUsd - a.costUsd,
		);
	return [...own, ...data.groups.filter((g) => g.key === OTHER_KEY)];
}

/** 逐桶取值：`top` 各一列，最后一列是其余之和（没有其余时不加这一列）。 */
export function seriesValues(
	data: UsageStats,
	metric: MetricKey,
	top: readonly string[],
	rest: boolean,
): number[][] {
	const at = new Map(top.map((k, i) => [k, i]));
	return (data.series ?? []).map((p) => {
		const row = new Array<number>(top.length + (rest ? 1 : 0)).fill(0);
		for (const g of p.groups) {
			const i = at.get(g.key) ?? top.length;
			if (i < row.length) row[i] = (row[i] ?? 0) + metricOf(metric, g);
		}
		return row;
	});
}
