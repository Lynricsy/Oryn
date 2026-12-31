/**
 * 页脚读数按钮 + 详情卡：鼠标悬停、键盘聚焦或点按打开，移开、失焦、点别处或 Esc 关闭。
 * 提示缓存、额度读数与待执行压缩的标记共用。
 */
import {
	type FocusEvent,
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { Floating } from "../ui/Floating";

const OPEN_DELAY = 200;
const CLOSE_DELAY = 150;

export function HoverReadout({
	testId,
	label,
	className = "",
	align = "start",
	cardClass = "",
	card: content,
	children,
}: {
	testId: string;
	/** 读屏名称；缺省时读按钮内容 */
	label?: string;
	className?: string;
	/** 详情卡和按钮的左缘还是右缘对齐 */
	align?: "start" | "end";
	cardClass?: string;
	card: ReactNode;
	children: ReactNode;
}): ReactNode {
	const anchor = useRef<HTMLButtonElement>(null);
	const card = useRef<HTMLDivElement>(null);
	const [open, setOpen] = useState(false);
	const timer = useRef<number | undefined>(undefined);
	const schedule = (next: boolean, ms: number) => {
		window.clearTimeout(timer.current);
		timer.current = window.setTimeout(() => setOpen(next), ms);
	};
	const hold = () => window.clearTimeout(timer.current);
	useEffect(() => () => window.clearTimeout(timer.current), []);
	useEffect(() => {
		if (!open) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.key === "Escape") setOpen(false);
		};
		// 触屏点开后点别处关闭
		const onDown = (e: PointerEvent) => {
			const target = e.target as Node;
			if (anchor.current?.contains(target) || card.current?.contains(target))
				return;
			setOpen(false);
		};
		window.addEventListener("keydown", onKey);
		document.addEventListener("pointerdown", onDown);
		return () => {
			window.removeEventListener("keydown", onKey);
			document.removeEventListener("pointerdown", onDown);
		};
	}, [open]);
	/** 焦点去了按钮与详情卡之外才关 */
	const onBlur = (e: FocusEvent) => {
		const next = e.relatedTarget;
		if (
			next instanceof Node &&
			(anchor.current?.contains(next) || card.current?.contains(next))
		)
			return;
		schedule(false, 0);
	};
	const mouse = (e: { pointerType: string }) => e.pointerType === "mouse";
	const show = () => {
		hold();
		setOpen(true);
	};

	return (
		<>
			<button
				ref={anchor}
				type="button"
				data-testid={testId}
				aria-label={label}
				aria-expanded={open}
				className={`-mx-1 inline-flex h-5 shrink-0 items-center gap-1 rounded-sm px-1 tabular-nums transition-colors duration-150 hover:bg-hover hover:text-fg ${className}`}
				onPointerEnter={(e) => mouse(e) && schedule(true, OPEN_DELAY)}
				onPointerLeave={(e) => mouse(e) && schedule(false, CLOSE_DELAY)}
				onFocus={show}
				onBlur={onBlur}
				onClick={show}
			>
				{children}
			</button>
			{open && (
				<Floating
					ref={card}
					anchor={anchor}
					side="top"
					align={align}
					gap={8}
					bare
					motion={false}
					className={`w-72 max-w-[calc(100vw-1rem)] p-3 ${cardClass}`}
					onPointerEnter={hold}
					onPointerLeave={(e) => mouse(e) && schedule(false, CLOSE_DELAY)}
					onBlur={onBlur}
				>
					{content}
				</Floating>
			)}
		</>
	);
}
