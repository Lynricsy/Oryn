import type { OwnerQuestion } from "../../api/owner-question-queries";
import { useSpaces } from "../../api/space-queries";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";

/** 提问的人叫什么：Space 协调者写 Space 名，其余写 Bot 名。 */
export function useAskerName(q: OwnerQuestion | undefined): string {
	const spaces = useSpaces().data?.spaces;
	const thread = useIndex((s) => (q ? s.threads[q.threadId] : undefined));
	const bot = useBotName(
		thread ? threadBotId(thread) : PRIMARY_BOT_ID,
		q !== undefined && !q.spaceId,
	);
	return q?.spaceId
		? (spaces?.find((s) => s.id === q.spaceId)?.name ?? "")
		: bot;
}
