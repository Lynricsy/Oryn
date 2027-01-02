/**
 * 自适应布局：三档断点（compact <600、medium 600–839、expanded ≥840）、右栏默认展开的宽度（≥{@link RIGHT_COLUMN_AUTO_OPEN}）、
 * 折叠屏双段视口与软键盘处理。
 * 软键盘：用 `visualViewport` 计算被键盘遮挡的高度写入 CSS 变量 `--kb-inset`，输入区据此上移；
 * 系统为露出输入框把整页推上去（iOS 平移视觉视口）时拉回顶部，只让输入区自己让位。
 * 双段：Viewport Segments API（`window.viewport.segments`）报告左右两段时，线程页按铰链分成两栏。
 */
import { useSyncExternalStore } from "react";

export type Breakpoint = "compact" | "medium" | "expanded";

declare global {
	interface Window {
		/** Viewport Segments API（Chromium 折叠屏）；不支持的浏览器没有此属性。 */
		viewport?: { segments?: readonly DOMRectReadOnly[] | null };
	}
}

export function breakpointFor(width: number): Breakpoint {
	if (width < 600) return "compact";
	if (width < 840) return "medium";
	return "expanded";
}

/**
 * 右栏（线程页面板、Bot 主线「现场」）默认展开的最小视口宽（px）：侧栏、420 的右栏与间距之外，对话还要留出约 640，
 * 不够时先保证对话。线程页右栏被用户开合过之后按用户的选择（`state/ui` 的 `PANEL_OPEN_KEY`），不再看宽度。
 */
export const RIGHT_COLUMN_AUTO_OPEN = 1380;

// React 会在提交 DOM 后再次核对外部快照。此时读 innerWidth / 计算样式会强制布局；
// 只在有人订阅期间缓存，并在首次订阅时补读，覆盖渲染到订阅之间的窗口变化。
function resizeSnapshot<T>(
	read: () => T,
	{
		query,
		visual,
		also,
	}: {
		query?: string;
		visual?: boolean;
		also?: (cb: () => void) => () => void;
	} = {},
) {
	const listeners = new Set<() => void>();
	let value: T;
	let mq: MediaQueryList | undefined;
	let off: (() => void) | undefined;
	function refresh() {
		if (!listeners.size) return;
		const next = read();
		if (next === value) return;
		value = next;
		for (const cb of listeners) cb();
	}
	// 双指放大时 iOS 的 innerWidth 跟着视觉视口变小，不是换了屏幕：放大期间不重读，缩回时会再收到一次
	function refreshVisual() {
		if (Math.abs((window.visualViewport?.scale ?? 1) - 1) <= SCALE_EPS)
			refresh();
	}
	function subscribe(cb: () => void) {
		if (!listeners.size) {
			window.addEventListener("resize", refresh);
			if (visual)
				window.visualViewport?.addEventListener("resize", refreshVisual);
			if (query) {
				mq = window.matchMedia?.(query);
				mq?.addEventListener?.("change", refresh);
			}
			off = also?.(refresh);
			value = read();
		} else if (query) {
			// 新订阅可能赶在折叠姿态变化的 resize 事件之前。
			refresh();
		}
		listeners.add(cb);
		return () => {
			listeners.delete(cb);
			if (listeners.size) return;
			window.removeEventListener("resize", refresh);
			if (visual)
				window.visualViewport?.removeEventListener("resize", refreshVisual);
			mq?.removeEventListener?.("change", refresh);
			mq = undefined;
			off?.();
		};
	}
	return { subscribe, get: () => (listeners.size ? value : read()), refresh };
}

// 展开 iPhone Duo 时 WKWebView 的宽度会在两块屏之间来回跳（466 → 951 → 466 → 951），最后一次的 window `resize`
// 可能先于 innerWidth 变化派发，真正变宽时只有 visualViewport 的 `resize`：只听前者会停在手机布局。
const breakpoint = resizeSnapshot(() => breakpointFor(window.innerWidth), {
	visual: true,
});

