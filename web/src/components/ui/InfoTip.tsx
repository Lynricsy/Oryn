/**
 * 小问号提示：放口径、算法这类细节，不常驻在界面上。鼠标悬停或键盘聚焦时出现，触屏点一下打开、点别处关闭。
 */
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { Floating } from "./Floating";
import { Icon } from "./icons";

export function InfoTip({
	label,
	children,
}: {
	/** 按钮的无障碍名（在说明什么） */
	label: string;
	children: ReactNode;
}): ReactNode {
	const [open, setOpen] = useState<"hover" | "pin" | null>(null);
	const id = useId();
	const ref = useRef<HTMLSpanElement>(null);
	useEffect(() => {
		if (!open) return;
		const onDown = (e: PointerEvent) => {
			if (!ref.current?.contains(e.target as Node)) setOpen(null);
		};
		// 捕获阶段拦下 Esc：只关提示，外层的抽屉、对话框不跟着关
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "Escape") return;
			e.stopPropagation();
			setOpen(null);
		};
		document.addEventListener("pointerdown", onDown);
		window.addEventListener("keydown", onKey, true);
		return () => {
			document.removeEventListener("pointerdown", onDown);
			window.removeEventListener("keydown", onKey, true);
		};
	}, [open]);
	return (
		<span
			ref={ref}
			className="relative inline-flex shrink-0"
			onPointerEnter={(e) => {
				if (e.pointerType === "mouse") setOpen((o) => o ?? "hover");
			}}
			onPointerLeave={() => setOpen((o) => (o === "hover" ? null : o))}
		>
			<button
				type="button"
				aria-label={label}
				aria-expanded={open !== null}
				aria-describedby={open ? id : undefined}
				className="tap grid size-4 place-items-center rounded-full text-faint hover:text-fg"
				onClick={() => setOpen((o) => (o === "pin" ? null : "pin"))}
				onFocus={(e) => {
					if (e.currentTarget.matches(":focus-visible"))
						setOpen((o) => o ?? "hover");
				}}
				onBlur={() => setOpen(null)}
			>
				<Icon name="info" size={13} />
			</button>
			{open && (
				<Floating
					id={id}
					role="tooltip"
					align="start"
					motion={false}
					bodyClassName="px-3 py-2"
				>
					<div className="w-60 whitespace-normal text-left font-normal text-muted text-xs leading-relaxed">
						{children}
					</div>
				</Floating>
			)}
		</span>
	);
}
