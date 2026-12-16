/** 声明式视图的静态块：标题、正文、徽标、提示、分隔线、读数、键值、表格、列表、进度、图片、时间线、区间、来源。 */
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
import {
	BADGE_TONE,
	Badge,
	KeyValue,
	Meter,
	type Tone as UiTone,
} from "../ui/data";
import { Icon, type IconName } from "../ui/icons";

/** 视图的语气 → 界面元件的语气：info 用霜蓝，不占强调色（强调色只给「需要你」的东西）。 */
const TONE: Record<Tone, UiTone> = {
	neutral: "neutral",
	info: "frost",
	success: "ok",
	warning: "warn",
	danger: "err",
};

/** 按界面语言格式化数值；字符串原样显示。 */
function useFormatValue(): (v: string | number) => string {
	const { i18n } = useTranslation();
	const nf = new Intl.NumberFormat(i18n.language);
	return (v) => (typeof v === "number" ? nf.format(v) : v);
}

const HEADING_CLASS = {
	1: "font-semibold text-base text-fg leading-6",
	2: "font-medium text-fg text-sm leading-5",
	3: "font-medium text-muted text-xs leading-5",
} as const;

export function HeadingView({ block }: { block: HeadingBlock }): ReactNode {
	const cls = `m-0 text-balance ${HEADING_CLASS[block.level]}`;
	if (block.level === 1) return <h3 className={cls}>{block.text}</h3>;
	if (block.level === 2) return <h4 className={cls}>{block.text}</h4>;
	return <h5 className={cls}>{block.text}</h5>;
}

/** Markdown 正文：不加载图片（显示成链接），不渲染内嵌 HTML。 */
export function TextView({
	block,
	streaming,
}: {
	block: TextBlock;
	streaming: boolean;
}): ReactNode {
	return (
		<div className={`view-md ${block.muted ? "text-muted" : "text-fg"}`}>
			<Markdown text={block.text} streaming={streaming} images={false} />
		</div>
	);
}

export function BadgesView({ block }: { block: BadgesBlock }): ReactNode {
	return (
		<div className="flex flex-wrap gap-1.5">
			{block.items.map((it, i) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: 徽标可能重名，顺序即身份
				<Badge key={i} tone={TONE[it.tone]} title={it.label}>
					{it.label}
				</Badge>
			))}
		</div>
	);
}

/** 提示的语气：淡底 + 图标色（中性用视图淡底），不加描边。 */
const ALERT_TONE = {
	neutral: { box: "view-wash", icon: "text-muted", name: "info" },
	info: { box: "bg-frost/8", icon: "text-frost", name: "info" },
	success: { box: "bg-ok/8", icon: "text-ok", name: "checkCircle" },
	warning: { box: "bg-warn/10", icon: "text-warn", name: "alert" },
	danger: { box: "bg-err/8", icon: "text-err", name: "alert" },
} as const satisfies Record<
	Tone,
	{ box: string; icon: string; name: IconName }
>;

export function AlertView({ block }: { block: AlertBlock }): ReactNode {
	const tone = ALERT_TONE[block.tone];
	return (
		<div
			role="note"
			className={`flex items-start gap-2 rounded-md px-3 py-2.5 ${tone.box}`}
		>
			<Icon
				name={tone.name}
				size={14}
				className={`mt-0.5 shrink-0 ${tone.icon}`}
			/>
			<div className="min-w-0 flex-1">
				{block.title && (
					<div className="font-medium text-fg text-sm leading-5">
						{block.title}
					</div>
				)}
				<div className="whitespace-pre-wrap text-muted text-xs leading-5">
					{block.text}
				</div>
			</div>
		</div>
	);
}

