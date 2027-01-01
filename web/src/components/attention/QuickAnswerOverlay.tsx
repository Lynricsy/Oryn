/**
 * 跨线程原地快答浮层（T05）与等待队列的应用级接线（T10、T19）。
 * - 队列：`waiting-queue.ts` 的 `useWaitingQueue`，和收件箱、首页、侧栏同一份，等得最久的在前。协调者的提问与换配置申请在这里只给「去处理」。
 * - 唤出：动作「快答」（默认 ⇧⌘Y）或侧栏铃铛旁的「N 件等你」胶囊；不自动弹出，不切路由，原页面的滚动与草稿不受影响。
 * - 一次显示一项：可一触作答的复用 `QuickAnswer`（数字键 n 选第 n 个选项）；复杂审批、守门人、桌面请求（登录、验证码、
 *   桌面接管等 `desktop_ask_user`，不论来自工作线程还是 Bot）与没有快答的线程只给「去处理」（跳回原页面）：桌面请求的
 *   「完成」必须在桌面上真做完才能点，浮层里点了等于对 agent 谎报已完成。同一线程几个待答请求并存时按请求（通知 id）各算一张卡。
 * - 换卡只有两条路：主人自己答完或跳过后显示下一项；这张卡在别处作答、撤回或过期（`notifications.resolved`、线程离开等你状态、
 *   作答得到 409）时**不换**，原处说明它已失效、什么都不提交，点「下一条」才换。否则正要按给旧卡的「1」会落到新卡上，
 *   新卡是审批就等于误点允许。同一线程来了新请求也不顶掉正在看的那张。
 * - 预览不算已读：不发 focus、不标已读（在场推送据 focus 判断）。
 * - 键盘：Esc 关闭并把焦点还给唤出前的元素；Tab 在浮层内循环；输入法组字中的回车不响应；新卡出现时若还有键按着，要等它
 *   松开才接受数字键、回车与空格（含按钮的键盘激活），上一张卡的按键（含自动重复）不会落到新卡上。鼠标与触屏同理：
 *   换卡前按下、换卡后松开的那一下，以及双击的第二下，不算点在新卡上。
 * - 浮层登记为模态层：背后的页面 `inert`，新来的提问抢不走焦点。
 * - 浮层限高在视口内：问题正文独立滚动，选项与底部操作始终可见（站内快答不限问题长度）。
 * - `QuickAnswerHost`（应用壳挂一次）另登记「下一个等我的线程」（默认 ⇧⌘U，循环），并把等你作答的数量写进标签页标题
 *   「(N) Oryn」与 PWA 角标。
 */
import type { TFunction } from "i18next";
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type MouseEvent as ReactMouseEvent,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useRegisterActions } from "../../lib/actions";
import {
	type AttentionQuickAnswer,
	waitingAnswerOf,
} from "../../lib/attention";
import { useSharedClock } from "../../lib/clock";
import {
	type ConfirmCard,
	describeCard,
	parseConfirmCard,
} from "../../lib/confirm-card";
import { isDesktopAsk } from "../../lib/desktop-ask";
import { formatDateTime } from "../../lib/format";
import { gateTitleLine } from "../../lib/gate-card";
import { isImeKeyEvent } from "../../lib/ime";
import {
	inputAnswered,
	nextWaiting,
	type WaitingEntry,
	waitingEntryHref,
} from "../../lib/inbox";
import { leaveThen } from "../../lib/leave-page";
import { overlayRoot, pushModal, trapTab } from "../../lib/modal";
import { plainSnippet } from "../../lib/plain-snippet";
import { parseTitleCard } from "../../lib/title";
import { isApprovalText } from "../../lib/tool-approval";
import { useCoarsePointer } from "../../lib/viewport";
import { useNotifications } from "../../state/notifications";
import { indexStore } from "../../state/stores";
import { closeOnCompact } from "../layout/pane-parts";
import { approvalLine } from "../thread/approval-title";
import { ConfirmCardView, useCardExpired } from "../thread/ConfirmCardView";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { QuickAnswerBody, useAnswering, useQuickAnswer } from "./QuickAnswer";
import { Waited } from "./Waited";
import { waitingActionKey, waitingObject } from "./WaitingCard";
import { useWaitingQueue } from "./waiting-queue";

interface OverlayState {
	open: boolean;
	/** 唤出前的焦点：关闭时还回去 */
	returnFocus: HTMLElement | null;
}

