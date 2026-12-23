/**
 * 提问写到一半的回答：单条（input / editor / 只有一个问题的 ask）、分步与表单共用，按线程 + 请求 id 保存，
 * 切到别的线程再回来、刷新页面之后都能接着填。请求 id 由 Core 生成、不重复，草稿只会回到它自己的那条提问上。
 *
 * 提问在别处作答、被撤回或过期时草稿留着，由 `LostAnswers` 说明并让主人取回文字；自己的提交被服务端收下（`ask-send.ts`）、
 * 忽略或取回后清除。
 * 刷新后仍在靠 sessionStorage（只属于这个标签页，关掉标签页就没了，不上传）。涉及密码、密钥的见 {@link AskSecrecy}。
 */
import { useCallback, useEffect, useState } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useUnsaved } from "../lib/leave-page";

/**
 * - `secret`：要的就是密码或密钥。只在卡片里，不留草稿，离开前先确认；
 * - `memory`：题干提到密码或密钥，或拿不准，回答里可能带着。草稿只在内存里，不写 sessionStorage，刷新、关页面前由浏览器询问；
 * - `keep`：其余的照常保存。
 */
export type AskSecrecy = "secret" | "memory" | "keep";

/** 要的就是密码、密钥、验证码一类的内容 */
const SECRET_WORD = [
	"pass(?:word|wd|phrase|code)s?|secrets?|credentials?|token(?![a-z])",
	"(?:api|access|private|auth|ssh|rsa|pgp|gpg|signing|encryption|master|recovery|backup)[\\s_-]*keys?",
	"(?:api|access|auth|bearer)[\\s_-]*tokens?",
	"(?:verification|security|authenticat(?:ion|or)|auth|access|log-?in|sign-?in|sms|2fa|mfa|otp|backup|recovery|one[\\s_-]*time)[\\s_-]*codes?",
	"(?<![a-z])(?:t?otp|2fa|mfa|cvv2?|cvc2?)(?![a-z])",
	"mnemonics?|(?:seed|recovery|backup)[\\s_-]*(?:phrases?|words?)",
	"密码|密钥|口令|令牌|私钥|凭据|凭证|助记词|恢复短语",
	"(?:验证|校验|动态|恢复|备份|备用|安全|授权|访问|解锁|一次性|pin\\s*)码",
].join("|");
/** 拿不准的：多半敏感，也可能是普通的词。不写盘，但换页时留着 */
const SENSITIVE_WORD =
	"(?<![a-z])(?:pin|seed|ssn|iban)(?![a-z])|(?:card|account|passport|social[\\s_-]*security)[\\s_-]*(?:numbers?|no(?![a-z]))|(?:bank|credit|debit)[\\s_-]*cards?|卡号|银行卡|信用卡|银行账号|身份证|护照号|社保号";
const MENTIONS_SECRET = new RegExp(`${SECRET_WORD}|${SENSITIVE_WORD}`, "i");
const ASKS_FOR_SECRET = new RegExp(`(?:${SECRET_WORD})$`, "i");

/** 字段名里的 `cardNumber`、`OTPCode`、`cvv2Code` 拆成词，免得前后的字母挡住判断；`2FA` 不拆。 */
const words = (label: string) =>
	label
		.replace(/([a-z])([A-Z])/g, "$1 $2")
		.replace(/([A-Z\d])([A-Z][a-z])/g, "$1 $2");

/**
 * 按题干 / 字段名判断：以密码、密钥一类的词收尾（不计括号里的说明与标点）的当作就是要它；只是提到、或拿不准的当作可能带着。
 */
export function secrecyOf(...labels: readonly string[]): AskSecrecy {
	const texts = labels.map(words);
	const asks = texts.some((label) =>
		ASKS_FOR_SECRET.test(
			label
				.replace(/[(（[【][^)）\]】]*[)）\]】]/g, "")
				.replace(/[\s\p{P}]+$/u, ""),
		),
	);
	if (asks) return "secret";
	return texts.some((label) => MENTIONS_SECRET.test(label)) ? "memory" : "keep";
}

/** 题干看不出来、但选项里提到密码一类的词：回答可能带着，不写盘；选项只是列举，不当作就是要它。 */
export function withOptions(
	secrecy: AskSecrecy,
	options: readonly string[],
): AskSecrecy {
	return secrecy === "keep" && secrecyOf(...options) !== "keep"
		? "memory"
		: secrecy;
}

