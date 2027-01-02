/**
 * 锚定浮层（下拉菜单、选项弹层、小面板）的统一外壳。
 *
 * - 进顶层（Popover API `popover="manual"`）：不被祖先的 overflow 裁切，也不受任何层叠上下文的 z-index 影响；
 *   DOM 仍留在原处，外点判定（`contains`）、对话框的焦点圈、React 事件冒泡都不变。不支持 Popover API 时退化为 fixed + z-60。
 * - 按锚点（缺省 = DOM 父元素）定位：`side` 一侧放不下且另一侧更宽时翻面；横向夹在视口内；最大高度不超过该侧可用空间。
 *   `side="right"` 与锚点顶端对齐、放在它右侧（放不下翻到左侧），纵向夹在视口内；此时忽略 `align`。
 * - 玻璃底（`.glass::before`）画在不滚动的外壳上，内容在内层滚动：滚动时模糊底不会跟着滚走。
 *
 * 开合、外点关闭、键盘由调用方负责；本组件只管「放在哪、画成什么」。
 * 只在开着时挂载：别处要知道有没有浮层开着，认 `[data-floating]`，不查 `:popover-open`（不认识它的旧系统会抛错）。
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
	side?: "top" | "bottom" | "right";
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

function positioner(
	el: HTMLDivElement,
	anchorEl: Element,
	side: "top" | "bottom" | "right",
	align: "start" | "end" | "stretch",
	gap: number,
	cap: number,
) {
	const style = el.style;
	// 首次测量前就带上上限；同一节点从 stretch 切回普通对齐时也要还原宽度。
	if (align !== "stretch" && style.width) style.width = "";
	let limit = Math.max(cap, 96);
	style.maxHeight = `${limit}px`;
	let width: number | undefined;
	let left: number | undefined;
	let top: number | undefined;

	let measuredWidth = 0;
	let measuredHeight = 0;
	const setLimit = (next: number) => {
		if (limit === next) return;
		limit = next;
		style.maxHeight = `${limit}px`;
	};
	const place = (x: number, y: number, s: string) => {
		const nextLeft = Math.round(x);
		const nextTop = Math.round(y);
		if (left !== nextLeft) {
			left = nextLeft;
			style.left = `${left}px`;
		}
		if (top !== nextTop) {
			top = nextTop;
			style.top = `${top}px`;
		}
		if (el.dataset.side !== s) el.dataset.side = s;
	};
	const sync = () => {
		const a = anchorEl.getBoundingClientRect();
		const vw = document.documentElement.clientWidth;
		const below = window.innerHeight - a.bottom - gap - EDGE;
		const above = a.top - gap - EDGE;
		// 旧 WebKit 的 fixed 可能相对平移中的下沉卡片定位。包含块与锚点同批读取。
		const cb = SUPPORTS_POPOVER ? null : fixedContainingBlock(el);
		const r = cb === anchorEl ? a : cb?.getBoundingClientRect();
		const dx = cb && r ? r.left + cb.clientLeft - cb.scrollLeft : 0;
		const dy = cb && r ? r.top + cb.clientTop - cb.scrollTop : 0;

		if (side === "right") {
			const vh = window.innerHeight;
			setLimit(Math.max(Math.min(cap, vh - 2 * EDGE), 96));
			const w = el.offsetWidth;
			const h = el.offsetHeight;
			measuredWidth = w;
			measuredHeight = h;
			const after = vw - a.right - gap - EDGE;
			const before = a.left - gap - EDGE;
			const flip = w > after && before > after;
			const x = flip ? a.left - gap - w : a.right + gap;
			place(
				Math.max(Math.min(x, vw - EDGE - w), EDGE) - dx,
				Math.max(Math.min(a.top, vh - EDGE - h), EDGE) - dy,
				flip ? "left" : "right",
			);
			return;
		}

		// 只有宽度改变导致重新换行，或原先被截断而现在有更大空间，才需在测量前改约束。
		const stretch =
			align === "stretch" ? Math.min(a.width, vw - 2 * EDGE) : undefined;
		const rewrap = stretch !== width;
		let natural = rewrap ? undefined : el.offsetHeight;
		if (rewrap) {
			width = stretch;
			style.width = `${width}px`;
		}
		// 短菜单变长时也要能突破原先一侧的上限，重新判断是否翻面。只放宽到较大侧，
		// 不能先恢复到 cap：瞬间拉长内部滚动区会把已滚到底的列表拽回去。
		const roomiest = Math.max(above, below);
		const available = Math.max(Math.min(cap, roomiest), 96);
		if (
			limit < available &&
			(natural === undefined || natural >= Math.round(limit))
		) {
			limit = available;
			style.maxHeight = `${limit}px`;
			natural = undefined;
		}
		// offset 不含 pop-in 的缩放；同批读取后推算限高后的尺寸，不再改完上限又量一次。
		natural ??= el.offsetHeight;
		const w = el.offsetWidth;
		const needed = Math.min(natural, Math.round(cap));
		let s: "top" | "bottom" = side;
		if (s === "bottom" && needed > below && above > below) s = "top";
		else if (s === "top" && needed > above && below > above) s = "bottom";
		const room = s === "bottom" ? below : above;
		const nextLimit = Math.max(Math.min(cap, room), 96);
		const h = Math.min(natural, Math.round(nextLimit));
		const x = align === "end" ? a.right - w : a.left;
		const y = s === "bottom" ? a.bottom + gap : a.top - gap - h;
		measuredWidth = w;
		measuredHeight = h;

		setLimit(nextLimit);
		place(Math.min(Math.max(x, EDGE), vw - EDGE - w) - dx, y - dy, s);
	};
	// 自己刚写的限高 / 宽度也会触发观察器。只跳过这次回报，不吞掉同时发生的内容或锚点变化。
	const changed = (entries: ResizeObserverEntry[]) => {
		const first = entries[0];
		if (entries.length !== 1 || first?.target !== el) return true;
		const box = first.borderBoxSize?.[0];
		return (
			!box ||
			Math.round(box.inlineSize) !== measuredWidth ||
			Math.round(box.blockSize) !== measuredHeight
		);
	};
	return { sync, changed };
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
		const { sync, changed } = positioner(
			node,
			anchorEl,
			side,
			align,
			gap,
			maxHeight,
		);
		// showPopover 仍在 layout effect 里同步执行，父组件可立即把焦点交给菜单项。
		if (SUPPORTS_POPOVER && !node.matches(":popover-open")) node.showPopover();
		// 事件驱动定位（ResizeObserver + scroll + resize），静止时零 rAF 空转；
		// 仅在锚点祖先发生 CSS 过渡/动画（下沉卡片滑动、胶囊进出）时短暂逐帧跟随。
		let frame = 0;
		let animUntil = 0;
		let initial = typeof ResizeObserver !== "undefined";
		const step = (now: number) => {
			frame = 0;
			sync();
			if (now < animUntil) frame = requestAnimationFrame(step);
		};
		const schedule = () => {
			if (!initial && !frame) frame = requestAnimationFrame(step);
		};
		const onScroll = (e: Event) => {
			// 内部列表滚动不挪动锚点。旧 WebKit 还要跟随浮层自身的 fixed 包含块滚动。
			const target = e.target;
			if (
				target instanceof Node &&
				(target.contains(anchorEl) ||
					(!SUPPORTS_POPOVER && target.contains(node)))
			)
				schedule();
		};
		const onMotion = (e: Event) => {
			const target = e.target;
			// 弹层通常在锚点内部；自身 pop-in、子菜单与触发钮的悬停动画都不带动锚点。
			if (!(target instanceof Element) || !target.contains(anchorEl)) return;
			if (
				"propertyName" in e &&
				typeof e.propertyName === "string" &&
				/^(color|background-color|border-.*-color|opacity|box-shadow)$/.test(
					e.propertyName,
				)
			)
				return;
			if (e.type === "transitionrun" || e.type === "animationstart") {
				animUntil = performance.now() + 500;
			}
			schedule();
		};
		// 首次通知在浏览器排版后、绘制前到达，直接定位，不再同步强排一次又排队下一帧。
		// 首轮从文档根深度开始，限高引起的尺寸变化可在绘制前继续投递给更深的浮层，
		// 避免观察器循环错误。之后只观察锚点与浮层本身。
		let ro: ResizeObserver | undefined;
		if (!initial) {
			sync();
		} else {
			ro = new ResizeObserver((entries) => {
				if (initial) {
					ro?.unobserve(document.documentElement);
					initial = false;
					sync();
					if (animUntil) schedule();
				} else if (changed(entries)) schedule();
			});
			ro.observe(document.documentElement);
			ro.observe(anchorEl);
			ro.observe(node, { box: "border-box" });
		}
		window.addEventListener("resize", schedule, { passive: true });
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
			window.removeEventListener("resize", schedule);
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
			// 首轮定位前把 fixed 盒放在可见区域，避免父组件同步 focus() 时按静态位置滚动。
			style={{
				position: "fixed",
				left: 0,
				top: 0,
				zIndex: SUPPORTS_POPOVER ? undefined : 60,
			}}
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
