/**
 * Desktop 标签（M8 4.3）：orb 的 X11 桌面经 `/api/v1/orbs/<id>/desktop/ws`（noVNC）显示并可操作。
 *
 * 三种排法，同一套状态：
 * - 侧栏里：画面在最上面、占满宽，控件都在画面下面（线程的右侧栏与 Bot 的电脑，见 {@link DesktopRail}）。画面太小点不准，
 *   线程里点它是放大；要操作先「接管」。请求（`desktop_ask_user`）在线程里是画面上面的一张卡。
 * - 电脑上放大：画面铺满，控件和任务栏浮在上下两条里；画面四周有空就一直在，挡住画面时才收起，指针到边上再出来。
 *   Bot 的电脑放大后仍把控件排在画面下面一行。
 * - 触屏上放大（给了 `onBack` 且主指针是触屏）：挂到 body 铺满视口，按钮在两边（横屏）或上下（竖屏），画面不被挡住。
 *   远端分辨率不变，手指当触控板用（见 RemotePad、touchpad.ts）；手机上同时请系统横过来（lib/landscape.ts）。
 * 任务栏（M25，{@link DesktopDock}）：orbd 没有上报应用（旧 orbd）时没有，浏览器未运行时舞台中央给「启动浏览器」。
 * Profile 横幅按需一条：被占用（选只读或接管）、只读副本（含被接管）、装载失败（重试）、保存结果。
 * 断开、休眠时画面处压暗：连着时的最后一帧还在，上面写一句和一个动作。
 *
 * 何时连接：面板挂载、orb `ready`、`desktop.displayReady`、页面在前台四者同时成立；页面转入后台满 60 秒断开，回到前台再连。
 * 意外断开（关闭码不是 4401 / 4409 / 4410 / 4429）且仍满足条件：按 1、2、5 秒重试三次，之后显示「重新连接」。
 *
 * 键盘：舞台本身可 Tab 聚焦（noVNC 的画布是 tabIndex=-1，进不了 Tab 序列），在舞台上按 Enter 把焦点交给画布开始操作；
 * 在桌面里单独按一下 Ctrl+Alt（按下再松开，中间没有别的键）交还焦点到舞台，再 Tab 即可离开。
 *
 * 全屏：全屏的是整个面板（控件、横幅、任务栏都在），不只是舞台：agent 的请求在全屏里照样能作答，
 * 对话框挂进全屏元素（lib/modal.ts 的 overlayRoot）。键盘锁只锁 {@link LOCK_CODES}（不含 Esc 与 F11），Esc 总能直接退出全屏；
 * 全屏不可用（被拒绝、iOS）时退到面板最大化。
 *
 * 剪贴板（安全审查 F3）：本机 → 桌面只在用户往舞台粘贴（Ctrl/⌘+V 触发的 `paste` 事件）或在弹层里点「发送」时发送；
 * 桌面 → 本机只在弹层里点「复制到本机」时写入。不读、不写本机剪贴板的任何自动同步。
 * 舞台上的 Ctrl/⌘+V 总是在桌面里粘贴，但只在本机剪贴板的文字比上次粘贴时变了才先发过去：
 * 不然桌面里复制的内容、弹层刚发过去的文字，一按 Ctrl+V 就被本机剪贴板里的旧内容覆盖；本机剪贴板没有文字时也照常粘贴。
 * 同一显示实例重连沿用记录，避免旧文字覆盖桌面刚复制的图片。显示重建、换屏或旧版重连则重新记。
 * 弹层「发送到桌面」之后的那一次 Ctrl/⌘+V 只记下本机剪贴板、不发送，粘贴的是弹层里的文字。
 *
 * 软键盘打开时临时按「适应」缩放，远端分辨率不随键盘高度抖动。
 *
 * 控制状态（orbd 权威，`Orb.desktop.control`，见 lib/desktop-ask.ts）：`agent` 时强制仅观看，给「接管」；
 * `user` 时放开输入，给「交还」，有输入时至多每 30 秒续期一次（orbd 10 分钟无续期自动交还）；
 * `ask` 时写明 agent 要你做什么：先「我来登录」（即接管），再「完成」；作答与转录里的卡片是同一条 select 请求，持有控制时作答同时交还。
 *
 * 按屏（M45）：{@link OrbDesktop} 的 `screen` 缺省 `main`（取顶层 `orb.desktop`，线程 orb 的行为不变）；其余屏取 `orb.screens[]`
 * 里那一项的桌面镜像，控制状态、浏览器、Profile、应用与窗口都只作用于这块屏，请求带 `screen`。非 main 屏不等 `displayReady`
 * 就连接（连接会唤醒 park 的屏），没就绪时舞台显示「正在启动这块屏」，绝不显示别的屏；换屏即重建会话。
 */

import type { TFunction } from "i18next";
import {
	type ReactNode,
	type PointerEvent as ReactPointerEvent,
	useCallback,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useBoxOfOrb } from "../../api/box-queries";
import type { Orb, Schemas } from "../../api/client";
import {
	useBrowserProfiles,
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
import {
	canTurn,
	isPhone,
	turnBack,
	turnTo,
	useLandscape,
} from "../../lib/landscape";
import { holdsDesktop } from "../../lib/reload-page";
import { parseTitleCard } from "../../lib/title";
import { useBreakpoint, useCoarsePointer } from "../../lib/viewport";
import { answerUi, wakeThread } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { uiStore, useDesktopScale, useUi } from "../../state/ui";
import { BoxStartLink } from "../boxes/BoxStartLink";
import { StartFailed } from "../thread/StartFailed";
import { useOrbOf } from "../thread/ThreadHeader";
import { ActionPanel, ActionSheet, type PanelAction } from "../ui/ActionPanel";
import { Callout } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";
import {
	Button,
	Dialog,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	Spinner,
} from "../ui/primitives";
import { ClipboardBody, ClipboardPopover } from "./ClipboardPopover";
import { releaseStaleCapture } from "./capture";
import { AskFace, DeskAskCard } from "./DeskAskCard";
import { DesktopDock } from "./DesktopDock";
import { KEYSYM, keysymOf } from "./keysym";
import { ProfileMenu, useOrbProfileChoice } from "./ProfileMenu";
import { ProfileHero, ProfilePage } from "./ProfilePages";
import { AWAY_MS, usePageAway } from "./page-away";
import { profileErrorText, profileStatusText } from "./profile-status";
import { RemotePad, type RemotePadHandle } from "./RemotePad";
import { SoftKeyboard } from "./SoftKeyboard";
import {
	type DesktopSession,
	type DesktopStatus,
	openDesktopSession,
} from "./session";
import { Typer } from "./typer";
import "./desktop.css";
import "../rail/rail.css";

/** 意外断开后的重试间隔（三次）。 */
export const RETRY_MS = [1000, 2000, 5000] as const;
/** 不重试的关闭码：吊销、旧 orbd、orb 已删除、观看者已满。 */
const FATAL = new Set([4401, 4409, 4410, 4429]);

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

/** 舞台遮罩：orb 不在 ready、桌面未就绪、连接失败或已满。画面压暗，字是白的。 */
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
			className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-2.5 overflow-hidden bg-[#0b0e12]/70 p-4 backdrop-blur-[6px] text-center text-white"
		>
			{children}
		</div>
	);
}

