/** 分析页各图共用的悬停提示：跟着指针走，键盘聚焦时贴在元素下面；触屏不出现（点开就有详情）。 */
import {
	type FocusEvent,
	type PointerEvent,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";

interface Shown {
	x: number;
	y: number;
	body: ReactNode;
}
let shown: Shown | null = null;
const listeners = new Set<() => void>();

export function showTip(next: Shown | null): void {
	if (shown === next) return;
	shown = next;
	for (const f of listeners) f();
}

export function tipProps(body: () => ReactNode) {
	return {
		onPointerMove: (e: PointerEvent) => {
			if (e.pointerType !== "touch")
				showTip({ x: e.clientX, y: e.clientY, body: body() });
		},
		onPointerLeave: () => showTip(null),
		onFocus: (e: FocusEvent) => {
			if (!e.currentTarget.matches(":focus-visible")) return;
			const r = e.currentTarget.getBoundingClientRect();
			showTip({ x: r.left + r.width / 2, y: r.bottom - 6, body: body() });
		},
		onBlur: () => showTip(null),
	};
}

export function TipLayer(): ReactNode {
	const v = useSyncExternalStore(
		(f) => {
			listeners.add(f);
			return () => listeners.delete(f);
		},
		() => shown,
	);
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || !v) return;
		const { offsetWidth: w, offsetHeight: h } = el;
		el.style.left = `${Math.max(8, Math.min(innerWidth - w - 8, v.x + 14))}px`;
		el.style.top = `${v.y + 18 + h > innerHeight ? Math.max(8, v.y - h - 12) : v.y + 18}px`;
	});
	useEffect(() => () => showTip(null), []);
	return (
		v &&
		createPortal(
			<div
				ref={ref}
				role="status"
				data-testid="analysis-tip"
				className="glass pointer-events-none fixed z-50 max-w-80 rounded-md px-2.5 py-2 text-xs leading-normal"
			>
				{v.body}
			</div>,
			document.body,
		)
	);
}

/** 提示的写法：第一行是粗体标题（后面可以带一个淡的附注），下面是正文。 */
export function Tip({
	title,
	note,
	children,
}: {
	title: ReactNode;
	note?: ReactNode;
	children?: ReactNode;
}): ReactNode {
	return (
		<>
			<b className="font-semibold text-fg [overflow-wrap:anywhere]">{title}</b>
			{note && <span className="ml-2 text-faint">{note}</span>}
			<div className="mt-0.5 flex flex-col gap-0.5 text-muted">{children}</div>
		</>
	);
}

/** 提示里「名字 …… 数值」的一行。 */
export function TipRow({
	color,
	label,
	value,
}: {
	color?: string;
	label: ReactNode;
	value: ReactNode;
}): ReactNode {
	return (
		<p className="flex items-center gap-1.5">
			{color && (
				<span
					aria-hidden
					className="size-2 shrink-0 rounded-[2px]"
					style={{ background: color }}
				/>
			)}
			<span className="min-w-0 truncate">{label}</span>
			<span className="ml-auto pl-4 font-medium text-fg tabular-nums">
				{value}
			</span>
		</p>
	);
}
