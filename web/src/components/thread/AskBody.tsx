/**
 * `ask` / `askDialog` 的正文。只有一个问题时直接作答；两个及以上时分步填写（T21）：一步一题，最后一步汇总全部回答，
 * 点某一项回去改、改完回到汇总，在汇总页提交一次。两种界面的提交载荷由同一个 `askResponse` 生成。
 *
 * 键盘（焦点在本卡内时；空输入框、对话正文里的数字键见 `state/ask-keys.ts`）：
 * - 数字键 n 等同点第 n 个选项；焦点在文本输入框里或输入法组字中不响应，按住不放的自动重复也不算；
 * - 回车在选项或文本框上、且本题已作答时进入下一步；只有一个问题时提交。
 */
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type ReactNode,
	useId,
	useLayoutEffect,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { allPictured, optionParts, PICTURE_TILES } from "../../lib/ask-refs";
import { useImeComposition } from "../../lib/ime";
import type {
	AskQuestion,
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../../omp/types";
import { type AskField, useAskDraft } from "../../state/ask-drafts";
import { useAskKeyCard } from "../../state/ask-keys";
import { CardScroll } from "../ui/CardScroll";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Checkbox, Kbd, Radio, TextInput } from "../ui/primitives";
import { AskProse, OptionMedia, RichContent, RichText } from "./AskRich";

/** 选项行：细描边半透明底，选中时强调色描边 + 浅强调底。 */
const OPTION_BOX =
	"rounded-lg border text-left text-sm transition-colors duration-150";
export const OPTION = `${OPTION_BOX} px-3 py-2`;
export const OPTION_IDLE = "border-border bg-panel/60 hover:bg-hover";
export const OPTION_ON = "border-accent bg-accent-soft";

type AskRequest =
	| ExtensionUiRequestOf<"ask">
	| ExtensionUiRequestOf<"askDialog">;

export interface QuestionAnswer {
	selected: string[];
	custom: string;
}

/** 按题目 id 存；id 由 agent 起，可能与对象原型上的名字相同（如 `constructor`），所以用 Map。 */
type Answers = ReadonlyMap<string, QuestionAnswer>;

export const EMPTY: QuestionAnswer = { selected: [], custom: "" };

export function isAnswered(a: QuestionAnswer | undefined): boolean {
	return !!a && (a.selected.length > 0 || a.custom.trim() !== "");
}

function askResponse(req: AskRequest, answers: Answers): ExtensionUiResponse {
	if (req.method === "ask")
		return {
			type: "extension_ui_response",
			id: req.id,
			answers: req.questions.map((q) => {
				const a = answers.get(q.id) ?? EMPTY;
				return a.custom.trim()
					? {
							id: q.id,
							selectedOptions: a.selected,
							customInput: a.custom.trim(),
						}
					: { id: q.id, selectedOptions: a.selected };
			}),
		};
	return {
		type: "extension_ui_response",
		id: req.id,
		askDialog: {
			kind: "submit",
			results: (req.questions as AskQuestion[]).map((q) => {
				const a = answers.get(q.id) ?? EMPTY;
				return {
					id: q.id,
					question: q.question,
					options: q.options.map((o) => o.label),
					multi: q.multi === true,
					selectedOptions: a.selected,
					...(a.custom.trim() ? { customInput: a.custom.trim() } : {}),
				};
			}),
		},
	};
}

/** 数字键 n 等同点第 n 个选项；焦点在文本输入框里、带修饰键或按住不放时不响应。 */
export function pickByDigit(e: ReactKeyboardEvent<HTMLElement>): void {
	if (e.ctrlKey || e.metaKey || e.altKey || e.repeat) return;
	if (!/^[1-9]$/.test(e.key)) return;
	if (e.target instanceof HTMLInputElement && e.target.type === "text") return;
	const option = e.currentTarget.querySelectorAll<HTMLInputElement>(
		// 题干里的 Markdown 任务清单也有勾选框，不算选项
		"label input[type=radio], label input[type=checkbox]",
	)[Number(e.key) - 1];
	if (!option) return;
	e.preventDefault();
	option.focus();
	option.click();
}

