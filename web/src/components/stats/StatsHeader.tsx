/**
 * 统计页页头（标题）与工具行：范围（分段 + 日历菜单，每项带 `data-range`）、筛选菜单、已选筛选的胶囊（各带清除）、
 * 导出菜单（`data-testid="stats-export"`，三项都是带 `download` 的同源链接）。用量 / orb / 产出的切换在 StatsNav。
 */

import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useProjects } from "../../api/queries";
import { useSpaces } from "../../api/space-queries";
import { useUsageStats } from "../../api/stats-queries";
import { useIndex } from "../../state/stores";
import { PageHeader, usePageTopInset } from "../layout/PageHeader";
import { Floating } from "../ui/Floating";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import {
	Button,
	Dialog,
	Field,
	IconButton,
	Menu,
	type MenuItem,
	TextInput,
	tabClass,
} from "../ui/primitives";
import { BUDGET_PATH, BudgetSettingsLink } from "./BudgetCard";
import { groupName, OTHER_KEY, rangeText, statCost } from "./format";
import { statsTabPath } from "./StatsNav";
import { useStatsSize } from "./size";
import {
	DEFAULT_PARAMS,
	FILTER_KEYS,
	type FilterKey,
	localDate,
	RANGES,
	type RangeKey,
	STATS_TABS,
	type StatsParams,
	type StatsTab,
	type StatsWindow,
} from "./statsParams";

export interface ExportLinks {
	viewCsv: string;
	viewJson: string;
	recordsCsv: string;
}

