/**
 * 右侧栏的开合只有一个按钮、一个位置：开着在栏的右上角（`RailCollapse`），收起后换到对话页头的右上角
 * （`RailToggle`，角上写有几件事等你）。手机上侧栏是一整页，用左上角的返回（`RailPageHead`），没有这个按钮。
 */
import { type ReactNode, useId } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../ui/icons";
import { IconButton } from "../ui/primitives";

export function RailToggle({
	open,
	waiting,
	onToggle,
	className,
	size = 20,
	tabIndex,
}: {
	open: boolean;
	/** 等你的事数；0 或已打开时不写 */
	waiting: number;
	onToggle: () => void;
	className: string;
	size?: number;
	tabIndex?: number;
}): ReactNode {
	const { t } = useTranslation();
	// aria-label 会盖掉子节点文字：等你的事数经 aria-describedby 作为描述读出
	const id = useId();
	const show = waiting > 0 && !open;
	return (
		<button
			type="button"
			data-testid="rail-toggle"
			aria-label={t(open ? "rail.collapse" : "rail.open")}
			title={t(open ? "rail.collapse" : "rail.open")}
			aria-describedby={show ? id : undefined}
			aria-expanded={open}
			tabIndex={tabIndex}
			className={className}
			onClick={onToggle}
		>
			<Icon name="panel" size={size} />
			{show && (
				<>
					<span id={id} className="sr-only">
						{t("attention.entry", { count: waiting })}
					</span>
					<span
						aria-hidden
						data-testid="rail-toggle-count"
						className="rail-count"
					>
						{waiting > 99 ? "99+" : waiting}
					</span>
				</>
			)}
		</button>
	);
}

const TOGGLE =
	"tap relative inline-flex h-8 w-8 shrink-0 [--tap-x:-2px] items-center justify-center text-muted transition-[background-color,color,scale] duration-150 ease-out hover:text-fg active:scale-95 rail-toggle-sm";
/** 电脑页头里的打开按钮，和栏里的 `RailCollapse` 一样大、在同一个位置。 */
export const TOGGLE_FLAT = `${TOGGLE} rounded-sm hover:bg-hover`;
/** 同上，给没有页头底、直接浮在对话上的地方（Bot 主线）。 */
export const TOGGLE_FLOAT = `${TOGGLE} glass rounded-full`;

export function RailCollapse({ onClose }: { onClose: () => void }): ReactNode {
	const { t } = useTranslation();
	return (
		<IconButton
			icon="panel"
			label={t("rail.collapse")}
			data-testid="rail-collapse"
			aria-expanded
			onClick={onClose}
		/>
	);
}
