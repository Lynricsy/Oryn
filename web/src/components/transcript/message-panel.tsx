/** 消息操作在手机上的面板：抬头是谁说的哪句话，常用几项做格子，回退和撤回另放一块。 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { threadBotId } from "../../lib/bots";
import { useIndex } from "../../state/stores";
import { firstLine } from "../assistant/timeline";
import { ThreadFace } from "../rail/thread-face";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import type { PanelSpec } from "../ui/menu-panel";
import { UserAvatar } from "../ui/UserAvatar";

/** 这条对话里说话的那个：Bot 用它的头像，线程用做事的 role。 */
function Speaker({ threadId }: { threadId: string }): ReactNode {
	const thread = useIndex((s) => s.threads[threadId]);
	return thread?.kind === "assistant" ? (
		<AssistantAvatar botId={threadBotId(thread)} size={40} shape="circle" />
	) : (
		<ThreadFace thread={thread} size={40} />
	);
}

export function messagePanel(o: {
	threadId: string;
	by: "user" | "agent";
	text: string;
	t: TFunction;
}): PanelSpec {
	const { t } = o;
	return {
		title: firstLine(o.text) || t("transcript.messageActions"),
		picture:
			o.by === "user" ? (
				<UserAvatar size={40} />
			) : (
				<Speaker threadId={o.threadId} />
			),
		tiles: [
			{ key: "copy", label: t("common.copy") },
			{ key: "quote", label: t("actionPanel.quote") },
			{ key: "fork", label: t("thread.fork") },
			"label",
		],
		groups: [
			["continue", "process"],
			["turnCompare"],
			["turnUndo", "rewind", "rewindHere"],
		],
	};
}
