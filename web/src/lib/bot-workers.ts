/**
 * 「它派出的」（M48 S4）：某个 Bot 派出的工作线程（`originBotId`），给助手分区侧栏的 worker 分组用。
 * 选择与排序是纯函数：活的（等待输入 > 出错 > 工作中 > 准备中，同状态按最后一次收到提示，不随 agent 干活换位）在前，
 * 其余按最近活动；默认显示全部活的 + 最多 `WORKER_REST_SHOWN` 条其余。
 * 另有一个「展开并滚入视野」的入口 `revealBotWorkers(botId)`（右栏「N 个在跑」调用）：侧栏不在屏上时打开它，
 * 再发一个请求，由助手分区侧栏切到该 Bot、展开分组并把它滚进侧栏的可视区。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { Thread, ThreadState } from "../api/client";
import { uiStore } from "../state/ui";
import { activityOf, promptedAt } from "./inbox";
import { isCoordinatorThread } from "./thread-kind";
import { breakpointFor, readSegments } from "./viewport";

/** 默认显示的非活跃 worker 条数（其余收进「再显示 N 个」）。 */
export const WORKER_REST_SHOWN = 3;

/** 活的 worker 的排序：越需要你越靠前。不在表里的状态（空闲）不算活的。 */
const LIVE_RANK: Partial<Record<ThreadState, number>> = {
	awaiting_input: 4,
	error: 3,
	working: 2,
	provisioning: 1,
};

export function isLiveWorker(t: Pick<Thread, "state">): boolean {
	return LIVE_RANK[t.state] !== undefined;
}

/** 某 Bot 派出的未归档工作线程，按上面的规则排好序。 */
export function selectBotWorkers(
	threads: Readonly<Record<string, Thread>>,
	botId: string,
): Thread[] {
	const out: Thread[] = [];
	for (const t of Object.values(threads))
		if (t.originBotId === botId && !t.archivedAt && !isCoordinatorThread(t))
			out.push(t);
	return out.sort((a, b) => {
		const ra = LIVE_RANK[a.state];
		const rb = LIVE_RANK[b.state];
		if (ra !== undefined && rb !== undefined)
			return rb - ra || promptedAt(b) - promptedAt(a);
		if (ra !== undefined) return -1;
		if (rb !== undefined) return 1;
		return activityOf(b) - activityOf(a);
	});
}

/** 要显示的行与收起的条数：活的全显示；其余 `expanded` 时全显示，否则最多 `WORKER_REST_SHOWN` 条。 */
export function splitBotWorkers(
	sorted: readonly Thread[],
	expanded: boolean,
): { shown: Thread[]; hidden: number } {
	const live = sorted.filter(isLiveWorker).length;
	const end = expanded
		? sorted.length
		: Math.min(sorted.length, live + WORKER_REST_SHOWN);
	return { shown: sorted.slice(0, end), hidden: sorted.length - end };
}

/** 一次「展开并滚入视野」的请求；`seq` 区分连续两次对同一 Bot 的请求。 */
export interface BotWorkersReveal {
	botId: string;
	seq: number;
}

const revealStore = createStore<{ request: BotWorkersReveal | null }>(() => ({
	request: null,
}));
let revealSeq = 0;

/**
 * 让侧栏露出某 Bot 的「它派出的」分组：侧栏不在屏上时打开（expanded 取消收起，medium 推入列、compact 下沉侧栏 /
 * 双段抽屉打开），再记一个请求。助手分区侧栏（常驻挂载）收到后：不在助手分区或当前 Bot 不是它时导航到该 Bot 的主线页；
 * 是它时展开分组、滚进侧栏可视区并消费请求。该 Bot 没有 worker 时请求被消费、什么也不做。
 */
export function revealBotWorkers(botId: string): void {
	const ui = uiStore.getState();
	const expanded =
		breakpointFor(window.innerWidth) === "expanded" &&
		readSegments(window) === null;
	if (expanded) {
		if (ui.sidebarCollapsed) ui.setSidebarCollapsed(false);
	} else if (!ui.sidebarOpen) ui.setSidebar(true);
	revealSeq += 1;
	revealStore.setState({ request: { botId, seq: revealSeq } });
}

/** 当前待处理的请求（没有时为 null）。 */
export function useBotWorkersReveal(): BotWorkersReveal | null {
	return useStore(revealStore, (s) => s.request);
}

/** 处理完一次请求：只清掉 `seq` 对得上的那一次（其间又来了新请求就留着它）。 */
export function settleBotWorkersReveal(seq: number): void {
	if (revealStore.getState().request?.seq === seq)
		revealStore.setState({ request: null });
}
