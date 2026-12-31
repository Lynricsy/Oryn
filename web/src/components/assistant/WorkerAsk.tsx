/**
 * 一条派出的线程在等主人时的提问卡 / 审批卡，在右侧栏里就地作答：卡片就是输入框上方那一张（`UiRequestCard`），
 * 作答、草稿、没送达的提示都是同一套，在哪边答都一样。
 *
 * 自己订阅线程（引用计数，同一条线程可以在几处同时订阅），只订阅、不 focus：看一眼不算已读，也不动左边对话的状态。
 */
import { type ReactNode, useEffect } from "react";
import { parseDesktopAsk } from "../../lib/desktop-ask";
import { parseGateCard } from "../../lib/gate-card";
import { answerableOutside } from "../../lib/inbox";
import type { ExtensionUiRequest } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { useNotifications } from "../../state/notifications";
import { TAIL_ENTRIES, useIndex, useThread } from "../../state/stores";
import { dockPendingUi } from "../../state/thread-reducer";
import { OutsideContext } from "../thread/ApprovalFooter";
import { UiRequestCard } from "../thread/UiRequestCard";

/**
 * 挂载期间订阅线程，卸载退订。尾窗与线程页一致：以首个订阅的为准，开小了之后打开线程页也只剩那么几条。
 */
export function useWorkerSubscription(threadId: string): void {
	useEffect(
		() => realtime.subscribe(threadId, { tail: TAIL_ENTRIES }),
		[threadId],
	);
}

/** 要主人到桌面上动手的请求：侧栏里看不到那块桌面，不在这里答。 */
export function isDesktopRequest(req: ExtensionUiRequest): boolean {
	return (
		req.method === "select" &&
		!parseGateCard(req) &&
		parseDesktopAsk(req.title, req.options) !== null
	);
}

/** 选一项或确认就生效的请求：工具审批都是这两种。能不能就地答与收件箱同一个结论，提问与表单不受限。 */
export function isDecision(req: ExtensionUiRequest): boolean {
	return req.method === "select" || req.method === "confirm";
}

export function WorkerAsk({
	threadId,
	head,
	fallback = null,
}: {
	threadId: string;
	/** 卡片顶上一行 */
	head?: ReactNode;
	/** 还在读，或没有能就地作答的请求 */
	fallback?: ReactNode;
}): ReactNode {
	useWorkerSubscription(threadId);
	const ready = useThread(threadId, (s) => s.snapshotReceived);
	const pending = useThread(threadId, dockPendingUi);
	const thread = useIndex((s) => s.threads[threadId]);
	const outside = useNotifications(
		(s) =>
			thread !== undefined &&
			answerableOutside(s.items, thread, pending.length),
	);
	const req = ready ? pending.find((r) => !isDesktopRequest(r)) : undefined;
	if (!req || (isDecision(req) && !outside)) return fallback;
	return (
		<div
			data-testid="worker-ask"
			data-thread={threadId}
			// 数字键与回车只在焦点进到这张卡里时作答，别抢主对话那张的（`state/ask-keys.ts`）
			data-ask-local=""
			// 窄栏里标题一行放不下，而要批准的命令常写在标题里：折行显示全，太长时自己滚
			className="min-w-0 overflow-hidden rounded-lg border border-accent/35 bg-panel [&_legend]:font-semibold [&_legend_.font-medium]:font-semibold [&_[data-dock-card]>div:first-child>h3]:max-h-32 [&_[data-dock-card]>div:first-child>h3]:overflow-y-auto [&_[data-dock-card]>div:first-child>h3]:whitespace-normal [&_[data-dock-card]>div:first-child>h3]:[overflow-wrap:anywhere] [&:not(:focus-within)_[data-ask-digit]]:invisible"
		>
			{head && <div className="min-w-0 border-border border-b">{head}</div>}
			<OutsideContext value={`/t/${threadId}`}>
				<UiRequestCard
					key={req.id}
					threadId={threadId}
					req={req}
					queued={pending.length - 1}
					// 卡片上面总写着是哪条线程：侧栏里的行，或打开的那一层的标题
					titled
				/>
			</OutsideContext>
		</div>
	);
}
