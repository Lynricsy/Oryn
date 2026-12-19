/**
 * Bot 主线的页头（手机、平板、桌面同一套）：左边圆形玻璃钮开侧栏；正中是 Bot 的头像，名字胶囊压住头像下沿，
 * 工作中胶囊里跟一段状态文字、头像外圈转一道光弧；点头像或名字打开 Bot 菜单（模型、思考档位、查看过程、新对话、
 * Bot 设置）；右边玻璃胶囊里是「现场」与「文件库」。模型选择器（含 `/model`）在页头下方、右缘对齐聊天纸面展开。
 * iOS 26+ 的 App（壳 bridge ≥ 20）里侧栏钮、名字胶囊、右胶囊与 Bot 菜单由原生 Liquid Glass 接管（lib/native-header.ts）：
 * 头像仍是网页画的（原生名字胶囊压住它的下沿、折射它），点头像转成打开原生菜单；原生显示稳了网页三件换成透明（仍可命中）。
 */
import {
	createContext,
	type ReactNode,
	useContext,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { createAssistantConversation } from "../../api/space-queries";
import { botSettingsPath } from "../../lib/bots";
import type { NativeSeg, NativeTool } from "../../lib/host";
import { intentGeneration, useIntentKey } from "../../lib/intent";
import {
	findMenuItem,
	nativeHeader,
	nativeItems,
	useHeaderCover,
	useHeaderTheme,
	useNativeHeaderActive,
	useNativeHeaderPart,
	useNativeHeroAvailable,
	useSlotFrame,
} from "../../lib/native-header";
import { useBreakpoint } from "../../lib/viewport";
import type { ScreenHeaderLayout } from "../../pages/ThreadPage";
import { useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { useModelName, useThinkingOptions } from "../composer/ComposerMeta";
import { ThreadModelPicker } from "../composer/ThreadModelPicker";
import { ChromeLead, WindowControls } from "../layout/WindowControls";
import { runTrayCommand } from "../thread/ModeBar";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../ui/glass";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Dialog, describeError, Menu, type MenuItem } from "../ui/primitives";
import { LevelGlyph } from "../ui/ThinkingDial";
import { useBotName } from "./bot-name";
import { LibraryPanel } from "./LibraryPanel";

/** 头像边长与页头纱高（px）：窄屏（compact / medium）与宽屏（expanded）。 */
export const HERO = {
	compact: { avatar: 60, veil: 104 },
	wide: { avatar: 52, veil: 96 },
} as const;

/** 「现场」开关：窄屏切标签、宽屏开合右列；双段视口右段常驻，不给开关（Context 为 null）。 */
export interface HeroSide {
	open: boolean;
	toggle(): void;
	/** 「现场」里等你的事数：大于 0 且没开着时带点 */
	waiting: number;
}

export const HeroSideContext = createContext<HeroSide | null>(null);

/**
 * 页头是否承载模型选择器（`uiStore` 的 `{ kind: "model" }`）：窄屏「现场」标签里另有一份页头，聊天那份仍挂着，
 * 只让聊天那份弹出，免得同一时间开出两个。
 */
export const HeroPickerContext = createContext(true);

/**
 * 这一份页头是否交给原生页头（iOS）：窄屏聊天与「现场」各挂一份页头，只让当前看得见的那份登记，
 * 切标签时原生页头原地不动（两份的位置与内容相同，只是「现场」钮的开合不同）。
 */
export const HeroNativeContext = createContext(true);

/** 右胶囊里的图标钮：52 宽、40 高，两枚之间留出呼吸感（同 iOS 系统工具栏的玻璃胶囊）。 */
const PILL_BTN =
	"relative inline-grid h-10 w-[52px] place-items-center rounded-full text-fg transition-colors duration-150 hover:bg-hover";

/** 头像框（头像 + 3px 内边距）外，光弧每边再多出的距离。 */
const ARC_GAP = 5;

export function BotHeroHeader({
	layout,
	threadId,
	botId,
	available,
}: {
	layout: ScreenHeaderLayout;
	threadId: string;
	botId: string;
	available: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const hero = HERO[bp === "expanded" ? "wide" : "compact"];
	const safeTop = layout.safeTop ?? 0;
	const sidebarCollapsed = useUi((s) => s.sidebarCollapsed);
	const side = useContext(HeroSideContext);
	const name = useBotName(botId);
	const thread = useIndex((s) => s.threads[threadId]);
	const { model, short } = useModelName(threadId);
	const thinking = useThinkingOptions(threadId);
	const inProcess = useUi((s) => s.processFor === threadId);
	const hostsPicker = useContext(HeroPickerContext);
	// 原生页头：只有本份在显示、壳收名字胶囊与工具胶囊时才登记（lib/native-header.ts）
	const heroAvailable = useNativeHeroAvailable();
	const heroOn = useContext(HeroNativeContext) && heroAvailable;
	const native = useNativeHeaderActive() && heroOn;
	const headerRef = useRef<HTMLElement>(null);
	const probeRef = useRef<HTMLSpanElement>(null);
	const leadRef = useRef<HTMLButtonElement>(null);
	const nameRef = useRef<HTMLSpanElement>(null);
	const toolsRef = useRef<HTMLDivElement>(null);
	const showLead = layout.sidebarToggle || sidebarCollapsed;
	const theme = useHeaderTheme(probeRef, heroOn);
	const leadFrame = useSlotFrame(leadRef, heroOn && showLead);
	const nameFrame = useSlotFrame(nameRef, heroOn);
	const toolsFrame = useSlotFrame(toolsRef, heroOn);
	// 不登记的那份（另一个标签里的）不探测遮挡：它的部件不带 data-native-slot，探测会把原生页头误判成被盖住
	useHeaderCover(
		headerRef,
		true,
		useUi((s) => !heroOn || s.sidebarOpen),
	);
	const picking = useUi((s) => hostsPicker && s.dialog?.kind === "model");
	const query = useUi((s) =>
		s.dialog?.kind === "model" ? s.dialog.query : undefined,
	);
	const [error, setError] = useState<unknown>(null);
	// aria-label 会盖掉子节点文字：等你的事数经 aria-describedby 作为描述读出
	const waitingId = useId();
	const showWaiting = side !== null && side.waiting > 0 && !side.open;
	// 记下是在哪个对话里打开的文件库：从面板里跳到别的对话后自动收起
	const [libraryFor, setLibraryFor] = useState<string | null>(null);
	const intentKey = useIntentKey();
	useLayoutEffect(() => {
		if (intentKey) setLibraryFor(null);
	}, [intentKey]);

	const state = thread?.state;
	const status =
		state === "working"
			? thread?.activity || t("botHero.working")
			: state === "awaiting_input"
				? t("botHero.waiting")
				: state === "provisioning"
					? t("botHero.starting")
					: state === "error"
						? t("botHero.error")
						: "";
	const spinning = state === "working" || state === "provisioning";

	const items: MenuItem[] = [
		{
			key: "model",
			leading: (
				<ModelLogo provider={model?.provider} model={model?.id} size={14} />
			),
			label: t("model.title"),
			hint: short,
			onSelect: () => uiStore.getState().open({ kind: "model" }),
		},
		...(thinking.reasons
			? [
					{
						key: "thinking",
						icon: "brain",
						label: t("botHero.thinking"),
						hint: thinking.effective
							? t(`model.levels.${thinking.effective}`, {
									defaultValue: thinking.effective,
								})
							: undefined,
						children: thinking.options.map((l) => ({
							key: l,
							label: t(`model.levels.${l}`, { defaultValue: l }),
							leading: <LevelGlyph level={l} size={14} />,
							checked: l === thinking.configured,
							onSelect: () =>
								void runTrayCommand(threadId, {
									type: "set_thinking_level",
									level: l as "auto",
								}),
						})),
					} satisfies MenuItem,
				]
			: []),
		{
			key: "process",
			icon: "list",
			label: inProcess
				? t("mainline.process.back")
				: t("mainline.process.open"),
			onSelect: () =>
				uiStore.getState().setProcess(inProcess ? null : threadId),
		},
		{
			key: "new",
			icon: "plus",
			label: t("assistant.new"),
			disabled: !available,
			onSelect: () => {
				setError(null);
				const generation = intentGeneration();
				createAssistantConversation({ botId }).then((th) => {
					if (generation === intentGeneration())
						navigate(`/assistant/${th.id}`);
				}, setError);
			},
		},
		{
			key: "settings",
			icon: "settings",
			label: t("botHero.settings"),
			onSelect: () => navigate(botSettingsPath(botId)),
		},
	];

	// ---- 原生页头的三件：菜单是同一份 items（宫格放过程 / 新对话 / 设置，模型与思考档位成一组）
	const byKey = new Map(items.map((i) => [i.key, i]));
	const pick = (keys: string[]): MenuItem[] =>
		keys.flatMap((k) => {
			const item = byKey.get(k);
			return item ? [item] : [];
		});
	const quick = pick(["process", "new", "settings"]);
	const group = pick(["model", "thinking"]).map((i) =>
		i.key === "model" ? { ...i, native: { icon: { symbol: "cpu" } } } : i,
	);
	const latestItems = useRef(items);
	latestItems.current = items;
	const failed = state === "error";
	const nativeMeta: NativeSeg[] =
		status && theme
			? [
					{
						text: status,
						icon: {
							dot: failed ? theme.palette.err : theme.palette.brand,
						},
						...(failed && { tone: "err" as const }),
					},
				]
			: [];
	const tools: NativeTool[] = [
		...(side
			? [
					{
						id: "side",
						symbol: "safari",
						label: t("botSide.toggle"),
						...(side.open && { on: true as const }),
						...(showWaiting && { dot: "accent" as const }),
					},
				]
			: []),
		{ id: "library", symbol: "folder", label: t("library.title") },
	];
	useNativeHeaderPart(
		"theme",
		theme && {
			...theme,
			text: { back: t("common.back"), close: t("common.close") },
		},
		heroOn,
	);
	useNativeHeaderPart(
		"lead",
		leadFrame && {
			frame: leadFrame,
			label: t("nav.sidebar"),
			onTap: () => uiStore.getState().toggleSidebar(),
		},
		heroOn,
	);
	useNativeHeaderPart(
		"title",
		nameFrame && {
			frame: nameFrame,
			key: threadId,
			text: name,
			meta: nativeMeta,
			marks: [],
			label: [name, ...nativeMeta.map((s) => s.text)].join(", "),
			pill: true,
			menu: {
				label: t("botHero.menu", { name }),
				// 不压暗：同线程页的标题菜单，压暗后玻璃只折射一片灰
				dim: false,
				quick: nativeItems(quick),
				status: [],
				groups: [nativeItems(group)],
			},
			onSelect: (id) => {
				const item = findMenuItem(latestItems.current, id);
				if (item && !item.disabled && !item.children) item.onSelect?.();
			},
		},
		heroOn,
	);
	useNativeHeaderPart(
		"tools",
		toolsFrame && {
			frame: toolsFrame,
			items: tools,
			onTap: (id) => {
				if (id === "side") side?.toggle();
				else if (id === "library") setLibraryFor(threadId);
			},
		},
		heroOn,
	);

	const frame = hero.avatar + 6;
	const arc = frame + ARC_GAP * 2;
	const r = arc / 2 - 1.5;
	const circumference = 2 * Math.PI * r;

	return (
		<header
			ref={headerRef}
			data-window-drag=""
			className="veil-host relative isolate shrink-0"
			style={{ height: hero.veil - 16 + safeTop, paddingTop: safeTop }}
		>
			<div
				aria-hidden
				className="veil"
				data-band={safeTop > 0 ? "" : undefined}
				style={{ height: layout.veil + safeTop }}
			>
				<i />
				<i />
				<i />
			</div>
			{heroOn && (
				// 原生页头的调色板：读这几个元素的计算颜色（useHeaderTheme）
				<span ref={probeRef} hidden>
					<i data-k="accent" className="text-accent-ink" />
					<i data-k="brand" style={{ color: "var(--brand)" }} />
					<i data-k="err" className="text-err" />
					<i data-k="warn" className="text-warn" />
					<i data-k="good" style={{ color: "var(--good)" }} />
					<i data-k="frost" style={{ color: "var(--frost)" }} />
				</span>
			)}
			<div
				className="absolute left-2 flex items-center gap-1.5 sm:left-3"
				style={{ top: safeTop + 8 }}
			>
				<ChromeLead show={layout.chromeLeft} />
				{showLead && (
					<button
						ref={leadRef}
						type="button"
						className={native ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
						data-sidebar-toggle=""
						data-native-slot={heroOn ? "lead" : undefined}
						aria-label={t("nav.sidebar")}
						aria-hidden={native || undefined}
						tabIndex={native ? -1 : undefined}
						onClick={() => uiStore.getState().toggleSidebar()}
					>
						<Icon name={layout.sidebarToggle ? "menu" : "sidebar"} size={18} />
					</button>
				)}
			</div>
			<div
				className="absolute left-1/2 flex -translate-x-1/2 flex-col items-center"
				style={{ top: safeTop + 8 }}
			>
				<Menu
					align="left"
					side="bottom"
					items={items}
					trigger={(p) => (
						<button
							type="button"
							data-testid="bot-hero"
							aria-label={t("botHero.menu", { name })}
							className="flex flex-col items-center rounded-2xl outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
							{...p}
							// 原生接管时点头像打开原生菜单（名字胶囊上的点按原生自己接住）
							onClick={
								native
									? () => {
											if (!nativeHeader.openTitleMenu()) p.onClick();
										}
									: p.onClick
							}
						>
							<span className="hero-av relative inline-grid place-items-center rounded-full p-[3px]">
								<AssistantAvatar
									size={hero.avatar}
									shape="circle"
									botId={botId}
								/>
								{spinning && (
									<svg
										aria-hidden
										data-testid="bot-hero-arc"
										width={arc}
										height={arc}
										className="agent-ring-spin pointer-events-none absolute"
										style={{ left: -ARC_GAP, top: -ARC_GAP }}
									>
										<circle
											cx={arc / 2}
											cy={arc / 2}
											r={r}
											fill="none"
											stroke="var(--accent)"
											strokeWidth={2.5}
											strokeLinecap="round"
											strokeDasharray={`${circumference * 0.3} ${circumference}`}
											className="agent-ring-arc"
										/>
									</svg>
								)}
							</span>
							<span
								ref={nameRef}
								data-testid="bot-hero-name"
								data-native-slot={heroOn ? "title" : undefined}
								aria-hidden={native || undefined}
								className={`${native ? "opacity-0" : "glass"} -mt-3 inline-flex h-[26px] max-w-[min(70vw,22rem)] items-center gap-1 rounded-full px-3 text-[13px]`}
							>
								<span className="shrink-0 font-semibold text-fg">{name}</span>
								{status && (
									<span
										aria-live="polite"
										className="ml-1 inline-flex min-w-0 items-center gap-1.5 border-border border-l pl-2 text-muted text-xs"
									>
										<span aria-hidden className="hero-status-dot" />
										<span className="min-w-0 truncate">{status}</span>
									</span>
								)}
							</span>
						</button>
					)}
				/>
			</div>
			{/* 选择器有 720px 宽：锚在页头整宽的一条上、右缘对齐聊天纸面，向左展开，不压到现场列 */}
			{picking && (
				<div
					className="absolute inset-x-2 h-0 sm:inset-x-3"
					style={{ top: safeTop + hero.veil - 16 }}
				>
					<ThreadModelPicker
						threadId={threadId}
						initialQuery={query}
						onClose={() => uiStore.getState().close()}
						side="bottom"
						align="end"
					/>
				</div>
			)}
			<div
				className="absolute right-2 flex items-center sm:right-3"
				style={{ top: safeTop + 8 }}
			>
				<div
					ref={toolsRef}
					data-native-slot={heroOn ? "tools" : undefined}
					aria-hidden={native || undefined}
					className={`${native ? "opacity-0" : "glass"} flex h-11 items-center rounded-full px-1`}
				>
					{side && (
						<button
							type="button"
							data-testid="bot-side-toggle"
							aria-label={t("botSide.toggle")}
							aria-describedby={showWaiting ? waitingId : undefined}
							aria-pressed={side.open}
							tabIndex={native ? -1 : undefined}
							className={`${PILL_BTN} ${side.open ? "bg-hover" : ""}`}
							onClick={() => side.toggle()}
						>
							<Icon name="compass" size={20} />
							{showWaiting && (
								<>
									<span id={waitingId} className="sr-only">
										{t("attention.entry", { count: side.waiting })}
									</span>
									<span
										aria-hidden
										data-testid="bot-side-dot"
										className="absolute top-2 right-3 h-1.5 w-1.5 rounded-full bg-accent"
									/>
								</>
							)}
						</button>
					)}
					<button
						type="button"
						aria-label={t("library.title")}
						tabIndex={native ? -1 : undefined}
						className={PILL_BTN}
						onClick={() => setLibraryFor(threadId)}
					>
						<Icon name="folder" size={20} />
					</button>
				</div>
				{layout.chromeRight && <WindowControls side="right" className="ml-1" />}
				{error ? (
					<span
						role="alert"
						className="absolute top-full right-0 mt-1 max-w-48 truncate text-err text-xs"
					>
						{describeError(error, t)}
					</span>
				) : null}
			</div>
			{/* 对话框经 portal 渲染到 body，放在页头里只为就近持有状态 */}
			<Dialog
				open={libraryFor === threadId}
				wide
				onClose={() => setLibraryFor(null)}
				title={t("library.title")}
			>
				<LibraryPanel threadId={threadId} />
			</Dialog>
		</header>
	);
}
