/**
 * 屏幕圆角同心与移动壳安全区同步（M7）：
 * - 物理屏幕四角半径 `cornerRadii` 与原生容器加在 WebView 外的 `insets`（如 Android 软键盘底部 padding）：
 *   视口角上的同心半径 = max(0, 屏幕半径 − max(相邻两边 inset))，写到根元素的 `--device-r-tl/tr/bl/br`。
 *   贴边的浮层（抽屉、侧栏、底部弹层、输入坞）用 index.css 的 `.dc-*` 取
 *   max(自身令牌圆角, 视口角半径 − 与边缘的间距)；浏览器与桌面壳里变量恒为 0，视觉不变。
 * - 系统安全区 `safeArea`（Android edge-to-edge 下由壳上报的系统栏 + 刘海/挖孔 CSS px）：
 *   写到根元素的 `--host-safe-top/right/bottom/left`，由 index.css 的 `--safe-* = max(env(safe-area-inset-*), var(--host-safe-*))`
 *   统一消费，并通知 `useSafeTop()` 重读计算值。
 */
import {
	type CornerRadii,
	type DeviceGeometry,
	type EdgeInsets,
	type Host,
	type HostPlatform,
	parseGeometry,
} from "./host";
import { ROUND_SCALE } from "./squircle-geometry";
import { notifySafeAreaChange } from "./viewport";

export const DEVICE_CORNER_VARS = {
	tl: "--device-r-tl",
	tr: "--device-r-tr",
	bl: "--device-r-bl",
	br: "--device-r-br",
} as const;

export const HOST_SAFE_VARS = {
	top: "--host-safe-top",
	right: "--host-safe-right",
	bottom: "--host-safe-bottom",
	left: "--host-safe-left",
} as const;

/** 视口四角的同心半径：屏幕半径减去该角相邻两边 inset 的较大者，不小于 0。 */
export function viewportCornerRadii(g: DeviceGeometry): CornerRadii {
	const { cornerRadii: r, insets: i } = g;
	return {
		tl: Math.max(0, r.tl - Math.max(i.top, i.left)),
		tr: Math.max(0, r.tr - Math.max(i.top, i.right)),
		bl: Math.max(0, r.bl - Math.max(i.bottom, i.left)),
		br: Math.max(0, r.br - Math.max(i.bottom, i.right)),
	};
}

/** 贴边元素的角半径（同心公式，与 `.dc-*` 的 CSS 一致）：max(令牌, 视口角半径 − 间距)。 */
export function concentricRadius(
	token: number,
	viewportRadius: number,
	gap: number,
): number {
	return Math.max(token, viewportRadius - gap);
}

/** 把视口角半径写到根元素的 CSS 变量（整数 px）。 */
export function applyDeviceCorners(root: HTMLElement, g: DeviceGeometry): void {
	const r = viewportCornerRadii(g);
	for (const k of Object.keys(DEVICE_CORNER_VARS) as (keyof CornerRadii)[])
		root.style.setProperty(DEVICE_CORNER_VARS[k], `${Math.round(r[k])}px`);
}

/** 弹窗离屏幕边多远 */
const FLOAT_GAP = 8;
/** 屏幕圆角比它小就当直角屏，没有曲线可跟 */
const FLOAT_MIN_CORNER = 20;
/** 底部安全区比它高就是按键栏（安卓三个键），弹窗停在按键栏上面，挨不着屏幕的角；与 float-box.css 的 `--lift` 同一条线 */
const FLOAT_MAX_BAR = 40;
/** 弹窗自己的角（没有屏幕的角可跟时）和全站一样是超椭圆 */
const OWN_SHAPE = "superellipse(1.6)";

export interface FloatCorner {
	/** CSS 半径（px） */
	radius: number;
	shape: string;
}

/**
 * 浮着的弹窗挨着屏幕角的那个角：沿整个拐角到屏幕边都是 {@link FLOAT_GAP} 宽。屏幕是什么曲线，弹窗就用什么曲线：
 * - 安卓的屏幕角是圆弧，往里收 8 还是圆弧，半径正好少 8。
 * - iPhone 的是连续曲线，往里收以后不再是同一族曲线：半径 1.26 ×（r − 8）的 superellipse(1.41) 贴得最近，
 *   r 从 39 到 62 沿拐角和 8 最多差 0.2。不认 `corner-shape` 的系统组件用 1.01 ×（r − 8）的圆弧，最多差 0.5。
 * 直角屏返回 null。
 */
