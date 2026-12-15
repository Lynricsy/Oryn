/**
 * 全局助手页（M9，`Ctrl/Cmd+/`）。多 Bot（M44）：`/assistant/b/<botId>` 是该 Bot 的落地页，即它的主线
 * （索引里还没有时确保一次 `ensureBotMain`；`/assistant` 由路由重定向到主 Bot）；`/assistant/<id>` 是某个对话
 * （`ThreadScreen variant="coordinator"`），所属 Bot 由线程的 `botId` 确定（旧的主线链接照样可用）。
 * 页头是 Bot 的圆形小头像 + 标题卡图标 + 对话标题 + 标题卡代码徽标 + 文件库按钮（M13，对话框里是 `LibraryPanel`）+
 * 动作菜单（新对话（属于同一个 Bot）、归档此对话；助手记忆可用时还有「不进助手记忆」切换，M17）；
 * 切换对话与 Bot 在侧栏的助手分区里做（M9.6）。协调宿主不可用（`GET coordinator` 的 `available === false`）时不建主线：
 * 页面主体是「全局助手暂不可用」+ 原因 + 指向设置 → 关于；已有对话仍可只读浏览（输入区禁用，托盘里同样提示）。
 * 主线（M19）：页头标题是 Bot 的名字，菜单只有「新对话」；订阅只收最近 {@link TAIL_ENTRIES} 条，转录顶部逐页加载更早的，
 * 转录用主线模式。M48 起主线旁是「现场」（`BotSide`：需要你、预定任务、进行中的事项与它做过什么的时间线；页头有它的电脑与
 * 「…」菜单），备忘 / 提醒 / 跟进都从那里进，
 * 页头不再有这三个按钮：expanded 是右侧 320px 纸面（聊天纸面 `edgeRight={false}`，右侧自绘窗口按钮归这一列），
 * 页头的「现场」开关收起 / 展开它（`uiStore.botSideOpen`，视口 ≥1200 才默认展开；收起时聊天是最右侧纸面），
 * medium / compact 是页头下一行「聊天 | 现场」标签（聊天切走时透明 + `inert` 保活，换 Bot 回到聊天，「现场」有等你的事时带点；
 * 点时间线上的一条先切回「聊天」再定位），
 * 双段视口右段常驻现场。普通助手对话与落地页不挂。
 * M49：Bot 首轮未结束（`firstRun`）且主线对话为空时，聊天区中间叠一层第一次对话的空状态（`FirstRunEmpty`）。
 * M49 事项：主线页（含窄屏「现场」标签）按 `?item=N` 打开事项对话框（`MainlineItems`），范围内的事项链接只改这个参数。
 */
