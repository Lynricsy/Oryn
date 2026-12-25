/**
 * 首屏新建线程框的选项胶囊（执行位置、Profile、项目、role）：快捷键只放进悬停提示，输入框里不显示按键提示。
 */
import type { ReactElement, Ref } from "react";
import { Badge } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";

/** 胶囊文案：主文字 + 可选徽标；`label` 是整体无障碍名（保持原拼接字符串）；`warn` = 选中的东西已经用不了（警示态）。 */
export interface PillText {
	label: string;
	main: string;
	badge?: string;
	warn?: boolean;
}

/**
 * 底部选项按钮。`pill`：图标 + 名字，放不下时文字截断；`short`：窄屏的胶囊，图标 + 截短的名字，不缩窄、不带徽标
 * （一行放不下时由外层横向滚动）；`circle`：只留一个 32px 小圆圈，名字靠 aria-label 与悬停提示。
 */
export type PillShape = "pill" | "short" | "circle";
export function PillButton({
	ref,
	icon,
	text,
	shortcut,
	onClick,
	active,
	shape = "pill",
}: {
	ref?: Ref<HTMLButtonElement>;
	/** 图标名，或现成的装饰节点（如头像） */
	icon: IconName | ReactElement;
	text: PillText;
	/** 悬停提示里的快捷键；没有时只写名字 */
	shortcut?: string;
	onClick: () => void;
	active: boolean;
	shape?: PillShape;
}) {
	const circle = shape === "circle";
	return (
		<button
			ref={ref}
			type="button"
			onClick={onClick}
			aria-expanded={active}
			aria-label={text.label}
			title={shortcut ? `${text.label} (${shortcut})` : text.label}
			className={`inline-flex h-8 items-center rounded-full border text-xs shadow-xs transition-colors duration-150 ${circle ? "w-8 shrink-0 justify-center" : shape === "short" ? "max-w-32 shrink-0 gap-1.5 px-2.5" : "min-w-0 max-w-60 shrink gap-1.5 px-3"} ${text.warn ? "border-warn/40 bg-panel/70 text-warn-ink hover:bg-hover" : active ? "border-border-strong bg-hover text-fg" : "border-border bg-panel/70 text-muted hover:bg-hover hover:text-fg"}`}
		>
			<span className="inline-flex shrink-0">
				{text.warn ? (
					<Icon name="alert" size={circle ? 15 : 13} />
				) : typeof icon === "string" ? (
					<Icon name={icon} size={circle ? 15 : 13} />
				) : (
					icon
				)}
			</span>
			{!circle && <span className="min-w-0 truncate">{text.main}</span>}
			{shape === "pill" && text.badge && (
				<span className="inline-flex shrink-0">
					<Badge>{text.badge}</Badge>
				</span>
			)}
		</button>
	);
}
