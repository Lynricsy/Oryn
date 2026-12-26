/**
 * 提问的回答里引用对话密钥：文字里写 `@s:<id>`，与主输入框发出的消息同一写法（`composer-tokens.ts` 的展开结果）。
 * Core 只在主人的消息里把它解析成密钥，提问的作答帧不解析，所以带引用的回答整份改写成一条消息发出（`askFormMessage`）。
 *
 * 消息算主人说的，里面的引用等于主人授权用这把密钥。题干、选项、预填内容是 agent 写的，其中的引用一律改成普通文字（`inert`），
 * 只有主人自己打的或用「插入密钥」放进来的才生效；协调者的提问在服务端同样处理（`internal/coord/questions.go` 的 quoteInert）。
 */
import type { TFunction } from "i18next";
import {
	type AskFormDoc,
	type AskFormField,
	type AskFormValues,
	askFormTitle,
	fieldPrompts,
	isFieldAnswered,
} from "./ask-form";

/** 与 Core 的引用写法一致（前面是行首、空白、引号、括号等，后面不接 id 字符）。 */
const REF_RE = /(^|[\s"'`(<=])@s:[a-z0-9][a-z0-9._-]{0,63}(?![a-z0-9._-])/;

/** 文字里的每个 `@s:<id>`，不看前后字符 */
const ID_RE = /@s:[a-z0-9][a-z0-9._-]{0,63}/g;

export function hasSecretRef(text: string): boolean {
	return REF_RE.test(text);
}

/** 整段就是一个引用：密码框里只有这样才不算明文。 */
export function isSecretRef(text: string): boolean {
	return /^@s:[a-z0-9][a-z0-9._-]{0,63}$/.test(text.trim());
}

/** 有密码框填的是明文：这时整份回答不能写成消息，否则明文会进对话记录。 */
export function hasPlainPassword(
	doc: AskFormDoc,
	values: AskFormValues,
): boolean {
	return doc.fields.some((f) => {
		if (f.kind !== "text" || f.type !== "password") return false;
		const text = values[f.name]?.text.trim() ?? "";
		return text !== "" && !isSecretRef(text);
	});
}

/** 在 `[start, end)` 处换入一个引用；与前后文字挨着时隔开一个空格，否则 Core 认不出来。 */
export function insertSecretRef(
	text: string,
	start: number,
	end: number,
	id: string,
): { text: string; caret: number } {
	const before = text.slice(0, start);
	const after = text.slice(end);
	const head = `${before}${before && !/[\s"'`(<=]$/.test(before) ? " " : ""}@s:${id}`;
	const gap = /^[a-z0-9._-]/.test(after) ? " " : "";
	return { text: head + gap + after, caret: head.length };
}

/** 不再是引用的同一段文字：`@` 后面隔开一个空格。别人写的文字要拼进主人的消息、放进主人的输入框时用。 */
export function inert(text: string): string {
	return text.replaceAll("@s:", "@ s:");
}

/** 主人写的文字；预填内容里本来就有、主人没有用按钮选过的引用改成普通文字（`off` 是改法）。 */
export function ownWords(
	{ text, secrets = [] }: { text: string; secrets?: string[] },
	prefill: string,
	off = inert,
): string {
	if (!prefill.includes("@s:")) return text;
	const given = new Set(prefill.match(ID_RE));
	return text.replace(ID_RE, (ref) =>
		given.has(ref) && !secrets.includes(ref.slice(3)) ? off(ref) : ref,
	);
}

/** 一题的答案：选中项的文字与自己写的，一行一个。单选只有选着「其他」时才算写的那段。 */
function answerLines(
	field: AskFormField,
	value: AskFormValues[string],
): string[] {
	const { selected, otherActive } = value;
	const written = ownWords(
		value,
		field.kind === "text" ? field.value : "",
	).trim();
	if (field.kind === "text") return written ? [written] : [];
	if (!field.multi && otherActive && written) return [written];
	const picked = field.options
		.filter((o) => selected.includes(o.value))
		.map((o) => inert(o.plainLabel));
	return field.multi && field.other && written ? [...picked, written] : picked;
}

/** 回答里有主人放进来的密钥引用时，整份回答写成的消息：题目与答案逐题对应；没有引用时为 undefined（照常走作答帧）。 */
export function askFormMessage(
	doc: AskFormDoc,
	values: AskFormValues,
	t: TFunction,
): string | undefined {
	const items = doc.fields.map((field) => {
		const value = values[field.name] ?? { text: "", selected: [] };
		return {
			prompt: inert(fieldPrompts(doc, field)[0] ?? field.name),
			lines: isFieldAnswered(field, value) ? answerLines(field, value) : [],
		};
	});
	if (!items.some(({ lines }) => lines.some(hasSecretRef))) return undefined;
	const text = items
		.map(
			({ prompt, lines }, i) =>
				// 箭头后的空格不能省：引用前面要有空白才认得出来
				`${items.length > 1 ? `${i + 1}. ` : ""}${prompt}\n→ ${lines.join("\n") || t("ui.secretAnswerNone")}`,
		)
		.join("\n\n");
	return t("ui.lostAsMessage", {
		title: inert(askFormTitle(doc)) || t("ui.formTitle"),
		text,
	});
}
