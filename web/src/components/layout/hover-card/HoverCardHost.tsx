/**
 * 侧栏悬停卡片的宿主：鼠标在带 `data-hc` 的行上停留片刻（`OPEN_DELAY`）后，在行的右侧弹出一张介绍它的卡片。
 *
 * - 同一时间只有一张。已经开着时移到另一行只等 `SWITCH_DELAY` 就换过去；离开行与卡片 `CLOSE_DELAY` 后关闭，
 *   指针可以越过中间的空隙移进卡片（WCAG 1.4.13）。
 * - 键盘聚焦（`:focus-visible`）到行上同样会出；卡片只读，经 `aria-describedby` 作为行的说明读出。
 * - 按下、滚动、按任意键即关（还在计时的，滚动停下后重新计时）；按下过的那一行在指针离开前不再弹，点开线程或右键菜单时卡片不来挡。
 * - 只认鼠标：触屏与手写笔没有悬停。compact 宽度下侧栏旁边没有位置，也不出。
 */
import {
	type FocusEvent,
	type HTMLAttributes,
	type PointerEvent,
	type ReactNode,
	type UIEvent,
	useEffect,
	useRef,
	useState,
} from "react";
import { breakpointFor } from "../../../lib/viewport";
import { SidebarHoverCard } from "./cards";
import { HOVER_ROW } from "./target";

export const OPEN_DELAY = 450;
export const SWITCH_DELAY = 90;
export const CLOSE_DELAY = 150;

const MODIFIERS = new Set(["Shift", "Control", "Alt", "Meta"]);

function rowOf(target: EventTarget): HTMLElement | null {
	return target instanceof Element
		? target.closest<HTMLElement>(HOVER_ROW)
		: null;
}

export function HoverCardHost({
	children,
	...rest
}: HTMLAttributes<HTMLDivElement>): ReactNode {
	const [row, setRow] = useState<HTMLElement | null>(null);
	const card = useRef<HTMLDivElement>(null);
	const timer = useRef<number | undefined>(undefined);
	/** 正在计时、还没弹出的行 */
	const pending = useRef<HTMLElement | null>(null);
	/** 按下过的行：指针离开它之前不再弹 */
	const pressed = useRef<HTMLElement | null>(null);

	const stop = () => {
		window.clearTimeout(timer.current);
		pending.current = null;
	};
	const close = () => {
		stop();
		setRow(null);
	};
	const closeSoon = () => {
		stop();
		if (row) timer.current = window.setTimeout(close, CLOSE_DELAY);
	};
	const openSoon = (next: HTMLElement) => {
		if (pending.current === next) return;
		stop();
		if (next === row || breakpointFor(window.innerWidth) === "compact") return;
		pending.current = next;
		timer.current = window.setTimeout(
			() => {
				pending.current = null;
				// 计时期间行可能已被移走，或从键盘 / 右键打开了菜单
				if (next.isConnected && !document.querySelector("[role=menu]"))
					setRow(next);
			},
			row ? SWITCH_DELAY : OPEN_DELAY,
		);
	};

	// 挂在 window 上且一直在：焦点多半在主区的输入框里，按键不经过侧栏；还在计时的也要取消
	useEffect(() => {
		const hide = () => {
			window.clearTimeout(timer.current);
			pending.current = null;
			setRow(null);
		};
		const onKey = (e: KeyboardEvent) => {
			if (!MODIFIERS.has(e.key)) hide();
		};
		window.addEventListener("keydown", onKey, true);
		window.addEventListener("blur", hide);
		return () => {
			window.clearTimeout(timer.current);
			window.removeEventListener("keydown", onKey, true);
			window.removeEventListener("blur", hide);
		};
	}, []);
	useEffect(() => {
		if (!row || typeof ResizeObserver === "undefined") return;
		// 行随列表更新被移走时尺寸归零：没有锚点了，卡片一并收起
		const gone = new ResizeObserver(() => {
			if (!row.isConnected) setRow(null);
		});
		gone.observe(row);
		return () => gone.disconnect();
	}, [row]);

	const onPointerOver = (e: PointerEvent) => {
		if (e.pointerType !== "mouse" || e.buttons) return;
		if (e.target instanceof Node && card.current?.contains(e.target)) {
			stop();
			return;
		}
		const next = rowOf(e.target);
		if (next !== pressed.current) pressed.current = null;
		if (!next) closeSoon();
		else if (!pressed.current) openSoon(next);
	};
	const onPointerLeave = (e: PointerEvent) => {
		if (e.pointerType !== "mouse") return;
		pressed.current = null;
		closeSoon();
	};
	const onPointerDown = (e: PointerEvent) => {
		if (e.target instanceof Node && card.current?.contains(e.target)) return;
		pressed.current = rowOf(e.target);
		close();
	};
	const onScroll = (e: UIEvent) => {
		if (e.target instanceof Node && card.current?.contains(e.target)) return;
		// Tab 到屏外的行会先聚焦再滚动：还没弹出的重新计时，不取消。滚动后指针落在别的行上时浏览器会补发 pointerover
		const waiting = row ? null : pending.current;
		close();
		if (waiting) openSoon(waiting);
	};
	const onFocus = (e: FocusEvent) => {
		const next = rowOf(e.target);
		if (next && e.target.matches(":focus-visible")) openSoon(next);
	};

	return (
		// biome-ignore lint/a11y/noStaticElementInteractions: 只做事件委托，可交互的是里面的行
		<div
			{...rest}
			onPointerOver={onPointerOver}
			onPointerLeave={onPointerLeave}
			onPointerDownCapture={onPointerDown}
			onScrollCapture={onScroll}
			onFocus={onFocus}
			onBlur={closeSoon}
		>
			{children}
			{row && <SidebarHoverCard row={row} cardRef={card} />}
		</div>
	);
}