const overlayStore = createStore<OverlayState>(() => ({
	open: false,
	returnFocus: null,
}));

export function openQuickAnswer(): void {
	if (overlayStore.getState().open) return;
	const el = document.activeElement;
	overlayStore.setState({
		open: true,
		returnFocus: el instanceof HTMLElement && el !== document.body ? el : null,
	});
}

export function closeQuickAnswer(): void {
	// 焦点在浮层卸载时归还：在那之前背后的页面还是 inert，聚焦不了
	overlayStore.setState({ open: false });
}

/** 标签页标题「(N) Oryn」与 PWA 角标；N 为 0 时去掉前缀、清掉角标。 */
export function useWaitingTitle(n: number): void {
	useEffect(() => {
		const base = document.title.replace(/^\(\d+\) /, "");
		document.title = n > 0 ? `(${n}) ${base}` : base;
		const nav = navigator as Navigator & {
			setAppBadge?: (n: number) => Promise<void>;
			clearAppBadge?: () => Promise<void>;
		};
		const badge = n > 0 ? nav.setAppBadge?.(n) : nav.clearAppBadge?.();
		// 不支持或被拒（未安装的 PWA、权限）时静默：标题计数已经给出同样的信息
		badge?.catch(() => {});
		return () => {
			document.title = document.title.replace(/^\(\d+\) /, "");
		};
	}, [n]);
}

/** 当前所在的落点：线程页的子页（文件、子 agent）也算在该线程上。 */
function placeOf(pathname: string): string {
	const m = /^\/t\/[^/]+/.exec(pathname);
	return m ? m[0] : pathname;
}

function hrefOf(e: WaitingEntry): string {
	return waitingEntryHref(e, indexStore.getState().threads);
}

/** 应用壳挂一次：两个动作、标题与角标、浮层。 */
export function QuickAnswerHost(): ReactNode {
	const { t } = useTranslation();
	const queue = useWaitingQueue();
	const open = useStore(overlayStore, (s) => s.open);
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const next = nextWaiting(queue, placeOf(pathname), hrefOf);
	useRegisterActions({
		quickAnswer: queue.length > 0 ? openQuickAnswer : undefined,
		nextWaitingThread: next
			? () =>
					leaveThen(t, () => {
						closeOnCompact();
						navigate(hrefOf(next));
					})
			: undefined,
	});
	useWaitingTitle(queue.length);
	// 开着浮层换了页（提示里的「打开」、通知）：不盖在新页面上
	useEffect(() => {
		if (pathname) return closeQuickAnswer;
	}, [pathname]);
	return open ? (
		<QuickAnswerOverlay queue={queue} onClose={closeQuickAnswer} />
	) : null;
}

/** 铃铛旁的「快速作答」：点开快答浮层，件数写在收件箱入口；没有等你的项时不显示。 */
export function WaitingPill(): ReactNode {
	const n = useWaitingQueue().length;
	return n > 0 ? <Pill count={n} /> : null;
}

/**
 * 一行里最先让位的就是它：外层按整颗胶囊的宽度参与排版，被压窄时只留图标（macOS 红绿灯旁、窄侧栏）。
 * 整宽由看不见的 `full` 撑着，收成图标后量到的仍是整宽，不会来回跳。
 */
function Pill({ count }: { count: number }): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLSpanElement>(null);
	const full = useRef<HTMLSpanElement>(null);
	const [fits, setFits] = useState(true);
	useLayoutEffect(() => {
		const b = box.current;
		const f = full.current;
		if (!b || !f) return;
		const check = () =>
			setFits(
				f.getBoundingClientRect().width <=
					b.getBoundingClientRect().width + 0.5,
			);
		check();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(check);
		ro.observe(b);
		ro.observe(f);
		return () => ro.disconnect();
	}, []);
	const label = t("attention.quick.open");
	return (
		<span
			ref={box}
			className="flex min-w-6 shrink-[9999] flex-col items-end font-medium text-xs"
		>
			<span
				ref={full}
				aria-hidden
				className="invisible flex h-0 shrink-0 gap-1 whitespace-nowrap px-2"
			>
				<Icon name="bolt" size={12} />
				{label}
			</span>
			<button
				type="button"
				data-waiting-pill=""
				aria-label={label}
				title={t("attention.quick.pill", { count })}
				aria-haspopup="dialog"
				onClick={openQuickAnswer}
				className={`relative inline-flex h-6 shrink-0 items-center justify-center gap-1 whitespace-nowrap rounded-full bg-accent-soft text-accent-ink tabular-nums transition-colors duration-150 after:absolute after:-inset-0.5 after:rounded-full hover:bg-accent/20 ${fits ? "px-2" : "w-6"}`}
			>
				<Icon name="bolt" size={12} aria-hidden />
				{fits && label}
			</button>
		</span>
	);
}

