/**
 * 「现在换页会不会打断主人、丢掉没保存的内容」（T48 助手请求打开对象时用）。
 * 默认不安全：只有明确列出的页面、没有弹层、焦点不在输入处、没有改动过的内容时才可以自动换页，新增页面不登记就不会自动跳。
 * 判断只看 DOM 的通用特征（角色、可编辑元素、`data-*` 标记），不认具体组件：
 * - `data-draft-kept`：内容存在页面之外（输入框草稿），换页不丢；
 * - `data-unsaved`：没有可编辑元素可看、换页就丢的状态（如上传中的附件）。
 */
import type { TFunction } from "i18next";
import { matchPath } from "react-router";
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
	"/boxes",
	"/providers",
	"/stats/:tab",
];

/** 主人改动过的可编辑元素，以及获得过焦点的 iframe（看不到里面有没有内容，当作有）。 */
const edited = new Set<Element>();

/** 记录改动，在捕获阶段监听，页面里 `stopPropagation` 不影响。返回卸载函数。 */
export function installEditTracking(): () => void {
	const note = (el: Element) => {
		for (const old of edited) if (!old.isConnected) edited.delete(old);
		edited.add(el);
	};
	const onEdit = (e: Event) => {
		const el = e.target instanceof Element ? e.target : null;
		if (el && isTypingTarget(el) && !el.closest("[data-draft-kept]")) note(el);
	};
	// 焦点进入 iframe 时本窗口失焦，activeElement 是那个 iframe
	const onBlur = () => {
		const el = document.activeElement;
		if (el instanceof HTMLIFrameElement) note(el);
	};
	window.addEventListener("input", onEdit, true);
	window.addEventListener("change", onEdit, true);
	window.addEventListener("blur", onBlur);
	return () => {
		window.removeEventListener("input", onEdit, true);
		window.removeEventListener("change", onEdit, true);
		window.removeEventListener("blur", onBlur);
		edited.clear();
	};
}

/** 改动过的元素里还有内容：清空了的文本框（发送、提交之后）不算。 */
function holdsContent(el: Element): boolean {
	if (!el.isConnected) return false;
	if (el instanceof HTMLTextAreaElement) return el.value !== "";
	if (el instanceof HTMLInputElement)
		return el.type === "checkbox" || el.type === "radio" || el.value !== "";
	if (el instanceof HTMLSelectElement || el instanceof HTMLIFrameElement)
		return true;
	return el.textContent?.trim() !== "";
}

/** 页面上有离开就会丢的内容。 */
export function hasUnsavedInput(): boolean {
	return (
		[...edited].some(holdsContent) ||
		document.querySelector("[data-unsaved]") !== null
	);
}

/** 离开前要先确认：有未保存的内容，或开着模态对话框（侧栏这时也点不到）。 */
export function needsLeaveConfirm(): boolean {
	return (
		hasUnsavedInput() || document.querySelector('[aria-modal="true"]') !== null
	);
}

/** {@link needsLeaveConfirm} 为真时换页打开别的页面之前问一句；取消为 false。 */
export function confirmLeave(t: TFunction): Promise<boolean> {
	return confirmAction({
		title: t("uiOpen.leaveTitle"),
		body: t("uiOpen.leaveBody"),
		action: t("uiOpen.leave"),
	});
}

/** 主人点的、会换页的操作：没有会丢的内容就立即执行，否则先问，取消就什么也不做。 */
export function leaveThen(t: TFunction, go: () => void): void {
	if (!needsLeaveConfirm()) {
		go();
		return;
	}
	void confirmLeave(t).then((ok) => {
		if (ok) go();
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
