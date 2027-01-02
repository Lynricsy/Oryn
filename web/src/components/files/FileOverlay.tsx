/**
 * 手机上打开的文件：铺满整屏（连同页头），底边让开键盘。返回手势、浏览器后退和 Esc 都走 `onBack`；编辑器里的 Esc 归编辑器。
 * 登记为模态，下面的文件列表保持挂载，返回后滚动位置还在原处。
 */
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { useLayerBack } from "../../lib/back-guard";
import { overlayRoot, pushModal, trapTab } from "../../lib/modal";
import { usePresence } from "../../lib/presence";

export function FileOverlay({
	open,
	label,
	onBack,
	children,
}: {
	/** 关掉时原样滑出去再卸下：`children` 在这期间还要在 */
	open: boolean;
	label: string;
	onBack: () => void;
	children: ReactNode;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	const root = useRef<HTMLElement | null>(null);
	root.current ??= overlayRoot();
	const { mounted } = usePresence(open, ref);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 挂上之后才有元素
	useLayoutEffect(
		() => (open && ref.current ? pushModal(ref.current) : undefined),
		[open, mounted],
	);
	useLayerBack(open, onBack);
	if (!mounted) return null;
	return createPortal(
		<div
			ref={ref}
			inert={!open}
			role="dialog"
			aria-modal="true"
			aria-label={label}
			data-testid="file-overlay"
			className={`${open ? "rail-page-in" : "rail-page-out"} fixed inset-0 z-50 flex flex-col bg-panel pt-safe pr-safe pb-keyboard pl-safe`}
			onKeyDown={(e) => {
				if (e.key === "Escape") {
					if (e.defaultPrevented || e.nativeEvent.isComposing) return;
					if ((e.target as Element).closest(".cm-editor")) return;
					e.preventDefault();
					onBack();
				} else if (ref.current) trapTab(e, ref.current);
			}}
		>
			<div className="min-h-0 flex-1">{children}</div>
		</div>,
		root.current,
	);
}
