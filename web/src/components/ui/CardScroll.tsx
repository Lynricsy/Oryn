import { type ReactNode, useLayoutEffect, useRef } from "react";

/**
 * 限高卡片里唯一会滚的那一段：卡片装不下时它收缩并滚动，标题栏与底栏（`shrink-0` 的兄弟元素）始终可见。
 * 下面还有内容时底边渐隐（手机上滚动条平时不显示）。外层须是竖排弹性容器，而且不能是 `fieldset`：Chromium 里
 * `fieldset` 被压矮后，里面仍按原来的高度排版，底栏会被裁掉。
 */
export function CardScroll({
	inset = false,
	className = "",
	children,
}: {
	/** 外层已经留了左右边距：自己往外伸一点，焦点环不会被裁掉 */
	inset?: boolean;
	/** 内容的排版 */
	className?: string;
	children: ReactNode;
}): ReactNode {
	const box = useRef<HTMLDivElement>(null);
	const content = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = box.current;
		if (!el || !content.current) return;
		const update = () => {
			// 自己不滚时不拦：新版 Chromium 里 overscroll-contain 连不滚的容器也拦，外层页面就滚不动
			el.toggleAttribute("data-scrolls", el.scrollHeight > el.clientHeight + 1);
			el.toggleAttribute(
				"data-more",
				el.scrollTop + el.clientHeight < el.scrollHeight - 1,
			);
		};
		update();
		el.addEventListener("scroll", update, { passive: true });
		const ro =
			typeof ResizeObserver === "undefined" ? null : new ResizeObserver(update);
		ro?.observe(el);
		ro?.observe(content.current);
		return () => {
			el.removeEventListener("scroll", update);
			ro?.disconnect();
		};
	}, []);
	return (
		<div
			ref={box}
			data-card-scroll=""
			className={`min-h-0 overflow-y-auto data-[scrolls]:overscroll-contain data-[more]:[mask-image:linear-gradient(to_bottom,#000_calc(100%-2rem),transparent)] ${inset ? "-mx-3.5 -my-1 px-3.5 py-1" : "flex-1 px-4 py-3"}`}
		>
			<div ref={content} className={className}>
				{children}
			</div>
		</div>
	);
}
