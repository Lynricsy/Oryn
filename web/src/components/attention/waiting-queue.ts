/**
 * 「等你的」只有这一份清单：收件箱、手机首页、快速作答列的是它，侧栏、标签页标题与角标写的是它的件数。
 * 出错、做完没看的各数各的，不进来；服务器磁盘快满没有谁在等，也不算。规则见 `lib/inbox.ts` 的 `waitingQueue`。
 */
import { useMemo } from "react";
import { useAttention } from "../../api/attention-queries";
import type { Schemas } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { useSharedClock } from "../../lib/clock";
import { type WaitingEntry, waitingQueue } from "../../lib/inbox";
import { useNotifications } from "../../state/notifications";
import { useIndex } from "../../state/stores";

const NONE: readonly Schemas["AttentionWaiting"][] = [];

export function useWaitingQueue(): readonly WaitingEntry[] {
	const threads = useIndex((s) => s.threads);
	const orbs = useIndex((s) => s.orbs);
	const notifications = useNotifications((s) => s.items);
	const waiting = useAttention().data?.waiting ?? NONE;
	const questions = useOwnerQuestions();
	const now = useSharedClock(60_000);
	return useMemo(
		() =>
			waitingQueue(
				{
					threads,
					waiting,
					questions,
					resizes: Object.values(orbs).flatMap((o) => o.resize ?? []),
				},
				notifications,
				now,
			),
		[threads, orbs, waiting, questions, notifications, now],
	);
}
