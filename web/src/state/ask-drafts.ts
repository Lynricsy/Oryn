/**
 * 提问写到一半的回答：单条（input / editor / 只有一个问题的 ask）、分步、表单与 Space 提问共用，按线程 + 请求 id 保存，
 * 切到别的线程再回来、旋转、没送达、重连之后都能接着填。请求 id 由 Core 生成、不重复，草稿只会回到它自己的那条提问上。
 *
 * 回答里可能有密码、验证码，内容本身又分不出来，所以一律只留在内存里：不写任何本机存储，也不进会同步到服务端的输入框。
 * 刷新、关页面前由浏览器询问，会话结束即清。提问在别处作答、被撤回或过期时草稿留着，由 `LostAnswers` 说明并让主人复制或丢弃；
 * 自己的提交被服务端收下（`ask-send.ts`）、忽略或取回后清除。
 *
 * 写进 sessionStorage 的只有「交过、还没确认收下」的提问编号与幂等键：刷新后据此说明那次提交有没有收下。
 */
import { useCallback } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { inert, ownWords } from "../lib/ask-secret";
import { holdsOnUnload } from "../lib/leave-page";

/** 提问里的一题（ask 的题目、表单的字段；input / editor 只有一题）。 */
export interface AskField {
	id: string;
	/** 在提问里的次序 */
	index: number;
	/** 题干，取回多题的回答时标在各自的文字前面；只有一题时为空 */
	label: string;
	/** 提问自带的预填内容 */
	from: string;
	/** 提问标明要的是密码：取回时先遮住 */
	secret: boolean;
}

export interface AskAnswer {
	/** 自己写的文字 */
	text: string;
	/** 选中的选项 */
	selected: string[];
	/** 表单单选组：当前选的是「其他」 */
	otherActive?: boolean;
	/** 主人用「插入密钥」放进来的密钥 id：和预填内容里 agent 写的引用区分开 */
	secrets?: string[];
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
	/**
	 * 最近一次提交的幂等键。`edited`：之后又改过内容；`received`：那次提交已收下，留着草稿是因为改过的部分没有交上去；
	 * `stored`：服务端已存下、等着送（`held-answers.ts`），关掉页面也不会丢。
	 */
	sent?: {
		key: string;
		edited?: boolean;
		received?: boolean;
		stored?: boolean;
	};
	/** 刷新后只剩那次提交的键，写的内容没有了 */
	restored?: boolean;
}

type Drafts = Readonly<Record<string, readonly AskDraft[]>>;

/** 形如 `{线程: {请求 id: 幂等键}}` */
const SENT_KEY = "oryn.askSent";
/** 以前的版本把回答写在这里 */
const OLD_KEY = "oryn.askDrafts";
const NONE: readonly AskDraft[] = [];
const NO_ANSWERS: readonly AskDraftAnswer[] = [];

const isObject = (v: unknown): v is Record<string, unknown> =>
	typeof v === "object" && v !== null && !Array.isArray(v);

/** 读回刷新前交过、没确认收下的提交；形状不对的丢弃。顺带删掉以前的版本写下的回答。 */
function load(): Drafts {
	try {
		globalThis.sessionStorage?.removeItem(OLD_KEY);
		const raw: unknown = JSON.parse(
			globalThis.sessionStorage?.getItem(SENT_KEY) ?? "{}",
		);
		if (!isObject(raw)) return {};
		return Object.fromEntries(
			Object.entries(raw).map(([threadId, sent]) => [
				threadId,
				Object.entries(isObject(sent) ? sent : {}).flatMap(([reqId, key]) =>
					typeof key === "string"
						? [
								{
									reqId,
									title: "",
									answers: NO_ANSWERS,
									step: 0,
									editing: false,
									sent: { key },
									restored: true,
								},
							]
						: [],
				),
			]),
		);
	} catch {
		return {};
	}
}

/** 只写提问编号与幂等键，不写回答、标题，也不写由它们算出的任何东西。 */
function persist(drafts: Drafts): void {
	const sent: Record<string, Record<string, string>> = {};
	for (const [threadId, list] of Object.entries(drafts))
		for (const d of list)
			if (d.sent && !d.sent.received) {
				sent[threadId] ??= {};
				sent[threadId][d.reqId] = d.sent.key;
			}
	const text = Object.keys(sent).length > 0 ? JSON.stringify(sent) : null;
	try {
		if (text === globalThis.sessionStorage?.getItem(SENT_KEY)) return;
		if (text === null) globalThis.sessionStorage?.removeItem(SENT_KEY);
		else globalThis.sessionStorage?.setItem(SENT_KEY, text);
	} catch {
		// 隐私模式 / 配额满：刷新后说明不了那次提交，别的不受影响
	}
}

const store = createStore<Drafts>(load);
store.subscribe(persist);

function onBeforeUnload(e: BeforeUnloadEvent): void {
	e.preventDefault();
}
const isWritten = (a: AskDraftAnswer) =>
	(a.text.trim() !== "" && a.text !== a.from) || a.selected.length > 0;