/** 这张卡等的请求：工作线程为最新的未解决通知，Bot 卡为它的通知；通知还没到或已滚出列表时没有。 */
function requestOf(e: WaitingEntry): string | undefined {
	return e.input?.id ?? e.card?.notificationId;
}

/**
 * 一张卡的身份：同一线程换了一个待答请求（通知 id 变了：几个请求并存时答掉一个、新一轮的提问）算新卡；没有请求 id 时
 * 按等待起点，再次进入等待算新卡。
 */
export function cardId(e: WaitingEntry): string {
	const req = requestOf(e);
	return req ? `${e.key}#${req}` : `${e.key}@${e.since}`;
}

/** 可一触作答时的通知与问题；复杂审批、守门人与没有快答的线程为 null（只给「去处理」）。 */
export function quickOf(
	e: WaitingEntry,
): { id: string; quick: AttentionQuickAnswer } | null {
	const c = e.card;
	if (c)
		return c.notificationId &&
			c.quickAnswer &&
			!c.unclear &&
			c.kind !== "gate" &&
			c.kind !== "gate_queued"
			? { id: c.notificationId, quick: c.quickAnswer }
			: null;
	return e.input?.quickAnswer
		? { id: e.input.id, quick: e.input.quickAnswer }
		: null;
}

/** 换卡时的下一张：队列里排在 `from` 之后的第一张别的卡，没有就回到队首；`from` 为空取队首。 */
function nextAfter(
	visible: readonly WaitingEntry[],
	from: WaitingEntry | null,
): WaitingEntry | undefined {
	if (!from) return visible[0];
	const others = visible.filter((e) => cardId(e) !== cardId(from));
	return (
		others.find(
			(e) => (e.since - from.since || e.key.localeCompare(from.key)) >= 0,
		) ?? others[0]
	);
}

/**
 * 正在看的卡在队列里的最新样子；已在别处作答、撤回或过期时为 undefined。
 * 卡出现时通知还没到的，通知到了仍是同一张；同一线程来了更新的请求时，旧请求没解决就仍有效。
 */
function liveOf(
	visible: readonly WaitingEntry[],
	card: WaitingEntry,
	open: boolean,
): WaitingEntry | undefined {
	const id = cardId(card);
	const same = visible.find((e) => cardId(e) === id);
	if (same) return same;
	const turn = visible.find(
		(e) => e.key === card.key && e.since === card.since,
	);
	if (!turn) return undefined;
	if (!requestOf(card)) return turn;
	return open ? card : undefined;
}

