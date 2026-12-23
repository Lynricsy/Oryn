/**
 * 控制面受理了、还没写给 agent 的消息（线程快照的 `agent.waiting`）：冷启动、唤醒、搬迁途中排着的，或附件还在投递的。
 *
 * 没有回合在跑时停止就是取回它们：带上点击时看到的那些键，之后新发的不受影响。控制面落库之后才答复，答复之前不说已停止。
 */
import { useEffect, useState } from "react";
import { create } from "zustand";
import type { Schemas } from "../api/client";
import { describeError } from "../components/ui/primitives";
import i18n from "../i18n";
import { realtime } from "../realtime/socket";
import { useAutoContinuing } from "./stop-run";
import { getThreadStore, useThread } from "./stores";
import { showToast } from "./toasts";

export type WaitingMessage = Schemas["WaitingMessage"];

/** 正常发送时消息只在队列里停一瞬：等这么久还在才显示 */
const SHOW_AFTER_MS = 600;

const NONE: readonly WaitingMessage[] = [];

const returningStore = create<Record<string, boolean>>(() => ({}));

export const useReturning = (threadId: string) =>
	returningStore((s) => s[threadId] === true);

/** 主人正在取回这个线程的消息：发送方收到的「没有送达」不用再报一遍。 */
export const isReturning = (threadId: string) =>
	returningStore.getState()[threadId] === true;

/** 排着、还没送出的消息；一闪而过的不算。 */
export function useWaiting(threadId: string): readonly WaitingMessage[] {
	const waiting = useThread(threadId, (s) => s.waiting);
	const any = waiting.length > 0;
	const [shown, setShown] = useState<string | null>(null);
	useEffect(() => {
		if (!any) {
			setShown(null);
			return;
		}
		const timer = setTimeout(() => setShown(threadId), SHOW_AFTER_MS);
		return () => clearTimeout(timer);
	}, [any, threadId]);
	return any && shown === threadId ? waiting : NONE;
}

/** 停止此刻是不是取回排着的消息：没有回合在跑。附件还在投递时线程也算工作中，所以不能看线程状态。 */
export function useCanReturn(threadId: string): boolean {
	const idle = useThread(
		threadId,
		(s) => !s.running && s.turn.current === null,
	);
	const continuing = useAutoContinuing(threadId);
	return useWaiting(threadId).length > 0 && idle && !continuing;
}

/** 取回此刻看到的排队消息；一次点击只发一次请求。 */
export async function returnWaiting(threadId: string): Promise<void> {
	const waiting = getThreadStore(threadId).getState().waiting;
	if (waiting.length === 0 || isReturning(threadId)) return;
	returningStore.setState({ [threadId]: true });
	try {
		const { results } = await realtime.returnWaiting(
			threadId,
			waiting.map((m) => m.key),
		);
		const returned = new Set(
			results.filter((r) => r.status === "returned").map((r) => r.key),
		);
		const mine = waiting.filter((m) => returned.has(m.key) && !m.dispatched);
		const sent = waiting.length - returned.size;
		const parts = [
			mine.length > 0 && i18n.t("waiting.returned", { count: mine.length }),
			returned.size > mine.length &&
				i18n.t("waiting.cancelled", { count: returned.size - mine.length }),
			sent > 0 && i18n.t("waiting.handedOver", { count: sent }),
		].filter(Boolean);
		showToast({ text: parts.join(" ") });
	} catch (e) {
		showToast({
			text: i18n.t("waiting.failed", { error: describeError(e, i18n.t) }),
			tone: "err",
		});
	} finally {
		returningStore.setState({ [threadId]: false });
	}
}
