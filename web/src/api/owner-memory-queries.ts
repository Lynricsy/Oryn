/**
 * 全局助手主人记忆的 REST 读写（M17 步骤 5.1）。键都在 `["owner-memory", …]` 下；数据变了（写入、遗忘、失效、批准、
 * 排除）之后整组失效：遗忘与失效会让主题进入「等待刷新」，状态卡的计数也随之变化。时间戳都是 Unix 毫秒。
 */
import {
	type QueryClient,
	useInfiniteQuery,
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type OwnerMemorySettings = Schemas["OwnerMemorySettings"];
export type OwnerMemoryDecideEndpoint = Schemas["OwnerMemoryDecideEndpoint"];
export type OwnerMemoryDecideUpdate = Schemas["OwnerMemoryDecideUpdate"];
export type OwnerMemoryStatus = Schemas["OwnerMemoryStatus"];
export type OwnerMemoryState = OwnerMemoryStatus["state"];
export type OwnerMemoryTopic = Schemas["OwnerMemoryTopic"];
export type OwnerMemoryCuration = Schemas["OwnerMemoryCuration"];
export type OwnerMemoryBrief = Schemas["OwnerMemoryBrief"];
export type OwnerMemoryFact = Schemas["OwnerMemoryFact"];
export type OwnerMemoryProvenance = Schemas["OwnerMemoryProvenance"];
export type OwnerMemorySource = Schemas["OwnerMemorySource"];
export type OwnerMemoryExclusion = Schemas["OwnerMemoryExclusion"];
export type OwnerMemoryExclusionKind = Schemas["OwnerMemoryExclusionKind"];
export type OwnerMemoryExplicit = Schemas["OwnerMemoryExplicit"];
export type OwnerMemoryChange = Schemas["OwnerMemoryChange"];
export type OwnerMemoryTopicVersion = Schemas["OwnerMemoryTopicVersion"];

/** 事实的类型筛选；省略 = 两种都要。 */
export type OwnerMemoryFactType = "world" | "observation";

export const ownerMemoryQk = {
	all: ["owner-memory"] as const,
	settings: ["owner-memory", "settings"] as const,
	status: ["owner-memory", "status"] as const,
	topics: ["owner-memory", "topics"] as const,
	brief: (threadId: string | undefined) =>
		["owner-memory", "brief", threadId ?? ""] as const,
	facts: (
		q: string,
		type: OwnerMemoryFactType | undefined,
		offset: number,
		limit: number,
	) => ["owner-memory", "facts", q, type ?? "", offset, limit] as const,
	factPages: ["owner-memory", "fact-pages"] as const,
	sources: (offset: number, limit: number) =>
		["owner-memory", "sources", offset, limit] as const,
	exclusions: ["owner-memory", "exclusions"] as const,
	explicit: ["owner-memory", "explicit"] as const,
	changes: ["owner-memory", "changes"] as const,
	versions: (topicId: string) => ["owner-memory", "versions", topicId] as const,
};

/** 状态卡要探测 Hindsight，结果 30 秒内视为新鲜；数据变了之后整组失效。 */
const STATUS_STALE_MS = 30_000;

function invalidateOwnerMemory(qc: QueryClient): void {
	void qc.invalidateQueries({ queryKey: ownerMemoryQk.all });
}

// ---------------------------------------------------------------- 设置与判断模型接口

export function useOwnerMemorySettings() {
	return useQuery({
		queryKey: ownerMemoryQk.settings,
		queryFn: () => unwrap(api.GET("/api/v1/owner-memory/settings")),
	});
}

/** 改开关或名字：接口两项一起替换，没改的那项用提交前取到的最新值。 */
export function usePutOwnerMemorySettings() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (
			patch: Partial<Schemas["OwnerMemorySettingsUpdate"]>,
		) => {
			const { enabled, ownerNames } = await unwrap(
				api.GET("/api/v1/owner-memory/settings"),
			);
			return unwrap(
				api.PUT("/api/v1/owner-memory/settings", {
					body: { enabled, ownerNames, ...patch },
				}),
			);
		},
		onSuccess: (data) => {
			qc.setQueryData(ownerMemoryQk.settings, data);
			invalidateOwnerMemory(qc);
		},
	});
}

