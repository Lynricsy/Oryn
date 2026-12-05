/**
 * 房间里的确认卡摘要（M46，`kind = card` 的帖）：动作 / 内容 / 理由 + 状态 +「去和 X 的私聊确认」。
 * 只读：房间里没有任何作答路径，卡本身在成员与主人的 1:1 托盘里（`botPath(botId)` 打开后托盘自动显示）。
 * 强调色只给「待你批准」的卡（状态签与链接）；其余状态中性，执行失败用错误色。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { RoomMessage } from "../../api/room-queries";
import { botPath } from "../../lib/bots";
import { Icon } from "../ui/icons";
import { isCardState } from "./room-model";

export function RoomCard({
	msg,
	botName,
}: {
	msg: RoomMessage;
	/** 出卡的成员的显示名 */
	botName: string;
}): ReactNode {
	const { t } = useTranslation();
	const card = msg.card;
	if (!card) return null;
	const pending = card.state === "pending";
	const label = isCardState(card.state)
		? t(`rooms.card.state.${card.state}`)
		: card.state;
	const tone = pending
		? "bg-accent-soft text-accent-ink"
		: card.state === "failed"
			? "border border-err/30 text-err"
			: "border border-border text-muted";
	const fields: [string, string | undefined][] = [
		[t("rooms.card.action"), card.action],
		[t("rooms.card.what"), card.what],
		[t("rooms.card.reason"), card.reason],
	];
	return (
		<section
			data-testid="room-card"
			data-state={card.state}
			aria-label={t("rooms.card.label", { name: botName })}
			className={`w-full max-w-xl rounded-md border bg-panel px-3.5 py-3 ${pending ? "border-border-strong" : "border-border"}`}
		>
			<div className="flex items-center gap-2">
				<Icon
					name="gatekeeper"
					size={14}
					aria-hidden
					className="shrink-0 text-faint"
				/>
				<span className="min-w-0 flex-1 truncate font-medium text-muted text-xs">
					{t("rooms.card.label", { name: botName })}
				</span>
				<span
					data-testid="room-card-state"
					className={`inline-flex h-5 shrink-0 items-center rounded-sm px-1.5 font-medium text-2xs ${tone}`}
				>
					{label}
				</span>
			</div>
			<dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
				{fields.map(
					([k, v]) =>
						v && (
							<div key={k} className="contents">
								<dt className="text-faint">{k}</dt>
								<dd className="min-w-0 break-words text-fg">{v}</dd>
							</div>
						),
				)}
			</dl>
			<div className="mt-2.5 flex flex-wrap items-center gap-x-3 gap-y-1">
				{msg.botId && (
					<Link
						to={botPath(msg.botId)}
						data-testid="room-card-open"
						className={`inline-flex items-center gap-1 font-medium text-xs underline-offset-2 hover:underline ${pending ? "text-accent-ink" : "text-muted"}`}
					>
						{t("rooms.card.open", { name: botName })}
						<Icon name="arrowUpRight" size={12} aria-hidden />
					</Link>
				)}
				<span className="text-2xs text-faint">{t("rooms.card.readOnly")}</span>
			</div>
		</section>
	);
}
