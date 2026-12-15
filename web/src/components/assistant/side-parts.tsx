/**
 * Bot 主线右栏的共用版式（4 / 8 栅格）：
 * - 行：圆角 12px、左右 8px 上下 6px 内边距，行与行之间不加分割线；悬停同一种浅底，键盘焦点用全局焦点环。
 * - 图标块：28px 圆角方块（6px，与行的圆角同心），正文色的极淡半透明底 + 极淡描边（明暗主题都比纸面略跳出一点），图标 16px；状态只靠图标颜色（与「需要你」的
 *   强调色底）区分，不用文字药丸。
 * - 文字三层：标题 13px medium 正文色 / 次要行 12px 次要色（与标题隔 2px）/ 时间 11px 最淡、等宽数字。
 * - 小节标题 12px semibold 次要色，计数紧跟其后（同一字重的最淡数字）；可折叠的标题、「再显示 N 个」都把箭头放在文字之后，
 *   收起向右、展开向下（只转 transform，减少动态时不动画）。
 * - 脚注行（「另有 N 件……」）与文字列对齐，11px 最淡。
 */
import type { ReactNode } from "react";
import { Icon, type IconName } from "../ui/icons";

/** 一行（按钮或链接）。 */
export const SIDE_ROW =
	"flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors duration-150 hover:bg-hover";

/** 文字列的左缩进：行内边距 8px + 图标块 28px + 间距 10px。 */
export const SIDE_TEXT_INDENT = "pl-[46px]";

/** 图标块的着色：`accent` 只表示「需要你」；`warn` / `err` 只给图标上色。 */
export type TileTone = "neutral" | "accent" | "warn" | "err" | "faint";

const TILE: Record<TileTone, string> = {
	neutral: "bg-fg/[0.045] text-muted ring-fg/[0.06]",
	accent: "bg-accent-soft text-accent-ink ring-accent/20",
	warn: "bg-fg/[0.045] text-warn-ink ring-fg/[0.06]",
	err: "bg-fg/[0.045] text-err ring-fg/[0.06]",
	faint: "bg-fg/[0.03] text-faint ring-fg/[0.04]",
};

export function IconTile({
	icon,
	tone = "neutral",
}: {
	icon: IconName;
	tone?: TileTone;
}): ReactNode {
	return (
		<span
			className={`grid h-7 w-7 shrink-0 place-items-center rounded-xs ring-1 ring-inset ${TILE[tone]}`}
		>
			<Icon name={icon} size={16} aria-hidden />
		</span>
	);
}

/** 开合箭头：收起向右、展开向下。 */
export function Chevron({ open = false }: { open?: boolean }): ReactNode {
	return (
		<Icon
			name="chevronRight"
			size={12}
			aria-hidden
			className={`shrink-0 text-faint transition-transform duration-150 motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
		/>
	);
}

/**
 * 标题 + 次要行 +（标题行右侧的）时间。`clamp`：标题最多两行（时间线用），其余单行截断。
 */
export function SideText({
	title,
	sub,
	when,
	clamp = false,
}: {
	title: ReactNode;
	sub?: ReactNode;
	when?: ReactNode;
	clamp?: boolean;
}): ReactNode {
	return (
		<span className="flex min-w-0 flex-1 flex-col gap-0.5">
			<span className="flex min-w-0 items-baseline gap-2">
				<span
					className={`min-w-0 flex-1 font-medium text-[13px] text-fg leading-5 ${clamp ? "line-clamp-2 [overflow-wrap:anywhere]" : "truncate"}`}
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
				<span className="min-w-0 truncate text-muted text-xs leading-4">
					{sub}
				</span>
			) : null}
		</span>
	);
}

const HEAD =
	"m-0 flex h-7 items-center gap-1.5 px-2 font-semibold text-muted text-xs";

/** 计数：0 不显示；字符串用于「20+」。 */
function Count({ count }: { count?: number | string }): ReactNode {
	return count !== undefined && count !== 0 ? (
		<span className="shrink-0 font-semibold text-faint tabular-nums">
			{count}
		</span>
	) : null;
}

/** 小节标题；给 `onToggle` 时整段是开合按钮。 */
export function SideHeading({
	children,
	count,
	open,
	onToggle,
	level = 3,
}: {
	children: ReactNode;
	count?: number | string;
	open?: boolean;
	onToggle?: () => void;
	/** 区块标题是 h3，区块里的小组（今天 / 计划中……）是 h4 */
	level?: 3 | 4;
}): ReactNode {
	const H = level === 3 ? "h3" : "h4";
	return (
		<H className={HEAD}>
			{onToggle ? (
				<button
					type="button"
					aria-expanded={open}
					className="-mx-1 flex min-w-0 items-center gap-1.5 rounded-xs px-1 py-0.5 transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={onToggle}
				>
					<span className="truncate">{children}</span>
					<Count count={count} />
					<Chevron open={open} />
				</button>
			) : (
				<>
					<span className="min-w-0 truncate">{children}</span>
					<Count count={count} />
				</>
			)}
		</H>
	);
}

/** 文字列对齐的小按钮（「再显示 N 个」）：箭头在文字之后，同开合标题。 */
export function SideMore({
	children,
	onClick,
}: {
	children: ReactNode;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			data-side-more=""
			className={`flex h-7 w-full items-center gap-1.5 rounded-md pr-2 ${SIDE_TEXT_INDENT} text-left text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg`}
			onClick={onClick}
		>
			<span className="truncate">{children}</span>
			<Chevron />
		</button>
	);
}
