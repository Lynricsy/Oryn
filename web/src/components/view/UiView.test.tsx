/** 声明式视图：各类块的渲染、表单校验与锁定、按钮组、流式骨架、只读禁用、已作答回显。 */
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { formatFormAnswer, type ViewAnswer } from "../../lib/view/answer";
import { type FormBlock, normalizeUiSpec } from "../../lib/view/spec";
import { UiView, type UiViewProps } from "./UiView";

const chartMock = vi.hoisted(() => ({
	configs: [] as { options?: { bad?: boolean } }[],
	destroyed: 0,
	/** 带 `options.bad` 的配置画不出来；`always` 时一律画不出来。 */
	always: false,
}));

vi.mock("chart.js/auto", () => ({
	default: class {
		static defaults = { font: {} };
		static getChart = () => undefined;
		constructor(_canvas: unknown, config: { options?: { bad?: boolean } }) {
			chartMock.configs.push(config);
			if (chartMock.always || config.options?.bad) throw new Error("bad");
		}
		destroy() {
			chartMock.destroyed++;
		}
	},
}));

afterEach(() => {
	vi.restoreAllMocks();
});

const SVG =
	'<svg viewBox="0 0 10 10" xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10" style="fill:var(--c1)"/><script>alert(1)</script></svg>';

const ALL_BLOCKS = {
	title: "周报",
	description: "本周概况",
	blocks: [
		{ type: "heading", text: "概览", level: 1 },
		{
			type: "text",
			text: "**加粗**正文 ![图](https://example.com/a.png) <b>内嵌</b>",
		},
		{ type: "badges", items: [{ label: "已上线", tone: "success" }] },
		{ type: "alert", tone: "danger", title: "注意", text: "磁盘快满了" },
		{ type: "divider" },
		{
			type: "stats",
			items: [{ label: "请求数", value: 12840, delta: "+3%", trend: "up" }],
		},
		{ type: "keyValue", items: [{ label: "区域", value: "上海" }] },
		{
			type: "table",
			caption: "按端",
			columns: [
				{ key: "c", label: "客户端" },
				{ key: "ok", label: "达标", align: "center" },
			],
			rows: [{ c: "Web", ok: true }],
		},
		{
			type: "list",
			ordered: true,
			items: [
				{ title: "第一步", description: "说明", meta: "a1" },
				{
					title: "合并请求",
					icon: "pullRequest",
					value: 1280,
					tone: "success",
					url: "https://example.com/pr/1",
				},
			],
		},
		{ type: "progress", label: "完成度", value: 40 },
		{ type: "image", src: "https://example.com/p.png", alt: "截图" },
		{
			type: "chart",
			chartType: "bar",
			title: "趋势",
			data: { labels: ["a", "b"], datasets: [{ label: "x", data: [1, 2] }] },
		},
		{ type: "svg", svg: SVG, caption: "示意" },
		{
			type: "card",
			title: "卡片",
			blocks: [{ type: "text", text: "卡片正文" }],
		},
		{
			type: "columns",
			columns: [
				{ blocks: [{ type: "text", text: "左栏" }] },
				{ blocks: [{ type: "text", text: "右栏" }] },
			],
		},
		{
			type: "tabs",
			tabs: [
				{ label: "甲", blocks: [{ type: "text", text: "甲页" }] },
				{ label: "乙", blocks: [{ type: "text", text: "乙页" }] },
			],
		},
		{
			type: "timeline",
			items: [
				{ time: "09:30", title: "评审", state: "done" },
				{ time: "14:00", title: "发布", state: "current" },
			],
		},
		{
			type: "range",
			unit: "°",
			items: [{ label: "周一", low: 3, high: 12, marker: 8 }],
		},
		{
			type: "sources",
			items: [{ label: "气象台", url: "https://example.com/w" }],
			asOf: "10:32",
		},
	],
};

