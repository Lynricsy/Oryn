/**
 * 信息栏的版式件：
 * - `InfoBlock`：无描边的浅色块（机器、CPU / 内存）；
 * - `InfoGroup`：直接铺在纸面上的列表分组（待办、子 agent、后台任务），标题可折叠；
 * - `InfoRow`：一行一项，点开是盖住整栏的一层（`RailLayer`），左上角返回。放在 `InfoSections` 里时直接铺成一节，
 *   放在 `InfoCells` 里时是最下面两列里的一格；
 * - `InfoLink`：只做跳转的行，同样能放进两列；
 * - `InfoFact`：两列小字下面点不开的一项，没有图标和按压底，和能点的格子分得开；
 * - `Spec` / `BigValue` / `OrbMetricTiles`：orb 规格项、大号读数与 CPU / 内存小块（线程信息栏与助手的电脑共用）。
 */
import {
	createContext,
	memo,
	type ReactNode,
	useContext,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import {
	cpuShare,
	formatCoresUsed,
	formatMemoryMB,
	formatPercent,
} from "../../lib/format";
import { RailHost, RailLayer, RailPortal } from "../rail/RailLayer";
import { type Tone, thresholdTone } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { Sparkline } from "../ui/primitives";
import { type ProcSort, ProcTopPopover } from "./ProcTopPopover";

interface Layers {
	open: readonly string[];
	toggle: (key: string) => void;
	close: (key: string) => void;
}
const LayersContext = createContext<Layers | null>(null);
type RowStyle = "row" | "section" | "cell";
const RowStyleContext = createContext<RowStyle>("row");

/** 信息栏的外层：里面的 `InfoRow` 点开后盖住这一整块。`resetKey` 变了（换线程）就全部退出。 */
export function InfoLayers({
	resetKey,
	label,
	compact,
	children,
}: {
	resetKey: string;
	label: string;
	/** 手机整页：点开的一层连页头一起盖住，返回手势先退出它 */
	compact: boolean;
	children: ReactNode;
}): ReactNode {
	const [state, setState] = useState<{ key: string; open: readonly string[] }>({
		key: resetKey,
		open: [],
	});
	const open = state.key === resetKey ? state.open : NONE;
	const layers = useMemo<Layers>(() => {
		const update = (f: (open: readonly string[]) => readonly string[]) =>
			setState((s) => ({
				key: resetKey,
				open: f(s.key === resetKey ? s.open : NONE),
			}));
		return {
			open,
			toggle: (key) =>
				update((l) =>
					l.includes(key) ? l.filter((k) => k !== key) : [...l, key],
				),
			close: (key) =>
				update((l) => (l.includes(key) ? l.filter((k) => k !== key) : l)),
		};
	}, [open, resetKey]);
	return (
		<LayersContext.Provider value={layers}>
			<RailHost label={label} testId="info-panel" cover={compact}>
				{children}
			</RailHost>
		</LayersContext.Provider>
	);
}
const NONE: readonly string[] = [];

/** 里面的 `InfoRow` 直接铺成一节，不用再点开。 */
export function InfoSections({ children }: { children: ReactNode }): ReactNode {
	return <RowStyleContext value="section">{children}</RowStyleContext>;
}

/** 栏最下面两列小字；里面一格都没有时不占位。 */
export function InfoCells({ children }: { children: ReactNode }): ReactNode {
	return (
		<div className="grid grid-cols-2 gap-x-2 border-border border-t pt-2.5 empty:hidden">
			<RowStyleContext value="cell">{children}</RowStyleContext>
		</div>
	);
}

/** 一层开没开着；这一项不在了（服务没了、没有主机了）就一并退出。 */
export function useInfoLayer(key: string) {
	const layers = useContext(LayersContext);
	const section = useContext(RowStyleContext) === "section";
	const close = layers?.close;
	const latest = useRef(close);
	latest.current = close;
	useEffect(() => () => latest.current?.(key), [key]);
	return {
		expanded: section || (layers?.open.includes(key) ?? false),
		onToggle: () => layers?.toggle(key),
	};
}

/** 点开的一层：标题在返回箭头后面。里面的行仍可以再点开一层。 */
export function InfoLayer({
	title,
	testId,
	onBack,
	actions,
	foot,
	children,
}: {
	title: ReactNode;
	testId: string;
	onBack: () => void;
	actions?: ReactNode;
	foot?: ReactNode;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<RailPortal>
			<RowStyleContext value="row">
				<RailLayer
					testId={testId}
					back={t("common.back")}
					onBack={onBack}
					heading={
						<h2 className="m-0 flex min-w-0 flex-1 items-center gap-2 font-semibold text-[0.9375rem]">
							{typeof title === "string" ? (
								<span className="truncate">{title}</span>
							) : (
								title
							)}
						</h2>
					}
					actions={actions}
					foot={foot}
				>
					<div className="px-4 pt-1 pb-6">{children}</div>
				</RailLayer>
			</RowStyleContext>
		</RailPortal>
	);
}

export function InfoBlock({
	title,
	icon,
	action,
	children,
	className = "",
}: {
	title?: ReactNode;
	icon?: IconName;
	action?: ReactNode;
	children: ReactNode;
	className?: string;
}): ReactNode {
	return (
		<section
			className={`relative overflow-hidden rounded-lg bg-raised p-3.5 ${className}`}
		>
			{title && (
				<header className="relative z-[1] flex h-5 items-center gap-1.5 font-semibold text-muted text-sm">
					{icon && (
						<Icon name={icon} size={14} aria-hidden className="text-faint" />
					)}
					<h3 className="min-w-0 flex-1 truncate">{title}</h3>
					{action && <span className="-my-1 -mr-1.5 flex">{action}</span>}
				</header>
			)}
			{children}
		</section>
	);
}

const HEAD =
	"flex min-h-7 w-full items-center gap-1.5 px-2 font-semibold text-muted text-xs";

export function InfoGroup({
	title,
	sub,
	right,
	collapsed,
	onToggle,
	testId,
	children,
}: {
	title: string;
	/** 标题后的灰字（只有一个阶段时的阶段名、几个在跑） */
	sub?: ReactNode;
	/** 标题行右侧，收起时照常显示 */
	right?: ReactNode;
	collapsed: boolean;
	onToggle: () => void;
	testId?: string;
	children: ReactNode;
}): ReactNode {
	const bodyId = useId();
	return (
		<section data-testid={testId}>
			<header className={`group/head ${HEAD}`}>
				{/* 截断放在按钮自己身上：标题若裁剪溢出，会把按钮的焦点环一起切掉 */}
				<h3 className="flex min-w-0 shrink">
					<button
						type="button"
						aria-expanded={!collapsed}
						aria-controls={bodyId}
						onClick={onToggle}
						className="min-w-0 truncate transition-colors duration-150 hover:text-fg"
					>
						{title}
					</button>
				</h3>
				{sub && (
					<span className="min-w-0 truncate font-normal text-faint tabular-nums">
						{sub}
					</span>
				)}
				{/* 展开时箭头只在悬停 / 聚焦时出现，收起时常驻 */}
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className={`shrink-0 text-faint transition-[rotate,opacity] duration-150 motion-reduce:transition-none ${collapsed ? "" : "rotate-90 opacity-0 group-focus-within/head:opacity-100 group-hover/head:opacity-100"}`}
				/>
				{right && (
					<span className="ml-auto flex shrink-0 items-center gap-2 font-semibold text-fg text-xs tabular-nums">
						{right}
					</span>
				)}
			</header>
			<div id={bodyId} hidden={collapsed}>
				{children}
			</div>
		</section>
	);
}

const TAG_TONE: Record<Tone, string> = {
	neutral: "bg-faint/12 text-muted",
	accent: "bg-accent-soft text-accent-ink",
	ok: "bg-ok/12 text-ok-ink",
	warn: "bg-warn/12 text-warn-ink",
	err: "bg-err/12 text-err",
	frost: "bg-frost/12 text-frost",
};

/** 入口行右侧的状态标签：实色淡底、无描边。行窄时可收缩，内容在标签里从右截断（不让整枚标签从左边被裁掉）。 */
export function InfoTag({
	tone = "neutral",
	title,
	children,
}: {
	tone?: Tone;
	title?: string;
	children: ReactNode;
}): ReactNode {
	return (
		<span
			title={title}
			className={`inline-flex h-5 min-w-0 max-w-44 items-center gap-1 overflow-hidden whitespace-nowrap rounded-full px-2 font-semibold text-2xs ${TAG_TONE[tone]}`}
		>
			{children}
		</span>
	);
}

/** 一行最多显示的标签数，其余收成「+N」。 */
const MAX_TAGS = 2;

/** 入口行右侧：可选的灰字，加最多两个标签（多出的收成「+N」）。 */
export function InfoTags({
	meta,
	tags = [],
}: {
	meta?: ReactNode;
	tags?: readonly { key: string; node: ReactNode }[];
}): ReactNode {
	const hidden = tags.length - MAX_TAGS;
	return (
		<>
			{meta && (
				<span className="min-w-0 truncate text-faint text-sm">{meta}</span>
			)}
			{tags.slice(0, MAX_TAGS).map((tag) => (
				<span key={tag.key} className="flex min-w-0">
					{tag.node}
				</span>
			))}
			{hidden > 0 && <InfoTag>+{hidden}</InfoTag>}
		</>
	);
}

const ROW =
	"flex min-h-9 w-full items-center gap-2.5 rounded-md px-2 text-left text-[0.84375rem] transition-colors duration-150 pointer-coarse:min-h-11";
const CELL =
	"flex min-h-[34px] w-full min-w-0 items-center gap-2 rounded-md px-2 text-left text-[0.8125rem] text-muted transition-colors duration-150 pointer-coarse:min-h-11";
const PRESS = "hover:bg-hover hover:text-fg active:bg-active";

/** 一行或一格的样子：图标、名字、右侧的灰字与标签。 */
function RowFace({
	icon,
	title,
	status,
	cell,
	wide = false,
	more,
}: {
	icon: IconName;
	title: string;
	status?: ReactNode;
	cell: boolean;
	wide?: boolean;
	more: boolean;
}): ReactNode {
	const half = cell && !wide;
	return (
		<>
			<Icon
				name={icon}
				size={cell ? 15 : 16}
				aria-hidden
				className="shrink-0 text-muted"
			/>
			<span className={half ? "min-w-0 flex-1 truncate" : "shrink-0"}>
				{title}
			</span>
			{status && (
				<span
					className={`flex min-w-0 items-center justify-end gap-1.5 text-faint text-xs tabular-nums ${half ? "max-w-[60%] shrink-0" : "flex-1 text-muted"}`}
				>
					{status}
				</span>
			)}
			{!half && !status && <span className="flex-1" />}
			{more && !half && (
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			)}
		</>
	);
}

export function InfoRow({
	icon,
	title,
	status,
	brief,
	wide = false,
	expanded,
	onToggle,
	action,
	children,
	testId,
}: {
	icon: IconName;
	title: string;
	/** 行右侧的灰字与标签（`InfoTags`） */
	status?: ReactNode;
	/** 放在两列小字里时代替 `status`：一个数，或一个要留意的标签 */
	brief?: ReactNode;
	/** 放在两列小字里时占满一行：右边写得下名字加状态 */
	wide?: boolean;
	expanded: boolean;
	onToggle: () => void;
	/** 点开后右上角的动作（刷新、添加） */
	action?: ReactNode;
	children: ReactNode;
	testId?: string;
}): ReactNode {
	const style = useContext(RowStyleContext);
	const headId = useId();
	if (style === "section")
		return (
			<section data-testid={testId} aria-labelledby={headId}>
				<header className={HEAD}>
					<h3 id={headId} className="min-w-0 truncate">
						{title}
					</h3>
					{action && <span className="ml-auto flex shrink-0">{action}</span>}
				</header>
				<div className="px-2">{children}</div>
			</section>
		);
	const cell = style === "cell";
	return (
		<>
			<button
				type="button"
				data-testid={testId}
				aria-haspopup="true"
				aria-expanded={expanded}
				className={`${cell ? CELL : ROW} ${cell && wide ? "col-span-2" : ""} ${PRESS}`}
				onClick={onToggle}
			>
				<RowFace
					icon={icon}
					title={title}
					status={cell ? brief : (status ?? brief)}
					cell={cell}
					wide={wide}
					more
				/>
			</button>
			{expanded && (
				<InfoLayer
					title={title}
					testId={`${testId ?? "info"}-layer`}
					onBack={onToggle}
					actions={action}
				>
					{children}
				</InfoLayer>
			)}
		</>
	);
}

/** 只做跳转的一行或一格；没有 `onClick` 时是静态的（不画箭头）。 */
export function InfoLink({
	icon,
	hint,
	title,
	status,
	onClick,
	testId,
}: {
	icon: IconName;
	title: string;
	/** 悬停说明 */
	hint?: string;
	status?: ReactNode;
	onClick?: (() => void) | undefined;
	testId?: string;
}): ReactNode {
	const cell = useContext(RowStyleContext) === "cell";
	const face = (
		<RowFace
			icon={icon}
			title={title}
			status={status}
			cell={cell}
			more={onClick !== undefined}
		/>
	);
	const cls = cell ? CELL : ROW;
	return onClick ? (
		<button
			type="button"
			data-testid={testId}
			className={`${cls} ${PRESS}`}
			onClick={onClick}
		>
			{face}
		</button>
	) : (
		<div data-testid={testId} title={hint} className={cls}>
			{face}
		</div>
	);
}

/** `InfoCells` 里点不开的一项：名字和值，排在能点的格子下面。 */
export function InfoFact({
	label,
	hint,
	testId,
	children,
}: {
	label: string;
	/** 悬停说明 */
	hint?: string;
	testId?: string;
	children: ReactNode;
}): ReactNode {
	return (
		<div
			data-testid={testId}
			title={hint}
			className="order-last col-span-2 flex min-h-7 items-center gap-2 px-2 text-faint text-xs"
		>
			<span className="min-w-[5.25rem] shrink-0">{label}</span>
			<span className="flex min-w-0 items-center gap-1.5 text-muted tabular-nums [overflow-wrap:anywhere]">
				{children}
			</span>
		</div>
	);
}

/** 规格的一项：图标 + 值，不加底；`title` 是悬停说明。 */
export function Spec({
	icon,
	className = "",
	title,
	testId,
	children,
}: {
	icon: IconName;
	className?: string;
	title?: string;
	testId?: string;
	children: ReactNode;
}): ReactNode {
	return (
		<span
			data-testid={testId}
			title={title}
			className={`inline-flex min-w-0 items-center gap-1.5 whitespace-nowrap ${className}`}
		>
			<Icon name={icon} size={14} aria-hidden className="shrink-0 text-faint" />
			{children}
		</span>
	);
}

/** 大号读数：数字用大字，单位（%、GB）与 `suffix` 小一号灰字；`title` 是悬停说明。 */
export function BigValue({
	value,
	suffix,
	title,
	className = "",
}: {
	value: string;
	suffix?: string;
	title?: string;
	className?: string;
}): ReactNode {
	const m = /^([\d.,]+)\s*(.*)$/.exec(value);
	const unit = [m?.[2], suffix].filter(Boolean).join(" ");
	return (
		<div
			title={title}
			className={`font-semibold tabular-nums tracking-tight ${className}`}
		>
			{m ? m[1] : value}
			{unit && (
				<small className="ml-0.5 font-semibold text-faint text-sm tracking-normal">
					{unit}
				</small>
			)}
		</div>
	);
}

/** 迷你曲线：CPU 用强调色、内存用成功色，越过阈值改染警告 / 错误色。 */
function chartTone(tone: Tone, base: string): string {
	if (tone === "warn") return "text-warn";
	if (tone === "err") return "text-err";
	return base;
}

/** 读数小块点开的进程排行：取自哪个 orb、从哪个线程看。 */
interface ProcSource {
	orbId: string;
	threadId: string;
}

/** 盖在读数小块上的按钮与它的弹层。展开状态随 orb 停机一起卸载，恢复后不会自己再弹出来。 */
function ProcTopTrigger({
	orbId,
	threadId,
	sort,
	title,
}: ProcSource & { sort: ProcSort; title: string | undefined }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const label = t(`procTop.title.${sort}`);
	return (
		<>
			<button
				type="button"
				aria-label={label}
				aria-haspopup="dialog"
				aria-expanded={open}
				title={title ?? label}
				// 弹层按 document 的 mousedown 判外点；不拦下的话再点一次会先关后开
				onMouseDown={(e) => open && e.stopPropagation()}
				onClick={() => setOpen((v) => !v)}
				className="absolute inset-0 z-[2] cursor-pointer rounded-lg"
			/>
			{open && (
				<ProcTopPopover
					orbId={orbId}
					threadId={threadId}
					sort={sort}
					align={sort === "cpu" ? "start" : "end"}
					onClose={() => setOpen(false)}
				/>
			)}
		</>
	);
}

/**
 * CPU / 内存小块：标题、大号读数，面积曲线铺满下半部、贴住块底边（颜色由 `className` 的文字色决定）。
 * 给了 `proc` 时整块可点，打开按 `sort` 排序的进程排行。
 */
function MetricTile({
	icon,
	label,
	value,
	suffix,
	hint,
	chart,
	className,
	proc,
	sort,
	wide,
}: {
	icon: IconName;
	label: string;
	value: string;
	/** 占满一行：名字在左、读数在右，曲线更高 */
	wide: boolean;
	suffix?: string;
	/** 读数的悬停说明 */
	hint?: string;
	chart: ReactNode;
	className: string;
	proc?: ProcSource;
	sort: ProcSort;
}): ReactNode {
	const { t } = useTranslation();
	const tile = wide ? (
		<InfoBlock className="h-32 pb-0">
			<div className="relative z-[1] flex items-baseline justify-between gap-3">
				<h3 className="flex items-center gap-2 text-muted text-sm">
					{label}
					{proc && (
						<span className="inline-flex items-center gap-0.5 text-faint text-xs transition-colors duration-150 group-hover/tile:text-accent-ink">
							{t("panel.processes")}
							<Icon name="chevronRight" size={10} aria-hidden />
						</span>
					)}
				</h3>
				<BigValue
					value={value}
					suffix={suffix}
					title={hint}
					className="text-3xl leading-8"
				/>
			</div>
			<div className={`absolute inset-x-0 bottom-0 ${className}`}>{chart}</div>
		</InfoBlock>
	) : (
		<InfoBlock
			icon={icon}
			title={label}
			className={`h-28 pt-3 pb-0 ${proc ? "transition-colors duration-150 group-hover/tile:bg-hover" : ""}`}
		>
			<BigValue
				value={value}
				suffix={suffix}
				title={hint}
				className="relative z-[1] mt-1 text-2xl leading-8"
			/>
			<div className={`absolute inset-x-0 bottom-0 ${className}`}>{chart}</div>
		</InfoBlock>
	);
	if (!proc) return tile;
	return (
		<div className="group/tile relative">
			{tile}
			{/* 换线程或换 orb 时重建：弹层关掉，选好还没确认的停止目标不带到另一个 orb */}
			<ProcTopTrigger
				key={`${proc.threadId}:${proc.orbId}`}
				{...proc}
				sort={sort}
				title={hint}
			/>
		</div>
	);
}

/**
 * orb 的 CPU / 内存两块（`GET orbs/{id}/metrics` 的采样，旧 → 新）：最新读数 + 面积曲线。
 * CPU 读数、着色与曲线都按占可用核数的比例（`cpuShare`，曲线顶格 = 配额打满），副读数给实际核数；
 * 内存是 working set，可回收的页缓存放在悬停说明里。给了 `proc` 时点小块看进程排行。
 */
export const OrbMetricTiles = memo(function OrbMetricTiles({
	samples,
	proc,
	wide = false,
}: {
	samples: readonly Schemas["OrbMetricSample"][];
	/** 须保持引用稳定（本组件是 memo） */
	proc?: ProcSource;
	/** 上下两块，各占满一行 */
	wide?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const last = samples[samples.length - 1];
	const lastCpu = last ? cpuShare(last) : undefined;
	const cpuTone = lastCpu !== undefined ? thresholdTone(lastCpu) : "neutral";
	const memLimit = last?.memLimitMB ?? 0;
	const memTone =
		last && memLimit > 0
			? thresholdTone((last.memUsedMB / memLimit) * 100)
			: "neutral";
	const cpuValues = useMemo(() => samples.map(cpuShare), [samples]);
	const memValues = useMemo(() => samples.map((s) => s.memUsedMB), [samples]);
	return (
		<div className={`grid gap-2 ${wide ? "" : "grid-cols-2"}`}>
			<MetricTile
				wide={wide}
				proc={proc}
				sort="cpu"
				icon="cpu"
				label={t("panel.cpu")}
				value={lastCpu !== undefined ? formatPercent(lastCpu) : "—"}
				suffix={last ? formatCoresUsed(last) : undefined}
				className={chartTone(cpuTone, "text-accent")}
				chart={
					<Sparkline
						values={cpuValues}
						max={100}
						label={t("panel.cpuChart")}
						className={wide ? "h-[72px]!" : "h-12!"}
					/>
				}
			/>
			<MetricTile
				wide={wide}
				proc={proc}
				sort="rss"
				icon="memory"
				label={t("panel.memory")}
				value={last ? formatMemoryMB(last.memUsedMB) : "—"}
				suffix={memLimit > 0 ? `/ ${formatMemoryMB(memLimit)}` : undefined}
				hint={
					last?.memCacheMB
						? t("panel.memCache", { size: formatMemoryMB(last.memCacheMB) })
						: undefined
				}
				className={chartTone(memTone, "text-ok")}
				chart={
					<Sparkline
						values={memValues}
						max={memLimit || undefined}
						label={t("panel.memChart")}
						className={wide ? "h-[72px]!" : "h-12!"}
					/>
				}
			/>
		</div>
	);
});
