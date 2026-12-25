/**
 * 视图 `chart` 块交给 Chart.js 的配置：没有给颜色的数据集按 `--viz-1…8` 上色（第 9 类起用它们的深浅变体），
 * 基础选项被模型的 `options` 覆盖。
 * 纯函数，不碰 DOM（主题色由调用方读好传入）。
 */
import type { ChartBlock, ChartType, TableBlock } from "../../lib/view/spec";

/** 当前主题下的图表配色（都是 `#rrggbb`）。 */
export interface ChartTheme {
	/** `--viz-1…8`。 */
	palette: string[];
	/** 图例文字。 */
	text: string;
	/** 刻度文字（比图例再淡一档）。 */
	tick: string;
	/** 网格线。 */
	grid: string;
	/** 扇区之间的描边（与图表所在托盘的底色相同，读作缝隙）。 */
	surface: string;
	/** 悬浮提示的墨色底与字色。 */
	ink: string;
	inkFg: string;
	font: string;
}

export interface ChartConfigShape {
	type: ChartType;
	data: { labels?: (string | number)[]; datasets: Record<string, unknown>[] };
	options: Record<string, unknown>;
}

/** 按数据点着色、每个数据点一种颜色的图型。 */
const PER_POINT: Partial<Record<string, true>> = {
	pie: true,
	doughnut: true,
	polarArea: true,
};
/** 描边为主、填充只做淡底的图型。 */
const OUTLINED: Partial<Record<string, true>> = {
	line: true,
	radar: true,
	scatter: true,
	bubble: true,
};