/** `apiKey` 省略 = 保留原 key，空串 = 清除 key。应答里只有 `hasKey`。 */
export function usePutOwnerMemoryDecideEndpoint() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: OwnerMemoryDecideUpdate) =>
			unwrap(api.PUT("/api/v1/owner-memory/decide-endpoint", { body })),
		onSuccess: (data) => qc.setQueryData(ownerMemoryQk.settings, data),
	});
}

/** 删除判断模型接口：召回改按 RRF 顺序给出并标注未经重排。 */
export function useDeleteOwnerMemoryDecideEndpoint() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(api.DELETE("/api/v1/owner-memory/decide-endpoint")),
		onSuccess: (data) => qc.setQueryData(ownerMemoryQk.settings, data),
	});
}

// ---------------------------------------------------------------- 状态、主题、注入预览

export function useOwnerMemoryStatus() {
	return useQuery({
		queryKey: ownerMemoryQk.status,
		queryFn: () => unwrap(api.GET("/api/v1/owner-memory/status")),
		staleTime: STATUS_STALE_MS,
	});
}

export function useOwnerMemoryTopics() {
	return useQuery({
		queryKey: ownerMemoryQk.topics,
		queryFn: () => unwrap(api.GET("/api/v1/owner-memory/topics")),
	});
}

/** 立即刷新一个主题（202，服务端异步完成；之后重取主题列表）。 */
export function useRefreshOwnerMemoryTopic() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (topicId: string) => {
			await unwrap(
				api.POST("/api/v1/owner-memory/topics/{topicId}/refresh", {
					params: { path: { topicId } },
				}),
			);
		},
		onSuccess: () => {
			void qc.invalidateQueries({ queryKey: ownerMemoryQk.topics });
			void qc.invalidateQueries({ queryKey: ownerMemoryQk.status });
		},
	});
}

export function useCurateOwnerMemoryTopics() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () => unwrap(api.POST("/api/v1/owner-memory/curate")),
		onSuccess: () => {
			void qc.invalidateQueries({ queryKey: ownerMemoryQk.topics });
			void qc.invalidateQueries({ queryKey: ownerMemoryQk.status });
		},
	});
}

/** 注入预览：`threadId` 给出时取该对话的快照（没有或过期时现生成）；`enabled` 为假时不发请求。 */
export function useOwnerMemoryBrief(
	threadId: string | undefined,
	enabled: boolean,
) {
	return useQuery({
		queryKey: ownerMemoryQk.brief(threadId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/owner-memory/brief", {
					params: { query: threadId ? { threadId } : {} },
				}),
			),
	});
}

// ---------------------------------------------------------------- 事实

/**
 * `q` 非空时按召回相关度排序、不分页（`offset` 不生效）。事实读自 bank，助手记忆关闭时服务端拒绝，
 * 所以 `enabled` 为假时不发请求。
 */
export function useOwnerMemoryFacts(
	q: string,
	type: OwnerMemoryFactType | undefined,
	offset: number,
	limit: number,
	enabled: boolean,
) {
	return useQuery({
		queryKey: ownerMemoryQk.facts(q, type, offset, limit),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/owner-memory/facts", {
					params: {
						query: {
							...(q ? { q } : { offset }),
							...(type ? { type } : {}),
							limit,
						},
					},
				}),
			),
	});
}

/** 右侧栏每次往下接的事实条数。 */
const FACT_PAGE = 30;

/** 事实按时间倒序一页页往下接（右侧栏的「记忆」列表）；助手记忆关闭时服务端拒绝，`enabled` 为假时不发请求。 */
export function useOwnerMemoryFactPages(enabled: boolean) {
	return useInfiniteQuery({
		queryKey: ownerMemoryQk.factPages,
		enabled,
		initialPageParam: 0,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/owner-memory/facts", {
					params: { query: { offset: pageParam, limit: FACT_PAGE } },
				}),
			),
		getNextPageParam: (last, pages) =>
			last.hasMore ? pages.length * FACT_PAGE : undefined,
	});
}

/** 让一条 world 事实失效或恢复；失效后全部活跃主题在刷新完成前不进入注入。 */
export function useSetOwnerMemoryFactState() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			factId,
			body,
		}: {
			factId: string;
			body: Schemas["OwnerMemoryFactStateUpdate"];
		}) => {
			await unwrap(
				api.PUT("/api/v1/owner-memory/facts/{factId}/state", {
					params: { path: { factId } },
					body,
				}),
			);
		},
		onSuccess: () => invalidateOwnerMemory(qc),
	});
}

