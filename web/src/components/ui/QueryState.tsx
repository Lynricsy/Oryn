/**
 * 读取数据时的三种状态，全站同一种写法：
 * - 加载中：`Skeleton`，按内容的大致形状先占好位置，出来时页面不往下跳；
 * - 失败：`LoadError`，原因 + 下一步 + 「重试」，原始报错收在「详细信息」里；
 * - 空白：`EmptyState`（整页、整栏）、`EmptyPanel`（设置分组）或 `EmptyLine`（一行放得下的小处），只在确实读到了空结果时出现。
 *
 * 一个查询对应一块内容时用 `QueryState` 一次处理完；内容要一直留在页面上（如添加表单）时单独放 `LoadError`。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Callout } from "./data";
import { Button, ErrorDetail, explainError } from "./primitives";

/** react-query 查询结果里用到的部分 */
export interface ReadQuery<T> {
	data: T | undefined;
	error: unknown;
	isFetching: boolean;
	refetch(): unknown;
	/** 分页查询：失败的是「再往后一页」时，重试读的就是那一页（`refetch` 只重读已有的页） */
	isFetchNextPageError?: boolean;
	fetchNextPage?(): unknown;
}

const WIDTHS = ["w-2/5", "w-1/2", "w-1/3", "w-3/5"];

/**
 * 占位。`panel`：设置分组的一列行；`rows`：直接铺在纸面上的列表行；`text`：几行文字；`block`：一整块（图表、预览、表单），
 * 高度由 `height` 给。150ms 内读完就不出现；减少动效时静止。
 */
export function Skeleton({
	variant = "panel",
	count = 3,
	height = 160,
	label,
}: {
	variant?: "panel" | "rows" | "text" | "block";
	/** 行数 */
	count?: number;
	/** `block` 的高度（px） */
	height?: number;
	/** 读屏听到的说明；缺省「正在加载…」 */
	label?: string;
}): ReactNode {
	const { t } = useTranslation();
	const rows = Array.from({ length: count }, (_, i) => i);
	let shape: ReactNode;
	if (variant === "block")
		shape = (
			<span className="skeleton block w-full rounded-md" style={{ height }} />
		);
	else if (variant === "text")
		shape = (
			<span className="flex flex-col gap-2 py-1">
				{rows.map((i) => (
					<span
						key={i}
						className={`skeleton h-3 rounded ${i === count - 1 ? "w-3/5" : "w-full"}`}
					/>
				))}
			</span>
		);
	else
		shape = (
			<span
				className={
					variant === "panel"
						? "glass-static flex flex-col divide-y divide-border overflow-hidden rounded-lg"
						: "flex flex-col"
				}
			>
				{rows.map((i) => (
					<span
						key={i}
						className={`flex min-h-14 items-center gap-3 ${variant === "panel" ? "px-3.5" : ""}`}
					>
						<span className="skeleton h-7 w-7 shrink-0 rounded-sm" />
						<span className="flex min-w-0 flex-1 flex-col gap-2">
							<span
								className={`skeleton h-3 rounded ${WIDTHS[i % WIDTHS.length]}`}
							/>
							<span className="skeleton h-2.5 w-1/4 rounded" />
						</span>
					</span>
				))}
			</span>
		);
	return (
		<div role="status" data-testid="skeleton" className="skeleton-in">
			<span className="sr-only">{label ?? t("loadState.loading")}</span>
			<span aria-hidden className="block">
				{shape}
			</span>
		</div>
	);
}

/**
 * 读取失败：没有错误时不渲染。已有上次读到的内容时换成「没能刷新」，内容照常留着。
 * 「重试」只重新读取，不刷新整页，页面上没保存的内容不受影响。
 */
export function LoadError({
	query,
	onRetry,
}: {
	query: Omit<ReadQuery<unknown>, "data"> & { data?: unknown };
	/** 点了「重试」之后（按钮随即消失，焦点要自己安排的地方用） */
	onRetry?(): void;
}): ReactNode {
	const { t } = useTranslation();
	if (!query.error) return null;
	const { text, detail } = explainError(query.error, t);
	const stale = query.data !== undefined;
	const more = query.isFetchNextPageError && query.fetchNextPage;
	return (
		<Callout
			tone={stale ? "warn" : "err"}
			role="alert"
			title={t(
				more
					? "loadState.more"
					: stale
						? "loadState.stale"
						: "loadState.failed",
			)}
			actions={
				<Button
					size="sm"
					icon="refresh"
					busy={query.isFetching}
					onClick={() => {
						void (more ? query.fetchNextPage?.() : query.refetch());
						onRetry?.();
					}}
				>
					{t("loadState.retry")}
				</Button>
			}
		>
			<p className="break-words text-muted">{text}</p>
			{detail && <ErrorDetail>{detail}</ErrorDetail>}
		</Callout>
	);
}

/** 放不下整块空白说明的地方（弹窗里的小节、菜单、侧栏小组、右栏）：一行淡字，与旁边的内容左对齐。 */
export function EmptyLine({
	children,
	testId,
}: {
	children: ReactNode;
	testId?: string;
}): ReactNode {
	return (
		<p data-testid={testId} className="py-1 text-faint text-xs">
			{children}
		</p>
	);
}

/**
 * 一个查询对应一块内容：读到之前显示占位，失败显示原因与重试，读到空结果显示 `empty`，否则渲染内容。
 * 刷新失败时上次的内容照常显示，上方多一条「没能刷新」。
 */
export function QueryState<T>({
	query,
	skeleton = <Skeleton />,
	isEmpty,
	empty,
	children,
}: {
	query: ReadQuery<T>;
	skeleton?: ReactNode;
	isEmpty?(data: T): boolean;
	empty?: ReactNode;
	children(data: T): ReactNode;
}): ReactNode {
	if (query.data === undefined)
		return query.error ? <LoadError query={query} /> : skeleton;
	return (
		<>
			<LoadError query={query} />
			{isEmpty?.(query.data) ? empty : children(query.data)}
		</>
	);
}