export function QuickAnswerOverlay({
	queue,
	onClose,
}: {
	queue: readonly WaitingEntry[];
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const now = useSharedClock(60_000);
	const hostRef = useRef<HTMLDivElement>(null);
	const ref = useRef<HTMLDivElement>(null);
	const [root] = useState(overlayRoot);
	// 本次答完的卡：不等服务端的状态推送回来就先出列
	const [answered, setAnswered] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const visible = useMemo(
		() => queue.filter((e) => !answered.has(cardId(e))),
		[queue, answered],
	);
	// 正在看的卡，只在主人作答、跳过或点「下一条」时换（`advance`），队列变化不换。为空：打开以来的都答完了
	const [slot, setSlot] = useState<{
		card: WaitingEntry | null;
		advance: boolean;
	}>(() => ({ card: queue[0] ?? null, advance: false }));
	const card = slot.advance
		? (nextAfter(visible, slot.card) ?? null)
		: slot.card;
	const request = card ? requestOf(card) : undefined;
	const unresolved = useNotifications((s) =>
		s.items.some((n) => n.id === request && !inputAnswered(n)),
	);
	// 自己的作答还没返回时，它从队列里消失多半就是这次作答的结果：等回执，不当成别处作答
	const answering = useAnswering(request);
	const current = card
		? (liveOf(visible, card, unresolved) ?? (answering ? card : undefined))
		: undefined;
	// 换到下一张；或卡出现之后通知才到，从此按这个请求认它
	if (slot.advance || (!request && current && requestOf(current)))
		setSlot({ card: current ?? card, advance: false });
	const gone = card !== null && !current;
	const following = nextAfter(visible, current ?? card);
	const id = current
		? cardId(current)
		: card
			? `gone:${cardId(card)}`
			: "empty";
	const desktop = isDesktopAsk(current?.card ?? current?.input);
	const quick = current && !desktop ? quickOf(current) : null;

	// 按着的键（code）；新卡出现时还有键按着就先不接受数字键，等全部松开
	const held = useRef(new Set<string>());
	const armed = useRef<string | null>(null);
	const idRef = useRef(id);
	const pick: PickRef = useRef(null);
	useLayoutEffect(() => {
		const host = hostRef.current;
		if (!host) return;
		const release = pushModal(host);
		return () => {
			release();
			const { returnFocus } = overlayStore.getState();
			if (returnFocus?.isConnected) returnFocus.focus({ preventScroll: true });
		};
	}, []);
	useLayoutEffect(() => {
		idRef.current = id;
		armed.current = held.current.size === 0 ? id : null;
		// 作答按钮在提交中被禁用或随卡卸载时焦点会掉到 body：拉回浮层，Esc 与数字键才继续有效
		const el = ref.current;
		if (el && !el.contains(document.activeElement))
			el.focus({ preventScroll: true });
	}, [id]);
	// 最近一次按下时、以及这串连击的第一下时显示的卡
	const pressed = useRef<string | null>(null);
	const clicking = useRef<string | null>(null);
	useEffect(() => {
		// 松键可能发生在焦点之外（按钮被禁用的那一刻）：在文档上记松开，只用于解除按键保护，不分发任何操作
		const up = (e: KeyboardEvent) => {
			// macOS 上按着 ⌘ 时别的键不发 keyup：⌘ 松开就当都松开了
			if (e.key === "Meta") held.current.clear();
			else held.current.delete(e.code || e.key);
			if (held.current.size === 0) armed.current = idRef.current;
		};
		const reset = () => {
			held.current.clear();
			armed.current = idRef.current;
		};
		const down = () => {
			pressed.current = idRef.current;
		};
		// 浮层之外的点击（确认框的「取消」）：连击的后几下可能落到刚露出来的卡上，不能接着上次点过的卡算
		const click = (e: MouseEvent) => {
			if (e.detail === 1 && !hostRef.current?.contains(e.target as Node))
				clicking.current = null;
		};
		document.addEventListener("keyup", up, true);
		document.addEventListener("pointerdown", down, true);
		document.addEventListener("click", click, true);
		window.addEventListener("blur", reset);
		return () => {
			document.removeEventListener("keyup", up, true);
			document.removeEventListener("pointerdown", down, true);
			document.removeEventListener("click", click, true);
			window.removeEventListener("blur", reset);
		};
	}, []);

	/** 指针的换卡保护：按下与松开之间换了卡（触屏的点按落在松开时那个位置上的按钮），或双击的后几下落到了新卡上。 */
	const onClickCapture = (e: ReactMouseEvent<HTMLDivElement>) => {
		// 键盘与辅助技术的激活没有按下的过程，键盘由 onKeyDown 把关
		if (e.detail === 0) return;
		const down = pressed.current;
		pressed.current = null;
		if (e.detail === 1) clicking.current = id;
		// 连点「跳过」是在一张张翻，不拦；第一下点在浮层之外的不算
		const skipping =
			clicking.current !== null &&
			e.target instanceof Element &&
			e.target.closest("[data-quick-skip]");
		if (
			(down !== null && down !== id) ||
			(e.detail > 1 && clicking.current !== id && !skipping)
		) {
			e.preventDefault();
			e.stopPropagation();
		}
	};

	const go = () => {
		if (!current) return;
		const to = hrefOf(current);
		leaveThen(t, () => {
			onClose();
			closeOnCompact();
			navigate(to);
		});
	};
	const advance = () => setSlot({ card: current ?? card, advance: true });
	// 作答的提交可能晚于跳过才返回：按提交时的那张卡出列，不动当前显示的卡。得到 409 是别处先答了，不换卡
	const done = (e: WaitingEntry, elsewhere: boolean) => {
		const k = cardId(e);
		setAnswered((s) => new Set(s).add(k));
		if (!elsewhere)
			setSlot((s) =>
				s.card && cardId(s.card) === k ? { card: s.card, advance: true } : s,
			);
	};

	const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		if (e.key === "Escape") {
			e.preventDefault();
			e.stopPropagation();
			// 按住不放的自动重复：取消确认框的那次 Esc 不能接着关掉浮层
			if (!e.repeat) onClose();
			return;
		}
		// 浮层里没有可编辑的地方：输入法的按键（组字中的回车、确认上屏补发的 229）一律不当作操作，也不让按钮把它当点击
		if (isImeKeyEvent(e.nativeEvent)) {
			e.preventDefault();
			return;
		}
		if (e.key === "Tab") {
			trapTab(e, e.currentTarget);
			return;
		}
		const fresh = !held.current.has(e.code || e.key);
		held.current.add(e.code || e.key);
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		// 换卡保护：这张卡出现之前就按着的键（含自动重复）要先松开；回车、空格（含按钮的键盘激活）与数字键共用
		const ready = !e.repeat && fresh && armed.current === idRef.current;
		if (e.key === "Enter" || e.key === " ") {
			if (!ready) {
				e.preventDefault();
				return;
			}
			if (e.key === "Enter" && e.target === e.currentTarget) {
				e.preventDefault();
				go();
			}
			return;
		}
		if (/^[1-9]$/.test(e.key) && quick) {
			e.preventDefault();
			// 数字键不批准工具：点按钮
			if (!ready || isApprovalText(quick.quick.question)) return;
			const option = quick.quick.options[Number(e.key) - 1];
			if (option && pick.current?.id === quick.id) pick.current.run(option.i);
		}
	};

	// 触屏没有这些键，不写按键提示
	const coarse = useCoarsePointer();
	const index = current
		? visible.findIndex((e) => e.key === current.key) + 1
		: 0;
	return createPortal(
		<div
			ref={hostRef}
			// 含遮罩：换成矮一截的说明后，松开的位置可能已在遮罩上，不能把浮层关掉
			onClickCapture={onClickCapture}
			className="fixed inset-0 z-50 flex items-end justify-center sm:items-start sm:px-3 sm:pt-[max(12vh,calc(var(--safe-top)+1rem))] sm:pb-[max(1rem,var(--safe-bottom))]"
		>
			<button
				type="button"
				aria-label={t("common.close")}
				tabIndex={-1}
				className="absolute inset-0 cursor-default bg-scrim"
				// 按下不拿走焦点：这一下被当作连点拦下、浮层没关时，Esc 与数字键仍有效
				onMouseDown={(e) => e.preventDefault()}
				onClick={onClose}
			/>
			<div
				ref={ref}
				role="dialog"
				aria-modal="true"
				aria-label={t("attention.quick.title")}
				tabIndex={-1}
				data-quick-overlay=""
				data-leave-free=""
				onKeyDown={onKeyDown}
				// 手机上与公共弹窗（`Dialog`）一样贴屏幕底边
				className="pop-in dc-bl dc-br relative flex max-h-[85dvh] w-full flex-col overflow-hidden rounded-t-xl bg-panel pb-safe shadow-lg outline-none ring-1 ring-[var(--glass-line)] [--dc-gap:0px] [--dc-r:0px] sm:max-h-full sm:max-w-md sm:rounded-xl sm:pb-0 sm:[--dc-gap:100vmax] sm:[--dc-r:var(--r-xl)]"
			>
				<header className="flex shrink-0 items-center gap-2 border-border border-b px-4 py-2.5 text-xs">
					<Icon name="bolt" size={13} aria-hidden className="text-accent-ink" />
					<span className="min-w-0 flex-1 truncate font-medium text-fg">
						{t("attention.quick.title")}
					</span>
					{index > 0 && (
						<span
							data-quick-count=""
							aria-live="polite"
							className="shrink-0 text-faint tabular-nums"
						>
							{t("attention.quick.count", { i: index, n: visible.length })}
						</span>
					)}
					<IconButton
						icon="close"
						box="sm"
						label={t("common.close")}
						onClick={onClose}
					/>
				</header>
				{current ? (
					<EntryBody
						key={id}
						entry={current}
						quick={quick}
						desktop={desktop}
						now={now}
						pick={pick}
						onDone={done}
					/>
				) : (
					<div
						role="status"
						data-quick-gone={gone ? "" : undefined}
						className="flex flex-col gap-1.5 px-4 py-6 text-center text-muted text-sm"
					>
						{gone && card && (
							<span className="truncate font-medium text-fg">
								{titleOf(card, t)}
							</span>
						)}
						<span>
							{gone
								? t("attention.quick.gone")
								: following
									? t("attention.quick.pill", { count: visible.length })
									: t("attention.quick.empty")}
						</span>
					</div>
				)}
				{!current && following && (
					<footer className="flex shrink-0 items-center gap-2 border-border border-t px-4 py-2.5">
						<span className="min-w-0 flex-1 truncate text-2xs text-faint">
							{!coarse && t("attention.quick.hintGone")}
						</span>
						<Button key={id} data-quick-next="" onClick={advance}>
							{t("attention.quick.next")}
							<Icon name="chevronRight" size={12} aria-hidden />
						</Button>
					</footer>
				)}
				{current && (
					<footer className="flex shrink-0 items-center gap-2 border-border border-t px-4 py-2.5">
						<span className="min-w-0 flex-1 truncate text-2xs text-faint">
							{!coarse &&
								t(
									quick && !isApprovalText(quick.quick.question)
										? "attention.quick.hintQuick"
										: "attention.quick.hint",
								)}
						</span>
						{following && (
							<Button variant="ghost" data-quick-skip="" onClick={advance}>
								{t("attention.quick.skip")}
							</Button>
						)}
						<Button
							// 换卡就换一个按钮：在上一张卡上按下的空格，松开时不会激活它
							key={id}
							variant={quick ? "secondary" : "accent"}
							data-quick-go=""
							onClick={go}
						>
							{t(desktop ? "attention.openComputer" : "attention.handle")}
							<Icon name="chevronRight" size={12} aria-hidden />
						</Button>
					</footer>
				)}
			</div>
		</div>,
		root,
	);
}

