/**
 * 分享出去（M52 S1）：所有「分享…」入口唯一调用的函数。
 * - 壳里（bridge ≥ 14）走 `host.shareSheet`，由原生系统分享面板接手；壳里不调用 `navigator.share`
 *   （Android System WebView 不支持，WKWebView 的表现不一致）。
 * - 普通浏览器里 `navigator.canShare(data)` 为真时走 `navigator.share`。
 * - 其余情况（旧壳、Linux 壳、浏览器不支持、文件超出暂存上限、原生调用失败）打开自绘菜单
 *   （`components/share-sheet/ShareSheetFallback.tsx`：复制、保存、邮件、二维码）。
 */
import { createStore } from "zustand/vanilla";
import { host } from "./host";

export interface ShareSheetFile {
	name: string;
	blob: Blob;
}

export interface ShareSheetPayload {
	title?: string;
	text?: string;
	/** 只放 http(s) 链接 */
	url?: string;
	files?: ShareSheetFile[];
	/** 触发按钮的视口矩形：macOS 的 picker 与 iPad 的浮层据此定位 */
	anchor?: DOMRect;
}

export type ShareSheetResult = "shared" | "dismissed" | "fallback";

/** 壳暂存分享文件的上限（同壳的 `share_sheet.rs`）；超出时只给自绘菜单里的「保存」。 */
export const SHARE_MAX_FILES = 10;
export const SHARE_MAX_BYTES = 64 * 1024 * 1024;

/** 当前打开的自绘菜单；全局同时只有一个。 */
export const shareSheetStore = createStore<{
	pending: ShareSheetPayload | null;
}>(() => ({ pending: null }));

export function closeShareSheetFallback(): void {
	shareSheetStore.setState({ pending: null });
}

function withinStageLimits(files: ShareSheetFile[]): boolean {
	if (files.length > SHARE_MAX_FILES) return false;
	let total = 0;
	for (const f of files) total += f.blob.size;
	return total <= SHARE_MAX_BYTES;
}

function webShareData(p: ShareSheetPayload): ShareData {
	const data: ShareData = {};
	if (p.title) data.title = p.title;
	if (p.text) data.text = p.text;
	if (p.url) data.url = p.url;
	if (p.files?.length)
		data.files = p.files.map(
			(f) =>
				new File([f.blob], f.name, {
					type: f.blob.type || "application/octet-stream",
				}),
		);
	return data;
}

/** 交给系统分享面板；做不到时打开自绘菜单并返回 `fallback`。 */
export async function openShareSheet(
	p: ShareSheetPayload,
): Promise<ShareSheetResult> {
	const files = p.files ?? [];
	const stageable = withinStageLimits(files);
	if (host.kind === "tauri") {
		if (stageable) {
			const r = await host.shareSheet(p);
			if (r !== "unsupported") return r;
		}
	} else if (
		stageable &&
		typeof navigator !== "undefined" &&
		typeof navigator.share === "function" &&
		typeof navigator.canShare === "function"
	) {
		const data = webShareData(p);
		if (navigator.canShare(data)) {
			try {
				await navigator.share(data);
				return "shared";
			} catch (e) {
				// 用户关掉了面板；其它失败（权限、用户激活失效）退到自绘菜单
				if (e instanceof DOMException && e.name === "AbortError")
					return "dismissed";
			}
		}
	}
	shareSheetStore.setState({ pending: p });
	return "fallback";
}

/** 触发元素的视口矩形（事件目标不是元素时为 undefined）。 */
export function anchorOf(target: EventTarget | null | undefined) {
	return target instanceof Element ? target.getBoundingClientRect() : undefined;
}
