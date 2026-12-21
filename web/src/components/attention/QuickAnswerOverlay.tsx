/**
 * 跨线程原地快答浮层（T05）与等待队列的应用级接线（T10、T19）。
 * - 队列：`lib/inbox.ts` 的 `waitingQueue`（等待输入的工作线程 + Bot 卡，等得最久的在前）。
 * - 唤出：动作「快答」（默认 ⇧⌘Y）或侧栏铃铛旁的「N 件等你」胶囊；不自动弹出，不切路由，原页面的滚动与草稿不受影响。
 * - 一次显示一项：可一触作答的复用 `QuickAnswer`（数字键 n 选第 n 个选项）；复杂审批、守门人、桌面请求（登录、验证码、
 *   桌面接管等 `desktop_ask_user`，不论来自工作线程还是 Bot）与没有快答的线程只给「去处理」（跳回原页面）：桌面请求的
 *   「完成」必须在桌面上真做完才能点，浮层里点了等于对 agent 谎报已完成。答完一项显示下一项；另一端已作答
 *   （`notifications.resolved` 或线程离开等你状态）时撤下这张卡。同一线程几个待答请求并存时按请求（通知 id）各算一张卡。
 * - 预览不算已读：不发 focus、不标已读（在场推送据 focus 判断）。
 * - 键盘：Esc 关闭并把焦点还给唤出前的元素；Tab 在浮层内循环；输入法组字中的回车不响应；新卡出现时若还有键按着，要等它
 *   松开才接受数字键、回车与空格（含按钮的键盘激活），上一张卡的按键（含自动重复）不会落到新卡上。
 * - 浮层限高在视口内：问题正文独立滚动，选项与底部操作始终可见（站内快答不限问题长度）。
 * - `QuickAnswerHost`（应用壳挂一次）另登记「下一个等我的线程」（默认 ⇧⌘U，循环），并把等你作答的数量写进标签页标题
 *   「(N) Oryn」与 PWA 角标。
 */
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useAttention } from "../../api/attention-queries";
import { useRegisterActions } from "../../lib/actions";
import type { AttentionQuickAnswer } from "../../lib/attention";
import { useSharedClock } from "../../lib/clock";
import { parseDesktopAsk } from "../../lib/desktop-ask";
import { isImeKeyEvent } from "../../lib/ime";
import {
	nextWaiting,
	type WaitingEntry,
	waitingEntryHref,
	waitingQueue,
} from "../../lib/inbox";
import { trapTab } from "../../lib/modal";
import { parseTitleCard } from "../../lib/title";
import { useNotifications } from "../../state/notifications";
import { indexStore, useIndex } from "../../state/stores";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { QuickAnswerBody, useQuickAnswer } from "./QuickAnswer";
import { Waited } from "./Waited";
import { waitingActionKey } from "./WaitingCard";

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
	const { returnFocus } = overlayStore.getState();
	overlayStore.setState({ open: false, returnFocus: null });
	if (returnFocus?.isConnected) returnFocus.focus({ preventScroll: true });
}

/** 等你作答的队列（见 `waitingQueue`）：随线程索引、Bot 卡、通知与分钟钟更新。 */
export function useWaitingQueue(): WaitingEntry[] {
	const threads = useIndex((s) => s.threads);
	const notifications = useNotifications((s) => s.items);
	const waiting = useAttention().data?.waiting;
	const now = useSharedClock(60_000);
	return useMemo(
		() =>
			waitingQueue(Object.values(threads), waiting ?? [], notifications, now),
		[threads, waiting, notifications, now],
	);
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
	const queue = useWaitingQueue();
	const open = useStore(overlayStore, (s) => s.open);
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const next = nextWaiting(queue, placeOf(pathname), hrefOf);
	useRegisterActions({
		quickAnswer: queue.length > 0 ? openQuickAnswer : undefined,
		nextWaitingThread: next ? () => navigate(hrefOf(next)) : undefined,
	});
	useWaitingTitle(queue.length);
	return open ? (
		<QuickAnswerOverlay queue={queue} onClose={closeQuickAnswer} />
	) : null;
}

/** 铃铛旁的「N 件等你」：点开快答浮层；没有等你的项时不显示。 */
export function WaitingPill(): ReactNode {
	const { t } = useTranslation();
	const n = useWaitingQueue().length;
	if (n === 0) return null;
	return (
		<button
			type="button"
			data-waiting-pill=""
			aria-haspopup="dialog"
			onClick={openQuickAnswer}
			className="inline-flex h-6 shrink-0 items-center gap-1 rounded-full bg-accent-soft px-2 font-medium text-accent-ink text-xs tabular-nums transition-colors duration-150 hover:bg-accent/20"
		>
			<Icon name="bolt" size={12} aria-hidden />
			{t("attention.quick.pill", { count: n })}
		</button>
	);
}

