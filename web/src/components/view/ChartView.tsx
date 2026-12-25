/**
 * 视图的 `chart` 块：Chart.js 懒加载（独立分块），主题切换后按新令牌重画，卸载时销毁。
 * 画不出来时分开说：分块没下载到给「重试」；模型给的 `options` 有错就去掉它再画，仍画不出改用数据表格；没有数字写明没有数据。
 */
import type { Chart, ChartConfiguration } from "chart.js";
import {
	memo,
	type ReactNode,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { cssColor } from "../../lib/css-color";
import { motionAllowed } from "../../lib/motion";
import { THEME_EVENT } from "../../lib/theme-event";
import type { ChartBlock } from "../../lib/view/spec";
import { Button } from "../ui/primitives";
import { TableView } from "./blocks";
import {
	buildChartConfig,
	type ChartTheme,
	chartTable,
	hasChartData,
} from "./chart-config";

let chartModule: Promise<typeof Chart> | null = null;

function loadChartJs(): Promise<typeof Chart> {
	chartModule ??= import("chart.js/auto").then(
		(m) => m.default,
		(err: unknown) => {
			// 失败（断网、分块过期）不缓存，下次挂载再试
			chartModule = null;
			throw err;
		},
	);
	return chartModule;
}

/** 当前主题的图表配色；读不到画布（jsdom）时取浅色主题的近似值。图表在托盘里，扇区缝隙取托盘底色。 */
function readTheme(): ChartTheme {
	const fallback = ["#3f7fbf", "#c2417f", "#3fb3c2", "#5b3fbf", "#d9822b"];
	return {
		palette: Array.from({ length: 8 }, (_, i) =>
			cssColor(`--viz-${i + 1}`, fallback[i % fallback.length] ?? "#888888"),
		),
		text: cssColor("--text-muted", "#5f6368"),
		tick: cssColor("--text-faint", "#6f7378"),
		grid: cssColor("--line", "#e3e5e8"),
		surface: cssColor("--raised", "#f5f6f8"),
		ink: cssColor("--ink", "#24272b"),
		inkFg: cssColor("--ink-fg", "#fafafa"),
		font:
			getComputedStyle(document.documentElement)
				.getPropertyValue("--sans")
				.trim() || "sans-serif",
	};
}

/** 主题切换计数：每次 THEME_EVENT 加一。 */
function useThemeVersion(): number {
	const [version, setVersion] = useState(0);
	useEffect(() => {
		const onTheme = () => setVersion((v) => v + 1);
		window.addEventListener(THEME_EVENT, onTheme);
		return () => window.removeEventListener(THEME_EVENT, onTheme);
	}, []);
	return version;
}

function Skeleton({ height }: { height: number }): ReactNode {
	return (
		<div
			aria-hidden
			className="skeleton w-full rounded-sm"
			style={{ height }}
		/>
	);
}

export const ChartView = memo(function ChartView({
	block,
	streaming,
}: {
	block: ChartBlock;
	streaming: boolean;
}): ReactNode {
	const { t } = useTranslation();
	// 画布挂上才画：改用表格或没下载到时没有画布，切换主题不会把它们打回加载中
	const [canvas, setCanvas] = useState<HTMLCanvasElement | null>(null);
	// offline：Chart.js 没下载到；table：画不出来，改用表格
	const [state, setState] = useState<"loading" | "ready" | "offline" | "table">(
		"loading",
	);
	const drawable = useMemo(() => hasChartData(block), [block]);
	const themeVersion = useThemeVersion();
	// 规格每次渲染都会重新归一化成新对象：按内容判断要不要重画
	const configKey = useMemo(
		() => JSON.stringify([block.chartType, block.data, block.options]),
		[block.chartType, block.data, block.options],
	);
	const blockRef = useRef(block);
	blockRef.current = block;

	// biome-ignore lint/correctness/useExhaustiveDependencies: 内容变了就重新画一次，包括已经改用表格的
	useEffect(() => setState("loading"), [configKey]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: configKey 与 themeVersion 是重画的触发条件，块本身经 ref 读取
	useEffect(() => {
		if (streaming || !canvas) return;
		let alive = true;
		let chart: Chart | null = null;
		setState("loading");
		loadChartJs().then(
			(ChartJs) => {
				if (!alive) return;
				const theme = readTheme();
				ChartJs.defaults.color = theme.text;
				ChartJs.defaults.borderColor = theme.grid;
				ChartJs.defaults.font.family = theme.font;
				ChartJs.defaults.font.size = 11;
				const { options, ...rest } = blockRef.current;
				// 去掉选项重画时留着字段映射：没有它，{date, value} 这样的数据点认不出来，只剩空坐标轴
				const plain = options?.parsing
					? { ...rest, options: { parsing: options.parsing } }
					: rest;
				for (const spec of options ? [{ ...rest, options }, plain] : [plain]) {
					const config = buildChartConfig(spec, theme, motionAllowed());
					try {
						// 配置来自模型：结构由 Chart.js 自己解释，这里只保证是普通对象
						chart = new ChartJs(
							canvas,
							config as unknown as ChartConfiguration,
						);
						setState("ready");
						return;
					} catch {
						// 构造到一半抛错的图表仍占着画布，不销毁就不能再画
						ChartJs.getChart(canvas)?.destroy();
					}
				}
				setState("table");
			},
			() => {
				if (alive) setState("offline");
			},
		);
		return () => {
			alive = false;
			chart?.destroy();
		};
	}, [canvas, configKey, themeVersion, streaming]);

	const label = block.title ?? t("view.block.chart");
	if (!streaming && drawable && state === "table")
		return (
			<TableView
				block={{
					...chartTable(block, t("view.block.chartLabel")),
					caption: block.title,
				}}
			/>
		);
	// 图表收进托盘：托盘留内边距，画布高度仍是 block.height
	return (
		<figure className="m-0 flex min-w-0 flex-col gap-1.5">
			{block.title && (
				<figcaption className="font-medium text-muted text-xs">
					{block.title}
				</figcaption>
			)}
			<div className="view-tray px-3.5 py-3">
				{streaming ? (
					<Skeleton height={block.height} />
				) : !drawable ? (
					<p className="m-0 py-3 text-center text-muted text-xs">
						{t("view.block.chartEmpty")}
					</p>
				) : state === "offline" ? (
					<div
						className="flex flex-col items-center justify-center gap-2 text-muted text-xs"
						style={{ height: block.height }}
					>
						{t("view.block.chartFailed")}
						<Button icon="refresh" onClick={() => setState("loading")}>
							{t("view.html.retry")}
						</Button>
					</div>
				) : (
					<div className="relative w-full" style={{ height: block.height }}>
						{state === "loading" && (
							<div
								aria-hidden
								className="skeleton absolute inset-0 rounded-sm"
							/>
						)}
						<canvas ref={setCanvas} role="img" aria-label={label} />
					</div>
				)}
			</div>
		</figure>
	);
});