export function StatsTitleBar({
	tab,
	params,
}: {
	tab: StatsTab;
	params: StatsParams;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	return (
		<PageHeader
			icon="chart"
			title={t("stats.title")}
			nav={{
				id: "page:stats",
				menu: [
					STATS_TABS.map((k) => ({
						key: k,
						label: t(`stats.tabs.${k}`),
						checked: k === tab,
						onSelect: () => navigate(statsTabPath(k, params)),
					})),
				],
			}}
		/>
	);
}

function CustomRangeDialog({
	params,
	onApply,
	onClose,
}: {
	params: StatsParams;
	onApply: (from: string, to: string) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const today = localDate(Date.now());
	const [from, setFrom] = useState(
		params.from ?? localDate(Date.now() - 6 * 86_400_000),
	);
	const [to, setTo] = useState(params.to ?? today);
	const valid = Boolean(from && to && from <= to);
	return (
		<Dialog
			open
			title={t("stats.custom.title")}
			onClose={onClose}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="primary"
						disabled={!valid}
						onClick={() => onApply(from, to)}
					>
						{t("stats.custom.apply")}
					</Button>
				</>
			}
		>
			<div data-leave-free="" className="grid grid-cols-2 gap-3">
				<Field label={t("stats.custom.from")}>
					<TextInput
						type="date"
						value={from}
						max={today}
						onChange={(e) => setFrom(e.target.value)}
					/>
				</Field>
				<Field label={t("stats.custom.to")}>
					<TextInput
						type="date"
						value={to}
						max={today}
						onChange={(e) => setTo(e.target.value)}
					/>
				</Field>
			</div>
		</Dialog>
	);
}

/** 分段里直接能点的范围；「本月」与自定义在旁边的日历菜单里。 */
const QUICK: readonly RangeKey[] = RANGES.filter(
	(r) => r !== "month" && r !== "custom",
);

function RangePicker({
	params,
	onChange,
}: {
	params: StatsParams;
	onChange: (patch: Partial<StatsParams>) => void;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const [custom, setCustom] = useState(false);
	const pick = (range: RangeKey) =>
		onChange({ range, from: undefined, to: undefined });
	const other = params.range === "month" || params.range === "custom";
	return (
		<>
			{/* biome-ignore lint/a11y/useSemanticElements: 分段按钮（aria-pressed），不是表单字段集 */}
			<div
				role="group"
				aria-label={t("stats.range.label")}
				className={`flex min-w-0 items-center gap-0.5 rounded-full bg-inset p-0.5 ${compact ? "flex-1" : "shrink-0"}`}
			>
				{QUICK.map((r) => (
					<button
						key={r}
						type="button"
						data-range={r}
						aria-pressed={params.range === r}
						onClick={() => pick(r)}
						className={`${tabClass(params.range === r)} ${compact ? "h-8 flex-1 justify-center px-0!" : ""} ${params.range === r ? "bg-[var(--segment-on)] shadow-xs" : ""}`}
					>
						{t(`stats.range.${r}`)}
					</button>
				))}
			</div>
			<Menu
				align={compact ? "right" : "left"}
				className="shrink-0"
				trigger={(p) => (
					<IconButton
						icon="calendar"
						label={t("stats.range.custom")}
						active={other}
						data-testid="stats-calendar"
						{...p}
					/>
				)}
				items={[
					{
						key: "month",
						label: t("stats.range.month"),
						checked: params.range === "month",
						attrs: { "data-range": "month" },
						onSelect: () => pick("month"),
					},
					{
						key: "custom",
						label: `${t("stats.range.custom")}…`,
						checked: params.range === "custom",
						attrs: { "data-range": "custom" },
						onSelect: () => setCustom(true),
					},
				]}
			/>
			{custom && (
				<CustomRangeDialog
					params={params}
					onClose={() => setCustom(false)}
					onApply={(from, to) => {
						setCustom(false);
						onChange({ range: "custom", from, to });
					}}
				/>
			)}
		</>
	);
}

/** 筛选菜单能选的维度；模型和线程从图表、表格里点进去 */
const MENU_KEYS = ["provider", "project", "space"] as const;
type MenuKey = (typeof MENU_KEYS)[number];

/** 某一维度的可选项：这段时间里用过的，按花费从多到少。菜单打开才取。 */
function useFilterItems(
	key: MenuKey,
	params: StatsParams,
	w: StatsWindow,
	enabled: boolean,
	onChange: (patch: Partial<StatsParams>) => void,
): MenuItem[] {
	const { t } = useTranslation();
	const { data } = useUsageStats(
		{ from: w.from, to: w.to, tz: w.tz, groupBy: key },
		enabled,
	);
	const cur = params[key];
	return [
		{
			key: "",
			label: t("stats.allOf.any"),
			checked: !cur,
			onSelect: () => onChange({ [key]: undefined }),
		},
		...(data?.groups ?? [])
			.filter((g) => g.key !== OTHER_KEY)
			.map((g) => {
				const id = g.key || "none";
				const { name } = groupName(key, g, t);
				return {
					key: id,
					label: name,
					...(key === "provider"
						? { leading: <ModelLogo provider={g.key} size={14} /> }
						: {}),
					hint: statCost(g.costUsd),
					checked: cur === id,
					onSelect: () => onChange({ [key]: id }),
				};
			}),
	];
}

function FilterMenu({
	k,
	params,
	window: w,
	onChange,
}: {
	k: MenuKey;
	params: StatsParams;
	window: StatsWindow;
	onChange: (patch: Partial<StatsParams>) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const items = useFilterItems(k, params, w, open, onChange);
	return (
		<Menu
			align="left"
			className="shrink-0"
			onOpenChange={setOpen}
			trigger={(p) => (
				<Button size="sm" variant="ghost" data-filter-menu={k} {...p}>
					{t(`stats.allOf.${k}`)}
					<Icon name="chevronDown" size={11} className="text-faint" />
				</Button>
			)}
			items={items}
		/>
	);
}

/** 手机上筛选与导出收进一个菜单，工具行只占一行，滚动时不挡内容。 */
function CompactFilters({
	keys,
	params,
	window: w,
	onChange,
	links,
	budgetLink,
}: {
	keys: readonly MenuKey[];
	params: StatsParams;
	window: StatsWindow;
	onChange: (patch: Partial<StatsParams>) => void;
	links: ExportLinks;
	budgetLink: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [open, setOpen] = useState(false);
	const items = {
		provider: useFilterItems("provider", params, w, open, onChange),
		project: useFilterItems("project", params, w, open, onChange),
		space: useFilterItems("space", params, w, open, onChange),
	};
	return (
		<Menu
			align="right"
			className="shrink-0"
			onOpenChange={setOpen}
			trigger={(p) => (
				<IconButton
					icon="funnel"
					label={t("stats.allOf.filter")}
					data-testid="stats-filters"
					{...p}
				/>
			)}
			items={[
				...keys.map((k) => ({
					key: k,
					label: t(`stats.allOf.${k}`),
					children: items[k],
				})),
				...exportItems(links, t).map((it, i) => ({
					key: it.key,
					label: it.label,
					icon: "download" as const,
					divider: i === 0,
					onSelect: () => download(it.href),
				})),
				...(budgetLink
					? [
							{
								key: "budget",
								label: t("stats.budget.open"),
								icon: "coin" as const,
								divider: true,
								onSelect: () => navigate(BUDGET_PATH),
							},
						]
					: []),
			]}
		/>
	);
}

/** 点一个带 `download` 的链接，与桌面导出菜单里的 `<a download>` 走同一条路（App 壳按点击事件接管下载）。 */
function download(href: string): void {
	const a = document.createElement("a");
	a.href = href;
	a.download = "";
	document.body.append(a);
	a.click();
	a.remove();
}

function exportItems(
	links: ExportLinks,
	t: TFunction,
): { key: string; href: string; label: string }[] {
	return [
		{ key: "view-csv", href: links.viewCsv, label: t("stats.export.viewCsv") },
		{
			key: "view-json",
			href: links.viewJson,
			label: t("stats.export.viewJson"),
		},
		{
			key: "records-csv",
			href: links.recordsCsv,
			label: t("stats.export.recordsCsv"),
		},
	];
}

/** 已选筛选的胶囊：名称取项目 / 空间列表、线程索引与模型短名；`none` = 无项目 / 无空间。 */
function FilterChips({
	params,
	window: w,
	keys,
	onChange,
}: {
	params: StatsParams;
	window: StatsWindow;
	keys: readonly FilterKey[];
	onChange: (patch: Partial<StatsParams>) => void;
}): ReactNode {
	const { t } = useTranslation();
	const projects = useProjects();
	const spaces = useSpaces();
	const threads = useIndex((s) => s.threads);
	const nameOf = (k: FilterKey, v: string): string => {
		if (v === "none" && (k === "project" || k === "space"))
			return t(`stats.emptyKey.${k}`);
		if (k === "project")
			return projects.data?.projects.find((p) => p.id === v)?.name ?? v;
		if (k === "space")
			return spaces.data?.spaces?.find((s) => s.id === v)?.name ?? v;
		if (k === "thread") return threads[v]?.title || v.slice(0, 12);
		return groupName(k === "provider" ? "provider" : "model", { key: v }, t)
			.name;
	};
	const active = FILTER_KEYS.filter((k) => keys.includes(k) && params[k]);
	const dated = params.range === "custom";
	if (active.length === 0 && !dated) return null;
	const chip =
		"inline-flex h-7 min-w-0 max-w-full items-center gap-1 rounded-full bg-accent-soft pr-0.5 pl-2.5 text-xs @xl:max-w-80";
	return (
		<ul className="flex min-w-0 basis-full flex-wrap items-center gap-1.5">
			{dated && (
				<li data-filter="range" className={chip}>
					<span className="min-w-0 truncate text-fg tabular-nums">
						{rangeText(w.from, w.to)}
					</span>
					<IconButton
						icon="close"
						box="xs"
						label={t("stats.filter.clear", {
							name: rangeText(w.from, w.to),
						})}
						onClick={() =>
							onChange({
								range: DEFAULT_PARAMS.range,
								from: undefined,
								to: undefined,
							})
						}
					/>
				</li>
			)}
			{active.map((k) => {
				const name = nameOf(k, params[k] ?? "");
				return (
					<li key={k} data-filter={k} className={chip}>
						<span className="shrink-0 text-accent">
							{t(`stats.filter.${k}`)}
						</span>
						<span className="min-w-0 truncate text-fg">{name}</span>
						<IconButton
							icon="close"
							box="xs"
							label={t("stats.filter.clear", { name })}
							onClick={() => onChange({ [k]: undefined })}
						/>
					</li>
				);
			})}
		</ul>
	);
}

/** 导出菜单：顶层浮层（ui/Floating）里三条带 `download` 的链接；外点 / Esc 关闭。 */
function ExportMenu({ links }: { links: ExportLinks }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const ref = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (!open) return;
		const onDown = (e: MouseEvent) => {
			if (ref.current && !ref.current.contains(e.target as Node))
				setOpen(false);
		};
		const onKey = (e: KeyboardEvent) => {
			if (e.key === "Escape") setOpen(false);
		};
		document.addEventListener("mousedown", onDown);
		window.addEventListener("keydown", onKey);
		return () => {
			document.removeEventListener("mousedown", onDown);
			window.removeEventListener("keydown", onKey);
		};
	}, [open]);
	const items = exportItems(links, t);
	return (
		<div ref={ref} className="relative shrink-0">
			<Button
				size="sm"
				variant="ghost"
				icon="download"
				data-testid="stats-export"
				aria-haspopup="menu"
				aria-expanded={open}
				onClick={() => setOpen((v) => !v)}
			>
				{t("stats.export.button")}
			</Button>
			{open && (
				<Floating
					role="menu"
					align="end"
					className="min-w-52"
					bodyClassName="p-1"
				>
					{items.map((it) => (
						<a
							key={it.key}
							role="menuitem"
							href={it.href}
							download
							data-export={it.key}
							onClick={() => setOpen(false)}
							className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-fg text-sm hover:bg-hover"
						>
							<Icon name="download" size={14} className="shrink-0 text-muted" />
							<span className="min-w-0 flex-1 truncate">{it.label}</span>
						</a>
					))}
				</Floating>
			)}
		</div>
	);
}

/** 工具行：范围、筛选、导出；下面一行是已选的筛选。滚动时停在页面顶上。 */
export function StatsToolbar({
	params,
	window: w,
	filterKeys,
	onChange,
	links,
	budgetLink,
}: {
	params: StatsParams;
	window: StatsWindow;
	/** 本标签认的筛选 */
	filterKeys: readonly FilterKey[];
	onChange: (patch: Partial<StatsParams>) => void;
	links: ExportLinks;
	/** 没设过花费提醒时给出它的入口 */
	budgetLink: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const top = usePageTopInset();
	const menus = MENU_KEYS.filter((k) => filterKeys.includes(k));
	return (
		<div
			data-testid="stats-toolbar"
			className="-mx-3 sm:-mx-6 sticky z-20 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-2 bg-panel px-3 py-2.5 sm:px-6"
			style={{ top }}
		>
			<RangePicker params={params} onChange={onChange} />
			{compact ? (
				<CompactFilters
					keys={menus}
					params={params}
					window={w}
					onChange={onChange}
					links={links}
					budgetLink={budgetLink}
				/>
			) : (
				<>
					{menus.map((k) => (
						<FilterMenu
							key={k}
							k={k}
							params={params}
							window={w}
							onChange={onChange}
						/>
					))}
					<span className="min-w-0 flex-1" />
					{params.range !== "custom" && (
						<span className="shrink-0 pr-1 text-faint text-xs @max-4xl:hidden">
							{rangeText(w.from, w.to)}
						</span>
					)}
					{budgetLink && (
						<BudgetSettingsLink>{t("stats.budget.open")}</BudgetSettingsLink>
					)}
					<ExportMenu links={links} />
				</>
			)}
			<FilterChips
				params={params}
				window={w}
				keys={filterKeys}
				onChange={onChange}
			/>
		</div>
	);
}
