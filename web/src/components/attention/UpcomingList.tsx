/**
 * 「接下来」列表（M48）：收件箱末尾的「接下来」「在等的事件」两节与 Bot 主线右栏的「预定任务」卡共用，只靠 props 工作。
 * 按种类分组、组间顺序固定：定时（按 `nextRunAt`，「明天 9:00」）→ 在等的事件（GitHub 触发，「等 owner/repo 有新 PR」
 * + 上次运行与次数）→ 研究话题（只属于主 Bot）。两种时间语义（到点 / 等事件）不混排：组内保持服务端顺序。
 * - 点定时打开 `ScheduleDialog`（主线提醒与线程内定时按线程，其余按「每次新建线程」）；点触发到项目设置的 GitHub 页；
 *   点研究话题打开 `FollowUpsDialog`。
 * - `botId` 只列这个 Bot 的；`showBot` 在行里写 Bot 头像与名字（收件箱跨 Bot 时开）。收件箱用自己的分节标题，把定时与话题、
 *   触发分到两节，各传一份 `items`。
 * - 列表本身不带外框：调用方传样式（`className`）。
 * - 末尾是「建议」（M49 巡视，`kind: suggestion`，见 `SuggestionList.tsx`），接在同一个列表末尾；右栏不传建议（它们在「需要你」里）。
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
import { IconTile, SIDE_ROW, SideText } from "../assistant/side-parts";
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
	/** 列表（`ul`）的样式 */
	className?: string;
	/** `side`：Bot 主线右栏的行规格（图标块、同一行高，见 `side-parts`）；默认是收件箱的面板行 */
	variant?: "panel" | "side";
}

const KIND_ICON: Record<AttentionUpcoming["kind"], IconName> = {
	schedule: "clock",
	trigger: "github",
	topic: "search",
	suggestion: "lightbulb",
};

/** 行的样式：图标列 + 两行文字 + 行尾时间；焦点环向内画。 */
const ROW =
	"flex w-full min-w-0 items-start gap-2.5 px-3 py-2 text-left transition-colors duration-150 hover:bg-hover";

export function UpcomingList({
	items,
	now,
	botId,
	showBot = false,
	className = "",
	variant = "panel",
}: UpcomingListProps): ReactNode {
	const rowClass = variant === "side" ? SIDE_ROW : ROW;
	const [dialog, setDialog] = useState<
		{ kind: "schedule"; item: AttentionUpcoming } | { kind: "topics" } | null
	>(null);
	const { rows, suggestions } = useMemo(() => {
		const mine = botId ? items.filter((u) => u.botId === botId) : items;
		return {
			rows: UPCOMING_ORDER.flatMap((kind) =>
				mine.filter((u) => u.kind === kind),
			),
			suggestions: mine.filter((u) => u.kind === "suggestion"),
		};
	}, [items, botId]);
	if (rows.length === 0 && suggestions.length === 0 && !dialog) return null;
	const row = (u: AttentionUpcoming) => (
		<li key={`${u.kind}:${u.id}`}>
			{u.kind === "trigger" ? (
				<Link
					to={`/projects/${encodeURIComponent(u.projectId ?? "")}/settings/github`}
					data-upcoming={u.kind}
					className={rowClass}
				>
					<UpcomingRow item={u} now={now} showBot={showBot} variant={variant} />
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
					<UpcomingRow item={u} now={now} showBot={showBot} variant={variant} />
				</button>
			)}
		</li>
	);
	return (
		<>
			<ul data-upcoming-list="" className={`m-0 list-none p-0 ${className}`}>
				{rows.map(row)}
				{suggestions.length > 0 && (
					<SuggestionGroup items={suggestions} now={now} showBot={showBot} />
				)}
			</ul>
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
	variant,
}: {
	item: AttentionUpcoming;
	now: number;
	showBot: boolean;
	variant: "panel" | "side";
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
	if (variant === "side")
		return (
			<>
				<IconTile icon={KIND_ICON[u.kind]} />
				<SideText
					title={main}
					sub={notes.join(" · ")}
					when={
						u.nextRunAt !== undefined
							? formatUpcoming(u.nextRunAt, now)
							: undefined
					}
				/>
			</>
		);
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
