/**
 * 房间成员的小件（M46）：成员显示名、圆形小头像（停用灰显、在忙带中性的「思考中」点）、侧栏用的头像叠。
 * 「思考中」不用强调色（强调色只给需要主人的东西），是一枚淡色小点。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useBots } from "../../api/bot-queries";
import type { RoomMember } from "../../api/room-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { AssistantAvatar } from "../ui/IdentityAvatar";

/** 各 Bot（含已归档的）的显示名：主 Bot 没设名字是「全局助手」，专职 Bot 没设名字是「未命名 Bot」。 */
export function useBotNames(): (botId: string) => string {
	const { t } = useTranslation();
	const bots = useBots(true).data?.bots;
	return useMemo(() => {
		const names = new Map<string, string>();
		for (const b of bots ?? []) {
			const name = b.name?.trim();
			if (name) names.set(b.id, name);
		}
		return (botId: string) =>
			names.get(botId) ??
			(botId === PRIMARY_BOT_ID ? t("tabBar.assistant") : t("bots.unnamed"));
	}, [bots, t]);
}

/** 成员此刻的状态：离开的不看别的；有待批准的卡时先说等主人；`mention` 是空闲且关了自动回复。 */
export type MemberState = "waiting" | "thinking" | "idle" | "mention" | "left";

export function memberState(
	member: RoomMember,
	waiting: ReadonlySet<string>,
): MemberState {
	if (!member.active) return "left";
	if (waiting.has(member.botId)) return "waiting";
	if (member.working) return "thinking";
	return member.autoReply ? "idle" : "mention";
}

/** 成员的圆形小头像：不活跃时灰显，在忙时右下角一枚中性小点。只作装饰。 */
export function MemberAvatar({
	member,
	size,
}: {
	member: RoomMember;
	size: number;
}): ReactNode {
	return (
		<span
			aria-hidden
			data-member={member.botId}
			data-working={member.working ? "" : undefined}
			data-inactive={member.active ? undefined : ""}
			className={`relative inline-flex shrink-0 ${member.active ? "" : "opacity-45 grayscale"}`}
		>
			<AssistantAvatar botId={member.botId} size={size} shape="circle" />
			{member.working && member.active && (
				<span className="absolute -right-0.5 -bottom-0.5 h-2 w-2 animate-pulse rounded-full bg-muted ring-2 ring-[var(--panel)]" />
			)}
		</span>
	);
}

/** 侧栏行左侧的头像叠：活跃成员的前三个，后一个压前一个 5px；整体 aria-hidden，不进链接文字。 */
export function MemberStack({
	members,
	size = 18,
}: {
	members: readonly RoomMember[];
	size?: number;
}): ReactNode {
	const shown = members.filter((m) => m.active).slice(0, 3);
	return (
		<span
			aria-hidden
			data-testid="room-member-stack"
			className="flex shrink-0 items-center"
			style={{ width: size + (shown.length - 1) * (size - 5) }}
		>
			{shown.map((m, i) => (
				<span
					key={m.botId}
					className="inline-flex rounded-full"
					style={{ marginLeft: i === 0 ? 0 : -5, zIndex: shown.length - i }}
				>
					<AssistantAvatar botId={m.botId} size={size} shape="circle" />
				</span>
			))}
		</span>
	);
}
