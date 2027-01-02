/**
 * 新版本换掉看得见的旧页面时，先不收点击和触摸：画面露出来之前，浏览器已经把点击交给新页面了，
 * 人还看着旧版，点下去会落到新版同一处的另一个按钮上。宁可丢这一下，不误点。
 * 键盘、滚动和页面脚本自己触发的都不挡。
 */
import type { Dom } from "./dom";

/** 画面露出后再等这么久：浏览器交出画面之后，显示器还要几帧才亮出来。 */
export const SETTLE_MS = 50;
/** 加载完了还没有内容绘制的通知（整页没有文字和图片）：再等这么久。 */
const BLANK_MS = 1000;

const GESTURE = [
	"pointerdown",
	"pointerup",
	"mousedown",
	"mouseup",
	"touchstart",
	"touchend",
	"click",
	"auxclick",
	"dblclick",
	"dragstart",
] as const;

/**
 * 要在页面脚本之前、别的监听之前装上。返回的函数收父页面的答复：`false` 是第一次打开或开着选择模式，立即放开；
 * 答复到之前先挡着。
 */
export function installArrival(dom: Dom): (replaced: boolean) => void {
	const { win, doc } = dom;
	const wait = win.setTimeout.bind(win);
	const clock = win.performance;
	const now = clock.now.bind(clock);
	let open = false;
	// 从按下起整下都不算，直到下一次按下；按着跨过换页的那一下，新页面只收得到松手，同样不算
	let dropping = true;

	const onGesture = (event: Event) => {
		if (!event.isTrusted) return;
		const { type } = event;
		if (type === "pointerdown") dropping = !open;
		if (!dropping) return;
		// 键盘触发的点击
		if (type === "click" && dom.detail(event as UIEvent) === 0) return;
		dom.stopImmediatePropagation(event);
		// 触摸与指针事件不取消，否则手指滚不动页面
		if (type[0] !== "p" && type[0] !== "t") dom.preventDefault(event);
	};
	for (let i = 0; i < GESTURE.length; i++)
		win.addEventListener(GESTURE[i] as string, onGesture, true);

	const release = () => {
		open = true;
	};
	let timed = false;
	/** `at` 是画面露出的时刻。通知可能晚到，晚到的部分算在余量里。 */
	const shown = (at: number) => {
		timed = true;
		wait(release, Math.max(0, at + SETTLE_MS - now()));
	};

	const Observer = (win as Window & typeof globalThis).PerformanceObserver;
	if (Observer?.supportedEntryTypes?.includes("paint")) {
		const observer = new Observer((list) => {
			for (const entry of list.getEntries()) {
				if (entry.name !== "first-contentful-paint") continue;
				observer.disconnect();
				shown(entry.startTime);
			}
		});
		observer.observe({ type: "paint", buffered: true });
		// 整页没有文字和图片时等不到这条通知。不能数帧：画面还压着没出来时，帧回调照样在跑
		win.addEventListener(
			"load",
			() =>
				wait(() => {
					if (!timed) release();
				}, BLANK_MS),
			{ once: true },
		);
	} else {
		const afterFrames = () => dom.frame(() => dom.frame(() => shown(now())));
		if (doc.readyState === "loading")
			doc.addEventListener("DOMContentLoaded", afterFrames, { once: true });
		else afterFrames();
	}

	return (replaced) => {
		if (replaced) return;
		open = true;
		dropping = false;
	};
}
