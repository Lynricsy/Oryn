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
	applyFloatCorners(root, r, "round");
}

/** 浮着的弹窗离屏幕边的缝 */
const FLOAT_GAP = 8;
/** 比它小的按直角屏算：没有圆角可跟 */
const FLOAT_MIN = 20;

/**
 * 离屏幕边 8 浮着的弹窗（ui/action-panel.css 的 `.float-sheet`）左右两侧的圆角：拐角处的缝要和直边一样宽。
 * - 圆弧屏（Android）：同心圆，半径减去缝宽。
 * - 连续曲线的屏（iPhone）：曲线的等距线不是缩小一圈的同一条曲线，按屏幕圆角 39 到 62 拟合出 1.26 倍、superellipse(1.41)，
 *   沿整个拐角和 8 最多差 0.2；WebView 不认 `corner-shape` 时用圆弧代替，1.01 倍，iOS 27.2 上量到最多差 0.8。
 *   系统网页支持以后自动换成连续曲线，那时重量一次缝宽。
 * 没有圆角可跟的一侧（直角屏、iPhone Duo 合上时靠铰链那侧、按键栏把底边顶上来）用弹窗自己的缺省圆角。
 */
export function applyFloatCorners(
	root: HTMLElement,
	r: Pick<CornerRadii, "bl" | "br">,
	curve: "round" | "continuous",
	shapes: boolean = CSS.supports("corner-shape", "superellipse(1.41)"),
): void {
	const [k, shape] =
		curve === "round"
			? [1, "round"]
			: shapes
				? [1.26, "superellipse(1.41)"]
				: [1.01, "round"];
	const set = (name: string, value: string | null) =>
		value === null
			? root.style.removeProperty(name)
			: root.style.setProperty(name, value);
	const sides = [
		["l", r.bl],
		["r", r.br],
	] as const;
	// 不认 corner-shape 的引擎会把所有圆角乘一个系数（squircle-fallback.ts），已经是圆弧的要关掉它；
	// 那时缺省圆角的一侧自己乘上
	const arc = shape === "round" && sides.some(([, v]) => v >= FLOAT_MIN);
	set("--sheet-sq", arc ? "1" : null);
	for (const [side, radius] of sides) {
		const follow = radius >= FLOAT_MIN;
		set(
			`--sheet-r-${side}`,
			follow
				? `${Math.round((radius - FLOAT_GAP) * k * 10) / 10}px`
				: arc
					? `calc(var(--r-xl) * ${ROUND_SCALE.toFixed(4)})`
					: null,
		);
		set(`--sheet-shape-${side}`, follow || arc ? shape : null);
	}
	// 屏幕越圆，里面的内容离两边越远，角上的缝才不变窄
	root.style.setProperty(
		"--sheet-inner",
		`${Math.max(0, Math.round(Math.max(r.bl, r.br) - FLOAT_GAP))}px`,
	);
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

/** 同时应用屏幕同心圆角与宿主上报的系统安全区。 */
export function applyDeviceGeometry(
	root: HTMLElement,
	g: DeviceGeometry,
): void {
	applyDeviceCorners(root, g);
	applyHostSafeArea(root, g.safeArea);
}

/** 移动壳下安装：先取 `MobileInfo` 里的几何，之后跟随 `insets` 事件。其它宿主不做任何事。 */
export function installDeviceCorners(h: Host, root: HTMLElement): () => void {
	const mobile = h.mobile;
	if (!mobile) return () => {};
	let live = true;
	let gotEvent = false;
	// iPhone 的屏幕是连续曲线，`.dc-*` 的「减去间距」只对圆弧成立：先只让浮着的弹窗跟，贴边的浮层保持原样
	const apply = (g: DeviceGeometry) =>
		h.platform === "ios"
			? applyFloatCorners(root, viewportCornerRadii(g), "continuous")
			: applyDeviceGeometry(root, g);
	const off = h.onInsets((g) => {
		gotEvent = true;
		apply(g);
	});
	void mobile.info().then(
		(info) => {
			// 事件比初值新：已收到事件就不再用初值覆盖
			if (!live || gotEvent) return;
			const g = parseGeometry(info);
			if (g) apply(g);
		},
		() => undefined,
	);
	return () => {
		live = false;
		off();
	};
}
