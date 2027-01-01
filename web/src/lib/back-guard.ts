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
/** 正在顶替侧栏下面那一页：这一步退的是侧栏自己的标记，侧栏不收。 */
let swapping = false;
export const isSwappingPage = (): boolean => swapping;

/**
 * 正在看的东西已经没有了（线程删掉了）：用 `to` 顶替这一页，返回不再落到它上面。
 * 侧栏开着时那一页压在侧栏的标记下面：退一步、换掉、再把标记压回去，侧栏一直开着。
 */
export function replaceGonePage(
	navigate: (to: string, opts: { replace: true }) => void,
	to: string,
): void {
	if (!sidebarOnTop()) {
		navigate(to, { replace: true });
		return;
	}
	swapping = true;
	const land = () => {
		clearTimeout(late);
		window.removeEventListener("popstate", land);
		// 排在路由自己的处理之后
		setTimeout(() => {
			navigate(to, { replace: true });
			window.history.pushState(
				{ ...(window.history.state ?? {}), [SIDEBAR_MARK]: true },
				"",
			);
			swapping = false;
		});
	};
	// 浏览器没真的退（前面没有记录、被别的导航顶掉）：照样换页，不让返回键一直收不了侧栏
	const late = setTimeout(land, 1000);
	window.addEventListener("popstate", land);
	window.history.back();
}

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

/** 一层对话框用的标记；`closed`：已由 {@link closeTopLayer} 收掉，不再接返回。 */
interface Layer {
	id: number | null;
	/** 标记在第几条历史上 */
	at: number;
	closed: boolean;
	back: () => void;
}

/** 刚关掉的对话框马上要弹的标记：已经没有守卫在用，但不是残留，{@link useSkipStaleMark} 不能也退一步。 */
const retiring = new Set<number>();

/** 此刻开着的对话框，后开的在后面。 */
const layers: Layer[] = [];

function armLayer(layer: Layer) {
	if (sidebarLeaving()) return;
	const top = topMark();
	// 叠几层都共用最下面那层的一条（它是主人点开时压的）；刚关掉、还没弹的也接着用。
	// 按返回弹出来的确认框要是自己再压一条，主人没碰过屏幕，浏览器下次返回就把整页一起跳过
	if (
		top !== null &&
		(retiring.has(top) || layers.some((l) => l.id === top && !l.closed))
	)
		layer.id = top;
	else {
		layer.id = Math.random();
		push(layer.id);
	}
	hold(layer.id, 1);
	layer.at = depth();
}

/** 前进没有落点（标记被同页的跳转改写掉）时多久改为重新压一条。 */
const RECALL_MS = 1000;
/** 主人按了返回，正在前进回最上面那层自己的标记；到了再关。 */
let recall: ReturnType<typeof setTimeout> | null = null;

function endRecall(layer: Layer) {
	if (recall) clearTimeout(recall);
	recall = null;
	byHistory = true;
	setTimeout(() => {
		byHistory = false;
	});
	layer.back();
}

/**
 * 返回弹掉了对话框的标记：先前进回去，再走最上面那层自己的关闭。要先问、正在提交的都还在原处；全关了，卸载时再弹掉。
 * 用前进而不是重新压一条：浏览器按系统返回时会跳过「主人没碰过就压进去」的历史，连着按两次就离开这一页、写的字也没了。
 * 落到了更早的页也一步步走回来；在这里拦住，下面的路由、侧栏和页面守卫都看不到这一段。
 */
function onLayerPop(e: PopStateEvent) {
	for (const layer of layers) if (layer.id === null) armLayer(layer);
	// 自己在退刚关掉的那层，不是主人按的
	if (popping) return;
	const top = layers.findLast((l) => l.id !== null && !l.closed);
	// 退掉的是盖在上面的另一页
	if (!top || depth() > top.at) return;
	if (topMark() === top.id) {
		if (recall) endRecall(top);
		return;
	}
	// 不是主人按的：侧栏收起时带走了它（只认同一页上的，更早的页也会留着侧栏的标记），或已同意离开这一页
	if (leaving || (sidebarLeaving() && depth() === top.at)) {
		for (const layer of layers) {
			if (layer.id === null || layer.closed) continue;
			hold(layer.id, -1);
			layer.id = null;
		}
		return;
	}
	e.stopImmediatePropagation();
	if (recall) clearTimeout(recall);
	recall = setTimeout(() => {
		if (top.id !== null) push(top.id);
		endRecall(top);
	}, RECALL_MS);
	window.history.forward();
}

