/**
 * 浮窗（快速提问小窗、托盘面板）的外观：壳在建窗时定下材质（macOS 毛玻璃、Windows 11 合成层模糊 `acrylic`、
 * 有合成器的 Linux 半透明玻璃，其余实色）与圆角，页面据此把根元素标成浮窗（`data-float`、`data-material`、
 * `--float-r`），`index.css` 里换成半透明令牌、透明 body。macOS 毛玻璃明暗跟随系统（材质本身随系统外观变化，
 * 跟 Oryn 主题会出现深色字压在浅色玻璃上）；其余的色调都是页面自己的底色（Windows 的模糊层不带色），跟随 Oryn 主题。
 * Windows 透明浮窗四周有一圈透明的阴影边（`inset`，`--float-inset`）：系统阴影配不上大圆角，阴影由页面画在这圈边里。
 */

export interface FloatSurface {
	material: "vibrancy" | "acrylic" | "glass" | "solid";
	radius: number;
	/** 窗口四周留给阴影的透明边（CSS px），面板画在内缩这么多的位置。 */
	inset: number;
}

const MATERIALS: readonly FloatSurface["material"][] = [
	"vibrancy",
	"acrylic",
	"glass",
	"solid",
];

/** 读壳给的外观（`__ORYN_HOST__.quick` 或托盘状态里的 `surface`）；形状不对为 null。 */
export function parseFloatSurface(v: unknown): FloatSurface | null {
	if (!v || typeof v !== "object") return null;
	const o = v as { material?: unknown; radius?: unknown; inset?: unknown };
	const material = MATERIALS.find((m) => m === o.material);
	if (!material) return null;
	return {
		material,
		radius:
			typeof o.radius === "number" && Number.isFinite(o.radius) && o.radius > 0
				? o.radius
				: 0,
		inset:
			typeof o.inset === "number" && Number.isFinite(o.inset) && o.inset > 0
				? o.inset
				: 0,
	};
}

/**
 * 点在阴影边上（面板之外、窗口之内）时调 `cb`：那圈边看着是桌面，点下去却被浮窗接住，当作点了窗口外面。
 * 弹层挂在 body 下但不在这圈边上，只认点中根元素本身。返回取消监听的函数。
 */
export function onFloatMargin(cb: () => void): () => void {
	const onDown = (e: PointerEvent) => {
		const t = e.target;
		if (
			t === document.documentElement ||
			t === document.body ||
			(t instanceof HTMLElement && t.id === "root")
		)
			cb();
	};
	document.addEventListener("pointerdown", onDown);
	return () => document.removeEventListener("pointerdown", onDown);
}

let followingSystem: (() => void) | null = null;

/** 明暗跟随系统（可重复调用：只挂一个监听）。 */
function followSystem(root: HTMLElement): void {
	if (followingSystem || typeof window.matchMedia !== "function") return;
	const q = window.matchMedia("(prefers-color-scheme: dark)");
	const apply = () => {
		root.dataset.theme = q.matches ? "dark" : "light";
	};
	apply();
	q.addEventListener("change", apply);
	followingSystem = () => q.removeEventListener("change", apply);
}

function stopFollowing(): void {
	followingSystem?.();
	followingSystem = null;
}

/**
 * 写 `<html data-float data-material>`、`--float-r` 与 `--float-inset`。macOS 毛玻璃（系统材质）时明暗改为跟随系统。
 * 须在 `installTheme()` 之后调用（覆盖它写下的明暗），可重复调用。
 */
export function installFloatSurface(s: FloatSurface): void {
	const root = document.documentElement;
	root.dataset.float = "";
	root.dataset.material = s.material;
	root.style.setProperty("--float-r", `${s.radius}px`);
	root.style.setProperty("--float-inset", `${s.inset}px`);
	if (s.material === "vibrancy") followSystem(root);
	else stopFollowing();
}

/**
 * 托盘面板用（本地页没有 Oryn 的主题存储）：macOS 毛玻璃跟随系统，其余按主页面推来的明暗；
 * 强调色写 `data-accent`（`teal` 是缺省色，删掉该属性）。
 */
export function applyFloatTheme(
	s: FloatSurface,
	theme: "light" | "dark" | undefined,
	accent: string | undefined,
): void {
	const root = document.documentElement;
	if (s.material === "vibrancy") followSystem(root);
	else {
		stopFollowing();
		if (theme) root.dataset.theme = theme;
	}
	if (!accent || accent === "teal") delete root.dataset.accent;
	else root.dataset.accent = accent;
}
