/**
 * 统计接口（M10）：`stats/*` 与 `orbs/{id}/timeline` 的查询封装。窗口与筛选都进 `queryKey`；页面打开期间每 60 秒轮询一次。
 * 这些接口同时声明了 `text/csv`（`format=csv`），openapi-fetch 给出的 data 是「JSON 或 string」：不传 format 时总是 JSON，
 * 拿到 string 视为协议错误。
 */
import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { mergePatch, type Patch } from "../lib/patch";
import { api, type Schemas, unwrap } from "./client";

const POLL_MS = 60_000;
const STATS_STALE_MS = 30_000;

export type UsageStats = Schemas["UsageStats"];
export type UsageStat = Schemas["UsageStat"];
export type ToolStats = Schemas["ToolStats"];
export type OrbStats = Schemas["OrbStats"];
export type OrbStat = Schemas["OrbStat"];
export type OutputStats = Schemas["OutputStats"];
export type OutputStat = Schemas["OutputStat"];
export type BudgetStatus = Schemas["BudgetStatus"];
export type Budget = Schemas["Budget"];

/** 公共窗口与筛选（未设的筛选省略）。 */
export interface StatsScope {
	from: number;
	to: number;
	tz: string;
	project?: string;
	space?: string;
	thread?: string;
	model?: string;
	provider?: string;
}

export const statsKeys = {
	all: ["stats"] as const,
	meta: ["stats", "meta"] as const,
	usage: (q: object) => ["stats", "usage", q] as const,
	changes: (q: object) => ["stats", "changes", q] as const,
	tools: (q: object) => ["stats", "tools", q] as const,
	orbs: (q: object) => ["stats", "orbs", q] as const,
	output: (q: object) => ["stats", "output", q] as const,
	timeline: (id: string, from: number, to: number) =>
		["orbs", id, "timeline", from, to] as const,
	orbMetrics: (id: string, from: number, to: number) =>
		["orbs", id, "metrics", from, to] as const,
	setupRuns: (id: string) => ["orbs", id, "setup-runs"] as const,
	budget: ["stats", "budget"] as const,
};

function json<T>(data: T | string): T {
	if (typeof data === "string") throw new Error("unexpected text/csv response");
	return data;
}

export function useStatsMeta(enabled = true) {
	return useQuery({
		queryKey: statsKeys.meta,
		enabled,
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: () => unwrap(api.GET("/api/v1/stats/meta")),
	});
}

export type UsageQuery = StatsScope & {
	groupBy: Schemas["UsageGroupBy"];
	series?: Schemas["StatsGrain"];
	limit?: number;
	/** 同时取这一段里相同分组的用量（`previous`） */
	compareFrom?: number;
	compareTo?: number;
	/** 按线程分组时带上各自花费最多的模型 */
	models?: boolean;
	/** false：不统计工具与回合，查得更快 */
	tools?: boolean;
};

/**
 * 比较段的终点随时钟走（今天只比到同一时刻），不进查询键：否则每分钟都是一份新查询。到点重取时用当时的终点。
 */
function withoutCutoff<T extends { compareTo?: number }>(q: T) {
	const { compareTo: _to, ...key } = q;
	return key;
}

export interface UsageOptions {
	/** 换范围、换筛选时先留着上一次的结果（`isPlaceholderData`），不闪成占位 */
	keep?: boolean;
	/** 隔多久再取；缺省一分钟。整年的图没必要每分钟重算 */
	pollMs?: number;
}

export function useUsageStats(
	q: UsageQuery,
	enabled = true,
	{ keep, pollMs = POLL_MS }: UsageOptions = {},
) {
	return useQuery({
		queryKey: statsKeys.usage(withoutCutoff(q)),
		enabled,
		staleTime: Math.max(STATS_STALE_MS, pollMs / 2),
		refetchInterval: pollMs,
		placeholderData: keep ? keepPreviousData : undefined,
		queryFn: async () =>
			json(
				await unwrap(api.GET("/api/v1/stats/usage", { params: { query: q } })),
			),
	});
}

export type ChangesQuery = Omit<StatsScope, "tz"> & {
	by: Schemas["UsageChanges"]["by"];
	metric: Schemas["UsageChanges"]["metric"];
	compareFrom: number;
	compareTo: number;
};

/** 两段时间之间变化最大的分组。 */
export function useUsageChanges(
	q: ChangesQuery,
	enabled = true,
	pollMs = POLL_MS,
) {
	return useQuery({
		enabled,
		queryKey: statsKeys.changes(withoutCutoff(q)),
		staleTime: Math.max(STATS_STALE_MS, pollMs / 2),
		refetchInterval: pollMs,
		placeholderData: keepPreviousData,
		queryFn: () =>
			unwrap(api.GET("/api/v1/stats/usage/changes", { params: { query: q } })),
	});
}

export type ToolQuery = Omit<StatsScope, "model" | "provider"> & {
	series?: Schemas["StatsGrain"];
	limit?: number;
};

