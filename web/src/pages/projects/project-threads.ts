/**
 * 项目的线程（M24）：索引里的实时线程并上本项目的归档线程，供线程子页与项目主页的「最近线程」使用；
 * 以及线程子页的状态筛选与搜索。协调对话（Space 聊天、助手对话）不算项目线程。
 * 挂载了本项目仓库的别的项目的线程（M53，跨项目）也算：线程行带「跨项目」徽标。
 */
import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type Thread, unwrap } from "../../api/client";
import { useArchivedThreads } from "../../api/queries";
import type { ReadQuery } from "../../components/ui/QueryState";
import { promptedAt } from "../../lib/inbox";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";

/**
 * 合并索引与归档列表：同一 id 以索引为准（实时），按最后一次提示降序（agent 干活时不换位）。
 * 收本项目的线程与挂载了本项目仓库的线程；`archived` 可以是几份归档列表拼起来的，重复的 id 只留一条。
 */
export function mergeProjectThreads(
	index: Readonly<Record<string, Thread>>,
	archived: readonly Thread[] | undefined,
	projectId: string,
): Thread[] {
	const byId = new Map<string, Thread>();
	for (const t of archived ?? []) byId.set(t.id, t);
	for (const t of Object.values(index)) byId.set(t.id, t);
	return [...byId.values()]
		.filter(
			(t) =>
				(t.projectId === projectId ||
					t.linkedRepos?.some((r) => r.projectId === projectId)) &&
				!isCoordinatorThread(t),
		)
		.sort((a, b) => promptedAt(b) - promptedAt(a));
}

/**
 * 本项目的线程：索引 + 本项目的归档线程（`GET /threads?archived=true&project=<id>`）
 * + 挂载了本项目的归档线程（`GET /threads?archived=true&linkedProject=<id>`）。
 */
export function useProjectThreads(projectId: string): {
	threads: Thread[];
	/** 两份归档列表的查询：任何一份没读到时，`threads` 都不全，不能断定「没有」 */
	archivedQueries: readonly ReadQuery<unknown>[];
} {
	const index = useIndex((s) => s.threads);
	const archived = useArchivedThreads(true, projectId);
	const linked = useQuery({
		queryKey: ["threads", { archived: true, linkedProject: projectId }],
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads", {
					params: { query: { archived: true, linkedProject: projectId } },
				}),
			),
	});
	const own = archived.data?.threads;
	const viaLink = linked.data?.threads;
	const threads = useMemo(
		() =>
			mergeProjectThreads(
				index,
				own && viaLink ? [...own, ...viaLink] : (own ?? viaLink),
				projectId,
			),
		[index, own, viaLink, projectId],
	);
	return {
		threads,
		archivedQueries: [archived, linked],
	};
}

export type ThreadStatusFilter = "all" | "active" | "archived" | "shipped";

/** 各档允许重叠：已交付的线程同时出现在「活跃」或「已归档」里。 */
export const STATUS_FILTERS: Record<
	ThreadStatusFilter,
	(t: Thread) => boolean
> = {
	all: () => true,
	active: (t) => t.archivedAt === undefined,
	archived: (t) => t.archivedAt !== undefined,
	shipped: (t) => t.shippedAt !== undefined,
};

/** 按空白切词，每个词（不分大小写）都要命中标题文字或某个标签。 */
export function matchesQuery(t: Thread, q: string): boolean {
	const words = q.toLowerCase().split(/\s+/).filter(Boolean);
	if (words.length === 0) return true;
	const hay = [
		parseTitleCard(t.title).text.toLowerCase(),
		...t.labels.map((l) => l.toLowerCase()),
	];
	return words.every((w) => hay.some((h) => h.includes(w)));
}