export function floatCorner(
	screen: number,
	platform: HostPlatform | null,
	shaped: boolean,
): FloatCorner | null {
	if (screen < FLOAT_MIN_CORNER) return null;
	const inner = screen - FLOAT_GAP;
	if (platform !== "ios") return { radius: inner, shape: "round" };
	return shaped
		? { radius: 1.26 * inner, shape: "superellipse(1.41)" }
		: { radius: 1.01 * inner, shape: "round" };
}

/**
 * 浮着的弹窗（ui/float-box.css）的圆角只在这里算，写到根元素：`--float-rl/rr` 左右两侧的半径、`--float-sl/sr` 曲线、
 * `--float-side` 底部按钮离两边多远、`--float-btn` 按钮圆角；`data-float-fit` 表示在跟着屏幕走。
 * 键盘弹出、按键栏、直角屏、浏览器里没有角可跟，全部清掉，弹窗用自己的 32。
 */
export function applyFloatCorners(
	root: HTMLElement,
	g: DeviceGeometry,
	platform: HostPlatform | null,
	shaped = typeof CSS !== "undefined" &&
		CSS.supports?.("corner-shape", "superellipse(1.41)"),
): void {
	const r = viewportCornerRadii(g);
	const onBar = (g.safeArea?.bottom ?? 0) > FLOAT_MAX_BAR;
	const left = onBar ? null : floatCorner(r.bl, platform, shaped);
	const right = onBar ? null : floatCorner(r.br, platform, shaped);
	const fit = left || right;
	root.toggleAttribute("data-float-fit", fit !== null);
	const own = shaped ? "var(--r-xl)" : `calc(var(--r-xl) * ${ROUND_SCALE})`;
	const vars: Record<string, string> = {
		"--float-rl": left ? `${left.radius.toFixed(1)}px` : own,
		"--float-rr": right ? `${right.radius.toFixed(1)}px` : own,
		"--float-sl": left?.shape ?? OWN_SHAPE,
		"--float-sr": right?.shape ?? OWN_SHAPE,
		// 屏幕越圆，按钮越往里让，不然会伸进拐角
		"--float-side": `${Math.max(16, Math.max(r.bl, r.br) - 40)}px`,
		"--float-btn":
			platform === "ios"
				? "20px"
				: `${Math.min(20, Math.max(12, Math.max(r.bl, r.br) - FLOAT_GAP - 16))}px`,
	};
	for (const [k, v] of Object.entries(vars))
		if (fit) root.style.setProperty(k, v);
		else root.style.removeProperty(k);
}

/** 把移动壳上报的系统安全区写到根元素 CSS 变量，并通知 `useSafeTop()` 刷新。 */
export function applyHostSafeArea(
	root: HTMLElement,
	safeArea: EdgeInsets | undefined,
): void {
	if (!safeArea) return;
	let changed = false;
	for (const k of Object.keys(HOST_SAFE_VARS) as (keyof EdgeInsets)[]) {
		const name = HOST_SAFE_VARS[k];
		const next = `${safeArea[k]}px`;
		if (root.style.getPropertyValue(name) !== next) {
			root.style.setProperty(name, next);
			changed = true;
		}
	}
	if (changed) notifySafeAreaChange();
}

/** 同时应用屏幕同心圆角、浮着的弹窗的圆角与宿主上报的系统安全区。 */
export function applyDeviceGeometry(
	root: HTMLElement,
	g: DeviceGeometry,
	platform: HostPlatform | null,
): void {
	applyDeviceCorners(root, g);
	applyFloatCorners(root, g, platform);
	applyHostSafeArea(root, g.safeArea);
}

/** 移动壳下安装：先取 `MobileInfo` 里的几何，之后跟随 `insets` 事件。其它宿主不做任何事。 */
export function installDeviceCorners(h: Host, root: HTMLElement): () => void {
	const mobile = h.mobile;
	if (!mobile) return () => {};
	let live = true;
	let gotEvent = false;
	const off = h.onInsets((g) => {
		gotEvent = true;
		applyDeviceGeometry(root, g, h.platform);
	});
	void mobile.info().then(
		(info) => {
			// 事件比初值新：已收到事件就不再用初值覆盖
			if (!live || gotEvent) return;
			const g = parseGeometry(info);
			if (g) applyDeviceGeometry(root, g, h.platform);
		},
		() => undefined,
	);
	return () => {
		live = false;
		off();
	};
}