/**
 * 一张卡的身份：同一线程再次进入等待（等待起点变了）或换了一个待答请求（通知 id 变了：同线程几个请求并存时答掉一个、
 * 新一轮的通知晚于线程状态到达）都算新卡。
 */
function cardId(e: WaitingEntry): string {
	return `${e.key}@${e.since}#${e.input?.id ?? e.card?.notificationId ?? ""}`;
}

/**
 * 是否桌面请求（`desktop_ask_user`：登录、验证码、人工验证、桌面接管等）：Bot 卡按卡的种类，另按问题与选项的格式
 * 识别（工作线程的 input 通知只是普通的「完成 / 跳过」二选一，服务端照样给快答）。
 */
function isDesktopAsk(e: WaitingEntry): boolean {
	if (e.card?.kind === "desktop_ask") return true;
	const q = e.card ? e.card.quickAnswer : e.input?.quickAnswer;
	return (
		q !== undefined &&
		parseDesktopAsk(
			q.question,
			q.options.map((o) => o.label),
		) !== null
	);
}

/** 可一触作答时的通知与问题；复杂审批、守门人、桌面请求与没有快答的线程为 null（只给「去处理」）。 */
function quickOf(
	e: WaitingEntry,
): { id: string; quick: AttentionQuickAnswer } | null {
	if (isDesktopAsk(e)) return null;
	const c = e.card;
	if (c)
		return c.notificationId &&
			c.quickAnswer &&
			c.kind !== "gate" &&
			c.kind !== "gate_queued"
			? { id: c.notificationId, quick: c.quickAnswer }
			: null;
	return e.input?.quickAnswer
		? { id: e.input.id, quick: e.input.quickAnswer }
		: null;
}

type Cursor = { key: string; since: number };

