/** 统计页的卡片：浅底无边框，标题行左边是标题与一小句数据，右边是控件。 */
import type { ReactNode, Ref } from "react";

export function StatsCard({
	title,
	sub,
	action,
	className = "",
	testId,
	ref,
	children,
}: {
	title: ReactNode;
	sub?: ReactNode;
	action?: ReactNode;
	className?: string;
	testId?: string;
	ref?: Ref<HTMLElement>;
	children: ReactNode;
}): ReactNode {
	return (
		<section
			ref={ref}
			data-testid={testId}
			className={`flex min-w-0 flex-col rounded-2xl bg-[var(--stats-card)] px-4 pb-3 ${className}`}
		>
			<div className="flex min-h-11 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 py-1.5">
				<h2 className="shrink-0 font-semibold text-sm">{title}</h2>
				{sub && (
					<span className="min-w-0 truncate text-faint text-xs">{sub}</span>
				)}
				{action && (
					<div className="ml-auto flex min-w-0 items-center gap-1.5">
						{action}
					</div>
				)}
			</div>
			{children}
		</section>
	);
}

/**
 * 表格行的样式：分隔线与文字同宽，悬停的底色往两边各多出一点。底色画在 `::before` 上，加 `data-on` 可以常亮。
 */
export const ROW =
	"relative isolate before:absolute before:inset-y-0 before:-inset-x-2 before:-z-10 before:rounded-md data-[on=true]:before:bg-hover";
export const ROW_BUTTON = `${ROW} hover:before:bg-hover`;

export function Swatch({ color }: { color: string }): ReactNode {
	return (
		<i
			aria-hidden
			className="inline-block size-2 shrink-0 rounded-[2.5px]"
			style={{ background: `var(${color})` }}
		/>
	);
}

/** 细条：占比、比例。`grow` 时从左边长出。 */
export function ShareBar({
	share,
	color = "--viz-1",
	className = "",
}: {
	share: number;
	color?: string;
	className?: string;
}): ReactNode {
	return (
		<span
			aria-hidden
			className={`block h-1 overflow-hidden rounded-full bg-[var(--line)] ${className}`}
		>
			<span
				className="stats-grow block h-full rounded-full transition-[width] duration-300 ease-out"
				style={{
					width: `${Math.min(100, Math.max(0, share * 100))}%`,
					background: `var(${color})`,
				}}
			/>
		</span>
	);
}

export function MoreButton({
	open,
	label,
	onClick,
}: {
	open: boolean;
	label: string;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			aria-expanded={open}
			onClick={onClick}
			className="mx-auto mt-1 inline-flex h-8 items-center rounded-full px-3 text-muted text-xs hover:bg-hover hover:text-fg"
		>
			{label}
		</button>
	);
}
