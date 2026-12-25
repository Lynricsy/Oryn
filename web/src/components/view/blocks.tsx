/**
 * 声明式视图的静态块：标题、正文、徽标、提示、分隔线、读数、键值、表格、列表、进度、图片、时间线、区间、来源。
 * 外观是「瓷」：分组收进内凹托盘（`.view-tray`），行间发丝线（`.view-rows`），语气只落在小图标与状态标签上。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type {
	AlertBlock,
	BadgesBlock,
	HeadingBlock,
	ImageBlock,
	KeyValueBlock,
	ListBlock,
	ProgressBlock,
	RangeBlock,
	SourcesBlock,
	StatsBlock,
	TableBlock,
	TableCell,
	TextBlock,
	TimelineBlock,
	Tone,
	Trend,
} from "../../lib/view/spec";
import { Markdown } from "../markdown/Markdown";
import { Meter, type Tone as UiTone } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { useFirstItems } from "./more";

/** 视图的语气 → 界面元件的语气：info 用霜蓝，不占强调色（强调色只给「需要你」的东西）。 */
const TONE: Record<Tone, UiTone> = {
	neutral: "neutral",
	info: "frost",
	success: "ok",
	warning: "warn",
	danger: "err",
};

/**
 * 语气色（与 TONE 同一套语义）：`--view-tone` 画圆点、图标与填充，`--view-tone-ink` 写字（浅色下压暗过、满足对比度）。
 * 中性用 faint / muted，不占强调色。
 */
const TONE_VARS: Record<Tone, string> = {
	neutral:
		"[--view-tone:var(--text-faint)] [--view-tone-ink:var(--text-muted)]",
	info: "[--view-tone:var(--frost)] [--view-tone-ink:color-mix(in_oklab,var(--frost)_70%,var(--text))]",
	success: "[--view-tone:var(--good)] [--view-tone-ink:var(--good-ink)]",
	warning: "[--view-tone:var(--caution)] [--view-tone-ink:var(--caution-ink)]",
	danger:
		"[--view-tone:var(--bad)] [--view-tone-ink:color-mix(in_oklab,var(--bad)_85%,var(--text))]",
};
/** 语气底：语气色 11% 叠在透明上，明暗通用。 */
const TONE_WASH = "bg-[color-mix(in_oklab,var(--view-tone)_11%,transparent)]";

/** 列表条目给了语气、没给图标时的语气图标。 */
const TONE_ICON = {
	neutral: "info",
	info: "info",
	success: "checkCircle",
	warning: "alert",
	danger: "xCircle",
} as const satisfies Record<Tone, IconName>;

/** 小状态标签：圆点 + 语气色字，淡语气底的胶囊。 */
export function TonePill({
	tone,
	children,
	title,
}: {
	tone: Tone;
	children: ReactNode;
	title?: string;
}): ReactNode {
	return (
		<span
			title={title}
			className={`inline-flex min-w-0 max-w-full items-center gap-[5px] rounded-full py-px pr-2 pl-[7px] font-medium text-[0.71875rem] text-[var(--view-tone-ink)] leading-[1.125rem] ${TONE_VARS[tone]} ${TONE_WASH}`}
		>
			<span
				aria-hidden
				className="size-1.5 shrink-0 rounded-full bg-[var(--view-tone)]"
			/>
			<span className="min-w-0 truncate">{children}</span>
		</span>
	);
}

/** 按界面语言格式化数值；字符串原样显示。 */
function useFormatValue(): (v: string | number) => string {
	const { i18n } = useTranslation();
	const nf = new Intl.NumberFormat(i18n.language);
	return (v) => (typeof v === "number" ? nf.format(v) : v);
}

const HEADING_CLASS = {
	1: "font-semibold text-[0.9375rem] text-fg leading-6 tracking-[-0.01em]",
	2: "mt-1 font-semibold text-[0.84375rem] text-fg leading-5",
	3: "font-medium text-muted text-xs leading-[1.125rem]",
} as const;

export function HeadingView({ block }: { block: HeadingBlock }): ReactNode {
	const cls = `m-0 text-balance ${HEADING_CLASS[block.level]}`;
	if (block.level === 1) return <h3 className={cls}>{block.text}</h3>;
	if (block.level === 2) return <h4 className={cls}>{block.text}</h4>;
	return <h5 className={cls}>{block.text}</h5>;
}