import {
	Activity,
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router";
import { useAttention } from "../api/attention-queries";
import { ensureBotMain, useBots } from "../api/bot-queries";
import { useCoordinatorStatus } from "../api/coordinator-queries";
import {
	useDeleteOwnerMemoryExclusion,
	useOwnerMemoryExclusions,
	useOwnerMemorySettings,
	usePutOwnerMemoryExclusion,
} from "../api/owner-memory-queries";
import { createAssistantConversation } from "../api/space-queries";
import { AssistantMark } from "../components/assistant/AssistantMark";
import { BotSide } from "../components/assistant/BotSide";
import { useBotName } from "../components/assistant/bot-name";
import { LibraryPanel } from "../components/assistant/LibraryPanel";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import { HEADER_VEIL } from "../components/thread/ThreadHeader";
import { usePendingPrompts } from "../components/transcript/pending-prompt";
import { Badge, Callout, Sheet, TitleGlyph } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import {
	Dialog,
	describeError,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
	tabClass,
} from "../components/ui/primitives";
import { useItemParam, WorkItemHost } from "../components/workitems/item-link";
import { WorkItemDialog } from "../components/workitems/WorkItemDialog";
import {
	useArchiveAssistantConversation,
	useAssistantMain,
} from "../lib/assistant-conversations";
import { PRIMARY_BOT_ID, threadBotId } from "../lib/bots";
import { intentGeneration, useIntentKey } from "../lib/intent";
import { parseTitleCard } from "../lib/title";
import { useBreakpoint, useViewportSegments } from "../lib/viewport";
import { patchComposerDraft, useComposerDraft } from "../state/composer-drafts";
import { TAIL_ENTRIES, useIndex, useThread } from "../state/stores";
import {
	uiStore,
	usePageChromeLeft,
	useSidebarToggleShown,
	useUi,
} from "../state/ui";
import {
	DC_SHEET_RIGHT,
	type ScreenHeaderLayout,
	TAB_ROW,
	ThreadScreen,
} from "./ThreadPage";

function Unavailable({ reason }: { reason?: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<Callout
			tone="warn"
			role="status"
			title={t("coordinator.unavailableTitle")}
		>
			<span className="block break-words">{reason}</span>
			<Link
				to="/settings/about"
				className="mt-1 inline-block text-accent-ink underline"
			>
				{t("coordinator.seeAbout")}
			</Link>
		</Callout>
	);
}

/** 主线的两个视图（窄屏标签）。 */
type MainTab = "chat" | "side";

function MainTabs({
	tab,
	onTab,
	waiting,
}: {
	tab: MainTab;
	onTab: (tab: MainTab) => void;
	/** 「现场」里等你的事数：大于 0 时标签带点 */
	waiting: number;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="tablist"
			aria-label={t("botSide.tabs")}
			data-testid="mainline-tabs"
			className="flex items-center gap-1"
		>
			{(["chat", "side"] as const).map((k) => (
				<button
					key={k}
					type="button"
					role="tab"
					aria-selected={tab === k}
					data-main-tab={k}
					className={`relative ${tabClass(tab === k)} ${tab === k ? "bg-hover ring-1 ring-border" : ""}`}
					onClick={() => onTab(k)}
				>
					<Icon
						name={k === "chat" ? "chats" : "compass"}
						size={14}
						aria-hidden
					/>
					{t(`botSide.tab.${k}`)}
					{k === "side" && waiting > 0 && (
						<>
							<span className="sr-only">
								{t("attention.entry", { count: waiting })}
							</span>
							<span
								aria-hidden
								data-testid="mainline-tab-dot"
								className="absolute top-1 right-0.5 h-1.5 w-1.5 rounded-full bg-accent"
							/>
						</>
					)}
				</button>
			))}
		</div>
	);
}

/** `/assistant/b/<botId>`：该 Bot 的主线；索引里还没有时在协调宿主可用时确保一次，其间是落地页。 */
function BotLanding({ botId }: { botId: string }): ReactNode {
	const main = useAssistantMain(botId);
	if (main) return <AssistantThread threadId={main.id} />;
	return <BotLandingShell botId={botId} />;
}

function BotLandingShell({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const sidebarToggle = useSidebarToggleShown();
	const loaded = useIndex((s) => s.loaded);
	const name = useBotName(botId);
	const status = useCoordinatorStatus();
	const [error, setError] = useState<{ botId: string; error: unknown } | null>(
		null,
	);
	const started = useRef(new Set<string>());
	// 卸载后到达的结果不再回写状态（页面已离开；测试里此时 jsdom 已拆掉）
	const mounted = useRef(true);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	const available = status.data?.available;
	useEffect(() => {
		if (!loaded || available !== true || started.current.has(botId)) return;
		started.current.add(botId);
		ensureBotMain(botId).catch((e: unknown) => {
			if (mounted.current) setError({ botId, error: e });
		});
	}, [loaded, available, botId]);
	const failed = error?.botId === botId ? error.error : null;
	return (
		<Sheet
			inset={bp === "expanded"}
			className="flex h-full min-w-0 flex-1 flex-col"
		>
			<header className="flex h-12 shrink-0 items-center gap-2 px-3">
				{sidebarToggle && (
					<IconButton
						icon={bp === "expanded" ? "sidebar" : "menu"}
						label={t("nav.sidebar")}
						data-sidebar-toggle=""
						onClick={() => uiStore.getState().toggleSidebar()}
					/>
				)}
				<AssistantMark size={18} botId={botId} />
				<h1 className="min-w-0 truncate font-semibold text-sm">{name}</h1>
			</header>
			<div className="flex flex-1 items-start justify-center overflow-y-auto p-4 sm:items-center">
				<div className="w-full max-w-md" data-testid="assistant-landing">
					{available === false ? (
						<Unavailable reason={status.data?.reason} />
					) : failed ? (
						<Callout tone="err" role="alert" title={t("bots.mainFailed")}>
							{describeError(failed, t)}
						</Callout>
					) : status.isError ? (
						<Callout tone="err" role="alert">
							{describeError(status.error, t)}
						</Callout>
					) : (
						<div className="flex justify-center text-muted">
							<Spinner size={18} />
						</div>
					)}
				</div>
			</div>
		</Sheet>
	);
}

function AssistantHeader({
	layout,
	threadId,
	available,
}: {
	layout: ScreenHeaderLayout;
	threadId: string;
	available: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const current = useIndex((s) => s.threads[threadId]);
	const main = current?.main === true;
	const botId = current ? threadBotId(current) : PRIMARY_BOT_ID;
	const name = useBotName(botId);
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const sideOpen = useUi((s) => s.botSideOpen);
	// 现场列开关只属于主线的 expanded 布局：窄屏是「聊天 | 现场」标签，双段视口右段常驻
	const sideToggle = main && bp === "expanded" && !segments;
	const archive = useArchiveAssistantConversation();
	const [error, setError] = useState<unknown>(null);
	// 记下是在哪个对话里打开的：从面板里跳到别的对话后自动收起
	const [libraryFor, setLibraryFor] = useState<string | null>(null);
	const intentKey = useIntentKey();
	useLayoutEffect(() => {
		if (intentKey) setLibraryFor(null);
	}, [intentKey]);
	// 主线标题是 Bot 的名字；其它对话的 omp 标题卡拆成 图标 + 标题 + 代码徽标（同线程页头）
	const card = !main && current ? parseTitleCard(current.title) : undefined;
	const title = main
		? name
		: card
			? card.text || t("assistant.untitled")
			: t("assistant.title");
	// 助手记忆（M17）：工程记忆可用时，菜单里可切换本对话「不进助手记忆」（已写入的随之遗忘）
	const ownerMemory = useOwnerMemorySettings();
	const ownerMemoryAvailable = ownerMemory.data?.available === true;
	const exclusions = useOwnerMemoryExclusions(ownerMemoryAvailable);
	const exclude = usePutOwnerMemoryExclusion();
	const include = useDeleteOwnerMemoryExclusion();
	const excluded = (exclusions.data?.items ?? []).some(
		(e) => e.kind === "thread" && e.targetId === threadId,
	);
	const newItem: MenuItem = {
		key: "new",
		icon: "plus",
		label: t("assistant.new"),
		disabled: !available,
		onSelect: () => {
			setError(null);
			const generation = intentGeneration();
			createAssistantConversation({ botId }).then((th) => {
				if (generation === intentGeneration()) navigate(`/assistant/${th.id}`);
			}, setError);
		},
	};
	// 主线不能归档，也不进助手记忆的近况：菜单只留「新对话」
	const items: MenuItem[] = main
		? [newItem]
		: [
				newItem,
				{
					key: "archive",
					icon: "archive",
					label: t("assistant.archive"),
					onSelect: () => {
						setError(null);
						// 完成时按最新路由决定是否回 landing（等待期间用户可能已切到别的对话），并同步已归档列表
						archive(threadId).catch(setError);
					},
				},
				...(ownerMemoryAvailable && exclusions.data
					? [
							{
								key: "owner-memory",
								icon: "memory",
								label: t("assistant.ownerMemoryExclude"),
								checked: excluded,
								disabled: exclude.isPending || include.isPending,
								onSelect: () => {
									setError(null);
									const target = {
										kind: "thread",
										targetId: threadId,
									} as const;
									if (excluded) include.mutate(target, { onError: setError });
									else exclude.mutate(target, { onError: setError });
								},
							} satisfies MenuItem,
						]
					: []),
			];
	return (
		<CoordinatorHeader
			layout={layout}
			title={
				<>
					<AssistantMark size={18} botId={botId} />
					{card?.icon && <TitleGlyph icon={card.icon} size={18} />}
					<h1 className="min-w-0 truncate font-semibold text-sm tracking-tight">
						{title}
					</h1>
					{card?.code && (
						<span
							aria-hidden
							className="hidden shrink-0 font-normal @2xl/header:inline-flex"
						>
							<Badge>{card.code}</Badge>
						</span>
					)}
				</>
			}
			actions={
				<>
					{error ? (
						<span className="max-w-48 truncate text-err text-xs" role="alert">
							{describeError(error, t)}
						</span>
					) : null}
					<IconButton
						icon="folder"
						label={t("library.title")}
						onClick={() => setLibraryFor(threadId)}
					/>
					{sideToggle && (
						<IconButton
							icon="panel"
							label={t("botSide.toggle")}
							active={sideOpen}
							onClick={() => uiStore.getState().setBotSide(!sideOpen)}
						/>
					)}
					<Menu
						items={items}
						trigger={(p) => (
							<IconButton icon="more" label={t("assistant.actions")} {...p} />
						)}
					/>
					{/* 对话框经 portal 渲染到 body，放在动作槽里只为就近持有状态 */}
					<Dialog
						open={libraryFor === threadId}
						wide
						onClose={() => setLibraryFor(null)}
						title={t("library.title")}
					>
						<LibraryPanel threadId={threadId} />
					</Dialog>
				</>
			}
		/>
	);
}

/**
 * 第一次对话的空状态（M49）：Bot 首轮未结束（`firstRun`）且主线对话为空时叠在聊天区中间：模板的 `firstChat`
 * （手写的 Bot 用通用文案）与 2–3 个起手句。起手句点了只填进输入框（经草稿的 `insert`：先清空草稿，输入区挂着时
 * 填入并聚焦），不发送。主人发出第一句（在途、发送中气泡或已有条目）就收起；首轮结束后服务端广播 `bots.changed`，
 * 列表里不再有 `firstRun`，不再出现。叠层上下让出页头（窄屏含标签行）与输入坞，只有内容本身接收指针。
 */
function FirstRunEmpty({
	botId,
	threadId,
	top,
}: {
	botId: string;
	threadId: string;
	/** 让出页头的 Tailwind `top-*` 类 */
	top: string;
}): ReactNode {
	const { t } = useTranslation();
	const bot = useBots().data?.bots.find((b) => b.id === botId);
	const name = useBotName(botId);
	const empty = useThread(
		threadId,
		(s) =>
			s.snapshotReceived &&
			!s.awaitingReplay &&
			s.entries.length === 0 &&
			!s.liveMessage,
	);
	const pending = usePendingPrompts(threadId).length > 0;
	const sending = useComposerDraft(threadId, (d) => d.inFlight !== null);
	if (!bot?.firstRun || !empty || pending || sending) return null;
	const ob = bot.onboarding;
	const trigger = ob?.triggers?.[0];
	// 模板 Bot：开个头、接建议的第一个触发、定汇报；手写的 Bot：先说用途、开个头、定汇报
	const starters = ob
		? [
				t("botFirstRun.starterStart"),
				...(trigger
					? [t("botFirstRun.starterTrigger", { name: trigger.name })]
					: []),
				t("botFirstRun.starterReports"),
			]
		: [
				t("botFirstRun.starterRole"),
				t("botFirstRun.starterStart"),
				t("botFirstRun.starterReports"),
			];
	return (
		<div
			className={`pointer-events-none absolute inset-x-0 ${top} bottom-36 z-10 flex items-center justify-center px-4`}
		>
			<section
				data-testid="first-run"
				aria-label={t("botFirstRun.label")}
				className="pointer-events-auto flex w-full max-w-md flex-col items-center gap-3 text-center"
			>
				<AssistantMark size={40} botId={botId} />
				<h2 className="font-semibold text-base text-fg">{name}</h2>
				<p className="text-[14px] text-muted leading-relaxed">
					{ob?.firstChat || t("botFirstRun.generic")}
				</p>
				<div className="mt-2 flex w-full flex-col gap-1.5 text-left">
					<span className="px-1 text-faint text-xs">
						{t("botFirstRun.startersLabel")}
					</span>
					{starters.map((s) => (
						<button
							key={s}
							type="button"
							className="rounded-md bg-inset px-3 py-2 text-left text-[13px] text-fg transition-colors duration-150 hover:bg-hover"
							onClick={() =>
								patchComposerDraft(threadId, { text: "", insert: { text: s } })
							}
						>
							{s}
						</button>
					))}
					<span className="px-1 text-faint text-xs">
						{t("botFirstRun.startersHint")}
					</span>
				</div>
			</section>
		</div>
	);
}

/** 主线的布局：聊天 + 现场（见文件头）。`screen` 按给的参数渲染聊天的 `ThreadScreen`。 */
function MainlineLayout({
	threadId,
	botId,
	header,
	screen,
}: {
	threadId: string;
	botId: string;
	header: (layout: ScreenHeaderLayout) => ReactNode;
	screen: (opts: {
		edgeRight?: boolean;
		subheader?: ReactNode;
		hidden?: boolean;
	}) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const chromeLeft = usePageChromeLeft();
	const sideOpen = useUi((s) => s.botSideOpen);
	// 现场列首次展开后保持挂载：收起只用 hidden 退出布局，备忘草稿等局部状态不丢；从没展开过就不挂（省掉它的查询）
	const [sideMounted, setSideMounted] = useState(sideOpen);
	if (sideOpen && !sideMounted) setSideMounted(true);
	// null 也是聊天，但尚未打开过窄屏现场，不挂它的查询。首次打开后保留备忘草稿。
	const [tab, setTab] = useState<MainTab | null>(null);
	const intentKey = useIntentKey();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换 Bot 时回到聊天标签
	useLayoutEffect(() => setTab(null), [botId]);
	useLayoutEffect(() => {
		if (intentKey) setTab((current) => (current === null ? null : "chat"));
	}, [intentKey]);
	const waiting = useAttention(botId).data?.waiting.length ?? 0;
	// 换 Bot 时备忘草稿、对话框等局部状态随之丢掉
	const side = (column: boolean) => (
		<BotSide
			key={botId}
			botId={botId}
			threadId={threadId}
			column={column}
			onShowChat={column ? undefined : () => setTab("chat")}
		/>
	);
	// 第一次对话的空状态叠在聊天区上，让出页头（窄屏另有标签行）
	const firstRun = (top: string) => (
		<FirstRunEmpty botId={botId} threadId={threadId} top={top} />
	);
	if (segments)
		// 双段视口：左段聊天，右段隔着铰链常驻现场
		return (
			<div data-testid="assistant-page" className="flex h-full min-w-0 flex-1">
				<div
					className="relative flex h-full min-w-0"
					style={{ width: segments.left, flex: "none" }}
				>
					{screen({ edgeRight: false })}
					{firstRun("top-14")}
				</div>
				<aside
					data-testid="bot-side"
					aria-label={t("botSide.label")}
					className="h-full min-w-0"
					style={{ marginLeft: segments.gap, flex: 1 }}
				>
					<Sheet inset={false} className="h-full overflow-hidden">
						{side(true)}
					</Sheet>
				</aside>
			</div>
		);
	if (bp === "expanded")
		// 现场列收起时聊天保持原位挂载（成为最右侧纸面），现场列隐藏而不卸载
		return (
			<div data-testid="assistant-page" className="flex h-full min-w-0 flex-1">
				<div className="relative flex h-full min-w-0 flex-1">
					{screen({ edgeRight: !sideOpen })}
					{firstRun("top-14")}
				</div>
				{sideMounted && (
					<aside
						data-testid="bot-side"
						aria-label={t("botSide.label")}
						hidden={!sideOpen}
						className="ml-2 h-full w-80 shrink-0"
					>
						<Sheet inset className={`h-full overflow-hidden ${DC_SHEET_RIGHT}`}>
							{side(true)}
						</Sheet>
					</aside>
				)}
			</div>
		);
	const tabs = (
		<MainTabs tab={tab ?? "chat"} onTab={setTab} waiting={waiting} />
	);
	const away = tab === "side";
	return (
		<div
			data-testid="assistant-page"
			className="relative flex h-full min-w-0 flex-1"
		>
			{/* 切到「现场」时聊天不用 display:none（虚拟列表会把在屏行测成 0），叠在原处、透明且 inert（同 Space 页） */}
			<div
				data-testid="assistant-chat"
				inert={away}
				className={`flex h-full min-w-0 flex-1 ${away ? "pointer-events-none absolute inset-0 opacity-0" : "relative"}`}
			>
				{screen({ subheader: tabs, hidden: away })}
				{firstRun("top-24")}
			</div>
			{tab !== null && (
				<Activity mode={away ? "visible" : "hidden"}>
					<Sheet inset={false} className="flex h-full min-w-0 flex-1 flex-col">
						<div className="relative z-10 shrink-0">
							{header({
								sidebarToggle: true,
								veil: HEADER_VEIL + TAB_ROW,
								chromeLeft,
								chromeRight: true,
							})}
							<div className="veil-host relative flex h-10 items-center px-2 sm:px-3">
								{tabs}
							</div>
						</div>
						<div
							data-testid="bot-side"
							className="flex min-h-0 flex-1 flex-col overflow-y-auto px-1 pt-2 pb-safe sm:px-3"
						>
							<div className="mx-auto flex w-full max-w-2xl flex-1 flex-col pb-6">
								{side(false)}
							</div>
						</div>
					</Sheet>
				</Activity>
			)}
		</div>
	);
}

/**
 * 主线页的事项（M49）：范围内的事项链接（右栏、活动行 chip、转录里的 `/items/N`）只改 `?item=N`，有这个参数时打开
 * 事项对话框；窄屏「现场」标签里同样可用。
 */
function MainlineItems({ children }: { children: ReactNode }): ReactNode {
	const { item, close } = useItemParam();
	return (
		<WorkItemHost>
			{children}
			{item && <WorkItemDialog key={item} itemRef={item} onClose={close} />}
		</WorkItemHost>
	);
}

/** 一个助手对话（含主线）。 */
function AssistantThread({ threadId }: { threadId: string }): ReactNode {
	const status = useCoordinatorStatus();
	const main = useIndex((s) => s.threads[threadId]?.main === true);
	const botId = useIndex((s) => {
		const th = s.threads[threadId];
		return th ? threadBotId(th) : PRIMARY_BOT_ID;
	});
	// 是否主线只看索引：冷直达时索引还没到，先不订阅，免得首条订阅不带 tail 而整条回放主线（M19）
	const identified = useIndex((s) => s.loaded || threadId in s.threads);
	const unavailable = status.data?.available === false;
	const reason = status.data?.reason;
	const header = useCallback(
		(layout: ScreenHeaderLayout) => (
			<AssistantHeader
				layout={layout}
				threadId={threadId}
				available={!unavailable}
			/>
		),
		[threadId, unavailable],
	);
	const screen = (opts: {
		edgeRight?: boolean;
		subheader?: ReactNode;
		hidden?: boolean;
	}) => (
		<ThreadScreen
			threadId={threadId}
			variant="coordinator"
			disabled={unavailable}
			mainline={main}
			tail={main ? TAIL_ENTRIES : undefined}
			deferSubscribe={!identified}
			dockNotice={
				unavailable ? (
					<div className="px-3 pt-3">
						<Unavailable reason={reason} />
					</div>
				) : undefined
			}
			header={header}
			{...opts}
		/>
	);
	if (main)
		return (
			<MainlineItems>
				<MainlineLayout
					threadId={threadId}
					botId={botId}
					header={header}
					screen={screen}
				/>
			</MainlineItems>
		);
	return (
		<div data-testid="assistant-page" className="flex h-full min-w-0 flex-1">
			{screen({})}
		</div>
	);
}

/** 路由：`assistant/b/:botId`（Bot 的主线）与 `assistant/:threadId`（某个对话）。 */
export function AssistantPage(): ReactNode {
	const { threadId, botId } = useParams();
	if (botId) return <BotLanding botId={botId} />;
	return threadId ? <AssistantThread threadId={threadId} /> : null;
}