export function useBreakpoint(): Breakpoint {
	return useSyncExternalStore(
		breakpoint.subscribe,
		breakpoint.get,
		() => "expanded",
	);
}

const safeAreaListeners = new Set<() => void>();
let stopRulers: (() => void) | undefined;

/**
 * 四边安全区变化时回调。iOS 的 WKWebView 有时先按 0 排完版，之后 env(safe-area-inset-*) 才变成真实值，
 * 这个变化没有任何事件：放两把隐形尺子，宽高等于四边安全区，靠它们的尺寸变化感知（壳写 `--host-safe-*` 同样会改到）。
 */
function onSafeAreaChange(cb: () => void): () => void {
	if (!safeAreaListeners.size && typeof ResizeObserver !== "undefined") {
		const ro = new ResizeObserver(() => {
			for (const l of safeAreaListeners) l();
		});
		const rulers = [
			["top", "bottom"],
			["left", "right"],
		].map(([w, h]) => {
			const el = document.createElement("div");
			el.setAttribute("aria-hidden", "true");
			el.dataset.safeRuler = "";
			el.style.cssText = `position:fixed;top:0;left:0;width:var(--safe-${w});height:var(--safe-${h});visibility:hidden;pointer-events:none`;
			document.body.append(el);
			ro.observe(el);
			return el;
		});
		stopRulers = () => {
			ro.disconnect();
			for (const el of rulers) el.remove();
		};
	}
	safeAreaListeners.add(cb);
	return () => {
		safeAreaListeners.delete(cb);
		if (safeAreaListeners.size) return;
		stopRulers?.();
		stopRulers = undefined;
	};
}

/** 占位位置的自愈间隔（毫秒），与遮挡探测的兜底同频。 */
const PLACEMENT_POLL_MS = 250;

/**
 * 原生控件（页头、底栏）照网页占位的矩形画，占位一挪就要重量。只看尺寸（ResizeObserver）和 window `resize` 不够：
 * 安全区晚到、上方多出一条提示时，占位整体下移而大小不变，两者都不触发，原生控件会留在状态栏或手势条里点不到。
 * 所以再加两层：安全区一变立即重量；另每 PLACEMENT_POLL_MS 看一次位置，与上次量的不同且已停稳（连续两次一样）才重量，
 * 不把过渡动画的中间位置报给原生。立即先量一次，返回取消函数。
 */
export function followPlacement(el: Element, measure: () => void): () => void {
	const at = () => {
		const r = el.getBoundingClientRect();
		return `${r.left},${r.top},${r.width},${r.height}`;
	};
	let measured = "";
	let seen = "";
	const take = () => {
		measured = at();
		measure();
	};
	take();
	window.addEventListener("resize", take);
	const ro =
		typeof ResizeObserver === "undefined" ? null : new ResizeObserver(take);
	ro?.observe(el);
	const off = onSafeAreaChange(take);
	const poll = window.setInterval(() => {
		if (document.visibilityState === "hidden") return;
		const now = at();
		if (now !== measured && now === seen) take();
		seen = now;
	}, PLACEMENT_POLL_MS);
	return () => {
		window.removeEventListener("resize", take);
		ro?.disconnect();
		off();
		window.clearInterval(poll);
	};
}

// 顶部安全区（状态栏 / 灵动岛）的 px：env() 与 --safe-top 只能在 CSS 里取，用一个隐藏探针读计算值。
let safeTopProbe: HTMLDivElement | null = null;
const safeTop = resizeSnapshot(readSafeTop, { also: onSafeAreaChange });

/** 移动壳更新 `--host-safe-*` 后通知安全区订阅者重读计算值（避免未触发 window resize 时页头停留在 0）。 */
export function notifySafeAreaChange(): void {
	safeTop.refresh();
}