export function useToolStats(q: ToolQuery, enabled = true) {
	return useQuery({
		queryKey: statsKeys.tools(q),
		enabled,
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: async () =>
			json(
				await unwrap(api.GET("/api/v1/stats/tools", { params: { query: q } })),
			),
	});
}

export type OrbQuery = Pick<StatsScope, "from" | "to" | "tz" | "project"> & {
	groupBy: Schemas["OrbGroupBy"];
	orb?: string;
};

export function useOrbStats(q: OrbQuery, enabled = true) {
	return useQuery({
		queryKey: statsKeys.orbs(q),
		enabled,
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: async () =>
			json(
				await unwrap(api.GET("/api/v1/stats/orbs", { params: { query: q } })),
			),
	});
}

/**
 * orb 抽屉的查询窗口：键里是所选窗口 `[from, to)`（稳定，不随渲染变化）；实际请求的终点在每次取数（含每 60 秒的
 * 轮询）时才算成 `min(to, 现在)`。今天 / 近 N 天的 `to` 是本地次日零点，轮询因此逐轮推进；历史窗口的终点不越过 `to`。
 */
export function useOrbTimeline(orbId: string, from: number, to: number) {
	return useQuery({
		queryKey: statsKeys.timeline(orbId, from, to),
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/orbs/{id}/timeline", {
					params: {
						path: { id: orbId },
						query: { from, to: Math.min(to, Date.now()) },
					},
				}),
			),
	});
}

/** 抽屉里的 CPU / 内存曲线步长：`max(15, 15 × ceil(窗口秒数 / 600 / 15))`，约 600 个点。 */
export function metricsStep(from: number, to: number): number {
	return Math.max(15, 15 * Math.ceil((to - from) / 1000 / 600 / 15));
}

export function useOrbMetricsRange(orbId: string, from: number, to: number) {
	return useQuery({
		queryKey: statsKeys.orbMetrics(orbId, from, to),
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: () => {
			const end = Math.min(to, Date.now());
			return unwrap(
				api.GET("/api/v1/orbs/{id}/metrics", {
					params: {
						path: { id: orbId },
						query: { from, to: end, step: metricsStep(from, end) },
					},
				}),
			);
		},
	});
}

export function useOrbSetupRuns(orbId: string) {
	return useQuery({
		queryKey: statsKeys.setupRuns(orbId),
		staleTime: STATS_STALE_MS,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/orbs/{id}/setup-runs", {
					params: { path: { id: orbId } },
				}),
			),
	});
}

export type OutputQuery = Pick<
	StatsScope,
	"from" | "to" | "tz" | "project" | "space"
> & {
	groupBy: Schemas["OutputGroupBy"];
};

export function useOutputStats(
	q: OutputQuery,
	{
		enabled = true,
		keep,
		sliding,
	}: {
		enabled?: boolean;
		/** 换范围、换筛选时先留着上一次的结果 */
		keep?: boolean;
		/** 终点随时钟走（今天只比到昨天同一时刻）时给出它所属的范围：键里用它代替终点，到点重取时用当时的终点 */
		sliding?: string;
	} = {},
) {
	return useQuery({
		queryKey: statsKeys.output(sliding ? { ...q, to: sliding } : q),
		enabled,
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		placeholderData: keep ? keepPreviousData : undefined,
		queryFn: async () =>
			json(
				await unwrap(api.GET("/api/v1/stats/output", { params: { query: q } })),
			),
	});
}

export function useBudget(enabled = true) {
	return useQuery({
		queryKey: statsKeys.budget,
		enabled,
		staleTime: STATS_STALE_MS,
		refetchInterval: POLL_MS,
		queryFn: () => unwrap(api.GET("/api/v1/stats/budget")),
	});
}

/** 改其中几项（null = 不设上限）：接口整体替换，提交前先取最新值合并。 */
export function useSetBudget() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (patch: Patch<Budget>) => {
			const { budget } = await unwrap(api.GET("/api/v1/stats/budget"));
			return unwrap(
				api.PUT("/api/v1/stats/budget", { body: mergePatch(budget, patch) }),
			);
		},
		onSuccess: (status) => qc.setQueryData(statsKeys.budget, status),
	});
}

export type ExportKind = "usage" | "tools" | "orbs" | "output" | "records";

/**
 * 导出链接（同源、相对路径，给 `<a download>` 用）：`records` = 用量明细 CSV（`stats/usage/records`）；
 * 其余是对应接口带 `format=csv`，或 JSON 带 `download=true`（服务端加附件头）。未设的参数省略。
 */
export function statsExportUrl(
	kind: ExportKind,
	params: Record<string, string | number | undefined>,
	format: "csv" | "json",
): string {
	const sp = new URLSearchParams();
	for (const [k, v] of Object.entries(params))
		if (v !== undefined && v !== "") sp.set(k, String(v));
	if (kind !== "records") {
		if (format === "csv") sp.set("format", "csv");
		else sp.set("download", "true");
	}
	const path = kind === "records" ? "usage/records" : kind;
	return `/api/v1/stats/${path}?${sp.toString()}`;
}
