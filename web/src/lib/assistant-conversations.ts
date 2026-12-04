/**
 * 全局助手的对话列表（M9.6）：助手页与「助手」分区侧栏共用。主线对话（M19）不在列表里，单独取。
 * 多 Bot（M44）：列表与主线都按 Bot 取（`threadBotId`，没有 `botId` 的旧助手对话归主 Bot）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef } from "react";
import { useLocation, useNavigate } from "react-router";
import type { Schemas, Thread } from "../api/client";
import { patchThread } from "../state/actions";
import { indexStore, useIndex } from "../state/stores";
import { botPath, threadBotId } from "./bots";

/** 「已归档」折叠组的查询键：`GET threads?archived=true&kind=assistant`（各 Bot 共用，客户端按 Bot 过滤）。 */
export const archivedAssistantKey = [
	"threads",
	{ archived: true, kind: "assistant" },
] as const;

/** 某个 Bot 未归档的助手对话（不含主线），最近活动的在前。 */
export function useAssistantConversations(botId: string): Thread[] {
	const threads = useIndex((s) => s.threads);
	return useMemo(
		() =>
			Object.values(threads)
				.filter(
					(t) =>
						t.kind === "assistant" &&
						!t.main &&
						!t.archivedAt &&
						threadBotId(t) === botId,
				)
				.sort(
					(a, b) =>
						(b.lastMessageAt ?? b.updatedAt) - (a.lastMessageAt ?? a.updatedAt),
				),
		[threads, botId],
	);
}

/** 线程索引里某个 Bot 的主线（每个 Bot 至多一条）；还没有时为 undefined，由 `ensureBotMain` 创建。 */
export function useAssistantMain(botId: string): Thread | undefined {
	return useIndex((s) => {
		for (const t of Object.values(s.threads))
			if (t.main && threadBotId(t) === botId) return t;
		return undefined;
	});
}

/**
 * 归档一个助手对话（侧栏行与页头共用这一条路径）：成功后把它合入「已归档」缓存并让该查询失效（展开着的组立即
 * 出现它，随后按服务端重取对账）；完成那一刻若仍停在该对话上（读最新路由，不用点击时的闭包）则回它所属 Bot 的落地页。
 * 调用方组件已卸载（用户已离开该页）时不跳转。失败时 Promise 拒绝，由调用方显示错误。
 */
export function useArchiveAssistantConversation(): (
	threadId: string,
) => Promise<void> {
	const qc = useQueryClient();
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const here = useRef(pathname);
	here.current = pathname;
	const alive = useRef(true);
	useEffect(() => {
		alive.current = true;
		return () => {
			alive.current = false;
		};
	}, []);
	return useCallback(
		async (threadId) => {
			const thread = await patchThread(threadId, { archived: true });
			qc.setQueryData<Schemas["ThreadList"]>(archivedAssistantKey, (old) =>
				old && !old.threads.some((t) => t.id === thread.id)
					? { ...old, threads: [thread, ...old.threads] }
					: old,
			);
			void qc.invalidateQueries({ queryKey: archivedAssistantKey });
			if (alive.current && here.current === `/assistant/${threadId}`) {
				const known = indexStore.getState().threads[threadId] ?? thread;
				navigate(botPath(threadBotId(known)), { replace: true });
			}
		},
		[qc, navigate],
	);
}