/** Markdown 正文：图片照常显示，不渲染内嵌 HTML（尖括号按字面显示）。 */
export function TextView({
	block,
	streaming,
}: {
	block: TextBlock;
	streaming: boolean;
}): ReactNode {
	return (
		<div className={`view-md ${block.muted ? "text-muted" : "text-fg"}`}>
			<Markdown text={block.text} streaming={streaming} />
		</div>
	);
}

export function BadgesView({ block }: { block: BadgesBlock }): ReactNode {
	return (
		<div className="flex flex-wrap gap-1.5">
			{block.items.map((it, i) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: 徽标可能重名，顺序即身份
				<TonePill key={i} tone={it.tone} title={it.label}>
					{it.label}
				</TonePill>
			))}
		</div>
	);
}

/** 提示：语气淡底 + 同色细边，图标取语气色；中性是托盘。 */
const ALERT_ICON = {
	neutral: "info",
	info: "info",
	success: "checkCircle",
	warning: "alert",
	danger: "alert",
} as const satisfies Record<Tone, IconName>;

export function AlertView({ block }: { block: AlertBlock }): ReactNode {
	const box =
		block.tone === "neutral"
			? "view-tray"
			: `${TONE_VARS[block.tone]} bg-[color-mix(in_oklab,var(--view-tone)_9%,transparent)] inset-ring-1 inset-ring-[color-mix(in_oklab,var(--view-tone)_18%,transparent)]`;
	return (
		<div
			role="note"
			className={`flex items-start gap-2.5 rounded-sm px-3.5 py-3 ${box}`}
		>
			<Icon
				name={ALERT_ICON[block.tone]}
				size={14}
				className={`mt-[3px] shrink-0 ${block.tone === "neutral" ? "text-muted" : "text-[var(--view-tone)]"}`}
			/>
			<div className="flex min-w-0 flex-1 flex-col gap-0.5">
				{block.title && (
					<div className="font-semibold text-fg text-sm leading-5">
						{block.title}
					</div>
				)}
				<div className="whitespace-pre-wrap text-muted text-xs leading-[1.125rem]">
					{block.text}
				</div>
			</div>
		</div>
	);
}

/** 分隔线：贴在顶层正文里时通栏到外壳两边（-mx 与正文的内边距相同），在托盘、分栏里只占自身宽度。 */
export function DividerView(): ReactNode {
	return (
		<hr className="m-0 border-0 border-border border-t [.view-shell>div>&]:-mx-4.5" />
	);
}

const TREND_ICON = {
	up: "trendUp",
	down: "trendDown",
	flat: "minus",
} as const satisfies Record<Trend, IconName>;

/** 读数格的栏数按个数定，避免末行落单（4 个是 2×2 而不是 3+1）；够宽时才并成一行。按最近的视图容器宽度判断。 */
const STATS_GRID: Record<number, string> = {
	1: "grid-cols-1",
	2: "grid-cols-2",
	3: "grid-cols-1 @xs:grid-cols-3",
	4: "grid-cols-2 @2xl:grid-cols-4",
	5: "grid-cols-2 @lg:grid-cols-3",
	6: "grid-cols-2 @lg:grid-cols-3",
	7: "grid-cols-2 @2xl:grid-cols-4",
	8: "grid-cols-2 @2xl:grid-cols-4",
};

