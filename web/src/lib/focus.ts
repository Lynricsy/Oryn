/** 自动聚焦的分寸：主人正在别处打字、或开着弹层时，新出现的界面不抢焦点。 */
import { type RefObject, useLayoutEffect, useRef } from "react";
import { hasOpenLayer } from "./modal";

/**
 * 会接收按键输入的元素：输入框、富文本、终端与代码编辑器（内部是 textarea / contenteditable）、远程桌面画面，
 * 以及 iframe（焦点在它里面时外层看不到具体元素，按正在输入处理）。
 */
const TYPING =
	'input, textarea, select, [contenteditable]:not([contenteditable="false"]), [role="application"], iframe';

/**
 * 挂载时聚焦返回的 ref；焦点已在别的可输入元素里（含输入法组字中）、或开着别的弹层时不动：弹层的焦点常在一个普通
 * 元素上（快答浮层、菜单），被抢走后主人的按键会落到背后的输入框里。
 * 在 layout effect 里判断：同一次提交里被换下的旧输入框此时已移出文档，不会误当成正在输入。
 */
export function useFocusUnlessTyping<
	T extends HTMLElement,
>(): RefObject<T | null> {
	const ref = useRef<T>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		if (el && !document.activeElement?.closest(TYPING) && !hasOpenLayer(el))
			el.focus();
	}, []);
	return ref;
}
