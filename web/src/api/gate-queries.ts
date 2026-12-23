/**
 * 守门人（M42）的 REST：设置（`GET / PUT assistant/gate`，PUT 整体替换，应答带缺省值与守门人模型）、
 * 工具表与判定预览（`assistant/gate/tools`）、近 7 天统计（`assistant/gate/stats`）、审查记录（`assistant/gate/reviews`，
 * 游标分页、可按结果筛选）。全部在 `["assistant", "gate"]` 前缀下：另一端改了设置（WS `assistant.gate.changed`）或 WS
 * 重新连上时整个前缀失效；本端写入成功后直接写回设置缓存，并让工具表重新拉取（预览随覆盖、模式、不信任注解变化）。
 */
import {
	useInfiniteQuery,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { type Edit, resolveEdit } from "../lib/patch";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { ApiError, api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type GateData = Schemas["AssistantGate"];
export type GateSettings = Schemas["AssistantGateSettings"];
export type GateSettingsPatch = Schemas["AssistantGateSettingsPatch"];
export type GateDefaults = Schemas["AssistantGateDefaults"];
export type GateMode = Schemas["AssistantGateMode"];
export type GateDecision = Schemas["AssistantGateToolDecision"];
export type GateToolRule = Schemas["AssistantGateToolRule"];
export type GateAllowInstruction = Schemas["AssistantGateAllowInstruction"];
export type GateServer = Schemas["AssistantGateServer"];
export type GateTool = Schemas["AssistantGateTool"];
export type GatePreview = Schemas["AssistantGatePreview"];
export type GateReview = Schemas["AssistantGateReview"];
export type GateOutcome = Schemas["AssistantGateOutcome"];
export type GateStats = Schemas["AssistantGateStats"];
export type GateStatCounts = Schemas["AssistantGateStatCounts"];

/** 列表类字段（身份、不信任注解、允许 / 禁止说明）的条数与每条字数上限，同服务端。 */
export const GATE_LIST_MAX = 50;
export const GATE_ITEM_MAX = 500;
/** 环境描述的字数上限，同服务端。 */
export const GATE_ENVIRONMENT_MAX = 2000;
/** 限额与批量删除阈值的取值上限（下限都是 1），同服务端；`total*` 是所有 Bot 合计的总上限（M44）。 */
export const GATE_LIMIT_MAX = {
	quotaHourly: 10_000,
	quotaNewRecipientsDaily: 10_000,
	totalQuotaHourly: 10_000,
	totalQuotaNewRecipientsDaily: 10_000,
	quotaPerMessage: 1000,
	bulkDeleteThreshold: 1000,
} as const satisfies Record<keyof GateDefaults, number>;
/** 审查记录每页条数。 */
export const GATE_REVIEWS_PAGE = 20;

/** 过守门人的对外类 oryn 操作（`apipolicy.go` 里 `Review` 为真的 operationId），工具表里可单独设覆盖。 */
export const GATE_ORYN_OPS = [
	"publishArtifact",
	"updateBoxApp",
	"testNotificationChannel",
	"triageGitHubIssue",
	"replayGitHubDelivery",
	"createGitHubTrigger",
	"updateGitHubTrigger",
] as const;

export const GATE_OUTCOMES: readonly GateOutcome[] = [
	"allowed",
	"skipped",
	"blocked",
	"refused",
	"queued",
	"carded",
	"approved",
	"denied",
	"expired",
	"failed",
];

export const gateKeys = {
	all: ["assistant", "gate"] as const,
	settings: ["assistant", "gate", "settings"] as const,
	tools: ["assistant", "gate", "tools"] as const,
	stats: ["assistant", "gate", "stats"] as const,
	reviews: (outcome: GateOutcome | undefined) =>
		["assistant", "gate", "reviews", outcome ?? "all"] as const,
};

/**
 * 守门人与服务端对账：收到 `assistant.gate.changed`、或 WS（重新）连上时让 `["assistant", "gate"]` 前缀失效。
 * 只在守门人设置页里调用：页面没开着时没有要刷新的观察者。未保存的编辑是页内的草稿，重拉不会覆盖它们。
 */
export function useRealtimeGateSync(
	client: Pick<RealtimeClient, "onAssistantGateChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onAssistantGateChanged(() => {
				invalidateRealtime(qc, client, { queryKey: gateKeys.all });
			}),
		[client, qc],
	);
}

const fetchGate = () => unwrap(api.GET("/api/v1/assistant/gate"));

export function useGate() {
	return useQuery({ queryKey: gateKeys.settings, queryFn: fetchGate });
}

/**
 * 只改传入的字段（PATCH，见 `lib/patch.ts`）。改列表时取到的最新值写回缓存：字段错误里的下标指向在它上面改出的列表。
 */
export function usePatchGate() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (edit: Edit<GateSettings, GateSettingsPatch>) =>
			unwrap(
				api.PATCH("/api/v1/assistant/gate", {
					body: await resolveEdit(edit, async () => {
						const latest = await fetchGate();
						qc.setQueryData(gateKeys.settings, latest);
						return latest.settings;
					}),
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(gateKeys.settings, saved);
			void qc.invalidateQueries({ queryKey: gateKeys.tools });
		},
	});
}

export function useGateTools() {
	return useQuery({
		queryKey: gateKeys.tools,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/gate/tools")),
	});
}

export function useGateStats() {
	return useQuery({
		queryKey: gateKeys.stats,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/gate/stats")),
	});
}

/** 审查记录，从新到旧；`outcome` 省略 = 全部结果。 */
export function useGateReviews(outcome: GateOutcome | undefined) {
	return useInfiniteQuery({
		queryKey: gateKeys.reviews(outcome),
		initialPageParam: undefined as string | undefined,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/assistant/gate/reviews", {
					params: {
						query: {
							limit: GATE_REVIEWS_PAGE,
							...(outcome ? { outcome } : {}),
							...(pageParam !== undefined ? { cursor: pageParam } : {}),
						},
					},
				}),
			),
		getNextPageParam: (last) => last.nextCursor,
	});
}

/** PUT 400 的字段错误：服务端的 message 以字段路径开头（如 `toolRules[3].decision: …`）。 */
export interface GateFieldError {
	/** 顶层字段名（`toolRules`、`quotaHourly`…） */
	field: keyof GateSettings;
	/** 列表下标（`toolRules[3]` 的 3）；没有时省略 */
	index?: number;
	/** 下标之后的子字段（`decision`）；没有时省略 */
	sub?: string;
	/** 冒号之后的说明 */
	detail: string;
}

const FIELD_ERROR = /^([A-Za-z]+)(?:\[(\d+)\])?(?:\.([A-Za-z]+))?: (.+)$/s;

/** 把 400 `invalid_request` 拆成字段错误；不是这种错误时返回 null。 */
export function gateFieldError(error: unknown): GateFieldError | null {
	if (!(error instanceof ApiError) || error.status !== 400) return null;
	const m = FIELD_ERROR.exec(error.message);
	if (!m?.[1] || !m[4]) return null;
	return {
		field: m[1] as keyof GateSettings,
		...(m[2] !== undefined ? { index: Number(m[2]) } : {}),
		...(m[3] !== undefined ? { sub: m[3] } : {}),
		detail: m[4],
	};
}
