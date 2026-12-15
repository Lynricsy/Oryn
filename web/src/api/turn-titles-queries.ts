/**
 * 主线回合标题（`GET threads/{id}/turn-titles`）：控制面在每个主线回合结束后用 smol 角色写的标题与一句结果，右栏时间线
 * 优先用它，没有的回合回落到从转录派生的文字（`timeline.ts`）。
 *
 * - 只取首页（最近 `TURN_TITLES_PAGE` 个回合）：时间线只覆盖已加载的转录，更早的回合回落到派生文字。
 * - 打开某个 Bot 的主线（右栏挂上时间线）、时间线上有没标题的已结束回合时，本次会话里对这条主线发一次
 *   `POST …/turn-titles/backfill`（`useTurnTitleBackfill`），服务端在后台为最近没有标题的回合补生成（串行、限速、计入每日上限）。
 * - WS `main.turn_title{threadId, title}` 把那一条就地并进缓存（不重拉）；WS（重新）连上时全部失效。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type MainTurnTitle = Schemas["MainTurnTitle"];
export type MainTurnTitlePage = Schemas["MainTurnTitlePage"];

/** 开启回合的 user 条目 id → 那个回合的标题。 */
export type TurnTitles = ReadonlyMap<string, MainTurnTitle>;

/** 取的回合数（服务端上限 500）。 */
export const TURN_TITLES_PAGE = 500;

export const turnTitlesKey = (threadId: string) =>
	["threads", threadId, "turn-titles"] as const;

/** 本次会话里已经请求过补生成的主线。 */
const backfilled = new Set<string>();

/** 仅测试：清掉「已请求过补生成」的记录。 */
export function resetTurnTitleBackfill(): void {
	backfilled.clear();
}

/** 主线的回合标题；`enabled` 为假（不是主线）或还没取到时为 undefined。 */
export function useMainTurnTitles(
	threadId: string,
	enabled: boolean,
): TurnTitles | undefined {
	const q = useQuery({
		queryKey: turnTitlesKey(threadId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/turn-titles", {
					params: {
						path: { id: threadId },
						query: { limit: TURN_TITLES_PAGE },
					},
				}),
			),
	});
	const items = q.data?.items;
	return useMemo(
		() =>
			items ? new Map(items.map((it) => [it.turnEntryId, it])) : undefined,
		[items],
	);
}

/** `wanted`（时间线上有没标题的已结束回合）为真时，本次会话里为这条主线请求一次补生成；没受理时下次再试。 */
export function useTurnTitleBackfill(threadId: string, wanted: boolean): void {
	useEffect(() => {
		if (!wanted || backfilled.has(threadId)) return;
		backfilled.add(threadId);
		void api
			.POST("/api/v1/threads/{id}/turn-titles/backfill", {
				params: { path: { id: threadId } },
			})
			.then(({ response }) => {
				if (!response.ok) backfilled.delete(threadId);
			})
			.catch(() => backfilled.delete(threadId));
	}, [wanted, threadId]);
}

/** 把一条新标题并进页：同一回合替换，否则按回合时间从新到旧插入。 */
export function mergeTurnTitle(
	page: MainTurnTitlePage,
	title: MainTurnTitle,
): MainTurnTitlePage {
	const rest = page.items.filter((it) => it.turnEntryId !== title.turnEntryId);
	const at = rest.findIndex((it) => it.turnAt < title.turnAt);
	const items =
		at < 0
			? [...rest, title]
			: [...rest.slice(0, at), title, ...rest.slice(at)];
	return { ...page, items };
}

/** 对账用到的 realtime 订阅（测试可换成假的）。 */
export type TurnTitlesSyncClient = Pick<RealtimeClient, "onMainTurnTitle">;

/** 回合标题与服务端对账（见文件头）。在调 `realtime.connect()` 的应用壳里调用一次。 */
export function useRealtimeTurnTitlesSync(
	client: TurnTitlesSyncClient = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onMainTurnTitle((threadId, title) => {
				if (threadId === null || title === null) {
					invalidateRealtime(qc, client, {
						predicate: (q) =>
							q.queryKey[0] === "threads" && q.queryKey[2] === "turn-titles",
					});
					return;
				}
				// 没有缓存（没打开过这条主线）时不建：打开时会整页拉取
				qc.setQueryData<MainTurnTitlePage>(turnTitlesKey(threadId), (page) =>
					page ? mergeTurnTitle(page, title) : page,
				);
			}),
		[client, qc],
	);
}
