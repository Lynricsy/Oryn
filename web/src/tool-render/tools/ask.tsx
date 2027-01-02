/**
 * `ask` — an HTML form posed to the user mid-run, answered with its form data.
 * 作答之前，输入段是「问卷」：逐题列出题干与选项（单选圆点、多选方框、推荐项标出）。答完后问卷只出现一遍：
 * 移到输出段，直接在原来的选项上标出选了哪个，自己写的话接在选项下面。等待作答时头部与输出段都给醒目的等待状态。
 * 结果形状见 oryn-core `tui/src/tools/ask.ts`（`AskToolDetails`：answers / notes / timedOut）。
 */

import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../../components/ui/icons";
import { askPlainText } from "../../lib/ask-refs";
import { elapsedSince } from "../../lib/server-clock";
import {
	ErrorBlock,
	InvalidArg,
	Note,
	Output,
	ResultImages,
	ResultText,
	useLiveNow,
} from "../parts";
import type { AskReceipt, ToolRenderer, ToolRenderProps } from "../types";
import {
	askEndedBy,
	detailsRecord,
	formatElapsed,
	isRecord,
	normalizeWs,
	resultTextOf,
	str,
	truncate,
} from "../util";

/** One named field's question and its answer text, as the TUI records them. */
interface AskAnswer {
	name: string;
	question: string;
	answer: string;
}

interface AskOptionNote {
	name: string;
	question: string;
	option: string;
	text: string;
}

/** 表单里的一个选项：完整标签（与 Core 的回答文本一致）、拆出的说明、是否预选（推荐）。 */
interface AskOption {
	label: string;
	main: string;
	hint: string | null;
	preset: boolean;
	/** 在这道题全部选项（含没有文字、不列出的）里的位置，与 `parseAskHtml` 的次序一致 */
	at: number;
}

/** 表单里的一道题（一个具名控件组）。 */
interface AskQuestion {
	name: string;
	question: string;
	/** 题前的说明文字（不是题干的引言、段落）。 */
	lead: string | null;
	kind: "single" | "multi" | "text";
	options: AskOption[];
}

const ENTITIES: Record<string, string> = {
	amp: "&",
	lt: "<",
	gt: ">",
	quot: '"',
	apos: "'",
	nbsp: " ",
};

/** Text content of an HTML fragment: tags dropped, common entities decoded, whitespace folded. */
function htmlText(fragment: string): string {
	const decoded = fragment
		.replace(/<[^>]*>?/g, " ")
		.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (entity, code: string) => {
			if (code[0] !== "#") return ENTITIES[code.toLowerCase()] ?? entity;
			const point =
				code[1] === "x" || code[1] === "X"
					? Number.parseInt(code.slice(2), 16)
					: Number(code.slice(1));
			return Number.isInteger(point) && point >= 0 && point <= 0x10ffff
				? String.fromCodePoint(point)
				: entity;
		});
	return normalizeWs(decoded);
}

/**
 * Coarse outline of a (possibly still streaming) form without a DOM: fieldset
 * legends, else the captions and labels before its first control, plus how
 * many distinct named controls it has. 没有 DOMParser 的宿主（及流式残缺的表单）用它兜底。
 */
