/**
 * 用数字键回答提问：提问卡登记「当前这一题怎么选、怎么确认」，空着的输入框、对话正文与页面空白处按键时来这里取。
 *
 * - 只登记提问卡（`ask` / `askDialog` / `form` 与 Space 协调者的提问）。`select`、`confirm` 与守门人卡一点就生效，
 *   工具审批走的正是它们，所以从不登记：按键不会替主人批准任何动作。
 * - 选中不等于回答：回车才确认，而且要先用数字键选过（表单里推荐项一开始就勾着，光按回车不算主人答过）。
 * - 右侧栏里别的线程的卡（外层标了 `data-ask-local`）也不登记：页面空白处与输入框里的按键只归主对话那张，
 *   它要焦点进到卡里才按键作答，由卡片自己处理。
 * - 卡片刚出现的 {@link GUARD_MS} 内不接：主人可能正打着字。
 * - 空输入框里的数字先当作选择；{@link STREAK_MS} 内接着打别的字，就撤回选择、把数字补回输入框（「10 分钟」不丢字）。
 */
import {
	type KeyboardEvent as ReactKeyboardEvent,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
} from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { isImeKeyEvent } from "../lib/ime";
import { hasOpenLayer } from "../lib/modal";
import { useCoarsePointer } from "../lib/viewport";
import { useAskSend } from "./ask-send";

const GUARD_MS = 450;
const STREAK_MS = 1500;

export interface AskKeyCard {
	/** 当前这一题的标识；`null` = 各题都过了一遍，只等确认 */
	question: string | null;
	/** 当前这一题有能按数字选的选项 */
	digits: boolean;
	/** 选（多选时切换）第 `n` 个选项，返回撤回这次选择的函数；没有这一项时不动、返回 null */
	pick(n: number): (() => void) | null;
	/** 确认当前这一题：进下一题，或提交 */
	confirm(): void;
}

interface Live {
	reqId: string;
	digits: boolean;
	/** 卡片出现的时刻 */
	since: number;
	card: RefObject<AskKeyCard>;
	root: RefObject<HTMLElement | null>;
	/** 用数字键选过的那一题，回车才算确认它；换到下一题要重新选 */
	engaged: string | null;
	/** 刚把数字当作文字补回了输入框 */
	typed: boolean;
}

const store = createStore<Record<string, Live | undefined>>(() => ({}));

function patchLive(threadId: string, patch: Partial<Live>): void {
	const live = store.getState()[threadId];
	if (live) store.setState({ [threadId]: { ...live, ...patch } });
}

/** 现在能接按键的卡；刚出现的、往上翻时折起来看不见的（`useLineDock`）不算。 */
function readyCard(threadId: string): Live | null {
	const live = store.getState()[threadId];
	if (!live || performance.now() - live.since < GUARD_MS) return null;
	return live.root.current?.closest(
		'[data-dock="folded"], [data-cards="folded"]',
	)
		? null
		: live;
}

/** 选第 `n` 项；`null` = 没有接住，按键照常处理。 */
export function pickAskOption(
	threadId: string,
	n: number,
): (() => void) | null {
	const live = readyCard(threadId);
	const undo = live?.digits ? live.card.current.pick(n) : null;
	if (undo && live) {
		patchLive(threadId, { engaged: live.card.current.question, typed: false });
		// 选项多时它可能滚在外面
		live.root.current
			?.querySelector(`[data-ask-digit="${n}"]`)
			?.closest("label")
			?.scrollIntoView?.({ block: "nearest" });
	}
	return undo;
}

/** 当前这一题用数字键选过；都过了一遍之后，选过任一题就行。 */
function engagedCard(threadId: string): Live | null {
	const live = readyCard(threadId);
	if (!live || live.engaged === null) return null;
	const { question } = live.card.current;
	return question === null || question === live.engaged ? live : null;
}

/** 回车确认；没有用数字键选过时不接。 */
function confirmAsk(threadId: string): boolean {
	const live = engagedCard(threadId);
	if (!live) return false;
	live.card.current.confirm();
	return true;
}

const plain = (e: {
	ctrlKey: boolean;
	metaKey: boolean;
	altKey: boolean;
	shiftKey: boolean;
}) => !(e.ctrlKey || e.metaKey || e.altKey || e.shiftKey);