export function DividerView(): ReactNode {
	return <hr className="m-0 border-0 border-border/70 border-t" />;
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
		<dl className={`m-0 grid gap-2 ${STATS_GRID[block.items.length]}`}>
			{block.items.map((it, i) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 读数可能重名，顺序即身份
					key={i}
					className="view-wash flex min-w-0 flex-col gap-1 rounded-md px-3 py-2.5"
				>
					<dt className="truncate text-muted text-xs" title={it.label}>
						{it.label}
					</dt>
					<dd className="m-0 break-words font-normal text-2xl text-fg tabular-nums leading-8 tracking-tight">
						{fmt(it.value)}
					</dd>
					{(it.delta || it.trend) && (
						<dd className="m-0 flex items-center gap-1 text-muted text-xs tabular-nums">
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

export function KeyValueView({ block }: { block: KeyValueBlock }): ReactNode {
	const fmt = useFormatValue();
	return (
		<KeyValue
			rows={block.items.map((it, i) => ({
				key: String(i),
				label: it.label,
				value: <span className="tabular-nums">{fmt(it.value)}</span>,
			}))}
		/>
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
				className={`inline-block ${value ? "text-fg" : "text-faint"}`}
				role="img"
				aria-label={t(value ? "view.block.yes" : "view.block.no")}
			/>
		);
	return fmt(value);
}

export function TableView({ block }: { block: TableBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	return (
		<figure className="m-0 flex min-w-0 flex-col gap-1.5">
			{block.caption && (
				<figcaption className="font-medium text-muted text-xs">
					{block.caption}
				</figcaption>
			)}
			<div className="view-wash max-h-[28rem] overflow-auto rounded-md">
				<table className="w-full border-collapse text-sm">
					<thead className="view-wash sticky top-0 z-10">
						<tr>
							{block.columns.map((c) => (
								<th
									key={c.key}
									scope="col"
									className={`break-keep px-3 py-2 font-medium text-muted text-xs ${ALIGN[c.align]}`}
								>
									{c.label}
								</th>
							))}
						</tr>
					</thead>
					<tbody>
						{block.rows.length === 0 && (
							<tr className="border-border/60 border-t">
								<td
									colSpan={block.columns.length}
									className="px-3 py-3 text-center text-faint text-xs"
								>
									{t("view.block.tableEmpty")}
								</td>
							</tr>
						)}
						{block.rows.map((row, ri) => (
							// biome-ignore lint/suspicious/noArrayIndexKey: 行没有键，顺序即身份
							<tr key={ri} className="border-border/60 border-t">
								{block.columns.map((c) => (
									<td
										key={c.key}
										className={`break-keep px-3 py-2 align-top text-fg tabular-nums [overflow-wrap:anywhere] ${ALIGN[c.align]}`}
									>
										<Cell value={row[c.key] ?? null} fmt={fmt} />
									</td>
								))}
							</tr>
						))}
					</tbody>
				</table>
			</div>
		</figure>
	);
}

const ROW = "flex min-w-0 items-start gap-2.5 rounded-sm py-1.5";
const LINK_ROW = `${ROW} -mx-2 px-2 text-inherit no-underline transition-colors duration-150 hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)]`;

/** 列表：前置位依次是序号、图标块、圆点；尾部是尾值与 meta；带 url 的行整行是新窗口链接。 */
export function ListView({ block }: { block: ListBlock }): ReactNode {
	const { t } = useTranslation();
	const fmt = useFormatValue();
	const items = block.items.map((it, i) => {
		const content = (
			<>
				{block.ordered ? (
					<span className="w-5 shrink-0 text-right text-faint text-xs tabular-nums leading-5">
						{i + 1}.
					</span>
				) : it.icon ? (
					<span
						aria-hidden
						className={`grid size-5 shrink-0 place-items-center rounded-xs ${BADGE_TONE[TONE[it.tone ?? "neutral"]]}`}
					>
						<Icon name={it.icon} size={13} />
					</span>
				) : (
					<span
						aria-hidden
						className="grid h-5 w-5 shrink-0 place-items-center"
					>
						<span className="size-1 rounded-full bg-ghost" />
					</span>
				)}
				<div className="min-w-0 flex-1">
					<div
						className={`break-words text-fg text-sm leading-5 ${it.description ? "font-medium" : ""}`}
					>
						{it.title}
					</div>
					{it.description && (
						<p className="m-0 break-words text-muted text-xs leading-5">
							{it.description}
						</p>
					)}
				</div>
				{(it.value !== undefined || it.meta) && (
					<div className="flex max-w-[45%] shrink-0 flex-col items-end">
						{it.value !== undefined && (
							<span className="text-fg text-sm tabular-nums leading-5">
								{fmt(it.value)}
							</span>
						)}
						{it.meta && (
							<span className="max-w-full truncate text-faint text-xs tabular-nums leading-5">
								{it.meta}
							</span>
						)}
					</div>
				)}
				{it.url && (
					<Icon
						name="arrowUpRight"
						size={12}
						className="mt-1 shrink-0 text-faint"
					/>
				)}
			</>
		);
		return (
			// biome-ignore lint/suspicious/noArrayIndexKey: 列表项可能重名，顺序即身份
			<li key={i} className={it.url ? "min-w-0" : ROW}>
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
	const cls = "m-0 flex list-none flex-col gap-0.5 p-0";
	return block.ordered ? (
		<ol className={cls}>{items}</ol>
	) : (
		<ul className={cls}>{items}</ul>
	);
}

const TIMELINE_DOT = {
	done: "bg-fg/45",
	current: "bg-fg ring-[3px] ring-fg/12",
	upcoming: "bg-panel inset-ring-1 inset-ring-border-strong",
} as const;
const TIMELINE_TITLE = {
	done: "text-muted",
	current: "font-medium text-fg",
	upcoming: "text-fg",
} as const;

/** 时间线：左列时间（都没有时不留）、中列轨道与圆点、右列内容；状态用圆点 + 读屏文案表达。 */
export function TimelineView({ block }: { block: TimelineBlock }): ReactNode {
	const { t } = useTranslation();
	const hasTime = block.items.some((it) => it.time);
	const n = block.items.length;
	return (
		<ol className="m-0 flex list-none flex-col p-0">
			{block.items.map((it, i) => {
				const last = i === n - 1;
				const state = it.state ?? "upcoming";
				// 连线接在圆点中心（mt-1.5 + 半个 size-2 = 0.625rem）：首项从圆点往下，末项从上到圆点
				const line =
					i === 0 ? "top-2.5 bottom-0" : last ? "top-0 h-2.5" : "inset-y-0";
				return (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 时间线项可能重名，顺序即身份
						key={i}
						className={
							hasTime
								? "grid grid-cols-[minmax(0,max-content)_0.75rem_minmax(0,1fr)] gap-x-2.5"
								: "grid grid-cols-[0.75rem_minmax(0,1fr)] gap-x-2.5"
						}
					>
						{hasTime && (
							<span className="whitespace-nowrap text-right text-faint text-xs tabular-nums leading-5">
								{it.time}
							</span>
						)}
						<span aria-hidden className="relative flex justify-center">
							{n > 1 && <span className={`absolute w-px bg-border ${line}`} />}
							<span
								className={`relative z-[1] mt-1.5 size-2 rounded-full ${TIMELINE_DOT[state]}`}
							/>
						</span>
						<div className={`min-w-0 ${last ? "pb-0" : "pb-3"}`}>
							<div
								className={`break-words text-sm leading-5 ${TIMELINE_TITLE[state]}`}
							>
								{it.title}
								{it.state && (
									<span className="sr-only">
										{` · ${t(`view.block.timeline.${it.state}`)}`}
									</span>
								)}
							</div>
							{it.description && (
								<p className="m-0 break-words text-muted text-xs leading-5">
									{it.description}
								</p>
							)}
						</div>
					</li>
				);
			})}
		</ol>
	);
}

const RANGE_FILL: Record<Tone, string> = {
	neutral: "bg-fg/70",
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
	return (
		<div className="flex flex-col gap-2">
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
						className="flex items-center gap-2.5"
					>
						<span
							title={it.label}
							className="w-[30%] max-w-32 min-w-0 shrink-0 truncate text-fg text-sm"
						>
							{it.label}
						</span>
						<span className="min-w-10 shrink-0 whitespace-nowrap text-right text-muted text-xs tabular-nums">
							{show(it.low)}
						</span>
						<span className="relative h-1.5 min-w-0 flex-1 rounded-full bg-fg/10">
							<span
								className={`absolute inset-y-0 rounded-full ${RANGE_FILL[it.tone]}`}
								style={{ left: `${left}%`, width: `${width}%` }}
							/>
							{it.marker !== undefined && (
								<span
									className="absolute top-1/2 size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-fg ring-2 ring-panel"
									style={{ left: `${pct(it.marker)}%` }}
								/>
							)}
						</span>
						<span className="min-w-10 shrink-0 whitespace-nowrap text-fg text-xs tabular-nums">
							{show(it.high)}
						</span>
					</div>
				);
			})}
		</div>
	);
}

/** 来源：一行小字，有地址的是新窗口链接，末尾是数据读取时间。 */
export function SourcesView({ block }: { block: SourcesBlock }): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-faint text-xs">
			<ul
				aria-label={t("view.block.sources")}
				className="m-0 flex min-w-0 list-none flex-wrap items-center gap-x-3 gap-y-1 p-0"
			>
				{block.items.map((it, i) => (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 来源可能重名，顺序即身份
						key={i}
						className="inline-flex min-w-0 items-center gap-1.5"
					>
						<span
							aria-hidden
							className="size-1 shrink-0 rounded-full bg-ghost"
						/>
						{it.url ? (
							<a
								href={it.url}
								target="_blank"
								rel="noreferrer noopener"
								title={it.label}
								className="truncate py-1 text-muted underline-offset-2 transition-colors duration-150 hover:text-fg hover:underline"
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
				<span className="ml-auto shrink-0 tabular-nums">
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
		<div className="flex flex-col gap-1.5">
			<div className="flex items-baseline justify-between gap-3">
				<span className="min-w-0 truncate text-fg text-sm">{block.label}</span>
				<span className="shrink-0 text-muted text-xs tabular-nums">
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
				className="block h-auto max-h-[28rem] max-w-full rounded-md"
			/>
			{block.caption && (
				<figcaption className="text-faint text-xs">{block.caption}</figcaption>
			)}
		</figure>
	);
}
