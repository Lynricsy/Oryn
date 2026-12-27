/**
 * Desktop 标签（M8 4.3）：orb 的 X11 桌面经 `/api/v1/orbs/<id>/desktop/ws`（noVNC）显示并可操作。
 *
 * 工具条（h-11，结构照 Portal）：Profile 菜单 + 连接状态点；弹性空白；可控制 / 仅观看开关；剪贴板；键盘（仅触屏）；
 * 更多（缩放「跟随面板 / 适应」、启动 / 关闭浏览器、重新连接）；全屏 / 退出全屏。任务栏（M25，{@link DesktopDock}）：
 * 面板宽度达到 {@link DOCK_INLINE_MIN} 时嵌在工具条中间，否则在舞台下方单独一行，尽量把高度留给舞台；
 * orbd 没有上报应用（旧 orbd）时没有任务栏，浏览器未运行时舞台中央给「启动浏览器」。
 * 工具条下按需一行 Profile 横幅：被占用（选只读或接管）、只读副本（含被接管）、装载失败（重试）、保存结果。
 * 横幅都压成紧凑的一两行：说明超出时截断，行尾给「展开」；面板够宽时 agent 请求的「完成」「跳过」放在标题行右侧。
 *
 * 何时连接：面板挂载、orb `ready`、`desktop.displayReady`、页面在前台四者同时成立；页面转入后台满 60 秒断开，回到前台再连。
 * 意外断开（关闭码不是 4401 / 4409 / 4410 / 4429）且仍满足条件：按 1、2、5 秒重试三次，之后显示「重新连接」。
 *
 * 键盘：舞台本身可 Tab 聚焦（noVNC 的画布是 tabIndex=-1，进不了 Tab 序列），在舞台上按 Enter 把焦点交给画布开始操作；
 * 在桌面里单独按一下 Ctrl+Alt（按下再松开，中间没有别的键）交还焦点到舞台，再 Tab 即可离开。
 *
 * 全屏：全屏的是整个面板（工具条、横幅、任务栏都在），不只是舞台：工具条上始终有「退出全屏」，agent 的请求在全屏里照样能作答，
 * 对话框挂进全屏元素（lib/modal.ts 的 overlayRoot）。键盘锁只锁 {@link LOCK_CODES}（不含 Esc 与 F11），Esc 总能直接退出全屏；
 * 全屏不可用（被拒绝、iOS）时退到面板最大化。
 *
 * 剪贴板（安全审查 F3）：本机 → 桌面只在用户往舞台粘贴（Ctrl/⌘+V 触发的 `paste` 事件）或在弹层里点「发送」时发送；
 * 桌面 → 本机只在弹层里点「复制到本机」时写入。不读、不写本机剪贴板的任何自动同步。
 * 舞台上的 Ctrl/⌘+V 总是在桌面里粘贴，但只在本机剪贴板的文字比上次粘贴时变了才先发过去：
 * 不然桌面里复制的内容、弹层刚发过去的文字，一按 Ctrl+V 就被本机剪贴板里的旧内容覆盖；本机剪贴板没有文字时也照常粘贴。
 * 这份记录跟着每条 VNC 连接（换屏、断线重连都重新记）：Xvnc 在发剪贴板的那条连接断开时就释放 CLIPBOARD，
 * 重连后桌面剪贴板已经空了，同一段本机文字必须重新发。
 * 弹层「发送到桌面」之后的那一次 Ctrl/⌘+V 只记下本机剪贴板、不发送，粘贴的是弹层里的文字。
 *
 * 触屏：手势由 noVNC 自带（单指点 = 左键、单指拖 = 左键拖、长按 = 右键、双指拖 = 滚动、捏合 = Ctrl+滚轮即页面缩放）；
 * 默认「适应」（远端分辨率不变、整块桌面等比缩进面板，不需要本地平移，agent 看到的桌面尺寸稳定）；也可切「跟随面板」让远端分辨率等于面板，
 * 网页按手机宽度排版、1:1 清晰；全屏与横屏能拿到更大的画面。软键盘打开时临时按「适应」缩放，远端分辨率不随键盘高度抖动。
 *
 * 触屏全屏页（宿主给了 `onBack` 且主指针是触屏）：面板不嵌在页面里，而是铺满整个视口（挂到 body）。顶栏只有
 * 「返回 · 状态 · 标题 · 应用 · 键盘 · 主按钮 · 更多」：主按钮在 agent 操作时是「接管」、用户操作时是「交还」；
 * 任务栏收成「应用」按钮（点了在舞台底部浮出，操作一次或点画面收起）；Profile、可控制 / 仅观看、剪贴板、缩放、
 * 浏览器启停、重新连接都在「更多」的底部弹层里。用户操作桌面（接管、作答 agent 的请求）期间临时按「跟随」缩放，
 * 偏好是「适应」时结束后（含返回、断开）还原远端分辨率（session.holdRemoteSize），agent 回到原来的桌面尺寸。
 *
 * 控制状态（orbd 权威，`Orb.desktop.control`，见 lib/desktop-ask.ts）：`agent` 时强制仅观看，横幅给「接管」；
 * `user` 时放开输入，横幅给「交还」，有输入时至多每 30 秒续期一次（orbd 10 分钟无续期自动交还）；
 * `ask` 时横幅显示 agent 的请求与「完成」「跳过」，作答与转录里的卡片是同一条 select 请求；持有控制时作答同时交还。
 *
 * 按屏（M45）：{@link OrbDesktop} 的 `screen` 缺省 `main`（取顶层 `orb.desktop`，线程 orb 的行为不变）；其余屏取 `orb.screens[]`
 * 里那一项的桌面镜像，控制状态、浏览器、Profile、应用与窗口都只作用于这块屏，请求带 `screen`。非 main 屏不等 `displayReady`
 * 就连接（连接会唤醒 park 的屏），没就绪时舞台显示「正在启动这块屏」，绝不显示别的屏；换屏即重建会话。
 */

import type { TFunction } from "i18next";
import {
	type ReactNode,
	type RefObject,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import type { Orb, Schemas } from "../../api/client";
import {
	useOrbBrowser,
	useOrbDesktopControl,
	useSaveOrbDesktopProfile,
} from "../../api/queries";
import { confirmAction } from "../../lib/confirm";
import {
	CONTROL_RENEW_MS,
	DESKTOP_ASK_DONE,
	DESKTOP_ASK_SKIP,
	deriveDesktopControl,
} from "../../lib/desktop-ask";
import {
	MAIN_SCREEN,
	type OrbScreenState,
	screenDesktop,
	screenOf,
} from "../../lib/desktop-screens";
import { useBreakpoint, useCoarsePointer } from "../../lib/viewport";
import { answerUi, wakeThread } from "../../state/actions";
import { uiStore, useDesktopScale, useUi } from "../../state/ui";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { useOrbOf } from "../thread/ThreadHeader";
import { Callout, StatusDot, type Tone } from "../ui/data";
import { Icon } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";
import {
	Button,
	Dialog,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
} from "../ui/primitives";
import { ClipboardBody, ClipboardPopover } from "./ClipboardPopover";
import { releaseStaleCapture } from "./capture";
import { DesktopDock } from "./DesktopDock";
import { KEYSYM, keysymOf } from "./keysym";
import { ProfileMenu, useOrbProfileChoice } from "./ProfileMenu";
import { AWAY_MS, usePageAway } from "./page-away";
import { profileErrorText, profileStatusText } from "./profile-status";
import { SoftKeyboard } from "./SoftKeyboard";
import {
	type DesktopSession,
	type DesktopStatus,
	openDesktopSession,
} from "./session";

/** 意外断开后的重试间隔（三次）。 */
export const RETRY_MS = [1000, 2000, 5000] as const;
/** 不重试的关闭码：吊销、旧 orbd、orb 已删除、观看者已满。 */
const FATAL = new Set([4401, 4409, 4410, 4429]);

const STATUS_TONE: Record<DesktopStatus, Tone> = {
	connecting: "warn",
	connected: "ok",
	closed: "neutral",
};

type KeyboardLock = {
	lock?(codes?: string[]): Promise<void>;
	unlock?(): void;
};

function keyboardApi(): KeyboardLock | undefined {
	return (navigator as Navigator & { keyboard?: KeyboardLock }).keyboard;
}

/**
 * 全屏时交给桌面的键（Keyboard Lock）：字母、数字、功能键与 Tab、Meta、Alt、方向键等，Ctrl+W、Ctrl+T、Alt+← 这类浏览器快捷键因此进桌面。
 * 不含 Escape 与 F11：Esc 总能退出全屏。锁了 Esc 要长按才退出，没人知道；有的网页壳（WebView）根本退不出来，输入全被桌面吞掉。
 */
const LOCK_CODES: string[] = [
	..."ABCDEFGHIJKLMNOPQRSTUVWXYZ".split("").map((c) => `Key${c}`),
	..."0123456789".split("").map((c) => `Digit${c}`),
	...[1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12].map((n) => `F${n}`),
	"Tab",
	"Backquote",
	"Backspace",
	"MetaLeft",
	"MetaRight",
	"AltLeft",
	"AltRight",
	"ContextMenu",
	"ArrowLeft",
	"ArrowRight",
	"ArrowUp",
	"ArrowDown",
	"Home",
	"End",
	"PageUp",
	"PageDown",
];

/** 面板宽度达到它时任务栏嵌进工具条（省出舞台下方一行），agent 请求的按钮放标题行右侧。 */
export const DOCK_INLINE_MIN = 640;

/** 元素宽度，随尺寸变化更新（没有 ResizeObserver 的环境只量一次）。 */
function useWidth(ref: RefObject<HTMLElement | null>): number {
	const [width, setWidth] = useState(0);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		setWidth(el.clientWidth);
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setWidth(el.clientWidth));
		ro.observe(el);
		return () => ro.disconnect();
	}, [ref]);
	return width;
}