/** 点（或用数字键选）一个选项之后的回答。 */
export function toggleOption(
	q: Pick<AskQuestion, "multi">,
	value: QuestionAnswer,
	label: string,
): QuestionAnswer {
	const selected = !q.multi
		? [label]
		: value.selected.includes(label)
			? value.selected.filter((l) => l !== label)
			: [...value.selected, label];
	return { ...value, selected };
}

/** 一道题：题干、选项与自己写的回答。题干按 Markdown 排，选项只认引用（`lib/ask-refs`）；引用能力来自 `AskScope`。 */
export function QuestionBlock({
	q,
	value,
	onChange,
	titled = false,
	lead,
}: {
	q: AskQuestion;
	value: QuestionAnswer;
	onChange: (v: QuestionAnswer) => void;
	/** 题干可接收焦点（换题后焦点落在这里） */
	titled?: boolean;
	/** 题干与选项之间的补充 */
	lead?: ReactNode;
}) {
	const { t } = useTranslation();
	// 题目 id 只在一次提问内唯一：同页两张卡的单选若同名，浏览器会当成一组互相取消
	const group = useId();
	const parts = q.options.map((opt) =>
		optionParts([{ kind: "text", text: opt.label }]),
	);
	const tiled = allPictured(parts);
	return (
		<fieldset className="m-0 flex min-w-0 flex-col gap-1.5 border-0 p-0">
			{q.header && (
				<div className="font-medium text-2xs text-faint">{q.header}</div>
			)}
			<legend
				tabIndex={titled ? -1 : undefined}
				data-ask-title={titled ? "" : undefined}
				className={`mb-1.5 max-w-full font-medium text-fg text-sm [overflow-wrap:anywhere]${titled ? " outline-none" : ""}`}
			>
				<AskProse text={q.question} />
			</legend>
			{lead}
			<div
				data-ask-tiles={tiled ? "" : undefined}
				className={tiled ? PICTURE_TILES : "contents"}
			>
				{q.options.map((opt, i) => {
					const checked = value.selected.includes(opt.label);
					const Control = q.multi ? Checkbox : Radio;
					const { text, media } = parts[i] as (typeof parts)[number];
					return (
						<div
							key={opt.label}
							className={`${OPTION_BOX} ${checked ? OPTION_ON : OPTION_IDLE}`}
						>
							{/* biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox / Radio 组件（内含原生 input） */}
							<label className="flex cursor-pointer items-start gap-2.5 px-3 py-2">
								<Control
									name={group}
									className="mt-0.5"
									checked={checked}
									onChange={() => onChange(toggleOption(q, value, opt.label))}
								/>
								<span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
									<span className="text-fg text-sm">
										<RichContent nodes={text} option />
									</span>
									{q.recommended === i && (
										<span className="ml-2 inline-flex align-middle">
											<Badge tone="accent">{t("ui.recommended")}</Badge>
										</span>
									)}
									{opt.description && (
										<span className="mt-0.5 block text-muted text-xs leading-relaxed">
											<RichText text={opt.description} option />
										</span>
									)}
									{opt.preview && (
										<pre className="mt-1.5 max-h-32 overflow-auto rounded-md bg-inset p-2 font-mono text-2xs">
											{opt.preview}
										</pre>
									)}
								</span>
								{i < 9 && (
									<span
										aria-hidden
										data-ask-digit={i + 1}
										className="shrink-0 pointer-coarse:hidden"
									>
										<Kbd>{i + 1}</Kbd>
									</span>
								)}
							</label>
							<OptionMedia
								media={media}
								className={tiled ? "px-3 pb-3" : "pr-3 pb-2.5 pl-9"}
							/>
						</div>
					);
				})}
			</div>
			<TextInput
				placeholder={t(
					q.options.length > 0 ? "ui.otherAnswer" : "ui.writeAnswer",
				)}
				value={value.custom}
				className="rounded-lg bg-panel/75"
				onChange={(e) => onChange({ ...value, custom: e.target.value })}
			/>
		</fieldset>
	);
}

