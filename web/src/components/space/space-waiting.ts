/** 一个 Space 里等主人的事：等回答的线程，加上协调者自己挂的提问。左侧栏、「现在」角标、侧栏开关上的数字都取自这里。 */
import { useMemo } from "react";
import type { Thread } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { useIndex } from "../../state/stores";

export interface SpaceWaiting {
	/** 等得最久的在前 */
	threads: readonly Thread[];
	questionIds: readonly string[];
	count: number;
}

export function useSpaceWaiting(spaceId: string): SpaceWaiting {
	const all = useIndex((s) => s.threads);
	const questions = useOwnerQuestions();
	return useMemo(() => {
		const threads = Object.values(all)
			.filter(
				(t) =>
					t.spaceId === spaceId &&
					!t.archivedAt &&
					t.state === "awaiting_input" &&
					!isCoordinatorThread(t),
			)
			.sort((a, b) => a.stateChangedAt - b.stateChangedAt);
		const questionIds = questions
			.filter((q) => q.spaceId === spaceId)
			.map((q) => q.id);
		return {
			threads,
			questionIds,
			count: threads.length + questionIds.length,
		};
	}, [all, questions, spaceId]);
}
