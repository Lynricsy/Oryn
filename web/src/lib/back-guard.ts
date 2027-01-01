/**
 * 拦下返回手势 / 浏览器后退：`active` 期间压入一条带标记的历史记录，后退弹出它时重新压回并调用 `onBack`，
 * 由调用方决定是否离开（做法同 `SinkLayout` 的侧栏标记）。停用或卸载时标记仍在栈顶、又没有别的守卫在用，就弹掉；
 * 已因导航被盖住的不动。
 * - 拦的是整页时，确认后调用返回的函数，真正退回上一页；
 * - 关闭本身就是改地址的弹窗，关闭走 {@link passBackMark}：先弹掉标记，再执行它自己的跳转；
 * - 手机上开着的对话框由共用的 `Dialog` 接（{@link useLayerBack}），各对话框不用自己拦。
 */
import { useCallback, useEffect, useRef } from "react";
import { uiStore } from "../state/ui";
import { SIDEBAR_MARK } from "./intent";
import { usePhone } from "./landscape";

const BACK_MARK = "orynBackGuard";

/** 栈顶标记的编号；栈顶不是标记为 null。 */
function topMark(): number | null {
	const st = window.history.state as Record<string, unknown> | null;
	const id = st?.[BACK_MARK];
	return typeof id === "number" ? id : null;
}

function push(id: number) {
	window.history.pushState(
		{ ...(window.history.state ?? {}), [BACK_MARK]: id },
		"",
	);
}

/** 栈顶是手机侧栏打开时压的那条。 */
function sidebarOnTop(): boolean {
	return Boolean(window.history.state?.[SIDEBAR_MARK]);
}

/** 此刻在第几条历史上（react-router 记的 `idx`）；没有时算 0。 */
function depth(): number {
	const idx = (window.history.state as { idx?: unknown } | null)?.idx;
	return typeof idx === "number" ? idx : 0;
}

/** 各标记此刻有几个守卫在用：同一页上先后拦下的共用一条。 */
const holders = new Map<number, number>();

function hold(id: number, by: 1 | -1) {
	const n = (holders.get(id) ?? 0) + by;
	if (n > 0) holders.set(id, n);
	else holders.delete(id);
}

/** 正在处理返回手势或浏览器后退（到界面更新完为止）。 */
let byHistory = false;

export function backByHistory(): boolean {
	return byHistory;
}

/** 守卫正在弹掉自己的标记，历史还没退完：这时栈顶的标记不是残留，{@link useSkipStaleMark} 不能再退一步。 */
let popping = false;

function popMark(then?: () => void) {
	popping = true;
	window.addEventListener(
		"popstate",
		() => {
			popping = false;
			then?.();
		},
		{ once: true, capture: true },
	);
	window.history.back();
}

/** 同意离开之后等历史记录退完的上限；前面没有页面可退时，过后恢复拦截。 */
const LEAVE_MS = 1000;
/** 主人已同意离开、正在退历史：期间的后退谁都不拦。又开始拦新内容时作废。 */
let leaving: ReturnType<typeof setTimeout> | null = null;

function setLeaving(on: boolean) {
	if (leaving) clearTimeout(leaving);
	leaving = on
		? setTimeout(() => {
				leaving = null;
			}, LEAVE_MS)
		: null;
}

/** `place`：拦的是哪一处（同一个守卫换到别的历史项上接着拦时要另压标记）。 */
export function useBackGuard(
	active: boolean,
	onBack: () => void,
	place = "",
): () => void {
	const onBackRef = useRef(onBack);
	onBackRef.current = onBack;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了地方要重新压标记
	useEffect(() => {
		if (!active) return;
		setLeaving(false);
		let id: number | null = null;
		let at = 0;
		const arm = () => {
			const top = topMark();
			id = top ?? Math.random();
			if (top === null) push(id);
			hold(id, 1);
			at = depth();
		};
		// 手机侧栏的标记还在栈顶（从侧栏里打开的，侧栏正在收起）：它马上要自己退一步，等退完再压，
		// 否则那一步会被当成用户按了返回。刚关掉的对话框正在退它那条时也一样
		if (!sidebarOnTop() && !popping) arm();
		const onPop = () => {
			if (sidebarOnTop()) return;
			if (id === null) {
				arm();
				return;
			}
			const top = topMark();
			// 上面那层已经退完，落回自己的标记：下一次后退该由自己接，不等上限到点
			if (leaving && top === id) setLeaving(false);
			if (top !== null || leaving) return;
			// 退掉的是后来打开、盖在上面那条历史（改地址的弹窗）的标记，由它自己的守卫接
			if (depth() > at) return;
			push(id);
			byHistory = true;
			setTimeout(() => {
				byHistory = false;
			});
			onBackRef.current();
		};
		window.addEventListener("popstate", onPop);
		return () => {
			window.removeEventListener("popstate", onPop);
			const held = id;
			if (held === null) return;
			hold(held, -1);
			// 同一次提交里换了一个实例接着拦（跨断点重新挂载）时标记留给它，不弹
			queueMicrotask(() => {
				if (topMark() === held && !holders.has(held)) popMark();
			});
		};
	}, [active, place]);
	return useCallback(() => {
		setLeaving(true);
		// 标记与它下面的本页各一条
		window.history.go(-2);
	}, []);
}

