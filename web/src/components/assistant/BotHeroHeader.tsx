/**
 * Bot 主线的页头（手机、平板、桌面同一套）：左边圆形玻璃钮开侧栏；正中是 Bot 的头像，名字胶囊压住头像下沿，
 * 工作中胶囊里跟一段状态文字、头像外圈转一道光弧；点头像开右侧栏，点名字打开 Bot 菜单（`useHeroMenu`）；右边的玻璃
 * 胶囊也是右侧栏开关，角上写等你的件数。宽屏右侧栏开着时头像、名字与开关都在那边，这里不画。模型选择器（含 `/model`）在页头下方、右缘对齐聊天纸面展开。
 * iOS 26+ 的 App（壳 bridge ≥ 20）里侧栏钮、名字胶囊、右胶囊与 Bot 菜单由原生 Liquid Glass 接管（lib/native-header.ts）：
 * 头像仍是网页画的（原生名字胶囊压住它的下沿、折射它），原生显示稳了网页三件换成透明（仍可命中）。
 */
import { createContext, type ReactNode, useContext, useRef } from "react";
import { useTranslation } from "react-i18next";
import type { NativeSeg, NativeTool } from "../../lib/host";
import {
	findMenuItem,
	NativeHeaderContext,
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
import { ThreadModelPicker } from "../composer/ThreadModelPicker";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { RailToggle, TOGGLE_FLOAT } from "../rail/RailToggle";
import {
	GLASS_PILL,
	GLASS_PILL_BTN,
	ROUND_GLASS,
	ROUND_GLASS_HIDDEN,
} from "../ui/glass";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { describeError, Menu, type MenuItem } from "../ui/primitives";
import { useBotName } from "./bot-name";
import { useHeroMenu } from "./hero-menu";

/** 头像边长与页头纱高（px）：窄屏（compact / medium）与宽屏（expanded）。 */
export const HERO = {
	compact: { avatar: 60, veil: 104 },
	wide: { avatar: 52, veil: 96 },
} as const;

/** 右侧栏开关：窄屏切到整页、宽屏开合右列；双段视口右段常驻，不给开关（Context 为 null）。 */
export interface HeroSide {
	open: boolean;
	toggle(): void;
	/** 等你的事数：大于 0 且没开着时写在开关角上 */
	waiting: number;
}

export const HeroSideContext = createContext<HeroSide | null>(null);

/** 头像框（头像 + 3px 内边距）外，光弧每边再多出的距离。 */
const ARC_GAP = 5;

function HeroAvatar({
	botId,
	size,
	spinning,
	label,
	onClick,
}: {
	botId: string;
	size: number;
	spinning: boolean;
	label: string;
	onClick?: () => void;
}): ReactNode {
	const arc = size + 6 + ARC_GAP * 2;
	const r = arc / 2 - 1.5;
	const circumference = 2 * Math.PI * r;
	const face = (
		<span className="hero-av relative inline-grid place-items-center rounded-full p-[3px]">
			<AssistantAvatar size={size} shape="circle" botId={botId} />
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
	);
	// 比别的页头高（到 88px），通知横幅再往下让（NotificationToasts）
	if (!onClick) return <span data-tall-header="">{face}</span>;
	return (
		<button
			type="button"
			data-testid="bot-hero-avatar"
			data-tall-header=""
			aria-label={label}
			title={label}
			className="rounded-full outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
			onClick={onClick}
		>
			{face}
		</button>
	);
}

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
	const bp = useBreakpoint();
	const wide = bp === "expanded";
	const hero = HERO[wide ? "wide" : "compact"];
	const safeTop = layout.safeTop ?? 0;
	const sidebarCollapsed = useUi((s) => s.sidebarCollapsed);
	const side = useContext(HeroSideContext);
	const name = useBotName(botId);
	const thread = useIndex((s) => s.threads[threadId]);
	const { items, sheet, error } = useHeroMenu({ threadId, botId, available });
	// 宽屏右侧栏开着时头像和名字都在那边，这里不再画一遍
	const showHero = !(side?.open && wide);
	// 原生页头：只有本份在显示、壳收名字胶囊与工具胶囊时才登记（lib/native-header.ts）
	const heroAvailable = useNativeHeroAvailable();
	const heroOn = useContext(NativeHeaderContext) && heroAvailable;
	const native = useNativeHeaderActive() && heroOn;
	const headerRef = useRef<HTMLElement>(null);
	const probeRef = useRef<HTMLSpanElement>(null);
	const leadRef = useRef<HTMLButtonElement>(null);
	const nameRef = useRef<HTMLSpanElement>(null);
	const toolsRef = useRef<HTMLDivElement>(null);
	const showLead = layout.sidebarToggle || sidebarCollapsed;
	const theme = useHeaderTheme(probeRef, heroOn);
	const leadFrame = useSlotFrame(leadRef, heroOn && showLead);
	const nameFrame = useSlotFrame(nameRef, heroOn && showHero);
	const toolsFrame = useSlotFrame(
		toolsRef,
		heroOn && showHero && side !== null,
	);
	// 不登记的那份（另一个标签里的）不探测遮挡：它的部件不带 data-native-slot，探测会把原生页头误判成被盖住
	useHeaderCover(
		headerRef,
		true,
		useUi((s) => !heroOn || s.sidebarOpen),
	);
	const picking = useUi((s) => s.dialog?.kind === "model");
	const query = useUi((s) =>
		s.dialog?.kind === "model" ? s.dialog.query : undefined,
	);
	const showWaiting = side !== null && side.waiting > 0 && !side.open;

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
						symbol: "sidebar.right",
						label: t("rail.open"),
						...(side.open && { on: true as const }),
						...(showWaiting && { dot: "accent" as const }),
					},
				]
			: []),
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
			},
		},
		heroOn,
	);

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
				className="absolute left-3 flex items-center gap-1.5"
				style={{ top: safeTop + 8 }}
			>
				<ChromeLead />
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
						<Icon name="sidebar" size={19} />
					</button>
				)}
			</div>
			{showHero && (
				<div
					className="absolute left-1/2 flex -translate-x-1/2 flex-col items-center"
					style={{ top: safeTop + 8 }}
				>
					<HeroAvatar
						botId={botId}
						size={hero.avatar}
						spinning={spinning}
						label={t("botHero.openRail", { name })}
						// 右侧栏常驻（双段视口）时头像不是按钮
						onClick={side ? () => side.toggle() : undefined}
					/>
					<Menu
						align="left"
						side="bottom"
						items={items}
						sheet={sheet}
						trigger={(p) => (
							<button
								type="button"
								data-testid="bot-hero"
								aria-label={t("botHero.menu", { name })}
								className="relative -mt-3 rounded-full outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
								{...p}
								// 原生接管时名字胶囊由原生画，菜单也用原生那份
								onClick={
									native
										? () => {
												if (!nativeHeader.openTitleMenu()) p.onClick();
											}
										: p.onClick
								}
							>
								<span
									ref={nameRef}
									data-testid="bot-hero-name"
									data-native-slot={heroOn ? "title" : undefined}
									aria-hidden={native || undefined}
									className={`${native ? "opacity-0" : "glass"} inline-flex h-[26px] max-w-[min(70vw,22rem)] items-center gap-1 rounded-full px-3 text-[13px]`}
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
									<Icon
										name="chevronDown"
										size={11}
										aria-hidden
										className="shrink-0 text-faint"
									/>
								</span>
							</button>
						)}
					/>
				</div>
			)}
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
				className={`absolute flex items-center ${wide ? "right-2 gap-1" : "right-3"}`}
				style={{ top: safeTop + 8 }}
			>
				{side && showHero && (
					<div
						ref={toolsRef}
						data-native-slot={heroOn ? "tools" : undefined}
						aria-hidden={native || undefined}
						className={
							wide ? "flex" : `${native ? "opacity-0" : "glass"} ${GLASS_PILL}`
						}
					>
						<RailToggle
							open={side.open}
							waiting={side.waiting}
							onToggle={() => side.toggle()}
							tabIndex={native ? -1 : undefined}
							className={wide ? TOGGLE_FLOAT : GLASS_PILL_BTN}
							size={wide ? 16 : 20}
						/>
					</div>
				)}
				<ChromeTail />
				{error ? (
					<span
						role="alert"
						className="absolute top-full right-0 mt-1 max-w-48 truncate text-err text-xs"
					>
						{describeError(error, t)}
					</span>
				) : null}
			</div>
		</header>
	);
}
