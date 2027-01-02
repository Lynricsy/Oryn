/**
 * 「现在换页会不会打断主人、丢掉没保存的内容」（T48 助手请求打开对象时用）。
 * 默认不安全：只有明确列出的页面、没有弹层、焦点不在输入处、没有改动过的内容时才可以自动换页，新增页面不登记就不会自动跳。
 * 判断只看 DOM 的通用特征（角色、可编辑元素、`data-*` 标记），不认具体组件：
 * - `data-draft-kept`：不必再按元素判断——内容存在页面之外（输入框草稿）、此刻与已保存的一致，或表单已用 `useUnsaved` 登记；
 * - `data-unsaved`：没有可编辑元素可看、换页就丢的状态（上传中的附件写 `upload`）；
 * - `data-leave-free`：此刻里面没有会丢的内容的模态层（命令面板、快答浮层、没改过的编辑对话框），换页不用问。
 * 搜索框里的字不算内容；写请求成功后，已经随请求存下的字也不再算没保存。
 * 刷新、关页面用另一套判断（{@link losesOnUnload}）：只留在内存里的草稿此时也会丢，选项与单个短字段不算。
 * 要手动保存的整页表单都用 `useUnsaved` 登记自己有没有改动，页内链接与后退据此拦下（`components/layout/LeaveGuard.tsx`）。
 */
import type { TFunction } from "i18next";
import type { Middleware } from "openapi-fetch";
import { useLayoutEffect } from "react";
import { flushSync } from "react-dom";
import { matchPath } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { api } from "../api/client";
import { isTypingTarget } from "../components/artifacts/canvas/keys";
import { confirmAction } from "./confirm";
import { hasOpenLayer } from "./modal";

/** 可以自动离开的页面：对话与列表。带表单、编辑器或 iframe 的页面（设置、首页、artifact 等）不在内。 */
const SAFE_PAGES = [
	"/t/:threadId",
	"/t/:threadId/agent/:subagentId",
	"/assistant/b/:botId",
	"/assistant/b/:botId/t/:threadId",
	"/assistant/b/:botId/t/:threadId/agent/:subagentId",
	"/projects",
	"/projects/:projectId/threads",
	"/projects/:projectId/commits",
	"/projects/:projectId/commits/:sha",
	"/projects/:projectId/branches",
	"/projects/:projectId/tags",
	"/inbox",
	"/artifacts",
	"/artifacts/trash",
	"/automations",
	"/boxes",
	"/providers",
	"/stats/:tab",
];

/** 主人改动过的可编辑元素，以及获得过焦点的 iframe（看不到里面有没有内容，当作有）；值是最近一次改动的时刻。 */
const edited = new Map<Element, number>();
/** 各文本元素上次改动后的内容 */
const lastText = new WeakMap<Element, string>();
/** 改动之前（获得焦点时、或上次保存成功时）的内容：改回原样就不算改过 */
const original = new WeakMap<Element, string>();
/** 正在处理 change 事件的勾选与下拉：这时发出的写请求就是它触发的自动保存 */
const changing = new Set<Element>();

/** 不会因换页丢内容的输入处。 */
const KEPT =
	'[data-draft-kept], [data-leave-free], input[type="search"], [role="searchbox"], [role="combobox"]';

function stringsIn(value: unknown, out: Set<string>): void {
	if (typeof value === "string") out.add(value.trim());
	else if (typeof value === "number") out.add(String(value));
	else if (value && typeof value === "object")
		for (const v of Object.values(value)) stringsIn(v, out);
}

/** 元素里可与请求体比对的文字；勾选与下拉没有。 */
function textOf(el: Element): string | null {
	if (el instanceof HTMLSelectElement || el instanceof HTMLIFrameElement)
		return null;
	if (el instanceof HTMLInputElement)
		return el.type === "checkbox" || el.type === "radio" ? null : el.value;
	return el instanceof HTMLTextAreaElement ? el.value : el.textContent;
}

interface Write {
	at: number;
	body: unknown;
	/** 触发它的勾选或下拉 */
	from: Element[];
}

/** 写请求成功：发出之前改动的内容里，已经随它存下的不再算没保存。 */
function forgetSaved({ at: sentAt, body, from }: Write): void {
	const sent = new Set<string>();
	stringsIn(body, sent);
	for (const [el, at] of edited) {
		if (at > sentAt) continue;
		const text = textOf(el);
		if (text === null ? from.includes(el) : sent.has(text.trim())) {
			edited.delete(el);
			if (text !== null) original.set(el, text);
		}
	}
}

