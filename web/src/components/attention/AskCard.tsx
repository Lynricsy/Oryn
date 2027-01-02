/**
 * 等主人的一件事：谁、从哪段对话来的、要做什么、点了会怎样、按钮。收件箱、手机首页、快速作答用的是同一张。
 * 头像那行、后果那句和按钮一直露着，只滚中间。内容见 `lib/ask-view.ts`。
 */
import type { TFunction } from "i18next";
import {
	type FocusEvent,
	type MouseEvent,
	type ReactNode,
	type RefObject,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { optionName } from "../../lib/ask-refs";
import {
	type AskMark,
	type AskView,
	askLine,
	askViewOf,
	fitsHome,
} from "../../lib/ask-view";
import { type HeldMine, heldOf, isActive } from "../../lib/held";
import {
	type WaitingEntry,
	waitingActHref,
	waitingEntryHref,
} from "../../lib/inbox";
import { plainSnippet } from "../../lib/plain-snippet";
import { dropAskDraft } from "../../state/ask-drafts";
import { useHeldAnswers } from "../../state/held-answers";
import { useIndex } from "../../state/stores";
import { picturesStore } from "../../state/viewing-pictures";
import { AskFormBody, type AskPicked } from "../thread/AskFormView";
import { AskProse, AskScope } from "../thread/AskRich";
import { WorkspaceDeletionNote } from "../thread/WorkspaceDeletionNote";
import { Icon, type IconName } from "../ui/icons";
import { Button, ErrorText } from "../ui/primitives";
import { SETTLE_MS } from "../ui/twice";
import { type AskAnswerSend, AskQuestions, AskText } from "./AskAnswer";
import { AskExhibit } from "./AskExhibit";
import { ASK_BUTTON, AskKey, AskVerdict } from "./AskVerdict";
import { useAskSend } from "./ask-reply";
import { AskFace, useAskWho } from "./ask-who";
import "./ask-card.css";
import { AnsweredBar, Tick } from "./Held";
import { Waited } from "./Waited";

/** 长内容下面还有几行没露出来，按折行以后的算；框里滚、外面滚都算。 */
function useLinesLeft(
	body: RefObject<HTMLDivElement | null>,
	full: boolean,
): number {
	const [left, setLeft] = useState(0);
	useLayoutEffect(() => {
		const box = body.current;
		if (!box || full) return setLeft(0);
		const blocks = [...box.querySelectorAll<HTMLElement>("[data-ask-long]")];
		if (blocks.length === 0) return;
		const count = () =>
			setLeft(
				blocks.reduce((sum, el) => {
					const css = getComputedStyle(el);
					const line = Number.parseFloat(css.lineHeight) || 20;
					const hidden =
						el.scrollHeight -
						el.scrollTop -
						el.clientHeight -
						Number.parseFloat(css.paddingBottom || "0");
					return sum + Math.max(0, Math.round(hidden / line));
				}, 0),
			);
		count();
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(count);
		for (const el of blocks) {
			ro?.observe(el);
			el.addEventListener("scroll", count, { passive: true });
		}
		// 等宽字体后到，折行会变，框的大小却不变
		document.fonts?.addEventListener("loadingdone", count);
		void document.fonts?.ready.then(count);
		return () => {
			ro?.disconnect();
			for (const el of blocks) el.removeEventListener("scroll", count);
			document.fonts?.removeEventListener("loadingdone", count);
		};
	}, [body, full]);
	return left;
}

/** 办完的那一行。 */
export function AskSettled({
	text,
	className = "",
}: {
	text: string;
	className?: string;
}): ReactNode {
	return (
		<div
			role="status"
			data-ask-settled=""
			className={`ask-swap flex min-h-[60px] shrink-0 items-center gap-2.5 font-medium text-fg text-sm ${className}`}
		>
			<Tick />
			<span className="min-w-0 truncate">{text}</span>
		</div>
	);
}

/** 表单答完写的两句：送出去以后的，和还能撤回时的（写出选了、写了什么）。 */
function formSaid(
	picked: AskPicked | undefined,
	t: TFunction,
): [done: string, said: string] {
	const sent = t("attention.ask.sent");
	if (!picked) return [sent, sent];
	const { count, labels, text } = picked;
	if (count > 1) {
		const all = t("attention.ask.answeredAll", { count });
		return [all, all];
	}
	const chose = t("attention.ask.chose", {
		label: labels.map(optionName).join(t("attention.held.sep")),
	});
	if (text) return [sent, t("attention.held.wrote", { text })];
	if (labels.length === 0) return [sent, sent];
	return [labels.length === 1 ? chose : sent, chose];
}

/**
 * 卡还是这张，答法变了（服务端晚一步才认出这是提问，「打开对话」换成选项）：刚换上的 {@link SETTLE_MS} 内不接点击，
 * 本来要点「打开对话」的那一下不能算成作答。撤回、没送成时按钮从「撤回」底下换回来，也一样：连点的第二下不能落在
 * 「不用答了」上。
 */
function useSwap(
	card: RefObject<HTMLElement | null>,
	kind: string,
	/** 底栏正被答了什么的那一条盖着 */
	covered: boolean,
	onSwap: ((card: HTMLElement, by: number) => void) | undefined,
): (e: MouseEvent) => void {
	const at = useRef(Number.NEGATIVE_INFINITY);
	const last = useRef({ kind, covered, height: 0 });
	// 每次提交都记下高度，换的那一次才知道高了多少
	useLayoutEffect(() => {
		const el = card.current;
		if (!el) return;
		const before = last.current;
		last.current = { kind, covered, height: el.offsetHeight };
		if (before.covered && !covered) at.current = performance.now();
		if (before.kind === kind) return;
		at.current = performance.now();
		onSwap?.(el, last.current.height - before.height);
	});
	return (e) => {
		if (performance.now() - at.current >= SETTLE_MS) return;
		e.preventDefault();
		e.stopPropagation();
	};
}

const CONTROLS =
	"a, button, input, textarea, select, label, iframe, summary, [tabindex], [contenteditable]";

/** 答完了（还能撤回也算）：卡里的都不能再点、不能再写，只有图还能点开看。 */
function useAtRest(body: RefObject<HTMLElement | null>, over: boolean): void {
	useLayoutEffect(() => {
		const el = body.current;
		if (!over || !el) return;
		const still = new Set<Element>();
		const rest = () => {
			for (const x of el.querySelectorAll(CONTROLS)) {
				// 带图的选项整块留着，点它由 `onClickCapture` 拦
				if (x.closest(".ask-pic") || x.querySelector(".ask-pic")) continue;
				if (x.hasAttribute("inert")) continue;
				x.setAttribute("inert", "");
				still.add(x);
			}
		};
		rest();
		const watch = new MutationObserver(rest);
		watch.observe(el, { childList: true, subtree: true });
		return () => {
			watch.disconnect();
			for (const x of still) x.removeAttribute("inert");
		};
	}, [body, over]);
}

/**
 * 用键盘答的：刚按的那个不能用了，焦点交给「撤回」；撤回以后交还给选过的那个。
 * 焦点已经去了别处、或正开着灯箱的，不动它。
 */
function useFocusUndo(
	card: RefObject<HTMLElement | null>,
	covered: boolean,
): { onFocus: () => void; onBlur: (e: FocusEvent) => void } {
	const own = useRef(false);
	const was = useRef(covered);
	useLayoutEffect(() => {
		const el = card.current;
		if (!el || was.current === covered) return;
		was.current = covered;
		const at = document.activeElement;
		const lost = at === document.body || (covered && el.contains(at));
		if (!own.current || !lost || picturesStore.getState().session) return;
		const to = covered
			? ["[data-ask-undo]"]
			: ["[data-ask-picked], input:checked", "[data-ask-option], textarea"];
		to.map((x) => el.querySelector<HTMLElement>(x))
			.find(Boolean)
			?.focus({ preventScroll: true });
	}, [card, covered]);
	return {
		onFocus: () => {
			own.current = true;
		},
		// 按钮停用、拿掉时也会失焦，那时没有去处
		onBlur: (e) => {
			if (e.relatedTarget) own.current = false;
		},
	};
}

export function AskCard({
	entry,
	now,
	where,
	corner,
	settled,
	footer,
	lost,
	onSending,
	onSettled,
	onHeld,
	onOpen,
	onLater,
	onSwap,
}: {
	entry: WaitingEntry;
	/** 等待时长的基准（分钟钟） */
	now: number;
	where: "page" | "home" | "dialog";
	/** 抬头右边（弹窗只有一件时的关闭） */
	corner?: ReactNode;
	/** 已经办完的那句；有了就不能再点 */
	settled?: string | undefined;
	/** 代替按钮（别处答掉了） */
	footer?: ReactNode;
	/** 提问已经不在了，答了作为消息发给它 */
	lost?: boolean;
	/** 开始交、没交上去 */
	onSending?: (on: boolean) => void;
	/** `text` 是办完写的那句；`elsewhere` 别处先答了 */
	onSettled: (text: string, elsewhere: boolean) => void;
	/** 服务端存下了，还能撤回 */
	onHeld?: () => void;
	/** 弹窗里点去对话：要先收起弹窗 */
	onOpen?: (href: string) => void;
	/** 首页放不下的：点开弹窗再答 */
	onLater?: () => void;
	/** 在原处换了答法，高了多少（见 {@link useSwap}） */
	onSwap?: (card: HTMLElement, by: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const view = useMemo(() => askViewOf(entry, t, now), [entry, t, now]);
	const { name, from } = useAskWho(entry);
	const threads = useIndex((s) => s.threads);
	const href = waitingEntryHref(entry, threads);
	const { body: ask, note, detail } = view;
	const { busy, failed, send: deliver } = useAskSend(entry, ask, lost);
	const records = useHeldAnswers();
	const held = useMemo(() => heldOf(records.values(), entry), [records, entry]);
	// 送到了也留着答的那一行，和卡片一起收走，不先换回按钮
	const waiting =
		held && (isActive(held.answer) || held.answer.state === "sent")
			? held
			: undefined;
	const reason = held?.answer.state === "failed" ? held.answer.reason : null;
	const body = useRef<HTMLDivElement>(null);
	const [full, setFull] = useState(false);
	const [more, setMore] = useState(false);
	const lines = useLinesLeft(body, full);
	const dialog = where === "dialog";
	const pad = dialog ? "px-5" : "px-4";
	const over =
		settled !== undefined || footer !== undefined || waiting !== undefined;
	const dim = `transition-opacity duration-200 ${over ? "opacity-45" : ""}`;
	const send: AskAnswerSend = (reply, done, said = done) => {
		// 办完了、别处答掉了的卡还留在眼前，怎么点都不再交
		if (over) return;
		onSending?.(true);
		void deliver(reply, said).then((result) => {
			if (result === "failed") return onSending?.(false);
			if (result === "held") return onHeld?.();
			// 交上去了，写过的不再留着（不然刷新时还问要不要保存）
			if (result === "done" && ask.is !== "act" && ask.is !== "go")
				dropAskDraft(
					entry.threadId,
					ask.is === "questions" ? ask.reqId : ask.req.id,
				);
			onSettled(done, result === "elsewhere");
		});
	};
	const later = onLater && !fitsHome(view) ? onLater : undefined;
	// 表单自己滚中间、自己带底栏：外面不再滚一层（矮屏上「提交」会看不见），下面也不再空一截
	const form = ask.is === "form";
	const end =
		form && !reason && !view.footnotes
			? "pb-0"
			: note && !later
				? "pb-1"
				: dialog
					? "pb-4"
					: "pb-3.5";
	// 盖上去的那条和原来的按钮一样高、在同一行，不压到上面的选项
	const row = form ? "py-2.5" : dialog ? "pt-1 pb-4" : "pt-1 pb-3.5";
	const line = askLine(view);
	const wipe = view.exhibits.find((e) => e.is === "wipe")?.wipe;
	const card = useRef<HTMLElement>(null);
	const swap = useSwap(card, ask.is, waiting !== undefined, onSwap);
	useAtRest(body, over);
	const focus = useFocusUndo(card, waiting !== undefined);
	return (
		<article
			ref={card}
			{...focus}
			onClickCapture={swap}
			// 按住回车不放：答了又撤、撤了又答
			onKeyDownCapture={(e) => {
				if (
					e.repeat &&
					e.key === "Enter" &&
					(e.target as Element).closest("button, a")
				)
					e.preventDefault();
			}}
			data-ask-card={entry.key}
			data-where={where}
			data-full={full ? "" : undefined}
			aria-label={`${name}：${plainSnippet(line.text).text}`}
			className={`ask-card relative flex min-h-0 min-w-0 flex-col ${dialog ? "[--ask-title:1.125rem]" : "rounded-lg border border-border bg-panel shadow-xs [--ask-title:1rem]"}`}
		>
			<header
				className={`flex min-w-0 shrink-0 items-center gap-3 pb-2.5 ${pad} ${dialog ? "pt-4" : "pt-3.5"} ${dim}`}
			>
				<span className="relative shrink-0">
					<AskFace entry={entry} size={dialog ? 40 : 32} />
					{view.mark && <Mark view={view} big={dialog} />}
				</span>
				<div className="min-w-0 flex-1 leading-tight">
					<p className="m-0 flex min-w-0 items-baseline gap-3">
						<span className="min-w-0 flex-1 truncate font-semibold text-fg text-sm">
							{name}
						</span>
						<Waited
							since={entry.since}
							now={now}
							className="shrink-0 text-xs"
						/>
					</p>
					<From href={href} text={from} {...(onOpen ? { onOpen } : {})} />
				</div>
				{corner}
			</header>
			<div
				ref={body}
				data-ask-body=""
				data-ask-rest={over ? "" : undefined}
				onClickCapture={(e) => {
					if (!over || (e.target as Element).closest(".ask-pic")) return;
					e.preventDefault();
					e.stopPropagation();
				}}
				className={`flex min-h-0 min-w-0 flex-col gap-3.5 ${dialog ? (form ? "pt-1.5" : "overflow-y-auto overscroll-contain pt-1.5") : "pt-0.5"} ${pad} ${end} ${dim}`}
			>
				<Scoped entry={entry} view={view}>
					{view.title &&
						(view.prose ? (
							<AskProse heading text={view.title} />
						) : (
							<h3 className="m-0 whitespace-pre-wrap text-pretty break-words font-semibold text-[length:var(--ask-title)] text-fg leading-snug">
								{view.title}
							</h3>
						))}
					{later ? (
						<>
							{!view.title && line.text && (
								<p className="m-0 line-clamp-3 break-words font-semibold text-[length:var(--ask-title)] text-fg leading-snug">
									{plainSnippet(line.text).text}
								</p>
							)}
							{line.count > 1 && (
								<p className="-mt-2 m-0 text-muted text-xs tabular-nums">
									{t("attention.ask.count", { count: line.count })}
								</p>
							)}
							{/* 删的是哪个目录、在哪台机器：不点开也看得到 */}
							{wipe && <WorkspaceDeletionNote wipe={wipe} />}
							<Glance view={view} />
							<Button
								className={`self-start ${ASK_BUTTON} max-sm:w-full`}
								onClick={later}
							>
								{t(
									ask.is === "act"
										? "attention.ask.review"
										: "attention.ask.answer",
								)}
							</Button>
						</>
					) : (
						<>
							{view.says && (
								<p className="-mt-2 m-0 whitespace-pre-wrap break-words text-muted text-sm leading-normal">
									{t("attention.ask.says", { text: view.says })}
								</p>
							)}
							{view.exhibits.map((show, i) => (
								<AskExhibit
									// biome-ignore lint/suspicious/noArrayIndexKey: 一张卡里的次序固定
									key={i}
									show={show}
								/>
							))}
							{ask.is === "questions" && (
								<AskQuestions
									threadId={entry.threadId}
									eager={dialog}
									ask={ask}
									busy={busy !== null}
									send={send}
								/>
							)}
							{ask.is === "text" && (
								<AskText
									threadId={entry.threadId}
									eager={dialog}
									body={ask}
									title={view.title}
									busy={busy !== null}
									send={send}
								/>
							)}
							{ask.is === "form" && (
								<div data-ask-form="" className="-mx-4 flex min-h-0 flex-col">
									<AskFormBody
										threadId={entry.threadId}
										req={ask.req}
										answer={(response, _, picked) =>
											send({ via: "ui", response }, ...formSaid(picked, t))
										}
									/>
								</div>
							)}
							{reason === "undelivered" || reason === "unconfirmed" ? (
								<Again
									unsure={reason === "unconfirmed"}
									retry={
										// 点了就答的那种；要先选好再交的，它自己有提交按钮
										held?.mine &&
										ask.is === "questions" &&
										ask.questions.length === 1 &&
										!ask.questions[0]?.multi &&
										reason === "undelivered"
											? held.mine
											: undefined
									}
									busy={busy !== null}
									send={send}
								/>
							) : (
								view.footnotes && (
									<div className="-mt-1 flex flex-col gap-1 text-xs">
										{view.footnotes.map((f) => (
											<p
												key={f.text}
												className={`m-0 ${f.expired ? "text-err" : "text-faint"}`}
											>
												{f.text}
											</p>
										))}
									</div>
								)
							)}
							{detail && more && (
								<div className="ask-swap border-border border-t pt-3.5 text-xs leading-relaxed">
									{detail.facts.length > 0 && (
										<dl className="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
											{detail.facts.map((f) => (
												<div key={f.label} className="contents">
													<dt className="text-faint">{f.label}</dt>
													<dd className="m-0 min-w-0 whitespace-pre-wrap text-muted [overflow-wrap:anywhere]">
														{f.value}
													</dd>
												</div>
											))}
										</dl>
									)}
									{detail.code && (
										<pre className="m-0 mt-2.5 whitespace-pre-wrap rounded-sm bg-[var(--ask-box)] px-3 py-2 font-mono text-muted [overflow-wrap:anywhere]">
											{detail.code}
										</pre>
									)}
								</div>
							)}
						</>
					)}
				</Scoped>
			</div>
			{!later && lines > 0 && !over && (
				<div className="pointer-events-none relative z-10 h-0 shrink-0">
					<button
						type="button"
						data-ask-lines=""
						onClick={(e) => {
							// 这个按钮点了就没了，焦点先交回弹窗，不然后面的按键没人接
							e.currentTarget
								.closest<HTMLElement>("[role=dialog]")
								?.focus({ preventScroll: true });
							setFull(true);
						}}
						className={`ask-swap tap pointer-events-auto absolute left-1/2 inline-flex h-7 -translate-x-1/2 items-center gap-1 whitespace-nowrap rounded-full bg-panel px-3 font-medium text-fg text-xs tabular-nums shadow-sm ring-1 ring-border-strong transition-[background-color,scale] duration-150 hover:bg-raised active:scale-[0.97] ${note ? "bottom-1.5" : "bottom-5"}`}
					>
						{t("attention.ask.lines", { count: lines })}
						<Icon name="chevronDown" size={11} aria-hidden />
					</button>
				</div>
			)}
			{!later && (note || detail || view.incomplete) && (
				<div
					className={`flex shrink-0 items-start gap-3 pt-3 ${pad} ${dialog ? "pb-4" : "pb-3"} ${dim}`}
				>
					<div className="flex min-w-0 flex-1 flex-col gap-1 font-medium text-sm leading-normal">
						{note && (
							<p
								data-ask-note={note.tone}
								className={`m-0 flex items-start gap-2 ${note.tone === "err" ? "text-err" : "text-warn-ink"}`}
							>
								<Icon
									name="alert"
									size={15}
									aria-hidden
									className="mt-[3px] shrink-0"
								/>
								<span className="min-w-0 break-words">{note.text}</span>
							</p>
						)}
						{view.incomplete && (
							<p
								data-ask-incomplete={view.incomplete}
								className="m-0 flex items-start gap-2 text-warn-ink"
							>
								<Icon
									name="alert"
									size={15}
									aria-hidden
									className="mt-[3px] shrink-0"
								/>
								<span className="min-w-0">
									{t(
										view.incomplete === "deny"
											? "ui.gate.argsTruncated"
											: "ui.approval.incomplete",
									)}
									{view.incomplete === "thread" && (
										<Go
											href={href}
											className="ml-1.5 underline underline-offset-2 hover:text-fg"
											{...(onOpen ? { onOpen } : {})}
										>
											{t("ui.approval.openThread")}
										</Go>
									)}
								</span>
							</p>
						)}
					</div>
					{detail && (
						<button
							type="button"
							aria-expanded={more}
							onClick={() => setMore((v) => !v)}
							className="tap inline-flex shrink-0 items-center gap-1 rounded-sm text-muted text-sm leading-normal transition-colors duration-150 hover:text-fg"
						>
							{t("attention.ask.detail")}
							<Icon
								name="chevronDown"
								size={11}
								aria-hidden
								className={`transition-transform duration-200 ${more ? "rotate-180" : ""}`}
							/>
						</button>
					)}
				</div>
			)}
			{waiting ? (
				<AnsweredBar
					key={waiting.answer.id}
					text={waiting.mine?.said ?? settled ?? ""}
					held={waiting}
					className={`${pad} ${row}`}
				/>
			) : settled !== undefined ? (
				ask.is === "act" || ask.is === "go" ? (
					<AskSettled text={settled} className={pad} />
				) : (
					<AnsweredBar text={settled} className={`${pad} ${row}`} />
				)
			) : footer !== undefined ? (
				footer
			) : (
				!later &&
				(ask.is === "act" || ask.is === "go" || failed) && (
					<footer
						className={`flex shrink-0 flex-wrap items-center justify-end gap-2 border-border/70 border-t ${pad} ${dialog ? "py-4" : "py-3"}`}
					>
						{failed && (
							<div className="w-full">
								<ErrorText error={failed.error} />
							</div>
						)}
						{ask.is === "act" && (
							<AskVerdict
								act={ask}
								busy={busy}
								retry={failed?.reply}
								send={send}
							/>
						)}
						{ask.is === "go" && (
							<div className="ask-acts flex w-full justify-end gap-2">
								{ask.no && (
									<Button
										className={ASK_BUTTON}
										busy={busy !== null}
										onClick={() => ask.no && send(ask.no.reply, ask.no.denied)}
									>
										{ask.no.label}
									</Button>
								)}
								<Go
									href={waitingActHref(entry, threads)}
									main
									className="tap inline-flex h-8 items-center justify-center gap-1 rounded-md bg-accent px-3.5 font-medium text-accent-fg text-sm transition-[background-color,scale] duration-150 hover:brightness-105 active:scale-[0.985] max-sm:rounded-full"
									{...(onOpen ? { onOpen } : {})}
								>
									{ask.label}
									<AskKey on>↵</AskKey>
								</Go>
							</div>
						)}
					</footer>
				)
			)}
		</article>
	);
}

/** 上次没送到，或不确定送到没有。写在原来写几时过期的那一行，卡片不长高。 */
function Again({
	unsure,
	retry,
	busy,
	send,
}: {
	unsure: boolean;
	/** 原样再送一次 */
	retry: HeldMine | undefined;
	busy: boolean;
	send: AskAnswerSend;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<p
			data-ask-again={unsure ? "unsure" : "failed"}
			className={`-mt-1 m-0 flex items-center gap-1.5 text-xs ${unsure ? "text-warn-ink" : "text-err"}`}
		>
			<Icon name="alert" size={12} aria-hidden className="shrink-0" />
			<span role="status">
				{t(unsure ? "attention.held.maybe" : "attention.held.failed")}
			</span>
			{retry && (
				<button
					type="button"
					disabled={busy}
					onClick={() => send(retry.reply, retry.said, retry.said)}
					className="tap relative ml-1 rounded-xs font-medium text-accent-ink underline-offset-2 before:absolute before:-inset-x-3 before:-inset-y-3.5 hover:underline disabled:opacity-50"
				>
					{t("attention.held.retry")}
				</button>
			)}
		</p>
	);
}

const MARK_ICON: Record<AskMark, IconName> = {
	delete: "trash",
	pay: "wallet",
	publish: "globe",
	command: "terminal",
	edit: "edit",
	schedule: "calendar",
	settings: "sliders",
	send: "paperPlane",
	connect: "plugs",
	desk: "monitor",
	size: "cpu",
};

/** 头像角上的小标：一眼看出是哪类事；颜色跟着按钮的轻重。 */
function Mark({ view, big }: { view: AskView; big: boolean }): ReactNode {
	const twice = view.body.is === "act" ? view.body.twice : undefined;
	const tone =
		twice === "red"
			? "bg-err text-panel"
			: twice === "amber"
				? "bg-warn text-panel"
				: "bg-ink text-panel";
	return (
		<span
			aria-hidden
			data-ask-mark={view.mark}
			className={`-right-1 -bottom-1 absolute grid place-items-center rounded-full ring-2 ring-[var(--panel)] ${big ? "h-[18px] w-[18px]" : "h-4 w-4"} ${tone}`}
		>
			{view.mark && <Icon name={MARK_ICON[view.mark]} size={big ? 11 : 10} />}
		</span>
	);
}

/** 来自哪段对话：点开就去那里。 */
function From({
	href,
	text,
	onOpen,
}: {
	href: string;
	text: string;
	onOpen?: (href: string) => void;
}): ReactNode {
	return (
		<Go
			href={href}
			className="tap mt-1 block max-w-full truncate rounded-xs text-left text-muted text-xs transition-colors duration-150 hover:text-fg"
			{...(onOpen ? { onOpen } : {})}
		>
			{text}
		</Go>
	);
}

/** 去对话：列表里是链接；弹窗里先收起再走。 */
function Go({
	href,
	className,
	main = false,
	onOpen,
	children,
}: {
	href: string;
	className: string;
	/** 这张卡的主要动作，回车就是它 */
	main?: boolean;
	onOpen?: (href: string) => void;
	children: ReactNode;
}): ReactNode {
	const mark = main ? { "data-ask-main": "" } : {};
	return onOpen ? (
		<button
			type="button"
			{...mark}
			className={className}
			onClick={() => onOpen(href)}
		>
			{children}
		</button>
	) : (
		<Link to={href} {...mark} className={className}>
			{children}
		</Link>
	);
}

/** 题目里的引用（图片、文件）要按那段对话取。 */
function Scoped({
	entry,
	view,
	children,
}: {
	entry: WaitingEntry;
	view: AskView;
	children: ReactNode;
}): ReactNode {
	const { body } = view;
	return body.is === "questions" ? (
		<AskScope
			threadId={entry.threadId}
			text={JSON.stringify(body.questions)}
			libraryOnly={entry.question !== undefined}
		>
			{children}
		</AskScope>
	) : (
		children
	);
}

/** 首页上先看一眼是什么：命令、路径的头两行。 */
function Glance({ view }: { view: AskView }): ReactNode {
	const first = view.exhibits.find((e) => e.is !== "wipe");
	const text =
		first?.is === "command" || first?.is === "code" || first?.is === "text"
			? first.text
			: first?.is === "paths"
				? first.paths.join("\n")
				: "";
	if (!text) return null;
	return (
		<div className="rounded-md bg-[var(--ask-box)] px-3 py-2">
			<p
				className={`m-0 line-clamp-2 whitespace-pre-wrap text-muted text-xs leading-relaxed [overflow-wrap:anywhere] ${first?.is === "text" ? "" : "font-mono"}`}
			>
				{text}
			</p>
		</div>
	);
}
