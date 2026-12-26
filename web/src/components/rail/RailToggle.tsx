/** 页头上开合右侧栏的按钮：收着时角上写有几件事等你。放在玻璃胶囊里，胶囊由调用方画。 */
import { type ReactNode, useId } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../ui/icons";

export function RailToggle({
	open,
	waiting,
	onToggle,
	className,
	tabIndex,
}: {
	open: boolean;
	/** 等你的事数；0 或已打开时不写 */
	waiting: number;
	onToggle: () => void;
	className: string;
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
			<Icon name="panel" size={20} />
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
