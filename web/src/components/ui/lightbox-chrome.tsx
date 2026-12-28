/** 全屏图片界面（灯箱 `ImageLightbox`、图片编辑器 `ImageAnnotator`）共用的浮层外观、图标按钮与模态行为。 */
import { type ReactNode, type RefObject, useLayoutEffect, useRef } from "react";
import { isTopModal, pushModal, trapTab } from "../../lib/modal";
import { Icon, type IconName } from "./icons";

/** 浮在图片之上的深色毛玻璃底。 */
export const LIGHTBOX_GLASS =
	"border border-white/10 bg-[#12151c]/75 shadow-lg backdrop-blur-md";

export function DockBtn({
	icon,
	label,
	active,
	disabled,
	expanded,
	onClick,
}: {
	icon: IconName;
	label: string;
	active?: boolean;
	disabled?: boolean;
	/** 展开 / 收起一块说明的按钮 */
	expanded?: boolean;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			disabled={disabled}
			aria-label={label}
			aria-expanded={expanded}
			title={label}
			onClick={onClick}
			className={`inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-1 disabled:pointer-events-none disabled:opacity-35 ${
				active
					? "bg-white/20 text-white"
					: "text-white/80 hover:bg-white/12 hover:text-white active:bg-white/20"
			}`}
		>
			<Icon name={icon} size={16} />
		</button>
	);
}

/**
 * 全屏层的模态行为：进模态栈、圈定 Tab、关掉后焦点还给打开它的元素；在最上层时按键交给 `onKey`。
 * `shown` 为假时没有渲染 `host`。
 */
export function useLightboxLayer(
	host: RefObject<HTMLElement | null>,
	panel: RefObject<HTMLElement | null>,
	onKey: (e: KeyboardEvent) => void,
	shown = true,
): void {
	const onKeyRef = useRef(onKey);
	onKeyRef.current = onKey;
	// 第一次渲染时记下打开之前的焦点
	const opener = useRef<HTMLElement | null | undefined>(undefined);
	if (opener.current === undefined)
		opener.current =
			typeof document !== "undefined" &&
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
	useLayoutEffect(() => {
		const root = host.current;
		const dialog = panel.current;
		if (!shown || !root || !dialog) return;
		const from = opener.current;
		const previous = from && !root.contains(from) ? from : null;
		const release = pushModal(root);
		if (!dialog.contains(document.activeElement))
			dialog.focus({ preventScroll: true });
		const listen = (e: KeyboardEvent) => {
			if (!isTopModal(root)) return;
			if (e.key === "Tab") trapTab(e, dialog);
			else onKeyRef.current(e);
		};
		window.addEventListener("keydown", listen);
		return () => {
			window.removeEventListener("keydown", listen);
			release();
			if (previous?.isConnected) previous.focus();
		};
	}, [host, panel, shown]);
}
