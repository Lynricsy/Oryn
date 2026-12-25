/**
 * Bot 主线右栏「现场」（M48 S5，照 Muse 的侧栏重做成一条时间线）：只读聚合，作答与编辑走各自原有的接口。
 * - 页头：「N 件等你」（为 0 不显示）与「N 个在跑」（点它让侧栏展开这个 Bot 的「它派出的」并滚入视野，`revealBotWorkers`）
 *   两枚小胶囊；右侧是它的电脑（图标 + 状态点，只读、不唤醒，点开电脑页）与「…」菜单（备忘、新建提醒、新建事项、主 Bot 的
 *   管理跟进、已暂停的提醒）。
 * - 需要你（`BotSideNeeds`）：待答卡与巡视建议，每条一行；一条都没有时不显示。
 * - 预定任务（`BotSideSchedule`）：可折叠的卡。
 * - 进行中（`WorkItemsSection`）：在做的事项每件两行以内；对某件在做事项的建议（链接 `/items/N`）挂在那一行上，不在「需要你」里。
 * - 时间线（`BotTimeline`）：它做过什么，从已加载的主线转录派生；点一条跳到主线里对应的位置（窄屏先切回「聊天」，`onShowChat`）。
 * - 全部为空时只有一行空状态。
 * `column`：与聊天并排（expanded 右列、双段右段）。页头带右侧自绘窗口按钮（这一列是最右侧表面，聊天纸面
 * `edgeRight={false}` 时不画），下面自己滚动；否则（窄屏「现场」标签）页头与内容一起由调用方滚动。
 */

import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useAttention } from "../../api/attention-queries";
import { useBotComputer } from "../../api/bot-queries";
import { useLiveOrbs } from "../../api/queries";
import { useBotRecap } from "../../api/recap-queries";
import { useSchedules } from "../../api/schedule-queries";
import { useWorkItems } from "../../api/workitem-queries";
import {
	type AttentionUpcoming,
	type AttentionWaiting,
	botCards,
} from "../../lib/attention";
import { revealBotWorkers } from "../../lib/bot-workers";
import {
	botComputerPath,
	botSettingsPath,
	PRIMARY_BOT_ID,
} from "../../lib/bots";
import { RECAP_ANCHOR } from "../../lib/recap";
import { useKeptDraft } from "../../state/kept-drafts";
import { SuggestionDialog } from "../attention/SuggestionList";
import { useNow } from "../layout/pane-parts";
import { useChromeSides, WindowControls } from "../layout/WindowControls";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { revealInProcess } from "../transcript/process-view";
import type { RevealTarget } from "../transcript/reveal";
import { StatusDot, type Tone } from "../ui/data";
import { Icon } from "../ui/icons";
import { IconButton, Menu, type MenuItem } from "../ui/primitives";
import { LoadError } from "../ui/QueryState";
import { useOpenWorkItem } from "../workitems/item-link";
import { WorkItemCreateDialog } from "../workitems/WorkItemCreateDialog";
import { WorkItemsSection } from "../workitems/WorkItemsSection";
import { BotNotesDialog } from "./BotNotesDialog";
import { BotSideNeeds, useHandled } from "./BotSideNeeds";
import { BotSideSchedule } from "./BotSideSchedule";
import { BotTimeline, useBotTimeline } from "./BotTimeline";
import { type ComputerLine, computerLine } from "./computer-line";
import { FollowUpsDialog } from "./FollowUpsDialog";
import { RemindersDialog } from "./RemindersDialog";

/** 挂在对话输入坞里的待答卡种类（主线自己的这几种在并排时已经在左边）。 */
const IN_DOCK: Partial<Record<AttentionWaiting["kind"], true>> = {
	confirm: true,
	gate: true,
	ask: true,
};

const LINE_TONE: Record<ComputerLine, { tone: Tone; pulse?: boolean }> = {
	unused: { tone: "neutral" },
	none: { tone: "neutral" },
	gone: { tone: "neutral" },
	recording: { tone: "err", pulse: true },
	ask: { tone: "accent", pulse: true },
	user: { tone: "accent" },
	busy: { tone: "ok", pulse: true },
	idle: { tone: "ok" },
	asleep: { tone: "neutral" },
	starting: { tone: "warn" },
	failed: { tone: "err" },
};