// 模块加载时就挂上，排在路由前面：`popstate` 直接派给 window，Chromium 按注册先后调用，用捕获也插不到前面。
// 晚了路由已经换页，对话框和写的字都卸掉了。没有对话框开着时什么都不做。在 Node 里导入（构建与单测）时没有 window。
if (typeof window !== "undefined")
	window.addEventListener("popstate", onLayerPop);

interface Watcher {
	onclose: (() => void) | null;
	destroy: () => void;
}

declare global {
	/** 安卓 Chrome 126 起；TypeScript 的 DOM 类型里还没有 */
	var CloseWatcher: (new () => Watcher) | undefined;
}

/** 正在派发 Esc：浏览器也会拿它触发 `CloseWatcher`，但菜单、对话框各有自己的 Esc 处理，不再关第二次。 */
let escaping = false;

function noteEscape(e: KeyboardEvent) {
	if (e.key !== "Escape") return;
	escaping = true;
	setTimeout(() => {
		escaping = false;
	});
}

/**
 * 安卓 Chrome 把系统返回先交给 `CloseWatcher`，不动历史。只靠历史标记不够：Chrome 在主人没碰屏幕时只让页面拦一次，
 * 接着再按就整页跳过，前一页不是 Oryn 时写的字就没了。
 * 只响一次，还开着就马上续上。几层共用一个：一层一个的话，没碰过屏幕时浏览器会并成一组一起响，按一次关两层。
 */
let watcher: Watcher | null = null;

function watchBack() {
	const CloseWatcher = globalThis.CloseWatcher;
	if (!CloseWatcher) return;
	watcher = new CloseWatcher();
	watcher.onclose = () => {
		watchBack();
		if (!escaping) layers.findLast((l) => !l.closed)?.back();
	};
}

function unwatchBack() {
	if (!watcher) return;
	watcher.onclose = null;
	watcher.destroy();
	watcher = null;
}

/** 手机上的对话框：开着的时候返回键（安卓返回、边缘滑动、浏览器后退）只走它自己的关闭，不动下面的侧栏和页面。 */
export function useLayerBack(active: boolean, onBack: () => void): void {
	const live = useRef(onBack);
	live.current = onBack;
	const on = usePhone() && active;
	useEffect(() => {
		if (!on) return;
		const layer: Layer = {
			id: null,
			at: 0,
			closed: false,
			back: () => live.current(),
		};
		// 刚关掉的那层正在退自己的标记：等退完再压，不然会被那一步带走
		if (!popping) armLayer(layer);
		if (layers.length === 0) {
			window.addEventListener("keydown", noteEscape, true);
			watchBack();
		}
		layers.push(layer);
		return () => {
			layers.splice(layers.indexOf(layer), 1);
			if (layers.length === 0) {
				unwatchBack();
				window.removeEventListener("keydown", noteEscape, true);
				if (recall) clearTimeout(recall);
				recall = null;
			}
			const held = layer.id;
			if (held === null || layer.closed) return;
			hold(held, -1);
			// 下面还有一层在用
			if (holders.has(held)) return;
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
 * 关掉最上面那层对话框之后做 `then`：先把标记退完，`then` 里的跳转不会和这一步抢先后。
 * 没有标记（电脑上）、或下面那层还在用，就马上做。
 */
export function closeTopLayer(then: () => void): void {
	const layer = layers.at(-1);
	if (!layer || layer.id === null || layer.closed || topMark() !== layer.id) {
		then();
		return;
	}
	layer.closed = true;
	hold(layer.id, -1);
	if (holders.has(layer.id)) then();
	else popMark(then);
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
