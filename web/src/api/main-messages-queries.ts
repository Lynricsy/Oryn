/**
 * 主线发给主人的消息（M41，`GET threads/{id}/main-messages`，从新到旧分页）：主线转录据此区分气泡与幕后。
 * 只用到两样：`speechSince`（之前的回合按旧规则显示）与兜底消息的锚点条目 id（`source = fallback` 的
 * `anchorEntryId`：那条 assistant 条目的正文就是发给主人的话）；`tell_owner` 的正文直接取转录里的调用参数。
 *
 * 刷新：主线每次经 `index.patch` 推送（`tell_owner` / 兜底写入时 `MarkSpoke` 都会推一次）就重新拉取；
 * 转录往前翻到比已加载的最早一条还早时再取下一页，让更早的兜底气泡也认得出来。
 */
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef } from "react";
import type { MainlineSpeech } from "../components/transcript/mainline";
import { useIndex } from "../state/stores";
import { api, unwrap } from "./client";

/** 每页条数（服务端上限 500）。 */
export const MAIN_MESSAGES_PAGE = 500;

export const mainMessagesKey = (threadId: string) =>
	["threads", threadId, "main-messages"] as const;

/**
 * 主线的发言口径；`enabled` 为假（不是主线）或首页还没到时为 undefined（调用方按旧规则显示）。
 * `oldestTs` 是转录里已加载的最早一条消息的时间（毫秒），用于决定要不要取更早的一页。
 * `follow`：随主线推送重新拉取、往前翻页（主线转录负责）；右栏的时间线与转录同页挂着，只读同一份缓存，传 false，
 * 免得每次推送重复失效同一个查询。
 */
export function useMainSpeech(
	threadId: string,
	enabled: boolean,
	oldestTs: number | undefined,
	follow = true,
): MainlineSpeech | undefined {
	const qc = useQueryClient();
	const q = useInfiniteQuery({
		queryKey: mainMessagesKey(threadId),
		enabled,
		initialPageParam: undefined as string | undefined,
		queryFn: ({ pageParam }) =>
			unwrap(
				api.GET("/api/v1/threads/{id}/main-messages", {
					params: {
						path: { id: threadId },
						query: {
							limit: MAIN_MESSAGES_PAGE,
							...(pageParam !== undefined ? { cursor: pageParam } : {}),
						},
					},
				}),
			),
		getNextPageParam: (last) => last.nextCursor,
	});

	// 主线的每次 index.patch 都换一个新的线程对象：据此重新拉取（首次挂载由查询自己拉）
	const row = useIndex((s) => (enabled ? s.threads[threadId] : undefined));
	const seen = useRef(row);
	useEffect(() => {
		if (!follow || !enabled || row === seen.current) return;
		seen.current = row;
		void qc.invalidateQueries({ queryKey: mainMessagesKey(threadId) });
	}, [follow, enabled, row, qc, threadId]);

	const pages = q.data?.pages;
	const last = pages?.[pages.length - 1];
	const loadedOldest = last?.items[last.items.length - 1]?.createdAt;
	const { hasNextPage, isFetchingNextPage, fetchNextPage } = q;
	useEffect(() => {
		if (
			follow &&
			hasNextPage &&
			!isFetchingNextPage &&
			oldestTs !== undefined &&
			loadedOldest !== undefined &&
			loadedOldest > oldestTs
		)
			void fetchNextPage();
	}, [
		follow,
		hasNextPage,
		isFetchingNextPage,
		oldestTs,
		loadedOldest,
		fetchNextPage,
	]);

	return useMemo(() => {
		if (!enabled || !pages || pages.length === 0) return undefined;
		const anchors = new Set<string>();
		const recapNotes = new Map<string, string>();
		for (const p of pages)
			for (const m of p.items)
				if (m.source === "fallback" && m.anchorEntryId) {
					if (m.anchorEntryId.startsWith("brr_"))
						recapNotes.set(m.anchorEntryId, m.text);
					else anchors.add(m.anchorEntryId);
				}
		return {
			since: (pages[0] as (typeof pages)[0]).speechSince,
			anchors,
			recapNotes,
		};
	}, [enabled, pages]);
}
