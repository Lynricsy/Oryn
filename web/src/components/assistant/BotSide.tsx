/**
 * Bot 主线右栏「现场」（M48 S5，照 Space 页右列）：只读聚合，作答与编辑走各自原有的接口。自上而下：
 * - 摘要「N 件等你 · N 个在跑」：等你 = `useAttention(botId).waiting` 全部（含它派出、在等你 / 出错的线程）；
 *   在跑 = `running[botId]`，点它让侧栏展开这个 Bot 的「它派出的」并滚入视野（`revealBotWorkers`，compact 打开下沉侧栏）。
 * - 等你的：Bot 卡的紧凑卡（与收件箱同一个 `WaitingList`，不写 Bot 名）；派出的线程不成卡（侧栏有），只给一行数量。
 *   与聊天并排（`column`）时，主线自己挂在输入坞里的卡（确认 / 守门人 / 提问）不在旁边重复成卡，也只给一行数量。
 * - 它的电脑：一行状态（`computerLine`，只读、不唤醒），共享电脑写明「共享」，点开是电脑页。
 * - 事项（M49）：`WorkItemsSection`（在做的 / 计划的 / 已关闭的，点开事项对话框）。
 * - 接下来：`UpcomingList`（定时 → 在等的事件 → 主 Bot 的跟进，带小标题；主 Bot 的「跟进」组总在，「管理」打开
 *   `FollowUpsDialog`）；标题行「新建提醒」打开主线上的定时对话框；主线上有已暂停的提醒时一行入口打开 `RemindersDialog`。
 * - 备忘：贴底、可折叠（开合记在 localStorage），就地编辑 `main_notes`（上限同服务端；收起时只露前几行）；标题行「历史」
 *   打开 `NotesHistory`（M49：被覆盖前的旧版，可恢复）。
 * `column`：与聊天并排（expanded 右列、双段右段）。顶部一行是摘要 + 右侧自绘窗口按钮（这一列是最右侧表面，聊天纸面
 * `edgeRight={false}` 时不画），下面自己滚动；否则（窄屏「现场」标签）只给内容，滚动由调用方给。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useAttention } from "../../api/attention-queries";
import {
	NOTES_LIMIT,
	useBotComputer,
	useBotNotes,
	usePutBotNotes,
} from "../../api/bot-queries";
import { useLiveOrbs } from "../../api/queries";
import { useSchedules } from "../../api/schedule-queries";
import { type AttentionWaiting, botCards } from "../../lib/attention";
import { revealBotWorkers } from "../../lib/bot-workers";
import { botComputerPath, PRIMARY_BOT_ID } from "../../lib/bots";
import { UpcomingList } from "../attention/UpcomingList";
import { WaitingList } from "../attention/WaitingCard";
import { useNow } from "../layout/pane-parts";
import { WindowControls } from "../layout/WindowControls";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { StatusDot, type Tone } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, ErrorText, Spinner, TextArea } from "../ui/primitives";
import { WorkItemsSection } from "../workitems/WorkItemsSection";
import { type ComputerLine, computerLine } from "./computer-line";
import { NotesHistory } from "./NotesHistory";
import { RemindersDialog } from "./RemindersDialog";

const NOTES_OPEN_KEY = "oryn.botSide.notesOpen";

function readNotesOpen(): boolean {
	try {
		return globalThis.localStorage?.getItem(NOTES_OPEN_KEY) === "1";
	} catch {
		return false;
	}
}

function saveNotesOpen(open: boolean) {
	try {
		globalThis.localStorage?.setItem(NOTES_OPEN_KEY, open ? "1" : "0");
	} catch {
		// 隐私模式下 localStorage 不可用：只在本次会话生效
	}
}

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

/** 小节标题：与 Space 页右列同款，行内可带一个动作。 */
function SectionTitle({
	children,
	action,
}: {
	children: ReactNode;
	action?: ReactNode;
}): ReactNode {
	return (
		<h3 className="m-0 flex h-7 items-center gap-1.5 px-3 font-semibold text-muted text-xs">
			<span className="min-w-0 flex-1 truncate">{children}</span>
			{action}
		</h3>
	);
}

/** 「N 件等你 · N 个在跑」。 */
function Summary({
	waiting,
	running,
	botId,
}: {
	waiting: number;
	running: number;
	botId: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<p
			data-testid="bot-side-summary"
			className="m-0 flex min-w-0 items-center gap-1.5 text-xs"
		>
			<span
				className={waiting > 0 ? "font-medium text-accent-ink" : "text-muted"}
			>
				{t("attention.entry", { count: waiting })}
			</span>
			<span aria-hidden className="text-faint">
				·
			</span>
			{running > 0 ? (
				<button
					type="button"
					data-testid="bot-side-running"
					title={t("botSide.revealWorkers")}
					className="-mx-1 rounded-md px-1 py-0.5 text-muted transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={() => revealBotWorkers(botId)}
				>
					{t("botSide.running", { count: running })}
				</button>
			) : (
				<span className="text-muted">{t("botSide.running", { count: 0 })}</span>
			)}
		</p>
	);
}