function OrbCover({
	orb,
	onWake,
	standalone,
	start,
}: {
	orb: Orb;
	onWake: () => Promise<unknown>;
	/** 代替「唤醒」的入口（box 只由 Boxes 页启停） */
	start?: ReactNode;
	/** 不在线程里（Bot 的电脑）；线程里启动失败由 `StartFailed` 说 */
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
				<p className="font-semibold text-[17px]">
					{start
						? t("boxes.off")
						: standalone
							? t(`orbState.${state}`)
							: t("deskPanel.asleep")}
				</p>
				{start ?? wake}
			</StageCover>
		);
	if (state === "failed")
		return (
			<StageCover testId="desktop-failed">
				<OrbBead state={state} size={32} />
				<p className="line-clamp-4 max-w-xs text-sm [overflow-wrap:anywhere]">
					{orb.failureReason || t("botSide.computerState.failed")}
				</p>
				{wake}
			</StageCover>
		);
	return (
		<StageCover testId="desktop-starting">
			<OrbBead state={state} size={32} />
			<p className="flex items-center gap-2 text-sm">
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
			<p className="flex items-center gap-2 text-sm">
				<Spinner size={12} />
				{state === "failed"
					? t("deskPanel.screenRestarting")
					: t("deskPanel.screenStarting")}
			</p>
		</StageCover>
	);
}

/** 连着时那张画布：断开、休眠、换排法重连时垫在遮罩下面，不闪成空白。只留最近一块屏的。 */
let lastFrame: { key: string; canvas: HTMLCanvasElement } | null = null;

function keepFrame(key: string, target: HTMLElement) {
	const canvas = target.querySelector("canvas");
	if (canvas) lastFrame = { key, canvas };
}

function StillFrame({
	frameKey,
	on,
}: {
	frameKey: string;
	on: boolean;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		const from = lastFrame;
		if (!on || !el || from?.key !== frameKey || !from.canvas.width) return;
		const copy = document.createElement("canvas");
		copy.width = from.canvas.width;
		copy.height = from.canvas.height;
		copy.getContext("2d")?.drawImage(from.canvas, 0, 0);
		copy.className = "h-full w-full object-contain grayscale";
		el.append(copy);
		return () => copy.remove();
	}, [on, frameKey]);
	return <div ref={ref} aria-hidden className="absolute inset-0" />;
}

/** 触屏全屏页上的一格按钮：图标在上，字在下。 */
function Cell({
	icon,
	label,
	testId,
	main = false,
	pressed,
	disabled = false,
	title,
	onClick,
}: {
	icon: IconName;
	label: string;
	testId: string;
	/** 现在该按的那一个 */
	main?: boolean;
	pressed?: boolean;
	disabled?: boolean;
	title?: string | undefined;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			className="desk-cell"
			data-testid={testId}
			data-main={main ? "" : undefined}
			aria-pressed={pressed}
			disabled={disabled}
			title={title}
			onClick={onClick}
		>
			<Icon name={icon} size={20} aria-hidden />
			{label}
		</button>
	);
}

const BARS_MS = 2600;
/** 上下各空出这么高就放得下那两条 */
const BAR_ROOM = 56;
/**
 * 放大后浮在上下的两条：画面四周放得下就一直在；会挡住画面时，过一会儿收起，指针到了最边上再出来。
 */
function useBars(on: boolean, remote: { w: number; h: number } | null) {
	const top = useRef<HTMLDivElement>(null);
	const bottom = useRef<HTMLDivElement>(null);
	const [away, setAway] = useState(false);
	const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
	const w = remote?.w;
	const h = remote?.h;
	/** 画面上下各空出多少 */
	const spare = useCallback(
		(box: DOMRect) =>
			w && h
				? (box.height - h * Math.min(box.width / w, box.height / h)) / 2
				: Number.POSITIVE_INFINITY,
		[w, h],
	);
	const later = useCallback(() => {
		clearTimeout(timer.current);
		timer.current = setTimeout(() => {
			const box = top.current?.parentElement?.getBoundingClientRect();
			if (box && spare(box) < BAR_ROOM) setAway(true);
		}, BARS_MS);
	}, [spare]);
	useEffect(() => {
		setAway(false);
		if (on) later();
		return () => clearTimeout(timer.current);
	}, [on, later]);
	return {
		top,
		bottom,
		away,
		onMove: (e: ReactPointerEvent<HTMLElement>) => {
			const box = e.currentTarget.getBoundingClientRect();
			const room = spare(box);
			const y = e.clientY - box.top;
			// 至少留 4px 的边：全屏里画面顶到头时也叫得出来
			const near = Math.max(4, Math.min(room, BAR_ROOM));
			if (y <= near || box.height - y <= near) {
				setAway(false);
				later();
			}
		},
	};
}