/** 提问卡底栏左侧：刚把数字当文字补回输入框时说一句，平时空着。`review` 时只对读屏说回车会提交（焦点还在输入框里）。 */
export function AskTypedNote({
	typed,
	review = false,
}: {
	typed: boolean;
	review?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="min-w-0 flex-1 truncate text-2xs text-faint">
			<span role="status" className="pointer-coarse:hidden">
				{typed
					? t("ui.askTyped")
					: review && <span className="sr-only">{t("ui.askReview")}</span>}
			</span>
		</span>
	);
}

/** 标在按钮上的快捷键；触屏不显示。 */
export function ButtonKey({ children }: { children: string }): ReactNode {
	return (
		<span aria-hidden className="font-mono opacity-75 pointer-coarse:hidden">
			{children}
		</span>
	);
}

/** 一道题在草稿里的样子。 */
export function fieldOf(
	q: Pick<AskQuestion, "id">,
	index: number,
	label: string,
): AskField {
	return { id: q.id, index, label, from: "", secret: false };
}

/** 单个问题：选项与提交同屏。写到一半的回答存在页面之外（`state/ask-drafts.ts`），换页再回来接着填。 */
export function AskBody({
	threadId,
	req,
	answer,
	lead,
}: {
	threadId: string;
	req: AskRequest;
	answer: (response: ExtensionUiResponse) => void;
	/** 题干与选项之间的补充 */
	lead?: ReactNode;
}) {
	const { t } = useTranslation();
	const q = (req.questions as AskQuestion[])[0];
	const draft = useAskDraft(threadId, {
		reqId: req.id,
		title: q?.question ?? "",
	});
	const saved = draft.answers.find((a) => a.id === q?.id);
	const value: QuestionAnswer = saved
		? { selected: saved.selected, custom: saved.text }
		: EMPTY;
	const write = (v: QuestionAnswer) =>
		q &&
		draft.write(fieldOf(q, 0, ""), { selected: v.selected, text: v.custom });
	const ready = q === undefined || isAnswered(value);
	const submit = () =>
		answer(askResponse(req, new Map(q ? [[q.id, value]] : [])));
	const rootRef = useRef<HTMLDivElement>(null);
	const typed = useAskKeyCard(threadId, req.id, rootRef, {
		question: q?.id ?? null,
		digits: (q?.options.length ?? 0) > 0,
		pick: (n) => {
			const opt = q?.options[n - 1];
			if (!q || !opt) return null;
			const v = toggleOption(q, value, opt.label);
			return draft.pick(fieldOf(q, 0, ""), {
				selected: v.selected,
				text: v.custom,
			});
		},
		confirm: () => {
			if (ready) submit();
		},
	});
	const ime = useImeComposition();
	const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		if (ime.shouldIgnoreKeyDown(e)) return;
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		if (e.key === "Enter" && e.target instanceof HTMLInputElement) {
			e.preventDefault();
			if (!e.repeat && ready) submit();
			return;
		}
		pickByDigit(e);
	};
	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 只是选项与文本框的按键作用范围
		<div
			ref={rootRef}
			data-draft-kept=""
			onKeyDown={onKeyDown}
			onCompositionStart={ime.onCompositionStart}
			onCompositionEnd={ime.onCompositionEnd}
			onBlur={ime.onBlur}
			className="flex min-h-0 flex-col gap-4"
		>
			{q && (
				<CardScroll inset>
					<QuestionBlock q={q} value={value} onChange={write} lead={lead} />
				</CardScroll>
			)}
			<div className="flex shrink-0 items-center gap-2">
				<AskTypedNote typed={typed} />
				<Button variant="accent" disabled={!ready} onClick={submit}>
					{t("common.submit")}
					{q && q.options.length > 0 && <ButtonKey>↵</ButtonKey>}
				</Button>
			</div>
		</div>
	);
}

