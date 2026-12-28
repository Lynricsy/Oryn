import { useMemo } from "react";
import { useAttention } from "../../api/attention-queries";
import type { Schemas, Thread } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { botCards } from "../../lib/attention";
import { type InboxCounts, inboxCounts } from "../../lib/inbox";
import { useIndex } from "../../state/stores";
import { useNow } from "./pane-parts";

/** agent 申请换 orb 配置、还等主人批准的一条，与提出它的线程。 */
export interface PendingResize {
	resize: Schemas["OrbResize"];
	thread: Thread;
}

/** 全部等批准的换配置申请，先申请的在前。申请挂在 orb 上，不改线程状态，所以在这里单独列出。 */
export function usePendingResizes(): readonly PendingResize[] {
	const orbs = useIndex((s) => s.orbs);
	const threads = useIndex((s) => s.threads);
	return useMemo(() => {
		const out: PendingResize[] = [];
		for (const { resize } of Object.values(orbs)) {
			if (resize?.state !== "pending") continue;
			const thread = threads[resize.threadId];
			if (thread && !thread.archivedAt) out.push({ resize, thread });
		}
		return out.sort((a, b) => a.resize.createdAt - b.resize.createdAt);
	}, [orbs, threads]);
}

/** 只在收件箱里处理的几类：协调者的提问、换配置申请、服务器磁盘快满。 */
export function useInboxOnly(): number {
	const diskLow = useAttention().data?.diskLow;
	return (
		(diskLow ? 1 : 0) + useOwnerQuestions().length + usePendingResizes().length
	);
}

/** 收件箱的两个数，线程分区与助手分区的入口共用。等你的 = 等待回答的线程 + Bot 的卡 + 协调者的提问 + 换配置申请 + 服务器磁盘快满。 */
export function useInboxCounts(): InboxCounts {
	const threads = useIndex((s) => s.threads);
	const now = useNow();
	const attention = useAttention().data;
	const cards = botCards(attention?.waiting ?? []).length + useInboxOnly();
	return useMemo(
		() => inboxCounts(Object.values(threads), now, cards),
		[threads, now, cards],
	);
}
