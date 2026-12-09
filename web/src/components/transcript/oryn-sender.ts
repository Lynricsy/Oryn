/** agent 发来的消息的发起方（头行只带线程 id）：转录气泡、排队栏与主线折叠 / 活动行共用。 */
import { useContext } from "react";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { type OrynHeader, orynSenderName } from "../../lib/oryn-message";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { TranscriptContext } from "./context";

export interface OrynSender {
	/** 显示名；发起方线程不在索引里（或不是 agent 消息）时为 undefined，由 `describeOrynHeader` 退回通用说法 */
	name?: string;
	/** 发起方是助手对话时它所属的 Bot（来源卡的头像用它） */
	botId?: string;
}

/**
 * 只读转录（匿名分享页）不读私有索引、不发 Bot 查询：分享页只走公开接口，SPA 里残留的索引也不能拿来用。
 * 排队栏不在转录上下文里，按非只读处理。
 */
export function useOrynSender(header: OrynHeader | undefined): OrynSender {
	const readOnly = useContext(TranscriptContext)?.readOnly === true;
	const id = !readOnly && header?.kind === "message" ? header.threadId : "";
	const thread = useIndex((s) => (id ? s.threads[id] : undefined));
	const botId = thread?.kind === "assistant" ? threadBotId(thread) : undefined;
	const botName = useBotName(botId ?? PRIMARY_BOT_ID, botId !== undefined);
	if (!thread) return {};
	return { name: orynSenderName(thread, botName), botId };
}
