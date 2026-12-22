/**
 * 「正在打字」的判断：助手请求跳转等会抢走焦点的动作先问一句。
 * 只记可编辑元素里的按键、输入与组字；软键盘和听写不一定有 keydown，所以也听 input。
 */
import { isTypingTarget } from "../components/artifacts/canvas/keys";

/** 停手这么久才算不在打字。 */
export const TYPING_IDLE_MS = 5_000;

let lastInputAt = Number.NEGATIVE_INFINITY;
/** 正在组字的元素；它被卸载时收不到 compositionend，所以记元素而不是布尔值。 */
let composingIn: EventTarget | null = null;

/** 在捕获阶段记录，页面里 `stopPropagation` 不影响。返回卸载函数。 */
export function installTypingTracking(): () => void {
	const onInput = (e: Event) => {
		if (isTypingTarget(e.target)) lastInputAt = performance.now();
	};
	const onStart = (e: Event) => {
		composingIn = e.target;
	};
	const onEnd = (e: Event) => {
		composingIn = null;
		onInput(e);
	};
	window.addEventListener("keydown", onInput, true);
	window.addEventListener("input", onInput, true);
	window.addEventListener("compositionstart", onStart, true);
	window.addEventListener("compositionend", onEnd, true);
	return () => {
		window.removeEventListener("keydown", onInput, true);
		window.removeEventListener("input", onInput, true);
		window.removeEventListener("compositionstart", onStart, true);
		window.removeEventListener("compositionend", onEnd, true);
		lastInputAt = Number.NEGATIVE_INFINITY;
		composingIn = null;
	};
}

/** 焦点在可编辑元素里，且正在组字或最近 5 秒内有输入。 */
export function isTyping(): boolean {
	const el = document.activeElement;
	return (
		isTypingTarget(el) &&
		(composingIn === el || performance.now() - lastInputAt < TYPING_IDLE_MS)
	);
}