/** 提问的正文：去掉排版记号的一段。 */
export function questionText(e: WaitingEntry): string | undefined {
	return e.question && plainSnippet(e.question.question).text;
}

export function titleOf(e: WaitingEntry, t: TFunction): string {
	if (e.question) return questionText(e)?.split("\n", 1)[0] ?? "";
	if (!e.card) {
		const thread = e.thread ?? indexStore.getState().threads[e.threadId];
		return parseTitleCard(thread?.title ?? "").text || t("thread.untitled");
	}
	// 确认卡写要动的对象，和首页、右侧栏同一句，不用帧里的标题
	const mode = waitingAnswerOf(e.card);
	return mode.kind === "confirm"
		? waitingObject(e.card, mode, t)
		: (gateTitleLine(e.card.title, t) ?? e.card.title);
}

/** 卡面认得出的确认卡；其余为 null，照问题原文显示。 */
function confirmCardOf(
	e: WaitingEntry,
): { card: ConfirmCard; message: string } | null {
	const mode = e.card ? waitingAnswerOf(e.card) : null;
	if (mode?.kind !== "confirm") return null;
	const card = parseConfirmCard(mode.req);
	return card && { card, message: mode.req.message };
}

/**
 * 卡面已写全原文里每一项的种类（对照 `internal/coord` 各处的 `confirmReq` 核对过）。不在这里的（如删除定时，编号只在
 * 原文里）和以后新增的，卡面下面照样附原文。
 */
