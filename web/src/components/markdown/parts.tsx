/** 对话与文档查看器共用的小部件：页内锚点链接、有序列表的起始编号。 */
import type { ComponentProps, ReactNode } from "react";
import { motionAllowed } from "../../lib/motion";

/**
 * 页内锚点（脚注、`#标题`）：在这一篇正文（最近的 `.md`）里找目标平滑滚过去，不开新窗口、不改地址。同一页有多篇正文
 * （转录）时 id 可能重复，所以按正文找。清洗给 id 加了 `user-content-` 前缀（防 DOM clobbering），作者写的两种都认。
 */
export function AnchorLink({
	href,
	children,
	...rest
}: ComponentProps<"a"> & { href: string }): ReactNode {
	return (
		<a
			{...rest}
			href={href}
			onClick={(e) => {
				const root = e.currentTarget.closest(".md");
				const id = CSS.escape(decodeURIComponent(href.slice(1)));
				const target =
					root?.querySelector(`[id="${id}"]`) ??
					root?.querySelector(`[id="user-content-${id}"]`);
				if (!target) return;
				e.preventDefault();
				target.scrollIntoView({
					block: "start",
					behavior: motionAllowed() ? "smooth" : "auto",
				});
			}}
		>
			{children}
		</a>
	);
}

/** 有序列表：编号由样式画（`md-ol` 计数器），`start` 改成计数器的起点。 */
export function MdOl({ start, children }: ComponentProps<"ol">): ReactNode {
	return (
		<ol
			start={start}
			style={
				typeof start === "number" && start !== 1
					? { counterReset: `md-ol ${start - 1}` }
					: undefined
			}
		>
			{children}
		</ol>
	);
}
