/**
 * 「接下来」列表（M48）：收件箱末尾的「接下来」「在等的事件」两节与 Bot 主线右栏共用，只靠 props 工作。
 * 按种类分组、组间顺序固定：定时（按 `nextRunAt`，「明天 9:00」）→ 在等的事件（GitHub 触发，「等 owner/repo 有新 PR」
 * + 上次运行与次数）→ 研究话题（只属于主 Bot）。两种时间语义（到点 / 等事件）不混排：组内保持服务端顺序。
 * - 点定时打开 `ScheduleDialog`（主线提醒与线程内定时按线程，其余按「每次新建线程」）；点触发到项目设置的 GitHub 页；
 *   点研究话题（或组标题的「管理」）打开 `FollowUpsDialog`。
 * - `botId` 只列这个 Bot 的；`showBot` 在行里写 Bot 头像与名字（收件箱跨 Bot 时开）；`subheads` 每组前加小标题（右栏用；
 *   收件箱用自己的分节标题，把定时与话题、触发分到两节，各传一份 `items`）；`topics` 让「跟进」组总在（主 Bot 的右栏：
 *   没有话题时组里一行「还没有跟进」，标题的「管理」照常，跟进只有这一个入口）。
 * - 列表本身不带外框：收件箱传面板样式（`className`），右栏直接铺在纸面上（行是纸面上的圆角行）。
 * - 末尾是「建议」组（M49 巡视，`kind: suggestion`，见 `SuggestionList.tsx`）：带小标题时自成一组，收件箱里接在同一个列表末尾。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useProjects } from "../../api/queries";
import {
	type AttentionUpcoming,
	formatUpcoming,
	UPCOMING_ORDER,
} from "../../lib/attention";
import { formatRelative } from "../../lib/format";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { FollowUpsDialog } from "../assistant/FollowUpsDialog";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { SuggestionGroup } from "./SuggestionList";

export interface UpcomingListProps {
	items: readonly AttentionUpcoming[];
	/** 相对时间的基准（调用方的分钟钟） */
	now: number;
	/** 只列这个 Bot 的；省略 = 全部 */
	botId?: string;
	/** 行里写 Bot 头像与名字（跨 Bot 时） */
	showBot?: boolean;
	/** 每组前加小标题（定时 / 在等的事件 / 跟进） */
	subheads?: boolean;
	/** 有小标题时总显示「跟进」组（空时也给「管理」） */
	topics?: boolean;
	/** 列表（`ul`）的样式 */
	className?: string;
}

const KIND_ICON: Record<AttentionUpcoming["kind"], IconName> = {
	schedule: "clock",
	trigger: "github",
	topic: "search",
	suggestion: "lightbulb",
};

const SUBHEAD = {
	schedule: "attention.schedules",
	trigger: "attention.events",
	topic: "attention.followUps",
	suggestion: "proactive.suggestion.group",
} as const;

/** 行的样式：图标列 + 两行文字 + 行尾时间；焦点环向内画。 */
const ROW =
	"flex w-full min-w-0 items-start gap-2.5 px-3 py-2 text-left transition-colors duration-150 hover:bg-hover";

