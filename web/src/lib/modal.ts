/**
 * 模态层：打开的模态按栈管理，栈顶以外的 body 子树一律 `inert`（不可聚焦、不可点击、对辅助技术隐藏），
 * 并提供 Tab / Shift+Tab 的焦点圈定。纯 DOM 逻辑，供 `Dialog` 使用。
 */
import type { KeyboardEvent as ReactKeyboardEvent } from "react";

const stack: HTMLElement[] = [];
/** 由本模块设上 inert 的元素（不碰别处本来就 inert 的节点）。 */
const inerted = new Set<Element>();

function applyInert() {
	for (const el of inerted) el.removeAttribute("inert");
	inerted.clear();
	const top = stack[stack.length - 1];
	if (!top || typeof document === "undefined") return;
	// 宿主一般是 body 的直接子节点；全屏时挂在全屏元素里（见 overlayRoot），逐层往上把旁支都设 inert
	for (
		let node: Element = top;
		node !== document.body && node.parentElement;
		node = node.parentElement
	) {
		for (const sib of Array.from(node.parentElement.children)) {
			if (sib === node || sib.hasAttribute("inert")) continue;
			sib.setAttribute("inert", "");
			inerted.add(sib);
		}
	}
}

/** 模态的挂载点：有元素全屏时挂进它（全屏元素之外的内容不会显示），否则挂在 body。 */
export function overlayRoot(): HTMLElement {
	const fs = document.fullscreenElement;
	return fs instanceof HTMLElement ? fs : document.body;
}

/** 登记一个打开的模态宿主（挂在 {@link overlayRoot} 下）；返回撤销函数。 */
export function pushModal(host: HTMLElement): () => void {
	stack.push(host);
	applyInert();
	return () => {
		const i = stack.lastIndexOf(host);
		if (i >= 0) stack.splice(i, 1);
		applyInert();
	};
}

export function isTopModal(host: HTMLElement): boolean {
	return stack[stack.length - 1] === host;
}

/** 当前打开的模态宿主（栈底到栈顶）。 */
export function modalHosts(): readonly HTMLElement[] {
	return stack;
}

/** 打开着的浮层：对话框（含非模态的提问卡、侧聊）、菜单与 `Floating` 弹层。都是打开时才挂载。 */
const OPEN_LAYER =
	'[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [popover], dialog[open]';

/** 有浮层开着；`inside` 自己所在的那一层不算。 */
export function hasOpenLayer(inside?: Element): boolean {
	return Array.from(document.querySelectorAll(OPEN_LAYER)).some(
		(layer) => !inside || !layer.contains(inside),
	);
}

const FOCUSABLE = [
	"a[href]",
	"button:not([disabled])",
	"input:not([disabled]):not([type=hidden])",
	"select:not([disabled])",
	"textarea:not([disabled])",
	"[tabindex]:not([tabindex='-1'])",
	"[contenteditable='true']",
].join(",");

/** 可用 Tab 走到的元素：`tabindex="-1"` 的控件（如选择器的分组竖轨）只给鼠标，不参与初始焦点与 Tab 循环。 */
export function focusablesIn(root: HTMLElement): HTMLElement[] {
	return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
		(el) =>
			!el.closest("[hidden],[inert]") && el.getAttribute("tabindex") !== "-1",
	);
}

/** Tab 键在 root 内循环；焦点已在 root 外时拉回第一个可聚焦元素。 */
export function trapTab(
	e: KeyboardEvent | ReactKeyboardEvent,
	root: HTMLElement,
) {
	if (e.key !== "Tab") return;
	const items = focusablesIn(root);
	if (items.length === 0) {
		e.preventDefault();
		root.focus();
		return;
	}
	const first = items[0] as HTMLElement;
	const last = items[items.length - 1] as HTMLElement;
	const active = document.activeElement;
	if (!root.contains(active)) {
		e.preventDefault();
		first.focus();
	} else if (e.shiftKey && (active === first || active === root)) {
		e.preventDefault();
		last.focus();
	} else if (!e.shiftKey && active === last) {
		e.preventDefault();
		first.focus();
	}
}
