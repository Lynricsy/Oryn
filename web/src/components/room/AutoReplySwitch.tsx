/** 成员的「自动回复」：没有点名时要不要考虑叫它。成员行与成员详情共用；存的时候先显示要改成的样子，失败退回并提示。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	type RoomMember,
	useSetRoomMemberAutoReply,
} from "../../api/room-queries";
import { showToast } from "../../state/toasts";
import { describeError, Toggle } from "../ui/primitives";

export function AutoReplySwitch({
	roomId,
	member,
	label,
}: {
	roomId: string;
	member: RoomMember;
	label: string;
}): ReactNode {
	const { t } = useTranslation();
	const { saving, mutate } = useSetRoomMemberAutoReply(
		roomId,
		member.botId,
		(e) =>
			showToast({
				tone: "err",
				text: `${t("rail.room.autoReplyFailed")} · ${describeError(e, t)}`,
			}),
	);
	return (
		<Toggle
			hideLabel
			label={label}
			checked={saving ?? member.autoReply}
			busy={saving !== undefined}
			onChange={(on) => mutate(on)}
		/>
	);
}