const FORM = {
	blocks: [
		{
			type: "form",
			title: "选项",
			submitLabel: "确定",
			fields: [
				{ name: "who", label: "姓名", kind: "text", required: true },
				{ name: "n", label: "数量", kind: "number", min: 5, max: 10 },
				{
					name: "pick",
					label: "颜色",
					kind: "radio",
					options: [
						{ label: "红", value: "r" },
						{ label: "蓝", value: "b" },
					],
					defaultValue: "b",
				},
				{ name: "ok", label: "同意", kind: "switch", defaultValue: true },
			],
		},
	],
};

const ACTIONS = {
	blocks: [
		{
			type: "actions",
			buttons: [
				{ label: "好", prompt: "就这么办" },
				{ label: "不", prompt: "先别动", variant: "primary" },
			],
		},
	],
};

function spec(raw: unknown) {
	const s = normalizeUiSpec(raw);
	if (!s) throw new Error("规格无效");
	return s;
}

function renderView(raw: unknown, props: Partial<UiViewProps> = {}) {
	return render(
		<UiView
			spec={spec(raw)}
			toolCallId="toolu_1"
			answers={new Map()}
			interactive
			{...props}
		/>,
	);
}

describe("UiView 外壳", () => {
	it("顶层末尾连续的来源与按钮收进卡底，中间夹着的留在正文", () => {
		renderView({
			title: "摘要",
			blocks: [
				{ type: "text", text: "正文" },
				{ type: "actions", buttons: [{ label: "中间", prompt: "m" }] },
				{ type: "text", text: "再一段" },
				{ type: "actions", buttons: [{ label: "末尾", prompt: "e" }] },
				{ type: "sources", items: [{ label: "来源甲" }] },
			],
		});
		const foot = screen.getByTestId("view-foot");
		expect(foot).toContainElement(screen.getByRole("button", { name: "末尾" }));
		expect(foot).toContainElement(screen.getByText("来源甲"));
		expect(foot).not.toContainElement(
			screen.getByRole("button", { name: "中间" }),
		);
	});

	it("只有按钮时不拆卡底：没有正文可分", () => {
		renderView(ACTIONS);
		expect(screen.queryByTestId("view-foot")).toBeNull();
		expect(screen.getByRole("button", { name: "好" })).toBeInTheDocument();
	});
});