/** 当前显示的一项：游标所在的项；它已出列时取队列里排在它后面的下一项，再没有就回到队首。 */
function currentOf(
	visible: readonly WaitingEntry[],
	cursor: Cursor | null,
): WaitingEntry | undefined {
	if (!cursor) return visible[0];
	return (
		visible.find((e) => e.key === cursor.key) ??
		visible.find(
			(e) =>
				e.since > cursor.since ||
				(e.since === cursor.since && e.key > cursor.key),
		) ??
		visible[0]
	);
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
	const ref = useRef<HTMLDivElement>(null);
	// 本次答完的卡：不等服务端的状态推送回来就先显示下一项
	const [answered, setAnswered] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const [cursor, setCursor] = useState<Cursor | null>(null);
	const visible = useMemo(
		() => queue.filter((e) => !answered.has(cardId(e))),
		[queue, answered],
	);
	const current = currentOf(visible, cursor);
	const id = current ? cardId(current) : null;
	const quick = current ? quickOf(current) : null;
	const desktop = current ? isDesktopAsk(current) : false;

	// 按着的键（code）；新卡出现时还有键按着就先不接受数字键，等全部松开
	const held = useRef(new Set<string>());
	const armed = useRef<string | null>(null);
	const idRef = useRef(id);
	const pick = useRef<((option: number) => void) | null>(null);
	useLayoutEffect(() => {
		idRef.current = id;
		armed.current = held.current.size === 0 ? id : null;
		// 作答按钮在提交中被禁用或随卡卸载时焦点会掉到 body：拉回浮层，Esc 与数字键才继续有效
		const el = ref.current;
		if (el && !el.contains(document.activeElement))
			el.focus({ preventScroll: true });
	}, [id]);
	useEffect(() => {
		// 松键可能发生在焦点之外（按钮被禁用的那一刻）：在文档上记松开，只用于解除按键保护，不分发任何操作
		const up = (e: KeyboardEvent) => {
			held.current.delete(e.code || e.key);
			if (held.current.size === 0) armed.current = idRef.current;
		};
		const reset = () => {
			held.current.clear();
			armed.current = idRef.current;
		};
		document.addEventListener("keyup", up, true);
		window.addEventListener("blur", reset);
		return () => {
			document.removeEventListener("keyup", up, true);
			window.removeEventListener("blur", reset);
		};
	}, []);

	const go = () => {
		if (!current) return;
		const to = hrefOf(current);
		onClose();
		navigate(to);
	};
	const skip = () => {
		if (!current || visible.length < 2) return;
		const i = visible.indexOf(current);
		const n = visible[(i + 1) % visible.length];
		if (n) setCursor({ key: n.key, since: n.since });
	};
	// 作答的提交可能晚于跳过才返回：按提交时的那张卡出列，不动当前显示的卡
	const done = (e: WaitingEntry) => {
		const k = cardId(e);
		setCursor((c) => c ?? { key: e.key, since: e.since });
		setAnswered((s) => new Set(s).add(k));
	};

	const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		if (e.key === "Escape") {
			e.preventDefault();
			e.stopPropagation();
			onClose();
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
			if (!ready) return;
			const option = quick.quick.options[Number(e.key) - 1];
			if (option) pick.current?.(option.i);
		}
	};

	const index = current ? visible.indexOf(current) + 1 : 0;
	return (
		<div className="fixed inset-0 z-50 flex items-start justify-center px-3 pt-[max(12vh,calc(var(--safe-top)+1rem))] pb-[max(1rem,var(--safe-bottom))]">
			<button
				type="button"
				aria-label={t("common.close")}
				tabIndex={-1}
				className="absolute inset-0 cursor-default bg-scrim"
				onClick={onClose}
			/>
			<div
				ref={ref}
				role="dialog"
				aria-modal="true"
				aria-label={t("attention.quick.title")}
				tabIndex={-1}
				data-quick-overlay=""
				onKeyDown={onKeyDown}
				className="relative flex max-h-full w-full max-w-md flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-lg outline-none"
			>
				<header className="flex shrink-0 items-center gap-2 border-border border-b px-4 py-2.5 text-xs">
					<Icon name="bolt" size={13} aria-hidden className="text-accent-ink" />
					<span className="min-w-0 flex-1 truncate font-medium text-fg">
						{t("attention.quick.title")}
					</span>
					{current && (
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
						key={id ?? ""}
						entry={current}
						quick={quick}
						desktop={desktop}
						now={now}
						pick={pick}
						onDone={done}
					/>
				) : (
					<p className="m-0 px-4 py-6 text-center text-muted text-sm">
						{t("attention.quick.empty")}
					</p>
				)}
				{current && (
					<footer className="flex shrink-0 items-center gap-2 border-border border-t px-4 py-2.5">
						<span className="min-w-0 flex-1 truncate text-2xs text-faint">
							{t(quick ? "attention.quick.hintQuick" : "attention.quick.hint")}
						</span>
						{visible.length > 1 && (
							<Button variant="ghost" onClick={skip}>
								{t("attention.quick.skip")}
							</Button>
						)}
						<Button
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
		</div>
	);
}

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
	pick: { current: ((option: number) => void) | null };
	onDone: (entry: WaitingEntry) => void;
}): ReactNode {
	const { t } = useTranslation();
	const title = entry.card
		? entry.card.title
		: parseTitleCard(entry.thread?.title ?? "").text || t("thread.untitled");
	const preview = entry.card ? entry.card.summary : (entry.input?.body ?? "");
	return (
		<div
			data-quick-card={entry.key}
			className="flex min-h-0 min-w-0 flex-1 flex-col gap-2 px-4 pt-3 pb-3.5"
		>
			<div className="flex min-w-0 shrink-0 items-baseline gap-2">
				<h3 className="m-0 min-w-0 flex-1 truncate font-medium text-fg text-sm">
					{title}
				</h3>
				<Waited since={entry.since} now={now} className="shrink-0 text-2xs" />
			</div>
			{(entry.card || desktop) && (
				<p className="-mt-1 m-0 shrink-0 truncate text-muted text-xs">
					{t(
						entry.card
							? waitingActionKey(entry.card)
							: "attention.action.desktop_ask",
					)}
				</p>
			)}
			{quick ? (
				<QuickBody
					id={quick.id}
					quick={quick.quick}
					pick={pick}
					onDone={() => onDone(entry)}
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
	quick,
	pick,
	onDone,
}: {
	id: string;
	quick: AttentionQuickAnswer;
	pick: { current: ((option: number) => void) | null };
	onDone: () => void;
}): ReactNode {
	const state = useQuickAnswer(id, onDone);
	useLayoutEffect(() => {
		pick.current = (option) => {
			if (state.busy === null) void state.pick(option);
		};
		return () => {
			pick.current = null;
		};
	});
	return (
		<QuickAnswerBody
			quick={quick}
			state={state}
			className="flex-1"
			hotkeys
			scrollable
		/>
	);
}
