/**
 * 首页与线程页输入框共用的两件事：随内容长高（最高 40% 窗口高），以及切换放大编辑层时保住光标。
 */
import {
	type RefObject,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";

/** 放大编辑层的开合：两处的输入框不是同一个节点，切换前记下选区，换过去后聚焦并还原。 */
export function useExpandedInput(
	ref: RefObject<HTMLTextAreaElement | null>,
	onCaret: (at: number) => void,
): [expanded: boolean, toggle: (next: boolean) => void] {
	const [expanded, setExpanded] = useState(false);
	const kept = useRef<{ start: number; end: number } | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只由切换触发
	useLayoutEffect(() => {
		const sel = kept.current;
		const el = ref.current;
		if (!sel || !el) return;
		kept.current = null;
		el.focus({ preventScroll: true });
		el.setSelectionRange(sel.start, sel.end);
		onCaret(sel.start);
	}, [expanded]);
	return [
		expanded,
		(next) => {
			const el = ref.current;
			kept.current = el && {
				start: el.selectionStart,
				end: el.selectionEnd,
			};
			setExpanded(next);
		},
	];
}

/**
 * 按内容量高。最少几行由输入框自己的 `rows` 或最小高度决定；`overlay` 是叠在上面、可能比正文多占几行的提示文字。
 * 只是在后面接着写时不先写 height="auto"，避免多余的强制同步布局。
 */
export function useGrowingInput(
	ref: RefObject<HTMLTextAreaElement | null>,
	text: string,
	expanded: boolean,
	overlay?: { ref: RefObject<HTMLElement | null>; text: string },
	/** 收成一行（手机）：边距不同，切换后重新量 */
	line = false,
): void {
	// 开合右栏、旋转屏幕改变宽度后重新量高
	const [width, setWidth] = useState(0);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 切换放大层时输入框换了一个
	useEffect(() => {
		const el = ref.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setWidth(el.clientWidth));
		ro.observe(el);
		return () => ro.disconnect();
	}, [expanded]);

	const last = useRef({ text: "", over: "", width: 0, line: false, h: 0 });
	const overRef = overlay?.ref;
	const over = overlay?.text ?? "";
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		if (expanded) {
			// 放大编辑层里输入框铺满面板（CSS 定高）；收起后新输入框从头量一次
			el.style.height = "";
			last.current.h = 0;
			return;
		}
		const prev = last.current;
		const shrunk =
			!text.startsWith(prev.text) ||
			!over.startsWith(prev.over) ||
			width !== prev.width ||
			line !== prev.line ||
			text === "";
		if (shrunk || prev.h === 0) el.style.height = "auto";
		const content = Math.max(
			el.scrollHeight,
			overRef?.current?.scrollHeight ?? 0,
		);
		const h = Math.min(content, Math.round(window.innerHeight * 0.4));
		if (shrunk || h !== prev.h) el.style.height = `${h}px`;
		last.current = { text, over, width, line, h };
	}, [ref, overRef, text, over, expanded, width, line]);
}
