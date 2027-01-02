/**
 * 跨线程原地作答的弹窗（T05、T10、T19）：一次一件，谁要做什么、点了会怎样，按钮写动作。卡和收件箱里的是同一张（`AskCard`）。
 * - 队列：`waiting-queue.ts` 的 `useWaitingQueue`，和收件箱、首页、侧栏同一份，等得最久的在前。
 * - 唤出：动作「快答」（默认 ⇧⌘Y）或侧栏收件箱那一行的件数；不自动弹出，不切路由，原页面的滚动与草稿不受影响。
 * - 桌面请求（登录、验证码）、授权、批计划只能去别处办：给「去……」。它们的「完成」必须真做完才能点，这里点了等于对 agent 谎报。
 * - 换卡只有两条路：主人自己答完或跳过后显示下一件；这件在别处作答、撤回或过期（`notifications.resolved`、线程离开等你状态、
 *   作答得到 409）时**不换**，原处说明它已失效、什么都不提交，点「下一件」才换。否则正要按给旧卡的「1」会落到新卡上。
 *   同一线程来了新请求也不顶掉正在看的那张。
 * - 还能撤回的那件换走以后，浮在弹窗上沿外面，放不下时收进来；撤回就回到那一件，正在写的这件草稿留着。
 * - 答完停 {@link HOLD_MS} 看清结果再换；走到头写答了几件、留着几件。只有一件时不写第几件，答完直接收起。
 * - 预览不算已读：不发 focus、不标已读（在场推送据 focus 判断）。
 * - 键盘：Esc 关闭并把焦点还给唤出前的元素；Tab 在浮层内循环；数字键选选项，不批准任何东西；回车是这张卡的主要动作，
 *   内容还没看到底时先往下翻，要点两次的不接回车。输入法组字中的按键不响应；新卡出现时若还有键按着，要等它松开才接受按键，
 *   上一张卡的按键（含自动重复）不会落到新卡上。鼠标与触屏同理：换卡前按下、换卡后松开的那一下，以及双击的第二下，不算点在新卡上。
 * - 浮层登记为模态层：背后的页面 `inert`，新来的提问抢不走焦点。
 * - `QuickAnswerHost`（应用壳挂一次）另登记「下一个等我的线程」（默认 ⇧⌘U，循环），并把等你作答的数量写进标签页标题
 *   「(N) Oryn」与 PWA 角标。
 */
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type MouseEvent as ReactMouseEvent,
	type ReactNode,
	type Ref,
	type RefObject,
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
import { askLine, askViewOf } from "../../lib/ask-view";
import { closeTopLayer, useLayerBack } from "../../lib/back-guard";
import { useSharedClock } from "../../lib/clock";
import { type Held, heldOf, phaseOf } from "../../lib/held";
import { isImeKeyEvent } from "../../lib/ime";
import {
	cardId,
	inboxStateOf,
	inputAnswered,
	nextWaiting,
	requestOf,
	type WaitingEntry,
	waitingEntryHref,
} from "../../lib/inbox";
import { leaveThen } from "../../lib/leave-page";
import { overlayRoot, pushModal, trapTab } from "../../lib/modal";
import { plainSnippet } from "../../lib/plain-snippet";
import { type UndoResult, useHeldAnswers } from "../../state/held-answers";
import { useNotifications } from "../../state/notifications";
import { indexStore, useIndex } from "../../state/stores";
import { picturesStore } from "../../state/viewing-pictures";
import { closeOnCompact } from "../layout/pane-parts";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { SETTLE_MS } from "../ui/twice";
import { AskCard } from "./AskCard";
import { ASK_BUTTON, AskKey, HOLD_MS } from "./AskVerdict";
import { AskFace, useWhoKeys } from "./ask-who";
import { useGone } from "./gone-text";
import { Undo, useHeldPhase } from "./Held";
import { useAnswering } from "./QuickAnswer";
import { useWaitingQueue } from "./waiting-queue";

/** 外沿那条离弹窗、离屏幕顶多远 */
const STRIP_GAP = 8;
/** 换下一件时旧的先淡出 */
const OUT_MS = 130;

