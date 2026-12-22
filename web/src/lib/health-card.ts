/**
 * 健康卡片（M57）的显示层解析：`health_card` 调用的参数（流式中残缺）→ 可以直接画的卡片。纯函数，不做网络请求。
 * 取值与跨字段的约束由控制面校验（`internal/coord/health.go`）；这里只保证形状，缺了必需的部分返回 null。
 */
import type { Schemas } from "../api/client";
import { isRecord, num, str } from "../tool-render/util";

/** 宿主工具名（`internal/transcript` 的 `ToolHealthCard`）。 */
export const HEALTH_CARD_TOOL = "health_card";

export type HealthMetric = Schemas["HealthMetric"];

/** 指标 → 单位文案键与显示的小数位。`total` 为真是当天累计（趋势画成从 0 起的柱），否则是测量值（画成线）。 */
export const HEALTH_METRICS = {
	steps: { unit: "steps", digits: 0, total: true },
	distance: { unit: "km", digits: 1, total: true },
	activeEnergy: { unit: "kcal", digits: 0, total: true },
	exerciseMinutes: { unit: "min", digits: 0, total: true },
	heartRate: { unit: "bpm", digits: 0, total: false },
	restingHeartRate: { unit: "bpm", digits: 0, total: false },
	hrv: { unit: "ms", digits: 0, total: false },
	oxygenSaturation: { unit: "percent", digits: 0, total: false },
	respiratoryRate: { unit: "perMin", digits: 1, total: false },
	weight: { unit: "kg", digits: 1, total: false },
	sleep: { unit: "min", digits: 0, total: true },
	workouts: { unit: "min", digits: 0, total: true },
} as const satisfies Record<
	HealthMetric,
	{ unit: string; digits: number; total: boolean }
>;

export const SLEEP_STAGES = ["deep", "core", "rem", "awake"] as const;
export type SleepStage = (typeof SLEEP_STAGES)[number];

interface Base {
	title: string;
	/** YYYY-MM-DD。 */
	date?: string;
	note?: string;
}

export type HealthCardView = Base &
	(
		| {
				kind: "sleep";
				minutes: number;
				start?: string;
				end?: string;
				goal?: number;
				stages: { stage: SleepStage; minutes: number }[];
		  }
		| {
				kind: "activity";
				items: { metric: HealthMetric; value: number; goal?: number }[];
		  }
		| {
				kind: "trend";
				metric: HealthMetric;
				points: { date: string; value: number }[];
				baseline?: number;
		  }
		| {
				kind: "workout";
				type: string;
				start?: string;
				minutes: number;
				energyKcal?: number;
				distanceKm?: number;
				avgHeartRate?: number;
				maxHeartRate?: number;
		  }
	);

const DAY_RE = /^\d{4}-\d{2}-\d{2}$/;

function isMetric(v: unknown): v is HealthMetric {
	return typeof v === "string" && Object.hasOwn(HEALTH_METRICS, v);
}

/** 非负有限数；其余为 undefined。 */
function amount(v: unknown): number | undefined {
	const n = num(v);
	return n !== null && n >= 0 ? n : undefined;
}

function text(v: unknown): string | undefined {
	return str(v)?.trim() || undefined;
}

/** YYYY-MM-DD → 本地零点的毫秒（只用于显示与排布，不涉及时区换算）。 */
export function dayTime(day: string): number {
	const [y = 0, m = 1, d = 1] = day.split("-").map(Number);
	return new Date(y, m - 1, d).getTime();
}

export function normalizeHealthCard(args: unknown): HealthCardView | null {
	if (!isRecord(args)) return null;
	const title = text(args.title);
	if (!title) return null;
	const date = text(args.date);
	const base: Base = {
		title,
		date: date && DAY_RE.test(date) ? date : undefined,
		note: text(args.note),
	};
	const section = typeof args.kind === "string" ? args[args.kind] : undefined;
	if (!isRecord(section)) return null;
	switch (args.kind) {
		case "sleep": {
			const minutes = amount(section.minutes);
			if (!minutes) return null;
			return {
				...base,
				kind: "sleep",
				minutes,
				start: text(section.start),
				end: text(section.end),
				goal: amount(section.goal) || undefined,
				stages: SLEEP_STAGES.flatMap((stage) => {
					const m = amount(section[stage]);
					return m ? [{ stage, minutes: m }] : [];
				}),
			};
		}
		case "activity": {
			const items = (Array.isArray(section.items) ? section.items : []).flatMap(
				(it) => {
					if (!isRecord(it) || !isMetric(it.metric)) return [];
					const value = amount(it.value);
					return value === undefined
						? []
						: [
								{
									metric: it.metric,
									value,
									goal: amount(it.goal) || undefined,
								},
							];
				},
			);
			return items.length ? { ...base, kind: "activity", items } : null;
		}
		case "trend": {
			if (!isMetric(section.metric)) return null;
			const points = (
				Array.isArray(section.points) ? section.points : []
			).flatMap((p) => {
				if (!isRecord(p)) return [];
				const day = text(p.date);
				const value = amount(p.value);
				return day && DAY_RE.test(day) && value !== undefined
					? [{ date: day, value }]
					: [];
			});
			return points.length > 1
				? {
						...base,
						kind: "trend",
						metric: section.metric,
						points,
						baseline: amount(section.baseline),
					}
				: null;
		}
		case "workout": {
			const type = text(section.type);
			const minutes = amount(section.minutes);
			if (!type || !minutes) return null;
			return {
				...base,
				kind: "workout",
				type,
				minutes,
				start: text(section.start),
				energyKcal: amount(section.energyKcal),
				distanceKm: amount(section.distanceKm),
				avgHeartRate: amount(section.avgHeartRate),
				maxHeartRate: amount(section.maxHeartRate),
			};
		}
		default:
			return null;
	}
}