const writes = new Map<string, Write>();
const trackSaves: Middleware = {
	async onRequest({ id, request }) {
		if (request.method === "GET") return;
		if (!request.headers.get("Content-Type")?.includes("application/json"))
			return;
		const at = performance.now();
		const from = [...changing];
		const body: unknown = await request
			.clone()
			.json()
			.catch(() => undefined);
		writes.set(id, { at, body, from });
	},
	onResponse({ id, response }) {
		const write = writes.get(id);
		writes.delete(id);
		if (write && response.ok) forgetSaved(write);
	},
	onError({ id }) {
		writes.delete(id);
	},
};

/**
 * 离开前先让正在写的单行输入框失焦：失焦才保存的（名字、上限、时间……）就此存下。点链接时浏览器自己会失焦，
 * 后退与壳的跳转不会。
 */
export function commitFocusedField(): void {
	const el = document.activeElement;
	// 失焦引起的状态变化要当场生效：紧接着就要判断有没有没保存的内容
	if (el instanceof HTMLInputElement && isTypingTarget(el))
		flushSync(() => el.blur());
}

let agreed = false;

/** 主人已经在页面里同意刷新了：下一次离开时浏览器不再问第二遍。 */
export function agreeToUnload(): void {
	agreed = true;
}

/** 记录改动，在捕获阶段监听，页面里 `stopPropagation` 不影响。返回卸载函数。 */
export function installEditTracking(): () => void {
	const note = (el: Element) => {
		for (const old of edited.keys()) if (!old.isConnected) edited.delete(old);
		edited.set(el, performance.now());
	};
	const onEdit = (e: Event) => {
		const el = e.target instanceof Element ? e.target : null;
		if (!el || !isTypingTarget(el)) return;
		const text = textOf(el);
		if (text !== null) {
			// 文本框失焦时补发的 change 不是新的改动：保存之后才失焦的不能又算没保存
			if (e.type === "change" && lastText.get(el) === text) return;
			lastText.set(el, text);
		} else {
			changing.add(el);
			setTimeout(() => changing.delete(el));
		}
		note(el);
	};
	const onFocusIn = (e: FocusEvent) => {
		const el = e.target instanceof Element ? e.target : null;
		if (!el || edited.has(el) || !isTypingTarget(el)) return;
		const text = textOf(el);
		if (text !== null) original.set(el, text);
	};
	const onBeforeUnload = (e: BeforeUnloadEvent) => {
		// 外壳挂载时登记，别处都是有了内容才登记，排在它后面
		if (agreed) {
			agreed = false;
			e.stopImmediatePropagation();
		} else if (losesOnUnload()) e.preventDefault();
	};
	// 焦点进入 iframe 时本窗口失焦，activeElement 是那个 iframe
	const onBlur = () => {
		const el = document.activeElement;
		if (el instanceof HTMLIFrameElement) note(el);
	};
	window.addEventListener("input", onEdit, true);
	window.addEventListener("change", onEdit, true);
	window.addEventListener("blur", onBlur);
	window.addEventListener("focusin", onFocusIn, true);
	window.addEventListener("beforeunload", onBeforeUnload);
	window.addEventListener("popstate", commitFocusedField, true);
	api.use(trackSaves);
	return () => {
		api.eject(trackSaves);
		window.removeEventListener("input", onEdit, true);
		window.removeEventListener("change", onEdit, true);
		window.removeEventListener("blur", onBlur);
		window.removeEventListener("focusin", onFocusIn, true);
		window.removeEventListener("beforeunload", onBeforeUnload);
		window.removeEventListener("popstate", commitFocusedField, true);
		edited.clear();
	};
}

/** 改动过的元素里还有内容：清空了的文本框（发送、提交之后）不算。 */
function holdsContent(el: Element): boolean {
	if (!el.isConnected || el.closest(KEPT)) return false;
	if (el instanceof HTMLTextAreaElement) return el.value !== "";
	if (el instanceof HTMLInputElement)
		return el.type === "checkbox" || el.type === "radio" || el.value !== "";
	if (el instanceof HTMLSelectElement || el instanceof HTMLIFrameElement)
		return true;
	return el.textContent?.trim() !== "";
}

/**
 * `root` 里有没有关掉就要重写的内容：改过的多行文本，或两个以上改过的单行字段。
 * 单个短字段（改名、验证码、过滤词）不算，重打的代价比每次多问一句小。
 */
export function holdsLongEdit(root: Node): boolean {
	let fields = 0;
	for (const el of edited.keys()) {
		if (!root.contains(el) || !holdsContent(el)) continue;
		const text = textOf(el);
		if (text === null || text === (original.get(el) ?? "")) continue;
		if (!(el instanceof HTMLInputElement) || ++fields > 1) return true;
	}
	return false;
}

