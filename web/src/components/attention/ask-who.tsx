/** 是谁在等主人：Bot 自己的头像，做事的 role，或 Space；和从哪段对话来的。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useSpaces } from "../../api/space-queries";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import type { WaitingEntry } from "../../lib/inbox";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { agentOf } from "../rail/thread-face";
import { useAsker } from "../thread/asker";
import { ProjectBadge } from "../ui/data";
import { AssistantAvatar, IdentityAvatar } from "../ui/IdentityAvatar";

/** 提问或出卡的 Bot；工作线程自己在问时为 null。 */
function useEntryBot(e: WaitingEntry): string | null {
	const thread = useIndex((s) => s.threads[e.threadId]);
	if (e.card) return e.card.botId;
	if (!e.question || e.question.spaceId) return null;
	return thread ? threadBotId(thread) : PRIMARY_BOT_ID;
}

/** 同一个人只出现一次用的键。 */
export function useWhoKeys(entries: readonly WaitingEntry[]): string[] {
	const threads = useIndex((s) => s.threads);
	return entries.map((e) => {
		const thread = threads[e.threadId];
		if (e.card) return `bot:${e.card.botId}`;
		if (e.question?.spaceId) return `space:${e.question.spaceId}`;
		if (e.question)
			return `bot:${thread ? threadBotId(thread) : PRIMARY_BOT_ID}`;
		return `role:${agentOf(thread) || thread?.modelRole || ""}`;
	});
}

export function AskFace({
	entry,
	size,
}: {
	entry: WaitingEntry;
	size: number;
}): ReactNode {
	const bot = useEntryBot(entry);
	const asker = useAsker(entry.threadId);
	const spaceId = entry.question?.spaceId;
	const spaces = useSpaces().data;
	const space = spaceId
		? spaces?.spaces.find((s) => s.id === spaceId)
		: undefined;
	// 头像是行内元素，外面有一层网格，宽高和圆角才生效
	return (
		<span aria-hidden className="grid shrink-0 place-items-center">
			{bot ? (
				<AssistantAvatar botId={bot} size={size} shape="circle" />
			) : spaceId ? (
				<ProjectBadge name={space?.name ?? ""} icon={space?.icon} size={size} />
			) : (
				<IdentityAvatar
					identity={asker?.identity}
					of={asker?.of ?? "agent"}
					size={size}
					glyph={asker?.glyph}
				/>
			)}
		</span>
	);
}

/** 名字，和来自哪段对话。 */
export function useAskWho(e: WaitingEntry): { name: string; from: string } {
	const { t } = useTranslation();
	const bot = useEntryBot(e);
	const botName = useBotName(bot ?? PRIMARY_BOT_ID, bot !== null);
	const asker = useAsker(e.threadId);
	const spaceId = e.question?.spaceId;
	const spaces = useSpaces().data;
	const space = spaceId
		? spaces?.spaces.find((s) => s.id === spaceId)
		: undefined;
	const thread = useIndex((s) => s.threads[e.threadId]);
	return {
		name: bot
			? botName
			: spaceId
				? (space?.name ?? t("space.questions.section"))
				: (asker?.name ?? t("rail.agent")),
		from: spaceId
			? t("attention.ask.coordinator")
			: thread?.main
				? t("attention.ask.chat")
				: parseTitleCard(thread?.title ?? "").text ||
					t(bot ? "attention.ask.chat" : "thread.untitled"),
	};
}
