/** 图表配置：调色板上色只补没给颜色的数据集，模型的 options 深合并覆盖基础选项。 */
import { describe, expect, it } from "vitest";
import { buildChartConfig, type ChartTheme } from "./chart-config";

const THEME: ChartTheme = {
	palette: ["#111111", "#222222", "#333333"],
	text: "#555555",
	tick: "#666666",
	grid: "#dddddd",
	surface: "#ffffff",
	ink: "#000000",
	inkFg: "#fefefe",
	font: "sans-serif",
};

describe("buildChartConfig", () => {
	it("直角坐标图按数据集取色，已给颜色的不动", () => {
		const c = buildChartConfig(
			{
				chartType: "bar",
				data: {
					labels: ["a"],
					datasets: [
						{ data: [1] },
						{ data: [2], backgroundColor: "red" },
						{ data: [3], type: "line" },
					],
				},
			},
			THEME,
			true,
		);
		expect(c.data.datasets[0]).toMatchObject({ backgroundColor: "#111111" });
		expect(c.data.datasets[1]).toEqual({ data: [2], backgroundColor: "red" });
		expect(c.data.datasets[2]).toMatchObject({
			borderColor: "#333333",
			backgroundColor: "#33333333",
		});
	});

	it("柱子圆角是 options 层的默认值，数据集显式给的 0 / false 不被覆盖", () => {
		const c = buildChartConfig(
			{
				chartType: "bar",
				data: {
					datasets: [{ data: [1], borderRadius: 0, borderSkipped: false }],
				},
			},
			THEME,
			true,
		);
		expect(c.data.datasets[0]).toMatchObject({
			borderRadius: 0,
			borderSkipped: false,
		});
		expect(c.options).toMatchObject({
			datasets: { bar: { borderRadius: 4, borderSkipped: "start" } },
		});
	});

	it("饼图按数据点取色，扇区间用底色描边", () => {
		const c = buildChartConfig(
			{ chartType: "pie", data: { datasets: [{ data: [1, 2, 3, 4] }] } },
			THEME,
			true,
		);
		expect(c.data.datasets[0]).toMatchObject({
			// 色板用完后是第一色压深的变体，不重复
			backgroundColor: ["#111111", "#222222", "#333333", "#0a0a0a"],
			borderColor: "#ffffff",
		});
		expect(c.options).toMatchObject({ plugins: { legend: { display: true } } });
	});

	it("12 类各有各的颜色；折线从第二轮起另用虚线区分", () => {
		const theme = {
			...THEME,
			palette: Array.from({ length: 8 }, (_, i) => `#${i + 1}0a0c0`),
		};
		const colors = buildChartConfig(
			{ chartType: "pie", data: { datasets: [{ data: Array(12).fill(1) }] } },
			theme,
			true,
		).data.datasets[0]?.backgroundColor as string[];
		expect(new Set(colors).size).toBe(12);
		const lines = buildChartConfig(
			{
				chartType: "line",
				data: { datasets: Array.from({ length: 12 }, () => ({ data: [1] })) },
			},
			theme,
			true,
		).data.datasets;
		expect(new Set(lines.map((d) => d.borderColor)).size).toBe(12);
		expect(lines[7]?.borderDash).toBeUndefined();
		expect(lines[8]?.borderDash).toEqual([5, 4]);
	});

	it("options 深合并覆盖基础选项；不动画时关掉动画", () => {
		const c = buildChartConfig(
			{
				chartType: "line",
				data: { datasets: [{ data: [1] }] },
				options: { plugins: { legend: { display: true } }, responsive: false },
			},
			THEME,
			false,
		);
		expect(c.options).toMatchObject({
			responsive: false,
			maintainAspectRatio: false,
			animation: false,
			plugins: {
				legend: { display: true, labels: { color: "#555555" } },
			},
		});
	});
});
