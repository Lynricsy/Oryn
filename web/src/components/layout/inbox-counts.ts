import { useMemo } from "react";
import { useAttention } from "../../api/attention-queries";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { botCards } from "../../lib/attention";
import { type InboxCounts, inboxCounts } from "../../lib/inbox";
import { useIndex } from "../../state/stores";
import { useNow } from "./pane-parts";

/** 收件箱的两个数，线程分区与助手分区的入口共用。等你的 = 等待回答的线程 + Bot 的卡 + 协调者的提问。 */
export function useInboxCounts(): InboxCounts {
	const threads = useIndex((s) => s.threads);
	const now = useNow();
	const cards =
		botCards(useAttention().data?.waiting ?? []).length +
		useOwnerQuestions().length;
	return useMemo(
		() => inboxCounts(Object.values(threads), now, cards),
		[threads, now, cards],
	);
}