/** 提问里的一题（ask 的题目、表单的字段；input / editor 只有一题）。 */
export interface AskField {
	id: string;
	/** 在提问里的次序 */
	index: number;
	/** 题干，取回多题的回答时标在各自的文字前面；只有一题时为空 */
	label: string;
	/** 提问自带的预填内容 */
	from: string;
	secrecy: AskSecrecy;
}

export interface AskAnswer {
	/** 自己写的文字 */
	text: string;
	/** 选中的选项 */
	selected: string[];
	/** 表单单选组：当前选的是「其他」 */
	otherActive?: boolean;
}

export type AskDraftAnswer = AskField & AskAnswer;

export interface AskDraft {
	reqId: string;
	/** 提问的标题，提问没了之后用来说明是哪一条 */
	title: string;
	/** 动过的题，按次序 */
	answers: readonly AskDraftAnswer[];
	/** 分步提问的当前步 */
	step: number;
	/** 分步提问：从汇总页点进来修改 */
	editing: boolean;
	/** 提交过、还没确认收下：那次作答的幂等键。`edited`：之后又改过内容 */
	sent?: { key: string; edited?: boolean };
}

type Drafts = Readonly<Record<string, readonly AskDraft[]>>;

const STORAGE_KEY = "oryn.askDrafts";
const NONE: readonly AskDraft[] = [];
const NO_ANSWERS: readonly AskDraftAnswer[] = [];

const isObject = (v: unknown): v is Record<string, unknown> =>
	typeof v === "object" && v !== null && !Array.isArray(v);

function isAnswer(v: unknown): v is AskDraftAnswer {
	return (
		isObject(v) &&
		typeof v.id === "string" &&
		typeof v.index === "number" &&
		typeof v.label === "string" &&
		typeof v.from === "string" &&
		v.secrecy === "keep" &&
		typeof v.text === "string" &&
		Array.isArray(v.selected) &&
		v.selected.every((s) => typeof s === "string")
	);
}

function isDraft(v: unknown): v is AskDraft {
	return (
		isObject(v) &&
		typeof v.reqId === "string" &&
		typeof v.title === "string" &&
		typeof v.step === "number" &&
		typeof v.editing === "boolean" &&
		(v.sent === undefined ||
			(isObject(v.sent) && typeof v.sent.key === "string")) &&
		Array.isArray(v.answers) &&
		v.answers.every(isAnswer)
	);
}

/** 读回上次的草稿；形状不对的（旧版本写的、被改过的）丢弃。 */
function load(): Drafts {
	try {
		const raw: unknown = JSON.parse(
			globalThis.sessionStorage?.getItem(STORAGE_KEY) ?? "{}",
		);
		if (!isObject(raw)) return {};
		return Object.fromEntries(
			Object.entries(raw).map(([threadId, list]) => [
				threadId,
				// 判断规则变严之后，以前存下的也按现在的规则筛一遍
				(Array.isArray(list) ? list.filter(isDraft) : []).map((d) => ({
					...d,
					answers: d.answers.filter(
						(a) => secrecyOf(d.title, a.label, a.id) === "keep",
					),
				})),
			]),
		);
	} catch {
		return {};
	}
}

function persist(drafts: Drafts): void {
	const kept: Record<string, AskDraft[]> = {};
	for (const [threadId, list] of Object.entries(drafts)) {
		const safe = list
			.map((d) => ({
				...d,
				answers: d.answers.filter((a) => a.secrecy === "keep"),
			}))
			.filter((d) => d.answers.length > 0 || d.step > 0);
		if (safe.length > 0) kept[threadId] = safe;
	}
	try {
		if (Object.keys(kept).length === 0)
			globalThis.sessionStorage?.removeItem(STORAGE_KEY);
		else globalThis.sessionStorage?.setItem(STORAGE_KEY, JSON.stringify(kept));
	} catch {
		// 隐私模式 / 配额满时只留在内存里
	}
}

const store = createStore<Drafts>(load);
store.subscribe(persist);

function onBeforeUnload(e: BeforeUnloadEvent): void {
	e.preventDefault();
}
const isWritten = (a: AskDraftAnswer) =>
	(a.text.trim() !== "" && a.text !== a.from) || a.selected.length > 0;
// 只在内存里的回答，刷新或关掉页面就没了：由浏览器先问一句（换页不丢，不问）
store.subscribe((drafts) => {
	const held = Object.values(drafts).some((list) =>
		list.some((d) =>
			d.answers.some((a) => a.secrecy === "memory" && isWritten(a)),
		),
	);
	if (held) window.addEventListener("beforeunload", onBeforeUnload);
	else window.removeEventListener("beforeunload", onBeforeUnload);
});

