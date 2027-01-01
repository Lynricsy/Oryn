/**
 * 一条定时从哪来：Bot 主线、Space、线程、项目，都没有时写「无项目」。每种用自己的头像或图标。
 * 名字和图标占卡片第一行；交给专职 Bot 的，来源后面再带那个 Bot 的头像。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useProjects } from "../../api/queries";
import type { Schedule } from "../../api/schedule-queries";
import { useSpaces } from "../../api/space-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { ProjectBadge, TitleGlyph } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";

export function ScheduleSource({
	s,
	face,
}: {
	s: Schedule;
	/** 只要图标，按这个大小 */
	face?: number;
}): ReactNode {
	const SIZE = face ?? 20;
	const mark = face ? 20 : 16;
	const { t } = useTranslation();
	const projects = useProjects();
	const spaces = useSpaces();
	const thread = useIndex((st) =>
		s.threadId ? st.threads[s.threadId] : undefined,
	);
	const botId = s.botId || PRIMARY_BOT_ID;
	const hired = botId !== PRIMARY_BOT_ID;
	const projectId = s.projectId ?? thread?.projectId;
	const project = projectId
		? projects.data?.projects?.find((p) => p.id === projectId)
		: undefined;
	const space = s.spaceId
		? spaces.data?.spaces?.find((x) => x.id === s.spaceId)
		: undefined;
	const card = thread && parseTitleCard(thread.title);
	// 主线上的提醒属于那个 Bot；没有别的来源时，交给谁就是谁的
	const bot = thread?.main || (hired && !project && !space);
	const botName = useBotName(botId, Boolean(bot || hired));

	let icon: ReactNode;
	let name: string;
	if (bot) {
		icon = <AssistantAvatar botId={botId} size={SIZE} shape="circle" />;
		name = botName;
	} else if (space) {
		icon = <ProjectBadge name={space.name} icon={space.icon} size={SIZE} />;
		name = space.name;
	} else if (card && s.name.trim()) {
		// 线程内定时有自己的名字：来源写线程。没名字时标题就是线程标题，来源改写项目
		icon = card.icon ? (
			<TitleGlyph icon={card.icon} size={SIZE} />
		) : (
			<Icon name="message" size={mark} className="shrink-0 text-muted" />
		);
		name = card.text || t("thread.untitled");
	} else if (project) {
		icon = <ProjectBadge name={project.name} icon={project.icon} size={SIZE} />;
		name = project.name;
	} else {
		icon = <Icon name="folder" size={mark} className="shrink-0 text-faint" />;
		name = t("sidebar.noProject");
	}
	if (face)
		return bot || space || project ? icon : <span data-plain="">{icon}</span>;
	return (
		<span
			data-testid="schedule-source"
			className="flex min-w-0 items-center gap-1.5"
		>
			{icon}
			<span className="truncate">{name}</span>
			{hired && !bot && (
				<span
					className="relative z-10 shrink-0"
					title={t("bots.handedTo", { name: botName })}
				>
					<AssistantAvatar botId={botId} size={18} shape="circle" />
				</span>
			)}
		</span>
	);
}
