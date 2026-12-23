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

/** 目标页的对话线程。`/assistant/` 下还有别的页面，索引里有的才是对话。 */
function conversation(qc: QueryClient, path: string): string | undefined {
	const { threads } = indexStore.getState();
	const thread = /^\/(t|assistant)\/([\w-]+)$/.exec(path);
	if (thread?.[2]) {
		const id = thread[2];
		if (
			thread[1] === "assistant" &&
			(!threads[id] || id === "computer" || id === "rooms")
		)
			return;
		return id;
	}
	const bot =
		path === "/assistant"
			? PRIMARY_BOT_ID
			: /^\/assistant\/b\/([^/]+)$/.exec(path)?.[1];
	if (bot) {
		for (const id in threads) {
			const t = threads[id];
			if (t?.main && threadBotId(t) === bot) return id;
		}
	}
	const space = /^\/space\/([^/]+)$/.exec(path)?.[1];
	if (space) return qc.getQueryData<Space>(spaceKeys.one(space))?.threadId;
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
		realtime.prepareIntent(target, { tail: TAIL_ENTRIES });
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
			if (resolved) realtime.prefetchThread(resolved, { tail: TAIL_ENTRIES });
		});
		return off;
	}
	return () => {};
}