const COVERED: ReadonlySet<string> = new Set([
	"schedule_create",
	"api_call",
	"config_put",
	"config_delete",
	"update_profile",
	"write_skill",
	"delete_skill",
	"create_bot",
	"archive_bot",
]);

/** 弹窗里直接批准的确认卡：和对话里那张同一套卡面，参数全文默认展开；原文有而卡面没有的不能丢。 */
function ConfirmDetail({
	card,
	message,
	question,
}: {
	card: ConfirmCard;
	/** 帧的说明原文，不含标题 */
	message: string;
	/** 通知里的整段问题（标题加说明） */
	question: string;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const expired = useCardExpired(card);
	const [open, setOpen] = useState(true);
	// 弹窗标题已写「新建定时「…」」：时间单独一行，卡面不带时间就不再重复标题
	const untimed = { ...card, at: undefined, repeat: undefined };
	const line = (c: ConfirmCard) =>
		describeCard(c, t, formatDateTime, (k) => i18n.exists(k)) ?? "";
	const when = line(card)
		.slice(line(untimed).length)
		.replace(/^[，,]\s*/, "");
	return (
		<div className="flex flex-col gap-2.5">
			{when && (
				<p
					data-quick-when=""
					className="m-0 font-medium text-fg text-sm leading-5 first-letter:uppercase"
				>
					{when}
				</p>
			)}
			<ConfirmCardView
				card={when ? untimed : card}
				// 认不出的种类由卡面直接显示原文
				message={question}
				expired={expired}
				params={{ open, setOpen, long: false, unread: false }}
			/>
			{!COVERED.has(card.kind) &&
				i18n.exists(`assistant.card.kind.${card.kind}`) && (
					<p
						data-quick-original=""
						className="m-0 whitespace-pre-wrap break-words text-muted text-xs"
					>
						{message}
					</p>
				)}
		</div>
	);
}

/** 当前卡的键盘作答入口，带着它所属的通知 id。 */
type PickRef = {
	current: { id: string; run(option: number): void } | null;
};

function EntryBody({
	entry,
	quick,
	desktop,
	now,
	pick,
	onDone,
}: {
	entry: WaitingEntry;
	quick: { id: string; quick: AttentionQuickAnswer } | null;
	/** 桌面请求：只给「去处理」，标出要去电脑上操作 */
	desktop: boolean;
	now: number;
	pick: PickRef;
	onDone: (entry: WaitingEntry, elsewhere: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const title = titleOf(entry, t);
	const body = entry.card
		? entry.card.summary
		: entry.resize
			? entry.resize.reason
			: (questionText(entry)?.split("\n").slice(1).join("\n").trim() ??
				entry.input?.body ??
				"");
	const preview = approvalLine(undefined, body, t) ?? body;
	const confirm = useMemo(
		() => (quick ? confirmCardOf(entry) : null),
		[quick, entry],
	);
	return (
		<div
			data-quick-card={entry.key}
			className="flex min-h-0 min-w-0 flex-1 flex-col gap-2 px-4 pt-3 pb-3.5"
		>
			<div className="flex min-w-0 shrink-0 items-baseline gap-2">
				<h3
					// 能直接批准的卡要看全是对什么做：不截断
					className={`m-0 min-w-0 flex-1 font-medium text-fg text-sm ${confirm ? "break-words" : "truncate"}`}
				>
					{title}
				</h3>
				<Waited since={entry.since} now={now} className="shrink-0 text-2xs" />
			</div>
			{(entry.card || entry.resize || desktop) && (
				<p className="-mt-1 m-0 shrink-0 truncate text-muted text-xs">
					{t(
						entry.card
							? waitingActionKey(entry.card)
							: entry.resize
								? "orbResize.inboxSection"
								: "attention.action.desktop_ask",
					)}
				</p>
			)}
			{quick ? (
				<QuickBody
					id={quick.id}
					threadId={entry.threadId}
					quick={
						confirm
							? {
									...quick.quick,
									partial:
										confirm.card.paramsTruncated ||
										confirm.card.diff?.omitted === true,
								}
							: quick.quick
					}
					detail={
						confirm && (
							<ConfirmDetail {...confirm} question={quick.quick.question} />
						)
					}
					pick={pick}
					onDone={(elsewhere) => onDone(entry, elsewhere)}
				/>
			) : (
				preview && (
					<p className="m-0 line-clamp-4 shrink-0 whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-muted text-xs leading-relaxed">
						{preview}
					</p>
				)
			)}
		</div>
	);
}

function QuickBody({
	id,
	threadId,
	quick,
	detail,
	pick,
	onDone,
}: {
	id: string;
	threadId: string;
	quick: AttentionQuickAnswer;
	detail?: ReactNode;
	pick: PickRef;
	onDone: (elsewhere: boolean) => void;
}): ReactNode {
	const state = useQuickAnswer(id, onDone);
	useLayoutEffect(() => {
		pick.current = {
			id,
			run: (option) => {
				if (state.busy === null) void state.pick(option);
			},
		};
		return () => {
			pick.current = null;
		};
	});
	return (
		<QuickAnswerBody
			threadId={threadId}
			quick={quick}
			state={state}
			className="flex-1"
			hotkeys
			detail={detail}
			scrollable
		/>
	);
}
