/**
 * 事项（M49 C3，`/api/v1/work-items`）：右栏「事项」、事项对话框、`/items/:n` 路由与活动行的 chip 共用。
 * - 查询键都在 `["workItems"]` 前缀下：列表按 Bot 与状态（`open` / `closed`），单条与事件按 ref（编号或 `wit_` id，统一成字符串）。
 * - 不轮询：`useRealtimeWorkItemsSync`（应用壳里调用一次）在这些时候让查询失效——
 *   WS `work_items.changed{botId}`（只失效该 Bot 的列表与单条，事件全部失效）、WS（重新）连上（全部）、
 *   `attention.changed`（卡片挂出 / 解决会改「在等你」，全部）、`index.patch` 改了被事项链接到的线程的状态、归档、交付、
 *   标题或 PR（只失效链接到这些线程的单条与含它们的列表；链接视图与「在等你」读取时现算）。
 * - 写入后把返回的事项写进单条缓存，再失效列表与事件。冲突（409 `item_changed` / `item_has_open_work`）原样抛出，由对话框处理。
 */
import {
	type QueryClient,
	type QueryKey,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { changedThreadIds, type IndexState, indexStore } from "../state/stores";
import { api, type Schemas, type Thread, unwrap } from "./client";
import { isRealtimeReconciling } from "./realtime-sync";

export type WorkItem = Schemas["WorkItem"];
export type WorkItemStatus = Schemas["WorkItemStatus"];
export type WorkItemLinkView = Schemas["WorkItemLinkView"];
export type WorkItemEvent = Schemas["WorkItemEvent"];
export type WorkItemOpenWork = Schemas["WorkItemOpenWork"];
export type WorkItemCreate = Schemas["WorkItemCreate"];
export type WorkItemPatch = Schemas["WorkItemPatch"];

/** 列表的状态筛选：`open` = planned / working / waiting，`closed` = done / canceled。 */
export type WorkItemListStatus = "open" | "closed";

/** 一次读取的条数：右栏每组先显示 5 条，其余「再显示 N 个」就地展开，不再翻页。 */
export const WORK_ITEMS_LIMIT = 50;

export const workItemKeys = {
	all: ["workItems"] as const,
	lists: ["workItems", "list"] as const,
	list: (botId: string, status: WorkItemListStatus) =>
		["workItems", "list", botId, status] as const,
	item: (ref: string | number) => ["workItems", "item", String(ref)] as const,
	events: (ref: string | number) =>
		["workItems", "events", String(ref)] as const,
};

/** 是否已关闭（done / canceled）。 */
export function isClosedStatus(s: WorkItemStatus): boolean {
	return s === "done" || s === "canceled";
}

/** 某个 Bot 的事项（`open` 或 `closed`）。 */
export function useWorkItems(
	botId: string,
	status: WorkItemListStatus,
	enabled = true,
) {
	return useQuery({
		queryKey: workItemKeys.list(botId, status),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/work-items", {
					params: { query: { botId, status, limit: WORK_ITEMS_LIMIT } },
				}),
			),
		// 新鲜度全靠推送失效
		staleTime: 60_000,
	});
}

/** 一条事项（`ref` 为编号或 `wit_` id）。 */
export function useWorkItem(ref: string | number, enabled = true) {
	return useQuery({
		queryKey: workItemKeys.item(ref),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/work-items/{ref}", {
					params: { path: { ref: String(ref) } },
				}),
			),
		staleTime: 60_000,
	});
}

/** 事项的事件时间线（从旧到新，最多 200 条）。 */
export function useWorkItemEvents(ref: string | number, enabled = true) {
	return useQuery({
		queryKey: workItemKeys.events(ref),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/work-items/{ref}/events", {
					params: { path: { ref: String(ref) }, query: { limit: 200 } },
				}),
			),
		staleTime: 60_000,
	});
}

/** 写入成功：返回的事项写进单条缓存（编号与 id 两个键），该 Bot 的列表与事件失效。 */
function settle(qc: QueryClient, item: WorkItem): void {
	qc.setQueryData(workItemKeys.item(item.number), item);
	qc.setQueryData(workItemKeys.item(item.id), item);
	void qc.invalidateQueries({
		queryKey: [...workItemKeys.lists, item.botId],
	});
	void qc.invalidateQueries({ queryKey: workItemKeys.events(item.number) });
	void qc.invalidateQueries({ queryKey: workItemKeys.events(item.id) });
}