/** 只在焦点进到卡里时才按键作答的卡。 */
const isLocal = (root: RefObject<HTMLElement | null>) =>
	root.current?.closest("[data-ask-local]") != null;

const EDITABLE =
	'input, textarea, select, [contenteditable]:not([contenteditable="false"]), [role="application"], iframe';
/** 回车在这些元素上有自己的意思 */
const PRESSABLE =
	'button, a[href], summary, [role="button"], [role="menuitem"]';

/** 焦点在对话正文或页面空白处（转录的滚动容器带 `data-ask-keys`）。 */
function readingFocus(): boolean {
	const el = document.activeElement;
	return (
		el === null ||
		el === document.body ||
		(el.closest("[data-ask-keys]") !== null && !el.closest(EDITABLE))
	);
}

/**
 * 登记一张提问卡。`root` 是卡片里的任一元素，用来判断卡片是否看得见。提交途中、`enabled` 为假时不接按键。
 * 返回值：刚把数字当作文字补回了输入框。
 */
export function useAskKeyCard(
	threadId: string,
	reqId: string,
	root: RefObject<HTMLElement | null>,
	card: AskKeyCard,
	enabled = true,
): boolean {
	const latest = useRef(card);
	latest.current = card;
	const send = useAskSend(threadId, reqId);
	const on = enabled && !(send !== undefined && send.error === undefined);
	const { digits } = card;
	const since = useRef({ reqId: "", at: 0 });
	useLayoutEffect(() => {
		if (!on || isLocal(root)) return;
		if (since.current.reqId !== reqId)
			since.current = { reqId, at: performance.now() };
		store.setState({
			[threadId]: {
				reqId,
				digits: false,
				since: since.current.at,
				card: latest,
				root,
				engaged: null,
				typed: false,
			},
		});
		return () => {
			if (store.getState()[threadId]?.card === latest)
				store.setState({ [threadId]: undefined });
		};
	}, [threadId, reqId, on, root]);
	useLayoutEffect(() => {
		if (on && !isLocal(root)) patchLive(threadId, { digits });
	}, [threadId, on, digits, root]);
	const coarse = useCoarsePointer();
	useEffect(() => {
		if (!on || coarse || isLocal(root)) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.defaultPrevented || !plain(e) || isImeKeyEvent(e)) return;
			const digit = /^[1-9]$/.test(e.key);
			if (!digit && e.key !== "Enter") return;
			const el = root.current;
			if (
				!el ||
				el.closest("[inert], [data-rewind-ui]") ||
				!readingFocus() ||
				hasOpenLayer(el)
			)
				return;
			if (!digit && document.activeElement?.closest(PRESSABLE)) return;
			const taken = digit
				? e.repeat || pickAskOption(threadId, Number(e.key)) !== null
				: e.repeat || confirmAsk(threadId);
			if (taken && readyCard(threadId)) e.preventDefault();
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [threadId, on, root, coarse]);
	return useStore(store, (s) => s[threadId]?.typed === true);
}

/** 连着按下的数字，与它们选的是哪张卡的哪一题。 */
interface Streak {
	text: string;
	at: number;
	undo: readonly (() => void)[];
	card: Live["card"] | undefined;
	since: number | undefined;
	question: string | null | undefined;
}

/** 现在这一题还是连着按数字时的那一题。 */
function sameQuestion(threadId: string, streak: Streak): boolean {
	const live = store.getState()[threadId];
	return (
		live !== undefined &&
		live.card === streak.card &&
		live.since === streak.since &&
		live.card.current.question === streak.question
	);
}

/** 全角数字按半角认。 */
const halfWidth = (s: string) =>
	s.replace(/[０-９]/g, (c) => String.fromCharCode(c.charCodeAt(0) - 0xfee0));

/**
 * 输入框一侧。`enabled`：桌面、输入框没放大、没有别的询问开着；`isEmpty`：没有草稿、附件与引用；
 * `write`：把整段文字放进输入框并把光标放到末尾。
 */