function isPlainObject(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** 把 `over` 深合并进 `base`（over 优先；数组整体替换）。两者都不被修改。 */
function merge(
	base: Record<string, unknown>,
	over: Record<string, unknown>,
): Record<string, unknown> {
	const out: Record<string, unknown> = { ...base };
	for (const [k, v] of Object.entries(over)) {
		const b = out[k];
		out[k] = isPlainObject(b) && isPlainObject(v) ? merge(b, v) : v;
	}
	return out;
}

/** 两个 `#rrggbb` 按 `t` 混合。 */
function mixHex(from: string, to: string, t: number): string {
	const at = (hex: string, i: number) =>
		Number.parseInt(hex.slice(1 + i * 2, 3 + i * 2), 16);
	return `#${[0, 1, 2]
		.map((i) =>
			Math.round(at(from, i) * (1 - t) + at(to, i) * t)
				.toString(16)
				.padStart(2, "0"),
		)
		.join("")}`;
}

/**
 * 第 `i` 类的颜色：色板用完一轮后，下一轮压深、再下一轮提亮，图例里仍各不相同。
 * 先压深：提亮的紫、粉会撞上色板自带的浅紫，明暗两套里都是压深分得最开。
 */
function seriesColor(theme: ChartTheme, i: number): string {
	const base = theme.palette[i % theme.palette.length] ?? theme.text;
	const round = Math.floor(i / theme.palette.length);
	if (round === 0) return base;
	const t = Math.min(0.8, 0.4 + 0.2 * Math.floor((round - 1) / 2));
	return mixHex(base, round % 2 === 1 ? "#000000" : "#ffffff", t);
}

/** 一个数据点里的数：直接的数（或数字字符串）、`[低, 高]`、`{x, y, r}`。 */
function hasNumber(v: unknown): boolean {
	if (typeof v === "number") return Number.isFinite(v);
	if (typeof v === "string") return v.trim() !== "" && Number.isFinite(+v);
	if (Array.isArray(v)) return v.some(hasNumber);
	return isPlainObject(v) && Object.values(v).some(hasNumber);
}

/** 有没有可以画的数；没有时画出来只是一副空坐标轴。 */
export function hasChartData(block: Pick<ChartBlock, "data">): boolean {
	return block.data.datasets.some((ds) => hasNumber(ds.data));
}

/** 图画不出来时改用的表格：一行一个类别，一列一组数据。 */
export function chartTable(
	block: Pick<ChartBlock, "path" | "data">,
	labelHead: string,
): TableBlock {
	const { labels, datasets } = block.data;
	const series = datasets.map((ds) => (Array.isArray(ds.data) ? ds.data : []));
	const length = Math.max(labels?.length ?? 0, ...series.map((s) => s.length));
	const cell = (v: unknown) =>
		v === undefined || v === null
			? null
			: typeof v === "string" || typeof v === "number"
				? v
				: isPlainObject(v)
					? Object.values(v).join(", ")
					: String(v);
	return {
		type: "table",
		path: block.path,
		columns: [
			{ key: "label", label: labelHead, align: "left" },
			...datasets.map((ds, i) => ({
				key: `s${i}`,
				label: typeof ds.label === "string" ? ds.label : `${i + 1}`,
				align: "right" as const,
			})),
		],
		rows: Array.from({ length }, (_, row) => ({
			label: labels?.[row] ?? row + 1,
			...Object.fromEntries(series.map((s, i) => [`s${i}`, cell(s[row])])),
		})),
	};
}

function colorDataset(
	ds: Record<string, unknown>,
	index: number,
	chartType: ChartType,
	theme: ChartTheme,
): Record<string, unknown> {
	// 模型给了任一种颜色就完全照它的
	if (ds.backgroundColor !== undefined || ds.borderColor !== undefined)
		return ds;
	const type = typeof ds.type === "string" ? ds.type : chartType;
	if (PER_POINT[type]) {
		const n = Array.isArray(ds.data) ? ds.data.length : 0;
		const colors = Array.from({ length: n }, (_, i) => seriesColor(theme, i));
		return {
			...ds,
			backgroundColor:
				type === "polarArea" ? colors.map((c) => `${c}b3`) : colors,
			borderColor: theme.surface,
			borderWidth: 2,
		};
	}
	const color = seriesColor(theme, index);
	if (OUTLINED[type])
		return {
			...ds,
			borderColor: color,
			backgroundColor: `${color}33`,
			pointBackgroundColor: color,
			// 折线细，深浅变体不好认：第二轮起再改成虚线
			...(index >= theme.palette.length && ds.borderDash === undefined
				? { borderDash: [5, 4] }
				: {}),
		};
	return { ...ds, backgroundColor: color, borderColor: color };
}

/** 直角坐标轴：横轴无网格，纵轴只留淡网格线、不画轴线与刻度短线，最多 5 个刻度。 */
function cartesianScales(theme: ChartTheme): Record<string, unknown> {
	const ticks = { color: theme.tick, font: { size: 11 } };
	return {
		x: { grid: { display: false }, border: { color: theme.grid }, ticks },
		y: {
			grid: { color: theme.grid, drawTicks: false },
			border: { display: false },
			ticks: { ...ticks, padding: 8, maxTicksLimit: 5 },
		},
	};
}

/** 有坐标轴的图型（饼、环、极区与雷达用自己的径向刻度）。 */
const CARTESIAN: Partial<Record<string, true>> = {
	bar: true,
	line: true,
	scatter: true,
	bubble: true,
};

export function buildChartConfig(
	block: Pick<ChartBlock, "chartType" | "data" | "options">,
	theme: ChartTheme,
	animate: boolean,
): ChartConfigShape {
	const datasets = block.data.datasets.map((ds, i) =>
		colorDataset(ds, i, block.chartType, theme),
	);
	const perPoint = PER_POINT[block.chartType] === true;
	const base: Record<string, unknown> = {
		responsive: true,
		maintainAspectRatio: false,
		plugins: {
			legend: {
				// 只有一组数据的直角坐标图不需要图例
				display: datasets.length > 1 || perPoint,
				// 饼 / 环的图例放右侧竖排，直角坐标图的放右上
				position: perPoint ? "right" : "top",
				align: perPoint ? "center" : "end",
				labels: {
					boxWidth: 8,
					boxHeight: 8,
					usePointStyle: true,
					pointStyle: "circle",
					padding: 12,
					color: theme.text,
					font: { size: 11 },
				},
			},
			tooltip: {
				backgroundColor: theme.ink,
				titleColor: theme.inkFg,
				bodyColor: theme.inkFg,
				cornerRadius: 8,
				padding: 8,
				boxPadding: 4,
				usePointStyle: true,
			},
		},
	};
	// 柱子顶端小圆角、底边贴着坐标轴不圆：放在 options.datasets.bar，数据集自己给的值（含 0 / false）优先
	base.datasets = { bar: { borderRadius: 4, borderSkipped: "start" } };
	if (block.chartType === "doughnut") base.cutout = "64%";
	if (CARTESIAN[block.chartType]) base.scales = cartesianScales(theme);
	if (!animate) base.animation = false;
	return {
		type: block.chartType,
		data: { ...block.data, datasets },
		options: merge(base, block.options ?? {}),
	};
}
