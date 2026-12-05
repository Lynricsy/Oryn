/**
 * 锚定浮层（下拉菜单、选项弹层、小面板）的统一外壳。
 *
 * - 进顶层（Popover API `popover="manual"`）：不被祖先的 overflow 裁切，也不受任何层叠上下文的 z-index 影响；
 *   DOM 仍留在原处，外点判定（`contains`）、对话框的焦点圈、React 事件冒泡都不变。不支持 Popover API 时退化为 fixed + z-60。
 * - 按锚点（缺省 = DOM 父元素）定位：`side` 一侧放不下且另一侧更宽时翻面；横向夹在视口内；最大高度不超过该侧可用空间。
 * - 玻璃底（`.glass::before`）画在不滚动的外壳上，内容在内层滚动：滚动时模糊底不会跟着滚走。
 *
 * 开合、外点关闭、键盘由调用方负责；本组件只管「放在哪、画成什么」。
 */
import {
	type HTMLAttributes,
	type ReactNode,
	type Ref,
	type RefObject,
	useImperativeHandle,
	useLayoutEffect,
	useRef,
} from "react";

const EDGE = 8;
const SUPPORTS_POPOVER =
	typeof HTMLElement !== "undefined" && "showPopover" in HTMLElement.prototype;

export interface FloatingProps extends HTMLAttributes<HTMLDivElement> {
	/** 优先展开的一侧；放不下时自动翻到另一侧 */
	side?: "top" | "bottom";
	/** 与锚点左缘（start）或右缘（end）对齐，或横向撑满锚点宽度（stretch） */
	align?: "start" | "end" | "stretch";
	/** 与锚点的间距（px） */
	gap?: number;
	/** 锚点；缺省取 DOM 父元素 */
	anchor?: RefObject<Element | null>;
	/** 最大高度上限（px）；实际还会被该侧可用空间压低 */
	maxHeight?: number;
	/** 内层滚动区的类名（列表的内边距写在这里，滚动条才贴边） */
	bodyClassName?: string;
	/** 由调用方自己排版（如头部固定 + 列表滚动的 flex 列），不包内层滚动区 */
	bare?: boolean;
	/** 进场位移动画（`pop-in`）；悬停出现的浮层传 false（悬停不加入场动画） */
	motion?: boolean;
	/** 内层滚动区的 `data-testid`（截图的溢出断言量的是真正的滚动体）；`bare` 时无效 */
	bodyTestId?: string;
	ref?: Ref<HTMLDivElement | null>;
	children: ReactNode;
}
/** position:fixed 的实际包含块：最近一个让 fixed 后代相对它定位的祖先；没有则为 null（相对视口）。 */
function fixedContainingBlock(el: HTMLElement): HTMLElement | null {
	for (
		let e = el.parentElement;
		e && e !== document.documentElement;
		e = e.parentElement
	) {
		const s = getComputedStyle(e);
		if (
			s.transform !== "none" ||
			// 独立变换属性同样建立包含块（手机下沉卡片 .sink-card 用的就是 translate）
			(s.translate && s.translate !== "none") ||
			(s.rotate && s.rotate !== "none") ||
			(s.scale && s.scale !== "none") ||
			s.perspective !== "none" ||
			s.filter !== "none" ||
			(s.backdropFilter && s.backdropFilter !== "none") ||
			/paint|layout|strict|content/.test(s.contain) ||
			/transform|perspective|filter/.test(s.willChange) ||
			(s.containerType && s.containerType !== "normal")
		)
			return e;
	}
	return null;
}

function place(
	el: HTMLDivElement,
	anchorEl: Element,
	side: "top" | "bottom",
	align: "start" | "end" | "stretch",
	gap: number,
	cap: number,
) {
	const a = anchorEl.getBoundingClientRect();
	const vw = document.documentElement.clientWidth;
	const vh = window.innerHeight;
	if (align === "stretch")
		el.style.width = `${Math.min(a.width, vw - 2 * EDGE)}px`;
	el.style.maxHeight = `${cap}px`;
	const natural = el.offsetHeight;
	const below = vh - a.bottom - gap - EDGE;
	const above = a.top - gap - EDGE;
	let s = side;
	if (s === "bottom" && natural > below && above > below) s = "top";
	else if (s === "top" && natural > above && below > above) s = "bottom";
	el.style.maxHeight = `${Math.max(Math.min(cap, s === "bottom" ? below : above), 96)}px`;
	const h = el.offsetHeight;
	const w = el.offsetWidth;
	const left = align === "end" ? a.right - w : a.left;
	// 退化路径（无 Popover API，如 iOS 15/16、macOS 12 的 WebKit）：fixed 元素若有 transform / filter / contain 等祖先，
	// 定位基准就变成那个祖先而不是视口（如手机下沉卡片平移时），换算回它的坐标系
	const cb = SUPPORTS_POPOVER ? null : fixedContainingBlock(el);
	const r = cb?.getBoundingClientRect();
	const dx = cb && r ? r.left + cb.clientLeft - cb.scrollLeft : 0;
	const dy = cb && r ? r.top + cb.clientTop - cb.scrollTop : 0;
	el.style.left = `${Math.round(Math.min(Math.max(left, EDGE), vw - EDGE - w) - dx)}px`;
	el.style.top = `${Math.round((s === "bottom" ? a.bottom + gap : a.top - gap - h) - dy)}px`;
	el.dataset.side = s;
}