export function StatsView({ block }: { block: StatsBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	return (
		<dl
			className={`m-0 grid gap-2 ${STATS_GRID[block.items.length] ?? STATS_GRID[8]}`}
		>
			{block.items.map((it, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 读数可能重名，顺序即身份
					key={i}
					className="view-tray flex min-w-0 flex-col gap-0.5 px-3.5 py-3"
				>
					<dt
						className="truncate text-[0.71875rem] text-faint"
						title={it.label}
					>
						{it.label}
					</dt>
					<dd className="m-0 break-words font-medium text-[1.375rem] text-fg tabular-nums leading-[1.875rem] tracking-[-0.02em]">
						{fmt(it.value)}
					</dd>
					{(it.delta || it.trend) && (
						<dd
							className={`m-0 flex items-center gap-1 text-[0.71875rem] tabular-nums ${it.trend === "up" ? "text-warn-ink" : it.trend === "down" ? "text-ok-ink" : "text-muted"}`}
						>
							{it.trend && (
								<Icon
									name={TREND_ICON[it.trend]}
									size={13}
									role="img"
									className="shrink-0"
									aria-label={t(`view.block.trend.${it.trend}`)}
								/>
							)}
							{it.delta && <span className="min-w-0 truncate">{it.delta}</span>}
						</dd>
					)}
					{it.hint && <dd className="m-0 text-faint text-xs">{it.hint}</dd>}
				</div>
			))}
		</dl>
	);
}

/** 键值：两列网格（标签列共用最宽的那格），行间发丝线。 */
export function KeyValueView({ block }: { block: KeyValueBlock }): ReactNode {
	const fmt = useFormatValue();
	const { limit, note } = useFirstItems(block.items.length, "items");
	const list = (
		<dl className="view-rows m-0 grid grid-cols-[minmax(5rem,max-content)_minmax(0,1fr)] gap-x-[18px]">
			{block.items.slice(0, limit).map((it, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 键值可能重名，顺序即身份
					key={i}
					className="col-span-full grid grid-cols-subgrid items-baseline py-1.5"
				>
					<dt className="text-faint text-xs">{it.label}</dt>
					<dd className="m-0 min-w-0 break-words text-[0.78125rem] text-fg tabular-nums">
						{fmt(it.value)}
					</dd>
				</div>
			))}
		</dl>
	);
	return <WithNote note={note}>{list}</WithNote>;
}

/** 数据块与它下方的总数；没有总数时不加外层。 */
export function WithNote({
	note,
	children,
}: {
	note: ReactNode;
	children: ReactNode;
}): ReactNode {
	return note ? (
		<div className="flex min-w-0 flex-col gap-1">
			{children}
			{note}
		</div>
	) : (
		children
	);
}

const ALIGN = {
	left: "text-left",
	right: "text-right",
	center: "text-center",
} as const;

function Cell({
	value,
	fmt,
}: {
	value: TableCell;
	fmt: (v: string | number) => string;
}): ReactNode {
	const { t } = useTranslation();
	if (value === null) return null;
	if (typeof value === "boolean")
		return (
			<Icon
				name={value ? "check" : "minus"}
				size={14}
				className={`inline-block ${value ? "text-fg" : "text-ghost"}`}
				role="img"
				aria-label={t(value ? "view.block.yes" : "view.block.no")}
			/>
		);
	return fmt(value);
}

export function TableView({ block }: { block: TableBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	const { limit, note } = useFirstItems(block.rows.length, "rows");
	return (
		<figure className="m-0 flex min-w-0 flex-col gap-1.5">
			{block.caption && (
				<figcaption className="font-medium text-muted text-xs">
					{block.caption}
				</figcaption>
			)}
			<div className="view-tray max-h-[28rem] overflow-auto">
				<table className="w-full border-collapse text-[0.78125rem]">
					<thead className="sticky top-0 z-10 bg-[var(--view-under)]">
						<tr>
							{block.columns.map((c) => (
								<th
									key={c.key}
									scope="col"
									className={`break-keep px-3.5 py-2 font-medium text-[0.71875rem] text-faint ${ALIGN[c.align]}`}
								>
									{c.label}
								</th>
							))}
						</tr>
					</thead>
					<tbody>
						{block.rows.length === 0 && (
							<tr className="border-border border-t">
								<td
									colSpan={block.columns.length}
									className="px-3.5 py-3 text-center text-faint text-xs"
								>
									{t("view.block.tableEmpty")}
								</td>
							</tr>
						)}
						{block.rows.slice(0, limit).map((row, ri) => (
							// biome-ignore lint/suspicious/noArrayIndexKey: 行没有键，顺序即身份
							<tr key={ri} className="border-border border-t">
								{block.columns.map((c) => (
									<td
										key={c.key}
										className={`break-keep px-3.5 py-2 align-top text-fg tabular-nums [overflow-wrap:anywhere] ${ALIGN[c.align]}`}
									>
										<Cell value={row[c.key] ?? null} fmt={fmt} />
									</td>
								))}
							</tr>
						))}
					</tbody>
				</table>
			</div>
			{note}
		</figure>
	);
}

const ROW = "flex min-w-0 items-start gap-[11px] px-3.5 py-[11px]";
const LINK_ROW = `${ROW} text-inherit no-underline transition-colors duration-150 hover:bg-hover focus-visible:-outline-offset-2 focus-visible:outline-2 focus-visible:outline-[var(--ring)] group-first/row:rounded-t-[inherit] group-last/row:rounded-b-[inherit]`;

/**
 * 列表：收进托盘，行间发丝线。前置位依次是序号、图标章（给了图标或语气）、方点；尾部是状态标签（尾值）与 meta；
 * 带 url 的行整行是新窗口链接。给了语气的条目：图标章与尾值都取语气色，没给图标时用语气图标。
 */
export function ListView({ block }: { block: ListBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	const anyDesc = block.items.some((it) => it.description);
	const { limit, note } = useFirstItems(block.items.length, "items");
	const items = block.items.slice(0, limit).map((it, i) => {
		const tone = it.tone ?? "neutral";
		const mark = it.icon ?? (it.tone ? TONE_ICON[it.tone] : undefined);
		const content = (
			<>
				{block.ordered ? (
					<span className="w-5 shrink-0 text-right text-faint text-xs tabular-nums leading-5">
						{i + 1}.
					</span>
				) : mark ? (
					<span
						aria-hidden
						className={`-mt-px grid size-[22px] shrink-0 place-items-center rounded-[7px] text-[var(--view-tone)] ${TONE_VARS[tone]} ${TONE_WASH}`}
					>
						<Icon name={mark} size={13} />
					</span>
				) : (
					<span aria-hidden className="grid size-5 shrink-0 place-items-center">
						<span className="size-1.5 rounded-[2px] bg-ghost" />
					</span>
				)}
				<div className="min-w-0 flex-1">
					<div
						className={`break-words text-fg text-sm leading-5 ${it.description ? "font-semibold" : ""}`}
					>
						{it.title}
					</div>
					{it.description && (
						<p className="m-0 break-words text-muted text-xs leading-[1.125rem]">
							{it.description}
						</p>
					)}
				</div>
				{(it.value !== undefined || it.meta) && (
					<div className="flex max-w-[45%] shrink-0 flex-col items-end gap-0.5 pt-px">
						{it.value !== undefined &&
							(it.tone ? (
								<TonePill tone={it.tone}>{fmt(it.value)}</TonePill>
							) : (
								<span className="text-fg text-sm tabular-nums leading-5">
									{fmt(it.value)}
								</span>
							))}
						{it.meta && (
							<span className="max-w-full truncate text-faint text-xs tabular-nums leading-[1.125rem]">
								{it.meta}
							</span>
						)}
					</div>
				)}
				{it.url && (
					<Icon
						name="arrowUpRight"
						size={13}
						className="mt-[3px] shrink-0 text-ghost"
					/>
				)}
			</>
		);
		return (
			// biome-ignore lint/suspicious/noArrayIndexKey: 列表项可能重名，顺序即身份
			<li key={i} className={`group/row ${it.url ? "min-w-0" : ROW}`}>
				{it.url ? (
					<a
						href={it.url}
						target="_blank"
						rel="noreferrer noopener"
						className={LINK_ROW}
					>
						{content}
						<span className="sr-only">{t("view.block.opens")}</span>
					</a>
				) : (
					content
				)}
			</li>
		);
	});
	const cls = `view-tray view-rows m-0 flex list-none flex-col p-0 ${anyDesc ? "" : "py-0.5"}`;
	return (
		<WithNote note={note}>
			{block.ordered ? (
				<ol className={cls}>{items}</ol>
			) : (
				<ul className={cls}>{items}</ul>
			)}
		</WithNote>
	);
}

/**
 * 时间线的节点：已完成是带勾的实心圆、进行中是强调色点加一圈淡光、接下来是空心圈；
 * 整条都没给状态时是事件记录，画实心小点。外圈用所在面的底色（`--view-under`）把轨道断开。
 */
function TimelineNode({
	state,
}: {
	state: "done" | "current" | "upcoming" | "event";
}): ReactNode {
	if (state === "done")
		return (
			<span className="relative z-[1] mt-[3px] grid size-3.5 place-items-center rounded-full bg-faint text-[var(--view-under)]">
				<Icon name="check" size={9} weight="bold" />
			</span>
		);
	const cls = {
		current:
			"mt-[5px] size-2.5 bg-accent shadow-[0_0_0_4px_color-mix(in_oklab,var(--brand)_18%,transparent)]",
		upcoming:
			"mt-[5px] size-2.5 bg-[var(--view-under)] inset-ring-[1.5px] inset-ring-border-strong",
		event:
			"mt-[6.5px] size-[7px] bg-ghost shadow-[0_0_0_3px_var(--view-under)]",
	}[state];
	return <span className={`relative z-[1] rounded-full ${cls}`} />;
}

const TIMELINE_TITLE = {
	done: "text-muted",
	current: "font-semibold text-fg",
	upcoming: "text-fg",
	event: "text-fg",
} as const;

/**
 * 时间线：收进托盘。整张是一个三列网格（时间 / 轨道 / 内容），每行是 subgrid，时间列取所有行里最宽的那格，
 * 轨道因此是一根直线；都没有时间时不留时间列。状态用节点 + 读屏文案表达，进行中另有一枚可见的标签。
 */
export function TimelineView({ block }: { block: TimelineBlock }): ReactNode {
	const { t } = useTranslation();
	const hasTime = block.items.some((it) => it.time);
	const hasState = block.items.some((it) => it.state);
	const { limit, note } = useFirstItems(block.items.length, "items");
	const list = (
		<ol
			className={`view-tray view-tl m-0 grid list-none gap-x-[11px] px-4 py-[13px] ${hasTime ? "grid-cols-[minmax(0,max-content)_18px_minmax(0,1fr)]" : "grid-cols-[18px_minmax(0,1fr)]"}`}
		>
			{block.items.slice(0, limit).map((it, i) => {
				const state = it.state ?? (hasState ? "upcoming" : "event");
				return (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 时间线项可能重名，顺序即身份
						key={i}
						className="group/tl col-span-full grid grid-cols-subgrid"
					>
						{hasTime && (
							<span className="whitespace-nowrap text-right font-mono text-[0.71875rem] text-faint tabular-nums leading-5">
								{it.time}
							</span>
						)}
						<span
							aria-hidden
							className="view-tl-rail relative flex justify-center"
						>
							<TimelineNode state={state} />
						</span>
						<div className="min-w-0 pb-3 group-last/tl:pb-0">
							<div
								className={`break-words text-sm leading-5 ${TIMELINE_TITLE[state]}`}
							>
								{it.title}
								{it.state === "current" && (
									<span
										aria-hidden
										className="ml-2 inline-block rounded-full bg-accent-soft px-1.5 align-[1px] font-medium text-[0.65625rem] text-accent-ink leading-4"
									>
										{t("view.block.timeline.current")}
									</span>
								)}
								{it.state && (
									<span className="sr-only">
										{` · ${t(`view.block.timeline.${it.state}`)}`}
									</span>
								)}
							</div>
							{it.description && (
								<p className="m-0 break-words text-muted text-xs leading-[1.125rem]">
									{it.description}
								</p>
							)}
						</div>
					</li>
				);
			})}
		</ol>
	);
	return <WithNote note={note}>{list}</WithNote>;
}

const RANGE_FILL: Record<Tone, string> = {
	neutral: "bg-fg/55",
	info: "bg-frost",
	success: "bg-ok",
	warning: "bg-warn",
	danger: "bg-err",
};

/** 区间：各行共用一条刻度，填充段是 low–high，可带一个标记点。 */
export function RangeView({ block }: { block: RangeBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	const pct = (v: number) =>
		((Math.min(block.max, Math.max(block.min, v)) - block.min) /
			(block.max - block.min)) *
		100;
	const show = (v: number) => `${fmt(v)}${block.unit ?? ""}`;
	// 窄容器（< 24rem）里标签单独占一行，条与读数在下一行；宽时三列网格，标签列共用宽度
	return (
		<div className="view-tray @container px-4 py-[13px]">
			<div className="grid grid-cols-[minmax(0,1fr)_max-content] gap-x-3 gap-y-1 @sm:grid-cols-[minmax(0,8.5rem)_minmax(0,1fr)_max-content] @sm:gap-y-[9px]">
				{block.items.map((it, i) => {
					const width = Math.max(pct(it.high) - pct(it.low), 2);
					const left = Math.min(pct(it.low), 100 - width);
					return (
						<div
							// biome-ignore lint/suspicious/noArrayIndexKey: 区间行可能重名，顺序即身份
							key={i}
							role="img"
							aria-label={t("view.block.range", {
								label: it.label,
								low: show(it.low),
								high: show(it.high),
							})}
							className="col-span-full grid grid-cols-subgrid items-center not-last:mb-1.5 @sm:not-last:mb-0"
						>
							<span
								title={it.label}
								className="col-span-full min-w-0 truncate text-[0.78125rem] text-fg @sm:col-span-1"
							>
								{it.label}
							</span>
							<span className="relative h-1.5 min-w-0 rounded-full bg-fg/7">
								<span
									className={`absolute inset-y-0 rounded-full ${RANGE_FILL[it.tone]}`}
									style={{ left: `${left}%`, width: `${width}%` }}
								/>
								{it.marker !== undefined && (
									<span
										className="absolute top-1/2 size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-panel shadow-[0_0_0_2px_var(--text),0_1px_3px_oklch(var(--shadow-color)/0.3)]"
										style={{ left: `${pct(it.marker)}%` }}
									/>
								)}
							</span>
							<span
								aria-hidden
								className="whitespace-nowrap text-right font-mono text-[0.71875rem] text-muted tabular-nums"
							>
								{fmt(it.low)}
								<span className="px-0.5 text-ghost">–</span>
								{show(it.high)}
							</span>
						</div>
					);
				})}
			</div>
		</div>
	);
}

/** 来源：链接图标 + 「来源」，各条带上标序号，有地址的是新窗口链接；末尾是带时钟的数据读取时间。 */
export function SourcesView({ block }: { block: SourcesBlock }): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-[0.71875rem] text-faint">
			<span aria-hidden className="inline-flex items-center gap-[5px]">
				<Icon name="link" size={12} />
				{t("view.block.sources")}
			</span>
			<ul
				aria-label={t("view.block.sources")}
				className="m-0 flex min-w-0 list-none flex-wrap items-center gap-x-2.5 gap-y-1 p-0"
			>
				{block.items.map((it, i) => (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 来源可能重名，顺序即身份
						key={i}
						className="inline-flex min-w-0 items-baseline"
					>
						<sup
							aria-hidden
							className="mr-0.5 font-mono text-[0.59375rem] text-ghost"
						>
							{i + 1}
						</sup>
						{it.url ? (
							<a
								href={it.url}
								target="_blank"
								rel="noreferrer noopener"
								title={it.label}
								className="truncate py-0.5 text-muted underline decoration-fg/20 underline-offset-[3px] transition-colors duration-150 hover:text-fg hover:decoration-current"
							>
								{it.label}
							</a>
						) : (
							<span className="truncate">{it.label}</span>
						)}
					</li>
				))}
			</ul>
			{block.asOf && (
				<span className="inline-flex shrink-0 items-center gap-1 font-mono text-[0.6875rem] tabular-nums">
					<Icon name="clock" size={12} aria-hidden />
					{t("view.block.asOf", { time: block.asOf })}
				</span>
			)}
		</div>
	);
}

export function ProgressView({ block }: { block: ProgressBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	const readout =
		block.max === 100
			? `${fmt(Math.round(block.value))}%`
			: `${fmt(block.value)} / ${fmt(block.max)}`;
	return (
		<div className="flex flex-col gap-[7px]">
			<div className="flex items-baseline justify-between gap-3">
				<span className="min-w-0 truncate text-[0.78125rem] text-fg">
					{block.label}
				</span>
				<span className="shrink-0 font-mono font-medium text-[0.71875rem] text-fg tabular-nums">
					{readout}
				</span>
			</div>
			<Meter
				value={block.value}
				max={block.max}
				tone={TONE[block.tone]}
				label={block.label ?? t("view.block.progress")}
			/>
		</div>
	);
}

/** 图片：地址已由规格限定为 `https://` 或 `data:image/`；不带 Referer。 */
export function ImageView({ block }: { block: ImageBlock }): ReactNode {
	return (
		<figure className="m-0 flex flex-col items-start gap-1.5">
			<img
				src={block.src}
				alt={block.alt}
				loading="lazy"
				decoding="async"
				referrerPolicy="no-referrer"
				className="block h-auto max-h-[28rem] max-w-full rounded-md shadow-[0_0_0_1px_var(--view-edge),0_6px_18px_-10px_oklch(var(--shadow-color)/calc(0.25*var(--shadow-k)))]"
			/>
			{block.caption && (
				<figcaption className="self-stretch text-center text-[0.71875rem] text-faint">
					{block.caption}
				</figcaption>
			)}
		</figure>
	);
}