// 刷新或关掉页面就没了：由浏览器先问一句（换页不丢，不问）
let held = false;
store.subscribe((drafts) => {
	held = Object.values(drafts).some((list) =>
		list.some(
			(d) => d.answers.some(isWritten) && !(d.sent?.stored && !d.sent.edited),
		),
	);
	if (held) window.addEventListener("beforeunload", onBeforeUnload);
	else window.removeEventListener("beforeunload", onBeforeUnload);
});
holdsOnUnload(() => held);

export function useAskDrafts(threadId: string): readonly AskDraft[] {
	return useStore(store, (s) => s[threadId] ?? NONE);
}

export function dropAskDraft(threadId: string, reqId: string): void {
	const list = store.getState()[threadId];
	if (list?.some((d) => d.reqId === reqId))
		store.setState({ [threadId]: list.filter((d) => d.reqId !== reqId) });
}

/** 写着的那份，没有时为 undefined。 */
export function askDraftOf(
	threadId: string,
	reqId: string,
): AskDraft | undefined {
	return store.getState()[threadId]?.find((d) => d.reqId === reqId);
}

/** 提交过、没确认收下的那次。 */
export function askSentOf(threadId: string, reqId: string): AskDraft["sent"] {
	return store.getState()[threadId]?.find((d) => d.reqId === reqId)?.sent;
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

/** 服务端收下了用 `key` 提交的那份：只删那一份，之后又改过的留着。 */
export function settleAskDraft(
	threadId: string,
	reqId: string,
	key: string,
): void {
	const sent = askSentOf(threadId, reqId);
	if (sent?.key !== key) return;
	if (sent.edited) markAskSent(threadId, reqId, { ...sent, received: true });
	else dropAskDraft(threadId, reqId);
}

/** Space 协调者的提问卡（`OwnerQuestions`）也用这里存草稿；待答清单另有接口，去向由它自己说明。 */
export function isOwnerQuestion(reqId: string): boolean {
	return reqId.startsWith("oqs_");
}

/** 会话结束时调用，见 `ask-session.ts`。 */
export function clearAskDrafts(): void {
	store.setState({}, true);
}

/** 自己写过、没有提交的文字；没改过的预填内容与只勾了选项的不算。`masked`：要密码的题遮住内容，用来显示。 */
export function writtenText(
	draft: AskDraft,
	{ masked = false }: { masked?: boolean } = {},
): string {
	return draft.answers
		.filter((a) => a.text.trim() !== "" && a.text !== a.from)
		.map((a) => {
			const text = masked && a.secret ? "••••••••" : a.text;
			return a.label ? `${a.label}\n${text}` : text;
		})
		.join("\n\n");
}

/**
 * 提交的回答：选中的与写下的，多题时各带题干（与标题相同的不重复）。`masked` 同 `writtenText`。
 * 会作为主人的消息再发：题干、选项、预填内容是 agent 写的，其中的密钥引用改成普通文字（见 `lib/ask-secret.ts`）。
 */
export function answeredText(
	draft: AskDraft,
	{ masked = false }: { masked?: boolean } = {},
): string {
	return draft.answers
		.flatMap((a) => {
			const text =
				masked && a.secret && a.text ? "••••••••" : ownWords(a, a.from);
			const answer = [...a.selected.map(inert), text]
				.filter((x) => x.trim())
				.join("\n");
			if (!answer) return [];
			return [
				a.label && a.label !== draft.title
					? `${inert(a.label)}\n${answer}`
					: answer,
			];
		})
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
	/** 同 `write`，返回撤回：只放回这一题，而且之后没再改过它才放回 */
	pick: (field: AskField, answer: AskAnswer) => () => void;
	goTo: (step: number, editing: boolean) => void;
}

/** 一条提问的草稿。 */
export function useAskDraft(
	threadId: string,
	{ reqId, title }: { reqId: string; title: string },
): AskDraftControl {
	const saved = useAskDrafts(threadId).find((d) => d.reqId === reqId);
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
		(field: AskField, answer: AskAnswer) =>
			update((d) => ({
				answers: put(d.answers, { ...field, ...answer }),
				...(d.sent ? { sent: { ...d.sent, edited: true } } : {}),
			})),
		[update],
	);
	const pick = useCallback(
		(field: AskField, answer: AskAnswer) => {
			const find = () =>
				store
					.getState()
					[threadId]?.find((d) => d.reqId === reqId)
					?.answers.find((a) => a.id === field.id);
			const before = find();
			write(field, answer);
			const written = find();
			return () => {
				if (!written || find() !== written) return;
				update((d) => ({
					answers: before
						? put(d.answers, before)
						: d.answers.filter((a) => a !== written),
				}));
			};
		},
		[threadId, reqId, write, update],
	);
	const goTo = useCallback(
		(step: number, editing: boolean) => update(() => ({ step, editing })),
		[update],
	);
	return {
		answers: saved?.answers ?? NO_ANSWERS,
		step: saved?.step ?? 0,
		editing: saved?.editing ?? false,
		write,
		pick,
		goTo,
	};
}
