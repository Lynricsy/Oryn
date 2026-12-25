/**
 * 停止正在运行的回合：停止按钮、Esc Esc、命令面板、忙时的「中断并发送」都经这里。
 *
 * - 停止只停当前这一轮，排着的接着执行；停下后告诉用户，以及怎样连它们一起停（Esc Esc 取回、逐条删除、清空）。
 * - 命令带上用户看到的那个回合（`stopTarget`），已经换了回合就什么也不停，告诉用户现在在跑哪一条，由他再停一次。
 * - 还不知道在跑的是哪一条（刚打开、刚重连）时不停，也不记下这次点击；取到状态后告诉用户。
 * - agent 不能核对（升级前建的环境，仍是旧 Core）时先问，用户确认后换一张票强制停止：只在当前连接发一次，断线不补发。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import i18n from "../i18n";
import { confirmAction } from "../lib/confirm";
import type { CommandOf, OmpCommandType, ResponseData } from "../omp/types";
import { type OmpCommandError, realtime } from "../realtime/socket";
import { isRecord } from "../tool-render/util";
import { isThreadBusy } from "./actions";
import { type RunningTurn, stopTarget } from "./running-turn";
import { getThreadStore, isReconnecting, useThread } from "./stores";
import { showToast } from "./toasts";

type StopType = Extract<
	OmpCommandType,
	"abort" | "abort_and_prompt" | "abort_and_restore_queue"
>;
export type StopCommand = CommandOf<StopType>;
/** 停成了：`data` 是应答（`abort` 没有内容）。 */
export interface Stopped<T extends StopCommand> {
	data: ResponseData<T["type"]>;
}

/** 正在停止的回合：线程 id → 回合 id。界面据此显示「正在停止」，回合换了就不再算。 */
export const stoppingStore = createStore<Record<string, string>>(() => ({}));

/** 有引导或排队的消息在 agent 那里等着；还没交给它的（搬迁、恢复、断网）不算。 */
export function hasQueuedMessages(threadId: string): boolean {
	const ts = getThreadStore(threadId).getState();
	return (
		(ts.queue?.steering.length ?? 0) +
			(ts.queue?.followUp.length ?? 0) +
			(ts.queueItems?.steering.length ?? 0) +
			(ts.queueItems?.followUp.length ?? 0) +
			ts.optimisticQueue.filter((o) => !o.held).length >
		0
	);
}

/** 没有回合在跑，但目标或循环的下一轮即将自动开始。 */
export function useContinuesSoon(threadId: string): boolean {
	return useThread(threadId, (s) => s.turn.current?.continues !== undefined);
}

/** 自动续跑的这一轮即将开始或刚开始：停止要一直可点，不等线程状态变成运行中。 */
export function useAutoContinuing(threadId: string): boolean {
	return useThread(
		threadId,
		(s) => s.turn.current?.continues !== undefined || !!s.turn.continued,
	);
}

/** 当前这个回合是否正在停止。 */
export function useStopping(threadId: string): boolean {
	const id = useStore(stoppingStore, (s) => s[threadId]);
	const current = useThread(threadId, (s) => s.turn.current?.id);
	return id !== undefined && id === current;
}

const toastId = (threadId: string) => `stop-${threadId}`;

function turnName(turn: RunningTurn): string {
	return turn.text || i18n.t("stopRun.untitled");
}

/** 上次没有停时告诉用户在跑的是哪一条；隔了 `DOUBLE_CLICK_MS` 再点就是要停它，不是同一下连点。 */
const told = new Map<string, { id: string; at: number }>();
const DOUBLE_CLICK_MS = 500;

/** 没有停成时的说明。`turn` 是现在在跑的那条：给出「停止现在这条」，点它只停这一条。 */
function tell(threadId: string, reason: string, turn?: RunningTurn | null) {
	if (turn && told.get(threadId)?.id !== turn.id)
		told.set(threadId, { id: turn.id, at: Date.now() });
	showToast({
		id: toastId(threadId),
		text: turn
			? i18n.t(
					turn.continues ? "stopRun.nowContinuing" : "stopRun.nowRunning",
					{
						reason,
						name: turnName(turn),
					},
				)
			: reason,
		...(turn
			? {
					action: {
						label: i18n.t("stopRun.stopThis"),
						run: () => void stopTurn(threadId, { type: "abort" }, turn),
					},
				}
			: { tone: "err" as const }),
	});
}

const turnView = (threadId: string) => getThreadStore(threadId).getState().turn;

/** 等到知道在跑的是哪一条，再告诉用户；这次点击不生效。 */
function tellWhenKnown(threadId: string) {
	const store = getThreadStore(threadId);
	const done = () => {
		const state = store.getState();
		const { current } = state.turn;
		if (current === undefined || (!current && isThreadBusy(state)))
			return false;
		if (current) tell(threadId, i18n.t("stopRun.justLoaded"), current);
		else tell(threadId, i18n.t("stopRun.nothingRunning"));
		return true;
	};
	if (done()) return;
	showToast({
		id: toastId(threadId),
		text: i18n.t("stopRun.loading"),
		busy: true,
	});
	const unsubscribe = store.subscribe(() => {
		if (!done()) return;
		clearTimeout(timer);
		unsubscribe();
	});
	const timer = setTimeout(() => {
		unsubscribe();
		tell(threadId, i18n.t("stopRun.unknown"));
	}, 15_000);
}

