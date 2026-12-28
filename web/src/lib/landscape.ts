/**
 * 请系统把屏幕横过来（手机上放大桌面时用），不自己转画面：系统键盘只跟着系统方向走。
 * 两个 App 由壳转，锁着竖屏也行；网页只有安卓的 Chrome 做得到，而且要先进全屏。
 * 做不到的地方留在原来的方向，画面照样能用。
 */
import { useSyncExternalStore } from "react";
import { host } from "./host";
import { nativeSink, sinkRest } from "./native-sink";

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
	if (host.kind === "tauri") return !!host.mobile?.setOrientation;
	return (
		document.fullscreenEnabled === true &&
		typeof orientation()?.lock === "function" &&
		/android/i.test(navigator.userAgent)
	);
}

/** 转到指定方向；要在点击里调用（进全屏需要用户手势）。被拒绝时返回 false。 */
export async function turnTo(to: Orientation): Promise<boolean> {
	if (!canTurn()) return false;
	if (host.mobile?.setOrientation) {
		host.mobile.setOrientation(to);
		return true;
	}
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

/** 还给系统：解开方向，退出由 {@link turnTo} 进的全屏。 */
export function turnBack() {
	if (!canTurn()) return;
	if (host.mobile?.setOrientation) return host.mobile.setOrientation(null);
	orientation()?.unlock();
	if (document.fullscreenElement === document.documentElement)
		void document.exitFullscreen().catch(() => {});
}

/** 等系统开始转、等布局归位的最长时间：手机还横着拿时不会转，不能一直等 */
const TURN_MS = 500;
const SETTLE_MS = 1200;

/**
 * 还给系统，等转回竖屏、手机侧栏回到关闭位再调用 `done` 撤下铺满的画面：
 * 先撤的话，转屏途中会看到横屏的整页和一闪而过的侧栏。不是由这里转过去的（或已经竖着）就马上调用。
 */
export function turnBackThen(done: () => void) {
	const wait = canTurn() && isLandscape();
	turnBack();
	if (!wait) return done();
	const start = performance.now();
	const check = () => {
		const spent = performance.now() - start;
		const upright = !isLandscape();
		const settled =
			upright &&
			(!nativeSink.available() ||
				(nativeSink.engaged() && sinkRest(window) === "closed"));
		if (settled || spent >= SETTLE_MS || (!upright && spent >= TURN_MS)) done();
		else setTimeout(check, 50);
	};
	setTimeout(check, 50);
}

const isLandscape = (): boolean => {
	// iOS 按请求转屏之后 screen.orientation 有时停在旧值；键盘不改 innerHeight，直接看视口
	if (host.platform === "ios") return window.innerWidth > window.innerHeight;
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