/** 「它的电脑」一行：状态点 + 状态 +（共享）+ 箭头，点开电脑页。 */
function ComputerRow({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const status = useBotComputer(botId);
	const orbs = useLiveOrbs();
	const computer = status.data;
	const orbId = computer?.orbId;
	const orb = orbId ? orbs.find((o) => o.id === orbId) : undefined;
	const line = computer ? computerLine(computer, orb) : null;
	return (
		<section className="flex flex-col gap-0.5">
			<SectionTitle>{t("botSide.computer")}</SectionTitle>
			<Link
				to={botComputerPath(botId)}
				data-testid="bot-side-computer"
				data-line={line ?? undefined}
				className="flex min-w-0 items-center gap-2.5 rounded-md px-3 py-2 text-sm transition-colors duration-150 hover:bg-hover"
			>
				<span className="grid h-5 w-5 shrink-0 place-items-center">
					<Icon name="laptop" size={14} aria-hidden className="text-faint" />
				</span>
				{line ? (
					<>
						<StatusDot {...LINE_TONE[line]} />
						<span className="min-w-0 truncate text-fg">
							{t(`botSide.computerState.${line}`)}
						</span>
						{computer?.shared && line !== "unused" && (
							<span
								className="shrink-0 text-faint text-xs"
								title={t("botSide.sharedHint")}
							>
								· {t("botSide.shared")}
							</span>
						)}
					</>
				) : status.isError ? (
					<span className="min-w-0 truncate text-err text-xs">
						{t("botSide.computerError")}
					</span>
				) : (
					<Spinner size={12} />
				)}
				<span className="min-w-0 flex-1" />
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			</Link>
		</section>
	);
}

/** 备忘：标题行开合；收起时露前几行，展开时就地编辑（上限同服务端，超长不能保存）。 */
function NotesSection({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const notes = useBotNotes(botId);
	const put = usePutBotNotes(botId);
	const [open, setOpen] = useState(readNotesOpen);
	// null = 还没改动，显示服务端的版本
	const [draft, setDraft] = useState<string | null>(null);
	const saved = notes.data?.text ?? "";
	const text = draft ?? saved;
	const count = [...text].length;
	const over = count > NOTES_LIMIT;
	const dirty = draft !== null && draft !== saved;
	const toggle = () => {
		setOpen(!open);
		saveNotesOpen(!open);
	};
	return (
		<section data-testid="bot-side-notes" className="flex flex-col gap-1">
			<h3 className="m-0 flex h-7 items-center gap-1.5 px-3 font-semibold text-muted text-xs">
				<button
					type="button"
					aria-expanded={open}
					className="-mx-1 flex min-w-0 items-center gap-1 rounded-md px-1 py-0.5 transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={toggle}
				>
					<span className="truncate">{t("mainline.notes.title")}</span>
					<Icon
						name={open ? "chevronDown" : "chevronRight"}
						size={12}
						aria-hidden
						className="shrink-0 text-faint"
					/>
				</button>
				<span className="min-w-0 flex-1" />
				{dirty && !open && (
					<span className="shrink-0 font-normal text-faint">
						{t("botSide.notesUnsaved")}
					</span>
				)}
				{(notes.isFetching || put.isPending) && <Spinner size={12} />}
				<NotesHistory botId={botId} onRestored={() => setDraft(null)} />
			</h3>
			{!open ? (
				notes.isPending ? null : text.trim() ? (
					<button
						type="button"
						data-testid="bot-side-notes-preview"
						className="mx-0 line-clamp-3 whitespace-pre-wrap break-words rounded-md px-3 py-1 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover"
						onClick={toggle}
					>
						{text}
					</button>
				) : (
					<p className="m-0 px-3 py-1 text-faint text-xs">
						{t("botSide.notesEmpty")}
					</p>
				)
			) : (
				<div className="flex flex-col gap-2 px-1">
					<p className="m-0 px-2 text-faint text-xs">
						{t("mainline.notes.hint")}
					</p>
					{notes.isPending ? (
						<div className="flex justify-center py-3 text-muted">
							<Spinner size={14} />
						</div>
					) : notes.isError ? null : (
						<TextArea
							mono={false}
							rows={8}
							className="text-sm"
							aria-label={t("mainline.notes.title")}
							aria-invalid={over || undefined}
							value={text}
							onChange={(e) => setDraft(e.target.value)}
						/>
					)}
					<div className="flex flex-wrap items-center gap-2 text-xs">
						<span
							role={over ? "alert" : undefined}
							className="min-w-0 flex-1 text-err"
						>
							{over ? t("mainline.notes.tooLong", { limit: NOTES_LIMIT }) : ""}
						</span>
						<span
							data-testid="notes-count"
							className={`shrink-0 tabular-nums ${over ? "text-err" : "text-faint"}`}
						>
							{count} / {NOTES_LIMIT}
						</span>
						<Button
							size="sm"
							variant="primary"
							disabled={!dirty || over || put.isPending}
							onClick={() =>
								put.mutate(text, { onSuccess: () => setDraft(null) })
							}
						>
							{t("common.save")}
						</Button>
					</div>
					<ErrorText error={notes.error ?? put.error} />
				</div>
			)}
		</section>
	);
}

export function BotSide({
	botId,
	threadId,
	column = false,
}: {
	botId: string;
	/** 这个 Bot 的主线（「新建提醒」的目标） */
	threadId: string;
	column?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const attention = useAttention(botId);
	const reminders = useSchedules({ thread: threadId });
	const [dialog, setDialog] = useState<"newReminder" | "reminders" | null>(
		null,
	);
	const waiting = attention.data?.waiting;
	// 并排时（`column`）主线自己的待答卡已经在左边的输入坞里：不在旁边重复成卡，只给一行数量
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
	const upcoming = (attention.data?.upcoming ?? []).filter(
		(u) => u.botId === botId,
	);
	const primary = botId === PRIMARY_BOT_ID;
	const paused = (reminders.data?.schedules ?? []).filter(
		(s) => !s.enabled,
	).length;
	const summary = (
		<Summary waiting={waiting?.length ?? 0} running={running} botId={botId} />
	);
	const body = (
		<div className="flex min-h-full flex-1 flex-col gap-5">
			{!column && <div className="px-3">{summary}</div>}
			<section className="flex flex-col gap-1.5">
				<SectionTitle>{t("botSide.waiting")}</SectionTitle>
				{attention.isPending ? (
					<div className="px-3">
						<Spinner size={12} />
					</div>
				) : attention.isError ? (
					<div className="px-3">
						<ErrorText error={attention.error} />
					</div>
				) : !waiting?.length ? (
					<p
						data-testid="bot-side-waiting-empty"
						className="m-0 px-3 text-faint text-xs"
					>
						{t("botSide.noWaiting")}
					</p>
				) : (
					<>
						{cards.length > 0 && (
							<WaitingList
								items={cards}
								now={now}
								showBot={false}
								className="px-1"
							/>
						)}
						{inDock > 0 && (
							<p
								data-testid="bot-side-in-dock"
								className="m-0 flex items-center gap-2 px-3 py-1.5 text-muted text-xs"
							>
								<Icon
									name="back"
									size={12}
									aria-hidden
									className="shrink-0 text-faint"
								/>
								<span className="min-w-0 truncate">
									{t("botSide.inDock", { count: inDock })}
								</span>
							</p>
						)}
						{workersWaiting > 0 && (
							<button
								type="button"
								data-testid="bot-side-workers-waiting"
								className="flex items-center gap-2 rounded-md px-3 py-1.5 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
								onClick={() => revealBotWorkers(botId)}
							>
								<Icon
									name="fork"
									size={12}
									aria-hidden
									className="shrink-0 text-faint"
								/>
								<span className="min-w-0 truncate">
									{t("botSide.workersWaiting", { count: workersWaiting })}
								</span>
							</button>
						)}
					</>
				)}
			</section>
			<ComputerRow botId={botId} />
			<WorkItemsSection botId={botId} now={now} waiting={waiting ?? []} />
			<section data-testid="bot-side-upcoming" className="flex flex-col gap-1">
				<SectionTitle
					action={
						<Button
							size="sm"
							icon="plus"
							onClick={() => setDialog("newReminder")}
						>
							{t("mainline.reminders.new")}
						</Button>
					}
				>
					{t("attention.upcoming")}
				</SectionTitle>
				{upcoming.length === 0 && !primary && !attention.isPending && (
					<p className="m-0 px-3 text-faint text-xs">
						{t("botSide.noUpcoming")}
					</p>
				)}
				<UpcomingList
					items={upcoming}
					now={now}
					botId={botId}
					subheads
					topics={primary && attention.data !== undefined}
				/>
				{paused > 0 && (
					<button
						type="button"
						data-testid="bot-side-paused-reminders"
						className="flex items-center gap-2 rounded-md px-3 py-1.5 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
						onClick={() => setDialog("reminders")}
					>
						<Icon
							name="pause"
							size={12}
							aria-hidden
							className="shrink-0 text-faint"
						/>
						<span className="min-w-0 truncate">
							{t("botSide.pausedReminders", { count: paused })}
						</span>
					</button>
				)}
			</section>
			<div className="mt-auto">
				<NotesSection botId={botId} />
			</div>
			{dialog === "newReminder" && (
				<ScheduleDialog
					target={{ mode: "thread", threadId }}
					onClose={() => setDialog(null)}
				/>
			)}
			{dialog === "reminders" && (
				<RemindersDialog threadId={threadId} onClose={() => setDialog(null)} />
			)}
		</div>
	);
	if (!column) return body;
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div
				data-window-drag=""
				className="flex h-12 shrink-0 items-center gap-2 pr-2 pl-5"
			>
				<div className="min-w-0 flex-1">{summary}</div>
				<WindowControls side="right" className="-mr-1" />
			</div>
			<div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">{body}</div>
		</div>
	);
}
