/**
 * 外观主题：明暗模式（跟随系统 / 浅色 / 深色）、主题色预设与壁纸，以及显示偏好（动效、透明、文字大小、对话宽度）。
 * 只存本机浏览器（localStorage `oryn.theme`），写到 `<html data-theme data-accent data-wallpaper>`；令牌值在 styles/tokens.css。
 * 显示偏好写成 `<html data-motion data-transparency>`（已解析的 reduce / full，见 lib/motion）与内联变量
 * `--text-scale`、`--conv-max-w`（默认档不写，取 tokens.css 的值）。
 * 自定义壁纸的图片另存 `oryn.wallpaper.image`（模糊后的 data URL，见 lib/wallpaper），经 `<html>` 的内联变量
 * `--wallpaper-image` 交给 `.shell-wash`；亮度分位 `tone` 写成 `--wp-lo / --wp-hi`，index.css 据此加厚壁纸上的纱。
 * `public/theme-init.js` 在首帧前按同样规则写一次，避免闪色。
 */
import { useStore } from "zustand";
import { createStore, type StoreApi } from "zustand/vanilla";
import { cssColor } from "../lib/css-color";
import {
	applyReduce,
	onSystemReduceChange,
	REDUCE_PREFS,
	type ReducePref,
} from "../lib/motion";
import { THEME_EVENT } from "../lib/theme-event";
import {
	clearWallpaperImage,
	readWallpaperImage,
	storeWallpaperImage,
	WALLPAPER_IMAGE_KEY,
	type WallpaperTone,
} from "../lib/wallpaper";

export type ThemeMode = "system" | "light" | "dark";
export const MODES = [
	"system",
	"light",
	"dark",
] as const satisfies readonly ThemeMode[];
export const ACCENTS = [
	"teal",
	"cobalt",
	"violet",
	"berry",
	"fox",
	"graphite",
] as const;
export type AccentName = (typeof ACCENTS)[number];
export const WALLPAPERS = ["aurora", "waves", "grain", "custom"] as const;
export type WallpaperName = (typeof WALLPAPERS)[number];
/** 文字大小三档的系数：作用于根字号，也乘到终端与代码编辑器的字号上 */
export const TEXT_SCALE = { s: 0.9, m: 1, l: 1.125 } as const;
export type TextScale = keyof typeof TEXT_SCALE;
export const TEXT_SCALES = ["s", "m", "l"] as const satisfies TextScale[];
/** 对话正文与输入坞的最大宽度 */
const CONV_MAX_W = { standard: "48rem", wide: "64rem", full: "none" } as const;
export type ConvWidth = keyof typeof CONV_MAX_W;
export const CONV_WIDTHS = [
	"standard",
	"wide",
	"full",
] as const satisfies ConvWidth[];
export const THEME_KEY = "oryn.theme";

export interface StoredTheme {
	mode: ThemeMode;
	accent: AccentName;
	wallpaper: WallpaperName;
	/** 自定义壁纸的亮度分位，仅 wallpaper=custom 时有意义 */
	tone?: WallpaperTone;
	motion: ReducePref;
	transparency: ReducePref;
	textScale: TextScale;
	convWidth: ConvWidth;
}

/** 显示偏好：与配色无关，改动时不派发 THEME_EVENT */
export type DisplayPrefs = Pick<
	StoredTheme,
	"motion" | "transparency" | "textScale" | "convWidth"
>;

export interface ThemeState extends StoredTheme {
	/**
	 * 壁纸选择代次（不持久化）：每次选择壁纸（内置、自定义、移除、开始上传）加一。
	 * 上传是异步的，完成时代次没变才应用，免得覆盖用户上传途中做的新选择。
	 */
	wallpaperGen: number;
	setMode(m: ThemeMode): void;
	setAccent(a: AccentName): void;
	/** 选内置壁纸；选 custom 时本机须已有图片，否则忽略 */
	setWallpaper(w: WallpaperName): void;
	/** 开始一次自定义壁纸上传，返回它的代次，交给完成时的 {@link ThemeState.setCustomWallpaper} */
	beginWallpaperUpload(): number;
	/**
	 * 存入处理好的图片并切到 custom；存储失败抛 WallpaperStorageError，状态不变。
	 * 传了 `gen` 且之后已有新的壁纸选择时什么也不做，返回 false。
	 */
	setCustomWallpaper(url: string, tone: WallpaperTone, gen?: number): boolean;
	/** 删除图片并回到默认壁纸 */
	removeCustomWallpaper(): void;
	cycleMode(): void;
	setDisplay(patch: Partial<DisplayPrefs>): void;
}

const DEFAULT = {
	mode: "system",
	accent: "teal",
	wallpaper: "aurora",
	motion: "system",
	transparency: "system",
	textScale: "m",
	convWidth: "standard",
} as const satisfies StoredTheme;

