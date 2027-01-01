/**
 * 全局助手页（M9，`Ctrl/Cmd+/`）。多 Bot（M44）：`/assistant/b/<botId>` 是该 Bot 的落地页，即它的主线
 * （索引里还没有时确保一次 `ensureBotMain`；`/assistant` 由路由重定向到主 Bot）；`/assistant/<id>` 是某个对话
 * （`ThreadScreen variant="coordinator"`），所属 Bot 由线程的 `botId` 确定（旧的主线链接照样可用）。
 * 页头是 Bot 的圆形小头像 + 标题卡图标 + 对话标题 + 标题卡代码徽标 + 文件库按钮（M13，对话框里是 `LibraryPanel`）+
 * 动作菜单（新对话（属于同一个 Bot）、归档此对话；助手记忆可用时还有「不进助手记忆」切换，M17）；
 * 切换对话与 Bot 在侧栏的助手分区里做（M9.6）。协调宿主不可用（`GET coordinator` 的 `available === false`）时不建主线：
 * 页面主体是「全局助手暂不可用」+ 原因 + 指向设置 → 关于；已有对话仍可只读浏览（输入区禁用，托盘里同样提示）。
 * 主线（M19）：页头是 Bot 的头像页头（`BotHeroHeader`：头像 + 名字胶囊，点开是模型、思考档位、查看过程、新对话、Bot 设置；
 * 右侧是「现场」与「文件库」）；转录用主线模式（消息气泡）。
 * M48 起主线旁是「现场」（`BotSide`：需要你、预定任务、进行中的事项与它做过什么的时间线；有它的电脑与「…」菜单），
 * 备忘 / 提醒 / 跟进都从那里进：expanded 是右侧 320px 纸面（聊天纸面 `edgeRight={false}`，右侧自绘窗口按钮归这一列），
 * 页头的「现场」钮收起 / 展开它（`uiStore.botSideOpen`，视口 ≥1200 才默认展开；收起时聊天是最右侧纸面）；
 * medium / compact 由同一个钮在聊天与现场之间切换（聊天切走时透明 + `inert` 保活，换 Bot 回到聊天，有等你的事时钮上带点；
 * 点时间线上的一条先切回「聊天」再定位），
 * 双段视口右段常驻现场（不给钮）。普通助手对话与落地页不挂。
 * 普通助手对话（Bot 的旁支）在手机（compact）上用 `BotBranchHeader`：侧栏钮、两行标题胶囊（标题 / Bot 名 + 状态）与
 * 回主线的 Bot 头像钮，操作都在标题菜单里；更宽时仍是上面的平栏页头。
 * M49：Bot 首轮未结束（`firstRun`）且主线对话为空时，聊天区中间叠一层第一次对话的空状态（`FirstRunEmpty`）。
 * M49 事项：主线页（含窄屏现场）按 `?item=N` 打开事项对话框（`MainlineItems`），范围内的事项链接只改这个参数。
 */
