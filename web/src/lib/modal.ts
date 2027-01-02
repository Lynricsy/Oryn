/**
 * 模态层：打开的模态按栈管理，栈顶以外的 body 子树一律 `inert`（不可聚焦、不可点击、对辅助技术隐藏），
 * 并提供 Tab / Shift+Tab 的焦点圈定。纯 DOM 逻辑，供 `Dialog` 使用。
 * 例外是提示层（`components/ui/ToastLayer.tsx`，body 的直接子节点、带 {@link OVER_MODAL}）：不设 `inert`，接在模态之后
 * 一起参与 Tab 循环，并由模态的 `aria-owns` 收进读屏能到达的范围。
 */
import type { KeyboardEvent as ReactKeyboardEvent } from "react";

const stack: HTMLElement[] = [];
/** 由本模块设上 inert 的元素（不碰别处本来就 inert 的节点）。 */
const inerted = new Set<Element>();
/** 盖在模态之上、始终可操作的层的标记。 */
export const OVER_MODAL = "data-over-modal";

/** 提示上的 × 带这个属性：只关掉提示，不算点菜单、浮层的外面，也不拿走它们的焦点。 */
export const TOAST_CLOSE = "data-toast-close";

export function onToastClose(target: EventTarget | null): boolean {
	return (
		target instanceof Element && target.closest(`[${TOAST_CLOSE}]`) !== null
	);
}
/** 由本模块设上 `aria-owns` 的模态 */
let owner: Element | null = null;
/** 各模态里最近一次有焦点的元素 */
const lastFocus = new WeakMap<HTMLElement, HTMLElement>();
/** 打开、关闭模态时都叫一声的 */
const watchers = new Set<() => void>();
/** 等全部模态关闭的回调 */
const waiting = new Set<() => void>();

/** 此刻看得见的提示层：有元素全屏时，全屏元素之外的不显示。 */
function overModalLayers(): HTMLElement[] {
	const fs = document.fullscreenElement;
	return Array.from(
		document.querySelectorAll<HTMLElement>(`[${OVER_MODAL}]`),
	).filter((el) => !fs || fs.contains(el));
}

function onFocusIn(e: FocusEvent) {
	const top = stack[stack.length - 1];
	if (top && e.target instanceof HTMLElement && top.contains(e.target))
		lastFocus.set(top, e.target);
}

/** 焦点在提示层里时，各模态自己的键盘处理收不到 Tab：在这里接着循环。 */
function onLayerKey(e: KeyboardEvent) {
	const top = stack[stack.length - 1];
	if (top && document.activeElement?.closest(`[${OVER_MODAL}]`))
		trapTab(e, top);
}

function applyInert() {
	for (const el of inerted) el.removeAttribute("inert");
	inerted.clear();
	owner?.removeAttribute("aria-owns");
	owner = null;
	if (typeof document === "undefined") return;
	const top = stack[stack.length - 1];
	document.documentElement.toggleAttribute("data-modal-open", !!top);
	if (!top) return;
	owner = top.matches('[aria-modal="true"]')
		? top
		: top.querySelector('[aria-modal="true"]');
	const layers = overModalLayers().map((el) => el.id);
	if (layers.length > 0) owner?.setAttribute("aria-owns", layers.join(" "));
	// 宿主一般是 body 的直接子节点；全屏时挂在全屏元素里（见 overlayRoot），逐层往上把旁支都设 inert
	for (
		let node: Element = top;
		node !== document.body && node.parentElement;
		node = node.parentElement
	) {
		for (const sib of Array.from(node.parentElement.children)) {
			if (
				sib === node ||
				sib.hasAttribute("inert") ||
				sib.hasAttribute(OVER_MODAL)
			)
				continue;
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
	if (stack.length === 0) {
		document.addEventListener("focusin", onFocusIn);
		window.addEventListener("keydown", onLayerKey);
	}
	stack.push(host);
	applyInert();
	for (const run of watchers) run();
	return () => {
		const i = stack.lastIndexOf(host);
		if (i >= 0) stack.splice(i, 1);
		applyInert();
		for (const run of watchers) run();
		if (stack.length > 0) {
			refocusModal();
			return;
		}
		document.removeEventListener("focusin", onFocusIn);
		window.removeEventListener("keydown", onLayerKey);
		for (const run of [...waiting]) {
			waiting.delete(run);
			run();
		}
	};
}

/** 焦点不在栈顶模态里时，还给它最近一次有焦点的元素，没有就给模态本身。没有模态时不动。 */
export function refocusModal(): void {
	const top = stack[stack.length - 1];
	if (!top || top.contains(document.activeElement)) return;
	const last = lastFocus.get(top);
	if (last?.isConnected) last.focus({ preventScroll: true });
	if (top.contains(document.activeElement)) return;
	const panel = top.matches("[tabindex]")
		? top
		: top.querySelector<HTMLElement>('[aria-modal="true"]');
	(panel ?? top).focus({ preventScroll: true });
}

/** 所有模态都关闭时调用一次；此刻没有模态就立即调用。 */
export function whenModalsClosed(run: () => void): void {
	if (stack.length === 0) run();
	else waiting.add(run);
}

export function isTopModal(host: HTMLElement): boolean {
	return stack[stack.length - 1] === host;
}

/** 打开、关闭任何模态时调用；返回撤销函数。 */
export function watchModals(run: () => void): () => void {
	watchers.add(run);
	return () => watchers.delete(run);
}

/** 当前打开的模态宿主（栈底到栈顶）。 */
export function modalHosts(): readonly HTMLElement[] {
	return stack;
}

/** 打开着的浮层：对话框（含非模态的提问卡、侧聊）、菜单与 `Floating` 弹层。都是打开时才挂载。 */
const OPEN_LAYER =
	'[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"], [popover], dialog[open]';

/** 有浮层开着；`inside` 自己所在的那一层不算，常驻在右侧栏里的提问卡（`data-ask-local`）也不算。 */
export function hasOpenLayer(inside?: Element): boolean {
	return Array.from(document.querySelectorAll(OPEN_LAYER)).some(
		(layer) =>
			!layer.closest("[data-ask-local]") &&
			(!inside || !layer.contains(inside)),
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

/** Tab 键在 root 与提示层（见文件头）之间循环；焦点在两者之外时拉回 root 的第一个可聚焦元素。 */
export function trapTab(
	e: KeyboardEvent | ReactKeyboardEvent,
	root: HTMLElement,
) {
	// 同一次按键可能先后经过模态自己的处理与 onLayerKey：已经移过焦点就不再移
	if (e.key !== "Tab" || e.defaultPrevented) return;
	const areas = [
		{ el: root, items: focusablesIn(root) },
		...overModalLayers()
			.filter((el) => !root.contains(el))
			.map((el) => ({ el, items: focusablesIn(el) }))
			.filter((area) => area.items.length > 0),
	];
	const active = document.activeElement;
	const at = areas.findIndex((area) => area.el.contains(active));
	const here = areas[at];
	const step = e.shiftKey ? -1 : 1;
	if (here) {
		const edge = here.items.at(e.shiftKey ? 0 : -1);
		// 还没走到这一块的边上：交给浏览器
		if (edge && active !== edge && !(e.shiftKey && active === here.el)) return;
	}
	e.preventDefault();
	const next = here
		? areas[(at + step + areas.length) % areas.length]
		: areas[0];
	(next?.items.at(here && e.shiftKey ? -1 : 0) ?? root).focus();
}
