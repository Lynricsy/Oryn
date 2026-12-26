/**
 * 右侧栏的「定时」：这个 Bot 的定时、每日回顾、在等的事件与跟进话题，按今天 / 明天 / 以后 / 触发分组；点一行打开各自现有的
 * 对话框或设置页。已暂停的提醒收成一行。底部是新建提醒，主 Bot 另有管理跟进。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { type AttentionUpcoming, formatUpcoming } from "../../lib/attention";
import { UpcomingList } from "../attention/UpcomingList";
import {
	RAIL_BTN,
	RAIL_LINK,
	RAIL_ROW,
	RailEmpty,
	RailRow,
	RailRowText,
	RailSection,
	RailTile,
} from "../rail/parts";
import { Icon } from "../ui/icons";

const GROUPS = ["today", "tomorrow", "later", "events"] as const;
type Group = (typeof GROUPS)[number];

function dayStart(ts: number): number {
	const d = new Date(ts);
	d.setHours(0, 0, 0, 0);
	return d.getTime();
}

function groupOf(at: number | undefined, now: number): Group {
	if (at === undefined) return "events";
	const days = Math.round((dayStart(at) - dayStart(now)) / 86_400_000);
	return days <= 0 ? "today" : days === 1 ? "tomorrow" : "later";
}

export function RailSchedule({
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
	recap: { nextAt?: number; href: string } | undefined;
	/** 主线上已暂停的提醒数 */
	paused: number;
	now: number;
	/** 主 Bot 有「管理跟进」 */
	primary: boolean;
	onNewReminder: () => void;
	onFollowUps: () => void;
	onPaused: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const groups = useMemo(() => {
		const out = new Map<Group, AttentionUpcoming[]>();
		const sorted = [...items].sort(
			(a, b) =>
				(a.nextRunAt ?? Number.POSITIVE_INFINITY) -
					(b.nextRunAt ?? Number.POSITIVE_INFINITY) || 0,
		);
		for (const u of sorted) {
			const g = groupOf(u.nextRunAt, now);
			out.set(g, [...(out.get(g) ?? []), u]);
		}
		return out;
	}, [items, now]);
	const recapGroup = recap ? groupOf(recap.nextAt, now) : null;
	if (items.length === 0 && !recap && paused === 0)
		return (
			<RailEmpty
				testId="bot-side-schedule-empty"
				action={t("mainline.reminders.new")}
				onAction={onNewReminder}
			>
				{t("rail.schedule.empty")}
			</RailEmpty>
		);
	return (
		<div data-testid="bot-side-schedule">
			{GROUPS.filter((g) => groups.has(g) || recapGroup === g).map((g) => (
				<RailSection key={g} title={t(`rail.schedule.${g}`)}>
					{recap && recapGroup === g && (
						<Link
							to={recap.href}
							data-testid="bot-side-recap"
							className={`${RAIL_ROW} hover:bg-hover`}
						>
							<RailTile icon="newspaper" />
							<RailRowText
								title={t("botSide.recap")}
								when={
									recap.nextAt !== undefined
										? formatUpcoming(recap.nextAt, now)
										: undefined
								}
							/>
						</Link>
					)}
					<UpcomingList items={groups.get(g) ?? []} now={now} variant="side" />
				</RailSection>
			))}
			{paused > 0 && (
				<RailSection label={t("botSide.pausedReminders", { count: paused })}>
					<RailRow
						data-testid="bot-side-paused-reminders"
						pic={<RailTile icon="pause" tone="faint" />}
						title={t("botSide.pausedReminders", { count: paused })}
						more
						onClick={onPaused}
					/>
				</RailSection>
			)}
			<div className="flex items-center gap-2 px-4 pt-4">
				{primary && (
					<button type="button" className={RAIL_LINK} onClick={onFollowUps}>
						{t("botSide.manageFollowUps")}
					</button>
				)}
				<button
					type="button"
					className={`${RAIL_BTN} ml-auto`}
					onClick={onNewReminder}
				>
					<Icon name="plus" size={14} aria-hidden />
					{t("mainline.reminders.new")}
				</button>
			</div>
		</div>
	);
}