async function send<T extends StopCommand>(
	threadId: string,
	frame: T,
	turn: RunningTurn,
	timeoutMs: number | undefined,
): Promise<Stopped<T>> {
	const bound: T = { ...frame, orynTurn: turn.id };
	if (turn.verifiable)
		return { data: await realtime.cmd(threadId, bound, timeoutMs) };
	const orynForce = await realtime.confirmStop(threadId, turn.id);
	const forced: T = { ...bound, orynForce };
	return { data: await realtime.cmd(threadId, forced, timeoutMs, true) };
}

/** 没有回合在跑，取消的是排好的自动续跑：告诉用户上一条本来就结束了。 */
function tellCancelled(threadId: string, data: unknown) {
	if (isRecord(data) && typeof data.orynCancelled === "string")
		showToast({
			id: toastId(threadId),
			text: i18n.t("stopRun.continuationCancelled"),
		});
}

/** 停止 `turn` 这一个回合。停成了返回应答；没有停成时已告诉用户，返回 undefined。 */
async function stopTurn<T extends StopCommand>(
	threadId: string,
	frame: T,
	turn: RunningTurn,
	timeoutMs?: number,
): Promise<Stopped<T> | undefined> {
	for (;;) {
		if (
			!turn.verifiable &&
			!(await confirmAction({
				title: i18n.t("stopRun.unverifiableTitle"),
				body: i18n.t("stopRun.unverifiableBody", { name: turnName(turn) }),
				action: i18n.t("stopRun.stopAnyway"),
				danger: true,
			}))
		)
			return undefined;
		const { id } = turn;
		const queued = frame.type === "abort" && hasQueuedMessages(threadId);
		stoppingStore.setState({ [threadId]: id });
		try {
			const stopped = await send(threadId, frame, turn, timeoutMs);
			if (queued)
				showToast({
					id: toastId(threadId),
					text: i18n.t("stopRun.queueContinues"),
				});
			else tellCancelled(threadId, stopped.data);
			return stopped;
		} catch (e) {
			const { code, message } = e as OmpCommandError;
			const { current } = turnView(threadId);
			// 确认框开着时换了回合：什么也没停，按现在这条重新问
			if (!turn.verifiable && code === "turn_changed" && current) {
				turn = current;
				if (!turn.verifiable) continue;
			}
			switch (code) {
				case "turn_changed":
				case "turn_ended":
					tell(threadId, i18n.t("stopRun.ended"), current);
					break;
				case "stop_unverifiable":
					if (current && current.id === id) {
						turn = { ...current, verifiable: false };
						continue;
					}
					tell(threadId, i18n.t("stopRun.ended"), current);
					break;
				case "stop_expired":
					tell(threadId, i18n.t("stopRun.expired"));
					break;
				case "agent_unavailable":
					tell(threadId, i18n.t("stopRun.unavailable"));
					break;
				case "disconnected":
				case "timeout":
					tell(threadId, i18n.t("stopRun.noAnswer"));
					break;
				default:
					tell(threadId, i18n.t("stopRun.failed", { reason: message }));
			}
			return undefined;
		} finally {
			stoppingStore.setState((s) => {
				if (s[threadId] !== id) return s;
				const { [threadId]: _, ...rest } = s;
				return rest;
			}, true);
		}
	}
}

/**
 * 停止线程此刻的回合（`frame` 是哪一种中止）。停成了返回应答；没有停成时已告诉用户，返回 undefined。
 * 这个回合已经在停时不重复发。
 */
export async function stopRun<T extends StopCommand>(
	threadId: string,
	frame: T,
	timeoutMs?: number,
): Promise<Stopped<T> | undefined> {
	// 不留到连上再停：那时在跑的可能已经是下一条
	if (isReconnecting()) {
		tell(threadId, i18n.t("stopRun.offline"));
		return undefined;
	}
	const view = turnView(threadId);
	let target = stopTarget(view, Date.now());
	const seen = told.get(threadId);
	if (
		view.current &&
		seen?.id === view.current.id &&
		Date.now() - seen.at >= DOUBLE_CLICK_MS
	)
		target = view.current;
	if (target === undefined) {
		tellWhenKnown(threadId);
		return undefined;
	}
	// 控制面重启后先知道线程在跑，稍后才取到是哪个回合
	if (target === null && isThreadBusy(getThreadStore(threadId).getState())) {
		tellWhenKnown(threadId);
		return undefined;
	}
	if (target === null) {
		tell(threadId, i18n.t("stopRun.nothingRunning"));
		return undefined;
	}
	if (stoppingStore.getState()[threadId] === target.id) return undefined;
	return stopTurn(threadId, frame, target, timeoutMs);
}
