/**
 * 提示层：操作提示、服务端错误与通知卡片的容器，挂在 body 下、盖在所有弹窗之上。
 * 弹窗开着时背后的页面整体 `inert`，这一层不在其中（标记见 `lib/modal.ts` 的 `OVER_MODAL`）：提示里的「打开」「撤销」
 * 点得到，点它也不会落到遮罩上把弹窗关掉；键盘用 Tab 从弹窗走过来，读屏经弹窗的 `aria-owns` 到达。
 */
import { type ReactNode, type RefObject, useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { OVER_MODAL, refocusModal } from "../../lib/modal";

export function ToastLayer({
	id,
	className,
	children,
}: {
	/** 弹窗的 `aria-owns` 用它指向这一层，页面内唯一 */
	id: string;
	className?: string;
	children: ReactNode;
}): ReactNode {
	return createPortal(
		// biome-ignore lint/a11y/noStaticElementInteractions: 只拦下事件，不是可操作的元素
		<div
			id={id}
			{...{ [OVER_MODAL]: "" }}
			className={className}
			// 点提示不算点菜单外面：开着的菜单、下拉不跟着关（它们在 document 上听按下）
			onMouseDown={(e) => e.stopPropagation()}
		>
			{children}
		</div>,
		document.body,
	);
}

/** 挂在一条提示上：焦点在它里面时它消失（点了操作、关闭、被替换），把焦点还给开着的弹窗，Esc 与 Tab 才继续有效。 */
export function useToastFocusReturn(): RefObject<HTMLDivElement | null> {
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		return () => {
			if (el?.contains(document.activeElement)) refocusModal();
		};
	}, []);
	return ref;
}
