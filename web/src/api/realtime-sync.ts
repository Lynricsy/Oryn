/**
 * Realtime WS 建连对账与 TanStack Query 失效的公共协调：
 *
 * - 冷启动首次 `ws.onopen`（`client.isInitialOpen === true`）到达时，页面刚刚发起的首批 HTTP 查询
 *   仍在途或数毫秒前刚新鲜返回；此时跳过对刚新鲜加载（10s 内）或仍在途查询的重复失效，消除冷启动
 *   6–17 次双拉风暴。
 * - 断线重连（`openCount > 1`）、服务端实时推送（`ws.onmessage`）以及单元测试传入的假客户端，
 *   `isInitialOpen` 均为 false，照常全量失效对账。
 */
import type {
	InvalidateQueryFilters,
	QueryClient,
} from "@tanstack/react-query";

/** 冷启动首次 WS 建连时，在此窗口内刚新鲜返回过的查询不再立刻重拉。 */
const INITIAL_OPEN_FRESH_MS = 10_000;

export interface RealtimeSyncHint {
	readonly isInitialOpen?: boolean;
	readonly isReconciling?: boolean;
}

export function isInitialRealtimeOpen(client: unknown): boolean {
	return (
		typeof client === "object" &&
		client !== null &&
		(client as RealtimeSyncHint).isInitialOpen === true
	);
}

export function isRealtimeReconciling(client: unknown): boolean {
	return (
		typeof client === "object" &&
		client !== null &&
		(client as RealtimeSyncHint).isReconciling === true
	);
}

/**
 * 响应 WS 对账回调时让匹配查询失效；若正处于首次冷启动建连且所有匹配查询均在途或刚刚新鲜更新过，
 * 则跳过这次无意义的重复请求。
 */
export function invalidateRealtime(
	qc: QueryClient,
	client: unknown,
	filters: InvalidateQueryFilters,
): void {
	if (!isInitialRealtimeOpen(client)) {
		void qc.invalidateQueries(filters);
		return;
	}
	const now = Date.now();
	const matches = qc.getQueryCache().findAll(filters);
	if (matches.length === 0) return;
	const hasStale = matches.some((q) => {
		const updatedAt = Math.max(q.state.dataUpdatedAt, q.state.errorUpdatedAt);
		return (
			q.state.fetchStatus !== "fetching" &&
			(updatedAt === 0 || now - updatedAt >= INITIAL_OPEN_FRESH_MS)
		);
	});
	if (!hasStale) return;
	const basePredicate = filters.predicate;
	void qc.invalidateQueries({
		...filters,
		predicate: (q) => {
			if (basePredicate && !basePredicate(q)) return false;
			const updatedAt = Math.max(q.state.dataUpdatedAt, q.state.errorUpdatedAt);
			return (
				q.state.fetchStatus !== "fetching" &&
				(updatedAt === 0 || now - updatedAt >= INITIAL_OPEN_FRESH_MS)
			);
		},
	});
}
