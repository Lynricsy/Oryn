/** 侧栏对话行长按后在手机上的面板：抬头是这条对话的图标、标题和所在的空间或项目。 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import type { Thread } from "../../api/client";
import { useProjects } from "../../api/queries";
import { useSpaces } from "../../api/space-queries";
import { threadBotId } from "../../lib/bots";
import { hueVar, THREAD_HUE } from "../../lib/thread-color";
import { parseTitleCard } from "../../lib/title";
import { useBotName } from "../assistant/bot-name";
import { ThreadFace } from "../rail/thread-face";
import { TitleGlyph } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import type { PanelSpec } from "../ui/menu-panel";

function Where({ thread }: { thread: Thread }): ReactNode {
	const spaces = useSpaces();
	const projects = useProjects();
	const space = spaces.data?.spaces?.find((s) => s.id === thread.spaceId);
	const project = projects.data?.projects?.find(
		(p) => p.id === thread.projectId,
	);
	return <span className="truncate">{(space ?? project)?.name}</span>;
}

function BotWhere({ thread }: { thread: Thread }): ReactNode {
	return <span className="truncate">{useBotName(threadBotId(thread))}</span>;
}

export function threadPanel(thread: Thread, t: TFunction): PanelSpec {
	const card = parseTitleCard(thread.title);
	const bot = thread.kind === "assistant";
	return {
		title: card.text || t(bot ? "assistant.untitled" : "thread.untitled"),
		sub: bot ? (
			!thread.main && <BotWhere thread={thread} />
		) : thread.spaceId || thread.projectId ? (
			<Where thread={thread} />
		) : undefined,
		picture: bot ? (
			<AssistantAvatar botId={threadBotId(thread)} size={40} shape="circle" />
		) : card.icon ? (
			<span data-plain="">
				<TitleGlyph icon={card.icon} size={24} />
			</span>
		) : (
			<ThreadFace thread={thread} size={40} />
		),
		tiles: bot
			? ["unread", "rename", "link", "archive"]
			: [
					"unread",
					"pin",
					{
						key: "mute",
						label: t(thread.muted ? "actionPanel.unmute" : "actionPanel.mute"),
					},
					"archive",
				],
		groups: [
			["snooze", "rename", "labels", "color", "fork"],
			["open", "openNewTab", "link", "systemShare"],
		],
		row: (page, item) => {
			if (page !== "color") return item;
			const hue = THREAD_HUE[item.key];
			return {
				...item,
				leading: (
					<span
						className={`h-3.5 w-3.5 rounded-full ${hue === undefined ? "border-[1.5px] border-current opacity-50" : "thread-mark"}`}
						style={hue === undefined ? undefined : hueVar(hue)}
					/>
				),
				checked: (thread.color || "none") === item.key,
			};
		},
	};
}
