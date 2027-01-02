/**
 * 要回答的：单选点了就答，多选和写字的再交一次；几题连着问一题一题来。
 * 写到一半的回答和对话里那张卡是同一份草稿（`state/ask-drafts.ts`）：关掉、换到别的件、打开对话都能接着写。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { optionName, optionParts } from "../../lib/ask-refs";
import type { Answered, AskBody, Questions, Reply } from "../../lib/ask-view";
import { useImeComposition } from "../../lib/ime";
import type { AskQuestion } from "../../omp/types";
import { useAskDraft } from "../../state/ask-drafts";
import { fieldOf, toggleOption } from "../thread/AskBody";
import { useOptionTiles } from "../thread/AskPicture";
import {
	AskProse,
	OptionMedia,
	RichContent,
	RichText,
} from "../thread/AskRich";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { ASK_BUTTON, AskKey } from "./AskVerdict";

/** `done` 是办完显示的那句；`said` 是还能撤回时写的，答了什么。 */
export type AskAnswerSend = (reply: Reply, done: string, said?: string) => void;

const PICK =
	"flex min-h-11 min-w-0 flex-1 cursor-pointer items-center gap-3 rounded-md px-3.5 py-2 text-left text-sm pointer-coarse:min-h-12";
const PICK_BOX =
	"rounded-md border transition-[background-color,border-color,scale,opacity] duration-150 live:active:scale-[0.985]";

const FIELD =
	"w-full rounded-md border border-border bg-panel px-3.5 text-fg text-sm outline-none transition-[border-color,box-shadow] duration-150 placeholder:text-faint focus:border-accent focus:shadow-[0_0_0_3px_color-mix(in_oklab,var(--accent)_16%,transparent)] pointer-coarse:text-base";

/** 鼠标键盘的设备上回车直接交，触屏上回车是换行。 */
const sendsOnEnter = (e: KeyboardEvent) =>
	e.key === "Enter" &&
	!e.shiftKey &&
	!e.altKey &&
	!window.matchMedia?.("(pointer: coarse)").matches;

export function AskQuestions({
	threadId,
	ask,
	eager,
	busy,
	send,
}: {
	threadId: string;
	ask: Questions;
	/** 一出来就把光标放进只能写字的题里；清单里不放，新来的一张会抢走正在写的 */
	eager: boolean;
	busy: boolean;
	send: AskAnswerSend;
}): ReactNode {
	const { t } = useTranslation();
	const { questions } = ask;
	const total = questions.length;
	const draft = useAskDraft(threadId, {
		reqId: ask.reqId,
		title:
			total > 1
				? t("ui.askSteps.title", { title: questions[0]?.question, n: total })
				: (questions[0]?.question ?? ""),
	});
	const at = Math.min(draft.step, total - 1);
	const began = useRef(at);
	const q = questions[at];
	const answerOf = (x: AskQuestion, over?: Answered): Answered => {
		const saved = draft.answers.find((a) => a.id === x.id);
		return (
			(x.id === q?.id ? over : undefined) ?? {
				selected: saved?.selected ?? [],
				text: saved?.text ?? "",
			}
		);
	};
	if (!q) return null;
	const value = answerOf(q);
	const write = (v: Answered) =>
		draft.write(fieldOf(q, at, total > 1 ? q.question : ""), v);
	/** 这一题答好了：还有就下一题，都好了就交。 */
	const next = (over: Answered) => {
		const all = questions.map((x) => answerOf(x, over));
		const missing = all.findIndex(
			(a) => a.selected.length === 0 && a.text.trim() === "",
		);
		if (at < total - 1) return draft.goTo(at + 1, false);
		if (missing >= 0) return draft.goTo(missing, false);
		const [first] = over.selected;
		send(
			ask.reply(all.map((a) => ({ ...a, text: a.text.trim() }))),
			total > 1
				? t("attention.ask.answeredAll", { count: total })
				: first && !q.multi
					? t("attention.ask.chose", { label: optionName(first) })
					: t("attention.ask.sent"),
			total > 1
				? t("attention.ask.answeredAll", { count: total })
				: over.text.trim()
					? t("attention.held.wrote", { text: over.text.trim() })
					: t("attention.ask.chose", {
							label: over.selected
								.map(optionName)
								.join(t("attention.held.sep")),
						}),
		);
	};
	return (
		<div className="flex min-w-0 flex-col gap-3">
			{total > 1 && (
				<>
					<p className="-mb-1.5 m-0 flex h-6 items-center gap-1 text-muted text-xs tabular-nums">
						{at > 0 && (
							<IconButton
								icon="chevronLeft"
								box="xs"
								label={t("ui.askSteps.back")}
								className="-ml-1.5"
								onClick={() => draft.goTo(at - 1, false)}
							/>
						)}
						{t("ui.askSteps.position", { i: at + 1, n: total })}
					</p>
					<div key={q.id} className="ask-swap">
						<AskProse heading text={q.question} />
					</div>
				</>
			)}
			<Fields
				key={q.id}
				q={q}
				value={value}
				write={write}
				next={next}
				busy={busy}
				last={at === total - 1}
				eager={eager || at !== began.current}
				closed={ask.closed === true}
				{...(ask.dismiss
					? {
							dismiss: () =>
								ask.dismiss && send(ask.dismiss, t("attention.ask.dismissed")),
						}
					: {})}
			/>
		</div>
	);
}

