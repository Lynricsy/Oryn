/**
 * 手机上的 Bot 旁支对话页头（非主线的助手对话，compact）：与线程页同一套浮在转录上的三件玻璃——
 * 左侧栏圆钮；中间两行标题胶囊（标题卡图标 + 标题 / 所属 Bot + 它此刻的状态）；右边是 Bot 的头像圆钮，点了回到它的主线，
 * 主线里有等你的事时带点、右下角标示「返回」。其余操作都在点标题打开的标题菜单里：宫格（新对话、文件库、归档）、
 * 状态块（回到主线、模型、思考档位）与「不进助手记忆」。
 *
 * iOS 26+ 的 App 里三件与标题菜单由原生 Liquid Glass 接管（lib/native-header.ts）：侧栏钮与标题胶囊同线程页；
 * 头像钮登记成只有一枚钮的工具胶囊，头像交给原生画（`NativeTool.avatar`，壳 bridge ≥ 21）。旧壳或头像还没准备好时
 * 头像钮仍是网页画的，侧栏钮与标题胶囊照样原生。
 */
import { type ReactNode, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useAttention } from "../../api/attention-queries";
import { useBotIdentity } from "../../api/identity-queries";
import { botPath } from "../../lib/bots";
import type { NativeIcon, NativeSeg, NativeTool } from "../../lib/host";
import { useNativeAvatar } from "../../lib/native-avatar";
import {
	findMenuItem,
	glyphHex,
	isDark,
	nativeItems,
	useHeaderCover,
	useHeaderTheme,
	useNativeAvatarAvailable,
	useNativeHeaderActive,
	useNativeHeaderAvailable,
	useNativeHeaderPart,
	useSlotFrame,
} from "../../lib/native-header";
import { glyphTile, useNerdMask } from "../../lib/nerd-mask";
import { usePresence } from "../../lib/presence";
import { parseTitleCard } from "../../lib/title";
import type { ScreenHeaderLayout } from "../../pages/ThreadPage";
import { useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { useModelName, useThinkingOptions } from "../composer/ComposerMeta";
import { ChromeLead, WindowControls } from "../layout/WindowControls";
import { MENU_MS, type Row, TitleMenu } from "../thread/CompactThreadHeader";
import { runTrayCommand } from "../thread/ModeBar";
import { StatusDot } from "../ui/data";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../ui/glass";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { describeError, type MenuItem } from "../ui/primitives";
import { LevelGlyph } from "../ui/ThinkingDial";
import { useBotName } from "./bot-name";
import { useConversationActions } from "./conversation-actions";

/** 头像钮里头像的边长（44px 圆钮四周各留 4）。 */
const AVATAR = 36;

export function BotBranchHeader({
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
	const safeTop = layout.safeTop ?? 0;
	const thread = useIndex((s) => s.threads[threadId]);
	const name = useBotName(botId);
	const { avatar } = useBotIdentity(botId);
	const waiting = useAttention(botId).data?.waiting.length ?? 0;
	const actions = useConversationActions({ threadId, botId, available });
	const { model, short } = useModelName(threadId);
	const thinking = useThinkingOptions(threadId);
	const [open, setOpen] = useState(false);
	// 页头在切对话时被复用：标题菜单是上一个对话的，立刻收起（渲染期重置，不留一帧旧菜单）
	const [menuThread, setMenuThread] = useState(threadId);
	if (menuThread !== threadId) {
		setMenuThread(threadId);
		setOpen(false);
	}
	const menu = usePresence(open, MENU_MS);
	const headerRef = useRef<HTMLElement>(null);
	const leadRef = useRef<HTMLButtonElement>(null);
	const capsuleRef = useRef<HTMLButtonElement>(null);
	const toolsRef = useRef<HTMLButtonElement>(null);
	const probeRef = useRef<HTMLSpanElement>(null);
	const waitingId = useId();
	const native = useNativeHeaderActive();
	const nativeOn = useNativeHeaderAvailable();
	const nativeAvatar = useNativeAvatar(avatar, useNativeAvatarAvailable());
	// 头像钮只在壳能画头像、且头像已准备好时交给原生；否则网页自己画（侧栏钮与标题胶囊照样原生）
	const toolsOn = nativeAvatar !== null;
	const theme = useHeaderTheme(probeRef, nativeOn);
	const dark = theme?.dark ?? isDark();
	const leadFrame = useSlotFrame(leadRef, nativeOn);
	const titleFrame = useSlotFrame(capsuleRef, nativeOn);
	const toolsFrame = useSlotFrame(toolsRef, toolsOn);
	useHeaderCover(
		headerRef,
		true,
		useUi((s) => nativeOn && s.sidebarOpen),
	);

	const card = parseTitleCard(thread?.title ?? "");
	const titleMask = useNerdMask(card.icon, nativeOn);
	const title = card.text || t("assistant.untitled");
	const state = thread?.state;
	const failed = state === "error";
	const status =
		state === "working"
			? thread?.activity || t("botHero.working")
			: state === "awaiting_input"
				? t("botHero.waiting")
				: state === "provisioning"
					? t("botHero.starting")
					: failed
						? t("botHero.error")
						: "";
	const back = t("botBranch.backToMain", { name });
	const waitingText = t("attention.entry", { count: waiting });
	const goMain = () => navigate(botPath(botId));

	const quick: MenuItem[] = [
		actions.newItem,
		{
			key: "library",
			icon: "folder",
			label: t("library.title"),
			onSelect: actions.openLibrary,
		},
		actions.archiveItem,
	];
	const statusRows: Row[] = [
		{
			key: "main",
			leading: <AssistantAvatar size={16} shape="circle" botId={botId} />,
			label: back,
			...(waiting > 0 && { sub: waitingText }),
			native: {
				icon: { symbol: "arrow.uturn.left" },
				...(waiting > 0 && { sub: { text: waitingText }, dot: "accent" }),
			},
			onSelect: goMain,
		},
		{
			key: "model",
			leading: (
				<ModelLogo provider={model?.provider} model={model?.id} size={14} />
			),
			label: t("model.title"),
			...(short && { sub: short }),
			native: {
				icon: { symbol: "cpu" },
				...(short && { sub: { text: short } }),
			},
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
					} satisfies Row,
				]
			: []),
	];
	const groups: MenuItem[][] = actions.memoryItem ? [[actions.memoryItem]] : [];

	// ---- 原生页头：第二行是「⑂ Bot 名 · ● 状态」，标题卡图标同线程页
	const nativeMeta: NativeSeg[] = [
		{ text: name, icon: { symbol: "arrow.triangle.branch" } },
		...(status && theme
			? [
					{
						text: status,
						icon: { dot: failed ? theme.palette.err : theme.palette.brand },
						...(failed && { tone: "err" as const }),
					},
				]
			: []),
	];
	const titleIcon: NativeIcon | undefined =
		nativeOn && card.icon
			? glyphTile(card.icon, titleMask, glyphHex(dark))
			: undefined;
	const error = actions.error ? describeError(actions.error, t) : undefined;
	const latestMenu = useRef({ quick, statusRows, groups });
	latestMenu.current = { quick, statusRows, groups };
	const tools: NativeTool[] = nativeAvatar
		? [
				{
					id: "main",
					symbol: "bubble.left.and.bubble.right",
					label: back,
					avatar: nativeAvatar,
					badge: "arrow.uturn.left",
					...(waiting > 0 && { dot: "accent" as const }),
				},
			]
		: [];
	useNativeHeaderPart(
		"theme",
		theme && {
			...theme,
			text: { back: t("common.back"), close: t("common.close") },
		},
	);
	useNativeHeaderPart(
		"lead",
		leadFrame && {
			frame: leadFrame,
			label: t("nav.sidebar"),
			onTap: () => uiStore.getState().toggleSidebar(),
		},
	);
	useNativeHeaderPart(
		"title",
		titleFrame && {
			frame: titleFrame,
			key: threadId,
			text: title,
			icon: titleIcon,
			error,
			meta: nativeMeta,
			marks: [],
			label: [title, ...nativeMeta.map((s) => s.text)].join(", "),
			menu: {
				label: t("titleMenu.label", { title }),
				// 不压暗：同线程页的标题菜单，压暗后玻璃只折射一片灰
				dim: false,
				quick: nativeItems(quick),
				status: nativeItems(statusRows),
				groups: groups.map((g) => nativeItems(g)),
			},
			onSelect: (id) => {
				const m = latestMenu.current;
				const all: MenuItem[] = [
					...m.quick,
					...m.statusRows,
					...m.groups.flat(),
				];
				const item = findMenuItem(all, id);
				if (item && !item.disabled && !item.children) item.onSelect?.();
			},
		},
	);
	useNativeHeaderPart(
		"tools",
		toolsFrame && {
			frame: toolsFrame,
			items: tools,
			onTap: (id) => {
				if (id === "main") goMain();
			},
		},
		toolsOn,
	);

	const close = (refocus: boolean) => {
		setOpen(false);
		if (refocus) capsuleRef.current?.focus({ preventScroll: true });
	};
	const toolsNative = native && toolsOn;

	return (
		<header
			ref={headerRef}
			data-window-drag=""
			data-testid="bot-branch-header"
			className="veil-host relative isolate flex shrink-0 items-center gap-2 px-3 pb-2"
			style={{ paddingTop: safeTop > 0 ? safeTop : 8 }}
		>
			<div
				aria-hidden
				className="veil"
				data-band={safeTop > 0 ? "" : undefined}
				style={{ height: safeTop > 0 ? safeTop + 8 : layout.veil }}
			>
				<i />
				<i />
				<i />
			</div>
			{/* 原生页头的调色板：读这几个元素的计算颜色（useHeaderTheme） */}
			<span ref={probeRef} hidden>
				<i data-k="accent" className="text-accent-ink" />
				<i data-k="brand" style={{ color: "var(--brand)" }} />
				<i data-k="err" className="text-err" />
				<i data-k="warn" className="text-warn" />
				<i data-k="good" style={{ color: "var(--good)" }} />
				<i data-k="frost" style={{ color: "var(--frost)" }} />
			</span>
			<ChromeLead show={layout.chromeLeft} />
			<button
				ref={leadRef}
				type="button"
				data-native-slot="lead"
				aria-label={t("nav.sidebar")}
				title={t("nav.sidebar")}
				aria-hidden={native || undefined}
				tabIndex={native ? -1 : undefined}
				className={native ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
				data-sidebar-toggle=""
				onClick={() => uiStore.getState().toggleSidebar()}
			>
				<Icon name="sidebar" size={19} />
			</button>
			{menu.mounted && (
				// 遮罩在页头这一层：侧栏钮、头像钮一起压暗，标题胶囊（下面的 z-20 一组）留在遮罩之上
				<button
					type="button"
					aria-label={t("common.close")}
					tabIndex={-1}
					onClick={() => close(false)}
					className={`fixed inset-0 z-10 cursor-default bg-scrim backdrop-blur-[2px] transition-opacity duration-150 ${menu.shown ? "opacity-100" : "opacity-0"}`}
				/>
			)}
			<div className={`relative min-w-0 flex-1 ${menu.mounted ? "z-20" : ""}`}>
				<button
					ref={capsuleRef}
					type="button"
					data-testid="branch-title"
					data-native-slot="title"
					aria-haspopup="menu"
					aria-expanded={open}
					aria-hidden={native || undefined}
					tabIndex={native ? -1 : undefined}
					title={title}
					onClick={() => setOpen((v) => !v)}
					className={`${native ? "opacity-0" : "glass"} relative flex h-[46px] w-full flex-col items-center justify-center rounded-full px-4 transition-[scale] duration-150 active:scale-[0.98]`}
				>
					<span className="flex max-w-full items-center gap-1.5 font-semibold text-[15px] leading-5 tracking-tight">
						{card.icon && (
							<span
								aria-hidden
								data-title-glyph="card"
								className="title-glyph inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-xs text-[11px] leading-none"
							>
								{card.icon}
							</span>
						)}
						<span className="min-w-0 truncate">{title}</span>
					</span>
					{error ? (
						<span
							role="alert"
							className="max-w-full truncate text-[11.5px] text-err leading-4"
						>
							{error}
						</span>
					) : (
						<span
							data-testid="branch-meta"
							className={`flex max-w-full items-center gap-1.5 overflow-hidden text-[11.5px] leading-4 ${failed ? "text-err" : "text-muted"}`}
						>
							<span className="inline-flex shrink-0 items-center gap-1">
								<Icon name="branch" size={11} className="shrink-0 opacity-80" />
								{name}
							</span>
							{status && (
								<>
									<span aria-hidden className="text-ghost">
										·
									</span>
									{failed ? (
										<StatusDot tone="err" />
									) : (
										<span aria-hidden className="hero-status-dot" />
									)}
									<span aria-live="polite" className="min-w-0 truncate">
										{status}
									</span>
								</>
							)}
						</span>
					)}
				</button>
				{menu.mounted && (
					<TitleMenu
						key={threadId}
						shown={menu.shown}
						label={title}
						quick={quick}
						status={statusRows}
						groups={groups}
						onClose={close}
					/>
				)}
			</div>
			<button
				ref={toolsRef}
				type="button"
				data-testid="branch-main"
				data-native-slot={toolsOn ? "tools" : undefined}
				aria-label={back}
				aria-describedby={waiting > 0 ? waitingId : undefined}
				aria-hidden={toolsNative || undefined}
				tabIndex={toolsNative ? -1 : undefined}
				className={toolsNative ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
				onClick={goMain}
			>
				<AssistantAvatar size={AVATAR} shape="circle" botId={botId} />
				<span
					aria-hidden
					className="absolute right-0 bottom-0 inline-grid h-[18px] w-[18px] place-items-center rounded-full bg-panel text-fg ring-1 ring-border"
				>
					<Icon name="reply" size={11} />
				</span>
				{waiting > 0 && (
					<>
						<span id={waitingId} className="sr-only">
							{waitingText}
						</span>
						<span
							aria-hidden
							data-testid="branch-main-dot"
							className="absolute top-0 right-0 h-2.5 w-2.5 rounded-full bg-accent ring-2 ring-panel"
						/>
					</>
				)}
			</button>
			{layout.chromeRight && <WindowControls side="right" className="ml-1" />}
			{actions.dialogs}
		</header>
	);
}