const ITEM_LINK = /^\/items\/(\d+)$/;

/** 页头的两枚胶囊：同一规格，等你用强调色、在跑用中性色加小绿点。 */
const PILL =
	"inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full px-2.5 font-medium text-xs tabular-nums";

/** 它的电脑：图标 + 状态点，点开电脑页（只读、不唤醒）。 */
function ComputerButton({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const status = useBotComputer(botId);
	const orbs = useLiveOrbs();
	const computer = status.data;
	const orbId = computer?.orbId;
	const orb = orbId ? orbs.find((o) => o.id === orbId) : undefined;
	const line = computer ? computerLine(computer, orb) : null;
	const state = line
		? t(`botSide.computerState.${line}`) +
			(computer?.shared && line !== "unused" ? ` · ${t("botSide.shared")}` : "")
		: status.isError
			? t("botSide.computerError")
			: "";
	const label = state
		? t("botSide.computerLabel", { state })
		: t("botSide.computer");
	return (
		<Link
			to={botComputerPath(botId)}
			data-testid="bot-side-computer"
			data-line={line ?? undefined}
			aria-label={label}
			title={label}
			className="relative inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[9px] text-muted transition-colors duration-150 hover:bg-hover hover:text-fg"
		>
			<Icon name="laptop" size={16} aria-hidden />
			{line && (
				<span className="absolute right-1 bottom-1.5 inline-flex rounded-full ring-2 ring-panel">
					<StatusDot {...LINE_TONE[line]} />
				</span>
			)}
		</Link>
	);
}

/** 页头：胶囊 + 电脑 + 「…」菜单（+ 并排时的窗口按钮）。 */
function SideHeader({
	botId,
	waiting,
	running,
	column,
	menu,
	onClose,
}: {
	botId: string;
	waiting: number;
	running: number;
	column: boolean;
	menu: MenuItem[];
	onClose?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const chromeRight = useChromeSides().right !== null;
	return (
		<div
			data-window-drag={column ? "" : undefined}
			className={`flex shrink-0 items-center gap-1.5 ${column ? "h-12 pr-2 pl-4" : "h-10 px-2"}`}
		>
			<div
				data-testid="bot-side-summary"
				className="flex min-w-0 flex-1 items-center gap-1.5"
			>
				{column && (
					<h2 className="m-0 mr-1 shrink-0 font-semibold text-fg text-sm">
						{t("botSide.label")}
					</h2>
				)}
				{waiting > 0 && (
					<span
						data-testid="bot-side-waiting-count"
						className={`${PILL} bg-accent-soft text-accent-ink`}
					>
						{t("attention.entry", { count: waiting })}
					</span>
				)}
				{running > 0 && (
					<button
						type="button"
						data-testid="bot-side-running"
						title={t("botSide.revealWorkers")}
						className={`${PILL} bg-inset text-muted transition-colors duration-150 hover:bg-hover hover:text-fg`}
						onClick={() => revealBotWorkers(botId)}
					>
						<StatusDot tone="ok" pulse />
						{t("botSide.running", { count: running })}
					</button>
				)}
			</div>
			<ComputerButton botId={botId} />
			<Menu
				items={menu}
				trigger={(p) => (
					<IconButton icon="more" label={t("botSide.more")} {...p} />
				)}
			/>
			{/* 有右侧自绘窗口按钮时不放关闭（同线程页右栏），从页头的「现场」钮收起 */}
			{onClose && !chromeRight && (
				<IconButton
					icon="close"
					size={14}
					label={t("common.close")}
					onClick={onClose}
				/>
			)}
			{column && <WindowControls side="right" className="-mr-1" />}
		</div>
	);
}

type SideDialog =
	| "notes"
	| "newReminder"
	| "reminders"
	| "followUps"
	| "newItem"
	| null;

export function BotSide({
	botId,
	threadId,
	column = false,
	onShowChat,
	onClose,
}: {
	botId: string;
	/** 这个 Bot 的主线（「新建提醒」的目标、时间线的来源） */
	threadId: string;
	column?: boolean;
	/** 时间线跳到主线之前先把聊天露出来（窄屏「现场」标签切回「聊天」） */
	onShowChat?: () => void;
	/** 收起这一列；双段视口常驻，不给 */
	onClose?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const attention = useAttention(botId);
	const reminders = useSchedules({ thread: threadId });
	const openItems = useWorkItems(botId, "open");
	const closedItems = useWorkItems(botId, "closed");
	const openItem = useOpenWorkItem();
	const timeline = useBotTimeline(threadId);
	const recap = useBotRecap(botId);
	const [dialog, setDialog] = useState<SideDialog>(null);
	const [suggestion, setSuggestion] = useState<AttentionUpcoming | null>(null);
	// 备忘的草稿放在这里：关掉对话框、收起右栏都不丢
	const [notesDraft, setNotesDraft] = useKeptDraft<string | null>(
		`bot-notes:${botId}`,
		null,
	);
	const waiting = attention.data?.waiting;
	// 并排时（`column`）主线自己的待答卡已经在左边的输入坞里：不在旁边重复成行，只给一行数量
	const { cards, inDock, workersWaiting } = useMemo(() => {
		const bot = botCards(waiting ?? []);
		const docked = (w: AttentionWaiting) =>
			column && w.threadId === threadId && IN_DOCK[w.kind] === true;
		return {
			cards: bot.filter((w) => !docked(w)),
			inDock: bot.filter(docked).length,
			workersWaiting: (waiting?.length ?? 0) - bot.length,
		};
	}, [waiting, column, threadId]);
	const running = attention.data?.running[botId] ?? 0;
	const upcoming = attention.data?.upcoming;
	const { scheduled, suggestions, suggestionIds } = useMemo(() => {
		const mine = (upcoming ?? []).filter((u) => u.botId === botId);
		const sug = mine.filter((u) => u.kind === "suggestion");
		return {
			scheduled: mine.filter((u) => u.kind !== "suggestion"),
			suggestions: sug,
			suggestionIds: sug.map((s) => s.id),
		};
	}, [upcoming, botId]);
	const [handled, markHandled] = useHandled(suggestionIds);
	// 对在做事项的建议挂到那一行上；其余在「需要你」里
	const { loose, byItem } = useMemo(() => {
		const active = new Set(
			(openItems.data?.items ?? [])
				.filter((it) => it.status === "working" || it.status === "waiting")
				.map((it) => it.number),
		);
		const byItem = new Map<number, () => void>();
		const loose: AttentionUpcoming[] = [];
		for (const s of suggestions) {
			if (handled.has(s.id)) continue;
			const n = Number(ITEM_LINK.exec(s.link ?? "")?.[1] ?? 0);
			if (active.has(n) && !byItem.has(n))
				byItem.set(n, () => setSuggestion(s));
			else loose.push(s);
		}
		return { loose, byItem };
	}, [suggestions, handled, openItems.data]);
	const primary = botId === PRIMARY_BOT_ID;
	const paused = (reminders.data?.schedules ?? []).filter(
		(s) => !s.enabled,
	).length;
	const menu: MenuItem[] = [
		{
			key: "notes",
			icon: "fileText",
			label: t("mainline.notes.title"),
			onSelect: () => setDialog("notes"),
		},
		{
			key: "reminder",
			icon: "clock",
			label: t("mainline.reminders.new"),
			onSelect: () => setDialog("newReminder"),
		},
		{
			key: "item",
			icon: "target",
			label: t("workItems.newLong"),
			onSelect: () => setDialog("newItem"),
		},
		...(primary
			? [
					{
						key: "followUps",
						icon: "search",
						label: t("botSide.manageFollowUps"),
						onSelect: () => setDialog("followUps"),
					} satisfies MenuItem,
				]
			: []),
		...(paused > 0
			? [
					{
						key: "paused",
						icon: "pause",
						label: t("botSide.pausedReminders", { count: paused }),
						onSelect: () => setDialog("reminders"),
					} satisfies MenuItem,
				]
			: []),
	];
	// 时间线定位的是一个回合：一律落到「查看过程」里
	const jump = (target: RevealTarget) => {
		onShowChat?.();
		void revealInProcess(threadId, target);
	};
	const needs = cards.length + inDock + workersWaiting + loose.length;
	const items =
		(openItems.data?.items.length ?? 0) + (closedItems.data?.items.length ?? 0);
	// 都读到了、什么都没有：只给一行空状态
	const empty =
		attention.data !== undefined &&
		openItems.data !== undefined &&
		closedItems.data !== undefined &&
		reminders.data !== undefined &&
		recap.data !== undefined &&
		needs === 0 &&
		scheduled.length === 0 &&
		!recap.data.enabled &&
		paused === 0 &&
		items === 0 &&
		timeline.entries.length === 0;
	const body = (
		<div className="flex flex-col gap-6">
			{(attention.error || reminders.error || recap.error) && (
				<div className="flex flex-col gap-2 px-2">
					<LoadError query={attention} />
					<LoadError query={reminders} />
					<LoadError query={recap} />
				</div>
			)}
			<BotSideNeeds
				botId={botId}
				now={now}
				cards={cards}
				inDock={inDock}
				workersWaiting={workersWaiting}
				suggestions={loose}
				onSuggestion={setSuggestion}
				onSuggestionHandled={markHandled}
			/>
			<BotSideSchedule
				items={scheduled}
				recap={
					recap.data?.enabled
						? {
								...(recap.data.nextAt !== undefined
									? { nextAt: recap.data.nextAt }
									: {}),
								href: `${botSettingsPath(botId)}#${RECAP_ANCHOR}`,
							}
						: undefined
				}
				paused={paused}
				now={now}
				primary={primary}
				onNewReminder={() => setDialog("newReminder")}
				onFollowUps={() => setDialog("followUps")}
				onPaused={() => setDialog("reminders")}
			/>
			<WorkItemsSection
				botId={botId}
				now={now}
				waiting={waiting ?? []}
				suggestions={byItem}
			/>
			<BotTimeline
				entries={timeline.entries}
				earlier={timeline.earlier}
				now={now}
				onJump={jump}
			/>
			{empty && (
				<p
					data-testid="bot-side-empty"
					className="m-0 px-2 py-6 text-center text-faint text-xs"
				>
					{t("botSide.empty")}
				</p>
			)}
		</div>
	);
	const header = (
		<SideHeader
			botId={botId}
			waiting={waiting?.length ?? 0}
			running={running}
			column={column}
			menu={menu}
			onClose={onClose}
		/>
	);
	return (
		<>
			{/* 两种布局同一棵树：换布局时里面写到一半的内容不重建 */}
			<div
				className={
					column ? "flex h-full min-h-0 flex-col" : "flex flex-col gap-2"
				}
			>
				{header}
				<div
					className={
						column ? "min-h-0 flex-1 overflow-y-auto px-2 pb-3" : undefined
					}
				>
					{body}
				</div>
			</div>
			{dialog === "notes" && (
				<BotNotesDialog
					botId={botId}
					draft={notesDraft}
					onDraft={setNotesDraft}
					onClose={() => setDialog(null)}
				/>
			)}
			{dialog === "newReminder" && (
				<ScheduleDialog
					target={{ mode: "thread", threadId }}
					onClose={() => setDialog(null)}
				/>
			)}
			{dialog === "reminders" && (
				<RemindersDialog threadId={threadId} onClose={() => setDialog(null)} />
			)}
			{dialog === "followUps" && (
				<FollowUpsDialog onClose={() => setDialog(null)} />
			)}
			{dialog === "newItem" && (
				<WorkItemCreateDialog
					botId={botId}
					onClose={() => setDialog(null)}
					onCreated={(it) => {
						setDialog(null);
						openItem(it.number);
					}}
				/>
			)}
			{suggestion && (
				<SuggestionDialog
					item={suggestion}
					onClose={() => setSuggestion(null)}
					onHandled={() => markHandled(suggestion.id)}
				/>
			)}
		</>
	);
}
