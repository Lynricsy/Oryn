/**
 * 共享时钟与页面可见性暂停：
 * - 页面不可见（后台标签页、最小化桌面窗口）时在 <html> 上挂 `data-page-hidden`，全局暂停所有 CSS 动画；
 * - 同一周期（1s / 30s / 60s 等）的组件共享同一个定时器，切回可见时立即对齐一次，后台零空转。
 */
import { useCallback, useRef, useSyncExternalStore } from "react";

let visibilityInstalled = false;
const visibilityListeners = new Set<() => void>();

export function isPageHidden(): boolean {
	return (
		typeof document !== "undefined" && document.visibilityState === "hidden"
	);
}

function syncHiddenAttr() {
	if (typeof document === "undefined") return;
	const hidden = isPageHidden();
	if (hidden) document.documentElement.dataset.pageHidden = "";
	else delete document.documentElement.dataset.pageHidden;
}

export function installVisibilityTracking(): void {
	if (visibilityInstalled || typeof document === "undefined") return;
	visibilityInstalled = true;
	syncHiddenAttr();
	document.addEventListener("visibilitychange", () => {
		syncHiddenAttr();
		for (const fn of visibilityListeners) fn();
	});
}

interface Bucket {
	now: number;
	timer: ReturnType<typeof setInterval> | null;
	listeners: Set<() => void>;
}

const buckets = new Map<number, Bucket>();

function startBucket(ms: number, b: Bucket) {
	if (b.timer !== null || b.listeners.size === 0 || isPageHidden()) return;
	b.timer = setInterval(() => {
		if (isPageHidden()) {
			stopBucket(b);
			return;
		}
		b.now = Date.now();
		for (const fn of b.listeners) fn();
	}, ms);
}

function stopBucket(b: Bucket) {
	if (b.timer === null) return;
	clearInterval(b.timer);
	b.timer = null;
}

visibilityListeners.add(() => {
	const hidden = isPageHidden();
	for (const [ms, b] of buckets) {
		if (hidden) {
			stopBucket(b);
		} else if (b.listeners.size > 0) {
			b.now = Date.now();
			for (const fn of b.listeners) fn();
			startBucket(ms, b);
		}
	}
});

function getBucket(ms: number): Bucket {
	let b = buckets.get(ms);
	if (!b) {
		b = { now: Date.now(), timer: null, listeners: new Set() };
		buckets.set(ms, b);
	}
	return b;
}

/**
 * 订阅按 `intervalMs` 节拍推进的时间戳；`active=false` 时不订阅不定时。
 * 多个组件共享同一周期的单个 `setInterval`，页面隐藏时自动暂停。
 */
export function useSharedClock(intervalMs: number, active = true): number {
	installVisibilityTracking();
	const inactiveNow = useRef<number>(0);
	if (!active && inactiveNow.current === 0) inactiveNow.current = Date.now();
	const subscribe = useCallback(
		(onStoreChange: () => void) => {
			if (!active) return () => {};
			const b = getBucket(intervalMs);
			// 首位订阅者加入时对齐当前时间，避免读到上一个周期残留的旧值
			if (b.listeners.size === 0) b.now = Date.now();
			b.listeners.add(onStoreChange);
			startBucket(intervalMs, b);
			return () => {
				b.listeners.delete(onStoreChange);
				if (b.listeners.size === 0) stopBucket(b);
			};
		},
		[intervalMs, active],
	);
	const getSnapshot = useCallback(() => {
		if (!active) return inactiveNow.current;
		const b = getBucket(intervalMs);
		return b.now;
	}, [intervalMs, active]);
	return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