/** 手机侧栏正在收起，马上要自己退掉它那条标记：这时压上去的会被那一步带走。 */
function sidebarLeaving(): boolean {
	return sidebarOnTop() && !uiStore.getState().sidebarOpen;
}

/** 一层对话框压的标记；`closed`：已由 {@link closeTopLayer} 退掉，不再接返回。 */
interface Layer {
	id: number | null;
	closed: boolean;
}

/** 刚关掉的对话框马上要弹的标记：已经没有守卫在用，但不是残留，{@link useSkipStaleMark} 不能也退一步。 */
const retiring = new Set<number>();

/** 此刻开着的对话框，后开的在后面。 */
const layers: Layer[] = [];

/**
 * 手机上的对话框：开着的时候返回键（安卓返回、边缘滑动、浏览器后退）只走它自己的关闭，不动下面的侧栏和页面。
 * 每层压一条自己的标记。返回弹掉它时先补回去再调用 `onBack`：要先问、正在提交、不能关的都还在原处；真关了，卸载时再弹掉。
 */
export function useLayerBack(active: boolean, onBack: () => void): void {
	const live = useRef(onBack);
	live.current = onBack;
	const on = usePhone() && active;
	useEffect(() => {
		if (!on) return;
		const layer: Layer = { id: null, closed: false };
		let at = 0;
		const arm = () => {
			const top = topMark();
			// 栈顶是没人用的标记（刚关掉、还没弹的那层）就接着用，不越压越多
			if (top !== null && !holders.has(top)) layer.id = top;
			else {
				layer.id = Math.random();
				push(layer.id);
			}
			hold(layer.id, 1);
			at = depth();
		};
		if (!popping && !sidebarLeaving()) arm();
		layers.push(layer);
		const onPop = () => {
			if (layer.closed) return;
			const { id } = layer;
			if (id === null) {
				if (!sidebarLeaving()) arm();
				return;
			}
			// 退掉的是上面那层，或盖在上面的另一页
			if (topMark() === id || depth() > at) return;
			// 不是主人按的：侧栏收起时带走了它，或已同意离开这一页
			if (leaving || sidebarLeaving()) {
				hold(id, -1);
				layer.id = null;
				return;
			}
			push(id);
			byHistory = true;
			setTimeout(() => {
				byHistory = false;
			});
			live.current();
		};
		// 捕获：先于下面那层页面的守卫，让它看到的栈顶已经补回来
		window.addEventListener("popstate", onPop, true);
		return () => {
			window.removeEventListener("popstate", onPop, true);
			layers.splice(layers.indexOf(layer), 1);
			const held = layer.id;
			if (held === null || layer.closed) return;
			hold(held, -1);
			// 关掉后紧跟着跳去别处的先跳：标记被新的一页盖住就留着，由 {@link useSkipStaleMark} 跳过
			retiring.add(held);
			setTimeout(() => {
				retiring.delete(held);
				if (topMark() === held && !holders.has(held)) popMark();
			});
		};
	}, [on]);
}

/**
 * 关掉最上面那层对话框之后做 `then`：先把它的标记退完，`then` 里的跳转、或下面那层接着退历史，不会和这一步抢先后。
 * 没有标记（电脑上）就马上做。
 */
export function closeTopLayer(then: () => void): void {
	const layer = layers.at(-1);
	if (!layer || layer.id === null || layer.closed || topMark() !== layer.id) {
		then();
		return;
	}
	layer.closed = true;
	hold(layer.id, -1);
	popMark(then);
}

/** 主人已同意离开：栈顶是标记就先弹掉（期间不拦），再执行 `run` 里的跳转。 */
export function passBackMark(run: () => void): void {
	if (topMark() === null) {
		run();
		return;
	}
	setLeaving(true);
	window.addEventListener("popstate", run, { once: true });
	window.history.back();
}

/**
 * 从拦着后退的页面直接去了别处（侧栏换线程、点通知）时，标记留在历史里、已经没有守卫在用：后退落到它上面就再退一步，
 * 不让人原地多按一次。侧栏自己的标记也带着这个编号，由 `SinkLayout` 跳过。等到下一拍再看：退回的页面可能接着拦。
 */
export function useSkipStaleMark(): void {
	useEffect(() => {
		const onPop = () => {
			setTimeout(() => {
				const id = topMark();
				if (id === null || holders.has(id) || retiring.has(id)) return;
				if (leaving || popping) return;
				if (sidebarOnTop()) return;
				window.history.back();
			});
		};
		window.addEventListener("popstate", onPop);
		return () => window.removeEventListener("popstate", onPop);
	}, []);
}
