/**
 * 全局助手（某个 Bot，缺省主 Bot）的小图形：设置了头像时是圆形头像，否则是 sparkle 图标（不跟随 Agent 身份）。
 * 助手页页头与「助手」分区侧栏的主线行共用。
 */
import type { ReactNode } from "react";
import { useBotIdentity } from "../../api/identity-queries";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";

export function AssistantMark({
	size,
	botId = PRIMARY_BOT_ID,
}: {
	size: number;
	botId?: string;
}): ReactNode {
	const { avatar } = useBotIdentity(botId);
	return avatar.avatarIcon || avatar.avatarImage || avatar.avatarCharacter ? (
		<AssistantAvatar size={size} shape="circle" botId={botId} />
	) : (
		<Icon
			name="sparkle"
			size={16}
			aria-hidden
			className="shrink-0 text-faint"
		/>
	);
}