/** 横幅里至多 `lines` 行的说明；放不下时行尾给「展开 / 收起」。 */
function ClampText({
	lines,
	className = "",
	children,
}: {
	lines: 1 | 2;
	className?: string;
	children: string;
}): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLParagraphElement>(null);
	const [open, setOpen] = useState(false);
	const [over, setOver] = useState(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 文字变了要重新量
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || open) return;
		const measure = () => setOver(el.scrollHeight > el.clientHeight + 1);
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(el);
		return () => ro.disconnect();
	}, [open, children]);
	return (
		<div className="flex items-end gap-2">
			<p
				ref={ref}
				className={`min-w-0 flex-1 whitespace-pre-wrap break-words ${open ? "" : lines === 1 ? "line-clamp-1" : "line-clamp-2"} ${className}`}
			>
				{children}
			</p>
			{(over || open) && (
				<button
					type="button"
					aria-expanded={open}
					className="shrink-0 rounded-sm font-medium underline-offset-2 hover:underline"
					onClick={() => setOpen((v) => !v)}
				>
					{open ? t("deskPanel.collapse") : t("deskPanel.expand")}
				</button>
			)}
		</div>
	);
}

/** 舞台遮罩：orb 不在 ready、桌面未就绪、连接失败或已满。 */
function StageCover({
	children,
	testId,
}: {
	children: ReactNode;
	testId: string;
}) {
	return (
		<div
			data-testid={testId}
			className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 rounded-lg bg-panel/85 p-6 text-center backdrop-blur-sm"
		>
			{children}
		</div>
	);
}