export function useAskDigits({
	threadId,
	inputRef,
	enabled,
	isEmpty,
	write,
}: {
	threadId: string;
	inputRef: RefObject<HTMLTextAreaElement | null>;
	enabled: boolean;
	isEmpty: () => boolean;
	write: (text: string) => void;
}): {
	/** 现在按数字就是选答案 */
	ready: boolean;
	onKeyDown: (e: ReactKeyboardEvent<HTMLTextAreaElement>) => boolean;
} {
	const props = useRef({ isEmpty, write });
	props.current = { isEmpty, write };
	/** 连着按下的数字：之后发现是在打字，就撤回 `undo`、把 `text` 补回去。只算同一张卡的同一题 */
	const run = useRef<Streak | null>(null);
	/** 组字结束后补在前面的数字 */
	const head = useRef("");
	const repeat = useRef(false);

	useEffect(() => {
		const el = inputRef.current;
		if (!el || !enabled) return;
		let composing = false;
		const recent = () =>
			run.current && performance.now() - run.current.at < STREAK_MS
				? run.current
				: null;
		/** 不是在选，是在打字 */
		const giveBack = (streak: Streak) => {
			run.current = null;
			// 卡片已经换了：文字照样补回，别动现在这张
			if (!sameQuestion(threadId, streak)) return;
			for (const undo of streak.undo.toReversed()) undo();
			patchLive(threadId, { engaged: null, typed: true });
		};
		const onBeforeInput = (e: InputEvent) => {
			if (composing || e.isComposing) return;
			if (el.value !== "" || !props.current.isEmpty()) return;
			const streak = recent();
			if (e.inputType === "insertLineBreak") {
				if (!streak) return;
				e.preventDefault();
				giveBack(streak);
				props.current.write(`${streak.text}\n`);
				return;
			}
			if (e.inputType !== "insertText" || !e.data) return;
			const key = halfWidth(e.data);
			if (/^[1-9]$/.test(key)) {
				if (repeat.current && readyCard(threadId)?.digits) {
					e.preventDefault();
					return;
				}
				const undo = pickAskOption(threadId, Number(key));
				if (undo) {
					e.preventDefault();
					const live = store.getState()[threadId];
					const same = streak && sameQuestion(threadId, streak);
					run.current = {
						text: (same ? streak.text : "") + e.data,
						at: performance.now(),
						undo: [...(same ? streak.undo : []), undo],
						card: live?.card,
						since: live?.since,
						question: live?.card.current.question,
					};
					return;
				}
			}
			if (!streak) return;
			e.preventDefault();
			giveBack(streak);
			props.current.write(streak.text + e.data);
		};
		// 贴进来的内容接在数字后面：先把数字放回输入框，粘贴照常往下走
		const onPaste = () => {
			const streak = recent();
			if (!streak || el.value !== "" || !props.current.isEmpty()) return;
			giveBack(streak);
			props.current.write(streak.text);
		};
		const onStart = () => {
			composing = true;
			const streak = recent();
			if (!streak) return;
			head.current = streak.text;
			giveBack(streak);
		};
		const onEnd = () => {
			composing = false;
			// 组字的最后一次写入可能在 compositionend 之后才到；组字途中改输入框的值会打断输入法
			setTimeout(() => {
				if (!head.current || composing) return;
				const text = head.current + el.value;
				head.current = "";
				props.current.write(text);
			});
		};
		el.addEventListener("beforeinput", onBeforeInput);
		// 离开输入框（去点了提交、别的题）：刚才那几个数字就是在选，不再补回
		const onLeave = () => {
			run.current = null;
		};
		el.addEventListener("blur", onLeave);
		el.addEventListener("paste", onPaste);
		el.addEventListener("compositionstart", onStart);
		el.addEventListener("compositionend", onEnd);
		return () => {
			el.removeEventListener("beforeinput", onBeforeInput);
			el.removeEventListener("blur", onLeave);
			el.removeEventListener("paste", onPaste);
			el.removeEventListener("compositionstart", onStart);
			el.removeEventListener("compositionend", onEnd);
		};
	}, [threadId, inputRef, enabled]);

	const digits = useStore(store, (s) => s[threadId]?.digits === true);
	const onKeyDown = useCallback(
		(e: ReactKeyboardEvent<HTMLTextAreaElement>) => {
			repeat.current = e.repeat;
			if (e.key !== "Enter" || !plain(e) || !enabled) return false;
			if (e.currentTarget.value !== "" || !props.current.isEmpty())
				return false;
			if (!engagedCard(threadId)) return false;
			e.preventDefault();
			run.current = null;
			if (!e.repeat) confirmAsk(threadId);
			return true;
		},
		[threadId, enabled],
	);
	return { ready: enabled && digits, onKeyDown };
}
