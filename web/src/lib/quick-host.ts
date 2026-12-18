/**
 * 快速提问小窗与壳之间的桥（桌面壳 bridge ≥ 19）：壳给 quick 窗口注入的 `__ORYN_HOST__` 带 `quick`（材质与圆角），
 * 小窗只有 `host_quick` 一个命令（外加外链），收 `{type: "quick", event: "show" | "hide"}` 事件。
 * 主窗口与浏览器里为 null。
 */
import { type FloatSurface, parseFloatSurface } from "./float-surface";
import { findInvoke, HOST_EVENT } from "./host";

export interface QuickShowEvent {
	/** 空闲多少分钟后再唤起回到输入条（0 = 从不）。 */
	resetMinutes: number;
}

export interface QuickHost {
	surface: FloatSurface;
	/** 页面已能接住唤起（身份已确认）。 */
	ready(): void;
	/** 页面形态与输入条高度（聊天段时高度忽略）。 */
	layout(mode: "bar" | "chat", height: number): void;
	hide(): void;
	/** 打开系统文件选择框之类会让窗口失焦的操作期间，失焦不收起。 */
	hold(on: boolean): void;
	startDrag(): void;
	/** 在主窗口打开站内路径；`hide` 为真时随后收起小窗。 */
	openMain(path: string, hide: boolean): void;
	onShow(cb: (e: QuickShowEvent) => void): () => void;
	onHide(cb: () => void): () => void;
}

/** 按注入的 window 判定（测试可传假 window）。 */
export function createQuickHost(win: Window): QuickHost | null {
	const meta = win.__ORYN_HOST__;
	if (meta?.kind !== "tauri") return null;
	const surface = parseFloatSurface(meta.quick);
	const invoke = findInvoke(win);
	if (!surface || !invoke) return null;
	const act = (action: Record<string, unknown>) => {
		invoke<void>("host_quick", { action }).catch((e: unknown) =>
			console.warn(`[quick] ${String(action.kind)} failed`, e),
		);
	};
	const listen = (
		event: "show" | "hide",
		cb: (d: Record<string, unknown>) => void,
	) => {
		const handler = (ev: Event) => {
			const d = (ev as CustomEvent<unknown>).detail as Record<
				string,
				unknown
			> | null;
			if (d && typeof d === "object" && d.type === "quick" && d.event === event)
				cb(d);
		};
		win.addEventListener(HOST_EVENT, handler);
		return () => win.removeEventListener(HOST_EVENT, handler);
	};
	return {
		surface,
		ready: () => act({ kind: "ready" }),
		layout: (mode, height) =>
			act({
				kind: "layout",
				mode,
				height,
				...(mode === "chat" &&
					!win.matchMedia?.("(prefers-reduced-motion: reduce)").matches && {
						animate: true,
					}),
			}),
		hide: () => act({ kind: "hide" }),
		hold: (on) => act({ kind: "hold", on }),
		startDrag: () => act({ kind: "startDrag" }),
		openMain: (path, hide) => act({ kind: "openMain", path, hide }),
		onShow: (cb) =>
			listen("show", (d) =>
				cb({
					resetMinutes:
						typeof d.resetMinutes === "number" && d.resetMinutes >= 0
							? d.resetMinutes
							: 0,
				}),
			),
		onHide: (cb) => listen("hide", () => cb()),
	};
}

/** 当前页面的小窗桥（不在小窗里为 null）。 */
export const quickHost: QuickHost | null = createQuickHost(
	typeof window === "undefined" ? ({} as Window) : window,
);