function OrbCover({
	orb,
	onWake,
	standalone,
}: {
	orb: Orb;
	onWake: () => Promise<unknown>;
	/** 不在线程里（Bot 的电脑）：启动失败的原因和「唤醒」就写在这里 */
	standalone: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const state = orb.state;
	const wake = (
		<>
			<Button
				variant="accent"
				icon="play"
				busy={busy}
				onClick={async () => {
					setBusy(true);
					setError(null);
					try {
						await onWake();
					} catch (e) {
						setError(e);
						setBusy(false);
					}
				}}
			>
				{t("deskPanel.wake")}
			</Button>
			<ErrorText error={error} />
		</>
	);
	if (state === "frozen" || state === "stopped")
		return (
			<StageCover testId="desktop-asleep">
				<OrbBead state={state} size={40} />
				<div className="space-y-1">
					<p className="font-medium text-fg text-sm">
						{standalone ? t(`orbState.${state}`) : t("deskPanel.asleep")}
					</p>
					{!standalone && (
						<p className="max-w-xs text-muted text-xs">
							{t("deskPanel.asleepHint")}
						</p>
					)}
				</div>
				{wake}
			</StageCover>
		);
	if (state === "failed")
		return (
			<StageCover testId="desktop-failed">
				<OrbBead state={state} size={40} />
				<p className="line-clamp-4 max-w-xs text-muted text-sm [overflow-wrap:anywhere]">
					{standalone
						? orb.failureReason || t("botSide.computerState.failed")
						: t("deskPanel.orbFailed")}
				</p>
				{standalone && wake}
			</StageCover>
		);
	return (
		<StageCover testId="desktop-starting">
			<OrbBead state={state} size={40} />
			<p className="flex items-center gap-2 text-muted text-sm">
				{state === "ready" ? (
					<>
						<Spinner size={12} />
						{t("deskPanel.displayStarting")}
					</>
				) : standalone ? (
					t(`orbState.${state}`)
				) : (
					t("deskPanel.orbStarting", { state: t(`orbState.${state}`) })
				)}
			</p>
		</StageCover>
	);
}

/** 关闭码 → 遮罩的标题与下一步说明；非 main 屏的 4409 是 orbd 不支持多屏。 */
function closedText(
	code: number | undefined,
	t: TFunction,
	screen: string,
): { title: string; hint: string } {
	switch (code) {
		case 4401:
			return {
				title: t("deskPanel.closed.revoked"),
				hint: t("deskPanel.closed.revokedHint"),
			};
		case 4409:
			return screen === MAIN_SCREEN
				? {
						title: t("deskPanel.closed.outdated"),
						hint: t("deskPanel.closed.outdatedHint"),
					}
				: {
						title: t("deskPanel.closed.screenOutdated"),
						hint: t("deskPanel.closed.screenOutdatedHint"),
					};
		case 4410:
			return {
				title: t("deskPanel.closed.deleted"),
				hint: t("deskPanel.closed.deletedHint"),
			};
		case 4429:
			return {
				title: t("deskPanel.closed.full"),
				hint: t("deskPanel.closed.fullHint"),
			};
		case 4502:
			return {
				title: t("deskPanel.closed.lost"),
				hint: t("deskPanel.closed.unreachableHint"),
			};
		case 4503:
			return {
				title: t("deskPanel.closed.lost"),
				hint: t("deskPanel.closed.unavailableHint"),
			};
		default:
			return {
				title: t("deskPanel.closed.lost"),
				hint: t("deskPanel.closed.networkHint"),
			};
	}
}

/** 非 main 屏还没就绪（M45）：连接已经在唤醒它，舞台只说「正在启动这块屏」。 */
function ScreenCover({ state }: { state: OrbScreenState }): ReactNode {
	const { t } = useTranslation();
	return (
		<StageCover testId="desktop-screen-starting">
			<p className="flex items-center gap-2 text-muted text-sm">
				<Spinner size={12} />
				{state === "failed"
					? t("deskPanel.screenRestarting")
					: t("deskPanel.screenStarting")}
			</p>
		</StageCover>
	);
}

function DesktopView({
	orb,
	screen,
	desktop,
	screenState,
	onWake,
	onAnswerAsk,
	onBack,
	viewMenu,
	pageHeader,
	onImmersive,
	rail,
}: {
	orb: Orb;
	/** 屏幕 id（`main` 或共享电脑上专职 Bot 的 shortId） */
	screen: string;
	/** 这块屏的桌面镜像（main 是顶层 `orb.desktop`） */
	desktop: NonNullable<Orb["desktop"]>;
	/** 非 main 屏的状态（`orb.screens[]`）；main 屏为 undefined */
	screenState: OrbScreenState | undefined;
	onWake: () => Promise<unknown>;
	onAnswerAsk: (
		ask: Schemas["OrbDesktopAsk"],
		value: string,
	) => Promise<boolean>;
	/** 给出即按触屏全屏页布局（见文件头），顶栏「返回」调它 */
	onBack?: () => void;
	/** 触屏全屏页顶栏最右边的视图菜单 */
	viewMenu?: ReactNode;
	/** 触屏全屏页最上面的 iOS 悬浮页头：接走返回、标题与视图菜单，状态与动作留在下面的工具条 */
	pageHeader?: ReactNode;
	/** 按全屏页布局时为真（卸载或换回时为假）：调用方撤掉被盖住的那份页头 */
	onImmersive?: (on: boolean) => void;
	/** Bot 右侧栏里的排法：画面在最上面，控件都在画面下面 */
	rail?: DesktopRail | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const immersive = onBack !== undefined;
	useLayoutEffect(() => {
		if (!immersive || !onImmersive) return;
		onImmersive(true);
		return () => onImmersive(false);
	}, [immersive, onImmersive]);
	const profile = desktop.profile;
	const controlPref = useUi((s) => s.desktopControl);
	const ctl = deriveDesktopControl(
		orb.state === "ready" ? desktop.control : undefined,
	);
	// agent 操作期间强制仅观看；其余时候按本地的「可控制 / 仅观看」偏好
	const control = controlPref && !ctl.locked;
	const ctlMut = useOrbDesktopControl(orb.id, screen);
	const [answered, setAnswered] = useState<string | null>(null);
	const scale = useDesktopScale();
	const coarse = useCoarsePointer();
	const away = usePageAway(AWAY_MS);
	const isMain = screen === MAIN_SCREEN;
	// 非 main 屏不等 displayReady：连接本身会把 park 的屏拉起（M45）
	const want =
		orb.state === "ready" && (desktop.displayReady || !isMain) && !away;
	// 非 main 屏没就绪：未连上之前舞台显示「正在启动这块屏」
	const screenPending =
		!isMain && (screenState !== "ready" || !desktop.displayReady);

	const stageRef = useRef<HTMLDivElement>(null);
	const rootRef = useRef<HTMLDivElement>(null);
	const wide = useWidth(rootRef) >= DOCK_INLINE_MIN;
	// 本面板正处于全屏
	const [fs, setFs] = useState(false);
	const screenRef = useRef<HTMLDivElement>(null);
	const sessionRef = useRef<DesktopSession | null>(null);
	const [status, setStatus] = useState<DesktopStatus>("closed");
	const [closeCode, setCloseCode] = useState<number | undefined>();
	const [nonce, setNonce] = useState(0);
	const [gaveUp, setGaveUp] = useState(false);
	const attemptRef = useRef(0);
	const [kbOpen, setKbOpen] = useState(false);
	const [remoteClip, setRemoteClip] = useState<string | null>(null);
	// 本机 → 桌面的去重（见文件头「剪贴板」），每条会话一份：seen = 这条连接上次粘贴时本机剪贴板里的文字；hold = 弹层刚发送过
	const localClip = useRef<{ seen: string | null; hold: boolean }>({
		seen: null,
		hold: false,
	});
	const [stageFocused, setStageFocused] = useState(false);
	const hintId = useId();
	const [notice, setNotice] = useState<string | null>(null);
	// 任务栏操作的错误，显示在横幅区
	const [dockError, setDockError] = useState<unknown>(null);
	// 全屏页：浮出的任务栏、「更多」与剪贴板弹层
	const [appsOpen, setAppsOpen] = useState(false);
	const [sheet, setSheet] = useState<"more" | "clip" | null>(null);

	const browser = useOrbBrowser(orb.id, screen);
	const save = useSaveOrbDesktopProfile(orb.id, screen);
	const choice = useOrbProfileChoice(
		orb.id,
		profile?.mode === "readonly" ? profile.id : undefined,
		screen,
	);

	// 全屏页里用户操作桌面（接管、作答 agent 的请求）期间临时「跟随」：网页按手机宽度排版、1:1 清晰；
	// 偏好是「适应」时结束后还原远端分辨率（见 session.holdRemoteSize）
	const operating =
		immersive && control && (ctl.state === "user" || ctl.state === "ask");
	// 会话里读最新偏好（会话只在连接条件变化时重建）
	// 侧栏里的画面很小：跟着它改分辨率，桌面就小得没法用，只缩放
	const thumb = rail !== undefined && !rail.fill && !fs;
	const expanded = useBreakpoint() === "expanded";
	const effectiveScale = kbOpen || thumb ? "fit" : operating ? "follow" : scale;
	const holdSize = operating && scale === "fit";
	// 软键盘打开时点画面不抢焦点，系统键盘不收起
	const kbActive = kbOpen && control;
	const prefs = useRef({ control, scale: effectiveScale, kbActive, holdSize });
	prefs.current = { control, scale: effectiveScale, kbActive, holdSize };
	// 续期：用户持有控制时，舞台上的输入至多每 CONTROL_RENEW_MS 发一次 take
	const renew = useRef({ held: ctl.userHeld, at: 0, send: () => {} });
	renew.current.held = ctl.userHeld;
	renew.current.send = () => ctlMut.mutate("take");

	// 离开可连接状态后重新计数，下次满足条件时重新给三次重试
	useEffect(() => {
		if (want) return;
		attemptRef.current = 0;
		setGaveUp(false);
		setStatus("closed");
		setCloseCode(undefined);
	}, [want]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: nonce 变化（重试 / 重新连接）时重建会话
	useEffect(() => {
		const el = screenRef.current;
		if (!want || gaveUp || !el) return;
		let alive = true;
		let timer: ReturnType<typeof setTimeout> | undefined;
		const s = openDesktopSession(
			el,
			orb.id,
			{
				onStatus: (st, code) => {
					if (!alive) return;
					setStatus(st);
					if (st === "connected") {
						attemptRef.current = 0;
						setCloseCode(undefined);
					} else if (st === "closed") {
						setCloseCode(code);
						if (code !== undefined && FATAL.has(code)) return;
						const n = attemptRef.current;
						const delay = RETRY_MS[n];
						if (delay === undefined) {
							setGaveUp(true);
							return;
						}
						attemptRef.current = n + 1;
						timer = setTimeout(() => setNonce((x) => x + 1), delay);
					}
				},
				// 只显示在弹层里；写本机剪贴板要用户点「复制到本机」
				onClipboard: (text) => {
					if (alive) setRemoteClip(text);
				},
			},
			screen,
		);
		s.setViewOnly(!prefs.current.control);
		s.setScale(prefs.current.scale);
		s.holdRemoteSize(prefs.current.holdSize);
		s.setFocusOnClick(!prefs.current.kbActive);
		// 新连接：Xvnc 已在上一条连接断开时释放了它发过去的剪贴板
		localClip.current = { seen: null, hold: false };
		sessionRef.current = s;
		return () => {
			alive = false;
			clearTimeout(timer);
			s.close();
			if (sessionRef.current === s) sessionRef.current = null;
		};
	}, [want, gaveUp, orb.id, screen, nonce]);

	useEffect(() => {
		sessionRef.current?.setViewOnly(!control);
	}, [control]);
	useEffect(() => {
		sessionRef.current?.setScale(effectiveScale);
	}, [effectiveScale]);
	// 在缩放之后：开启时改尺寸请求还没得到应答，关闭时已退出跟随（见 holdRemoteSize）
	useEffect(() => {
		sessionRef.current?.holdRemoteSize(holdSize);
	}, [holdSize]);

	// 浮出的任务栏：点画面收起
	useEffect(() => {
		const stage = stageRef.current;
		if (!appsOpen || !stage) return;
		const close = () => setAppsOpen(false);
		stage.addEventListener("pointerdown", close, true);
		return () => stage.removeEventListener("pointerdown", close, true);
	}, [appsOpen]);

	useEffect(() => {
		sessionRef.current?.setFocusOnClick(!kbActive);
	}, [kbActive]);

	useEffect(() => {
		const stage = stageRef.current;
		if (!stage) return;
		const onInput = () => {
			const r = renew.current;
			const now = Date.now();
			if (!r.held || now - r.at < CONTROL_RENEW_MS) return;
			r.at = now;
			r.send();
		};
		const kinds = ["pointerdown", "keydown", "wheel"] as const;
		for (const k of kinds) stage.addEventListener(k, onInput, true);
		return () => {
			for (const k of kinds) stage.removeEventListener(k, onInput, true);
		};
	}, []);

	// 横幅的「接管」与任务栏操作前的接管共用；失败时抛出（错误由 ctlMut.error 显示）
	const takeOverAsync = async () => {
		uiStore.getState().setDesktopControl(true);
		renew.current.at = Date.now();
		await ctlMut.mutateAsync("take");
	};
	const takeOver = () => void takeOverAsync().catch(() => {});
	// 「完成」「跳过」作答后一并交还控制（原来单独的「交还」合进来：做完的人不必再点一次）
	const answerAsk = async (value: string) => {
		const ask = ctl.ask;
		if (!ask) return;
		setAnswered(ask.requestId); // 送达之前不能再点
		if (!(await onAnswerAsk(ask, value))) {
			setAnswered(null);
			return;
		}
		if (ctl.userHeld) ctlMut.mutate("release");
	};

	// 舞台的键盘：Ctrl/⌘+V 让浏览器照常粘贴（不交给 noVNC），单独按一下 Ctrl+Alt 交还焦点。
	// 捕获阶段挂在舞台上，先于 noVNC 挂在画布上的按键处理。
	// 粘贴事件挂在 document 上：WebKit（Safari、macOS 客户端的 WKWebView）把 beforepaste / paste 派发给
	// 选区所在元素（之前在别处留下的选区或输入框光标），焦点在画布上也可能不经过舞台；且画布不可编辑时，
	// 只有 beforepaste 被 preventDefault，「粘贴」命令才可用，否则 ⌘V 根本不触发 paste。
	useEffect(() => {
		const stage = stageRef.current;
		if (!stage) return;
		// 这一轮 Ctrl+Alt 期间是否按过别的键（按过就不算「单独按一下」）
		let chord: "none" | "armed" | "spoiled" = "none";
		// 待完成的粘贴由哪个快捷键触发：Ctrl+V 的 Ctrl 已交给 noVNC、远端按着；⌘+V 的 ⌘ 在远端是按着的 Alt；
		// none = 没有快捷键（「编辑 → 粘贴」菜单等），远端没有按着修饰键。paste 是 keydown 的默认动作、先于任何
		// keyup，因此 paste 消费后与任何 keyup 时都清空，不会留给之后的菜单粘贴
		let pasteKey: "none" | "ctrl" | "meta" = "none";
		const isMod = (k: string) => k === "Control" || k === "Alt";
		// beforepaste 与 paste 必须同一判定：焦点或事件目标在桌面画面上（舞台本身获得焦点时不算：那是交还焦点后的状态）
		const forDesktop = (e: Event) =>
			prefs.current.control &&
			[e.target, document.activeElement].some(
				(n) => n instanceof Node && n !== stage && stage.contains(n),
			);
		const onKeyDown = (e: KeyboardEvent) => {
			if (e.target === stage) {
				if (e.key === "Enter") {
					e.preventDefault();
					sessionRef.current?.focus();
				}
				return;
			}
			if (isMod(e.key)) {
				if (e.ctrlKey && e.altKey && chord === "none") chord = "armed";
				return;
			}
			if (chord !== "none") chord = "spoiled";
			pasteKey = "none";
			if (
				prefs.current.control &&
				(e.ctrlKey || e.metaKey) &&
				!e.altKey &&
				(e.code === "KeyV" || e.key.toLowerCase() === "v")
			) {
				// 不让 noVNC 拦下（它会 preventDefault，浏览器就不派发 paste）；粘贴在 onPaste 里完成
				e.stopPropagation();
				pasteKey = e.ctrlKey ? "ctrl" : "meta";
			}
		};
		const onKeyUp = (e: KeyboardEvent) => {
			pasteKey = "none";
			if (!isMod(e.key)) return;
			const fire = chord === "armed";
			if (!e.ctrlKey && !e.altKey) chord = "none";
			else if (fire) chord = "spoiled";
			if (fire && e.target !== stage) stage.focus({ preventScroll: true });
		};
		const onBeforePaste = (e: Event) => {
			if (forDesktop(e)) e.preventDefault();
		};
		const onPaste = (e: ClipboardEvent) => {
			if (!forDesktop(e)) return;
			const text = e.clipboardData?.getData("text/plain") ?? "";
			e.preventDefault();
			const s = sessionRef.current;
			if (!s) return;
			const clip = localClip.current;
			if (clip.hold) clip.hold = false;
			else if (text && text !== clip.seen && !s.paste(text)) return;
			clip.seen = text;
			// Ctrl+V：远端已按着 Ctrl，补发 V 完成粘贴；
			// ⌘+V：⌘ 在远端是 Alt，先松开它再按 Ctrl+V；没有快捷键：完整按一次 Ctrl+V
			const key = pasteKey;
			pasteKey = "none";
			if (key === "ctrl") {
				s.sendKey(keysymOf("v"));
				return;
			}
			if (key === "meta") s.sendKey(KEYSYM.Alt_L, false);
			s.sendKey(KEYSYM.Control_L, true);
			s.sendKey(keysymOf("v"));
			s.sendKey(KEYSYM.Control_L, false);
		};
		stage.addEventListener("keydown", onKeyDown, true);
		stage.addEventListener("keyup", onKeyUp, true);
		document.addEventListener("beforepaste", onBeforePaste);
		document.addEventListener("paste", onPaste);
		return () => {
			stage.removeEventListener("keydown", onKeyDown, true);
			stage.removeEventListener("keyup", onKeyUp, true);
			document.removeEventListener("beforepaste", onBeforePaste);
			document.removeEventListener("paste", onPaste);
		};
	}, []);

	// 记下是否全屏；全屏结束时释放键盘锁。全屏里 noVNC 的鼠标捕获收不回来（见 capture.ts）：
	// 舞台上松开鼠标、退出全屏时兜底释放，免得退出后第一次点击被它的代理层吞掉
	useEffect(() => {
		const stage = stageRef.current;
		let last: MouseEventInit = {};
		const track = (e: MouseEvent) => {
			last = {
				clientX: e.clientX,
				clientY: e.clientY,
				screenX: e.screenX,
				screenY: e.screenY,
			};
		};
		const onUp = (e: MouseEvent) => {
			track(e);
			releaseStaleCapture({ ...last, button: e.button, buttons: e.buttons });
		};
		const onChange = () => {
			setFs(
				!!rootRef.current && document.fullscreenElement === rootRef.current,
			);
			if (document.fullscreenElement) return;
			keyboardApi()?.unlock?.();
			releaseStaleCapture(last);
		};
		document.addEventListener("fullscreenchange", onChange);
		// 捕获阶段：noVNC 在画布上拦下鼠标事件，不冒泡到舞台
		for (const t of ["pointerdown", "pointermove"] as const)
			stage?.addEventListener(t, track, true);
		for (const t of ["pointerup", "mouseup"] as const)
			stage?.addEventListener(t, onUp, true);
		return () => {
			document.removeEventListener("fullscreenchange", onChange);
			for (const t of ["pointerdown", "pointermove"] as const)
				stage?.removeEventListener(t, track, true);
			for (const t of ["pointerup", "mouseup"] as const)
				stage?.removeEventListener(t, onUp, true);
		};
	}, []);

	const toggleFullscreen = async () => {
		if (fs) {
			await document.exitFullscreen?.().catch(() => {});
			return;
		}
		const root = rootRef.current;
		if (root?.requestFullscreen && document.fullscreenEnabled !== false) {
			try {
				await root.requestFullscreen();
				// 让 Ctrl+W 等进桌面（不支持时忽略）；不锁 Esc，见 LOCK_CODES
				await keyboardApi()
					?.lock?.(LOCK_CODES)
					.catch(() => {});
				return;
			} catch {
				// 被拒绝：退到面板最大化
			}
		}
		uiStore.getState().togglePanelMax();
	};

	const reconnect = () => {
		attemptRef.current = 0;
		setGaveUp(false);
		setCloseCode(undefined);
		setNonce((x) => x + 1);
	};

	// 保存结果提示 4 秒后收起
	useEffect(() => {
		if (!notice) return;
		const timer = setTimeout(() => setNotice(null), 4000);
		return () => clearTimeout(timer);
	}, [notice]);

	const runSave = async () => {
		setNotice(null);
		try {
			const p = await save.mutateAsync();
			setNotice(t("deskPanel.saved", { revision: p.revision }));
		} catch {
			// 错误由 save.error 显示
		}
	};

	const shownStatus: DesktopStatus = want ? status : "closed";
	const running = desktop.browser === "running";
	// 有任务栏时，启动浏览器改由任务栏的 Chromium 图标负责
	const hasDock = (desktop.apps?.length ?? 0) > 0;
	const scaleItems: MenuItem[] = [
		// 两个缩放项也带图标：与下面的动作项文字左缘对齐
		{
			key: "follow",
			label: t("deskPanel.scale.follow"),
			icon: "monitor",
			checked: scale === "follow",
			onSelect: () => uiStore.getState().setDesktopScale("follow"),
		},
		{
			key: "fit",
			label: t("deskPanel.scale.fit"),
			icon: "minimize",
			checked: scale === "fit",
			onSelect: () => uiStore.getState().setDesktopScale("fit"),
		},
	];
	const moreItems: MenuItem[] = [
		...(thumb ? [] : scaleItems),
		running
			? {
					key: "browser",
					label: t("deskPanel.stopBrowser"),
					icon: "stop",
					disabled: browser.isPending || orb.state !== "ready",
					onSelect: () => browser.mutate(false),
				}
			: {
					key: "browser",
					label: t("deskPanel.startBrowser"),
					icon: "play",
					disabled:
						browser.isPending ||
						orb.state !== "ready" ||
						desktop.browser === "starting",
					onSelect: () => browser.mutate(true),
				},
		{
			key: "reconnect",
			label: t("deskPanel.reconnect"),
			icon: "refresh",
			disabled: !want,
			onSelect: reconnect,
		},
	];

	const closed = shownStatus === "closed" && want;
	const fatal = closeCode !== undefined && FATAL.has(closeCode);
	const showClosed = closed && (gaveUp || fatal);
	const text = closedText(closeCode, t, screen);

	// 回合中但最近没碰桌面时只说「工作中」：仍锁定输入（agent 随时可能操作），但不说它正在操作桌面
	const agentPill = ctl.agentUsing
		? t("deskPanel.control.agentPill")
		: t("deskPanel.control.workingPill");
	let controlBanner: ReactNode = null;
	if (ctl.state === "agent") {
		controlBanner = (
			<Callout
				tone="neutral"
				icon="robot"
				title={
					ctl.agentUsing
						? t("deskPanel.control.agentTitle")
						: t("deskPanel.control.workingTitle")
				}
				actions={
					<Button
						size="sm"
						variant="primary"
						icon="cursor"
						data-testid="desktop-take"
						busy={ctlMut.isPending}
						onClick={takeOver}
					>
						{t("deskPanel.control.take")}
					</Button>
				}
			>
				<ClampText lines={1}>
					{ctl.agentUsing
						? t("deskPanel.control.agentHint")
						: t("deskPanel.control.workingHint")}
				</ClampText>
			</Callout>
		);
	} else if (ctl.state === "user") {
		controlBanner = (
			<Callout
				tone="neutral"
				icon="cursor"
				title={t("deskPanel.control.userTitle")}
				actions={
					<Button
						size="sm"
						data-testid="desktop-release"
						pending={ctlMut.isPending}
						onClick={() => ctlMut.mutate("release")}
					>
						{t("deskPanel.control.release")}
					</Button>
				}
			>
				<ClampText lines={1}>{t("deskPanel.control.userHint")}</ClampText>
			</Callout>
		);
	} else if (ctl.state === "ask" && ctl.ask) {
		const done = answered === ctl.ask.requestId;
		const askActions = (
			<>
				<Button
					size="sm"
					variant="primary"
					icon="check"
					disabled={done}
					onClick={() => answerAsk(DESKTOP_ASK_DONE)}
				>
					{t("deskPanel.control.done")}
				</Button>
				<Button
					size="sm"
					disabled={done}
					onClick={() => answerAsk(DESKTOP_ASK_SKIP)}
				>
					{t("deskPanel.control.skip")}
				</Button>
			</>
		);
		controlBanner = (
			<div data-testid="desktop-ask">
				<Callout
					tone="accent"
					icon="monitor"
					role="status"
					title={t("deskPanel.control.askTitle", {
						kind: t(`deskPanel.control.kind.${ctl.ask.kind}`),
					})}
					// 够宽时按钮放标题行右侧，省出单独的一行
					actions={wide ? askActions : undefined}
				>
					<ClampText lines={2} className="text-fg">
						{ctl.ask.reason}
					</ClampText>
					<ClampText lines={1}>{t("deskPanel.control.askHint")}</ClampText>
					{!wide && (
						<div className="mt-1.5 flex flex-wrap gap-1.5">{askActions}</div>
					)}
				</Callout>
			</div>
		);
	}

	let banner: ReactNode = null;
	if (profile?.status === "in_use") {
		const heldBy = profile.heldBy;
		banner = (
			<Callout
				tone="warn"
				icon="browser"
				title={profileStatusText(profile, t).text}
				actions={
					<Button
						size="sm"
						onClick={() =>
							heldBy
								? choice.open({
										profileId: profile.id,
										profileName: profile.name,
										holder: heldBy,
									})
								: void choice.apply(profile.id)
						}
					>
						{t("deskPanel.banner.choose")}
					</Button>
				}
			>
				{t("deskPanel.banner.inUseHint", { name: profile.name })}
			</Callout>
		);
	} else if (profile?.status === "readonly") {
		banner = (
			<Callout
				tone="neutral"
				icon="eye"
				title={profileStatusText(profile, t).text}
				actions={
					<Button
						size="sm"
						pending={choice.pending}
						onClick={async () => {
							if (
								await confirmAction({
									title: t("deskPanel.banner.writeBackConfirm", {
										name: profile.name,
									}),
									body: t("deskPanel.banner.writeBackConfirmBody"),
									action: t("deskPanel.banner.writeBackAction"),
								})
							)
								void choice.apply(profile.id);
						}}
					>
						{t("deskPanel.banner.writeBack")}
					</Button>
				}
			>
				{profile.readonlyReason === "taken_over"
					? t("deskPanel.banner.takenOverHint")
					: t("deskPanel.banner.readonlyHint")}
			</Callout>
		);
	} else if (profile?.status === "error") {
		banner = (
			<Callout
				tone="err"
				icon="browser"
				title={t("deskPanel.banner.errorTitle", { name: profile.name })}
				actions={
					<Button
						size="sm"
						icon="refresh"
						pending={choice.pending}
						onClick={() =>
							void choice.apply(
								profile.id,
								profile.mode === "readonly" ? "readonly" : undefined,
							)
						}
					>
						{t("deskPanel.banner.retry")}
					</Button>
				}
			>
				{profileErrorText(profile.error, t)}
			</Callout>
		);
	}

	// 同一个任务栏：面板里按宽度放进工具条或舞台下方；全屏页里由「应用」浮出在舞台底部，操作一次即收起
	const dock = (
		<DesktopDock
			orbId={orb.id}
			screen={screen}
			desktop={desktop}
			controlLocked={ctl.locked}
			onTakeOver={takeOverAsync}
			onError={setDockError}
			placement={wide && !immersive && !rail ? "toolbar" : "bottom"}
			onAction={immersive ? () => setAppsOpen(false) : undefined}
		/>
	);

	// 全屏页的顶栏已有 agent / 用户操作的标题与主按钮，横幅区只留 agent 的请求
	// 侧栏里谁在操作写在画面下面那一行，也不出横幅；从侧栏放大到全屏页时，请求照样在横幅里
	const shownControl = (immersive ? ctl.state === "ask" : !rail)
		? controlBanner
		: null;
	const notes = (shownControl ||
		banner ||
		notice ||
		save.error ||
		choice.error ||
		ctlMut.error ||
		dockError !== null) && (
		<div
			className={`flex shrink-0 flex-col gap-1.5 ${rail ? "px-3 pb-2" : "border-border border-b px-2 py-2"}`}
		>
			{shownControl}
			{banner}
			{notice && (
				<Callout tone="ok" role="status">
					{notice}
				</Callout>
			)}
			<ErrorText
				error={
					save.error ??
					choice.error ??
					browser.error ??
					ctlMut.error ??
					dockError
				}
			/>
		</div>
	);

	const sendClip = (text: string) => {
		const sent = sessionRef.current?.paste(text) ?? false;
		if (sent) localClip.current.hold = true;
		return sent;
	};
	const clipDisabled = shownStatus !== "connected" || !control;

	const kbButton = coarse && (
		<IconButton
			data-testid="desktop-keyboard"
			icon="keyboard"
			box={immersive ? "md" : "sm"}
			label={kbOpen ? t("deskPanel.kb.hide") : t("deskPanel.kb.show")}
			active={kbOpen}
			disabled={!control}
			onClick={() => setKbOpen((v) => !v)}
		/>
	);

	const profileMenu = (
		<ProfileMenu
			orbId={orb.id}
			current={profile}
			proxy={desktop.proxy}
			browserRunning={running}
			choice={choice}
			onSave={() => void runSave()}
			saving={save.isPending}
			iconOnly={rail !== undefined}
		/>
	);

	const stage = (
		<div
			ref={stageRef}
			data-testid="desktop-stage"
			role="application"
			// biome-ignore lint/a11y/noNoninteractiveTabindex: 远端桌面是整块交互区；noVNC 画布 tabIndex=-1，舞台是键盘进入它的唯一入口
			tabIndex={0}
			aria-label={t("deskPanel.stage")}
			aria-describedby={hintId}
			onFocus={(e) => setStageFocused(e.target === e.currentTarget)}
			onBlur={() => setStageFocused(false)}
			// 画布铺满且没有圆角，它自己的焦点环会被舞台的圆角切掉四角：画布不画，改由舞台按自身圆角画（与舞台聚焦时同款外环）。
			// 舞台底色与外面的面板同为 --panel（远端根窗口也是这个色），只靠一圈细边框分隔；全屏页里舞台贴边铺满，不画边框
			className={
				immersive
					? "focus-inset relative h-full overflow-hidden bg-panel [&_canvas]:outline-none"
					: `focus-inset relative h-full overflow-hidden border-border bg-panel ${thumb ? "border-y" : "rounded-lg border"} has-[canvas:focus-visible]:outline-2 has-[canvas:focus-visible]:outline-[var(--ring)] has-[canvas:focus-visible]:outline-offset-2 [&_canvas]:outline-none`
			}
		>
			<div ref={screenRef} className="absolute inset-0" />
			<span id={hintId} className="sr-only">
				{t("deskPanel.stageHint")}
			</span>
			{stageFocused && shownStatus === "connected" && (
				<span
					data-testid="desktop-stage-hint"
					className="pointer-events-none absolute top-2 left-1/2 z-10 inline-flex -translate-x-1/2 items-center gap-1.5 whitespace-nowrap rounded-full bg-panel/85 px-2.5 py-0.5 text-2xs text-muted shadow-xs"
				>
					<Icon name="keyboard" size={11} aria-hidden />
					{t("deskPanel.stageHint")}
				</span>
			)}
			{/* 全屏页的顶栏标题已说明 agent 在操作，舞台上只标「仅观看」 */}
			{!control &&
				shownStatus === "connected" &&
				!(immersive && ctl.locked) && (
					<span
						data-testid="desktop-watching"
						className="pointer-events-none absolute top-2 left-2 z-10 inline-flex items-center gap-1 rounded-full bg-panel/85 px-2 py-0.5 text-2xs text-muted shadow-xs"
					>
						<Icon name={ctl.locked ? "robot" : "eye"} size={11} aria-hidden />
						{ctl.locked ? agentPill : t("deskPanel.watching")}
					</span>
				)}
			{orb.state !== "ready" || (isMain && !desktop.displayReady) ? (
				<OrbCover orb={orb} onWake={onWake} standalone={rail !== undefined} />
			) : showClosed ? (
				<StageCover testId="desktop-closed">
					<span className="grid h-11 w-11 place-items-center rounded-full bg-inset">
						<Icon name="monitor" size={20} className="text-faint" />
					</span>
					<div className="space-y-1">
						<p className="font-medium text-fg text-sm">{text.title}</p>
						<p className="max-w-xs text-muted text-xs">{text.hint}</p>
					</div>
					{closeCode !== 4409 && closeCode !== 4410 && closeCode !== 4401 && (
						<Button icon="refresh" onClick={reconnect}>
							{t("deskPanel.reconnect")}
						</Button>
					)}
				</StageCover>
			) : screenPending && shownStatus !== "connected" ? (
				<ScreenCover state={screenState ?? "parked"} />
			) : shownStatus === "connecting" || (shownStatus === "closed" && want) ? (
				<StageCover testId="desktop-connecting">
					<p className="flex items-center gap-2 text-muted text-sm">
						<Spinner size={12} />
						{t("deskPanel.connecting")}
					</p>
				</StageCover>
			) : shownStatus === "connected" && !running && !hasDock ? (
				<div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center">
					{desktop.browser === "starting" || browser.isPending ? (
						<p className="flex items-center gap-2 rounded-full bg-panel/85 px-3 py-1.5 text-muted text-sm shadow-xs">
							<Spinner size={12} />
							{t("deskPanel.browserStarting")}
						</p>
					) : (
						<Button
							variant="ghost"
							icon="browser"
							data-testid="desktop-start-browser"
							className="pointer-events-auto bg-panel/85 shadow-xs"
							onClick={() => browser.mutate(true)}
						>
							{t("deskPanel.startBrowser")}
						</Button>
					)}
				</div>
			) : null}
		</div>
	);

	const softKeyboard = kbOpen && control && (
		<SoftKeyboard
			onKey={(sym, down) => sessionRef.current?.sendKey(sym, down)}
		/>
	);

	if (immersive) {
		// agent 的请求时标题只说「桌面」：请求的事项与原因在下面的横幅里
		const title =
			ctl.state === "agent"
				? agentPill
				: ctl.state === "user"
					? t("deskPanel.control.userTitle")
					: t("rightPanel.tabs.desktop");
		const sheetItems: MenuItem[] = [
			{
				key: "control",
				label: control ? t("deskPanel.toWatch") : t("deskPanel.toControl"),
				icon: control ? "eye" : "cursor",
				disabled: ctl.locked,
				onSelect: () => uiStore.getState().setDesktopControl(!controlPref),
			},
			{
				key: "clipboard",
				label: t("deskPanel.clip.title"),
				icon: "clipboard",
				disabled: clipDisabled,
				onSelect: () => setSheet("clip"),
			},
			...moreItems,
		];
		return createPortal(
			<div
				ref={rootRef}
				data-testid="desktop-panel"
				data-immersive=""
				className={`fixed inset-0 z-40 flex flex-col bg-panel pr-safe pl-safe ${pageHeader ? "" : "pt-safe"}`}
				style={{
					paddingBottom: "max(var(--safe-bottom), var(--kb-inset))",
				}}
			>
				{pageHeader}
				<div
					role="toolbar"
					aria-label={t("deskPanel.toolbar")}
					data-window-drag=""
					className="flex h-12 shrink-0 items-center gap-1 border-border border-b px-1.5"
				>
					{!pageHeader && <ChromeLead />}
					{!pageHeader && (
						<IconButton
							data-testid="desktop-back"
							icon="back"
							label={t("deskPanel.back")}
							onClick={onBack}
						/>
					)}
					<span
						data-testid="desktop-status"
						data-state={shownStatus}
						className="ml-0.5 inline-flex shrink-0"
					>
						<StatusDot
							tone={STATUS_TONE[shownStatus]}
							pulse={shownStatus === "connecting"}
							label={t(`deskPanel.status.${shownStatus}`)}
						/>
					</span>
					<h2
						data-testid="desktop-title"
						className="min-w-0 flex-1 truncate px-1 font-semibold text-sm"
					>
						{/* 页头已写「桌面」：这里只在有人操作时说明，平时写连接状态 */}
						{pageHeader && (ctl.state === "idle" || ctl.state === "ask")
							? t(`deskPanel.status.${shownStatus}`)
							: title}
					</h2>
					{hasDock && (
						<IconButton
							data-testid="desktop-apps"
							icon="appWindow"
							label={t("deskPanel.apps")}
							active={appsOpen}
							onClick={() => setAppsOpen((v) => !v)}
						/>
					)}
					{kbButton}
					{ctl.state === "agent" ? (
						<Button
							variant="primary"
							icon="cursor"
							data-testid="desktop-take"
							className="ml-0.5"
							pending={ctlMut.isPending}
							onClick={takeOver}
						>
							{t("deskPanel.control.take")}
						</Button>
					) : ctl.state === "user" ? (
						<Button
							variant="primary"
							icon="check"
							data-testid="desktop-release"
							className="ml-0.5"
							pending={ctlMut.isPending}
							onClick={() => ctlMut.mutate("release")}
						>
							{t("deskPanel.control.release")}
						</Button>
					) : null}
					<IconButton
						data-testid="desktop-more"
						icon="more"
						label={t("deskPanel.more")}
						aria-haspopup="dialog"
						onClick={() => setSheet("more")}
					/>
					{!pageHeader && viewMenu}
					{!pageHeader && <ChromeTail />}
				</div>
				{notes}
				<div className="relative min-h-0 flex-1">
					{stage}
					{appsOpen && hasDock && (
						// 外层不拦触摸（不然盖住舞台底部一整条）；只有任务栏胶囊与窗口菜单接收输入
						<div
							data-testid="desktop-apps-tray"
							className="pointer-events-none absolute inset-x-0 bottom-1 z-20 [&_[role=menu]]:pointer-events-auto [&_[role=toolbar]]:pointer-events-auto"
						>
							{dock}
						</div>
					)}
				</div>
				{softKeyboard}
				<Dialog
					open={sheet === "more"}
					onClose={() => setSheet(null)}
					title={t("rightPanel.tabs.desktop")}
				>
					<div data-testid="desktop-sheet" className="flex flex-col gap-2">
						<div className="flex items-center justify-between gap-2">
							<span className="text-muted text-sm">
								{t("deskPanel.profile.title")}
							</span>
							{profileMenu}
						</div>
						<div className="-mx-2 flex flex-col">
							{sheetItems.map((item) => (
								<button
									key={item.key}
									type="button"
									data-testid={`desktop-sheet-${item.key}`}
									aria-pressed={item.checked}
									disabled={item.disabled}
									className="flex min-h-11 w-full items-center gap-3 rounded-lg px-2 text-left text-fg text-sm hover:bg-hover disabled:opacity-40"
									onClick={() => {
										setSheet(null);
										item.onSelect?.();
									}}
								>
									{item.icon && (
										<Icon
											name={item.icon}
											size={16}
											className="shrink-0 text-muted"
										/>
									)}
									<span className="min-w-0 flex-1 truncate">{item.label}</span>
									{item.checked && (
										<Icon
											name="check"
											size={14}
											weight="bold"
											className="shrink-0 text-accent-ink"
										/>
									)}
								</button>
							))}
						</div>
					</div>
				</Dialog>
				<Dialog
					open={sheet === "clip"}
					onClose={() => setSheet(null)}
					title={t("deskPanel.clip.title")}
				>
					<ClipboardBody
						remoteText={remoteClip}
						onSend={sendClip}
						disabled={clipDisabled}
					/>
				</Dialog>
				{choice.dialog}
			</div>,
			document.body,
		);
	}

	if (rail) {
		const asking = ctl.state === "ask" ? ctl.ask : undefined;
		const ready = orb.state === "ready";
		const who = asking
			? asking.reason
			: ctl.state === "user"
				? t("deskPanel.control.userTitle")
				: ctl.state === "agent"
					? agentPill
					: control
						? t("deskPanel.control.idle")
						: t("deskPanel.watching");
		// 小屏里换行往下排，铺满时并成画面下面的一行：两种只换样式，连接不重建
		return (
			<div
				ref={rootRef}
				className={`flex flex-col bg-panel ${thumb ? "" : "h-full min-h-0"}`}
				data-testid="desktop-panel"
				data-layout={thumb ? "rail" : "page"}
				data-fullscreen={fs || undefined}
				// 窄屏时外层已经让出软键盘
				style={expanded ? { paddingBottom: "var(--kb-inset, 0px)" } : undefined}
			>
				<div
					className={
						thumb ? "aspect-[16/10] shrink-0" : "min-h-0 flex-1 px-3 pt-3"
					}
				>
					{stage}
				</div>
				<div
					className={
						thumb
							? "flex flex-col gap-2 pt-2.5 pb-3"
							: "grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-3 px-3 pt-2 pb-2"
					}
				>
					<div
						role="toolbar"
						aria-label={t("deskPanel.toolbar")}
						className={`flex min-w-0 items-center gap-0.5 ${thumb ? "pr-2 pl-2.5" : ""}`}
					>
						{/* 换屏会重建这一块，全屏随之退出：全屏里不给 */}
						{(!fs && rail.screens) || <span className="flex-1" />}
						{profileMenu}
						<ClipboardPopover
							remoteText={remoteClip}
							disabled={clipDisabled}
							onSend={sendClip}
						/>
						{kbButton}
						<Menu
							side={thumb ? "bottom" : "top"}
							items={[
								{
									key: "control",
									label: control
										? t("deskPanel.toWatch")
										: t("deskPanel.toControl"),
									icon: control ? "eye" : "cursor",
									disabled: ctl.locked,
									onSelect: () =>
										uiStore.getState().setDesktopControl(!controlPref),
								},
								{
									key: "fullscreen",
									label: fs
										? t("deskPanel.exitFullscreen")
										: t("deskPanel.fullscreen"),
									icon: fs ? "minimize" : "maximize",
									onSelect: () => void toggleFullscreen(),
								},
								...moreItems,
							]}
							trigger={(p) => (
								<IconButton
									icon="more"
									box="sm"
									label={t("deskPanel.more")}
									{...p}
								/>
							)}
						/>
					</div>
					{ready && (
						<div
							data-testid="desktop-who"
							data-state={ctl.state}
							className={`flex min-w-0 items-center gap-2 ${thumb ? "min-h-8 pr-3 pl-4" : "order-3 justify-end"}`}
						>
							<span
								data-testid="desktop-status"
								data-state={shownStatus}
								className="sr-only"
							>
								{t(`deskPanel.status.${shownStatus}`)}
							</span>
							<div
								className={`min-w-0 text-sm ${thumb ? "flex-1" : "text-right"}`}
							>
								<div
									className={
										asking
											? "line-clamp-2 font-medium text-fg"
											: "truncate font-medium text-fg"
									}
									title={asking?.reason}
								>
									{who}
								</div>
								{(ctl.state === "user" || ctl.userHeld) && (
									<div className="truncate text-muted text-xs">
										{t("deskPanel.control.userPaused")}
									</div>
								)}
							</div>
							{asking ? (
								<>
									<Button
										size="sm"
										disabled={answered === asking.requestId}
										onClick={() => answerAsk(DESKTOP_ASK_SKIP)}
									>
										{t("deskPanel.control.skip")}
									</Button>
									<Button
										size="sm"
										variant="primary"
										disabled={answered === asking.requestId}
										onClick={() => answerAsk(DESKTOP_ASK_DONE)}
									>
										{t("deskPanel.control.done")}
									</Button>
								</>
							) : ctl.state === "user" ? (
								<Button
									size="sm"
									variant="primary"
									data-testid="desktop-release"
									pending={ctlMut.isPending}
									onClick={() => ctlMut.mutate("release")}
								>
									{t("deskPanel.control.release")}
								</Button>
							) : (
								<Button
									size="sm"
									data-testid="desktop-take"
									pending={ctlMut.isPending}
									onClick={takeOver}
								>
									{t("deskPanel.control.take")}
								</Button>
							)}
						</div>
					)}
					<div className={thumb ? "" : "order-2 [&>div]:pb-0"}>
						{ready && dock}
					</div>
				</div>
				{notes}
				{softKeyboard}
				{choice.dialog}
			</div>
		);
	}

	return (
		<div
			ref={rootRef}
			// 全屏时这一整块进顶层：底色自己画，不然是浏览器默认的黑底
			className="flex h-full min-h-0 flex-col bg-panel"
			data-testid="desktop-panel"
			data-fullscreen={fs || undefined}
			style={{
				paddingBottom: "max(var(--safe-bottom), var(--kb-inset))",
			}}
		>
			<div
				role="toolbar"
				aria-label={t("deskPanel.toolbar")}
				className="flex h-11 shrink-0 items-center gap-0.5 border-border border-b px-2"
			>
				{profileMenu}
				<span
					data-testid="desktop-status"
					data-state={shownStatus}
					className="ml-1 inline-flex shrink-0"
				>
					<StatusDot
						tone={STATUS_TONE[shownStatus]}
						pulse={shownStatus === "connecting"}
						label={t(`deskPanel.status.${shownStatus}`)}
					/>
				</span>
				<span className="min-w-2 flex-1" />
				{wide && (
					<>
						{dock}
						<span className="min-w-2 flex-1" />
					</>
				)}
				<IconButton
					data-testid="desktop-control"
					icon={control ? "cursor" : "eye"}
					box="sm"
					label={control ? t("deskPanel.toWatch") : t("deskPanel.toControl")}
					active={!control}
					disabled={ctl.locked}
					onClick={() => uiStore.getState().setDesktopControl(!controlPref)}
				/>
				<ClipboardPopover
					remoteText={remoteClip}
					disabled={clipDisabled}
					onSend={sendClip}
				/>
				{kbButton}
				<Menu
					items={moreItems}
					trigger={(p) => (
						<IconButton
							icon="more"
							box="sm"
							label={t("deskPanel.more")}
							{...p}
						/>
					)}
				/>
				<IconButton
					data-testid="desktop-fullscreen"
					icon={fs ? "minimize" : "maximize"}
					box="sm"
					label={fs ? t("deskPanel.exitFullscreen") : t("deskPanel.fullscreen")}
					active={fs}
					onClick={() => void toggleFullscreen()}
				/>
			</div>
			{notes}
			<div className="min-h-0 flex-1 p-2">{stage}</div>
			{!wide && dock}
			{softKeyboard}
			{choice.dialog}
		</div>
	);
}

/** Bot 右侧栏里的桌面（见 {@link DesktopView} 的 `rail`）。 */
export interface DesktopRail {
	/** 放大成整页：画面占满剩下的高度，控件并成一行 */
	fill: boolean;
	/** 换屏的那一排（共享电脑） */
	screens?: ReactNode;
}

/**
 * 以 orb 为参数的桌面内核（M19）：线程页的 {@link DesktopPanel} 与 Bot 的电脑（`assistant/ComputerLayer`）共用。
 * `screen`（M45）：看哪块屏，缺省 `main`；非 main 屏取 `orb.screens[]` 里那一项，还没上报过（第一次打开这块屏）时按已 park 处理，
 * 连接会把它建出来。`onWake`：orb 冻结 / 停机时遮罩上「唤醒」的动作；`onAnswerAsk`：作答 agent 的桌面请求。
 * `onBack`：给出且主指针是触屏时按触屏全屏页布局（见文件头），顶栏「返回」调它；省略时总是嵌在页面里。
 * `viewMenu`：全屏页盖住了面板自己的页头，手机线程页把切换视图的菜单放进顶栏最右边。
 * `pageHeader`、`onImmersive`：iOS 悬浮页头改由全屏页放在最上面，见 {@link DesktopView}。
 */
export function OrbDesktop({
	orb,
	screen = MAIN_SCREEN,
	onWake,
	onAnswerAsk,
	onBack,
	viewMenu,
	pageHeader,
	onImmersive,
	rail,
}: {
	orb: Orb | undefined;
	screen?: string;
	onWake: () => Promise<unknown>;
	onAnswerAsk: (
		ask: Schemas["OrbDesktopAsk"],
		value: string,
	) => Promise<boolean>;
	onBack?: () => void;
	viewMenu?: ReactNode;
	pageHeader?: ReactNode;
	onImmersive?: (on: boolean) => void;
	rail?: DesktopRail | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const immersive = useCoarsePointer() && onBack !== undefined;
	if (!orb || orb.state === "deleted")
		return (
			<EmptyState icon="monitor" title={t("deskPanel.orbGone")}>
				{!rail && t("deskPanel.orbGoneHint")}
			</EmptyState>
		);
	if (!orb.desktop)
		return (
			<EmptyState icon="monitor" title={t("deskPanel.unsupported")}>
				{!rail && t("deskPanel.unsupportedHint")}
			</EmptyState>
		);
	const entry = screen === MAIN_SCREEN ? undefined : screenOf(orb, screen);
	const desktop = screenDesktop(orb, screen) ?? PARKED_DESKTOP;
	return (
		// 换 orb、换屏或换布局即重建：会话、重试计数与剪贴板都属于这块屏，舞台元素随布局换了一个
		<DesktopView
			key={`${orb.id}/${screen}/${immersive ? "page" : "panel"}`}
			orb={orb}
			screen={screen}
			desktop={desktop}
			screenState={
				screen === MAIN_SCREEN ? undefined : (entry?.state ?? "parked")
			}
			onWake={onWake}
			onAnswerAsk={onAnswerAsk}
			onBack={immersive ? onBack : undefined}
			viewMenu={viewMenu}
			pageHeader={pageHeader}
			onImmersive={onImmersive}
			rail={rail}
		/>
	);
}

/** 还没上报过的非 main 屏：按已 park 的空桌面显示，连接时由服务端拉起。 */
const PARKED_DESKTOP: NonNullable<Orb["desktop"]> = {
	displayReady: false,
	browser: "stopped",
};

/** 触屏全屏页的「返回」：回到对话（窄屏切回 agent 标签；宽屏面板换回信息标签，转录本来就在旁边）。 */
function leaveDesktop() {
	const ui = uiStore.getState();
	if (ui.threadTab !== "agent") ui.setThreadTab("agent");
	else ui.setPanelTab("info");
}

export default function DesktopPanel({
	threadId,
	viewMenu,
	pageHeader,
	onImmersive,
}: {
	threadId: string;
	orbId?: string;
	viewMenu?: ReactNode;
	pageHeader?: ReactNode;
	onImmersive?: (on: boolean) => void;
}): ReactNode {
	const orb = useOrbOf(threadId);
	return (
		<OrbDesktop
			orb={orb}
			onWake={() => wakeThread(threadId)}
			onAnswerAsk={(ask, value) =>
				answerUi(ask.threadId, {
					type: "extension_ui_response",
					id: ask.requestId,
					value,
				})
			}
			onBack={leaveDesktop}
			viewMenu={viewMenu}
			pageHeader={pageHeader}
			onImmersive={onImmersive}
		/>
	);
}
