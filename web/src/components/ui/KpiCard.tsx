/** 数字卡：小标题、一个大数字，可选右上角的比例、进度条一类的一行（`children`）与小字说明。统计页与节点总览共用。 */
import type { ReactNode } from "react";

export function KpiCard({
	testId,
	label,
	value,
	badge,
	sub,
	children,
}: {
	testId: string;
	label: string;
	value: string;
	/** 标题行右侧的小数字（占比） */
	badge?: string;
	/** 数字下方的小字（构成、较上一周期） */
	sub?: ReactNode;
	/** 数字与小字之间的一行（进度条、分布条） */
	children?: ReactNode;
}): ReactNode {
	return (
		<div
			data-testid={testId}
			className="flex min-w-0 flex-col gap-0.5 rounded-lg border border-border bg-panel px-3 py-2.5"
		>
			<div className="flex items-baseline justify-between gap-2 text-xs">
				{/* 手机一行两张：窄了就折行，不截断 */}
				<span className="min-w-0 text-faint sm:truncate">{label}</span>
				{badge && (
					<span className="shrink-0 text-muted tabular-nums">{badge}</span>
				)}
			</div>
			<span className="truncate font-semibold text-fg text-lg tabular-nums">
				{value}
			</span>
			{children && <div className="py-1">{children}</div>}
			{sub && (
				<span className="text-faint text-xs tabular-nums sm:truncate">
					{sub}
				</span>
			)}
		</div>
	);
}