function formOutline(html: string): { headings: string[]; fields: number } {
	const names = new Set<string>();
	for (const match of html.matchAll(/<(input|select|textarea)\b([^>]*)>?/gi)) {
		const attrs = match[2] ?? "";
		if (/\btype\s*=\s*["']?(hidden|submit|button|reset|image)\b/i.test(attrs))
			continue;
		const name = /\bname\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/i.exec(attrs);
		const value = name?.[1] ?? name?.[2] ?? name?.[3];
		if (value) names.add(value);
	}
	const legends = [
		...html.matchAll(/<legend\b[^>]*>([\s\S]*?)(?:<\/legend>|$)/gi),
	]
		.map((match) => htmlText(match[1] ?? ""))
		.filter(Boolean);
	if (legends.length > 0) return { headings: legends, fields: names.size };
	const first =
		/<(?:p|label|h[1-6])\b[^>]*>([\s\S]*?)(?:<(?:input|select|textarea|\/p|\/label|\/h[1-6])\b|$)/i.exec(
			html,
		);
	const caption = first ? htmlText(first[1] ?? "") : "";
	return { headings: caption ? [caption] : [], fields: names.size };
}

/** Core 的旧版参数把选项说明接在标签后（`标签 — 说明`）：显示时拆开，回答文本仍按完整标签比对。 */
function splitHint(label: string): { main: string; hint: string | null } {
	const at = label.indexOf(" — ");
	if (at <= 0) return { main: label, hint: null };
	return { main: label.slice(0, at), hint: label.slice(at + 3) || null };
}

const SKIP_INPUT: Record<string, true> = {
	hidden: true,
	submit: true,
	button: true,
	reset: true,
	image: true,
};
/** 说明文字所在的块：同一块里的文字连成一段说明，换块就换一段。 */
const BLOCK_SELECTOR =
	"p, div, h1, h2, h3, h4, h5, h6, li, td, th, pre, blockquote, section, form, fieldset, label";

/** 控件所在 label 的文字（不含控件本身与嵌套选项）。 */
function labelText(el: Element): string {
	const label =
		el.closest("label") ??
		(el.id
			? el.ownerDocument.querySelector(`label[for="${CSS.escape(el.id)}"]`)
			: null);
	return label ? normalizeWs(label.textContent ?? "") : "";
}

/**
 * 用浏览器的 DOMParser 把表单拆成逐题结构（惰性文档，不执行脚本、不加载资源）。题干的取法同 Core 的
 * `fieldQuestions`：控件自己的 label，否则紧挨在前的说明文字，否则所在 fieldset 的 legend，否则唯一选项的标签，否则 name。
 * 宿主没有 DOMParser 时返回 null，由调用方退回提纲。
 */
function parseQuestions(html: string): AskQuestion[] | null {
	if (typeof DOMParser === "undefined" || typeof CSS === "undefined")
		return null;
	const doc = new DOMParser().parseFromString(html, "text/html");
	const byName = new Map<string, AskQuestion>();
	const seen = new Map<string, number>();
	const nextAt = (name: string) => {
		const at = seen.get(name) ?? 0;
		seen.set(name, at + 1);
		return at;
	};
	const order: AskQuestion[] = [];
	let caption = "";
	let captionBlock: Element | null = null;
	/** 题干之外的说明文字（表单引言、两题之间的说明），挂到其后的第一道题上显示。 */
	let lead: string[] = [];
	const walker = doc.createTreeWalker(doc.body, 0x1 | 0x4);
	for (let node = walker.nextNode(); node; node = walker.nextNode()) {
		if (node.nodeType === 3) {
			const parent = node.parentElement;
			if (!parent || parent.closest("option, legend, select, textarea"))
				continue;
			const label = parent.closest("label");
			if (label?.querySelector("input, select, textarea")) continue;
			const text = normalizeWs(node.textContent ?? "");
			if (!text) continue;
			const block = parent.closest(BLOCK_SELECTOR);
			if (caption && block === captionBlock) caption = `${caption} ${text}`;
			else {
				if (caption) lead.push(caption);
				caption = text;
				captionBlock = block;
			}
			continue;
		}
		const el = node as Element;
		const tag = el.tagName;
		if (tag !== "INPUT" && tag !== "SELECT" && tag !== "TEXTAREA") continue;
		const type = (el.getAttribute("type") ?? "text").toLowerCase();
		if (tag === "INPUT" && Object.hasOwn(SKIP_INPUT, type)) continue;
		const name = el.getAttribute("name");
		if (!name) continue;
		let q = byName.get(name);
		const choice = tag === "INPUT" && (type === "radio" || type === "checkbox");
		if (!q) {
			const own = choice ? "" : labelText(el);
			const fieldset = el.closest("fieldset");
			const legend = normalizeWs(
				fieldset?.querySelector("legend")?.textContent ?? "",
			);
			// 说明文字只认同一分节（fieldset）里的：表单开头的引言不是第一个 fieldset 里那道题的题干
			const sameSection =
				(captionBlock?.closest("fieldset") ?? null) === fieldset;
			const useCaption = !own && sameSection && caption !== "";
			if (caption && !useCaption) lead.push(caption);
			q = {
				name,
				question: own || (useCaption ? caption : "") || legend,
				lead: lead.length > 0 ? lead.join("\n") : null,
				kind:
					type === "checkbox" ||
					(tag === "SELECT" && el.hasAttribute("multiple"))
						? "multi"
						: choice || tag === "SELECT"
							? "single"
							: "text",
				options: [],
			};
			byName.set(name, q);
			order.push(q);
		}
		if (choice) {
			const label = labelText(el) || el.getAttribute("value") || "";
			const at = nextAt(name);
			if (label)
				q.options.push({
					label,
					...splitHint(label),
					preset: el.hasAttribute("checked"),
					at,
				});
		} else if (tag === "SELECT") {
			for (const opt of el.querySelectorAll("option")) {
				const label = normalizeWs(opt.textContent ?? "");
				const at = nextAt(name);
				if (label)
					q.options.push({
						label,
						...splitHint(label),
						preset: opt.hasAttribute("selected"),
						at,
					});
			}
		}
		caption = "";
		captionBlock = null;
		lead = [];
	}
	for (const q of order) {
		if (!q.question)
			q.question =
				q.options.length === 1 ? (q.options[0]?.main ?? q.name) : q.name;
	}
	return order;
}

function escapeHtml(text: string): string {
	return text
		.replace(/&/g, "&amp;")
		.replace(/</g, "&lt;")
		.replace(/>/g, "&gt;")
		.replace(/"/g, "&quot;")
		.replace(/'/g, "&#039;");
}

/**
 * 旧版 `questions` 参数（`[{id, question, options: [{label, description?}], multi?, recommended?}]`）
 * 重建成表单，同 Core `recoverAskHtml`：Core 19 起 ask 宽松校验，模型发旧参数照样会问。
 * 选项说明的拼法也与 Core 一致（回答文本按它比对），显示时由 `splitHint` 拆开。
 */
function legacyQuestionsHtml(questions: unknown): string | null {
	if (!Array.isArray(questions) || questions.length === 0) return null;
	const fieldsets: string[] = [];
	for (const [index, item] of questions.entries()) {
		if (!isRecord(item) || typeof item.question !== "string") return null;
		const name = escapeHtml(
			typeof item.id === "string" && item.id ? item.id : `q${index + 1}`,
		);
		const kind = item.multi === true ? "checkbox" : "radio";
		const options = Array.isArray(item.options) ? item.options : [];
		const inputs: string[] = [];
		for (const [optionIndex, option] of options.entries()) {
			const label = isRecord(option) ? option.label : option;
			if (typeof label !== "string") return null;
			const description =
				isRecord(option) && typeof option.description === "string"
					? ` — ${escapeHtml(option.description)}`
					: "";
			const checked = item.recommended === optionIndex ? " checked" : "";
			inputs.push(
				`<label><input type="${kind}" name="${name}" value="${escapeHtml(label)}"${checked}> ${escapeHtml(label)}${description}</label>`,
			);
		}
		const control =
			inputs.length > 0
				? inputs.join("")
				: `<textarea name="${name}"></textarea>`;
		fieldsets.push(
			`<fieldset><legend>${escapeHtml(item.question)}</legend>${control}</fieldset>`,
		);
	}
	return `<form>${fieldsets.join("")}</form>`;
}

/** 表单里有密码框：答案只在点开后由输出段按打码规则画，头部一概不写。 */
const hasSecret = (args: Record<string, unknown>): boolean =>
	/type\s*=\s*["']?password/i.test(formHtml(args) ?? "");

/** 收起的那一行可以写出来的问答；有密码、没作答、被消息结束的都没有。 */
export function askPreview(
	props: ToolRenderProps,
): { question: string; answer: string; total: number } | null {
	if (askEndedBy(props.result) || hasSecret(props.args)) return null;
	const answers = answersOf(detailsRecord(props.result));
	const first = answers?.find((a) => a.answer !== "");
	return first && answers
		? {
				question: first.question,
				answer: normalizeWs(first.answer).replace(OTHER_RE, "$1"),
				total: answers.length,
			}
		: null;
}

/** Answers from `result.details`; null when the result carries none (error, cancel, older sessions). */
function answersOf(
	details: Record<string, unknown> | null,
): AskAnswer[] | null {
	if (!details || !Array.isArray(details.answers)) return null;
	const out: AskAnswer[] = [];
	for (const entry of details.answers) {
		if (!isRecord(entry)) continue;
		const name = str(entry.name);
		const question = str(entry.question);
		const answer = str(entry.answer);
		if (question !== null && answer !== null)
			out.push({ name: name ?? "", question, answer });
	}
	return out;
}

/** Valid selected-option notes from persisted details; ignore malformed entries. */
function notesOf(details: Record<string, unknown> | null): AskOptionNote[] {
	if (!details || !Array.isArray(details.notes)) return [];
	const out: AskOptionNote[] = [];
	for (const entry of details.notes) {
		if (!isRecord(entry)) continue;
		const name = str(entry.name);
		const question = str(entry.question);
		const option = str(entry.option);
		const text = str(entry.text);
		if (
			name !== null &&
			question !== null &&
			option !== null &&
			text !== null
		) {
			out.push({ name, question, option, text });
		}
	}
	return out;
}

/** 参数里的表单 HTML（新版 `html`，或旧版 `questions` 重建）；都没有为 null。 */
function formHtml(args: Record<string, unknown>): string | null {
	return str(args.html) ?? legacyQuestionsHtml(args.questions);
}

function useQuestions(html: string | null): AskQuestion[] | null {
	return useMemo(() => (html ? parseQuestions(html) : null), [html]);
}

/** Core 在主人自己写的答案前加的英文标记 */
const OTHER_RE = /(^|, )Other: /;

/**
 * 回答文本里选中了哪些选项：Core 把多选的标签用 `, ` 连起来，「其他」写成 `Other: …`。
 * 按完整标签逐个摘出，剩下的部分是自由填写。
 */
function pickOptions(
	answer: string,
	options: readonly AskOption[],
): { picked: Set<number>; rest: string } {
	const picked = new Set<number>();
	// 主人自己写的话在最后、带标记：先切开，里面提到选项名也不算选中
	const mark = OTHER_RE.exec(answer);
	const own = mark ? answer.slice(mark.index + mark[0].length) : null;
	let rest = `, ${mark ? answer.slice(0, mark.index) : answer}, `;
	// 长标签先比对：免得「保留」吃掉「保留，默认关闭」的前缀
	for (const opt of [...options].sort(
		(a, b) => b.label.length - a.label.length,
	)) {
		const needle = `, ${opt.label}, `;
		const at = rest.indexOf(needle);
		if (at < 0) continue;
		picked.add(opt.at);
		rest = `${rest.slice(0, at)}, ${rest.slice(at + needle.length)}`;
	}
	const left = rest.replace(/^(?:,\s*)+|(?:,\s*)+$/g, "").trim();
	return { picked, rest: [left, own].filter(Boolean).join(", ") };
}

/** 每个回答都对得上表单里的一道题时，返回按表单次序的题目：回答标在原选项上，问卷不必列两遍。对不上为 null。 */
function answeredInPlace(
	questions: readonly AskQuestion[] | null,
	answers: readonly AskAnswer[] | null,
): readonly AskQuestion[] | null {
	if (!questions?.length || !answers?.length) return null;
	return answers.every((a) => questions.some((q) => q.name === a.name))
		? questions
		: null;
}

/** 一道题的回答：选中了哪些选项，以及接在选项下面的话（自己写的、没回答、选项备注）。 */
function receiptOf(
	q: AskQuestion | null,
	entry: AskAnswer | null,
	notes: readonly AskOptionNote[],
): AskReceipt {
	const answer = entry?.answer ?? "";
	const { picked, rest } =
		q && q.options.length > 0
			? pickOptions(answer, q.options)
			: { picked: new Set<number>(), rest: answer };
	return {
		picked,
		said: <Said text={rest} none={answer === ""} notes={notes} />,
	};
}

function Said({
	text,
	none,
	notes,
}: {
	text: string;
	none: boolean;
	notes: readonly AskOptionNote[];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{text !== "" && <div className="tv-ask-free">{text}</div>}
			{none && (
				<div className="tv-ask-none">{t("toolRender.ask.noAnswer")}</div>
			)}
			{notes.map((note, n) => (
				<div key={n} className="tv-ask-note">
					<Icon name="penNib" size={11} />
					<span className="tv-ask-note-opt">{askPlainText(note.option)}</span>
					<span>{note.text}</span>
				</div>
			))}
		</>
	);
}

function Summary({ args, result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const html = formHtml(args);
	const questions = useQuestions(html);
	const answers = answersOf(detailsRecord(result));
	const outline = html ? formOutline(html) : { headings: [], fields: 0 };
	const first =
		answers?.[0]?.question ?? questions?.[0]?.question ?? outline.headings[0];
	if (!first)
		return html === null && !result ? <InvalidArg what="html" /> : null;
	const count = answers?.length || questions?.length || outline.fields;
	return (
		<>
			<span>{truncate(normalizeWs(askPlainText(first)), 70)}</span>
			{count > 1 && (
				<span className="tv-faint">
					{t("toolRender.ask.questions", { count })}
				</span>
			)}
		</>
	);
}

/** 右侧读数：等待作答（强调色、呼吸点）/ 选了什么（带密码题的只写已答几题）/ 超时 / 取消。 */
function Meta(props: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const { result } = props;
	if (props.running === true && !result)
		return (
			<span className="tv-ask-wait">
				<span className="tv-ask-wait-dot" aria-hidden="true" />
				{t("toolRender.ask.waiting")}
			</span>
		);
	if (!result) return null;
	const details = detailsRecord(result);
	const answers = answersOf(details);
	const endedBy = askEndedBy(result);
	if (endedBy)
		return (
			<span className={endedBy === "message" ? "tv-meta-warn" : undefined}>
				{t(
					endedBy === "message"
						? "toolRender.ask.cutOff"
						: "toolRender.ask.byMessage",
				)}
			</span>
		);
	if (result.isError || answers === null)
		return result.isError ? <span>{t("toolRender.ask.cancelled")}</span> : null;
	if (details?.timedOut === true)
		return (
			<span className="tv-meta-warn">
				{answers.length === 0
					? t("toolRender.ask.timedOutEmpty")
					: t("toolRender.ask.timedOut")}
			</span>
		);
	const given = answers.filter((a) => a.answer !== "");
	if (hasSecret(props.args) || given.length === 0)
		return (
			<span className={given.length > 0 ? "tv-meta-ok" : undefined}>
				{t("toolRender.ask.answered", {
					given: given.length,
					total: answers.length,
				})}
			</span>
		);
	const text = given
		.map((a) => normalizeWs(a.answer).replace(OTHER_RE, "$1"))
		.join(" · ");
	return (
		<span className="tv-meta-ok tv-ask-answer" title={text}>
			{truncate(text, 80)}
		</span>
	);
}

/** 选项的外观：还没回答、选中、没选中。 */
export function askOptionClass(on: boolean | undefined): string {
	if (on === undefined) return "tv-ask-opt";
	return `tv-ask-opt ${on ? "tv-ask-opt--on" : "tv-ask-opt--off"}`;
}

/** 选项前的小记号：单选圆、多选方，选中时填实。 */
export function AskMark({
	kind,
	on,
}: {
	kind: "single" | "multi" | "text";
	on: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span
			className={`tv-ask-mark tv-ask-mark--${kind === "multi" ? "box" : "dot"}${on ? " tv-ask-mark--on" : ""}`}
		>
			{on && <span className="sr-only">{t("ui.chosen")}</span>}
			{on && kind === "multi" && <Icon name="check" size={9} aria-hidden />}
		</span>
	);
}

/** 问卷里的一个选项。`on` 省略表示还没有回答：不分选中与否。 */
function OptionItem({
	opt,
	kind,
	on,
	recommended,
}: {
	opt: AskOption;
	kind: AskQuestion["kind"];
	on?: boolean;
	recommended: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<li className={askOptionClass(on)}>
			<AskMark kind={kind} on={on === true} />
			<span className="tv-ask-opt-text">
				{askPlainText(opt.main)}
				{opt.hint && (
					<span className="tv-ask-hint">{askPlainText(opt.hint)}</span>
				)}
			</span>
			{recommended && (
				<span className="tv-ask-rec">{t("toolRender.ask.recommended")}</span>
			)}
		</li>
	);
}

/** 输入：问卷。逐题编号，题干 + 选项（推荐项标出）或一条空白作答线；解析不出结构时给提纲与 HTML 原文。答完后由输出段列。 */
function Input({ args, result, host }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const html = formHtml(args);
	const questions = useQuestions(html);
	if (html === null) return result ? null : <InvalidArg what="html" />;
	if (!questions || questions.length === 0) {
		const { headings } = formOutline(html);
		return (
			<>
				{headings.length > 0 && (
					<div className="tv-prose">{headings.join("\n")}</div>
				)}
				{html.trim() !== "" && (
					<Output text={html} lang="xml" variant="code" maxLines={8} />
				)}
			</>
		);
	}
	if (answeredInPlace(questions, answersOf(detailsRecord(result)))) return null;
	if (host?.askRecord) return host.askRecord(html);
	return (
		<ol className="tv-ask-form">
			{questions.map((q, i) => (
				<li key={q.name} className="tv-ask-q">
					{q.lead && <div className="tv-ask-lead">{askPlainText(q.lead)}</div>}
					<span className="tv-ask-num">{i + 1}</span>
					<div className="tv-ask-qbody">
						<div className="tv-ask-qtext">
							{askPlainText(q.question)}
							{q.kind === "multi" && (
								<span className="tv-ask-kind">{t("toolRender.ask.multi")}</span>
							)}
						</div>
						{q.options.length > 0 ? (
							<ul className="tv-ask-opts">
								{q.options.map((opt) => (
									<OptionItem
										key={opt.at}
										opt={opt}
										kind={q.kind}
										recommended={opt.preset}
									/>
								))}
							</ul>
						) : (
							<div className="tv-ask-blank" aria-hidden="true" />
						)}
					</div>
				</li>
			))}
		</ol>
	);
}

/** 输出段的等待状态：呼吸点 + 「等待你作答」+ 已等时长。 */
function Waiting({ startedAt }: { startedAt?: number }): ReactNode {
	const { t } = useTranslation();
	const now = useLiveNow(startedAt !== undefined);
	return (
		<div className="tv-ask-pending" role="status">
			<span className="tv-ask-wait-dot" aria-hidden="true" />
			<span>{t("toolRender.ask.waitingLong")}</span>
			{startedAt !== undefined && (
				<span className="tv-ask-pending-time">
					{formatElapsed(elapsedSince(startedAt, now))}
				</span>
			)}
		</div>
	);
}

/** 提问被别处来的消息打断：说明原因，点一个选项（或「回答」）就把题目和答案写进输入框，由主人发出。 */
function CutOff({
	questions,
	reply,
}: {
	questions: readonly AskQuestion[];
	reply: ((text: string) => void) | undefined;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<Note tone="warn">
				{t(
					reply && questions.length > 0
						? "toolRender.ask.cutOffNote"
						: "toolRender.ask.cutOffOnly",
				)}
			</Note>
			{reply &&
				questions.map((q) => {
					const choose = (answer: string) =>
						reply(
							t("toolRender.ask.replyDraft", { question: q.question, answer }),
						);
					return (
						<div key={q.name} className="tv-ask-qbody">
							<div className="tv-ask-qtext">{q.question}</div>
							<div className="tv-ask-opts">
								{q.options.map((opt, n) => (
									<button
										key={n}
										type="button"
										className="tv-ask-opt tv-ask-opt--pick"
										onClick={() => choose(opt.main)}
									>
										{opt.main}
									</button>
								))}
								<button
									type="button"
									className="tv-ask-opt tv-ask-opt--pick"
									onClick={() => choose("")}
								>
									{t("toolRender.ask.replyOwn")}
								</button>
							</div>
						</div>
					);
				})}
		</>
	);
}

/**
 * 输出：答完的问卷。原选项上标出选中的，自由填写与选项备注接在下面；等待中给等待状态；
 * 没有结构化回答时给结果文本（取消、出错、Core 19 的「超时时必填项仍空」）。
 */
function Result(props: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const { args, result, startedAt, host } = props;
	const html = formHtml(args);
	const questions = useQuestions(html);
	if (props.running === true && !result)
		return <Waiting startedAt={startedAt} />;
	const details = detailsRecord(result);
	const answers = answersOf(details);
	if (!answers || answers.length === 0) {
		if (!result) return null;
		const endedBy = askEndedBy(result);
		if (endedBy === "message")
			return <CutOff questions={questions ?? []} reply={host?.draftReply} />;
		if (endedBy) return <Note>{t("toolRender.ask.byMessageNote")}</Note>;
		if (result.isError) return <ErrorBlock text={resultTextOf(result)} />;
		return details?.timedOut === true ? (
			<Note tone="warn">{t("toolRender.ask.timedOutEmptyNote")}</Note>
		) : (
			<ResultText result={result} maxLines={10} />
		);
	}
	const notes = notesOf(details);
	const inPlace = answeredInPlace(questions, answers);
	const byName = new Map((questions ?? []).map((q) => [q.name, q]));
	const rows = inPlace
		? inPlace.map((q) => ({
				q,
				entry: answers.find((a) => a.name === q.name) ?? null,
			}))
		: answers.map((entry) => ({ q: byName.get(entry.name) ?? null, entry }));
	const receipts = rows.map(({ q, entry }) =>
		receiptOf(
			q,
			entry,
			notes.filter(
				(n) => n.name === entry?.name && n.question === entry.question,
			),
		),
	);
	const sheet = (
		<ol className="tv-ask-sheet">
			{rows.map(({ q, entry }, i) => {
				const { picked, said } = receipts[i] as AskReceipt;
				return (
					<li key={i} className="tv-ask-q">
						{inPlace && q?.lead && (
							<div className="tv-ask-lead">{askPlainText(q.lead)}</div>
						)}
						<span className="tv-ask-num">{i + 1}</span>
						<div className="tv-ask-qbody">
							<div className="tv-ask-qtext">
								{askPlainText(entry?.question ?? q?.question ?? "")}
								{inPlace && q?.kind === "multi" && (
									<span className="tv-ask-kind">
										{t("toolRender.ask.multi")}
									</span>
								)}
							</div>
							{q && q.options.length > 0 && (
								<ul className="tv-ask-opts">
									{q.options.map((opt) => (
										<OptionItem
											key={opt.at}
											opt={opt}
											kind={q.kind}
											on={picked.has(opt.at)}
											recommended={inPlace !== null && opt.preset}
										/>
									))}
								</ul>
							)}
							{said}
						</div>
					</li>
				);
			})}
		</ol>
	);
	return (
		<>
			{details?.timedOut === true && (
				<Note tone="warn">{t("toolRender.ask.timedOutNote")}</Note>
			)}
			{inPlace && html !== null && host?.askRecord
				? host.askRecord(html, {
						receipts: new Map(
							inPlace.map((q, i) => [q.name, receipts[i] as AskReceipt]),
						),
						fallback: sheet,
					})
				: sheet}
			<ResultImages result={result} />
		</>
	);
}

export const askRenderer: ToolRenderer = {
	Summary,
	Meta,
	Input,
	Result,
	outcome: ({ result }) => (askEndedBy(result) === "owner" ? "ok" : null),
};
