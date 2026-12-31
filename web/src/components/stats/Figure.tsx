/** 统计页顶上的一格大数字：标题与变化、数字、小图、一行注脚。给了 `onClick` 时整格可点。 */
import type { ReactNode } from "react";
import { Icon, type IconName } from "../ui/icons";

export function Figure({
	name,
	icon,
	label,
	tip,
	corner,
	value,
	muted = false,
	aside,
	foot,
	pressed,
	onClick,
	children,
}: {
	name: string;
	icon: IconName;
	label: string;
	tip?: ReactNode;
	corner?: ReactNode;
	value: string;
	/** 不是数，是「没有标价」这类字：写淡一些 */
	muted?: boolean;
	/** 大数字同一行的右端 */
	aside?: ReactNode;
	foot?: ReactNode;
	pressed?: boolean;
	onClick?: () => void;
	children: ReactNode;
}): ReactNode {
	return (
		<div
			data-testid={`kpi-${name}`}
			className={`relative flex h-[150px] min-w-0 flex-col rounded-2xl px-4 py-3 transition-[background-color,box-shadow] duration-150 ${pressed ? "bg-[var(--stats-picked)]" : "shadow-[inset_0_0_0_1px_var(--line)] has-[>button:hover]:bg-raised"}`}
		>
			{onClick && (
				<button
					type="button"
					aria-label={`${label} ${value}`}
					aria-pressed={pressed}
					data-metric={name}
					onClick={onClick}
					className="absolute inset-0 rounded-2xl"
				/>
			)}
			<div className="pointer-events-none relative flex h-[18px] items-center gap-1.5 text-xs">
				<Icon
					name={icon}
					size={14}
					// 四张排一行、每张又窄时给标题让位
					className={`shrink-0 @max-[22rem]:hidden @4xl:@max-[62rem]:hidden ${pressed ? "text-fg" : "text-faint"}`}
				/>
				<span
					className={`truncate ${pressed ? "font-medium text-fg" : "text-muted"}`}
				>
					{label}
				</span>
				{tip && <span className="pointer-events-auto flex">{tip}</span>}
				<span className="ml-auto shrink-0 text-[11px] text-faint">
					{corner}
				</span>
			</div>
			<p className="pointer-events-none mt-[3px] flex items-baseline justify-between whitespace-nowrap font-semibold text-[25px] leading-[31px] tracking-[-0.018em]">
				{muted ? (
					<span className="font-normal text-lg text-muted">{value}</span>
				) : (
					value
				)}
				{aside}
			</p>
			<div className="pointer-events-none flex min-h-0 flex-1 flex-col justify-end pb-1.5">
				{children}
			</div>
			{foot && (
				<p className="pointer-events-none truncate text-faint text-xs">
					{foot}
				</p>
			)}
		</div>
	);
}