function readSafeTop(): number {
	if (!safeTopProbe?.isConnected) {
		safeTopProbe = document.createElement("div");
		safeTopProbe.setAttribute("aria-hidden", "true");
		safeTopProbe.style.cssText =
			"position:fixed;top:0;left:0;width:0;height:0;visibility:hidden;pointer-events:none;padding-top:var(--safe-top, env(safe-area-inset-top))";
		document.body.appendChild(safeTopProbe);
	}
	return Number.parseFloat(getComputedStyle(safeTopProbe).paddingTop) || 0;
}

/** 顶部安全区高度（px）：铺满整屏的移动 WebView（iOS / Android）里是状态栏 / 灵动岛 / 挖孔的高度，其它宿主通常为 0。 */
export function useSafeTop(): number {
	return useSyncExternalStore(safeTop.subscribe, safeTop.get, () => 0);
}

/** 左右双段视口：左段宽、铰链宽（两段之间的缝）、右段宽（px）。 */
export interface DualSegments {
	left: number;
	gap: number;
	right: number;
}

/**
 * 读双段视口：恰好两段、同一行（top 与 height 相同）且第二段在第一段右侧不重叠时返回各段宽度；
 * 没有该 API、单段、上下排列（折叠轴水平）或重叠时返回 null。
 */
export function readSegments(win: Window): DualSegments | null {
	const segs = win.viewport?.segments;
	if (segs?.length !== 2) return null;
	const [a, b] = segs as readonly [DOMRectReadOnly, DOMRectReadOnly];
	if (a.top !== b.top || a.height !== b.height) return null;
	const edge = a.x + a.width;
	if (b.x < edge) return null;
	return { left: a.width, gap: b.x - edge, right: b.width };
}

const SEGMENTS_QUERY = "(horizontal-viewport-segments: 2)";

// 所有页面共享事件监听；没有等到 resize 的新订阅者也要能直接读到最新折叠姿态。
const segments = resizeSnapshot(segmentsSnapshot, { query: SEGMENTS_QUERY });

// useSyncExternalStore 要求快照引用稳定：值不变时返回同一个对象
let lastSegments: DualSegments | null = null;

function segmentsSnapshot(): DualSegments | null {
	const next = readSegments(window);
	const prev = lastSegments;
	if (
		next &&
		prev &&
		next.left === prev.left &&
		next.gap === prev.gap &&
		next.right === prev.right
	)
		return prev;
	lastSegments = next;
	return next;
}

/** 当前的左右双段视口（折叠屏半开 / 双屏设备横跨），否则 null。 */
export function useViewportSegments(): DualSegments | null {
	return useSyncExternalStore(segments.subscribe, segments.get, () => null);
}
/** 视觉视口缩放偏离 1 超过这个量就是双指放大：视觉视口变矮、偏移都不是软键盘造成的。 */
const SCALE_EPS = 0.01;

/**
 * 软键盘遮住的应用壳底部高度（px）= 壳高 − 视觉视口高。按视觉视口贴着顶算，不扣它被推走的偏移：
 * 推走会由 `settleViewport` 拉回，拉回后输入区正好让出这么多。双指放大时量不准，记 0。
 * 壳高取 `innerHeight` 与 `shell`（量出的 100dvh，应用壳 `h-dvh` 的实际高度）的大者：实测 iOS 27.2 模拟器（带
 * `interactive-widget=resizes-content`）弹键盘时 `innerHeight` 跟着视觉视口缩，但 dvh 不缩、壳仍是整屏高，
 * 只拿 `innerHeight` 会把键盘算成 0、输入坞被压在键盘底下；Chromium 里两者一起缩，壳自己就让开了，结果是 0。
 */
export function keyboardInset(
	win: Pick<Window, "innerHeight" | "visualViewport">,
	shell = 0,
): number {
	const vv = win.visualViewport;
	if (!vv || Math.abs(vv.scale - 1) > SCALE_EPS) return 0;
	return Math.max(0, Math.max(win.innerHeight, shell) - vv.height);
}