interface OverlayState {
	open: boolean;
	/** 从哪一件开始（`cardId`）；为空从等得最久的开始 */
	from: string | null;
	/** 唤出前的焦点：关闭时还回去 */
	returnFocus: HTMLElement | null;
}

const overlayStore = createStore<OverlayState>(() => ({
	open: false,
	from: null,
	returnFocus: null,
}));

export function openQuickAnswer(from: string | null = null): void {
	if (overlayStore.getState().open) return;
	const el = document.activeElement;
	overlayStore.setState({
		open: true,
		from,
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
		quickAnswer: queue.length > 0 ? () => openQuickAnswer() : undefined,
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
	const inner = useRef<HTMLDivElement>(null);
	const [root] = useState(overlayRoot);
	/** 这次跳过的 */
	const [skipped, setSkipped] = useState<ReadonlySet<string>>(() => new Set());
	/** 这次自己答掉的 */
	const [mine, setMine] = useState<readonly WaitingEntry[]>([]);
	/** 中途在别处没了的件数 */
	const [lost, setLost] = useState(0);
	/** 刚答完、停着给人看结果的那张；`stored` 是服务端存着、还能撤回的 */
	const [held, setHeld] = useState<{
		card: WaitingEntry;
		text: string;
		stored?: boolean;
	}>();
	const records = useHeldAnswers();
	const [leaving, setLeaving] = useState(false);
	const visible = useMemo(
		() => queue.filter((e) => !skipped.has(cardId(e))),
		[queue, skipped],
	);
	// 正在看的卡，只在主人作答、跳过或点「下一件」时换（`advance`），队列变化不换。为空：打开以来的都答完了
	const [slot, setSlot] = useState<{
		card: WaitingEntry | null;
		advance: boolean;
	}>(() => {
		const { from } = overlayStore.getState();
		return {
			card: queue.find((e) => cardId(e) === from) ?? queue[0] ?? null,
			advance: false,
		};
	});
	const card = slot.advance
		? (nextAfter(visible, slot.card) ?? null)
		: slot.card;
	const request = card ? requestOf(card) : undefined;
	const unresolved = useNotifications((s) =>
		s.items.some((n) => n.id === request && !inputAnswered(n)),
	);
	// 自己的作答还没返回时，它从队列里消失多半就是这次作答的结果：等回执，不当成别处作答
	const answering = useAnswering(request);
	const settled =
		held !== undefined && card !== null && cardId(held.card) === cardId(card);
	const current = card
		? (liveOf(visible, card, unresolved) ??
			(answering || settled ? card : undefined))
		: undefined;
	// 换到下一张；或卡出现之后通知才到，从此按这个请求认它
	if (slot.advance || (!request && current && requestOf(current)))
		setSlot({ card: current ?? card, advance: false });
	// 在别处作答、撤回或过期：卡留在原处，说明它失效了
	const gone = card !== null && !current;
	const shown = current ?? card;
	const following = nextAfter(visible, shown);
	const id = shown ? cardId(shown) : "end";
	// 撤回了的、没送成的又回到清单里，不算答过
	const answered = useMemo(() => {
		const back = new Set(queue.map(cardId));
		return mine.filter((e) => !back.has(cardId(e)));
	}, [mine, queue]);
	const passed = skipped.size + answered.length;
	const rest =
		visible.filter((e) => !shown || cardId(e) !== id).length + (shown ? 1 : 0);
	const total = passed + rest;
	const one = total === 1;

	// 按着的键（code）；新卡出现时还有键按着就先不接受数字键，等全部松开
	const pressedKeys = useRef(new Set<string>());
	const armed = useRef<string | null>(null);
	const idRef = useRef("");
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
	// 眼前能点的东西换了一批就算换了一件：别处答掉后按钮变成「下一件」，按着的那一下也不能落上去
	const face = gone ? `${id}:gone` : id;
	useLayoutEffect(() => {
		idRef.current = face;
		armed.current = pressedKeys.current.size === 0 ? face : null;
		// 换了一件：刚点过的按钮不留焦点，不然按回车会把下一件也跳掉；要写字的由它自己的输入框接走
		if (!picturesStore.getState().session)
			ref.current?.focus({ preventScroll: true });
	}, [face]);
	// 最近一次按下时、以及这串连击的第一下时显示的卡
	const pressed = useRef<string | null>(null);
	const clicking = useRef<string | null>(null);
	useEffect(() => {
		// 松键可能发生在焦点之外（按钮被禁用的那一刻）：在文档上记松开，只用于解除按键保护，不分发任何操作
		const up = (e: KeyboardEvent) => {
			// macOS 上按着 ⌘ 时别的键不发 keyup：⌘ 松开就当都松开了
			if (e.key === "Meta") pressedKeys.current.clear();
			else pressedKeys.current.delete(e.code || e.key);
			if (pressedKeys.current.size === 0) armed.current = idRef.current;
		};
		const reset = () => {
			pressedKeys.current.clear();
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

	// 刚从外沿那条撤回：手机连点不一定记成双击，键盘也没有按下的位置，按时间再拦一道
	const undone = useRef(Number.NEGATIVE_INFINITY);

	/** 指针的换卡保护：按下与松开之间换了卡（触屏的点按落在松开时那个位置上的按钮），或双击的后几下落到了新卡上。 */
	const onClickCapture = (e: ReactMouseEvent<HTMLDivElement>) => {
		if (performance.now() - undone.current < SETTLE_MS) {
			e.preventDefault();
			e.stopPropagation();
			return;
		}
		// 键盘与辅助技术的激活没有按下的过程，键盘由 onKeyDown 把关
		if (e.detail === 0) return;
		const down = pressed.current;
		pressed.current = null;
		if (e.detail === 1) clicking.current = face;
		// 连点「跳过」是在一张张翻，不拦；第一下点在浮层之外的不算
		const skipping =
			clicking.current !== null &&
			e.target instanceof Element &&
			e.target.closest("[data-quick-skip]");
		if (
			(down !== null && down !== face) ||
			(e.detail > 1 && clicking.current !== face && !skipping)
		) {
			e.preventDefault();
			e.stopPropagation();
		}
	};

	const leave = (to: string) =>
		leaveThen(t, () =>
			closeTopLayer(() => {
				onClose();
				closeOnCompact();
				navigate(to);
			}),
		);
	// 手机按返回：只关弹窗，留在原来那一页。答过的照常送
	useLayerBack(true, onClose);
	const advance = () => setSlot({ card: shown, advance: true });
	const skip = () => {
		if (!shown) return;
		setSkipped((s) => new Set(s).add(cardId(shown)));
		advance();
	};
	const dropGone = () => {
		if (one) return onClose();
		setLost((n) => n + 1);
		advance();
	};

	// 答完停一下看清结果，旧的先淡出，再换下一件；只有这一件时直接收起
	const finish = useRef(onClose);
	finish.current = () => {
		if (!held) return;
		setLeaving(false);
		setHeld(undefined);
		if (one) return onClose();
		// 撤回后再答的是同一件，只算一次
		setMine((m) => [
			...m.filter((e) => cardId(e) !== cardId(held.card)),
			held.card,
		]);
		// 提交途中已经点了「先跳过」：那张照记答过，不动眼前的
		setSlot((s) =>
			s.card && cardId(s.card) === cardId(held.card)
				? { card: s.card, advance: true }
				: s,
		);
	};
	const stored = held?.stored ? heldOf(records.values(), held.card) : undefined;
	const until = stored?.until;
	// 正在看图：先不换，关掉灯箱再接着
	const viewing = useStore(picturesStore, (s) => s.session !== null);
	useEffect(() => {
		if (!held) return;
		if (viewing) return setLeaving(false);
		// 只有这一件时，等到不能撤回了再收起
		const wait =
			one && until !== undefined
				? Math.max(HOLD_MS, until - Date.now())
				: HOLD_MS;
		const out = setTimeout(() => setLeaving(true), wait);
		const done = setTimeout(() => finish.current(), wait + OUT_MS);
		return () => {
			clearTimeout(out);
			clearTimeout(done);
		};
	}, [held, one, until, viewing]);
	// 停着的时候撤回了、没送成：这张卡接着答
	const state = stored?.answer.state;
	if (held && (state === "undone" || state === "failed")) {
		setHeld(undefined);
		setLeaving(false);
	}

	/** 前面答过的里，最后一件还能撤回的：浮在弹窗上沿外面。它撤回了，再前一件还来得及就轮到那件。 */
	const prev = held
		? undefined
		: answered
				.toReversed()
				.map((e) => heldOf(records.values(), e))
				.find((h) => h && phaseOf(h, Date.now()) === "undoable");
	const strip = useHeldPhase(prev) === "undoable" ? prev : undefined;
	const back = (r: UndoResult, entry: WaitingEntry | undefined) => {
		if (r !== "undone" || !entry) return;
		setLeaving(false);
		undone.current = performance.now();
		setSlot({ card: entry, advance: false });
	};
	const panel = useRef<HTMLDivElement>(null);
	const stripRef = useRef<HTMLDivElement>(null);
	const inside = useNoRoomAbove(
		hostRef,
		panel,
		inner,
		stripRef,
		strip?.answer.id,
	);
	const bar = strip?.mine && (
		<PreviousAnswer
			key={strip.answer.id}
			ref={stripRef}
			held={strip}
			inside={inside}
			onDone={(r) => back(r, strip.mine?.entry)}
		/>
	);

	// 高度跟着内容走，换卡时平滑过去
	const [height, setHeight] = useState<number>();
	useLayoutEffect(() => {
		const el = inner.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setHeight(el.offsetHeight));
		ro.observe(el);
		return () => ro.disconnect();
	}, []);

	const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		const target = e.target as HTMLElement;
		const typing = target.matches("textarea, input:not([type=checkbox])");
		// 输入法的按键（组字中的回车、Esc 取消组字、确认上屏补发的 229）一律不当作操作；不在写字时也不让按钮把它当点击
		if (isImeKeyEvent(e.nativeEvent)) {
			if (!typing) e.preventDefault();
			return;
		}
		if (e.key === "Escape") {
			e.preventDefault();
			e.stopPropagation();
			// 按住不放的自动重复：取消确认框的那次 Esc 不能接着关掉浮层
			if (!e.repeat) onClose();
			return;
		}
		if (e.key === "Tab") {
			trapTab(e, e.currentTarget);
			return;
		}
		const fresh = !pressedKeys.current.has(e.code || e.key);
		pressedKeys.current.add(e.code || e.key);
		if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
		// 换卡保护：这张卡出现之前就按着的键（含自动重复）要先松开；回车、空格（含按钮的键盘激活）与数字键共用
		const ready = !e.repeat && fresh && armed.current === idRef.current;
		if (typing) return;
		if (e.key === " " && !ready) return e.preventDefault();
		if (e.key === "Enter") {
			const main = target.closest("[data-ask-main]") !== null;
			if (!ready) return e.preventDefault();
			// 别的按钮（不做、详情、先跳过）拿着焦点时，回车就是点它
			if (!main && target.closest("button, a")) return;
			e.preventDefault();
			// 内容还没看到底：先展开，再往下翻，到底了才轮到主要动作
			const lines = ref.current?.querySelector<HTMLElement>("[data-ask-lines]");
			if (lines) return lines.click();
			const box = ref.current?.querySelector<HTMLElement>("[data-ask-body]");
			if (box && box.scrollHeight - box.scrollTop - box.clientHeight > 2) {
				box.scrollBy({ top: box.clientHeight * 0.85, behavior: "smooth" });
				return;
			}
			ref.current
				?.querySelector<HTMLElement>("[data-ask-main]:not(:disabled)")
				?.click();
			return;
		}
		if (/^[1-9]$/.test(e.key) && ready) {
			const option = ref.current?.querySelector<HTMLElement>(
				`[data-ask-option="${e.key}"]:not([inert])`,
			);
			if (!option) return;
			e.preventDefault();
			option.click();
		}
	};

	const shut = (
		<IconButton
			icon="close"
			box="sm"
			label={t("common.close")}
			className="-mr-1 self-start"
			onClick={onClose}
		/>
	);
	const at = Math.min(total, passed + 1);
	return createPortal(
		<div
			ref={hostRef}
			// 含遮罩：换成矮一截的卡后，松开的位置可能已在遮罩上，不能把浮层关掉
			onClickCapture={onClickCapture}
			className="fixed inset-0 z-50 flex items-end justify-center px-2 pt-2 pb-[calc(0.5rem+var(--kb-inset))] sm:items-start sm:px-3 sm:pt-[max(11vh,calc(var(--safe-top)+1rem))] sm:pb-[max(1rem,var(--safe-bottom))]"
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
			{/* 外沿那条也算弹窗里的：Tab、读屏走得到，点它不算点外面 */}
			<div
				ref={ref}
				role="dialog"
				aria-modal="true"
				aria-label={t("attention.quick.title")}
				tabIndex={-1}
				data-quick-overlay=""
				data-leave-free=""
				onKeyDown={onKeyDown}
				className="pop-in relative w-full outline-none sm:max-w-lg"
			>
				{!inside && bar}
				<div
					ref={panel}
					data-quick-panel=""
					// 手机上四周留 8 的缝，角和屏幕同心（`.dc-*`）
					className="dc-tl dc-tr dc-bl dc-br relative w-full overflow-hidden rounded-xl bg-panel shadow-lg ring-1 ring-[var(--glass-line)] transition-[height] duration-[260ms] ease-[var(--ease)] [--dc-gap:8px] [--dc-r:var(--r-xl)] sm:[--dc-gap:100vmax]"
					style={height === undefined ? undefined : { height }}
				>
					<div
						ref={inner}
						className="flex max-h-[calc(88dvh-var(--kb-inset))] flex-col pb-[max(0px,calc(var(--safe-bottom)-0.5rem))] sm:max-h-[78dvh] sm:pb-0"
					>
						{shown && !one && (
							<div className="flex shrink-0 items-center gap-3 pt-3.5 pr-4 pl-5">
								<span
									data-quick-count=""
									aria-live="polite"
									className="shrink-0 text-muted text-xs tabular-nums"
								>
									{t("attention.quick.count", { i: at, n: total })}
								</span>
								<span
									aria-hidden
									className="h-1 flex-1 overflow-hidden rounded-full bg-fg/8"
								>
									<span
										className="block h-full origin-left rounded-full bg-accent transition-transform duration-[360ms] ease-[var(--ease)]"
										style={{ transform: `scaleX(${at / total})` }}
									/>
								</span>
								{!gone && (
									<button
										type="button"
										data-quick-skip=""
										disabled={settled}
										onClick={skip}
										className="tap shrink-0 rounded-sm font-medium text-muted text-sm transition-colors duration-150 hover:text-fg disabled:opacity-40"
									>
										{t("attention.quick.skip")}
									</button>
								)}
								{shut}
							</div>
						)}
						{inside && bar}
						{shown ? (
							<div
								key={id}
								data-quick-card={gone ? undefined : shown.key}
								data-quick-gone={gone ? "" : undefined}
								className={`flex min-h-0 flex-col ${leaving ? "opacity-0 transition-opacity duration-[130ms]" : "ask-next"}`}
							>
								<AskCard
									entry={shown}
									now={now}
									where="dialog"
									{...(one ? { corner: shut } : {})}
									settled={settled ? held.text : undefined}
									{...(gone
										? {
												footer: (
													<Gone
														entry={shown}
														next={following !== undefined}
														onNext={dropGone}
													/>
												),
											}
										: {})}
									onOpen={leave}
									onSwap={() => {
										// 焦点在换掉的那个按钮上时会落空，按键就没人接了
										if (document.activeElement === document.body)
											ref.current?.focus({ preventScroll: true });
									}}
									onHeld={() => {
										setHeld({ card: shown, text: "", stored: true });
										// 选项不能点了，焦点留在弹窗上，按键才接得住
										ref.current?.focus({ preventScroll: true });
									}}
									onSettled={(text, elsewhere) => {
										// 得到 409 是别处先答了：不换卡，原处说明
										if (!elsewhere) setHeld({ card: shown, text });
									}}
								/>
							</div>
						) : (
							<End
								mine={answered}
								left={queue}
								lost={lost}
								now={now}
								onAgain={(e) => {
									setSkipped(new Set());
									setSlot({ card: e, advance: false });
								}}
								onClose={onClose}
								go={leave}
							/>
						)}
					</div>
				</div>
			</div>
		</div>,
		root,
	);
}

/** 弹窗上面放不放得下那一条：键盘弹起、横屏、字很大、内容很高时放不下，就收进弹窗里。 */
function useNoRoomAbove(
	/** 弹窗贴哪边由它定：手机贴底，电脑贴顶 */
	host: RefObject<HTMLElement | null>,
	panel: RefObject<HTMLElement | null>,
	/** 弹窗里的内容：弹窗的高度是慢慢变过去的，按它算才是最后的高度 */
	inner: RefObject<HTMLElement | null>,
	strip: RefObject<HTMLElement | null>,
	id: string | undefined,
): boolean {
	const [inside, setInside] = useState(false);
	useLayoutEffect(() => {
		const box = panel.current;
		const body = inner.current;
		const overlay = host.current;
		if (!id || !box || !body || !overlay) return;
		if (typeof ResizeObserver === "undefined") return;
		const check = () => {
			const el = strip.current;
			if (!el) return;
			const at = box.getBoundingClientRect();
			// 手机上贴着底边往上长，电脑上顶边不动。已经收进去的连它一起算，不会来回换
			const top = getComputedStyle(overlay).alignItems.includes("end")
				? at.bottom - body.offsetHeight
				: at.top;
			// `scroll-margin-top` 只用来读出刘海那一截有多高
			const notch =
				Number.parseFloat(getComputedStyle(el).scrollMarginTop) || 0;
			setInside(top < el.offsetHeight + STRIP_GAP * 2 + notch);
		};
		check();
		const ro = new ResizeObserver(check);
		ro.observe(box);
		ro.observe(body);
		window.addEventListener("resize", check);
		window.visualViewport?.addEventListener("resize", check);
		return () => {
			ro.disconnect();
			window.removeEventListener("resize", check);
			window.visualViewport?.removeEventListener("resize", check);
		};
	}, [host, panel, inner, strip, id]);
	return inside;
}

/** 上一件答了什么，和撤回。 */
function PreviousAnswer({
	held,
	inside,
	onDone,
	ref,
}: {
	held: Held;
	/** 上面放不下，收在弹窗里 */
	inside: boolean;
	onDone: (r: UndoResult) => void;
	ref: Ref<HTMLDivElement>;
}): ReactNode {
	const { t } = useTranslation();
	const { mine } = held;
	if (!mine) return null;
	const pill = (
		<section
			ref={ref}
			aria-label={t("attention.held.prev")}
			data-quick-prev={inside ? "inside" : "outside"}
			className={`pointer-events-auto flex min-w-0 max-w-full scroll-mt-[var(--safe-top)] items-center gap-2.5 py-1.5 pr-1.5 pl-3.5 font-medium text-fg text-sm ${inside ? "rounded-[26px] bg-inset" : "rounded-full bg-panel shadow-lg ring-1 ring-[var(--glass-line)]"}`}
		>
			<AskFace entry={mine.entry} size={20} />
			<span
				className={`min-w-0 flex-1 ${inside ? "line-clamp-3 leading-snug" : "truncate"}`}
			>
				{mine.said}
			</span>
			<Undo held={held} onDone={onDone} covers={false} />
		</section>
	);
	return (
		<div
			className={`ask-swap flex ${inside ? "mx-4 mt-2.5 shrink-0 [&>*]:flex-1" : "pointer-events-none absolute inset-x-0 bottom-full mb-2 justify-center"}`}
		>
			{pill}
		</div>
	);
}

function Gone({
	entry,
	next,
	onNext,
}: {
	entry: WaitingEntry;
	next: boolean;
	onNext: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { text, expired } = useGone(entry);
	return (
		<footer
			role="status"
			className="ask-swap flex shrink-0 items-center gap-2 border-border/70 border-t px-5 py-4 text-muted text-sm"
		>
			<Icon
				name={expired ? "clock" : "checkCircle"}
				size={15}
				aria-hidden
				className="shrink-0"
			/>
			<span className="min-w-0 flex-1">{text}</span>
			{/* 不接回车：正要按给那张卡的回车不能算成「下一件」 */}
			<Button data-quick-next="" className={ASK_BUTTON} onClick={onNext}>
				{t(next ? "attention.quick.next" : "common.close")}
			</Button>
		</footer>
	);
}

/** 走到头了：都答完，或者还有几件留着。 */
function End({
	mine,
	left,
	lost,
	now,
	onAgain,
	onClose,
	go,
}: {
	mine: readonly WaitingEntry[];
	left: readonly WaitingEntry[];
	lost: number;
	now: number;
	onAgain: (e: WaitingEntry) => void;
	onClose: () => void;
	go: (path: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const count = (state: "ready" | "stopped") =>
		Object.values(threads).filter((x) => inboxStateOf(x, now) === state).length;
	const ready = count("ready");
	const stopped = count("stopped");
	const keys = useWhoKeys(mine);
	const faces = mine.filter((_, i) => keys.indexOf(keys[i] ?? "") === i);
	const n = mine.length;
	const k = left.length;
	const [first] = left;
	return (
		<div data-quick-end="" className="ask-next flex min-h-0 flex-col">
			<div className="flex min-h-0 flex-col items-center overflow-y-auto px-5 pt-8 pb-5 text-center">
				{faces.length > 0 && (
					<div className="flex gap-1.5">
						{faces.slice(0, 5).map((e, i) => (
							<span
								key={cardId(e)}
								className="ask-pop grid place-items-center"
								style={{ animationDelay: `${80 + i * 45}ms` }}
							>
								<AskFace entry={e} size={36} />
							</span>
						))}
					</div>
				)}
				<h2
					role="status"
					className="m-0 mt-4 font-semibold text-fg text-lg tabular-nums"
				>
					{k === 0
						? n > 0 && lost === 0
							? t("attention.quick.allDone", { count: n })
							: t("attention.quick.cleared")
						: n === 0
							? t("attention.quick.allLeft", { count: k })
							: t("attention.quick.someLeft", { n, k })}
				</h2>
				{k > 0 && (
					<ul className="m-0 mt-4 flex w-full list-none flex-col gap-0.5 p-0 text-left">
						{left.slice(0, 3).map((e) => (
							<li key={cardId(e)}>
								<button
									type="button"
									onClick={() => onAgain(e)}
									className="focus-inset-ring flex min-h-11 w-full min-w-0 items-center gap-3 rounded-md px-2 text-left transition-colors duration-150 hover:bg-hover active:bg-active"
								>
									<AskFace entry={e} size={24} />
									<span className="min-w-0 flex-1 truncate text-fg text-sm">
										{plainSnippet(askLine(askViewOf(e, t, now)).text).text}
									</span>
									<Icon
										name="chevronRight"
										size={11}
										aria-hidden
										className="shrink-0 text-faint"
									/>
								</button>
							</li>
						))}
					</ul>
				)}
				{k > 3 && (
					<p className="m-0 mt-1 self-start pl-11 text-faint text-xs">
						{t("attention.quick.moreLeft", { count: k - 3 })}
					</p>
				)}
			</div>
			<footer className="ask-acts flex shrink-0 flex-wrap items-center justify-end gap-2 border-border/70 border-t px-5 py-4">
				{stopped > 0 && (
					<button
						type="button"
						onClick={() => go("/inbox?show=stopped")}
						className="ask-more tap mr-auto inline-flex h-8 items-center gap-1.5 rounded-sm text-muted text-sm transition-colors duration-150 hover:text-fg"
					>
						<span aria-hidden className="h-1.5 w-1.5 rounded-full bg-err" />
						{t("attention.quick.stopped", { count: stopped })}
						<Icon name="chevronRight" size={11} aria-hidden />
					</button>
				)}
				<Button className={ASK_BUTTON} onClick={onClose}>
					{t(k > 0 ? "attention.quick.enough" : "common.close")}
				</Button>
				{first ? (
					<Button
						variant="accent"
						data-ask-main=""
						className={ASK_BUTTON}
						onClick={() => onAgain(first)}
					>
						{t("attention.quick.again", { count: k })}
						<AskKey on>↵</AskKey>
					</Button>
				) : (
					ready > 0 && (
						<Button
							variant="accent"
							data-ask-main=""
							className={ASK_BUTTON}
							onClick={() => go("/inbox?show=ready")}
						>
							{t("attention.quick.ready", { count: ready })}
							<AskKey on>↵</AskKey>
						</Button>
					)
				)}
			</footer>
		</div>
	);
}
