/**
 * Bot 主线右栏的「预定任务」卡：卡头是「N 项预定任务」，次要行是最近一次的名字与时间（「Rust 2027 edition 的进展 · 今天 17:23」）；
 * 展开列出定时、在等的事件、跟进话题（`UpcomingList` 的右栏行规格，点行打开各自的对话框）与「N 个提醒已暂停」，卡底是
 * 「新建提醒」「管理跟进」（只属于主 Bot）两个次要入口。什么都没有时整张卡不显示（新建提醒在右栏页头的「…」菜单里）。
 * 卡的圆角 18px、内边距 6px，与里面 12px 圆角的行同心。
 * M54：每日回顾开着时算一项预定任务，展开后是「每日回顾」一行（行尾是下次到点），点了去 Bot 设置里的回顾卡；下次到点参与「最近一次」。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { type AttentionUpcoming, formatUpcoming } from "../../lib/attention";
import { UpcomingList } from "../attention/UpcomingList";
import { Icon } from "../ui/icons";
import { Chevron, IconTile, SIDE_ROW, SideText } from "./side-parts";

/** 卡底的次要入口。 */
const FOOT =
	"inline-flex h-7 items-center gap-1.5 rounded-xs px-2 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg";

export function BotSideSchedule({
	items,
	recap,
	paused,
	now,
	primary,
	onNewReminder,
	onFollowUps,
	onPaused,
}: {
	/** 这个 Bot 的定时、在等的事件与跟进话题（不含建议） */
	items: readonly AttentionUpcoming[];
	/** 每日回顾开着时：下次到点与设置卡的地址；关着时省略 */
	recap?: { nextAt?: number; href: string };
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
	const count = items.length + (recap ? 1 : 0);
	if (count === 0 && paused === 0) return null;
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
		count > 0
			? t("botSide.scheduled", { count })
			: t("botSide.pausedReminders", { count: paused });
	const recapFirst =
		recap?.nextAt !== undefined &&
		(next?.nextRunAt === undefined || recap.nextAt < next.nextRunAt);
	const soonest =
		recap && (recapFirst || !next)
			? { name: t("botSide.recap"), at: recap.nextAt }
			: next
				? {
						name: next.name.trim() || t("attention.schedules"),
						at: next.nextRunAt,
					}
				: undefined;
	const nextLine = soonest
		? [
				soonest.name,
				soonest.at !== undefined ? formatUpcoming(soonest.at, now) : "",
			]
				.filter(Boolean)
				.join(" · ")
		: undefined;
	return (
		<section
			data-testid="bot-side-schedule"
			className="flex flex-col rounded-lg bg-fg/[0.02] p-1.5 ring-1 ring-fg/[0.06] ring-inset"
		>
			<button
				type="button"
				aria-expanded={open}
				className={SIDE_ROW}
				onClick={() => setOpen(!open)}
			>
				<IconTile icon="clock" />
				<SideText title={label} sub={open ? undefined : nextLine} />
				<Chevron open={open} />
			</button>
			{open && (
				<div className="flex flex-col">
					{recap && (
						<Link
							to={recap.href}
							data-testid="bot-side-recap"
							className={SIDE_ROW}
						>
							<IconTile icon="newspaper" />
							<SideText
								title={t("botSide.recap")}
								when={
									recap.nextAt !== undefined
										? formatUpcoming(recap.nextAt, now)
										: undefined
								}
							/>
						</Link>
					)}
					<UpcomingList items={items} now={now} variant="side" />
					{paused > 0 && (
						<button
							type="button"
							data-testid="bot-side-paused-reminders"
							className={SIDE_ROW}
							onClick={onPaused}
						>
							<IconTile icon="pause" tone="faint" />
							<SideText
								title={t("botSide.pausedReminders", { count: paused })}
							/>
						</button>
					)}
					<div className="flex flex-wrap items-center gap-1 pt-1 pl-1">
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
