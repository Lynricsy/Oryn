/**
 * 全局助手的对话列表（M9.6）：助手页与「助手」分区侧栏共用。主线对话（M19）不在列表里，单独取。
 * 多 Bot（M44）：列表与主线都按 Bot 取（`threadBotId`，没有 `botId` 的旧助手对话归主 Bot）。
 */

import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { api, type Schemas, type Thread, unwrap } from "../api/client";
import { patchThread } from "../state/actions";
import { archivedToast } from "../state/archive";
import { indexStore, useIndex } from "../state/stores";
import { botPath, threadBotId } from "./bots";
import { activityOf } from "./inbox";

/** 「已归档」折叠组的查询键：`GET threads?archived=true&kind=assistant`（各 Bot 共用，客户端按 Bot 过滤）。 */
export const archivedAssistantKey = [
	"threads",
	{ archived: true, kind: "assistant" },
] as const;

/** 已归档的助手对话：`GET threads` 缺省只列工作线程，这里显式带 `kind=assistant`。`enabled` 为 false 时只读缓存。 */
export function useArchivedConversations(enabled: boolean) {
	return useQuery({
		queryKey: archivedAssistantKey,
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads", {
					params: { query: { archived: true, kind: "assistant" } },
				}),
			),
	});
}

/** 从同一份侧栏快照取主线、各 Bot 的主线未读点与当前 Bot 的普通对话。 */
export function selectAssistantConversations(
	threads: Readonly<Record<string, Thread>>,
	botId: string,
) {
	const conversations: Thread[] = [];
	const unread = new Set<string>();
	let main: Thread | undefined;
	for (const thread of Object.values(threads)) {
		if (thread.main) {
			const owner = threadBotId(thread);
			if (thread.unread) unread.add(owner);
			if (owner === botId) main ??= thread;
		} else if (
			thread.kind === "assistant" &&
			!thread.archivedAt &&
			threadBotId(thread) === botId
		) {
			conversations.push(thread);
		}
	}
	conversations.sort((a, b) => activityOf(b) - activityOf(a));
	return { main, conversations, unread };
}

/** 线程索引里某个 Bot 的主线（每个 Bot 至多一条）；还没有时为 undefined，由 `ensureBotMain` 创建。 */
export function useAssistantMain(botId: string): Thread | undefined {
	const select = useMemo(() => {
		let previous: Record<string, Thread> | undefined;
		let main: Thread | undefined;
		return (threads: Record<string, Thread>) => {
			if (threads === previous) return main;
			previous = threads;
			// 主线一旦找到，后面的流式补丁按 id 直取；删除或换 Bot 时重新找。
			const known = main && threads[main.id];
			if (known?.main && threadBotId(known) === botId) {
				main = known;
			} else {
				main = Object.values(threads).find(
					(t) => t.main && threadBotId(t) === botId,
				);
			}
			return main;
		};
	}, [botId]);
	return useIndex((s) => select(s.threads));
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
	const here = useRef({ pathname, navigate });
	useLayoutEffect(() => {
		here.current = { pathname, navigate };
	}, [pathname, navigate]);
	const { t } = useTranslation();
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
			archivedToast(t, [thread], false, () =>
				qc.invalidateQueries({ queryKey: archivedAssistantKey }),
			);
			if (alive.current && here.current.pathname === `/assistant/${threadId}`) {
				const known = indexStore.getState().threads[threadId] ?? thread;
				here.current.navigate(botPath(threadBotId(known)), { replace: true });
			}
		},
		[qc, t],
	);
}
