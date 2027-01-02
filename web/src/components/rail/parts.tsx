/**
 * 右侧栏各页共用的小件：行首图（方块图标、emoji、状态角标）、一行、小节、可收起的小节、空状态。
 *
 * - 一行：32px 的图在前；标题 13.5px，次要行 12.5px，时间 11.5px 最淡；行圆角 12px，悬停同一种浅底，行间不加分割线。
 * - 状态只画在角标和次要行的颜色上：等你用强调色，出错用红色，其余中性。
 */
import { type ReactNode, useState } from "react";
import { Link } from "react-router";
import type { ThreadState } from "../../api/client";
import { Icon, type IconName } from "../ui/icons";
import { LoadError, type ReadQuery } from "../ui/QueryState";

export type RailState = "wait" | "err" | "run" | "done" | "stopped";
export type RailTone = "neutral" | "accent" | "warn" | "err" | "faint";

export function railStateOf(state: ThreadState): RailState {
	switch (state) {
		case "awaiting_input":
			return "wait";
		case "error":
			return "err";
		case "working":
		case "provisioning":
			return "run";
		default:
			return "done";
	}
}

const BADGE: Record<RailState, IconName | null> = {
	wait: "message",
	err: "close",
	run: null,
	done: "check",
	stopped: "stop",
};

export function StateBadge({ state }: { state: RailState }): ReactNode {
	const icon = BADGE[state];
	return (
		<span aria-hidden className="rail-badge" data-state={state}>
			{icon && (
				<Icon
					name={icon}
					size={state === "wait" ? 9 : 8}
					weight={state === "wait" || state === "stopped" ? "fill" : "bold"}
				/>
			)}
		</span>
	);
}

const TILE: Record<RailTone, string> = {
	neutral: "bg-fg/[0.045] text-muted ring-fg/[0.06]",
	accent: "bg-accent-soft text-accent-ink ring-accent/20",
	warn: "bg-fg/[0.045] text-warn-ink ring-fg/[0.06]",
	err: "bg-fg/[0.045] text-err ring-fg/[0.06]",
	faint: "bg-fg/[0.03] text-faint ring-fg/[0.04]",
};

/** 行首的方块图：线条图标，或给的字形。 */
export function RailTile({
	icon,
	children,
	tone = "neutral",
	size = 32,
	state,
}: {
	icon?: IconName;
	/** 代替图标的内容（事项自己的字形） */
	children?: ReactNode;
	tone?: RailTone;
	size?: number;
	state?: RailState;
}): ReactNode {
	return (
		<span
			className={`rail-pic ring-1 ring-inset ${TILE[tone]}`}
			style={{
				width: size,
				height: size,
				borderRadius: Math.round(size * 0.3),
			}}
		>
			{children ??
				(icon && (
					<Icon name={icon} size={Math.round(size * 0.54)} aria-hidden />
				))}
			{state && <StateBadge state={state} />}
		</span>
	);
}

export const RAIL_ROW =
	"flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors duration-150";
/** 与文字列对齐的左缩进：行内边距 8 + 图 32 + 间距 10。 */
export const RAIL_INDENT = "pl-[50px]";

const SUB: Partial<Record<RailTone, string>> = {
	accent: "text-accent-ink",
	err: "text-err",
	warn: "text-warn-ink",
};

export function RailRowText({
	title,
	sub,
	extra,
	when,
	tone = "neutral",
	clamp,
}: {
	title: ReactNode;
	sub?: ReactNode;
	/** 第三行（来自哪次对话、PR） */
	extra?: ReactNode;
	when?: ReactNode;
	tone?: RailTone;
	/** 标题最多两行 */
	clamp?: boolean;
}): ReactNode {
	return (
		<span className="flex min-w-0 flex-1 flex-col gap-0.5">
			<span className="flex min-w-0 items-baseline gap-2">
				<span
					className={`min-w-0 flex-1 font-medium text-[13.5px] leading-5 ${tone === "faint" ? "text-muted" : "text-fg"} ${clamp ? "line-clamp-2 [overflow-wrap:anywhere]" : "truncate"}`}
				>
					{title}
				</span>
				{when !== undefined && (
					<span
						data-row-when=""
						className="shrink-0 text-right text-2xs text-faint tabular-nums"
					>
						{when}
					</span>
				)}
			</span>
			{sub ? (
				<span
					className={`flex min-w-0 items-center gap-1.5 text-[12.5px] leading-[1.125rem] ${SUB[tone] ?? "text-muted"}`}
				>
					{typeof sub === "string" ? (
						<span className="truncate">{sub}</span>
					) : (
						sub
					)}
				</span>
			) : null}
			{extra ? (
				<span className="flex min-w-0 items-center gap-1 text-faint text-xs leading-[1.0625rem]">
					{extra}
				</span>
			) : null}
		</span>
	);
}

