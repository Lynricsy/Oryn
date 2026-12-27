/** 排队消息的两条队列：权威内容合上还没得到确认的乐观项。 */
import {
	filterUnmatchedOptimistic,
	type OptimisticAttachmentMeta,
} from "../../lib/queue-message";
import type { RpcQueuedMessage } from "../../omp/types";
import { useThread } from "../../state/stores";
import type {
	HeldReason,
	OptimisticQueuedMessage,
	QueueLane,
} from "../../state/thread-reducer";

export type DisplayItem = RpcQueuedMessage & {
	pending?: boolean;
	/** 暂存及其原因：orb 搬迁（M37）搬完才下发，工作区恢复（M39）恢复后才下发，断网时恢复连接后才发出 */
	held?: HeldReason;
	/** 断网时暂存的：发出之前放回输入框 */
	cancel?: () => void;
	optimisticAttachments?: OptimisticAttachmentMeta[];
};

function mergeLane(
	lane: QueueLane,
	authoritative: RpcQueuedMessage[] | undefined,
	texts: readonly string[] | undefined,
	optimistic: readonly OptimisticQueuedMessage[],
): DisplayItem[] {
	const base: DisplayItem[] =
		authoritative ??
		(texts ?? []).map((text, i) => ({
			id: `${lane === "steering" ? "s" : "f"}${i}`,
			text,
			editable: false,
			timestamp: 0,
		}));
	const mine = optimistic.filter((o) => o.lane === lane);
	if (mine.length === 0) return base;
	const unmatched = filterUnmatchedOptimistic(
		mine,
		authoritative ?? null,
		texts ?? null,
	);
	if (unmatched.length === 0) return base;
	const extra: DisplayItem[] = unmatched.map((o) => ({
		id: o.id,
		text: o.text,
		images: o.images,
		optimisticAttachments: o.attachments,
		editable: false,
		timestamp: o.timestamp,
		pending: true,
		...(o.held ? { held: o.held } : {}),
		...(o.cancel ? { cancel: o.cancel } : {}),
	}));
	return [...base, ...extra];
}

/** 两条队列合上还没得到确认的乐观项 */
export function useLanes(threadId: string) {
	const queue = useThread(threadId, (s) => s.queue);
	const items = useThread(threadId, (s) => s.queueItems);
	const optimistic = useThread(threadId, (s) => s.optimisticQueue);
	return {
		queue,
		items,
		steering: mergeLane(
			"steering",
			items?.steering,
			queue?.steering,
			optimistic,
		),
		followUp: mergeLane(
			"followUp",
			items?.followUp,
			queue?.followUp,
			optimistic,
		),
	};
}

/** 排着几条 */
export function useQueueCount(threadId: string): number {
	const { steering, followUp } = useLanes(threadId);
	return steering.length + followUp.length;
}