function oneOf<T extends string>(
	allowed: readonly T[],
	v: unknown,
	fallback: T,
): T {
	return allowed.find((a) => a === v) ?? fallback;
}

function isTone(v: unknown): v is WallpaperTone {
	return (
		Array.isArray(v) &&
		v.length === 2 &&
		v.every((x) => typeof x === "number" && x >= 0 && x <= 1)
	);
}

/** 解析存储值；非法 JSON 或字段逐项回落默认（旧数据缺少的字段取默认值）。 */
export function parseTheme(raw: string | null): StoredTheme {
	if (!raw) return { ...DEFAULT };
	try {
		const v: unknown = JSON.parse(raw);
		if (!v || typeof v !== "object") return { ...DEFAULT };
		const o = v as Record<string, unknown>;
		const out: StoredTheme = {
			mode: oneOf(MODES, o.mode, DEFAULT.mode),
			accent: oneOf(ACCENTS, o.accent, DEFAULT.accent),
			wallpaper: oneOf(WALLPAPERS, o.wallpaper, DEFAULT.wallpaper),
			motion: oneOf(REDUCE_PREFS, o.motion, DEFAULT.motion),
			transparency: oneOf(REDUCE_PREFS, o.transparency, DEFAULT.transparency),
			textScale: oneOf(TEXT_SCALES, o.textScale, DEFAULT.textScale),
			convWidth: oneOf(CONV_WIDTHS, o.convWidth, DEFAULT.convWidth),
		};
		if (isTone(o.tone)) out.tone = o.tone;
		return out;
	} catch {
		return { ...DEFAULT };
	}
}

export function resolveMode(
	mode: ThemeMode,
	prefersDark: boolean,
): "light" | "dark" {
	if (mode === "system") return prefersDark ? "dark" : "light";
	return mode;
}

function darkQuery(): MediaQueryList | null {
	if (typeof window === "undefined" || typeof window.matchMedia !== "function")
		return null;
	return window.matchMedia("(prefers-color-scheme: dark)");
}

/**
 * 把主题写到根元素并同步 `<meta name="theme-color">`，然后派发 THEME_EVENT。
 * custom 壁纸在本机没有图片时按 aurora 写。
 */
export function applyTheme(
	mode: ThemeMode,
	accent: AccentName,
	wallpaper: WallpaperName = DEFAULT.wallpaper,
	tone?: WallpaperTone,
	deferMeta = false,
): void {
	if (typeof document === "undefined") return;
	const root = document.documentElement;
	const resolvedMode = resolveMode(mode, darkQuery()?.matches ?? false);
	if (root.dataset.theme !== resolvedMode) root.dataset.theme = resolvedMode;
	if (accent === "teal") {
		if (root.dataset.accent !== undefined) delete root.dataset.accent;
	} else if (root.dataset.accent !== accent) {
		root.dataset.accent = accent;
	}
	const image = wallpaper === "custom" ? readWallpaperImage() : null;
	if (image) {
		const nextUrl = `url("${image}")`;
		if (root.style.getPropertyValue("--wallpaper-image") !== nextUrl)
			root.style.setProperty("--wallpaper-image", nextUrl);
		root.style.setProperty("--wp-lo", String(tone?.[0] ?? 0.5));
		root.style.setProperty("--wp-hi", String(tone?.[1] ?? 0.5));
	} else if (root.style.getPropertyValue("--wallpaper-image")) {
		for (const p of ["--wallpaper-image", "--wp-lo", "--wp-hi"])
			root.style.removeProperty(p);
	}
	const resolvedWp =
		wallpaper === "custom" && !image ? DEFAULT.wallpaper : wallpaper;
	if (root.dataset.wallpaper !== resolvedWp)
		root.dataset.wallpaper = resolvedWp;
	const syncMeta = () => {
		const meta = document.querySelector<HTMLMetaElement>(
			'meta[name="theme-color"]',
		);
		if (meta) meta.content = cssColor("--bg", meta.content || "#eef0f4");
	};
	// 冷启动首次安装时把 getComputedStyle + canvas 读回推迟到下一帧，不阻塞 boot 挂载
	if (deferMeta && typeof requestAnimationFrame === "function")
		requestAnimationFrame(syncMeta);
	else syncMeta();
	window.dispatchEvent(new Event(THEME_EVENT));
}

/** 把显示偏好写到根元素：动效与透明解析成 reduce / full，文字大小与对话宽度写内联变量（默认档删掉）。 */
export function applyDisplay(p: DisplayPrefs): void {
	if (typeof document === "undefined") return;
	applyReduce(p.motion, p.transparency);
	const { style } = document.documentElement;
	if (p.textScale === DEFAULT.textScale) style.removeProperty("--text-scale");
	else style.setProperty("--text-scale", String(TEXT_SCALE[p.textScale]));
	if (p.convWidth === DEFAULT.convWidth) style.removeProperty("--conv-max-w");
	else style.setProperty("--conv-max-w", CONV_MAX_W[p.convWidth]);
}

