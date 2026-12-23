/**
 * `ask` / `askDialog` 的正文。只有一个问题时直接作答；两个及以上时分步填写（T21）：一步一题，最后一步汇总全部回答，
 * 点某一项回去改、改完回到汇总，在汇总页提交一次。两种界面的提交载荷由同一个 `askResponse` 生成。
 *
 * 分步界面的键盘（只处理焦点在本卡内的按键，不监听 document：快答浮层打开时焦点在浮层里，按键不会同时落到这里）：
 * - 数字键 n 等同点第 n 个选项；焦点在文本输入框里或输入法组字中不响应，按住不放的自动重复也不算；
 * - 回车在选项或文本框上、且本题已作答时进入下一步。
 */
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type ReactNode,
	useId,
	useLayoutEffect,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { useImeComposition } from "../../lib/ime";
import type {
	AskQuestion,
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../../omp/types";
import { type AskField, useAskDraft } from "../../state/ask-drafts";
import { secrecyOf, withOptions } from "../../state/ask-secrecy";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Checkbox, Kbd, Radio, TextInput } from "../ui/primitives";

/** 选项行：细描边半透明底，选中时强调色描边 + 浅强调底。 */
export const OPTION =
	"rounded-lg border px-3 py-2 text-left text-sm transition-colors duration-150";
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
		"input[type=radio], input[type=checkbox]",
	)[Number(e.key) - 1];
	if (!option) return;
	e.preventDefault();
	option.focus();
	option.click();
}

/** 一道题：题干、选项与自己写的回答。文字都是文本节点，不解析 Markdown。 */
export function QuestionBlock({
	q,
	value,
	onChange,
	stepped = false,
}: {
	q: AskQuestion;
	value: QuestionAnswer;
	onChange: (v: QuestionAnswer) => void;
	/** 分步界面：题干可接收焦点，前 9 个选项标出数字键 */
	stepped?: boolean;
}) {
	const { t } = useTranslation();
	// 题目 id 只在一次提问内唯一：同页两张卡的单选若同名，浏览器会当成一组互相取消
	const group = useId();
	return (
		<fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0">
			{q.header && (
				<div className="font-medium text-2xs text-faint">{q.header}</div>
			)}
			<legend
				tabIndex={stepped ? -1 : undefined}
				data-ask-title={stepped ? "" : undefined}
				className={`mb-1.5 max-w-full whitespace-pre-wrap font-medium text-fg text-sm leading-snug [overflow-wrap:anywhere]${stepped ? " outline-none" : ""}`}
			>
				{q.question}
			</legend>
			{q.options.map((opt, i) => {
				const checked = value.selected.includes(opt.label);
				const Control = q.multi ? Checkbox : Radio;
				return (
					// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Checkbox / Radio 组件（内含原生 input）
					<label
						key={opt.label}
						className={`flex cursor-pointer items-start gap-2.5 ${OPTION} ${checked ? OPTION_ON : OPTION_IDLE}`}
					>
						<Control
							name={group}
							className="mt-0.5"
							checked={checked}
							onChange={() =>
								onChange({
									...value,
									selected: q.multi
										? checked
											? value.selected.filter((l) => l !== opt.label)
											: [...value.selected, opt.label]
										: [opt.label],
								})
							}
						/>
						<span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
							<span className="text-fg text-sm">{opt.label}</span>
							{q.recommended === i && (
								<span className="ml-2 inline-flex align-middle">
									<Badge tone="accent">{t("ui.recommended")}</Badge>
								</span>
							)}
							{opt.description && (
								<span className="mt-0.5 block text-muted text-xs leading-relaxed">
									{opt.description}
								</span>
							)}
							{opt.preview && (
								<pre className="mt-1.5 max-h-32 overflow-auto rounded-md bg-inset p-2 font-mono text-2xs">
									{opt.preview}
								</pre>
							)}
						</span>
						{stepped && i < 9 && (
							<span aria-hidden className="shrink-0 pointer-coarse:hidden">
								<Kbd>{i + 1}</Kbd>
							</span>
						)}
					</label>
				);
			})}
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

/** 一道题在草稿里的样子。每题都能自己填，有选项可选的题同样可能填进密钥。 */
export function fieldOf(
	q: Pick<AskQuestion, "id" | "question" | "header" | "options">,
	index: number,
	label: string,
): AskField {
	return {
		id: q.id,
		index,
		label,
		from: "",
		secrecy: withOptions(
			secrecyOf(q.question, q.header ?? "", q.id),
			q.options.flatMap((o) => [o.label, o.description ?? ""]),
		),
	};
}

/** 单个问题：选项与提交同屏。写到一半的回答存在页面之外（`state/ask-drafts.ts`），换页再回来接着填。 */
export function AskBody({
	threadId,
	req,
	answer,
}: {
	threadId: string;
	req: AskRequest;
	answer: (response: ExtensionUiResponse) => void;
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
	return (
		<div data-draft-kept="" className="flex flex-col gap-4">
			{q && (
				<QuestionBlock
					q={q}
					value={value}
					onChange={(v) =>
						draft.write(fieldOf(q, 0, ""), {
							selected: v.selected,
							text: v.custom,
						})
					}
				/>
			)}
			<div className="flex justify-end">
				<Button
					variant="accent"
					disabled={q !== undefined && !isAnswered(value)}
					onClick={() =>
						answer(askResponse(req, new Map(q ? [[q.id, value]] : [])))
					}
				>
					{t("common.submit")}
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

	const go = (to: number, edit = false) => {
		// 回到汇总时落在刚改完的那一项，其余落在新一步的标题（数字键随即可用，也不会弹出软键盘）
		focusNext.current = editing
			? `[data-ask-review="${step}"]`
			: "[data-ask-title]";
		// 上一步的输入框随换步卸载，React 不会补发它的 blur
		ime.onBlur();
		draft.goTo(to, edit);
	};
	const next = () => go(editing ? total : step + 1);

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
			<div key={step} className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
				{question ? (
					<QuestionBlock
						stepped
						q={question}
						value={answers.get(question.id) ?? EMPTY}
						onChange={(v) =>
							draft.write(fieldOf(question, step, question.question), {
								selected: v.selected,
								text: v.custom,
							})
						}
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
			</div>
			<div className="flex shrink-0 items-center gap-2 border-[var(--glass-line)] border-t px-4 py-2.5">
				<span className="min-w-0 flex-1 truncate text-2xs text-faint">
					{question && (
						<span className="pointer-coarse:hidden">
							{t("ui.askSteps.hint")}
						</span>
					)}
				</span>
				{step > 0 && !editing && (
					<Button onClick={() => go(step - 1)}>{t("ui.askSteps.back")}</Button>
				)}
				{question ? (
					<Button variant="accent" onClick={next}>
						{t(
							editing
								? "ui.askSteps.toReview"
								: step + 1 < total
									? "ui.askSteps.next"
									: "ui.askSteps.check",
						)}
					</Button>
				) : (
					<Button
						variant="accent"
						disabled={!questions.every((q) => isAnswered(answers.get(q.id)))}
						onClick={() => answer(askResponse(req, answers))}
					>
						{t("common.submit")}
					</Button>
				)}
			</div>
		</div>
	);
}
