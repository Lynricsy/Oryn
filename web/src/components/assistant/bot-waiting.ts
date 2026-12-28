/** 某个 Bot 的「等你」清单：服务端的等你项，加上它自己挂的提问卡。右侧栏与两处入口的数字都取自这里。 */
import { useMemo } from "react";
import { useAttention } from "../../api/attention-queries";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import type { AttentionWaiting } from "../../lib/attention";
import { threadBotId } from "../../lib/bots";
import { firstLine } from "../../lib/oryn-message";
import { useIndex } from "../../state/stores";

/** 等你清单还没读到时为 undefined。 */
export function useBotWaiting(
	botId: string,
): readonly AttentionWaiting[] | undefined {
	const cards = useAttention(botId).data?.waiting;
	const questions = useOwnerQuestions();
	const threads = useIndex((s) => s.threads);
	return useMemo(
		() =>
			cards && [
				...questions.flatMap((q): AttentionWaiting[] => {
					const th = threads[q.threadId];
					return th?.kind === "assistant" && threadBotId(th) === botId
						? [
								{
									kind: "ask",
									botId,
									threadId: q.threadId,
									requestId: q.id,
									title: firstLine(q.question),
									summary: "",
									createdAt: q.createdAt,
								},
							]
						: [];
				}),
				...cards,
			],
		[cards, questions, threads, botId],
	);
}