// ---------------------------------------------------------------- 来源与排除

export function useOwnerMemorySources(offset: number, limit: number) {
	return useQuery({
		queryKey: ownerMemoryQk.sources(offset, limit),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/owner-memory/sources", {
					params: { query: { offset, limit } },
				}),
			),
	});
}

/** 按来源遗忘：删除该对话或线程写入的全部 document；应答是删除数与进入重试队列的数。 */
export function useForgetOwnerMemorySource() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (threadId: string) =>
			unwrap(
				api.DELETE("/api/v1/owner-memory/sources/{id}", {
					params: { path: { id: threadId } },
				}),
			),
		onSuccess: () => invalidateOwnerMemory(qc),
	});
}

export function useOwnerMemoryExclusions(enabled = true) {
	return useQuery({
		queryKey: ownerMemoryQk.exclusions,
		enabled,
		queryFn: () => unwrap(api.GET("/api/v1/owner-memory/exclusions")),
	});
}

/** 设为不进助手记忆，已写入的随之遗忘。 */
export function usePutOwnerMemoryExclusion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({
			kind,
			targetId,
		}: {
			kind: OwnerMemoryExclusionKind;
			targetId: string;
		}) =>
			unwrap(
				api.PUT("/api/v1/owner-memory/exclusions/{kind}/{targetId}", {
					params: { path: { kind, targetId } },
				}),
			),
		onSuccess: () => invalidateOwnerMemory(qc),
	});
}

/** 取消排除：之后有新内容时重新写入。`forgotten` 写明取消的是「忘掉」还是「不进助手记忆」，只取消那一种。 */
export function useDeleteOwnerMemoryExclusion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			kind,
			targetId,
			forgotten,
		}: {
			kind: OwnerMemoryExclusionKind;
			targetId: string;
			forgotten: boolean;
		}) => {
			await unwrap(
				api.DELETE("/api/v1/owner-memory/exclusions/{kind}/{targetId}", {
					params: { path: { kind, targetId }, query: { forgotten } },
				}),
			);
		},
		onSuccess: () => invalidateOwnerMemory(qc),
	});
}

// ---------------------------------------------------------------- 明确记忆

export function useOwnerMemoryExplicit() {
	return useQuery({
		queryKey: ownerMemoryQk.explicit,
		queryFn: () => unwrap(api.GET("/api/v1/owner-memory/explicit")),
	});
}

const EXPLICIT_WRITE = "owner-memory-explicit";

type ExplicitAction = "create" | "approve" | "update" | "delete";

/**
 * 某条明确记忆（`null` = 新建）正在提交的操作；没有时为 null。同一条在列表和详情里各有按钮，都看这一份，
 * 一处在等结果时另一处不能再提交。
 */
export function useOwnerMemoryExplicitBusy(
	explicitId: string | null,
): ExplicitAction | null {
	const running = useMutationState({
		filters: { mutationKey: [EXPLICIT_WRITE], status: "pending" },
		select: (m) => {
			const action = m.options.mutationKey?.[1] as ExplicitAction;
			const sent = m.state.variables as string | { explicitId: string };
			return {
				action,
				id:
					action === "create"
						? null
						: typeof sent === "string"
							? sent
							: sent.explicitId,
			};
		},
	});
	return running.find((x) => x.id === explicitId)?.action ?? null;
}

/** 按应答立即更新列表里的那一条（`next` 为 null = 已删除），不等重取：状态变了，能做的操作也跟着变。 */
function applyExplicit(
	qc: QueryClient,
	explicitId: string,
	next: OwnerMemoryExplicit | null,
): void {
	qc.setQueryData<Schemas["OwnerMemoryExplicitList"]>(
		ownerMemoryQk.explicit,
		(old) =>
			old && {
				items: next
					? old.items.map((e) => (e.id === explicitId ? next : e))
					: old.items.filter((e) => e.id !== explicitId),
			},
	);
	invalidateOwnerMemory(qc);
}

