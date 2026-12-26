/**
 * 选项弹层（首页新建线程框的胶囊；模型选择器经 `ModelPickerPopover` 也用它）：玻璃弹层 + 小节标题 + 选项行。
 * 选项的主文字紧跟 hint 文字、同在一个按钮里（项目选项的无障碍名 = 项目名 + 仓库地址，验收脚本按此匹配）。
 * `leading` 只能放无文字的图标，一律 aria-hidden；`trailing` 放徽标组。
 */
import { type ReactNode, type RefObject, useEffect, useRef } from "react";
import { isImeKeyEvent } from "../../lib/ime";
import { onToastClose } from "../../lib/modal";
import { moveFocus } from "../../lib/roving";
import { Floating } from "./Floating";
import { Icon } from "./icons";

const OPTIONS = "[data-option]";

export function Popover({
	children,
	onClose,
	side = "top",
	align = "start",
	bodyTestId,
	className = "w-80",
	bare,
	maxHeight,
	anchor,
}: {
	children: ReactNode;
	onClose: () => void;
	/** 向上（首页托盘下方没有空间）或向下（对话框里）展开 */
	side?: "top" | "bottom";
	/** 与打开它的元素左对齐（缺省）或右对齐（贴在工具条右端的按钮） */
	align?: "start" | "end";
	/** 滚动体的 `data-testid`（截图的溢出断言用），原样转给 `Floating` */
	bodyTestId?: string;
	/** 宽度类名；无论多宽都不超出视口两侧各 1rem */
	className?: string;
	/** 由调用方自己排版（固定头部 + 自己的滚动区），原样转给 `Floating` */
	bare?: boolean;
	/** 最大高度上限（px），原样转给 `Floating` */
	maxHeight?: number;
	/** 贴着哪个按钮打开；缺省取 DOM 父元素。给了时，点这个按钮由它自己开合 */
	anchor?: RefObject<HTMLElement | null>;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	// 打开它的元素（首次渲染时的焦点 = 胶囊）；Escape 关闭后焦点回到这里，不掉到 body
	const openerRef = useRef<Element | null | undefined>(undefined);
	if (openerRef.current === undefined)
		openerRef.current = document.activeElement;
	useEffect(() => {
		const onDown = (e: MouseEvent) => {
			const at = e.target as Node;
			if (ref.current?.contains(at) || anchor?.current?.contains(at)) return;
			if (onToastClose(e.target)) return;
			onClose();
		};
		// 捕获阶段拦下 Escape：只关这个弹层，不再传给外层（对话框在 window 上监听 Escape，否则会被一起关掉）
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "Escape" || isImeKeyEvent(e)) return;
			e.stopPropagation();
			onClose();
			const opener = openerRef.current;
			if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
		};
		document.addEventListener("mousedown", onDown);
		document.addEventListener("keydown", onKey, true);
		return () => {
			document.removeEventListener("mousedown", onDown);
			document.removeEventListener("keydown", onKey, true);
		};
	}, [onClose, anchor]);
	// 打开时焦点到选中项（没有就第一项）；里面自己有搜索框抢了焦点的不动。选完关闭后焦点还给打开它的元素
	useEffect(() => {
		const root = ref.current;
		if (root && !root.contains(document.activeElement))
			(
				root.querySelector<HTMLElement>(
					`${OPTIONS}[aria-pressed="true"]:not(:disabled)`,
				) ?? root.querySelector<HTMLElement>(`${OPTIONS}:not(:disabled)`)
			)?.focus();
		return () => {
			const opener = openerRef.current;
			if (
				document.activeElement === document.body &&
				opener instanceof HTMLElement &&
				opener.isConnected
			)
				opener.focus({ preventScroll: true });
		};
	}, []);
	return (
		<Floating
			ref={ref}
			anchor={anchor}
			onKeyDown={(e) => {
				if ((e.target as Element).matches(OPTIONS))
					moveFocus(e, e.currentTarget, OPTIONS, true);
			}}
			side={side}
			align={align}
			gap={side === "top" ? 8 : 4}
			className={`${className} max-w-[calc(100vw-2rem)]`}
			bodyClassName="p-1"
			bodyTestId={bodyTestId}
			bare={bare}
			maxHeight={maxHeight}
		>
			{children}
		</Floating>
	);
}

export function PopoverLabel({ children }: { children: ReactNode }): ReactNode {
	return (
		<div className="px-2 pt-2 pb-1 font-medium text-2xs text-faint first:pt-1">
			{children}
		</div>
	);
}

export function Option({
	selected,
	onClick,
	children,
	leading,
	hint,
	trailing,
	mono,
	disabled,
}: {
	selected: boolean;
	onClick: () => void;
	children: ReactNode;
	leading?: ReactNode;
	hint?: ReactNode;
	trailing?: ReactNode;
	mono?: boolean;
	/** 看得见、点不了（如停着的 box）：整行半透明、没有悬停底色 */
	disabled?: boolean;
}): ReactNode {
	return (
		<button
			type="button"
			data-option=""
			aria-pressed={selected}
			onClick={onClick}
			disabled={disabled}
			aria-disabled={disabled || undefined}
			className={`focus-inset-ring flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm transition-colors duration-150 pointer-coarse:min-h-11 ${disabled ? "opacity-50" : "hover:bg-hover"} ${selected ? "bg-hover text-fg" : "text-fg"}`}
		>
			{leading && (
				<span
					aria-hidden
					className="inline-flex w-[18px] shrink-0 justify-center text-faint"
				>
					{leading}
				</span>
			)}
			<span className="flex min-w-0 flex-1 items-baseline gap-2">
				<span
					className={`min-w-0 shrink truncate ${mono ? "font-mono text-xs" : ""}`}
				>
					{children}
				</span>
				{hint && (
					<span className="min-w-0 shrink-[2] truncate text-faint text-xs">
						{hint}
					</span>
				)}
			</span>
			{/* 勾跟在文字后、行尾图标前：占的是文字区的余量，行尾的徽标、logo 不被挤开 */}
			{selected && (
				<Icon
					name="check"
					size={13}
					weight="bold"
					className="shrink-0 text-fg"
				/>
			)}
			{trailing && (
				<span className="flex shrink-0 items-center gap-1">{trailing}</span>
			)}
		</button>
	);
}