function DesktopView({
	orb,
	screen,
	desktop,
	screenState,
	onWake,
	onAnswerAsk,
	onBack,
	onImmersive,
	returned,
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
	/** 给出即按触屏全屏页布局（见文件头），「收回」调它 */
	onBack?: () => void;
	/** 画面铺满、不要外面那份页头时为真（卸载或换回时为假） */
	onImmersive?: (on: boolean) => void;
	/** 刚从手机的整屏收回来 */
	returned: boolean;
	rail: DesktopRail;
}): ReactNode {
	const { t } = useTranslation();
	const immersive = onBack !== undefined;
	const inThread = rail.onBig !== undefined && !rail.computer;
	/** 电脑上线程里放大：控件浮在画面上 */
	const over = inThread && rail.fill && !immersive;
	// 第一次挂上时不动，之后放大、收回才有过渡
	const first = useRef(over);
	const [moved, setMoved] = useState(false);
	if (!moved && first.current !== over) setMoved(true);
	useLayoutEffect(() => {
		if (!(immersive || over) || !onImmersive) return;
		onImmersive(true);
		return () => onImmersive(false);
	}, [immersive, over, onImmersive]);
	const profile = desktop.profile;
	const controlPref = useUi((s) => s.desktopControl);
	const ctl = deriveDesktopControl(
		orb.state === "ready" ? desktop.control : undefined,
	);
	const asking = ctl.state === "ask" ? ctl.ask : undefined;
	/** 请求来了还没接手：先点「我来登录」，之后按钮才是「完成」 */
	const mustTake = asking !== undefined && !ctl.userHeld;
	// agent 操作期间强制仅观看；其余时候按本地的「可控制 / 仅观看」偏好
	const control =
		controlPref &&
		!ctl.locked &&
		!(mustTake && (inThread || immersive || !rail.fill));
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

	const landscape = useLandscape();
	const stageRef = useRef<HTMLDivElement>(null);
	const rootRef = useRef<HTMLDivElement>(null);
	// 本面板正处于全屏
	const [fs, setFs] = useState(false);
	const screenRef = useRef<HTMLDivElement>(null);
	const sessionRef = useRef<DesktopSession | null>(null);
	const [status, setStatus] = useState<DesktopStatus>("closed");
	const [remote, setRemote] = useState<{ w: number; h: number } | null>(null);
	const frameKey = `${orb.id}/${screen}`;
	const bars = useBars(over || fs, remote);
	const [closeCode, setCloseCode] = useState<number | undefined>();
	const [nonce, setNonce] = useState(0);
	const [gaveUp, setGaveUp] = useState(false);
	const attemptRef = useRef(0);
	const [kbOpen, setKbOpen] = useState(false);
	const [remoteClip, setRemoteClip] = useState<string | null>(null);
	// 本机 → 桌面的去重：seen = 上次粘贴时本机剪贴板里的文字；hold = 弹层刚发送过。
	const localClip = useRef<{ seen: string | null; hold: boolean }>({
		seen: null,
		hold: false,
	});
	const managedScreen = useRef<string | null>(null);
	/** 远端剪贴板里现在是什么（这条连接上知道的），软键盘借它贴汉字后还原 */
	const remoteText = useRef<string | null>(null);
	/** 当前窗口是终端，软键盘贴字时要换一个粘贴键 */
	const inTerminal = useRef(false);
	inTerminal.current =
		desktop.windows?.find((w) => w.active)?.appId === "terminal";
	const [typer] = useState(
		() =>
			new Typer({
				key: (sym, down) => sessionRef.current?.sendKey(sym, down),
				offer: (text) => {
					if (managedScreen.current)
						return sessionRef.current?.offer(text, remoteText.current) ?? null;
					localClip.current.seen = null;
					return sessionRef.current?.offer(text) ?? null;
				},
				restore: (text) => void sessionRef.current?.paste(text, true),
				clipboard: () => remoteText.current,
				terminal: () => inTerminal.current,
			}),
	);
	const [stageFocused, setStageFocused] = useState(false);
	const hintId = useId();
	const [notice, setNotice] = useState<string | null>(null);
	// 任务栏操作的错误，显示在横幅区
	const [dockError, setDockError] = useState<unknown>(null);
	// 全屏页：浮出的任务栏、「更多」与剪贴板弹层
	const [appsOpen, setAppsOpen] = useState(false);
	const [sheet, setSheet] = useState<
		"more" | "moreClip" | "profile" | "egress" | "clip" | null
	>(null);

	const browser = useOrbBrowser(orb.id, screen);
	const save = useSaveOrbDesktopProfile(orb.id, screen);
	const choice = useOrbProfileChoice(
		orb.id,
		profile?.mode === "readonly" ? profile.id : undefined,
		screen,
	);

	const profiles = useBrowserProfiles().data?.profiles;
	const listedProfile = profiles?.find((p) => p.id === profile?.id);
	// 没换成时原因写在画面旁边，别让面板盖着
	useEffect(() => {
		if (choice.error) setSheet(null);
	}, [choice.error]);

	// 会话里读最新偏好（会话只在连接条件变化时重建）
	// 侧栏里的画面很小：跟着它改分辨率，桌面就小得没法用，只缩放
	const thumb = !rail.fill && !fs;
	const expanded = useBreakpoint() === "expanded";
	// 触屏上放大也只在本地放大：agent 回来时桌面还是原来的大小
	const effectiveScale = kbOpen || thumb || immersive ? "fit" : scale;
	// 收回、离开时把方向还给系统；用系统手势退出全屏时一起收回
	const leave = useRef(onBack);
	leave.current = onBack;
	useEffect(() => {
		if (!immersive) return;
		let was = document.fullscreenElement !== null;
		const onChange = () => {
			const now = document.fullscreenElement !== null;
			if (was && !now) leave.current?.();
			was = now;
		};
		document.addEventListener("fullscreenchange", onChange);
		return () => {
			document.removeEventListener("fullscreenchange", onChange);
			turnBack();
		};
	}, [immersive]);
	// 软键盘打开时点画面不抢焦点，系统键盘不收起
	const kbActive = kbOpen && control;
	const prefs = useRef({ control, scale: effectiveScale, kbActive });
	prefs.current = { control, scale: effectiveScale, kbActive };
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
		const previous = managedScreen.current;
		const previousClip = localClip.current;
		managedScreen.current = null;
		const s = openDesktopSession(
			el,
			orb.id,
			{
				onManagedClipboard: (displayId) => {
					if (!alive || !displayId) return;
					managedScreen.current = `${frameKey}/${displayId}`;
					if (previous === managedScreen.current)
						localClip.current = previousClip;
				},
				onStatus: (st, code) => {
					if (!alive) return;
					setStatus(st);
					// 断开后画布从舞台上撤下，像素还在：留着垫在遮罩下面
					if (st === "connected") keepFrame(frameKey, el);
					if (st === "connected") {
						attemptRef.current = 0;
						setCloseCode(undefined);
					} else if (st === "closed") {
						typer.stop();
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
				onSize: (w, h) => {
					if (alive) setRemote({ w, h });
				},
				// 只显示在弹层里；写本机剪贴板要用户点「复制到本机」
				onClipboard: (text) => {
					if (!alive) return;
					setRemoteClip(text);
					remoteText.current = text;
					typer.forget();
				},
			},
			screen,
		);
		s.setViewOnly(!prefs.current.control);
		s.setScale(prefs.current.scale);
		s.setFocusOnClick(!prefs.current.kbActive);
		// 新连接不沿用上次的去重记录，兼容断线后会清空剪贴板的旧版桌面。
		localClip.current = { seen: null, hold: false };
		remoteText.current = null;
		sessionRef.current = s;
		return () => {
			alive = false;
			typer.stop();
			clearTimeout(timer);
			s.close();
			if (sessionRef.current === s) sessionRef.current = null;
		};
	}, [want, gaveUp, orb.id, screen, frameKey, nonce]);

	// 赶在触控层开始操作之前放开：它一上来就要把远端指针移过来
	useLayoutEffect(() => {
		// agent 接手等：变成仅观看就发不出去了，先把剪贴板放回原来的
		if (!control) typer.cut();
		sessionRef.current?.setViewOnly(!control);
	}, [control, typer]);
	useEffect(() => {
		sessionRef.current?.setScale(effectiveScale);
	}, [effectiveScale]);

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
		// 答复一到 agent 就接着操作，所以在作答之前收尾
		const settling = settle();
		if (settling) await settling;
		if (!(await onAnswerAsk(ask, value))) {
			setAnswered(null);
			return;
		}
		if (ctl.userHeld) release();
	};
	const pad = useRef<RemotePadHandle>(null);
	const [zoom, setZoom] = useState(1);
	const [settling, setSettling] = useState(false);
	/** 交出控制之前收尾，之后就发不出去了：松开还按着的键，没打完的汉字打完，剪贴板放回原来的 */
	const settle = (): Promise<void> | null => {
		pad.current?.letGo();
		const typing = typer.finish();
		if (!typing) return null;
		setSettling(true);
		return typing.finally(() => setSettling(false));
	};
	const release = async () => {
		const wait = settle();
		if (wait) await wait;
		ctlMut.mutate("release");
	};
	const toggleControl = async () => {
		const wait = controlPref ? settle() : null;
		if (wait) await wait;
		uiStore.getState().setDesktopControl(!controlPref);
	};
	const handing = ctlMut.isPending || settling;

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
		const onBlur = () => {
			pasteKey = "none";
			typer.cancelPaste();
		};
		const onPaste = (e: ClipboardEvent) => {
			if (!forDesktop(e)) return;
			const text = e.clipboardData?.getData("text/plain") ?? "";
			e.preventDefault();
			const s = sessionRef.current;
			if (!s) return;
			const key = pasteKey;
			pasteKey = "none";
			const send = () => {
				if (s !== sessionRef.current || !prefs.current.control) return;
				const clip = localClip.current;
				if (clip.hold) clip.hold = false;
				else if (text && text !== clip.seen) {
					if (!s.paste(text)) return;
					remoteText.current = text;
					typer.forget();
				}
				clip.seen = text;
				// Ctrl+V：远端已按着 Ctrl，补发 V 完成粘贴；
				// ⌘+V：⌘ 在远端是 Alt，先松开它再按 Ctrl+V；没有快捷键：完整按一次 Ctrl+V
				if (key === "ctrl") {
					s.sendKey(keysymOf("v"));
					return;
				}
				if (key === "meta") s.sendKey(KEYSYM.Alt_L, false);
				s.sendKey(KEYSYM.Control_L, true);
				s.sendKey(keysymOf("v"));
				s.sendKey(KEYSYM.Control_L, false);
			};
			if (managedScreen.current) typer.paste(send, s.pauseInput);
			else send();
		};
		window.addEventListener("blur", onBlur);
		stage.addEventListener("keydown", onKeyDown, true);
		stage.addEventListener("keyup", onKeyUp, true);
		document.addEventListener("beforepaste", onBeforePaste);
		document.addEventListener("paste", onPaste);
		return () => {
			window.removeEventListener("blur", onBlur);
			stage.removeEventListener("keydown", onKeyDown, true);
			stage.removeEventListener("keyup", onKeyUp, true);
			document.removeEventListener("beforepaste", onBeforePaste);
			document.removeEventListener("paste", onPaste);
		};
	}, [typer]);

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
		if (!rail.fill) rail.onBig?.(true);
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
	// 接管着、画面也连着：刷新网页前先问一句
	const drives = useRef(false);
	drives.current =
		control && ctl.state === "user" && shownStatus === "connected";
	useEffect(() => holdsDesktop(() => drives.current), []);
	const running = desktop.browser === "running";
	// 有任务栏时，启动浏览器改由任务栏的 Chromium 图标负责
	const hasDock = (desktop.apps?.length ?? 0) > 0;
	/** 关闭浏览器：在途时名字不变，免得还没关完就写成「启动」 */
	const stopping = browser.isPending ? browser.variables === false : running;
	const browserItem: PanelAction = {
		key: "browser",
		icon: "browser",
		label: stopping ? t("deskPanel.stopBrowser") : t("deskPanel.startBrowser"),
		danger: stopping,
		busy: browser.isPending || (!running && desktop.browser === "starting"),
		disabled: orb.state !== "ready",
		confirm: stopping
			? { text: t("deskPanel.stopLose"), action: t("deskPanel.stopAction") }
			: undefined,
		stay: true,
		// 没成时原因写在画面旁边，别让面板盖着
		onSelect: () => browser.mutate(!running, { onError: () => setSheet(null) }),
	};
	const reconnectItem: PanelAction = {
		key: "reconnect",
		icon: "refresh",
		label: t("deskPanel.reconnect"),
		disabled: !want,
		onSelect: reconnect,
	};
	const closed = shownStatus === "closed" && want;
	const fatal = closeCode !== undefined && FATAL.has(closeCode);
	const showClosed = closed && (gaveUp || fatal);
	const text = closedText(closeCode, t, screen);

	// 回合中但最近没碰桌面时只说「工作中」：仍锁定输入（agent 随时可能操作），但不说它正在操作桌面
	const agentPill = ctl.agentUsing
		? t("deskPanel.control.agentPill")
		: t("deskPanel.control.workingPill");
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

	// 触屏全屏页里由「应用」浮出在舞台底部，操作一次即收起
	const dock = (
		<DesktopDock
			orbId={orb.id}
			screen={screen}
			desktop={desktop}
			controlLocked={ctl.locked}
			onTakeOver={takeOverAsync}
			onError={setDockError}
			onAction={immersive ? () => setAppsOpen(false) : undefined}
		/>
	);

	const notes = (banner ||
		notice ||
		save.error ||
		choice.error ||
		browser.error ||
		ctlMut.error ||
		dockError !== null) && (
		<div
			className={`flex shrink-0 flex-col gap-1.5 px-3 ${immersive ? "bg-panel py-2 text-fg" : "pb-2"}`}
		>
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
		if (sent) {
			localClip.current.hold = true;
			remoteText.current = text;
			typer.forget();
		}
		return sent;
	};
	const clipDisabled = shownStatus !== "connected" || !control;

	const kbButton = coarse && (
		<IconButton
			data-testid="desktop-keyboard"
			icon="keyboard"
			box="sm"
			label={kbOpen ? t("deskPanel.kb.hide") : t("deskPanel.kb.show")}
			active={kbOpen}
			disabled={!control}
			onClick={() => setKbOpen((v) => !v)}
		/>
	);

	const profileProps = {
		orbId: orb.id,
		current: profile,
		proxy: desktop.proxy,
		browserRunning: running,
		choice,
		onSave: () => void runSave(),
		saving: save.isPending,
	};
	const profileMenu = <ProfileMenu {...profileProps} iconOnly={!inThread} />;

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
				immersive || over
					? "focus-inset relative h-full overflow-hidden [&_canvas]:outline-none"
					: `focus-inset relative h-full overflow-hidden border-border bg-panel ${thumb ? "border-y" : "rounded-lg border"} has-[canvas:focus-visible]:outline-2 has-[canvas:focus-visible]:outline-[var(--ring)] has-[canvas:focus-visible]:outline-offset-2 [&_canvas]:outline-none`
			}
		>
			{immersive ? (
				<RemotePad
					remote={remote}
					live={control && shownStatus === "connected"}
					landscape={landscape}
					typing={kbActive}
					send={(x, y, mask) => sessionRef.current?.pointer(x, y, mask)}
					onZoom={setZoom}
					handle={pad}
				>
					<StillFrame frameKey={frameKey} on={shownStatus !== "connected"} />
					<div ref={screenRef} className="absolute inset-0" />
				</RemotePad>
			) : (
				<>
					<StillFrame frameKey={frameKey} on={shownStatus !== "connected"} />
					<div ref={screenRef} className="absolute inset-0" />
				</>
			)}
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
			{/* 谁在操作已经写在旁边：舞台上只在你自己切成「仅观看」时标一下 */}
			{!control &&
				shownStatus === "connected" &&
				(rail.computer && !immersive ? true : !ctl.locked && !mustTake) && (
					<span
						data-testid="desktop-watching"
						className="pointer-events-none absolute top-2 left-2 z-10 inline-flex items-center gap-1 rounded-full bg-panel/85 px-2 py-0.5 text-2xs text-muted shadow-xs"
					>
						<Icon name={ctl.locked ? "robot" : "eye"} size={11} aria-hidden />
						{ctl.locked ? agentPill : t("deskPanel.watching")}
					</span>
				)}
			{orb.state !== "ready" || (isMain && !desktop.displayReady) ? (
				<OrbCover
					orb={orb}
					onWake={onWake}
					standalone={rail.computer === true}
					start={rail.start}
				/>
			) : showClosed ? (
				<StageCover testId="desktop-closed">
					<div className="space-y-1">
						<p className="font-semibold text-[17px]">{text.title}</p>
						<p className="max-w-xs text-white/80 text-xs">{text.hint}</p>
					</div>
					{closeCode !== 4409 && closeCode !== 4410 && closeCode !== 4401 && (
						<Button variant="accent" icon="refresh" onClick={reconnect}>
							{t("deskPanel.reconnect")}
						</Button>
					)}
				</StageCover>
			) : screenPending && shownStatus !== "connected" ? (
				<ScreenCover state={screenState ?? "parked"} />
			) : shownStatus === "connecting" || (shownStatus === "closed" && want) ? (
				<StageCover testId="desktop-connecting">
					<p className="flex items-center gap-2 text-sm">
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
			dark={immersive}
			onKey={(sym, down) => typer.key(sym, down)}
			onText={(text) => typer.text(text)}
		/>
	);

	const whoState = asking ? "ask" : ctl.state;
	const who = asking
		? ctl.userHeld
			? t("deskPanel.control.userShort")
			: t(`deskPanel.control.waiting.${asking.kind}`)
		: ctl.state === "user"
			? t("deskPanel.control.userShort")
			: ctl.state === "agent"
				? agentPill
				: control
					? t("deskPanel.control.idle")
					: t("deskPanel.watching");
	/** 现在该按的那一个：接管、我来登录、完成、交还 */
	const act = mustTake
		? {
				key: "take",
				icon: "cursor" as const,
				label: t(`deskPanel.control.mine.${asking.kind}`),
				main: true,
				run: takeOver,
			}
		: asking
			? {
					key: "done",
					icon: "check" as const,
					label: t("deskPanel.control.done"),
					main: true,
					run: () => void answerAsk(DESKTOP_ASK_DONE),
				}
			: ctl.state === "user"
				? {
						key: "release",
						icon: "handoff" as const,
						label: t("deskPanel.control.release"),
						main: false,
						run: () => void release(),
					}
				: {
						key: "take",
						icon: "cursor" as const,
						label: t("deskPanel.control.take"),
						main: ctl.state === "agent",
						run: takeOver,
					};
	const actBusy =
		handing || (asking !== undefined && answered === asking.requestId);
	const watchItem: PanelAction = {
		key: "control",
		icon: "eye",
		label: t("deskPanel.watching"),
		on: !control,
		why:
			ctl.locked || mustTake
				? t("deskPanel.watchLocked", { action: act.label })
				: undefined,
		onSelect: () => void toggleControl(),
	};
	const clipItem: PanelAction = {
		key: "clipboard",
		icon: "clipboard",
		label: t("deskPanel.clip.title"),
		// 仅观看时也能打开：桌面里复制的内容要能拿出来，只是不能发进去
		disabled: shownStatus !== "connected",
		stay: coarse,
		onSelect: () => setSheet(coarse ? "moreClip" : "clip"),
	};
	const closeSheet = () => setSheet(null);
	const clipboard = (
		<ClipboardBody
			remoteText={remoteClip}
			onSend={sendClip}
			disabled={clipDisabled}
			based={coarse}
		/>
	);
	const sheets = coarse ? (
		<ActionSheet
			open={sheet !== null}
			onClose={closeSheet}
			page={sheet ?? ""}
			depth={sheet === "egress" ? 2 : sheet === "more" ? 0 : 1}
			title={
				sheet === "moreClip"
					? t("deskPanel.clip.title")
					: sheet === "profile"
						? t("deskPanel.profile.title")
						: sheet === "egress"
							? t("deskPanel.egress.title")
							: rail.title || t("rightPanel.tabs.desktop")
			}
			sub={
				sheet === "more" &&
				!asking && (
					<>
						<i className="desk-who" data-who={whoState} />
						<span className="truncate">{who}</span>
					</>
				)
			}
			onBack={
				sheet === "more"
					? undefined
					: () => setSheet(sheet === "egress" ? "profile" : "more")
			}
			testId="desktop-sheet"
		>
			{sheet === "moreClip" ? (
				clipboard
			) : sheet === "profile" || sheet === "egress" ? (
				<ProfilePage
					{...profileProps}
					page={sheet}
					onEgress={() => setSheet("egress")}
					close={closeSheet}
				/>
			) : (
				<ActionPanel
					testId="desktop-sheet"
					close={closeSheet}
					lead={
						asking && (
							<DeskAskCard
								ask={asking}
								mine={ctl.userHeld}
								data-testid="desktop-sheet-ask"
							>
								<Button
									size="md"
									variant="accent"
									icon={act.icon}
									className="act-btn"
									disabled={actBusy}
									onClick={() => {
										closeSheet();
										act.run();
										if (mustTake) rail.onBig?.(true);
									}}
								>
									{act.label}
								</Button>
								<Button
									size="md"
									variant="ghost"
									className="act-btn"
									disabled={actBusy}
									onClick={() => {
										closeSheet();
										void answerAsk(DESKTOP_ASK_SKIP);
									}}
								>
									{t("deskPanel.control.skip")}
								</Button>
							</DeskAskCard>
						)
					}
					hero={
						<ProfileHero
							current={profile}
							listed={listedProfile}
							proxy={desktop.proxy}
							busy={choice.pending}
							onOpen={() => setSheet("profile")}
						/>
					}
					tiles={[watchItem, clipItem, reconnectItem]}
					tail={browserItem}
				/>
			)}
		</ActionSheet>
	) : (
		<Dialog
			open={sheet === "clip"}
			onClose={closeSheet}
			title={t("deskPanel.clip.title")}
		>
			{clipboard}
		</Dialog>
	);

	if (immersive) {
		const turned = landscape ? "portrait" : "landscape";
		return createPortal(
			<div
				ref={rootRef}
				data-testid="desktop-panel"
				data-immersive=""
				data-land={landscape ? "" : undefined}
				data-typing={kbActive ? "" : undefined}
				className="desk-full desk-dark"
			>
				<div className="desk-cells" data-side="start">
					<Cell
						testId="desktop-back"
						icon="minimize"
						label={t("deskPanel.shrink")}
						onClick={onBack}
					/>
					<Cell
						testId={`desktop-${act.key}`}
						icon={act.icon}
						label={act.label}
						main={act.main}
						disabled={actBusy || orb.state !== "ready"}
						title={mustTake ? t("deskPanel.control.askHint") : undefined}
						onClick={act.run}
					/>
					{canTurn() && (
						<Cell
							testId="desktop-turn"
							icon="deviceRotate"
							label={t(`deskPanel.${turned}`)}
							onClick={() => void turnTo(turned)}
						/>
					)}
					{landscape && <span className="flex-1" />}
					<span
						data-testid="desktop-who"
						data-state={ctl.state}
						role="status"
						className="desk-cell desk-stat relative"
					>
						{asking && (
							<button
								type="button"
								data-testid="desktop-reason"
								aria-label={asking.reason}
								className="absolute inset-0"
								onClick={() => setSheet("more")}
							/>
						)}
						<span
							data-testid="desktop-status"
							data-state={shownStatus}
							className="sr-only"
						>
							{t(`deskPanel.status.${shownStatus}`)}
						</span>
						{mustTake ? (
							<AskFace threadId={asking.threadId} size={24} />
						) : (
							<i className="desk-who" data-who={whoState} />
						)}
						{who}
					</span>
				</div>
				<div className="desk-middle flex min-h-0 min-w-0 flex-1 flex-col">
					{notes}
					<div className="relative min-h-0 flex-1">
						{stage}
						{appsOpen && hasDock && (
							// 外层不拦触摸（不然盖住舞台底部一整条）；只有任务栏胶囊与窗口菜单接收输入
							<div
								data-testid="desktop-apps-tray"
								className="rail-drop pointer-events-none absolute inset-x-0 bottom-1 z-20 text-fg [&_[role=menu]]:pointer-events-auto [&_[role=toolbar]]:pointer-events-auto"
								data-from="below"
							>
								{dock}
							</div>
						)}
					</div>
					{softKeyboard}
				</div>
				<div className="desk-cells" data-side="end">
					<Cell
						testId="desktop-zoom"
						icon="search"
						label={
							zoom > 1
								? t("deskPanel.times", { n: zoom.toFixed(1) })
								: t("deskPanel.zoom")
						}
						pressed={zoom > 1}
						onClick={() => pad.current?.toggleZoom()}
					/>
					<Cell
						testId="desktop-keyboard"
						icon="keyboard"
						label={t("deskPanel.keyboard")}
						pressed={kbOpen}
						disabled={!control}
						onClick={() => setKbOpen((v) => !v)}
					/>
					{hasDock && (
						<Cell
							testId="desktop-apps"
							icon="appWindow"
							label={t("deskPanel.apps")}
							pressed={appsOpen}
							onClick={() => setAppsOpen((v) => !v)}
						/>
					)}
					<Cell
						testId="desktop-more"
						icon="more"
						label={t("deskPanel.more")}
						onClick={() => setSheet("more")}
					/>
				</div>
				{sheets}
				{choice.dialog}
			</div>,
			document.body,
		);
	}

	const more = (
		<Menu
			side={over ? "bottom" : thumb ? "bottom" : "top"}
			panel={(close) => (
				<ActionPanel
					menu
					testId="desktop"
					close={close}
					tiles={[
						...(inThread ? [clipItem] : []),
						{
							key: "fullscreen",
							icon: fs ? "minimize" : "maximize",
							label: fs
								? t("deskPanel.exitFullscreen")
								: t("deskPanel.fullscreen"),
							onSelect: () => void toggleFullscreen(),
						},
						reconnectItem,
					]}
					groups={[
						[watchItem],
						// 小画面只缩放，不改桌面的分辨率
						thumb
							? []
							: (["follow", "fit"] as const).map((k) => ({
									key: k,
									icon: k === "follow" ? "monitor" : "minimize",
									label: t(`deskPanel.scale.${k}`),
									picked: scale === k,
									onSelect: () => uiStore.getState().setDesktopScale(k),
								})),
					]}
					tail={browserItem}
				/>
			)}
			trigger={(p) => (
				<IconButton icon="more" box="sm" label={t("deskPanel.more")} {...p} />
			)}
		/>
	);

	const actButton = (
		<Button
			size={coarse ? "md" : "sm"}
			variant={act.main && (over || mustTake || asking) ? "accent" : "soft"}
			icon={act.icon}
			data-testid={`desktop-${act.key}`}
			className="shrink-0 pointer-coarse:h-10"
			busy={actBusy}
			title={mustTake ? t("deskPanel.control.askHint") : undefined}
			onClick={() => {
				act.run();
				// 小画面点不准：手机上接手就放大
				if (coarse && act.key === "take") rail.onBig?.(true);
			}}
		>
			{act.label}
		</Button>
	);
	const skip = asking && (
		<Button
			size={coarse ? "md" : "sm"}
			variant="ghost"
			className="shrink-0 pointer-coarse:h-10"
			disabled={actBusy}
			onClick={() => void answerAsk(DESKTOP_ASK_SKIP)}
		>
			{t("deskPanel.control.skip")}
		</Button>
	);
	/** 侧栏里（线程的桌面、Bot 的电脑）排在画面上面的登录卡 */
	const askCard = asking && thumb && !over && (
		<DeskAskCard
			ask={asking}
			mine={ctl.userHeld}
			data-testid="desktop-ask"
			data-desk-ask={asking.requestId}
			className="rail-drop m-3"
		>
			{actButton}
			{skip}
		</DeskAskCard>
	);
	if (inThread) {
		const ready = orb.state === "ready";
		const whoLine = (
			<span
				data-testid="desktop-who"
				data-state={ctl.state}
				className="flex min-w-0 items-center gap-2 text-sm"
				title={
					ctl.state === "user" ? t("deskPanel.control.userHint") : undefined
				}
			>
				<span
					data-testid="desktop-status"
					data-state={shownStatus}
					className="sr-only"
				>
					{t(`deskPanel.status.${shownStatus}`)}
				</span>
				{over && mustTake ? (
					<AskFace threadId={asking.threadId} size={24} />
				) : (
					<i className="desk-who" data-who={whoState} />
				)}
				<span className="truncate font-medium text-fg">
					{over && mustTake ? asking.reason : who}
				</span>
			</span>
		);
		return (
			<div
				ref={rootRef}
				className={`desk flex flex-col ${over || fs ? "desk-dark relative h-full min-h-0" : "h-full min-h-0 overflow-y-auto bg-panel"}`}
				data-testid="desktop-panel"
				data-layout={over || fs ? "over" : "rail"}
				data-moved={moved || returned ? (over ? "big" : "small") : undefined}
				data-fullscreen={fs || undefined}
				data-bars={(over || fs) && bars.away ? "away" : undefined}
				onPointerMoveCapture={over || fs ? bars.onMove : undefined}
				style={
					expanded || !(over || fs)
						? { paddingBottom: "var(--kb-inset, 0px)" }
						: undefined
				}
			>
				{askCard}
				<div
					className={
						over || fs ? "min-h-0 flex-1" : "relative aspect-[16/10] shrink-0"
					}
				>
					{stage}
					{!over &&
						!fs &&
						shownStatus === "connected" &&
						(coarse || !ctl.userHeld) && (
							<button
								type="button"
								data-testid="desktop-enlarge"
								aria-label={t("deskPanel.enlarge")}
								title={t("deskPanel.enlarge")}
								className="absolute inset-0 z-10 cursor-zoom-in"
								onClick={() => rail.onBig?.(true)}
							/>
						)}
				</div>
				{over || fs ? (
					<>
						<div
							ref={bars.top}
							className="desk-bar flex items-center gap-2 rounded-xl border border-border bg-panel p-1.5 text-fg shadow-lg"
							data-at="top"
							role="toolbar"
							aria-label={t("deskPanel.toolbar")}
						>
							<Button
								size="sm"
								variant="soft"
								icon="minimize"
								data-testid="desktop-back"
								onClick={() => {
									if (fs) void toggleFullscreen();
									else rail.onBig?.(false);
								}}
							>
								{fs ? t("deskPanel.exitFullscreen") : t("deskPanel.shrink")}
							</Button>
							<span className="min-w-0 px-1.5">{whoLine}</span>
							{ready && actButton}
							{ready && skip}
							{profileMenu}
							{more}
						</div>
						{ready && hasDock && (
							<div ref={bars.bottom} className="desk-bar" data-at="bottom">
								{dock}
							</div>
						)}
						{notes && (
							<div className="absolute inset-x-0 bottom-14 z-20 mx-auto max-w-lg rounded-lg bg-panel pt-2 text-fg shadow-lg">
								{notes}
							</div>
						)}
					</>
				) : (
					<>
						{ready && (
							<div
								role="toolbar"
								aria-label={t("deskPanel.toolbar")}
								className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1.5 py-2 pr-2 pl-4"
							>
								{/* 一行放不下（大字号、窄栏）时按钮整组换到下一行，和状态左边对齐 */}
								{!asking && (
									<span className="min-w-0 max-w-full shrink-0 grow">
										{whoLine}
									</span>
								)}
								<span
									data-testid="desktop-actions"
									className={`flex min-w-0 max-w-full shrink-0 items-center gap-1 ${asking ? "ml-auto" : ""}`}
								>
									{!coarse && profileMenu}
									{!asking && actButton}
									{coarse && (
										<Button
											size="md"
											variant="soft"
											icon="maximize"
											data-testid="desktop-enlarge-button"
											className="shrink-0 pointer-coarse:h-10"
											onClick={() => rail.onBig?.(true)}
										>
											{t("assistantComputer.enlarge")}
										</Button>
									)}
									{coarse ? (
										<IconButton
											data-testid="desktop-more"
											icon="more"
											label={t("deskPanel.more")}
											aria-haspopup="dialog"
											onClick={() => setSheet("more")}
										/>
									) : (
										more
									)}
								</span>
							</div>
						)}
						{ready && dock}
						{notes}
					</>
				)}
				{softKeyboard}
				{sheets}
				{choice.dialog}
			</div>
		);
	}

	const ready = orb.state === "ready";
	const line =
		asking && !thumb
			? asking.reason
			: ctl.state === "user"
				? t("deskPanel.control.userTitle")
				: who;
	// Bot 的电脑：小屏里换行往下排，铺满时并成画面下面的一行：两种只换样式，连接不重建
	return (
		<div
			ref={rootRef}
			className={`flex flex-col bg-panel ${returned ? "desk-back" : ""} ${thumb ? "" : "h-full min-h-0"}`}
			data-testid="desktop-panel"
			data-layout={thumb ? "rail" : "page"}
			data-fullscreen={fs || undefined}
			// 窄屏时外层已经让出软键盘
			style={expanded ? { paddingBottom: "var(--kb-inset, 0px)" } : undefined}
		>
			{askCard}
			<div
				className={
					thumb
						? "relative aspect-[16/10] shrink-0"
						: "min-h-0 flex-1 px-3 pt-3"
				}
			>
				{stage}
				{coarse && thumb && rail.onBig && shownStatus === "connected" && (
					<button
						type="button"
						data-testid="desktop-enlarge"
						aria-label={t("deskPanel.enlarge")}
						className="absolute inset-0 z-10"
						onClick={() => rail.onBig?.(true)}
					/>
				)}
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
					{more}
				</div>
				{ready && (
					<div
						data-testid="desktop-who"
						data-state={ctl.state}
						// 还没接手时登录卡上已经写着在等什么
						className={`flex min-w-0 items-center gap-2 ${askCard && !ctl.userHeld ? "sr-only" : thumb ? "min-h-8 pr-3 pl-4" : "order-3 justify-end"}`}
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
								{line}
							</div>
							{(ctl.state === "user" || ctl.userHeld) && (
								<div className="truncate text-muted text-xs">
									{t("deskPanel.control.userPaused")}
								</div>
							)}
						</div>
						{asking && thumb ? null : asking ? (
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
								pending={handing}
								onClick={() => void release()}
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

/** 右侧栏里的桌面。 */
export interface DesktopRail {
	/** 放大：画面占满剩下的地方 */
	fill: boolean;
	/** 放大、收回 */
	onBig?: (big: boolean) => void;
	/** Bot 的电脑：控件多一行，放大后仍排在画面下面 */
	computer?: boolean;
	/** 停着时代替「唤醒」的入口 */
	start?: ReactNode;
	/** 换屏的那一排（共享电脑） */
	screens?: ReactNode;
	/** 手机「更多」面板的标题：哪条线程、谁的电脑 */
	title?: string;
}

/**
 * 以 orb 为参数的桌面内核（M19）：线程页的 {@link DesktopPanel} 与 Bot 的电脑（`assistant/ComputerLayer`）共用。
 * `screen`（M45）：看哪块屏，缺省 `main`；非 main 屏取 `orb.screens[]` 里那一项，还没上报过（第一次打开这块屏）时按已 park 处理，
 * 连接会把它建出来。`onWake`：orb 冻结 / 停机时遮罩上「唤醒」的动作；`onAnswerAsk`：作答 agent 的桌面请求。
 * `onBack`：给出且主指针是触屏时按触屏全屏页布局（见文件头），「收回」调它；省略时总是嵌在页面里。
 */
export function OrbDesktop({
	orb,
	screen = MAIN_SCREEN,
	onWake,
	onAnswerAsk,
	onBack,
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
	onImmersive?: (on: boolean) => void;
	rail: DesktopRail;
}): ReactNode {
	const { t } = useTranslation();
	const immersive = useCoarsePointer() && onBack !== undefined;
	// 整屏和侧栏里是两份画面，收回时重新挂一份：在这里记下，让它和放大一样有过渡
	const wasFull = useRef(immersive);
	const [returned, setReturned] = useState(false);
	if (wasFull.current !== immersive) {
		wasFull.current = immersive;
		setReturned(!immersive);
	}
	if (!orb || orb.state === "deleted")
		return (
			<EmptyState icon="monitor" title={t("deskPanel.orbGone")}>
				{!rail.computer && t("deskPanel.orbGoneHint")}
			</EmptyState>
		);
	// 机器在跑却没上报过才是没有桌面；没在跑的只是还不知道，照说停着或在启动
	if (!orb.desktop && orb.state === "ready")
		return (
			<EmptyState icon="monitor" title={t("deskPanel.unsupported")}>
				{!rail.computer && t("deskPanel.unsupportedHint")}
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
			onImmersive={onImmersive}
			returned={returned}
			rail={rail}
		/>
	);
}

/** 还没上报过的非 main 屏：按已 park 的空桌面显示，连接时由服务端拉起。 */
const PARKED_DESKTOP: NonNullable<Orb["desktop"]> = {
	displayReady: false,
	browser: "stopped",
};

export default function DesktopPanel({
	threadId,
	onImmersive,
}: {
	threadId: string;
	onImmersive?: (on: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const big = useUi((s) => s.panelMax);
	const setBig = useCallback((on: boolean) => {
		const ui = uiStore.getState();
		if (ui.panelMax !== on) ui.togglePanelMax();
		if (!on || !isPhone()) return;
		// 横过来之后视口宽到能排三栏：线程页靠它认出桌面还放大着
		ui.setThreadTab("desktop");
		// 在点击里请求：进全屏需要用户手势
		void turnTo("landscape");
	}, []);
	const raw = useIndex((s) => s.threads[threadId]?.title);
	const title = parseTitleCard(raw ?? "").text || t("thread.untitled");
	const boxOff = orb?.box === true && orb.state === "stopped";
	const box = useBoxOfOrb(boxOff ? orb.id : undefined);
	// 没启动起来的 orb 可能从没上报过桌面，不能说成「没有桌面」
	if (orb?.state === "failed")
		return (
			<div className="h-full overflow-y-auto p-2.5">
				<StartFailed threadId={threadId} orb={orb} />
			</div>
		);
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
			onBack={big ? () => setBig(false) : undefined}
			onImmersive={onImmersive}
			rail={{
				fill: big,
				onBig: setBig,
				title,
				start: boxOff ? <BoxStartLink box={box} accent /> : undefined,
			}}
		/>
	);
}
