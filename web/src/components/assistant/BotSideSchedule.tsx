/**
 * Bot 主线右栏的「预定任务」卡：收起时一行「N 项预定任务」+ 最近一次的名字与时间；展开列出定时、在等的事件、主线提醒、
 * 跟进话题（`UpcomingList`，点行打开各自的对话框）与「N 个提醒已暂停」，卡底是「新建提醒」「管理跟进」（只属于主 Bot）两个
 * 次要入口。什么都没有时整张卡不显示（新建提醒在右栏页头的「…」菜单里）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { type AttentionUpcoming, formatUpcoming } from "../../lib/attention";
import { UpcomingList } from "../attention/UpcomingList";
import { Icon } from "../ui/icons";
import { SIDE_ROW, SideIcon, SideText } from "./side-parts";

/** 卡底的次要入口。 */
const FOOT =
	"inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg";

export function BotSideSchedule({
	items,
	paused,
	now,
	primary,
	onNewReminder,
	onFollowUps,
	onPaused,
}: {
	/** 这个 Bot 的定时、在等的事件与跟进话题（不含建议） */
	items: readonly AttentionUpcoming[];
	/** 主线上已暂停的提醒数 */
	paused: number;
	now: number;
	/** 主 Bot：卡底有「管理跟进」 */
	primary: boolean;
	onNewReminder: () => void;
	onFollowUps: () => void;
	onPaused: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	if (items.length === 0 && paused === 0) return null;
	// 最近一次：到点最早的定时；没有定时时取第一项（在等的事件、跟进没有到点时间）
	let next: AttentionUpcoming | undefined;
	for (const u of items)
		if (
			u.nextRunAt !== undefined &&
			(next?.nextRunAt === undefined || u.nextRunAt < next.nextRunAt)
		)
			next = u;
	next ??= items[0];
	const label =
		items.length > 0
			? t("botSide.scheduled", { count: items.length })
			: t("botSide.pausedReminders", { count: paused });
	return (
		<section
			data-testid="bot-side-schedule"
			className="flex flex-col overflow-hidden rounded-lg border border-border/70 bg-inset/40"
		>
			<button
				type="button"
				aria-expanded={open}
				className={`${SIDE_ROW} rounded-none py-2`}
				onClick={() => setOpen(!open)}
			>
				<SideIcon>
					<Icon name="clock" size={14} aria-hidden />
				</SideIcon>
				{open || !next ? (
					<span className="min-w-0 flex-1 truncate font-medium text-[13px] text-fg leading-5">
						{label}
					</span>
				) : (
					<SideText
						title={next.name.trim() || t("attention.schedules")}
						sub={label}
						when={
							next.nextRunAt !== undefined
								? formatUpcoming(next.nextRunAt, now)
								: undefined
						}
					/>
				)}
				<Icon
					name={open ? "chevronDown" : "chevronRight"}
					size={12}
					aria-hidden
					className="mt-1 shrink-0 text-faint"
				/>
			</button>
			{open && (
				<div className="flex flex-col border-border/60 border-t pb-1">
					<UpcomingList items={items} now={now} />
					{paused > 0 && (
						<button
							type="button"
							data-testid="bot-side-paused-reminders"
							className={`${SIDE_ROW} rounded-none text-muted text-xs hover:text-fg`}
							onClick={onPaused}
						>
							<SideIcon>
								<Icon name="pause" size={13} aria-hidden />
							</SideIcon>
							<span className="min-w-0 truncate leading-5">
								{t("botSide.pausedReminders", { count: paused })}
							</span>
						</button>
					)}
					<div className="flex flex-wrap items-center gap-1 px-1.5 pt-1">
						<button type="button" className={FOOT} onClick={onNewReminder}>
							<Icon name="plus" size={12} aria-hidden />
							{t("mainline.reminders.new")}
						</button>
						{primary && (
							<button type="button" className={FOOT} onClick={onFollowUps}>
								<Icon name="search" size={12} aria-hidden />
								{t("botSide.manageFollowUps")}
							</button>
						)}
					</div>
				</div>
			)}
		</section>
	);
}