/**
 * 页面被推走时拉回顶部。iOS 弹出软键盘会平移视觉视口去露出聚焦的输入框，整页跟着上移一大截；
 * 应用壳不滚动、输入区自己按 `--kb-inset` 让出键盘，这段平移是多余的。键盘收起后页面也常停在平移状态。
 * 不拉回：双指放大中；聚焦的元素拉回后会落到键盘底下（对话框、设置页靠下的输入框没有随键盘让位，仍靠系统平移露出来）。
 * 只动纵轴：下沉侧栏的根横滚模式里横向滚动位置就是侧栏开合。
 */
export function settleViewport(
	win: Pick<
		Window,
		"visualViewport" | "scrollX" | "scrollY" | "scrollTo" | "document"
	>,
): void {
	const vv = win.visualViewport;
	if (!vv || Math.abs(vv.scale - 1) > SCALE_EPS) return;
	if (vv.offsetTop < 1 && win.scrollY < 1) return;
	const focused = win.document.activeElement;
	// 布局视口在顶上（文档不能纵向滚动），客户区坐标就是拉回后的位置；视觉视口高以下是键盘
	if (
		focused &&
		focused !== win.document.body &&
		focused.getBoundingClientRect().bottom > vv.height + 1
	)
		return;
	win.scrollTo(win.scrollX, 0);
}

/**
 * 安装一次：跟踪软键盘高度（`--kb-inset`）与可视高度（`--vvh`），页面被推走时拉回（`settleViewport`），宽度变了让正在写的
 * 输入框留在视野里，
 * 并在根元素上写 `data-bp`（当前断点）与 `data-segments`（"2" 左右双段，否则 "1"）。
 */
export function installViewportTracking(): () => void {
	const vv = window.visualViewport;
	const root = document.documentElement;
	// 量 100dvh 的隐形尺子（与应用壳 h-dvh 同一单位）：keyboardInset 的壳高
	const ruler = document.createElement("div");
	ruler.setAttribute("aria-hidden", "true");
	ruler.style.cssText =
		"position:fixed;top:0;left:0;width:0;height:100dvh;visibility:hidden;pointer-events:none";
	(document.body ?? root).append(ruler);
	const isEditable = (el: Element | null) =>
		el instanceof HTMLElement &&
		(el.tagName === "INPUT" ||
			el.tagName === "TEXTAREA" ||
			el.isContentEditable);
	const update = () => {
		const height = vv?.height ?? window.innerHeight;
		// 视觉视口未缩小且未聚焦输入控件时不会有软键盘，免去桌面端冷启动时的强制同步布局（ruler.getBoundingClientRect）
		const needRuler =
			vv !== undefined &&
			vv !== null &&
			(Math.abs(vv.height - window.innerHeight) >= 1 ||
				isEditable(document.activeElement));
		const inset = needRuler
			? keyboardInset(window, ruler.getBoundingClientRect().height)
			: 0;
		const bp = breakpointFor(window.innerWidth);
		const count = readSegments(window) ? "2" : "1";
		root.style.setProperty("--kb-inset", `${Math.round(inset)}px`);
		root.style.setProperty("--vvh", `${Math.round(height)}px`);
		// 键盘开着：浮着的弹窗停在键盘上面，圆角不再跟着屏幕（ui/float-box.css）
		root.toggleAttribute("data-kb", inset > 0);
		if (root.dataset.bp !== bp) root.dataset.bp = bp;
		if (root.dataset.segments !== count) root.dataset.segments = count;
		// 先写 --kb-inset 再判定：输入区按新的让位排版后，才知道拉回会不会把聚焦的输入框压到键盘底下
		settleViewport(window);
	};
	const settle = () => settleViewport(window);
	// 旋转屏幕、拖窗口宽度后内容重新排版，滚动容器的 scrollTop 不变但位置对不上了：正在写的输入框转出视野时滚回来。
	// 只看宽度：软键盘弹出只改高度，那时由输入区自己让位
	let width = window.innerWidth;
	const keepFocused = () => {
		if (window.innerWidth === width) return;
		width = window.innerWidth;
		requestAnimationFrame(() => {
			const el = document.activeElement;
			if (isEditable(el)) el?.scrollIntoView?.({ block: "nearest" });
		});
	};
	update();
	const mq = window.matchMedia?.(SEGMENTS_QUERY);
	vv?.addEventListener("resize", update);
	vv?.addEventListener("scroll", update);
	window.addEventListener("resize", update);
	window.addEventListener("resize", keepFocused);
	// 根横滚（下沉侧栏）时 scroll 每帧都来：这里只判定拉回，不重写变量
	window.addEventListener("scroll", settle, { passive: true });
	mq?.addEventListener?.("change", update);
	return () => {
		vv?.removeEventListener("resize", update);
		vv?.removeEventListener("scroll", update);
		window.removeEventListener("resize", update);
		window.removeEventListener("resize", keepFocused);
		window.removeEventListener("scroll", settle);
		mq?.removeEventListener?.("change", update);
		ruler.remove();
	};
}