/** 新建（直接生效）。 */
export function useCreateOwnerMemoryExplicit() {
	const qc = useQueryClient();
	return useMutation({
		mutationKey: [EXPLICIT_WRITE, "create"],
		mutationFn: (content: string) =>
			unwrap(api.POST("/api/v1/owner-memory/explicit", { body: { content } })),
		onSuccess: () => invalidateOwnerMemory(qc),
	});
}

/** 修改内容；已生效的随之重写 document，待确认的仍待确认。 */
export function useUpdateOwnerMemoryExplicit() {
	const qc = useQueryClient();
	return useMutation({
		mutationKey: [EXPLICIT_WRITE, "update"],
		mutationFn: ({
			explicitId,
			content,
		}: {
			explicitId: string;
			content: string;
		}) =>
			unwrap(
				api.PATCH("/api/v1/owner-memory/explicit/{explicitId}", {
					params: { path: { explicitId } },
					body: { content },
				}),
			),
		onSuccess: (saved, { explicitId }) => applyExplicit(qc, explicitId, saved),
	});
}

/** 删除：已生效的连同 document 一起删除；待确认的即拒绝。 */
export function useDeleteOwnerMemoryExplicit() {
	const qc = useQueryClient();
	return useMutation({
		mutationKey: [EXPLICIT_WRITE, "delete"],
		mutationFn: async (explicitId: string) => {
			await unwrap(
				api.DELETE("/api/v1/owner-memory/explicit/{explicitId}", {
					params: { path: { explicitId } },
				}),
			);
		},
		onSuccess: (_, explicitId) => applyExplicit(qc, explicitId, null),
	});
}

/** 批准待确认的明确记忆；`content` 给出时按改写后的内容批准。 */
export function useApproveOwnerMemoryExplicit() {
	const qc = useQueryClient();
	return useMutation({
		mutationKey: [EXPLICIT_WRITE, "approve"],
		mutationFn: ({
			explicitId,
			content,
		}: {
			explicitId: string;
			content?: string;
		}) =>
			unwrap(
				api.POST("/api/v1/owner-memory/explicit/{explicitId}/approve", {
					params: { path: { explicitId } },
					body: content === undefined ? {} : { content },
				}),
			),
		onSuccess: (saved, { explicitId }) => applyExplicit(qc, explicitId, saved),
	});
}

// ---------------------------------------------------------------- 整理记录与主题版本（M49）

/** 整理记录每页条数。 */
export const CHANGES_PAGE = 30;

/**
 * 改动清单（新的在前），按 `before` 游标往前翻：页面一页页往下接（同一次整理的改动按 `runId` 分组，跨页也接得上）。
 */
export function useOwnerMemoryChanges() {
	return useInfiniteQuery({
		queryKey: ownerMemoryQk.changes,
		initialPageParam: "",
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/owner-memory/changes", {
					params: {
						query: {
							...(pageParam ? { before: pageParam } : {}),
							limit: CHANGES_PAGE,
						},
					},
				}),
			),
		getNextPageParam: (last) =>
			last.hasMore ? last.items[last.items.length - 1]?.id : undefined,
	});
}

/** 撤销一条改动（204）；主题、事实、注入都可能随之变化，整组失效。 */
export function useUndoOwnerMemoryChange() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (changeId: string) => {
			await unwrap(
				api.POST("/api/v1/owner-memory/changes/{changeId}/undo", {
					params: { path: { changeId } },
				}),
			);
		},
		onSettled: () => invalidateOwnerMemory(qc),
	});
}

/** 主题文本的本地版本（新的在前）；`enabled` 为假时不发请求（对话框打开才取）。 */
export function useOwnerMemoryTopicVersions(topicId: string, enabled: boolean) {
	return useQuery({
		queryKey: ownerMemoryQk.versions(topicId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/owner-memory/topics/{topicId}/versions", {
					params: { path: { topicId } },
				}),
			),
	});
}

/** 固定一版用于注入（`versionId` 为 null = 取消固定）；成功或 409（正文已清空）后整组失效。 */
export function usePinOwnerMemoryTopicVersion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async ({
			topicId,
			versionId,
		}: {
			topicId: string;
			versionId: string | null;
		}) => {
			await unwrap(
				api.PUT("/api/v1/owner-memory/topics/{topicId}/pin", {
					params: { path: { topicId } },
					body: { versionId },
				}),
			);
		},
		onSettled: () => invalidateOwnerMemory(qc),
	});
}
