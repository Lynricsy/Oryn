/**
 * Bot 对话的右侧栏（主线、旁支对话共用）：台面上是它的头像和正在干活的 agent，下面是现在 / 动态 / 记忆 / 定时四页。
 * 只读聚合，作答与编辑走各自原有的接口。
 *
 * - 状态那一句只写最要紧的（`botStatus`）；恰好对应一条线程时点了就进它。
 * - 点开派出的线程、一条记忆或它的电脑是侧栏里的一层，左边的对话、阅读位置和草稿不动。
 * - `beside`：和对话并排。这时对话自己挂在输入框上的待答卡已经在左边，不在这里重复。
 * - 动态和跟进、备忘、提醒都属于这个 Bot；旁支对话里看到的和主线里一样，点动态里的一条会回到主线。
 */
import {
	lazy,
	type ReactNode,
	Suspense,
	useLayoutEffect,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useAttention } from "../../api/attention-queries";
import { useBots } from "../../api/bot-queries";
import { useBotRecap } from "../../api/recap-queries";
import { useSchedules } from "../../api/schedule-queries";
import { useWorkItems } from "../../api/workitem-queries";
import type { AttentionUpcoming, AttentionWaiting } from "../../lib/attention";
import { isLiveWorker, selectBotWorkers } from "../../lib/bot-workers";
import {
	botPath,
	botSettingsPath,
	PRIMARY_BOT_ID,
	threadBotId,
} from "../../lib/bots";
import { useIntentKey } from "../../lib/intent";
import { RECAP_ANCHOR } from "../../lib/recap";
import { loadComputerLayer } from "../../routes/preload";
import { useKeptDraft } from "../../state/kept-drafts";
import { useIndex, useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { SuggestionDialog } from "../attention/SuggestionList";
import { useNow } from "../layout/pane-parts";
import { useBeside } from "../rail/beside";
import { RailLoadError, railStateOf } from "../rail/parts";
import { Rail } from "../rail/Rail";
import { RailStage, type StageCrew } from "../rail/RailStage";
import type { RailTab } from "../rail/RailTabs";
import { ThreadFace } from "../rail/thread-face";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { revealInProcess } from "../transcript/process-view";
import type { RevealTarget } from "../transcript/reveal";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import {
	describeError,
	IconButton,
	Menu,
	type MenuItem,
} from "../ui/primitives";
import { useOpenWorkItem } from "../workitems/item-link";
import { WorkItemCreateDialog } from "../workitems/WorkItemCreateDialog";
import { BotNotesDialog } from "./BotNotesDialog";
import { useBotName } from "./bot-name";
import { type BotStatus, botStatus } from "./bot-status";
import { useBotWaiting } from "./bot-waiting";
import type { ComputerView } from "./computer-view";
import { FollowUpsDialog } from "./FollowUpsDialog";
import { useHeroMenu } from "./hero-menu";
import { LibraryDialog } from "./LibraryDialog";
import { RailActivity } from "./RailActivity";
import { MemoryLayer, type MemoryRef, RailMemory } from "./RailMemory";
import { useHandled } from "./RailNeeds";
import { RailNow } from "./RailNow";
import { RailSchedule } from "./RailSchedule";
import { RemindersDialog } from "./RemindersDialog";
import { WorkerLayer } from "./WorkerLayer";
import { workerLive, workerTitle } from "./WorkerRow";

/** 桌面连接（noVNC）只在点开电脑时加载。 */
const ComputerLayer = lazy(loadComputerLayer);

/** 挂在对话输入框上的待答卡种类（并排时已经在左边）。 */
const IN_DOCK: Partial<Record<AttentionWaiting["kind"], true>> = {
	confirm: true,
	gate: true,
	ask: true,
};
const ITEM_LINK = /^\/items\/(\d+)$/;
/** 台面两侧最多站几个。 */
const CREW = 4;

type TabId = "now" | "activity" | "memory" | "schedule";
type Layer =
	| { kind: "thread"; id: string }
	| { kind: "memory"; item: MemoryRef }
	| null;
type RailDialog =
	| "notes"
	| "newReminder"
	| "reminders"
	| "followUps"
	| "newItem"
	| null;

export function BotRail({
	botId,
	threadId,
	main,
	available,
	compact,
	beside,
	shown,
	chrome = false,
	computer,
	onComputer,
	onChat,
	onMessage,
	onClose,
}: {
	botId: string;
	/** 左边的对话（主线或旁支） */
	threadId: string;
	/** 左边是它的主线：点名字打开和主线页头同一份菜单 */
	main: boolean;
	available: boolean;
	/** 手机、窄屏：侧栏是整页，左上角返回对话 */
	compact: boolean;
	beside: boolean;
	/** 此刻露着（收起、切回对话后仍挂着） */
	shown: boolean;
	/** 这一列是最右侧表面：带自绘窗口按钮 */
	chrome?: boolean;
	/** 开着的「它的电脑」（地址里记着，见 `useComputerView`） */
	computer: ComputerView | null;
	onComputer: (view: ComputerView | null) => void;
	/** 露出左边的对话（并排时本来就在） */
	onChat: () => void;
	/** 去那段对话的输入框打字 */
	onMessage: () => void;
	/** 收起这一列；常驻时不给 */
	onClose?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const now = useNow();
	const heroMenu = useHeroMenu({ threadId, botId, available });
	const threads = useIndex((s) => s.threads);
	const mainId = useMemo(
		() =>
			Object.values(threads).find((x) => x.main && threadBotId(x) === botId)
				?.id ?? null,
		[threads, botId],
	);
	const attention = useAttention(botId);
	const reminders = useSchedules({ thread: mainId ?? "" }, mainId !== null);
	const openItems = useWorkItems(botId, "open");
	const openItem = useOpenWorkItem();
	const recap = useBotRecap(botId);
	const replying = useThread(threadId, (s) => s.running);
	const [tab, setTab] = useState<TabId>("now");
	const [layer, setLayer] = useState<Layer>(null);
	const [dialog, setDialog] = useState<RailDialog>(null);
	// 记下是在哪段对话里打开的文件库：从里面跳到别的对话后自动收起
	const [libraryFor, setLibraryFor] = useState<string | null>(null);
	const intentKey = useIntentKey();
	useLayoutEffect(() => {
		if (intentKey) setLibraryFor(null);
	}, [intentKey]);
	const [suggestion, setSuggestion] = useState<AttentionUpcoming | null>(null);
	// 备忘的草稿放在这里：关掉对话框、收起侧栏都不丢
	const [notesDraft, setNotesDraft] = useKeptDraft<string | null>(
		`bot-notes:${botId}`,
		null,
	);
	const workers = useMemo(
		() => selectBotWorkers(threads, botId),
		[threads, botId],
	);
	const live = useMemo(() => workers.filter(isLiveWorker), [workers]);
	const waiting = useBotWaiting(botId);
	const needs = useMemo(
		() =>
			(waiting ?? []).filter(
				(w) => !(beside && w.threadId === threadId && IN_DOCK[w.kind] === true),
			),
		[waiting, beside, threadId],
	);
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
	// 对在做事项的建议挂到那一行上，其余单独列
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
	const name = useBotName(botId);
	const headline = useBots().data?.bots.find((b) => b.id === botId)?.title;
	const known = botStatus(
		{
			// 没读到等你的清单时，至少数得出在等你的线程
			waiting:
				waiting ??
				workers
					.filter((w) => w.state === "awaiting_input")
					.map((w) => ({ kind: "worker", threadId: w.id })),
			workers,
			running: replying,
			headline: headline ?? "",
		},
		t,
	);
	// 清单还没到时不先报别的，免得一打开就变一次
	const status: BotStatus =
		attention.isPending && !attention.error
			? { mood: "idle", text: headline ?? "" }
			: known;
	// 从左边对话里点开的线程，盖在最上面
	const besideId = useBeside(threadId);
	const { closeBeside } = uiStore.getState();
	const openThread = (id: string) => setLayer({ kind: "thread", id });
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
			disabled: mainId === null,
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
		{
			key: "settings",
			icon: "settings",
			label: t("rail.botSettings"),
			onSelect: () => navigate(botSettingsPath(botId)),
		},
	];
	const jump = (target: RevealTarget) => {
		if (mainId === null) return;
		onChat();
		if (mainId !== threadId) navigate(botPath(botId));
		void revealInProcess(mainId, target);
	};
	const crew: StageCrew[] = live.slice(0, CREW).map((w) => {
		const s = railStateOf(w.state);
		return {
			id: w.id,
			title: workerTitle(w, t),
			live: workerLive(w, t),
			mood: s === "wait" || s === "err" ? s : "run",
			face: <ThreadFace thread={w} size={32} />,
			onClick: () => openThread(w.id),
		};
	});
	const tabs: RailTab<TabId>[] = [
		{ id: "now", label: t("rail.tab.now"), icon: "list" },
		{ id: "activity", label: t("rail.tab.activity"), icon: "history" },
		{ id: "memory", label: t("rail.tab.memory"), icon: "bookmark" },
		{ id: "schedule", label: t("rail.tab.schedule"), icon: "calendar" },
	];
	const lineBody = (
		<>
			{status.mood === "run" ? (
				<span
					aria-hidden
					className="inline-block h-3.5 w-3.5 shrink-0 animate-spin rounded-full border-2 border-control border-t-accent motion-reduce:animate-none"
				/>
			) : status.mood === "wait" ? (
				<Icon name="message" weight="fill" size={16} aria-hidden />
			) : status.mood === "err" ? (
				<Icon name="alert" weight="fill" size={16} aria-hidden />
			) : null}
			<span className="truncate">{status.text}</span>
		</>
	);
	const at = status.threadId;
	return (
		<>
			<Rail<TabId>
				label={t("botSide.label")}
				testId="bot-side"
				count={1}
				compact={compact}
				stage={(still) => (
					<RailStage
						cast={[{ botId, mood: status.mood }]}
						crew={crew}
						still={still}
					/>
				)}
				face={<AssistantAvatar botId={botId} size={30} shape="circle" />}
				title={
					<>
						<h2 className="m-0 min-w-0 truncate font-[inherit] text-[length:inherit] text-fg">
							{/* 并排时主线页头不画名字，它的菜单在这里；窄屏的菜单仍在对话页头 */}
							{main && beside ? (
								<Menu
									align="left"
									side="bottom"
									items={heroMenu.items}
									sheet={heroMenu.sheet}
									trigger={(p) => (
										<button
											type="button"
											data-testid="rail-name"
											aria-label={t("botHero.menu", { name })}
											className="max-w-full truncate rounded-sm px-1 hover:bg-hover"
											{...p}
										>
											{name}
										</button>
									)}
								/>
							) : (
								name
							)}
						</h2>
						<Link
							to={botSettingsPath(botId)}
							data-testid="rail-edit-avatar"
							aria-label={t("rail.editAvatar")}
							title={t("rail.editAvatar")}
							className="rail-edit"
						>
							<Icon name="edit" size={14} aria-hidden />
						</Link>
					</>
				}
				line={
					at ? (
						<button
							type="button"
							data-testid="bot-side-status"
							data-mood={status.mood}
							className="rail-line"
							onClick={() => openThread(at)}
						>
							{lineBody}
						</button>
					) : (
						<span
							data-testid="bot-side-status"
							data-mood={status.mood}
							className="rail-line"
						>
							{lineBody}
						</span>
					)
				}
				tabs={tabs}
				tab={tab}
				onTab={setTab}
				tabsLabel={t("rail.tabs")}
				expandLabel={t("rail.expand")}
				lead={
					compact ? (
						<button
							type="button"
							data-testid="rail-to-chat"
							aria-label={t("rail.toChat")}
							className="tap inline-flex h-8 items-center gap-1 rounded-sm px-1.5 text-fg text-sm hover:bg-hover"
							onClick={onChat}
						>
							<Icon name="chevronLeft" size={18} aria-hidden />
							<span className="rail-lead-text">{t("rail.back")}</span>
						</button>
					) : undefined
				}
				actions={
					<Menu
						items={menu}
						trigger={(p) => (
							<IconButton icon="more" label={t("botSide.more")} {...p} />
						)}
					/>
				}
				onClose={onClose}
				chrome={chrome}
				layer={
					besideId !== null ? (
						<WorkerLayer
							key={besideId}
							threadId={besideId}
							// 窄屏上返回就是对话
							back={compact ? t("rail.back") : name}
							onBack={closeBeside}
						/>
					) : computer ? (
						<Suspense fallback={<div className="rail-layer" />}>
							<ComputerLayer
								botId={botId}
								back={name}
								view={computer}
								onView={onComputer}
								compact={compact}
							/>
						</Suspense>
					) : layer?.kind === "thread" ? (
						<WorkerLayer
							key={layer.id}
							threadId={layer.id}
							back={name}
							onBack={() => setLayer(null)}
						/>
					) : layer ? (
						<MemoryLayer
							item={layer.item}
							onBack={() => setLayer(null)}
							onJump={onChat}
						/>
					) : null
				}
				onLayerClose={() =>
					besideId !== null
						? closeBeside()
						: computer
							? onComputer(null)
							: setLayer(null)
				}
				onExit={compact && shown ? onChat : undefined}
			>
				{heroMenu.error ? (
					<p role="alert" className="m-0 px-4 pb-3 text-err text-xs">
						{describeError(heroMenu.error, t)}
					</p>
				) : null}
				{tab === "now" ? (
					<div>
						<RailNow
							botId={botId}
							threadId={threadId}
							now={now}
							attention={attention}
							waiting={waiting ?? []}
							needs={needs}
							workers={workers}
							suggestions={loose}
							byItem={byItem}
							onSuggestion={setSuggestion}
							onSuggestionHandled={markHandled}
							onOpenThread={openThread}
							onComputer={() => onComputer({ screen: null, big: false })}
							onLibrary={() => setLibraryFor(threadId)}
							onNotes={() => setDialog("notes")}
							onChat={onChat}
							onMessage={onMessage}
						/>
					</div>
				) : tab === "activity" ? (
					<RailActivity
						mainId={mainId}
						subscribe={mainId !== threadId}
						workers={live}
						now={now}
						onJump={jump}
						onOpenThread={openThread}
						onMessage={onMessage}
					/>
				) : tab === "memory" ? (
					<RailMemory
						botId={botId}
						onOpen={(item) => setLayer({ kind: "memory", item })}
					/>
				) : (
					<div>
						<RailLoadError queries={[attention, reminders, recap]} />
						<RailSchedule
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
					</div>
				)}
			</Rail>
			{dialog === "notes" && (
				<BotNotesDialog
					botId={botId}
					draft={notesDraft}
					onDraft={setNotesDraft}
					onClose={() => setDialog(null)}
				/>
			)}
			{libraryFor === threadId && (
				<LibraryDialog
					threadId={threadId}
					onClose={() => setLibraryFor(null)}
				/>
			)}
			{dialog === "newReminder" && mainId !== null && (
				<ScheduleDialog
					target={{ mode: "thread", threadId: mainId }}
					onClose={() => setDialog(null)}
				/>
			)}
			{dialog === "reminders" && mainId !== null && (
				<RemindersDialog threadId={mainId} onClose={() => setDialog(null)} />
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