/** 刷新、关页面会丢的：没保存的内容，或没传完的文件（`data-unsaved="upload"`）。 */
type Loss = "unsaved" | "upload";
const unloadChecks = new Map<() => boolean, Loss>();

/** 登记只留在内存里的内容：`holds` 返回 true 时，刷新、关页面前由浏览器询问。返回注销函数。 */
export function holdsOnUnload(
	holds: () => boolean,
	loss: Loss = "unsaved",
): () => void {
	unloadChecks.set(holds, loss);
	return () => unloadChecks.delete(holds);
}

const held = (loss: Loss): boolean =>
	[...unloadChecks].some(([holds, kind]) => kind === loss && holds());

/** 刷新、关掉页面会丢没保存的内容。没有改动、已经保存的、没传完的文件都不算。 */
export const losesUnsaved = (): boolean =>
	hasRegisteredUnsaved() ||
	held("unsaved") ||
	document.querySelector('[data-unsaved]:not([data-unsaved="upload"])') !==
		null ||
	holdsLongEdit(document);

/** 刷新、关掉页面会中断上传。 */
export const losesUpload = (): boolean =>
	held("upload") || document.querySelector('[data-unsaved="upload"]') !== null;

/** 刷新、关掉页面会丢东西。 */
export const losesOnUnload = (): boolean => losesUnsaved() || losesUpload();

/** 登记了「有没保存的改动」的表单；值为 true 的跟着查询参数走（开合记在里面的弹窗、标签里的表单），换掉查询参数也会丢。 */
const registered = createStore<ReadonlyMap<symbol, boolean>>(() => new Map());

/** 整页表单登记自己有没保存的改动；卸载时注销。`inAddress`：换掉查询参数也会卸载（弹窗的开合、所在的标签记在里面）。 */
export function useUnsaved(dirty: boolean, inAddress = false): void {
	useLayoutEffect(() => {
		if (!dirty) return;
		const id = Symbol();
		registered.setState((s) => new Map(s).set(id, inAddress), true);
		return () =>
			registered.setState((s) => {
				const next = new Map(s);
				next.delete(id);
				return next;
			}, true);
	}, [dirty, inAddress]);
}

export function hasRegisteredUnsaved(): boolean {
	return registered.getState().size > 0;
}

const inAddress = (s: ReadonlyMap<symbol, boolean>) =>
	[...s.values()].some(Boolean);

/** 没保存的改动里有换掉查询参数就会丢的。 */
export function hasUnsavedInAddress(): boolean {
	return inAddress(registered.getState());
}

export function useHasUnsavedInAddress(): boolean {
	return useStore(registered, inAddress);
}

export function useHasRegisteredUnsaved(): boolean {
	return useStore(registered, (s) => s.size > 0);
}

/** 页面上有离开就会丢的内容。 */
export function hasUnsavedInput(): boolean {
	return (
		hasRegisteredUnsaved() ||
		[...edited.keys()].some(holdsContent) ||
		document.querySelector("[data-unsaved]") !== null
	);
}

/** 离开前要先确认：有未保存的内容，或开着模态对话框（侧栏这时也点不到）。 */
export function needsLeaveConfirm(): boolean {
	return (
		hasUnsavedInput() ||
		document.querySelector('[aria-modal="true"]:not([data-leave-free])') !==
			null
	);
}

/** {@link needsLeaveConfirm} 为真时换页打开别的页面之前问一句；取消为 false。`action`：确认按钮的字。 */
export function confirmLeave(
	t: TFunction,
	action = t("uiOpen.leave"),
): Promise<boolean> {
	return confirmAction({
		title: t("uiOpen.leaveTitle"),
		body: t("uiOpen.leaveBody"),
		action,
	});
}

let confirmed = false;

/** 主人已经同意离开：`go` 里的跳转不再被 `LeaveGuard` 问第二遍。 */
export function leaveNow(go: () => void): void {
	confirmed = true;
	try {
		go();
	} finally {
		confirmed = false;
	}
}

export function leaveConfirmed(): boolean {
	return confirmed;
}

/** 主人点的、会换页的操作：没有会丢的内容就立即执行，否则先问，取消就什么也不做。 */
export function leaveThen(t: TFunction, go: () => void): void {
	if (!needsLeaveConfirm()) {
		go();
		return;
	}
	void confirmLeave(t).then((ok) => {
		if (ok) leaveNow(go);
	});
}

/** 不经主人点击就换页是否安全。 */
export function canLeaveUnasked(pathname: string): boolean {
	const focus = document.activeElement;
	return (
		SAFE_PAGES.some((path) => matchPath(path, pathname) !== null) &&
		!isTypingTarget(focus) &&
		!(focus instanceof HTMLIFrameElement) &&
		!hasOpenLayer() &&
		!hasUnsavedInput()
	);
}
