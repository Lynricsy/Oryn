/**
 * 答完以后的样子（判断见 `lib/held.ts`）：3 秒内能撤回，盖在卡片最底下，卡片不长高；到点还没送到、没送出去的缩成一行。
 */
import {
	type ReactNode,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { threadPath } from "../../lib/bots";
import {
	type Held,
	type HeldPhase,
	nextPhaseIn,
	phaseOf,
	UNDO_MS,
} from "../../lib/held";
import type { WaitingEntry } from "../../lib/inbox";
import { useReducedMotion } from "../../lib/motion";
import { parseTitleCard } from "../../lib/title";
import { isOwnerQuestion } from "../../state/ask-drafts";
import {
	dismissHeld,
	type UndoResult,
	undoHeldAnswer,
} from "../../state/held-answers";
import { useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { Badge } from "../ui/data";
import { Button, buttonClass, IconButton, Spinner } from "../ui/primitives";
import { SETTLE_MS } from "../ui/twice";
import { AskFace, useAskWho } from "./ask-who";

/** 现在到哪一步了；到点自己重画。 */
export function useHeldPhase(held: Held | undefined): HeldPhase | undefined {
	const [, redraw] = useState(0);
	const now = Date.now();
	const wait = held && nextPhaseIn(held, now);
	useEffect(() => {
		if (wait === undefined) return;
		const timer = setTimeout(() => redraw((n) => n + 1), Math.max(0, wait) + 4);
		return () => clearTimeout(timer);
	});
	return held && phaseOf(held, now);
}

/** 剩多少：一圈慢慢退完；减少动效时换成 3、2、1。 */
function Countdown({ until }: { until: number }): ReactNode {
	const still = useReducedMotion();
	const ring = useRef<SVGCircleElement>(null);
	const [, redraw] = useState(0);
	const left = Math.max(0, until - Date.now());
	useLayoutEffect(() => {
		if (still) return;
		const ms = Math.max(0, until - Date.now());
		const run = ring.current?.animate?.(
			[
				{ strokeDashoffset: 1 - Math.min(1, ms / UNDO_MS) },
				{ strokeDashoffset: 1 },
			],
			{ duration: ms, fill: "forwards" },
		);
		return () => run?.cancel();
	}, [until, still]);
	useEffect(() => {
		if (!still || left === 0) return;
		const timer = setTimeout(() => redraw((n) => n + 1), left % 1000 || 1000);
		return () => clearTimeout(timer);
	});
	if (still)
		return (
			<span
				aria-hidden
				data-undo-left=""
				className="w-[18px] text-center text-muted text-sm tabular-nums"
			>
				{Math.ceil(left / 1000)}
			</span>
		);
	return (
		<svg
			viewBox="0 0 18 18"
			width="18"
			height="18"
			aria-hidden="true"
			className="-rotate-90"
			fill="none"
			strokeWidth="2"
		>
			<circle cx="9" cy="9" r="7" stroke="var(--border)" />
			<circle
				ref={ring}
				cx="9"
				cy="9"
				r="7"
				stroke="var(--accent)"
				strokeLinecap="round"
				pathLength="1"
				strokeDasharray="1 1"
			/>
		</svg>
	);
}

/** 盖在刚点过的按钮上的，刚出现的 {@link SETTLE_MS} 内不接点击：连点的第二下不能当成撤回。 */
export function Undo({
	held,
	onDone,
	covers = true,
}: {
	held: Held;
	onDone?: (r: UndoResult) => void;
	/** 盖在卡片的按钮上 */
	covers?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	const born = useRef(performance.now());
	const undo = async () => {
		if (busy) return;
		if (covers && performance.now() - born.current < SETTLE_MS) return;
		setBusy(true);
		const r = await undoHeldAnswer(held.answer.id);
		setBusy(false);
		if (r !== "undone")
			showToast({ text: t(`attention.held.${r}`), tone: "err" });
		onDone?.(r);
	};
	return (
		<button
			type="button"
			data-ask-undo=""
			aria-busy={busy}
			onClick={() => void undo()}
			className="tap inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-border-strong bg-panel pr-3 pl-2 font-medium text-fg text-sm shadow-xs transition-[background-color,scale] duration-150 hover:bg-hover active:scale-[0.97] pointer-coarse:h-10 pointer-coarse:pr-4 pointer-coarse:pl-2.5"
		>
			{busy ? <Spinner size={18} /> : <Countdown until={held.until} />}
			{t("attention.held.undo")}
		</button>
	);
}

export function Tick(): ReactNode {
	return (
		<svg
			viewBox="0 0 16 16"
			width="18"
			height="18"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.8"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
			className="shrink-0 text-ok"
		>
			<path className="ask-check" d="M3 8.5 6.5 12 13 4.5" />
		</svg>
	);
}

/** 它在哪个滚动区里。 */
export function scrollerOf(el: Element): Element | null {
	let at = el.parentElement;
	while (at && !/auto|scroll/.test(getComputedStyle(at).overflowY))
		at = at.parentElement;
	return at;
}

const WHOLE =
	"[data-ask-block], [data-ask-option], [data-ask-option-media], .ask-pic, button, label";

/**
 * 被盖住一截的整个不见，不留半行字、半个框、半张图。能滚上来看的不藏，在那条上面淡出：里面能滚的，
 * 和卡片比屏幕高、那条停在半截的（滚到卡片底再照前面的来）。
 */
function useHideUnder(bar: RefObject<HTMLElement | null>): void {
	useLayoutEffect(() => {
		const el = bar.current;
		const card = el?.closest("[data-ask-card]");
		const body = card?.querySelector("[data-ask-body]");
		if (!el || !card || !body) return;
		const midway = () =>
			card.getBoundingClientRect().bottom - el.getBoundingClientRect().bottom >
			2;
		let stopped = false;
		let hidden: HTMLElement[] = [];
		const show = () => {
			for (const x of hidden) x.style.visibility = "";
			hidden = [];
		};
		const hide = () => {
			show();
			stopped = midway();
			el.toggleAttribute("data-fade", stopped);
			if (stopped) return;
			const top = el.getBoundingClientRect().top;
			const under = (x: Element) => x.getBoundingClientRect().bottom > top + 1;
			// 里面能滚的本来就露半截，还能滚上来看：不藏，在那条上面淡出
			const panes = [body, ...body.querySelectorAll("*")].filter(
				(x) =>
					x.scrollHeight > x.clientHeight + 2 &&
					/auto|scroll/.test(getComputedStyle(x).overflowY),
			);
			el.toggleAttribute("data-fade", panes.some(under));
			for (const x of body.querySelectorAll<HTMLElement>("*")) {
				const whole = x.matches(WHOLE) || x.childElementCount === 0;
				if (!whole || !under(x) || panes.some((p) => p.contains(x))) continue;
				x.style.visibility = "hidden";
				hidden.push(x);
			}
		};
		hide();
		// 图晚到把卡撑高、长内容滚动以后，盖住的就不是原来那些了
		body.addEventListener("scroll", hide, { passive: true });
		const pane = scrollerOf(card);
		const land = () => {
			if (midway() !== stopped) hide();
		};
		pane?.addEventListener("scroll", land, { passive: true });
		// 出场时是从下面移上来的，到位了再算一次
		el.addEventListener("animationend", hide);
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(hide);
		ro?.observe(body);
		if (pane) ro?.observe(pane);
		return () => {
			ro?.disconnect();
			body.removeEventListener("scroll", hide);
			pane?.removeEventListener("scroll", land);
			el.removeEventListener("animationend", hide);
			show();
		};
	}, [bar]);
}

/**
 * 盖在卡片最底下的一条：答了什么，和撤回。卡片的高度不变，下面的卡不动。
 * 卡片底边在屏幕外时停在看得见的这一段的最底下，滚到卡片底落回原位；卡片只露出头一点时不硬留。
 */
export function AnsweredBar({
	text,
	held,
	className = "",
}: {
	text: string;
	/** 还能撤回的 */
	held?: Held | undefined;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	const undoable = useHeldPhase(held) === "undoable";
	useHideUnder(ref);
	// 读屏只在答完时念一次，倒数不念
	const [first] = useState(undoable);
	return (
		<div className="ask-answered-track">
			<div
				ref={ref}
				data-ask-settled=""
				className={`ask-swap ask-answered flex items-center gap-2.5 bg-panel font-medium text-fg text-sm ${className}`}
			>
				<Tick />
				<p role="status" className="m-0 min-w-0 flex-1 truncate">
					{text}
					{first && <span className="sr-only">{t("attention.held.can")}</span>}
				</p>
				{held && undoable && <Undo held={held} />}
			</div>
		</div>
	);
}

/** 没送出去、提问也不在了的，说明是怎么回事。 */
const WHY = {
	stopped: "attention.held.stopped",
	expired: "attention.held.expired",
	withdrawn: "attention.held.withdrawn",
	undelivered: "attention.held.failed",
	answered: "attention.held.failed",
} as const;

/** 缩成一行的：还在送，没送出去，不确定。 */
export function HeldRow({
	held,
	face,
	title,
	href,
	onAgain,
}: {
	held: Held;
	face: ReactNode;
	title: string;
	href: string;
	/** 把原来的回答拿回来再答 */
	onAgain?: (() => void) | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const { state, reason, id } = held.answer;
	const sending = state !== "failed";
	const unsure = reason === "unconfirmed";
	return (
		<article
			data-held-row={sending ? "sending" : reason}
			aria-label={title}
			className="ask-card flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2.5 rounded-lg border border-border bg-panel px-4 py-3 shadow-xs"
		>
			<span className="shrink-0">{face}</span>
			<div role="status" className="min-w-0 flex-1 basis-40">
				<p className="m-0 truncate font-semibold text-fg text-sm leading-tight">
					{title}
				</p>
				<p className="m-0 mt-1 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-muted text-xs">
					{unsure ? (
						<Badge tone="warn">{t("attention.held.unsure")}</Badge>
					) : (
						!sending && <Badge>{t(WHY[reason ?? "undelivered"])}</Badge>
					)}
					{held.mine && (
						<span className="min-w-0 max-w-full truncate">
							{held.mine.said}
						</span>
					)}
				</p>
			</div>
			{sending && (
				<span className="inline-flex shrink-0 items-center gap-1.5 text-muted text-sm">
					<Spinner size={14} />
					{t("attention.held.sending")}
				</span>
			)}
			{!sending && !unsure && (
				<IconButton
					icon="close"
					box="sm"
					label={t("attention.held.dismiss")}
					className="-mr-1.5"
					onClick={() => dismissHeld(id)}
				/>
			)}
			{unsure && (
				<span className="flex shrink-0 items-center gap-1 max-sm:w-full max-sm:pl-11">
					{onAgain && (
						<Button
							variant="ghost"
							className="text-muted max-sm:order-2 pointer-coarse:h-11"
							onClick={onAgain}
						>
							{t("attention.held.again")}
						</Button>
					)}
					<Link
						to={href}
						onClick={() => dismissHeld(id)}
						className={`${buttonClass("secondary")} max-sm:flex-1 max-sm:rounded-full pointer-coarse:h-11`}
					>
						{t("inbox.done.openThread")}
					</Link>
				</span>
			)}
		</article>
	);
}

/** 在别的设备上答的、刷新前答的：不知道问的什么、答的什么，只写是哪段对话。 */
export function HeldElsewhere({ held }: { held: Held }): ReactNode {
	const { threadId, requestId, id } = held.answer;
	const thread = useIndex((s) => s.threads[threadId]);
	const entry: WaitingEntry = {
		key: id,
		threadId,
		since: held.answer.heldAt,
		...(isOwnerQuestion(requestId)
			? { question: { spaceId: thread?.spaceId } as WaitingEntry["question"] }
			: {}),
	};
	const { name } = useAskWho(entry);
	return (
		<HeldRow
			held={held}
			face={<AskFace entry={entry} size={32} />}
			title={(thread && parseTitleCard(thread.title).text) || name}
			href={thread ? threadPath(thread, "") : `/t/${threadId}`}
		/>
	);
}