/** 本机存的主题；localStorage 不可用（隐私模式）时为 null。 */
function load(): StoredTheme | null {
	let stored: StoredTheme;
	try {
		stored = parseTheme(globalThis.localStorage?.getItem(THEME_KEY) ?? null);
	} catch {
		return null;
	}
	// 图片被清掉（或从未存成）时不停在 custom
	if (stored.wallpaper === "custom" && !readWallpaperImage())
		return { ...stored, wallpaper: DEFAULT.wallpaper, tone: undefined };
	return stored;
}

/** 存下来了返回 true。 */
function save(s: StoredTheme): boolean {
	const stored: StoredTheme = {
		mode: s.mode,
		accent: s.accent,
		wallpaper: s.wallpaper,
		tone: s.tone,
		motion: s.motion,
		transparency: s.transparency,
		textScale: s.textScale,
		convWidth: s.convWidth,
	};
	try {
		globalThis.localStorage?.setItem(THEME_KEY, JSON.stringify(stored));
		return true;
	} catch {
		// 隐私模式、配额满：只在本页生效
		return false;
	}
}

const NEXT_MODE: Record<ThemeMode, ThemeMode> = {
	system: "light",
	light: "dark",
	dark: "system",
};

export const themeStore: StoreApi<ThemeState> = createStore<ThemeState>(
	(set, get) => {
		let saved = true;
		// 基于最新的存储值合并：别的标签页刚改过、本页还没收到 storage 事件时不把它写回去。上次没存成的以本页为准
		const commit = (patch: Partial<StoredTheme>) => {
			set({ ...(saved ? load() : null), ...patch });
			saved = save(get());
		};
		const nextGen = () => {
			const wallpaperGen = get().wallpaperGen + 1;
			set({ wallpaperGen });
			return wallpaperGen;
		};
		return {
			...(load() ?? DEFAULT),
			wallpaperGen: 0,
			setMode: (mode) => commit({ mode }),
			setAccent: (accent) => commit({ accent }),
			setWallpaper(wallpaper) {
				if (wallpaper === "custom" && !readWallpaperImage()) return;
				nextGen();
				commit({ wallpaper });
			},
			beginWallpaperUpload: nextGen,
			setCustomWallpaper(url, tone, gen) {
				if (gen !== undefined && gen !== get().wallpaperGen) return false;
				storeWallpaperImage(url);
				nextGen();
				commit({ wallpaper: "custom", tone });
				return true;
			},
			removeCustomWallpaper() {
				clearWallpaperImage();
				nextGen();
				commit({ wallpaper: DEFAULT.wallpaper, tone: undefined });
			},
			cycleMode() {
				get().setMode(NEXT_MODE[get().mode]);
			},
			setDisplay: commit,
		};
	},
);

export function useTheme<T>(selector: (s: ThemeState) => T): T {
	return useStore(themeStore, selector);
}

/** 当前文字大小的系数，给不随根字号走的地方（xterm）用。 */
export function textScaleFactor(): number {
	return TEXT_SCALE[themeStore.getState().textScale];
}

let installed = false;

/** 渲染前调用一次：应用当前主题，订阅 store、别的标签页的改动与系统明暗、减少动效 / 透明的变化。 */
export function installTheme(): void {
	if (installed) return;
	installed = true;
	const apply = (s: StoredTheme, deferMeta = false) =>
		applyTheme(s.mode, s.accent, s.wallpaper, s.tone, deferMeta);
	applyDisplay(themeStore.getState());
	apply(themeStore.getState(), true);
	themeStore.subscribe((s, prev) => {
		if (
			s.mode !== prev.mode ||
			s.accent !== prev.accent ||
			s.wallpaper !== prev.wallpaper ||
			s.tone !== prev.tone
		)
			apply(s);
		if (
			s.motion !== prev.motion ||
			s.transparency !== prev.transparency ||
			s.textScale !== prev.textScale ||
			s.convWidth !== prev.convWidth
		)
			applyDisplay(s);
	});
	// 只在别的标签页写入时触发；key 为 null 是整个清空。自定义壁纸的图片另存一项，换图后主题值可能没变
	window.addEventListener("storage", (e) => {
		if (e.key === THEME_KEY || e.key === null) {
			const stored = load();
			if (stored) themeStore.setState({ tone: undefined, ...stored });
		} else if (e.key === WALLPAPER_IMAGE_KEY) apply(themeStore.getState());
	});
	onSystemReduceChange(() => applyDisplay(themeStore.getState()));
	darkQuery()?.addEventListener("change", () => {
		const s = themeStore.getState();
		if (s.mode === "system") apply(s);
	});
}