/** iOS / iPadOS 的 WebKit（Safari 与 WKWebView；iPadOS 桌面版 UA 报 MacIntel，按触点数认）。 */
function isIosWebKit(
	nav: Pick<Navigator, "userAgent" | "platform" | "maxTouchPoints">,
): boolean {
	return (
		/iP(hone|ad|od)/.test(nav.userAgent) ||
		(nav.platform === "MacIntel" && nav.maxTouchPoints > 1)
	);
}

/** viewport 内容追加 `maximum-scale=1`（已有 maximum-scale 时原样返回）。 */
function withoutFocusZoom(content: string): string {
	return /maximum-scale/i.test(content)
		? content
		: `${content}, maximum-scale=1`;
}

/**
 * 安装一次：iOS 上聚焦字号小于 16px 的输入框会自动放大页面，收起键盘后常常不缩回，
 * 整页停在放大 + 平移的状态（对话框被推出屏、原生页头因视口缩放判定被遮挡而一直让位）。
 * viewport 加 `maximum-scale=1` 关掉这种自动放大；iOS 10 起 Safari 仍允许用户双指缩放。其它平台不动（Android 上它会禁掉缩放）。
 */
export function installNoFocusZoom(
	doc: Document = document,
	nav: Pick<Navigator, "userAgent" | "platform" | "maxTouchPoints"> = navigator,
): void {
	if (!isIosWebKit(nav)) return;
	const meta = doc.querySelector<HTMLMetaElement>('meta[name="viewport"]');
	if (meta) meta.content = withoutFocusZoom(meta.content);
}

const MIN_SCALE = /,?\s*minimum-scale\s*=\s*1\b/i;

/**
 * 下沉侧栏的根滚动模式（`lib/native-sink.ts`）里文档比视口宽（侧栏 + 卡片）：viewport 加 `minimum-scale=1`，
 * 免得 WebKit 为了装下整个文档把页面缩小。退出时去掉。重复调用幂等。
 */
export function setMinScale(on: boolean, doc: Document = document): void {
	const meta = doc.querySelector<HTMLMetaElement>('meta[name="viewport"]');
	if (!meta) return;
	const base = meta.content.replace(MIN_SCALE, "");
	meta.content = on ? `${base}, minimum-scale=1` : base;
}

const COARSE = "(pointer: coarse)";

function subscribeCoarse(cb: () => void) {
	const mq = window.matchMedia?.(COARSE);
	mq?.addEventListener("change", cb);
	return () => mq?.removeEventListener("change", cb);
}

/** 主指针是否为粗指针（触屏）：触屏按键条、相机附件、批准页「返回 App」按它显示。 */
export function useCoarsePointer(): boolean {
	return useSyncExternalStore(
		subscribeCoarse,
		() => window.matchMedia?.(COARSE).matches ?? false,
		() => false,
	);
}