/** 主人新建事项（201 返回新事项）。 */
export function useCreateWorkItem() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: WorkItemCreate) =>
			unwrap(api.POST("/api/v1/work-items", { body })),
		onSuccess: (item) => settle(qc, item),
	});
}

/** 主人改事项（字段、状态、链接；`expectedVersion` 必带）。 */
export function useUpdateWorkItem(ref: string | number) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: WorkItemPatch) =>
			unwrap(
				api.PATCH("/api/v1/work-items/{ref}", {
					params: { path: { ref: String(ref) } },
					body,
				}),
			),
		onSuccess: (item) => settle(qc, item),
	});
}

/** 主人评论事项（201 返回评论后的事项）。 */
export function useCommentWorkItem(ref: string | number) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (text: string) =>
			unwrap(
				api.POST("/api/v1/work-items/{ref}/comments", {
					params: { path: { ref: String(ref) } },
					body: { text },
				}),
			),
		onSuccess: (item) => settle(qc, item),
	});
}

/** 让该 Bot（null = 全部）的事项查询失效：列表与单条按 Bot，事件不带 Bot，全部失效。 */
export function invalidateWorkItems(
	qc: QueryClient,
	botId: string | null,
): void {
	if (botId === null) {
		void qc.invalidateQueries({ queryKey: workItemKeys.all });
		return;
	}
	void qc.invalidateQueries({
		predicate: (q) => {
			const k = q.queryKey;
			if (k[0] !== "workItems") return false;
			if (k[1] === "list") return k[2] === botId;
			if (k[1] === "item") {
				const d = q.state.data as WorkItem | undefined;
				return !d || d.botId === botId;
			}
			return k[1] === "events";
		},
	});
}

/** 线程索引里影响链接视图的字段：状态、归档、交付、标题、PR。 */
function linkSig(t: Thread | undefined): string {
	if (!t) return "";
	const pulls = (t.pulls ?? [])
		.map((p) => `${p.repo}#${p.number}:${p.state}:${p.draft}:${p.checks ?? ""}`)
		.join(",");
	return `${t.state}\u0000${t.archivedAt ?? ""}\u0000${t.shippedAt ?? ""}\u0000${t.title}\u0000${pulls}`;
}

/** 事项链接到的线程（显式链接或派生 PR 的来源）是否命中变更集合。 */
function linkedTo(item: WorkItem, changed: ReadonlySet<string>): boolean {
	return item.links.some(
		(l) =>
			(l.kind === "thread" && changed.has(l.ref)) ||
			(l.viaThreadId && changed.has(l.viaThreadId)),
	);
}

/** 缓存数据（单条或列表）是否链接到其中某个线程。 */
function touches(data: unknown, changed: ReadonlySet<string>): boolean {
	if (!data || typeof data !== "object") return false;
	const items =
		"items" in data && Array.isArray(data.items)
			? (data.items as WorkItem[])
			: "links" in data
				? [data as WorkItem]
				: [];
	return items.some((it) => linkedTo(it, changed));
}

/** 对账用到的 realtime 订阅（测试可换成假的）。 */
export type WorkItemsSyncClient = Pick<
	RealtimeClient,
	"onWorkItemsChanged" | "onAttentionChanged"
>;

/** 事项与服务端对账（见文件头）。在调 `realtime.connect()` 的应用壳里调用一次。 */
export function useRealtimeWorkItemsSync(
	client: WorkItemsSyncClient = realtime,
	index: Pick<typeof indexStore, "subscribe"> = indexStore,
): void {
	const qc = useQueryClient();
	useEffect(() => {
		const offs = [
			client.onWorkItemsChanged((botId) => invalidateWorkItems(qc, botId)),
			client.onAttentionChanged(() => {
				// onopen 同步发出 attention 和 workItems(null)，后者已覆盖全部事项。
				if (!isRealtimeReconciling(client)) invalidateWorkItems(qc, null);
			}),
			index.subscribe((s: IndexState, prev: IndexState) => {
				if (s.threads === prev.threads) return;
				const changed = new Set<string>();
				for (const id of changedThreadIds(s, prev)) {
					const a = s.threads[id];
					const b = prev.threads[id];
					if (a !== b && linkSig(a) !== linkSig(b)) changed.add(id);
				}
				if (changed.size === 0) return;
				void qc.invalidateQueries({
					predicate: (q: { queryKey: QueryKey; state: { data: unknown } }) =>
						q.queryKey[0] === "workItems" &&
						q.queryKey[1] !== "events" &&
						touches(q.state.data, changed),
				});
			}),
		];
		return () => {
			for (const off of offs) off();
		};
	}, [client, index, qc]);
}