function Fields({
	q,
	value,
	write,
	next,
	busy,
	last,
	eager,
	closed,
	dismiss,
}: {
	q: AskQuestion;
	value: Answered;
	write: (v: Answered) => void;
	next: (v: Answered) => void;
	busy: boolean;
	last: boolean;
	eager: boolean;
	closed: boolean;
	dismiss?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const ime = useImeComposition();
	const open = q.options.length === 0;
	const [say, setSay] = useState(open || value.text !== "");
	const area = useRef<HTMLTextAreaElement>(null);
	const asked = useRef(false);
	useEffect(() => {
		// 点了「说别的」，或眼前就这一件、只能写字的：光标进去；触屏上不自己弹键盘
		if (
			say &&
			(asked.current || (open && eager)) &&
			window.matchMedia?.("(pointer: fine)").matches
		)
			area.current?.focus({ preventScroll: true });
	}, [say, open, eager]);
	const parts = q.options.map((o) =>
		optionParts([{ kind: "text", text: o.label }], o.description),
	);
	const tiles = useOptionTiles(parts, "flex flex-col gap-2");
	// 单选点了就答；多选、正在写字的先选上，再交
	const collects = q.multi === true || say;
	const ready = value.selected.length > 0 || value.text.trim() !== "";
	return (
		<div className="ask-swap flex min-w-0 flex-col gap-3">
			{q.options.length > 0 && (
				// biome-ignore lint/a11y/useSemanticElements: 一组作答按钮，不是表单字段集
				<div role="group" aria-label={t("inbox.answer")} {...tiles}>
					{q.options.map((o, i) => {
						const on = value.selected.includes(o.label);
						const part = parts[i] as (typeof parts)[number];
						return (
							<div
								key={o.label}
								data-ask-block=""
								className={`${PICK_BOX} flex min-w-0 flex-col ${on ? "border-accent bg-accent-soft" : "border-border bg-panel live:hover:border-border-strong live:hover:bg-hover"} ${busy && !on ? "opacity-50" : ""}`}
							>
								<button
									type="button"
									data-ask-option={i + 1}
									data-ask-picked={on ? "" : undefined}
									disabled={busy}
									aria-pressed={q.multi || collects ? on : undefined}
									onClick={() => {
										if (collects) {
											const v = toggleOption(
												q,
												{ selected: value.selected, custom: value.text },
												o.label,
											);
											return write({ selected: v.selected, text: v.custom });
										}
										// 点了就答：上次没交上去、选中还留着时，再点是再交一次，不是取消
										const picked = { selected: [o.label], text: "" };
										write(picked);
										navigator.vibrate?.(8);
										// 换题前让主人看到选中的是哪个
										if (last) next(picked);
										else setTimeout(() => next(picked), 160);
									}}
									className={PICK}
								>
									{q.multi && (
										<span
											aria-hidden
											className={`grid h-[18px] w-[18px] shrink-0 place-items-center rounded-xs border transition-colors duration-150 ${on ? "border-accent bg-accent text-accent-fg" : "border-border-strong"}`}
										>
											{on && <Icon name="check" size={12} />}
										</span>
									)}
									<span className="flex min-w-0 flex-1 flex-col gap-0.5">
										<span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 font-medium text-fg [overflow-wrap:anywhere]">
											<span className="min-w-0">
												<RichContent nodes={part.text} option />
											</span>
											{q.recommended === i && (
												<Badge tone="accent">{t("ui.recommended")}</Badge>
											)}
										</span>
										{o.description && (
											<span className="text-muted text-xs leading-relaxed [overflow-wrap:anywhere]">
												<RichText text={o.description} option />
											</span>
										)}
										{o.preview && (
											<span className="mt-1 whitespace-pre-wrap rounded-sm bg-inset px-2.5 py-2 font-mono text-2xs text-fg leading-relaxed [overflow-wrap:anywhere]">
												{o.preview}
											</span>
										)}
									</span>
									{i < 9 && <AskKey>{i + 1}</AskKey>}
								</button>
								<OptionMedia media={part.media} className="px-3.5 pb-3" />
							</div>
						);
					})}
				</div>
			)}
			{say && !closed && (
				<textarea
					ref={area}
					rows={open ? 3 : 2}
					value={value.text}
					maxLength={4000}
					data-draft-kept=""
					aria-label={t(open ? "ui.writeAnswer" : "attention.ask.other")}
					placeholder={t(open ? "ui.writeAnswer" : "attention.ask.other")}
					className={`${FIELD} ask-grow resize-none py-3 leading-relaxed`}
					onChange={(e) => write({ ...value, text: e.target.value })}
					onCompositionStart={ime.onCompositionStart}
					onCompositionEnd={ime.onCompositionEnd}
					onBlur={ime.onBlur}
					onKeyDown={(e) => {
						if (ime.shouldIgnoreKeyDown(e) || !sendsOnEnter(e)) return;
						e.preventDefault();
						if (!e.repeat && ready && !busy) next(value);
					}}
				/>
			)}
			{(!closed || collects || dismiss) && (
				<div className="flex min-h-8 items-center gap-2 empty:hidden">
					{!say && !closed && (
						<button
							type="button"
							onClick={() => {
								asked.current = true;
								setSay(true);
							}}
							className="tap -ml-1 inline-flex h-8 items-center rounded-sm px-1 text-muted text-sm transition-colors duration-150 hover:text-fg"
						>
							{t("attention.ask.other")}
						</button>
					)}
					<span className="flex-1" />
					{dismiss && (
						<Button
							variant="ghost"
							className={ASK_BUTTON}
							disabled={busy}
							onClick={dismiss}
						>
							{t("space.questions.dismiss")}
						</Button>
					)}
					{collects && (
						<Button
							variant="accent"
							data-ask-main=""
							className={ASK_BUTTON}
							disabled={!ready || busy}
							busy={busy}
							onClick={() => next(value)}
						>
							{last
								? q.multi && !value.text.trim() && value.selected.length > 0
									? t("attention.ask.pickN", { count: value.selected.length })
									: t("attention.ask.send")
								: t("ui.askSteps.next")}
							<AskKey on>↵</AskKey>
						</Button>
					)}
				</div>
			)}
		</div>
	);
}

/** 填一段文字；`secret` 的遮住，能点开看。 */
export function AskText({
	threadId,
	body,
	title,
	eager,
	busy,
	send,
}: {
	threadId: string;
	body: Extract<AskBody, { is: "text" }>;
	title: string;
	eager: boolean;
	busy: boolean;
	send: AskAnswerSend;
}): ReactNode {
	const { t } = useTranslation();
	const ime = useImeComposition();
	const { req } = body;
	const secret = req.method === "input" && req.secret === true;
	const from = req.method === "editor" ? (req.prefill ?? "") : "";
	const empty = req.method === "editor" || req.allowEmpty === true;
	const draft = useAskDraft(threadId, { reqId: req.id, title });
	const value = draft.answers[0]?.text ?? from;
	const [see, setSee] = useState(false);
	const field = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
	useEffect(() => {
		if (eager && window.matchMedia?.("(pointer: fine)").matches)
			field.current?.focus({ preventScroll: true });
	}, [eager]);
	const ready = empty || value !== "";
	const submit = () =>
		send(
			{
				via: "ui",
				response: { type: "extension_ui_response", id: req.id, value },
			},
			t(secret ? "attention.ask.filled" : "attention.ask.sent"),
			t("attention.held.wrote", { text: value }),
		);
	const shared = {
		ref: field,
		value,
		"aria-label": title,
		"data-draft-kept": "",
		onChange: (e: { target: { value: string } }) =>
			draft.write(
				{ id: "", index: 0, label: "", from, secret },
				{ text: e.target.value, selected: [] },
			),
		onCompositionStart: ime.onCompositionStart,
		onCompositionEnd: ime.onCompositionEnd,
		onBlur: ime.onBlur,
		onKeyDown: (e: KeyboardEvent) => {
			if (ime.shouldIgnoreKeyDown(e) || e.key !== "Enter") return;
			// 长文（editor）里回车照常换行；密钥只有一行，触屏上回车也交
			if (!secret && (req.method === "editor" || !sendsOnEnter(e))) return;
			e.preventDefault();
			if (!e.repeat && ready && !busy) submit();
		},
	};
	return (
		<div className="flex min-w-0 flex-col gap-3">
			{secret ? (
				<span className="relative">
					<input
						{...shared}
						type={see ? "text" : "password"}
						autoComplete="off"
						placeholder={req.method === "input" ? req.placeholder : undefined}
						className={`${FIELD} h-11 pr-11 font-mono`}
					/>
					<IconButton
						icon={see ? "eyeSlash" : "eye"}
						box="sm"
						label={t(see ? "attention.ask.hide" : "attention.ask.show")}
						className="absolute inset-y-0 right-2 my-auto"
						onClick={() => setSee((v) => !v)}
					/>
				</span>
			) : (
				<textarea
					{...shared}
					rows={req.method === "editor" ? 8 : 3}
					placeholder={
						(req.method === "input" ? req.placeholder : undefined) ??
						t("ui.writeAnswer")
					}
					className={`${FIELD} ask-grow resize-none py-3 leading-relaxed`}
				/>
			)}
			<div className="flex justify-end">
				<Button
					variant="accent"
					data-ask-main=""
					className={ASK_BUTTON}
					disabled={!ready || busy}
					busy={busy}
					onClick={submit}
				>
					{t(secret ? "attention.ask.fill" : "attention.ask.send")}
					{req.method === "input" && <AskKey on>↵</AskKey>}
				</Button>
			</div>
		</div>
	);
}