describe("UiView 块渲染", () => {
	it("21 种块都能渲染出来", async () => {
		const { container } = renderView(ALL_BLOCKS);
		expect(screen.getByRole("region", { name: "周报" })).toBeInTheDocument();
		expect(screen.getByText("本周概况")).toBeInTheDocument();
		expect(screen.getByRole("heading", { name: "概览" })).toBeInTheDocument();
		expect(screen.getByText("加粗").tagName).toBe("STRONG");
		expect(screen.getByText("已上线")).toBeInTheDocument();
		expect(screen.getByText("磁盘快满了")).toBeInTheDocument();
		expect(container.querySelector("hr")).not.toBeNull();
		expect(screen.getByText("12,840")).toBeInTheDocument();
		expect(screen.getByRole("img", { name: "上升" })).toBeInTheDocument();
		expect(screen.getByText("上海")).toBeInTheDocument();
		expect(screen.getByRole("columnheader", { name: "客户端" })).toBeVisible();
		expect(screen.getByRole("img", { name: "是" })).toBeInTheDocument();
		expect(screen.getByText("第一步")).toBeInTheDocument();
		expect(screen.getByRole("meter", { name: "完成度" })).toBeInTheDocument();
		expect(screen.getByRole("img", { name: "截图" })).toHaveAttribute(
			"referrerpolicy",
			"no-referrer",
		);
		// list：带 url 的行整行是新窗口链接，带 value 的行显示格式化后的尾值
		const row = screen.getByRole("link", { name: /合并请求/ });
		expect(row).toHaveAttribute("href", "https://example.com/pr/1");
		expect(row).toHaveAttribute("target", "_blank");
		expect(row).toHaveTextContent("1,280");
		// timeline：状态有读屏文案
		expect(screen.getByText("评审")).toHaveTextContent("已完成");
		expect(screen.getByText("发布")).toHaveTextContent("进行中");
		// range：整行读作「标签：低 到 高」
		expect(
			screen.getByRole("img", { name: "周一：3° 到 12°" }),
		).toBeInTheDocument();
		// sources：来源链接与读取时间
		expect(screen.getByRole("list", { name: "来源" })).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "气象台" })).toHaveAttribute(
			"href",
			"https://example.com/w",
		);
		expect(screen.getByText("截至 10:32")).toBeInTheDocument();
		expect(screen.getByText("卡片正文")).toBeInTheDocument();
		expect(screen.getByText("左栏")).toBeInTheDocument();
		expect(screen.getByText("右栏")).toBeInTheDocument();
		// svg：清洗后挂载，脚本被剔除，容器带主题变量
		const svgHost = screen.getByRole("img", { name: "示意" });
		expect(svgHost.querySelector("svg rect")).not.toBeNull();
		expect(svgHost.querySelector("script")).toBeNull();
		expect(svgHost.parentElement?.style.getPropertyValue("--c1")).toBe(
			"var(--viz-1)",
		);
		// chart：懒加载后建图，没给颜色的数据集按调色板上色
		await waitFor(() => expect(chartMock.configs).toHaveLength(1));
		const config = chartMock.configs[0] as {
			type: string;
			data: { datasets: { backgroundColor?: string }[] };
		};
		expect(config.type).toBe("bar");
		expect(config.data.datasets[0]?.backgroundColor).toMatch(/^#/);
		expect(screen.getByRole("img", { name: "趋势" }).tagName).toBe("CANVAS");
	});

	it("code：代码块带语言名与复制按钮", () => {
		renderView({
			blocks: [{ type: "code", language: "text", code: "make gen" }],
		});
		expect(screen.getByText("make gen")).toBeInTheDocument();
		expect(screen.getByText("text")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: /复制/ })).toBeInTheDocument();
	});

	it("json：深于 collapsedDepth 的先收起，点开后显示；流式中晚到的 collapsedDepth 也生效", () => {
		const long = "很长的一段说明".repeat(12);
		const value = { outer: { inner: long } };
		const view = (extra: object) => (
			<UiView
				spec={spec({ blocks: [{ type: "json", value, ...extra }] })}
				toolCallId="toolu_1"
				answers={new Map()}
				interactive
			/>
		);
		const { rerender } = render(view({}));
		expect(screen.getByText(new RegExp(long))).toBeInTheDocument();
		rerender(view({ collapsedDepth: 1 }));
		expect(screen.queryByText(new RegExp(long))).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "1 个键" }));
		expect(screen.getByText(new RegExp(long))).toBeInTheDocument();
	});

	it("diff：挂载后就显示补丁行（单栏），没有评审操作", () => {
		// jsdom 没有布局：给虚拟列表的滚动容器一个高度
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(400);
		renderView({
			blocks: [
				{ type: "diff", patch: "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b" },
			],
		});
		// 含补上的 diff --git 行
		const rows = screen.getByTestId("diff-rows").children;
		expect([...rows].map((r) => r.textContent)).toEqual([
			"diff --git a/x b/x",
			"--- a/x",
			"+++ b/x",
			"@@ -1 +1 @@",
			"-a",
			"+b",
		]);
		expect(screen.queryByRole("button")).toBeNull();
	});

	it("tree：深于 collapsedDepth 的先收起，父节点是带展开状态的按钮，叶子不是；流式中晚到的 collapsedDepth 也生效", () => {
		const nodes = [
			{ title: "src", depth: 0, icon: "folder" },
			{ title: "net", depth: 1 },
			{ title: "retry.ts", depth: 2, meta: "已改", tone: "success" },
		];
		const view = (extra: object) => (
			<UiView
				spec={spec({ blocks: [{ type: "tree", nodes, ...extra }] })}
				toolCallId="toolu_1"
				answers={new Map()}
				interactive={false}
			/>
		);
		const { rerender } = render(view({}));
		expect(screen.getByText("retry.ts")).toBeInTheDocument();
		expect(screen.getByText("已改")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /retry\.ts/ })).toBeNull();

		rerender(view({ collapsedDepth: 1 }));
		expect(screen.queryByText("retry.ts")).toBeNull();
		const net = screen.getByRole("button", { name: "net" });
		expect(net).toHaveAttribute("aria-expanded", "false");
		// 只读页（interactive=false）里折叠仍可用：它不回传任何东西
		fireEvent.click(net);
		expect(net).toHaveAttribute("aria-expanded", "true");
		expect(screen.getByText("retry.ts")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "src" }));
		expect(screen.queryByText("net")).toBeNull();
	});

	it("tree：先画一部分并写明总数，点「全部显示」后画全；超出层数上限时写明", () => {
		renderView({
			blocks: [
				{
					type: "tree",
					nodes: [
						...Array.from({ length: 10 }, (_, i) => ({
							title: `d${i}`,
							depth: i,
						})),
						...Array.from({ length: 195 }, (_, i) => ({
							title: `r${i}`,
							depth: 0,
						})),
					],
				},
			],
		});
		expect(screen.queryByText("r194")).toBeNull();
		expect(screen.getByText("共 205 条，先显示前 100 条")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "全部显示" }));
		expect(screen.getByText("r194")).toBeInTheDocument();
		expect(
			screen.getByText("层级最多显示 8 层，更深的节点并到第 8 层"),
		).toBeInTheDocument();
	});

	it("checklist：只读，状态有读屏文案，写出完成数；没有可操作的控件", () => {
		const onAnswer = vi.fn();
		renderView(
			{
				blocks: [
					{
						type: "checklist",
						items: [
							{ title: "备份", state: "done" },
							{ title: "迁移", state: "doing", description: "约十分钟" },
							{ title: "通知", state: "todo" },
						],
					},
				],
			},
			{ onAnswer },
		);
		expect(screen.getByText("已完成 1 / 3")).toBeInTheDocument();
		expect(screen.getByText("备份")).toHaveTextContent("备份 · 已完成");
		expect(screen.getByText("迁移")).toHaveTextContent("· 进行中");
		expect(screen.getByText("通知")).toHaveTextContent("通知 · 未完成");
		expect(screen.getByText("约十分钟")).toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).toBeNull();
		expect(screen.queryByRole("button")).toBeNull();
		fireEvent.click(screen.getByText("通知"));
		expect(onAnswer).not.toHaveBeenCalled();
	});

	it("300 行的表格：显示前 100 行与总行数，点「全部显示」后 300 行都在", () => {
		renderView({
			blocks: [
				{
					type: "table",
					columns: [{ key: "n", label: "编号" }],
					rows: Array.from({ length: 300 }, (_, i) => ({ n: `R${i}` })),
				},
			],
		});
		expect(screen.getByText("R99")).toBeInTheDocument();
		expect(screen.queryByText("R100")).toBeNull();
		expect(screen.getByText("共 300 行，先显示前 100 行")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "全部显示" }));
		expect(screen.getByText("R299")).toBeInTheDocument();
		expect(screen.getByText("共 300 行")).toBeInTheDocument();
	});

	it("checklist：完成数按全部条目算，不只算显示出来的", () => {
		renderView({
			blocks: [
				{
					type: "checklist",
					items: Array.from({ length: 120 }, (_, i) => ({
						title: `t${i}`,
						state: i < 110 ? "done" : "todo",
					})),
				},
			],
		});
		expect(screen.getByText("已完成 110 / 120")).toBeInTheDocument();
		expect(screen.queryByText("t119")).toBeNull();
	});

	it("tree 与 checklist 的文字按纯文本显示，不解析 HTML 与 Markdown", () => {
		const text = '<img src=x onerror="alert(1)"> **粗**';
		const { container } = renderView({
			blocks: [
				{ type: "tree", nodes: [{ title: text, depth: 0, meta: "<b>m</b>" }] },
				{
					type: "checklist",
					items: [{ title: text, state: "todo", description: "<b>d</b>" }],
				},
			],
		});
		expect(screen.getAllByText(text, { exact: false })).toHaveLength(2);
		expect(screen.getByText("<b>m</b>")).toBeInTheDocument();
		expect(screen.getByText("<b>d</b>")).toBeInTheDocument();
		expect(container.querySelector("img, b, strong")).toBeNull();
	});

	it("不认识的块：写出类型名与原块里的文字，文字不按 Markdown 解析", () => {
		renderView({
			blocks: [
				{ type: "kanban", items: [{ label: "**备份**" }] },
				{ type: "text", text: "后面照常" },
			],
		});
		expect(screen.getByText("不支持的组件：kanban")).toBeInTheDocument();
		expect(screen.getByText("**备份**")).toBeInTheDocument();
		expect(screen.getByText("后面照常")).toBeInTheDocument();
	});

	it("Markdown 正文显示图片，内嵌 HTML 按文字显示", () => {
		const { container } = renderView({
			blocks: [
				{
					type: "text",
					text: "看图 ![图](https://example.com/a.png) <b>粗</b>",
				},
			],
		});
		expect(container.querySelector("img")).toHaveAttribute(
			"src",
			"https://example.com/a.png",
		);
		expect(container.querySelector("b")).toBeNull();
		expect(container.textContent).toContain("<b>粗</b>");
	});

	it("标签页：点另一页显示该页内容，其它页隐藏但保持挂载", () => {
		renderView(ALL_BLOCKS);
		expect(screen.getByText("甲页")).toBeVisible();
		expect(screen.getByText("乙页")).not.toBeVisible();
		fireEvent.click(screen.getByRole("tab", { name: "乙" }));
		expect(screen.getByText("乙页")).toBeVisible();
		expect(screen.getByText("甲页")).not.toBeVisible();
		expect(screen.getByRole("tab", { name: "乙" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
	});

	it("流式中 chart 与 svg 只显示骨架", () => {
		const before = chartMock.configs.length;
		const { container } = renderView(ALL_BLOCKS, { streaming: true });
		expect(container.querySelector("canvas")).toBeNull();
		expect(container.querySelector("svg rect")).toBeNull();
		expect(chartMock.configs).toHaveLength(before);
	});

	describe("图表画不出来时", () => {
		const chart = (data: unknown, options?: unknown) => ({
			blocks: [{ type: "chart", chartType: "bar", data, options }],
		});
		const DATA = {
			labels: ["一月", "二月"],
			datasets: [{ label: "收入", data: [12, 34] }],
		};
		afterEach(() => {
			chartMock.always = false;
		});

		it("模型给的选项有错：去掉选项照样画出图", async () => {
			chartMock.configs = [];
			renderView(chart(DATA, { bad: true }));
			await waitFor(() => expect(chartMock.configs).toHaveLength(2));
			expect(chartMock.configs[1]?.options?.bad).toBeUndefined();
			expect(screen.getByRole("img", { name: "图表" })).toBeInTheDocument();
			expect(screen.queryByRole("table")).toBeNull();
		});

		it("去掉选项重画时留着字段映射", async () => {
			chartMock.configs = [];
			const parsing = { xAxisKey: "date", yAxisKey: "value" };
			renderView(
				chart(
					{ datasets: [{ data: [{ date: "2026-01-01", value: 3 }] }] },
					{ bad: true, parsing },
				),
			);
			await waitFor(() => expect(chartMock.configs).toHaveLength(2));
			expect(chartMock.configs[1]?.options).toMatchObject({ parsing });
		});

		it("去掉选项仍画不出：改用数据表格", async () => {
			chartMock.always = true;
			renderView(chart(DATA));
			const table = await screen.findByRole("table");
			expect(table).toHaveTextContent("类别收入一月12二月34");
		});

		it("没有数字可画：写明没有数据，不画空坐标轴", () => {
			renderView(chart({ labels: [], datasets: [{ data: ["甲", null] }] }));
			expect(screen.getByText("没有可显示的数据")).toBeInTheDocument();
		});
	});

	it("卸载时销毁图表", async () => {
		const before = chartMock.configs.length;
		const { unmount } = renderView({ blocks: [ALL_BLOCKS.blocks[11]] });
		await waitFor(() => expect(chartMock.configs).toHaveLength(before + 1));
		const destroyed = chartMock.destroyed;
		unmount();
		expect(chartMock.destroyed).toBe(destroyed + 1);
	});
});

describe("UiView 表单", () => {
	it("必填与数值范围不通过时不提交", () => {
		const onAnswer = vi.fn(async () => {});
		renderView(FORM, { onAnswer });
		fireEvent.click(screen.getByRole("button", { name: "确定" }));
		expect(screen.getByText("请填写这一项")).toBeInTheDocument();
		expect(screen.getByLabelText(/姓名/)).toHaveAttribute(
			"aria-invalid",
			"true",
		);
		fireEvent.change(screen.getByLabelText(/姓名/), {
			target: { value: "阿青" },
		});
		fireEvent.change(screen.getByLabelText("数量"), {
			target: { value: "3" },
		});
		fireEvent.click(screen.getByRole("button", { name: "确定" }));
		expect(screen.getByText("不能小于 5")).toBeInTheDocument();
		expect(onAnswer).not.toHaveBeenCalled();
	});

	it("提交后锁定并显示提交的值", async () => {
		const onAnswer = vi.fn(async () => {});
		renderView(FORM, { onAnswer });
		fireEvent.change(screen.getByLabelText(/姓名/), {
			target: { value: "阿青" },
		});
		fireEvent.change(screen.getByLabelText("数量"), {
			target: { value: "7" },
		});
		fireEvent.click(screen.getByLabelText("红"));
		fireEvent.click(screen.getByRole("button", { name: "确定" }));
		const form = spec(FORM).blocks[0] as FormBlock;
		const values = { who: "阿青", n: 7, pick: "r", ok: true };
		expect(onAnswer).toHaveBeenCalledWith(
			{ block: "0", kind: "form", values },
			formatFormAnswer(form, values),
		);
		await screen.findByText("已提交");
		expect(screen.queryByRole("button", { name: "确定" })).toBeNull();
		expect(screen.getByLabelText(/姓名/)).toBeDisabled();
		expect(screen.getByLabelText(/姓名/)).toHaveValue("阿青");
		expect(screen.getByLabelText("红")).toBeChecked();
	});

	it("提交失败时解锁并显示错误", async () => {
		const onAnswer = vi.fn(async () => {
			throw new Error("断线了");
		});
		renderView(FORM, { onAnswer });
		fireEvent.change(screen.getByLabelText(/姓名/), {
			target: { value: "阿青" },
		});
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "确定" }));
		});
		expect(await screen.findByRole("alert")).toHaveTextContent("断线了");
		expect(screen.getByRole("button", { name: "确定" })).toBeEnabled();
		expect(screen.getByLabelText(/姓名/)).toBeEnabled();
	});

	it("answers 里已有作答时显示作答并锁定", () => {
		const answers = new Map<string, ViewAnswer>([
			[
				"0",
				{
					block: "0",
					kind: "form",
					values: { who: "小周", n: 9, pick: "r", ok: false },
				},
			],
		]);
		renderView(FORM, { answers, onAnswer: vi.fn() });
		expect(screen.getByText("已提交")).toBeInTheDocument();
		expect(screen.getByLabelText(/姓名/)).toHaveValue("小周");
		expect(screen.getByLabelText("数量")).toHaveValue(9);
		expect(screen.getByLabelText("红")).toBeChecked();
		expect(screen.getByRole("switch")).not.toBeChecked();
		expect(screen.getByRole("switch")).toBeDisabled();
	});
});