/**
 * 两个及以上问题：分步填写，自带进度、滚动区与底栏。各题的回答与走到第几步都在草稿里：切到别的线程再回来、
 * 进入回退模式（卡片换到回退条下面）都会重新挂载卡片，靠它接着填。
 */
export function AskStepper({
	threadId,
	req,
	answer,
}: {
	threadId: string;
	req: AskRequest;
	answer: (response: ExtensionUiResponse) => void;
}): ReactNode {
	const { t } = useTranslation();
	const ime = useImeComposition();
	const questions = req.questions as AskQuestion[];
	const total = questions.length;
	const draft = useAskDraft(threadId, {
		reqId: req.id,
		title: t("ui.askSteps.title", {
			title: questions[0]?.question,
			n: total,
		}),
	});
	const answers: Answers = new Map(
		draft.answers.map((a) => [a.id, { selected: a.selected, custom: a.text }]),
	);
	const { editing } = draft;
	/** 当前步；等于问题数时是汇总页 */
	const step = Math.min(draft.step, total);
	const question = questions[step];
	const ready = question !== undefined && isAnswered(answers.get(question.id));

	const rootRef = useRef<HTMLDivElement>(null);
	/** 换步后要聚焦的元素；只有主人在卡里换步才设，挂载时不抢焦点 */
	const focusNext = useRef<string | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换步提交后再聚焦新一步里的元素
	useLayoutEffect(() => {
		if (!focusNext.current) return;
		rootRef.current?.querySelector<HTMLElement>(focusNext.current)?.focus();
		focusNext.current = null;
	}, [step]);

	const go = (to: number, edit = false, focus = true) => {
		// 回到汇总时落在刚改完的那一项，其余落在新一步的标题（数字键随即可用，也不会弹出软键盘）。
		// `focus` 为假：从输入框用数字键作答，焦点留在原处
		focusNext.current = !focus
			? null
			: editing
				? `[data-ask-review="${step}"]`
				: "[data-ask-title]";
		// 上一步的输入框随换步卸载，React 不会补发它的 blur
		ime.onBlur();
		draft.goTo(to, edit);
	};
	const next = (focus = true) => go(editing ? total : step + 1, false, focus);
	const complete = questions.every((q) => isAnswered(answers.get(q.id)));
	const submit = () => answer(askResponse(req, answers));
	const write = (q: AskQuestion, v: QuestionAnswer) =>
		draft.write(fieldOf(q, step, q.question), {
			selected: v.selected,
			text: v.custom,
		});
	const typed = useAskKeyCard(threadId, req.id, rootRef, {
		question: question?.id ?? null,
		digits: (question?.options.length ?? 0) > 0,
		pick: (n) => {
			const opt = question?.options[n - 1];
			if (!question || !opt) return null;
			const v = toggleOption(
				question,
				answers.get(question.id) ?? EMPTY,
				opt.label,
			);
			return draft.pick(fieldOf(question, step, question.question), {
				selected: v.selected,
				text: v.custom,
			});
		},
		confirm: () => {
			if (!question) {
				if (complete) submit();
			} else if (ready)
				next(rootRef.current?.contains(document.activeElement) ?? false);
		},
	});

	const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
		if (ime.shouldIgnoreKeyDown(e)) return;
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		const control = e.target instanceof HTMLInputElement ? e.target : null;
		if (e.key === "Enter") {
			// 换步会把焦点移到新元素上：回车按住不放时，不让它接着激活那个元素
			if (e.repeat) e.preventDefault();
			else if (control && ready) {
				e.preventDefault();
				next();
			}
			// 汇总页一打开焦点在标题上：再按一次回车提交
			else if (
				!question &&
				complete &&
				e.target instanceof HTMLElement &&
				e.target.matches("[data-ask-title]")
			) {
				e.preventDefault();
				submit();
			}
			return;
		}
		if (question) pickByDigit(e);
	};

	return (
		// biome-ignore lint/a11y/useSemanticElements: 分步卡片的键盘作用范围，不是表单字段集
		<div
			ref={rootRef}
			role="group"
			aria-label={t("ui.askSteps.label")}
			// 点卡片空白处也能让数字键生效
			tabIndex={-1}
			data-testid="ask-steps"
			data-draft-kept=""
			onKeyDown={onKeyDown}
			onCompositionStart={ime.onCompositionStart}
			onCompositionEnd={ime.onCompositionEnd}
			onBlur={ime.onBlur}
			className="flex min-h-0 flex-1 flex-col outline-none"
		>
			<div className="flex shrink-0 items-center gap-2.5 px-4 pt-3 text-muted text-xs">
				<span className="tabular-nums">
					{question ? `${step + 1}/${total}` : t("ui.askSteps.review")}
				</span>
				<div
					role="progressbar"
					aria-label={t("ui.askSteps.progress")}
					aria-valuemin={0}
					aria-valuemax={total}
					aria-valuenow={Math.min(step + 1, total)}
					aria-valuetext={
						question
							? t("ui.askSteps.position", { i: step + 1, n: total })
							: t("ui.askSteps.review")
					}
					className="h-1 min-w-0 flex-1 overflow-hidden rounded-full bg-inset"
				>
					<div
						className="h-full rounded-full bg-accent transition-[width] duration-150"
						style={{ width: `${(Math.min(step + 1, total) / total) * 100}%` }}
					/>
				</div>
			</div>
			{/* 换步时重建滚动区：新一步从头显示 */}
			<CardScroll key={step}>
				{question ? (
					<QuestionBlock
						titled
						q={question}
						value={answers.get(question.id) ?? EMPTY}
						onChange={(v) => write(question, v)}
					/>
				) : (
					<div className="flex flex-col gap-1.5">
						<h4
							tabIndex={-1}
							data-ask-title=""
							className="m-0 mb-1.5 font-medium text-fg text-sm leading-snug outline-none"
						>
							{t("ui.askSteps.reviewTitle")}
						</h4>
						{questions.map((q, i) => {
							const a = answers.get(q.id) ?? EMPTY;
							const summary = [...a.selected, a.custom.trim()]
								.filter(Boolean)
								.join("\n");
							return (
								<button
									key={q.id}
									type="button"
									data-ask-review={i}
									onClick={() => go(i, true)}
									className={`flex items-start gap-2.5 ${OPTION} ${OPTION_IDLE}`}
								>
									<span className="min-w-0 flex-1">
										<span className="block text-muted text-xs leading-relaxed">
											{i + 1}. {q.question}
										</span>
										{summary ? (
											<span className="mt-0.5 block whitespace-pre-line text-fg [overflow-wrap:anywhere]">
												{summary}
											</span>
										) : (
											<span className="mt-0.5 block text-warn-ink">
												{t("ui.askSteps.unanswered")}
											</span>
										)}
									</span>
									<span className="inline-flex shrink-0 items-center gap-1 text-faint text-xs leading-relaxed">
										<Icon name="edit" size={12} aria-hidden />
										{t("ui.askSteps.edit")}
									</span>
								</button>
							);
						})}
					</div>
				)}
			</CardScroll>
			<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-t px-4 py-2.5">
				<AskTypedNote typed={typed} review={!question} />
				{step > 0 && !editing && (
					<Button onClick={() => go(step - 1)}>{t("ui.askSteps.back")}</Button>
				)}
				{question ? (
					<Button variant="accent" onClick={() => next()}>
						{t(
							editing
								? "ui.askSteps.toReview"
								: step + 1 < total
									? "ui.askSteps.next"
									: "ui.askSteps.check",
						)}
						<ButtonKey>↵</ButtonKey>
					</Button>
				) : (
					<Button variant="accent" disabled={!complete} onClick={submit}>
						{t("common.submit")}
						<ButtonKey>↵</ButtonKey>
					</Button>
				)}
			</div>
		</div>
	);
}
