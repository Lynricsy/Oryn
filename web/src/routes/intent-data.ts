/** 只在身份已确认的应用壳里运行。目标数据和页面分块并行，不等页面挂载才开始重连、取快照。 */
import type { QueryClient } from "@tanstack/react-query";
import { automationKeys } from "../api/automation-queries";
import { githubKeys } from "../api/github-queries";
import { researchKeys } from "../api/research-queries";
import { warmRoom } from "../api/room-queries";
import { scheduleKeys } from "../api/schedule-queries";
import { type Space, spaceKeys } from "../api/space-queries";
import { statsKeys } from "../api/stats-queries";
import { PRIMARY_BOT_ID, threadBotId } from "../lib/bots";
import { realtime } from "../realtime/socket";
import { indexStore, TAIL_ENTRIES } from "../state/stores";

/** 索引尚未到达时不能猜助手对话是不是主线；主线必须带 tail，普通助手和 Space 不能截断。 */
function conversation(qc: QueryClient, path: string) {
	const { threads } = indexStore.getState();
	const thread = /^\/(t|assistant)\/([\w-]+)$/.exec(path);
	if (thread?.[2]) {
		const id = thread[2];
		const t = threads[id];
		if (
			thread[1] === "assistant" &&
			(!t || id === "computer" || id === "rooms")
		)
			return;
		const tail = t?.kind === "assistant" ? t.main : t?.kind !== "space";
		return { id, tail: tail ? TAIL_ENTRIES : undefined };
	}
	const bot =
		path === "/assistant"
			? PRIMARY_BOT_ID
			: /^\/assistant\/b\/([^/]+)$/.exec(path)?.[1];
	if (bot) {
		for (const id in threads) {
			const t = threads[id];
			if (t?.main && threadBotId(t) === bot) return { id, tail: TAIL_ENTRIES };
		}
	}
	const space = /^\/space\/([^/]+)$/.exec(path)?.[1];
	if (space) {
		const id = qc.getQueryData<Space>(spaceKeys.one(space))?.threadId;
		if (id) return { id };
	}
}

export function prepareDestination(
	qc: QueryClient,
	pathname: string,
	explicit: boolean,
): () => void {
	const path = pathname.replace(/\/$/, "");
	const room = /^\/assistant\/rooms\/([\w-]+)$/.exec(path)?.[1];
	if (room) void warmRoom(qc, room);
	if (explicit) {
		const refresh = (queryKey: readonly string[]) =>
			void qc.invalidateQueries({ queryKey });
		if (path === "/settings/git" || path === "/settings/github")
			refresh(githubKeys.all);
		else if (path === "/settings/assistant") refresh(researchKeys.all);
		else if (path === "/settings/automations") {
			refresh(scheduleKeys.all);
			refresh(automationKeys.all);
		} else if (path === "/stats" || path.startsWith("/stats/"))
			refresh(statsKeys.all);
		else if (path.startsWith("/space/")) refresh(spaceKeys.one(path.slice(7)));
	}
	const target = conversation(qc, path);
	if (explicit || target)
		realtime.prepareIntent(target?.id, { tail: target?.tail });
	if (
		!target &&
		!room &&
		path.startsWith("/assistant") &&
		!indexStore.getState().loaded
	) {
		const off = indexStore.subscribe((s) => {
			if (!s.loaded) return;
			off();
			const resolved = conversation(qc, path);
			if (resolved)
				realtime.prefetchThread(resolved.id, { tail: resolved.tail });
		});
		return off;
	}
	return () => {};
}