describe("UiView 按钮组", () => {
	it("点一次后整组锁定，选中的那个标为按下", async () => {
		const onAnswer = vi.fn(async () => {});
		renderView(ACTIONS, { onAnswer });
		fireEvent.click(screen.getByRole("button", { name: "不" }));
		expect(onAnswer).toHaveBeenCalledWith(
			{ block: "0", kind: "action", choice: 1 },
			"先别动",
		);
		await screen.findByRole("status");
		expect(screen.getByRole("button", { name: "不" })).toHaveAttribute(
			"aria-pressed",
			"true",
		);
		expect(screen.getByRole("button", { name: "好" })).toBeDisabled();
		fireEvent.click(screen.getByRole("button", { name: "不" }));
		fireEvent.click(screen.getByRole("button", { name: "好" }));
		expect(onAnswer).toHaveBeenCalledTimes(1);
	});

	it("链接按钮在新窗口打开，不作答也不锁定", () => {
		const onAnswer = vi.fn(async () => {});
		renderView(
			{
				blocks: [
					{
						type: "actions",
						buttons: [
							{ label: "清单", url: "https://example.com/r" },
							{ label: "好", prompt: "就这么办" },
						],
					},
				],
			},
			{ onAnswer },
		);
		const link = screen.getByRole("link", { name: /清单/ });
		expect(link).toHaveAttribute("target", "_blank");
		expect(link).toHaveAttribute("href", "https://example.com/r");
		fireEvent.click(link);
		expect(onAnswer).not.toHaveBeenCalled();
		expect(screen.getByRole("button", { name: "好" })).toBeEnabled();
	});

	it("compose 按钮把 prompt 填进输入框，不作答、不锁定；没有 onCompose 时禁用", () => {
		const raw = {
			blocks: [
				{
					type: "actions",
					buttons: [
						{ label: "改一下", prompt: "推迟到明天，", compose: true },
						{ label: "好", prompt: "就这么办" },
					],
				},
			],
		};
		const onAnswer = vi.fn(async () => {});
		const onCompose = vi.fn();
		const { unmount } = renderView(raw, { onAnswer, onCompose });
		fireEvent.click(screen.getByRole("button", { name: "改一下" }));
		expect(onCompose).toHaveBeenCalledWith("推迟到明天，");
		expect(onAnswer).not.toHaveBeenCalled();
		expect(screen.getByRole("button", { name: "好" })).toBeEnabled();
		expect(screen.getByRole("button", { name: "好" })).not.toHaveAttribute(
			"aria-pressed",
		);
		unmount();
		renderView(raw, { onAnswer });
		expect(screen.getByRole("button", { name: "改一下" })).toBeDisabled();
	});

	it("answers 里已有作答时显示选中的按钮", () => {
		const answers = new Map<string, ViewAnswer>([
			["0", { block: "0", kind: "action", choice: 0 }],
		]);
		renderView(ACTIONS, { answers, onAnswer: vi.fn() });
		expect(screen.getByRole("button", { name: "好" })).toHaveAttribute(
			"aria-pressed",
			"true",
		);
		expect(screen.getByRole("button", { name: "不" })).toBeDisabled();
	});
});

describe("UiView 不可交互", () => {
	it("interactive=false 时所有控件禁用", () => {
		const onAnswer = vi.fn(async () => {});
		renderView(
			{ blocks: [...FORM.blocks, ...ACTIONS.blocks] },
			{ interactive: false, onAnswer },
		);
		for (const el of [
			screen.getByLabelText(/姓名/),
			screen.getByLabelText("数量"),
			screen.getByLabelText("红"),
			screen.getByRole("switch"),
			screen.getByRole("button", { name: "确定" }),
			screen.getByRole("button", { name: "好" }),
			screen.getByRole("button", { name: "不" }),
		])
			expect(el).toBeDisabled();
		fireEvent.click(screen.getByRole("button", { name: "好" }));
		expect(onAnswer).not.toHaveBeenCalled();
	});

	it("没有 onAnswer（只读页）时同样禁用", () => {
		renderView(ACTIONS);
		expect(screen.getByRole("button", { name: "好" })).toBeDisabled();
	});
});
