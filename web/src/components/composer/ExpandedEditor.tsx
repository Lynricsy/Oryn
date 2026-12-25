/**
 * 长提示的放大编辑层（T54）：铺满窗口的编辑面板，正文区放的就是输入区自己的那块输入框（同一份草稿、占位、光标与按键逻辑，
 * 由 `Composer` 把输入块挂到这里而不是输入坞里），底部放补全菜单与发送键。
 * 登记为模态（背景 inert、Tab 圈在面板里）；输入框之外的焦点按 Esc 也收起——输入框里的 Esc 由输入区按键逻辑处理
 * （先关菜单，组字时不响应），这里不重复处理，免得输入法组字时的 Esc 冒泡上来误收起。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	useLayoutEffect,
	useRef,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { overlayRoot, pushModal, trapTab } from "../../lib/modal";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { Button } from "../ui/primitives";

export function ExpandedEditor({
	onCollapse,
	children,
	footer,
}: {
	onCollapse: () => void;
	/** 输入块（输入框与它的高亮层） */
	children: ReactNode;
	/** 底栏：补全菜单（相对底栏向上弹出）与发送键 */
	footer: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const hostRef = useRef<HTMLDivElement>(null);
	const rootRef = useRef<HTMLElement | null>(null);
	rootRef.current ??= overlayRoot();
	useLayoutEffect(() => {
		const host = hostRef.current;
		return host ? pushModal(host) : undefined;
	}, []);
	const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
		if (e.target instanceof HTMLTextAreaElement) return;
		if (e.key === "Escape") {
			e.preventDefault();
			onCollapse();
		} else if (hostRef.current) trapTab(e, hostRef.current);
	};
	return createPortal(
		<div
			ref={hostRef}
			role="dialog"
			aria-modal="true"
			aria-label={t("composerExpand.title")}
			data-testid="composer-expanded"
			className="fixed inset-0 z-50 flex flex-col bg-bg pt-safe pb-safe"
			onKeyDown={onKeyDown}
		>
			<header
				data-window-drag=""
				className="flex items-center gap-3 border-border/70 border-b px-4 py-2"
			>
				<ChromeLead show />
				<h2 className="min-w-0 flex-1 truncate font-semibold text-fg text-sm">
					{t("composerExpand.title")}
				</h2>
				<span className="text-faint text-xs max-sm:hidden">
					{t("composerExpand.escHint")}
				</span>
				<Button size="sm" icon="minimize" onClick={onCollapse}>
					{t("composerExpand.collapse")}
				</Button>
				<ChromeTail />
			</header>
			<div className="relative mx-auto flex min-h-0 w-full max-w-4xl flex-1 flex-col">
				{children}
			</div>
			<div className="relative mx-auto flex w-full max-w-4xl items-center justify-end gap-1 px-3 py-2">
				{footer}
			</div>
		</div>,
		rootRef.current,
	);
}