export function useAskDrafts(threadId: string): readonly AskDraft[] {
	return useStore(store, (s) => s[threadId] ?? NONE);
}

export function dropAskDraft(threadId: string, reqId: string): void {
	const list = store.getState()[threadId];
	if (list?.some((d) => d.reqId === reqId))
		store.setState({ [threadId]: list.filter((d) => d.reqId !== reqId) });
}

/** 记下（或去掉）「提交过、还没确认收下」；没有草稿的提问（只点了选项按钮）不用记。 */
export function markAskSent(
	threadId: string,
	reqId: string,
	sent: AskDraft["sent"],
): void {
	const list = store.getState()[threadId];
	if (list?.some((d) => d.reqId === reqId))
		store.setState({
			[threadId]: list.map((d) => (d.reqId === reqId ? { ...d, sent } : d)),
		});
}

/** Space 协调者的提问卡（`OwnerQuestions`）也用这里存草稿；待答清单另有接口，去向由它自己说明。 */
export function isOwnerQuestion(reqId: string): boolean {
	return reqId.startsWith("oqs_");
}

/** 会话结束时调用，见 `ask-session.ts`。 */
export function clearAskDrafts(): void {
	store.setState({}, true);
}

/** 写过的内容里有敏感的：取回时只能复制或丢弃，放进输入框会明文同步到服务端。 */
export function holdsSensitive(draft: AskDraft): boolean {
	return draft.answers.some((a) => a.secrecy !== "keep" && isWritten(a));
}

/** 自己写过、没有提交的文字；没改过的预填内容与只勾了选项的不算。 */
export function writtenText(draft: AskDraft): string {
	return draft.answers
		.filter((a) => a.text.trim() !== "" && a.text !== a.from)
		.map((a) => (a.label ? `${a.label}\n${a.text}` : a.text))
		.join("\n\n");
}

function put(
	answers: readonly AskDraftAnswer[],
	next: AskDraftAnswer,
): readonly AskDraftAnswer[] {
	return [...answers.filter((a) => a.id !== next.id), next].sort(
		(a, b) => a.index - b.index,
	);
}

export interface AskDraftControl {
	/** 动过的题；没动过的不在里面 */
	answers: readonly AskDraftAnswer[];
	step: number;
	editing: boolean;
	write: (field: AskField, answer: AskAnswer) => void;
	goTo: (step: number, editing: boolean) => void;
}

/** 一条提问的草稿。`secret` 的题只在组件里，写了内容就登记为没保存（`useUnsaved`）。 */
export function useAskDraft(
	threadId: string,
	{ reqId, title }: { reqId: string; title: string },
): AskDraftControl {
	const saved = useAskDrafts(threadId).find((d) => d.reqId === reqId);
	const [secrets, setSecrets] = useState(NO_ANSWERS);
	const holding = secrets.some(isWritten);
	useUnsaved(holding);
	useEffect(() => {
		if (!holding) return;
		const ask = (e: BeforeUnloadEvent) => e.preventDefault();
		window.addEventListener("beforeunload", ask);
		return () => window.removeEventListener("beforeunload", ask);
	}, [holding]);
	const update = useCallback(
		(change: (draft: AskDraft) => Partial<AskDraft>) => {
			const list = store.getState()[threadId] ?? NONE;
			const draft = list.find((d) => d.reqId === reqId) ?? {
				reqId,
				title,
				answers: NO_ANSWERS,
				step: 0,
				editing: false,
			};
			store.setState({
				[threadId]: [
					...list.filter((d) => d.reqId !== reqId),
					{ ...draft, title, ...change(draft) },
				],
			});
		},
		[threadId, reqId, title],
	);
	const write = useCallback(
		(field: AskField, answer: AskAnswer) => {
			const next = { ...field, ...answer };
			if (field.secrecy === "secret") setSecrets((prev) => put(prev, next));
			else
				update((d) => ({
					answers: put(d.answers, next),
					...(d.sent ? { sent: { ...d.sent, edited: true } } : {}),
				}));
		},
		[update],
	);
	const goTo = useCallback(
		(step: number, editing: boolean) => update(() => ({ step, editing })),
		[update],
	);
	const kept = saved?.answers ?? NO_ANSWERS;
	return {
		answers: secrets.length > 0 ? [...kept, ...secrets] : kept,
		step: saved?.step ?? 0,
		editing: saved?.editing ?? false,
		write,
		goTo,
	};
}