import {
	type CSSProperties,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router";
import { ensureBotMain, useBots } from "../api/bot-queries";
import { useCoordinatorStatus } from "../api/coordinator-queries";
import { AssistantMark } from "../components/assistant/AssistantMark";
import { BotBranchHeader } from "../components/assistant/BotBranchHeader";
import {
	BotHeroHeader,
	HERO,
	type HeroSide,
	HeroSideContext,
} from "../components/assistant/BotHeroHeader";
import { BotRail } from "../components/assistant/BotRail";
import { useBotName } from "../components/assistant/bot-name";
import { useBotWaiting } from "../components/assistant/bot-waiting";
import { useComputerView } from "../components/assistant/computer-view";
import { useConversationActions } from "../components/assistant/conversation-actions";
import { NotFoundPage } from "../components/layout/NotFoundPage";
import { PageHeader } from "../components/layout/PageHeader";
import { useBeside } from "../components/rail/beside";
import { RailToggle, TOGGLE_FLAT } from "../components/rail/RailToggle";
import { useReturnMotion } from "../components/rail/rail-motion";
import { useRailFocus } from "../components/rail/use-rail-focus";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import { COMPACT_HEADER_VEIL } from "../components/thread/ThreadHeader";
import { usePendingPrompts } from "../components/transcript/pending-prompt";
import { Badge, Callout, Sheet, TitleGlyph } from "../components/ui/data";
import {
	describeError,
	IconButton,
	Menu,
	type MenuItem,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { useItemParam, WorkItemHost } from "../components/workitems/item-link";
import { WorkItemDialog } from "../components/workitems/WorkItemDialog";
import { useAssistantMain } from "../lib/assistant-conversations";
import { botSettingsPath, PRIMARY_BOT_ID, threadBotId } from "../lib/bots";
import { ConversationThreadContext } from "../lib/conversation-thread";
import { useChatKey } from "../lib/intent";
import { NativeHeaderContext } from "../lib/native-header";
import { parseTitleCard } from "../lib/title";
import {
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "../lib/viewport";
import { patchComposerDraft, useComposerDraft } from "../state/composer-drafts";
import { useIndex, useThread, useThreadGone } from "../state/stores";
import { SIDE_MIN_WIDTH, uiStore, useUi } from "../state/ui";
import {
	DC_SHEET_RIGHT,
	PANEL_W,
	PanelResizer,
	type ScreenHeaderLayout,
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

/** 主线的两个视图（窄屏由页头的「现场」钮切换）。 */
type MainTab = "chat" | "side";

/** `/assistant/b/<botId>`：该 Bot 的主线；索引里还没有时在协调宿主可用时确保一次，其间是落地页。 */
function BotLanding({ botId }: { botId: string }): ReactNode {
	const main = useAssistantMain(botId);
	if (main) return <AssistantThread threadId={main.id} />;
	return <BotLandingShell botId={botId} />;
}

function BotLandingShell({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const navigate = useNavigate();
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
			<PageHeader
				icon="robot"
				title={name}
				heading={
					<>
						<AssistantMark size={18} botId={botId} />
						<h1 className="min-w-0 truncate font-semibold text-sm">{name}</h1>
					</>
				}
				nav={{
					id: `bot:${botId}`,
					menu: [
						[
							{
								key: "settings",
								icon: "settings",
								label: t("botHero.settings"),
								onSelect: () => navigate(botSettingsPath(botId)),
							},
						],
					],
				}}
				flow
			/>
			<div className="flex flex-1 items-start justify-center overflow-y-auto p-4 sm:items-center">
				<div className="w-full max-w-md" data-testid="assistant-landing">
					{available === false ? (
						<Unavailable reason={status.data?.reason} />
					) : failed ? (
						<Callout tone="err" role="alert" title={t("bots.mainFailed")}>
							{describeError(failed, t)}
						</Callout>
					) : status.error ? (
						<LoadError query={status} />
					) : (
						<Skeleton variant="rows" count={4} />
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
	const current = useIndex((s) => s.threads[threadId]);
	const botId = current ? threadBotId(current) : PRIMARY_BOT_ID;
	const actions = useConversationActions({ threadId, botId, available });
	const side = useContext(HeroSideContext);
	// 宽屏右侧栏开着时，收起它的按钮在那边
	const wide = useBreakpoint() === "expanded";
	const error = actions.error;
	// omp 标题卡拆成 图标 + 标题 + 代码徽标（同线程页头）
	const card = current ? parseTitleCard(current.title) : undefined;
	const title = card
		? card.text || t("assistant.untitled")
		: t("assistant.title");
	// 助手记忆（M17）：工程记忆可用时，菜单里可切换本对话「不进助手记忆」（已写入的随之遗忘）
	const items: MenuItem[] = [
		actions.newItem,
		actions.archiveItem,
		...(actions.memoryItem ? [actions.memoryItem] : []),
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
						onClick={actions.openLibrary}
					/>
					<Menu
						items={items}
						trigger={(p) => (
							<IconButton icon="more" label={t("assistant.actions")} {...p} />
						)}
					/>
					{side && !(side.open && wide) && (
						<RailToggle
							open={side.open}
							waiting={side.waiting}
							onToggle={() => side.toggle()}
							className={TOGGLE_FLAT}
							size={16}
						/>
					)}
					{/* 对话框经 portal 渲染到 body，放在动作槽里只为就近持有状态 */}
					{actions.dialogs}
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
				{/* 头像与名字在页头上，这里不再重复 */}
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

/** 对话 + 右侧栏（见文件头），主线与旁支共用。`screen` 按给的参数渲染对话的 `ThreadScreen`。 */
function RailLayout({
	threadId,
	botId,
	main,
	available,
	screen,
}: {
	threadId: string;
	botId: string;
	main: boolean;
	available: boolean;
	screen: (opts: { edgeRight?: boolean; hidden?: boolean }) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const safeTop = useSafeTop();
	const chatRef = useRef<HTMLDivElement>(null);
	const sideRef = useRef<HTMLElement>(null);
	const sideOpen = useUi((s) => s.botSideOpen);
	const sideWidth = useUi((s) => s.botSideWidth);
	// 窄屏切到哪一页按对话记：换对话时回到聊天
	const [picked, setPicked] = useState<{ threadId: string; tab: MainTab }>({
		threadId,
		tab: "chat",
	});
	// 从对话里点开的线程：右侧栏收着也先露出来，窄屏盖住对话；关掉即恢复原样
	const besideId = useBeside(threadId);
	const { closeBeside } = uiStore.getState();
	const tab: MainTab =
		besideId !== null
			? "side"
			: picked.threadId === threadId
				? picked.tab
				: "chat";
	const setTab = (next: MainTab) => {
		closeBeside();
		setPicked({ threadId, tab: next });
	};
	const column = sideOpen || besideId !== null;
	const setColumn = (open: boolean) => {
		closeBeside();
		uiStore.getState().setBotSide(open);
	};
	const showChat = () => {
		if (bp !== "expanded" && !segments) setTab("chat");
	};
	const chatKey = useChatKey();
	useLayoutEffect(() => {
		if (chatKey) setPicked((cur) => ({ ...cur, tab: "chat" }));
	}, [chatKey]);
	const waiting = useBotWaiting(botId)?.length ?? 0;
	// 页头的开关：expanded 开合右列，窄屏在聊天与右侧栏之间切换；双段视口右段常驻，不给开关
	const heroSide: HeroSide | null = segments
		? null
		: bp === "expanded"
			? {
					open: column,
					toggle: () => setColumn(!column),
					waiting,
				}
			: {
					open: tab === "side",
					toggle: () => setTab(tab === "side" ? "chat" : "side"),
					waiting,
				};
	// 三种布局共用一棵树：旋转屏幕、折叠展开、调整窗口宽度时，输入框（光标、上传中的附件）与右侧栏里写到一半的内容不重建。
	// 双段：左段聊天，右段隔着铰链常驻右侧栏；expanded：右侧栏是右列，收起时聊天成为最右侧纸面；窄屏：右侧栏是盖住聊天的一页
	const tabbed = !segments && bp !== "expanded";
	const away = tabbed && tab === "side";
	const returning = useReturnMotion(away, tabbed, threadId);
	const sideShown = segments !== null || (tabbed ? away : column);
	useRailFocus(sideShown, chatRef, sideRef);
	// 能拖宽的右列（expanded 单段）
	const wide = !segments && !tabbed;
	const [computer, setComputer] = useComputerView({
		botId,
		beside: !tabbed,
		onOpen: () => {
			if (tabbed) setTab("side");
			else if (wide) setColumn(true);
			else closeBeside();
		},
	});
	// 收起右侧栏时电脑一起关掉，不在看不见的地方连着
	const wasShown = useRef(sideShown);
	useLayoutEffect(() => {
		if (wasShown.current && !sideShown) setComputer(null);
		wasShown.current = sideShown;
	}, [sideShown, setComputer]);
	// 放大的电脑铺满整页，盖住对话；对话照旧挂着
	const cover = !tabbed && sideShown && computer?.big === true;
	// 右侧栏首次露出后保持挂载：收起只用 hidden 退出布局，写到一半的内容不丢；从没露出过就不挂（省掉它的查询）
	const [sideFor, setSideFor] = useState<string | null>(null);
	if (sideShown && sideFor !== botId) setSideFor(botId);
	return (
		<HeroSideContext.Provider value={heroSide}>
			<div
				data-testid="assistant-page"
				className={`relative flex h-full min-w-0 flex-1 ${wide ? "@container" : ""}`}
			>
				{/* 切到右侧栏时聊天不用 display:none（虚拟列表会把在屏行测成 0），叠在原处、透明且 inert（同 Space 页） */}
				<div
					ref={chatRef}
					data-testid={tabbed ? "assistant-chat" : undefined}
					inert={away || cover}
					className={`flex h-full min-w-0 ${segments ? "" : "flex-1"} ${away ? "pointer-events-none absolute inset-0 opacity-0" : cover ? "invisible relative" : `relative ${returning}`}`}
					style={segments ? { width: segments.left, flex: "none" } : undefined}
				>
					<NativeHeaderContext.Provider value={!away}>
						{screen(
							tabbed
								? { hidden: away }
								: { edgeRight: !segments && !column, hidden: cover },
						)}
					</NativeHeaderContext.Provider>
					{/* 第一次对话的空状态叠在聊天区上，让出头像页头 */}
					{main && (
						<FirstRunEmpty botId={botId} threadId={threadId} top="top-28" />
					)}
				</div>
				{(sideShown || sideFor === botId) && (
					<aside
						ref={sideRef}
						data-testid="bot-side-column"
						aria-label={t("botSide.label")}
						hidden={!sideShown}
						// 收着时提问卡的数字键也不接
						inert={!sideShown}
						className={`h-full min-w-0 ${tabbed ? "flex-1" : cover ? "absolute inset-0 z-20" : segments ? "" : "relative ml-2 w-[var(--pw-eff)] shrink-0"}`}
						style={
							cover
								? undefined
								: segments
									? { marginLeft: segments.gap, flex: 1 }
									: wide
										? ({
												"--pw": `${sideWidth}px`,
												"--pw-eff": PANEL_W,
											} as CSSProperties)
										: undefined
						}
					>
						{wide && !cover && (
							<PanelResizer
								width={sideWidth}
								min={SIDE_MIN_WIDTH}
								onWidth={uiStore.getState().setBotSideWidth}
							/>
						)}
						<Sheet
							inset={wide}
							className={`h-full overflow-hidden ${wide && !cover ? DC_SHEET_RIGHT : ""}`}
						>
							<div
								className="h-full"
								// 铺到屏幕边上时：顶上让出状态栏，底部让出手势条与软键盘
								style={
									bp === "expanded"
										? undefined
										: {
												paddingTop: safeTop,
												paddingBottom:
													"max(var(--safe-bottom), var(--kb-inset))",
											}
								}
							>
								{/* 换 Bot 时备忘草稿、对话框等局部状态随之丢掉 */}
								<BotRail
									key={botId}
									botId={botId}
									threadId={threadId}
									main={main}
									available={available}
									compact={tabbed}
									beside={!tabbed}
									shown={sideShown}
									chrome={!tabbed}
									computer={computer}
									onComputer={(next) => {
										setComputer(next);
										if (next === null && computer?.direct) showChat();
									}}
									onChat={showChat}
									onMessage={() => {
										showChat();
										// 切回对话后再聚焦
										requestAnimationFrame(() =>
											chatRef.current
												?.querySelector<HTMLElement>(
													"textarea[data-draft-kept]",
												)
												?.focus(),
										);
									}}
									onClose={wide ? () => setColumn(false) : undefined}
								/>
							</div>
						</Sheet>
					</aside>
				)}
			</div>
		</HeroSideContext.Provider>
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
	// 是否主线只看索引，两种身份的布局不同：冷直达时索引还没到，先不订阅，免得换布局时退订重订、首窗补发两遍
	const identified = useIndex((s) => s.loaded || threadId in s.threads);
	const unavailable = status.data?.available === false;
	const reason = status.data?.reason;
	const bp = useBreakpoint();
	// 手机上的旁支对话：与线程页同一套三件玻璃（侧栏钮、两行标题胶囊、回主线的 Bot 头像钮）
	const branch = !main && bp === "compact";
	const header = useCallback(
		(layout: ScreenHeaderLayout) =>
			main ? (
				<BotHeroHeader
					layout={layout}
					threadId={threadId}
					botId={botId}
					available={!unavailable}
				/>
			) : branch ? (
				<BotBranchHeader
					layout={layout}
					threadId={threadId}
					botId={botId}
					available={!unavailable}
				/>
			) : (
				<AssistantHeader
					layout={layout}
					threadId={threadId}
					available={!unavailable}
				/>
			),
		[main, branch, threadId, botId, unavailable],
	);
	const screen = (opts: { edgeRight?: boolean; hidden?: boolean }) => (
		<ConversationThreadContext.Provider value={threadId}>
			<ThreadScreen
				beside
				threadId={threadId}
				variant="coordinator"
				disabled={unavailable}
				mainline={main}
				deferSubscribe={!identified}
				dockNotice={
					unavailable ? (
						<div className="px-3 pt-3">
							<Unavailable reason={reason} />
						</div>
					) : undefined
				}
				header={header}
				headerVeil={
					main
						? HERO[bp === "expanded" ? "wide" : "compact"].veil
						: branch
							? COMPACT_HEADER_VEIL
							: undefined
				}
				{...opts}
			/>
		</ConversationThreadContext.Provider>
	);
	return (
		<MainlineItems>
			<RailLayout
				threadId={threadId}
				botId={botId}
				main={main}
				available={!unavailable}
				screen={screen}
			/>
		</MainlineItems>
	);
}

/** 路由：`assistant/b/:botId`（Bot 的主线）与 `assistant/:threadId`（某个对话）。 */
export function AssistantPage(): ReactNode {
	const { threadId, botId } = useParams();
	const gone = useThreadGone(threadId ?? "");
	if (botId) return <BotLanding botId={botId} />;
	if (gone) return <NotFoundPage kind="thread" />;
	return threadId ? <AssistantThread threadId={threadId} /> : null;
}
