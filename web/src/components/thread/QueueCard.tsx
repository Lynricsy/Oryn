/**
 * 输入框上方「排队中」的共用外观：可收起的一节与其中的卡片。线程的排队消息（`QueueBar`）与子 agent 还没读到的插话
 * （`SubagentSteers`）都用它；卡片里放什么、有哪些操作由各自决定。
 */
import type { LiHTMLAttributes, ReactNode } from "react";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";

export function QueueSection({
	testId,
	keep = false,
	heading,
	count,
	accent,
	open,
	onToggle,
	preview,
	before,
	action,
	children,
}: {
	testId: string;
	/** 里面有不能被外层收起来的（正在改、没发出去） */
	keep?: boolean;
	heading: string;
	count: number;
	/** 开合由调用方记：一节清空又有了新的，仍是上次的样子 */
	open: boolean;
	onToggle: () => void;
	/** 数量徽标用强调色（有会在下一次请求就读到的引导） */
	accent: boolean;
	/** 收起时跟在标题后面的一句 */
	preview?: ReactNode;
	before?: ReactNode;
	/** 标题行右端的操作 */
	action?: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<div
			data-testid={testId}
			data-keep={keep ? "" : undefined}
			className="px-3.5 py-2.5"
		>
			{before}
			<div className="flex items-center gap-2 text-muted text-xs">
				<button
					type="button"
					className="-ml-1 flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-left font-medium transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={onToggle}
					aria-expanded={open}
				>
					<Icon name={open ? "chevronDown" : "chevronRight"} size={12} />
					<span className="shrink-0">{heading}</span>
					<Badge tone={accent ? "accent" : "neutral"}>{count}</Badge>
					{!open && preview && (
						<span className="min-w-0 truncate font-normal">{preview}</span>
					)}
				</button>
				<div className="flex-1" />
				{action}
			</div>
			{open && <div className="mt-2 flex flex-col gap-2">{children}</div>}
		</div>
	);
}

/** 一张卡片：引导是强调色闪电，其余是中性色时钟。 */
export function QueueCard({
	steer,
	dim = false,
	lead,
	children,
	...rest
}: {
	steer: boolean;
	dim?: boolean;
	/** 图标前面的东西（拖动把手） */
	lead?: ReactNode;
	children: ReactNode;
} & Omit<LiHTMLAttributes<HTMLLIElement>, "className">): ReactNode {
	return (
		<li
			{...rest}
			className={`flex items-start gap-1.5 rounded-lg border py-1.5 pr-1.5 pl-2.5 text-xs transition-colors duration-150 ${
				steer
					? "border-accent/25 bg-accent-soft/55"
					: "border-border bg-panel/70"
			} ${dim ? "opacity-80" : ""}`}
		>
			{lead}
			<span
				className={`mt-0.5 inline-flex shrink-0 items-center ${steer ? "text-accent-ink" : "text-faint"}`}
				aria-hidden="true"
			>
				<Icon
					name={steer ? "bolt" : "clock"}
					size={12}
					weight={steer ? "fill" : "regular"}
				/>
			</span>
			{children}
		</li>
	);
}
