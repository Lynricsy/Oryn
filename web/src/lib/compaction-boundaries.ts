import type { TFunction } from "i18next";
import type { CompactionBoundaries } from "../omp/types";

/** 旧帧没有字段；null 表示 Core 已明确撤掉刻度，不能沿用上一次的值。 */
export function compactionBounds(
	value: unknown,
): CompactionBoundaries | null | undefined {
	if (value === null) return null;
	if (
		typeof value !== "object" ||
		!("thresholdPercent" in value) ||
		!("speculationPercent" in value)
	)
		return undefined;
	const { thresholdPercent: end, speculationPercent: start } = value;
	if (typeof end !== "number" || !(end > 0 && end <= 100)) return undefined;
	if (
		start !== null &&
		!(typeof start === "number" && start >= 0 && start <= end)
	)
		return undefined;
	return value as CompactionBoundaries;
}

export function compactionHint(
	t: TFunction,
	bounds: CompactionBoundaries | null | undefined,
): string {
	if (!bounds) return "";
	const { speculationPercent, thresholdPercent } = bounds;
	const threshold = t("report.ctx.autoCompact", {
		pct: Math.round(thresholdPercent * 10) / 10,
	});
	if (speculationPercent === null) return threshold;
	const prepare = t("report.ctx.prepare", {
		pct: Math.round(speculationPercent * 10) / 10,
	});
	return `${prepare} · ${threshold}`;
}