/** 一行；给 `onClick` 时整行是按钮。`open` 给了就是可就地展开的行。 */
export function RailRow({
	pic,
	more,
	open,
	onClick,
	to,
	title,
	sub,
	extra,
	when,
	tone,
	clamp,
	...rest
}: {
	pic: ReactNode;
	/** 行尾的箭头：点进去看，或就地展开 */
	more?: boolean;
	open?: boolean;
	onClick?: () => void;
	/** 去别的页面的行是链接，不是按钮 */
	to?: string;
	[data: `data-${string}`]: string | undefined;
} & Parameters<typeof RailRowText>[0]): ReactNode {
	const body = (
		<>
			{pic}
			<RailRowText
				title={title}
				sub={sub}
				extra={extra}
				when={when}
				{...(tone ? { tone } : {})}
				{...(clamp ? { clamp } : {})}
			/>
			{more && <RailChevron open={open ?? false} />}
		</>
	);
	if (to !== undefined)
		return (
			<Link to={to} className={`${RAIL_ROW} hover:bg-hover`} {...rest}>
				{body}
			</Link>
		);
	return onClick ? (
		<button
			type="button"
			className={`${RAIL_ROW} hover:bg-hover`}
			aria-expanded={open}
			onClick={onClick}
			{...rest}
		>
			{body}
		</button>
	) : (
		<div className={RAIL_ROW} {...rest}>
			{body}
		</div>
	);
}

/** 收起向右、展开向下。 */
export function RailChevron({ open }: { open: boolean }): ReactNode {
	return (
		<Icon
			name="chevronRight"
			size={12}
			aria-hidden
			className={`shrink-0 text-faint transition-transform duration-150 motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
		/>
	);
}

const HEAD =
	"m-0 flex min-h-7 w-full items-center gap-1.5 px-2 font-semibold text-muted text-xs";

function Count({ n }: { n: ReactNode }): ReactNode {
	return n === undefined || n === 0 ? null : (
		<span className="font-normal text-faint tabular-nums">{n}</span>
	);
}

export function RailSection({
	title,
	count,
	right,
	children,
	testId,
	label,
}: {
	title?: ReactNode;
	count?: ReactNode;
	right?: ReactNode;
	children: ReactNode;
	testId?: string;
	/** 没有标题的小节给读屏的名字 */
	label?: string;
}): ReactNode {
	return (
		<section
			className="px-2 [&+section]:mt-4"
			data-testid={testId}
			aria-label={label}
		>
			{title !== undefined && (
				<h3 className={HEAD}>
					<span className="min-w-0 truncate">{title}</span>
					<Count n={count} />
					{right && <span className="ml-auto font-normal">{right}</span>}
				</h3>
			)}
			{children}
		</section>
	);
}

/** 标题能开合的小节。 */
export function RailFold({
	title,
	count,
	initial = false,
	children,
	testId,
}: {
	title: string;
	count: ReactNode;
	initial?: boolean;
	children: ReactNode;
	testId?: string;
}): ReactNode {
	const [open, setOpen] = useState(initial);
	return (
		<section className="px-2 [&+section]:mt-4" data-testid={testId}>
			<h3 className="m-0">
				<button
					type="button"
					aria-expanded={open}
					className={`${HEAD} rounded-md hover:text-fg`}
					onClick={() => setOpen(!open)}
				>
					<span className="min-w-0 truncate">{title}</span>
					<Count n={count} />
					<RailChevron open={open} />
				</button>
			</h3>
			{open && children}
		</section>
	);
}

/** 空状态：一句话加一个动作。 */
export function RailEmpty({
	children,
	action,
	onAction,
	testId,
}: {
	children: ReactNode;
	action?: string;
	onAction?: () => void;
	testId?: string;
}): ReactNode {
	return (
		<div
			data-testid={testId}
			className="flex flex-col items-center gap-2.5 px-6 py-6 text-center"
		>
			<p className="m-0 text-muted text-sm">{children}</p>
			{action && (
				<button type="button" className={RAIL_BTN} onClick={onAction}>
					{action}
				</button>
			)}
		</div>
	);
}

/** 侧栏里的次要按钮（描边）与行尾文字按钮。 */
export const RAIL_BTN =
	"tap inline-flex h-8 shrink-0 items-center justify-center gap-1.5 rounded-md border border-border bg-panel px-3 font-medium text-fg text-sm transition-colors duration-150 hover:bg-hover disabled:opacity-50";
export const RAIL_LINK =
	"tap inline-flex shrink-0 items-center gap-1 rounded-sm px-1 font-medium text-accent-ink text-sm transition-colors duration-150 hover:underline disabled:opacity-50";

/** 一小排互斥的分类（记忆 / 主题 / 日志）。 */
export function RailSeg<T extends string>({
	label,
	value,
	onChange,
	options,
}: {
	label: string;
	value: T;
	onChange: (v: T) => void;
	options: readonly { id: T; label: string }[];
}): ReactNode {
	return (
		<fieldset
			aria-label={label}
			className="m-0 inline-flex min-w-0 rounded-full border-0 bg-inset p-0.5"
		>
			{options.map((o) => (
				<button
					key={o.id}
					type="button"
					aria-pressed={o.id === value}
					className={`h-7 rounded-full px-2.5 font-medium text-xs transition-colors duration-150 ${o.id === value ? "bg-[var(--segment-on)] text-fg shadow-xs" : "text-muted hover:text-fg"}`}
					onClick={() => onChange(o.id)}
				>
					{o.label}
				</button>
			))}
		</fieldset>
	);
}

type Failable = Omit<ReadQuery<unknown>, "data"> & { data?: unknown };

/** 一页里几处一起没读到时只报一次，重试把没读到的都重读。 */
export function RailLoadError({
	queries,
}: {
	queries: readonly Failable[];
}): ReactNode {
	const failed = queries.filter((q) => q.error);
	const [first] = failed;
	if (!first) return null;
	return (
		<div className="px-4 pb-3">
			<LoadError
				query={{
					data: first.data,
					error: first.error,
					isFetching: failed.some((q) => q.isFetching),
					refetch: () => {
						for (const q of failed) void q.refetch();
					},
				}}
			/>
		</div>
	);
}
