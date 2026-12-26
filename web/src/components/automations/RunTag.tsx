/** 状态标签：带底色，颜色加图标加文字。自动化的卡片一张一个，「系统」里的作业一行一个。 */
import type { ReactNode } from "react";
import type { ScheduleState } from "../../lib/schedule-state";
import { Icon, type IconName } from "../ui/icons";
import { Spinner } from "../ui/primitives";

const ICON: Partial<Record<ScheduleState, IconName>> = {
	ok: "check",
	failed: "close",
	queued: "clock",
	off: "pause",
};

export function RunTag({
	state,
	className = "",
	children,
}: {
	/** `plain`：只知道跑过，不知道结果 */
	state: ScheduleState | "plain";
	className?: string;
	children: ReactNode;
}): ReactNode {
	const icon = state === "plain" ? undefined : ICON[state];
	return (
		<span
			data-testid="run-tag"
			data-state={state}
			className={`run-tag flex shrink-0 items-center gap-1 whitespace-nowrap rounded-sm px-[7px] py-[3px] font-semibold text-xs/tight ${className}`}
		>
			{state === "running" ? (
				<Spinner size={11} />
			) : (
				icon && <Icon name={icon} size={11} aria-hidden className="shrink-0" />
			)}
			<span className="truncate">{children}</span>
		</span>
	);
}