export function Floating({
	side = "bottom",
	align = "start",
	gap = 4,
	anchor,
	maxHeight = 320,
	bodyClassName = "",
	bare = false,
	motion = true,
	bodyTestId,
	className = "",
	ref,
	children,
	...rest
}: FloatingProps): ReactNode {
	const el = useRef<HTMLDivElement>(null);
	useImperativeHandle(ref, () => el.current as HTMLDivElement);
	useLayoutEffect(() => {
		const node = el.current;
		const anchorEl = anchor?.current ?? node?.parentElement;
		if (!node || !anchorEl) return;
		if (SUPPORTS_POPOVER && !node.matches(":popover-open")) node.showPopover();
		// 首帧同步定位：显示前就落在正确位置，进入动画不从视口中央飞过来
		place(node, anchorEl, side, align, gap, maxHeight);
		// 事件驱动定位（ResizeObserver + scroll + resize），静止时零 rAF 空转；
		// 仅在锚点祖先真正发生 CSS 过渡/动画（下沉卡片滑动、胶囊进出）时短暂逐帧跟随，结束即停。
		let last = "";
		let frame = 0;
		let animUntil = 0;
		const sync = () => {
			const a = anchorEl.getBoundingClientRect();
			const c = SUPPORTS_POPOVER
				? undefined
				: fixedContainingBlock(node)?.getBoundingClientRect();
			const key = `${a.left},${a.top},${a.width},${a.height},${c?.left},${c?.top},${window.innerWidth},${window.innerHeight}`;
			if (key !== last) {
				last = key;
				place(node, anchorEl, side, align, gap, maxHeight);
			}
		};
		const step = (now: number) => {
			frame = 0;
			sync();
			if (now < animUntil) frame = requestAnimationFrame(step);
		};
		const schedule = () => {
			if (!frame) frame = requestAnimationFrame(step);
		};
		const onResize = () => {
			last = "";
			schedule();
		};
		const onScroll = () => schedule();
		const onMotion = (e: Event) => {
			const target = e.target;
			if (
				!(target instanceof Node) ||
				(!target.contains(anchorEl) && !anchorEl.contains(target))
			)
				return;
			if (e.type === "transitionrun" || e.type === "animationstart") {
				animUntil = performance.now() + 500;
			}
			schedule();
		};
		const ro =
			typeof ResizeObserver === "undefined"
				? null
				: new ResizeObserver(() => {
						last = "";
						schedule();
					});
		ro?.observe(node);
		ro?.observe(anchorEl);
		window.addEventListener("resize", onResize, { passive: true });
		document.addEventListener("scroll", onScroll, {
			capture: true,
			passive: true,
		});
		const motionEvents = [
			"transitionrun",
			"transitionend",
			"animationstart",
			"animationend",
		];
		for (const ev of motionEvents)
			document.addEventListener(ev, onMotion, true);
		return () => {
			if (frame) cancelAnimationFrame(frame);
			ro?.disconnect();
			window.removeEventListener("resize", onResize);
			document.removeEventListener("scroll", onScroll, true);
			for (const ev of motionEvents)
				document.removeEventListener(ev, onMotion, true);
			if (SUPPORTS_POPOVER && node.matches(":popover-open")) node.hidePopover();
		};
	}, [anchor, side, align, gap, maxHeight]);
	return (
		<div
			{...rest}
			ref={el}
			popover={SUPPORTS_POPOVER ? "manual" : undefined}
			data-floating=""
			// 顶层元素与 .glass 都自带 position；定位全由 place() 写内联样式
			style={{ position: "fixed", ...(SUPPORTS_POPOVER ? {} : { zIndex: 60 }) }}
			className={`glass ${motion ? "pop-in" : ""} flex flex-col rounded-lg ${className}`}
		>
			{bare ? (
				children
			) : (
				<div
					data-testid={bodyTestId}
					className={`min-h-0 flex-1 overflow-y-auto overscroll-contain ${bodyClassName}`}
				>
					{children}
				</div>
			)}
		</div>
	);
}
