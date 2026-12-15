/**
 * Bot 主线右栏的共用版式：所有行同一个节奏——左侧 20px 图标列、标题（13px，正文色）/ 次要行（12px，次要色）/
 * 行尾时间（11px，最淡、等宽数字）三层；小节标题同一个高度，可折叠的把箭头放在标题之后、计数之前（行首那一列留给图标）。
 */
import type { ReactNode } from "react";
import { Icon } from "../ui/icons";

/** 一行（按钮或链接）：圆角、悬停底色；焦点环用全局样式。 */
export const SIDE_ROW =
	"flex w-full min-w-0 items-start gap-2.5 rounded-md px-3 py-1.5 text-left transition-colors duration-150 hover:bg-hover";

/** 行首的图标列（与标题行同高）。 */
export function SideIcon({ children }: { children: ReactNode }): ReactNode {
	return (
		<span className="grid h-5 w-5 shrink-0 place-items-center text-faint">
			{children}
		</span>
	);
}

/** 标题 + 次要行 + 行尾时间。`quiet`：整行淡下去（没有打扰你的回合、已关闭的事项）。 */
export function SideText({
	title,
	sub,
	when,
	quiet = false,
}: {
	title: ReactNode;
	sub?: ReactNode;
	when?: ReactNode;
	quiet?: boolean;
}): ReactNode {
	return (
		<span className="flex min-w-0 flex-1 flex-col">
			<span className="flex min-w-0 items-baseline gap-2">
				<span
					className={`min-w-0 flex-1 truncate text-[13px] leading-5 ${quiet ? "text-muted" : "text-fg"}`}
				>
					{title}
				</span>
				{when !== undefined && (
					<span className="shrink-0 text-2xs text-faint tabular-nums">
						{when}
					</span>
				)}
			</span>
			{sub ? (
				<span
					className={`min-w-0 truncate text-xs leading-4 ${quiet ? "text-faint" : "text-muted"}`}
				>
					{sub}
				</span>
			) : null}
		</span>
	);
}

const HEAD =
	"m-0 flex h-7 items-center gap-1.5 px-3 font-semibold text-muted text-xs";

/** 小节标题；给 `onToggle` 时整段是开合按钮（箭头在标题之后、计数之前）。 */
export function SideHeading({
	children,
	count,
	open,
	onToggle,
	action,
}: {
	children: ReactNode;
	count?: number;
	open?: boolean;
	onToggle?: () => void;
	action?: ReactNode;
}): ReactNode {
	const num =
		count !== undefined && count > 0 ? (
			<span className="shrink-0 font-normal text-faint tabular-nums">
				{count}
			</span>
		) : null;
	return (
		<h3 className={HEAD}>
			{onToggle ? (
				<button
					type="button"
					aria-expanded={open}
					className="-mx-1 flex min-w-0 items-center gap-1 rounded-md px-1 py-0.5 transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={onToggle}
				>
					<span className="truncate">{children}</span>
					<Icon
						name={open ? "chevronDown" : "chevronRight"}
						size={12}
						aria-hidden
						className="shrink-0 text-faint"
					/>
					{num}
				</button>
			) : (
				<>
					<span className="min-w-0 truncate">{children}</span>
					{num}
				</>
			)}
			<span className="min-w-0 flex-1" />
			{action}
		</h3>
	);
}