export function UpcomingList({
	items,
	now,
	botId,
	showBot = false,
	subheads = false,
	topics = false,
	className = "",
}: UpcomingListProps): ReactNode {
	const { t } = useTranslation();
	const [dialog, setDialog] = useState<
		{ kind: "schedule"; item: AttentionUpcoming } | { kind: "topics" } | null
	>(null);
	const { groups, suggestions } = useMemo(() => {
		const mine = botId ? items.filter((u) => u.botId === botId) : items;
		return {
			groups: UPCOMING_ORDER.map((kind) => ({
				kind,
				items: mine.filter((u) => u.kind === kind),
			})).filter(
				(g) => g.items.length > 0 || (subheads && topics && g.kind === "topic"),
			),
			suggestions: mine.filter((u) => u.kind === "suggestion"),
		};
	}, [items, botId, subheads, topics]);
	if (groups.length === 0 && suggestions.length === 0 && !dialog) return null;
	const suggestionRows = suggestions.length > 0 && (
		<SuggestionGroup items={suggestions} now={now} showBot={showBot} />
	);
	const rowClass = subheads ? `${ROW} rounded-md` : ROW;
	const row = (u: AttentionUpcoming) => (
		<li key={`${u.kind}:${u.id}`}>
			{u.kind === "trigger" ? (
				<Link
					to={`/projects/${encodeURIComponent(u.projectId ?? "")}/settings/github`}
					data-upcoming={u.kind}
					className={rowClass}
				>
					<UpcomingRow item={u} now={now} showBot={showBot} />
				</Link>
			) : (
				<button
					type="button"
					data-upcoming={u.kind}
					className={rowClass}
					onClick={() =>
						setDialog(
							u.kind === "schedule"
								? { kind: "schedule", item: u }
								: { kind: "topics" },
						)
					}
				>
					<UpcomingRow item={u} now={now} showBot={showBot} />
				</button>
			)}
		</li>
	);
	return (
		<>
			{subheads ? (
				<div
					data-upcoming-list=""
					className={`flex flex-col gap-3 ${className}`}
				>
					{groups.map((g) => (
						<section key={g.kind} data-upcoming-group={g.kind}>
							<h4 className="m-0 flex h-6 items-center gap-2 px-3 font-medium text-2xs text-faint">
								<span className="min-w-0 flex-1 truncate">
									{t(SUBHEAD[g.kind])}
								</span>
								{g.kind === "topic" && (
									<button
										type="button"
										className="shrink-0 rounded-md px-1.5 py-0.5 text-2xs text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
										onClick={() => setDialog({ kind: "topics" })}
									>
										{t("attention.manageFollowUps")}
									</button>
								)}
							</h4>
							{g.items.length > 0 ? (
								<ul className="m-0 flex list-none flex-col p-0">
									{g.items.map(row)}
								</ul>
							) : (
								<p className="m-0 px-3 py-1 text-faint text-xs">
									{t("mainline.followUps.empty")}
								</p>
							)}
						</section>
					))}
					{suggestionRows && (
						<section data-upcoming-group="suggestion">
							<h4 className="m-0 flex h-6 items-center gap-2 px-3 font-medium text-2xs text-faint">
								<span className="min-w-0 flex-1 truncate">
									{t(SUBHEAD.suggestion)}
								</span>
							</h4>
							<ul className="m-0 flex list-none flex-col p-0">
								{suggestionRows}
							</ul>
						</section>
					)}
				</div>
			) : (
				<ul data-upcoming-list="" className={`m-0 list-none p-0 ${className}`}>
					{groups.flatMap((g) => g.items.map(row))}
					{suggestionRows}
				</ul>
			)}
			{dialog?.kind === "schedule" && (
				<ScheduleDialog
					scheduleId={dialog.item.id}
					target={
						dialog.item.threadId
							? { mode: "thread", threadId: dialog.item.threadId }
							: { mode: "new_thread" }
					}
					onClose={() => setDialog(null)}
				/>
			)}
			{dialog?.kind === "topics" && (
				<FollowUpsDialog onClose={() => setDialog(null)} />
			)}
		</>
	);
}

/** 行内容：图标 + 主文（名字 / 等什么事件）+ 说明行（Bot、触发的名字与上次运行）+ 行尾时间。 */
function UpcomingRow({
	item: u,
	now,
	showBot,
}: {
	item: AttentionUpcoming;
	now: number;
	showBot: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const botName = useBotName(u.botId, showBot);
	const thread = useIndex((s) =>
		u.threadId ? s.threads[u.threadId] : undefined,
	);
	const projects = useProjects();
	let main = u.name.trim();
	const notes: string[] = [];
	if (u.kind === "schedule" && !main)
		main = thread
			? parseTitleCard(thread.title).text || t("thread.untitled")
			: t("attention.schedules");
	if (u.kind === "trigger") {
		const repo =
			u.repo ??
			projects.data?.projects.find((p) => p.id === u.projectId)?.name ??
			t("attention.someRepo");
		main = u.event
			? t(`attention.trigger.${u.event}`, { repo, label: u.label ?? "" })
			: u.name;
		if (u.name.trim() && u.event) notes.push(u.name.trim());
		notes.push(
			u.lastRunAt !== undefined
				? t("attention.lastRun", { when: formatRelative(u.lastRunAt, now) })
				: t("attention.neverRun"),
		);
		if (u.runCount) notes.push(t("attention.runs", { count: u.runCount }));
	}
	return (
		<>
			<span className="mt-px grid h-5 w-5 shrink-0 place-items-center">
				<Icon
					name={KIND_ICON[u.kind]}
					size={14}
					aria-hidden
					className="text-faint"
				/>
			</span>
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="flex min-w-0 items-baseline gap-2">
					<span className="min-w-0 flex-1 truncate text-fg text-sm">
						{main}
					</span>
					{u.nextRunAt !== undefined && (
						<span
							data-upcoming-when=""
							className="shrink-0 text-2xs text-muted tabular-nums"
						>
							{formatUpcoming(u.nextRunAt, now)}
						</span>
					)}
				</span>
				{(showBot || notes.length > 0) && (
					<span className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
						{showBot && (
							<>
								<AssistantAvatar botId={u.botId} size={14} shape="circle" />
								<span className="min-w-0 max-w-[50%] shrink-0 truncate">
									{botName}
								</span>
							</>
						)}
						{notes.length > 0 && (
							<span className="min-w-0 truncate">
								{showBot && <span aria-hidden>· </span>}
								{notes.join(" · ")}
							</span>
						)}
					</span>
				)}
			</span>
		</>
	);
}
