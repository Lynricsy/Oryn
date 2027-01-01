/**
 * 请系统把屏幕横过来（手机上放大桌面时用），不自己转画面：系统键盘只跟着系统方向走。
 * 网页只有安卓的 Chrome 做得到，而且要先进全屏；做不到的地方留在原来的方向，画面照样能用。
 */
import { useSyncExternalStore } from "react";
import { host } from "./host";

type Orientation = "landscape" | "portrait";
/** `lock` 不在 TS 的 DOM 类型里（iOS 没有） */
type Lockable = ScreenOrientation & {
	lock?: (to: Orientation) => Promise<void>;
};

const orientation = (): Lockable | undefined =>
	typeof screen === "undefined"
		? undefined
		: (screen.orientation as Lockable | undefined);

/** 能不能请系统转：不能时没有「横屏」「竖屏」按钮。 */
export function canTurn(): boolean {
	return (
		host.kind !== "tauri" &&
		document.fullscreenEnabled === true &&
		typeof orientation()?.lock === "function" &&
		/android/i.test(navigator.userAgent)
	);
}

/** 转到指定方向；要在点击里调用（进全屏需要用户手势）。被拒绝时返回 false。 */
export async function turnTo(to: Orientation): Promise<boolean> {
	if (!canTurn()) return false;
	try {
		if (!document.fullscreenElement)
			await document.documentElement.requestFullscreen({
				navigationUI: "hide",
			});
		await orientation()?.lock?.(to);
		return true;
	} catch {
		return false;
	}
}

/** 手机（横着竖着都算）；平板够大，放大桌面时不转。 */
export function isPhone(): boolean {
	return (
		Math.min(window.innerWidth, window.innerHeight) < 600 &&
		(window.matchMedia?.("(pointer: coarse)").matches ?? false)
	);
}

/** 共用一个监听：各处在同一次更新里一起换，拦返回的从页面守卫交给对话框时中间不空着。 */
const phoneWatchers = new Set<() => void>();
const phoneChanged = () => {
	for (const cb of phoneWatchers) cb();
};

function watchPhone(cb: () => void): () => void {
	if (phoneWatchers.size === 0) window.addEventListener("resize", phoneChanged);
	phoneWatchers.add(cb);
	return () => {
		phoneWatchers.delete(cb);
		if (phoneWatchers.size === 0)
			window.removeEventListener("resize", phoneChanged);
	};
}

/** 同 {@link isPhone}，窗口大小变了（折叠屏开合）跟着变。 */
export function usePhone(): boolean {
	return useSyncExternalStore(watchPhone, isPhone, () => false);
}

/** 还给系统：解开方向，退出由 {@link turnTo} 进的全屏。 */
export function turnBack() {
	if (!canTurn()) return;
	orientation()?.unlock();
	if (document.fullscreenElement === document.documentElement)
		void document.exitFullscreen().catch(() => {});
}

const isLandscape = (): boolean => {
	// 键盘弹出会让竖屏的视口变得比高还宽：优先问屏幕方向
	const type = orientation()?.type;
	if (type) return type.startsWith("landscape");
	return window.matchMedia?.("(orientation: landscape)").matches ?? false;
};

function subscribe(cb: () => void): () => void {
	const o = orientation();
	o?.addEventListener?.("change", cb);
	window.addEventListener("resize", cb);
	return () => {
		o?.removeEventListener?.("change", cb);
		window.removeEventListener("resize", cb);
	};
}

export function useLandscape(): boolean {
	return useSyncExternalStore(subscribe, isLandscape, () => false);
}
