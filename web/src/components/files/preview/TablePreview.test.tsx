/** 表格预览：排序、筛选后的原始行号，复制与引用，部分载入的提示，键盘与触屏；电子表格按原始数值排序。 */
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type MockInstance,
	vi,
} from "vitest";
import { utils, write } from "xlsx";
import i18n from "../../../i18n";
import { useContextTarget } from "../../../lib/context-menu/registry";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../../state/composer-drafts";
import CsvPreview, { MAX_TABLE_ROWS } from "./CsvPreview";
import SheetJsPreview from "./SheetJsPreview";

const t = i18n.getFixedT(null, null, "files.preview.table");
const PATH = "/r/a.csv";
const CSV = ["name,qty", "b,10", '"跨\n行",9', "a,", "c,100", ""].join("\n");

let writeText: MockInstance<(s: string) => Promise<void>>;
beforeEach(() => {
	// 虚拟列表靠元素尺寸决定渲染哪些行
	vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(400);
	vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(600);
});
afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	resetComposerDrafts();
});

function Thread({ id, children }: { id: string | null; children: ReactNode }) {
	const ref = useContextTarget<HTMLDivElement>({ askThreadId: id });
	return <div ref={ref}>{children}</div>;
}

function show(ui: ReactNode, threadId: string | null = "T-1") {
	const user = userEvent.setup();
	writeText = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
	render(<Thread id={threadId}>{ui}</Thread>);
	return user;
}

/** 当前显示的各行：[行号, ...单元格] */
const grid = () =>
	within(screen.getByRole("grid"))
		.getAllByRole("rowheader")
		.map((h) =>
			Array.from(h.parentElement?.children ?? [], (c) => c.textContent),
		);
const header = (name: string) => screen.getByRole("columnheader", { name });
const button = (name: string) => screen.getByRole("button", { name });

describe("CSV 表格", () => {
	it("表头排序：升、降、恢复；行号始终是文件里的行号", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		const original = [
			["2", "b", "10"],
			["3", "跨\n行", "9"],
			["5", "a", ""],
			["6", "c", "100"],
		];
		expect(grid()).toEqual(original);
		await user.click(header("qty"));
		expect(grid().map((r) => r[0])).toEqual(["3", "2", "6", "5"]);
		expect(header("qty")).toHaveAttribute("aria-sort", "ascending");
		await user.click(header("qty"));
		expect(grid().map((r) => r[0])).toEqual(["6", "2", "3", "5"]);
		await user.click(header("qty"));
		expect(grid()).toEqual(original);
	});

	it("排序并筛选后引用所选行：带路径与原始行号、原文，只插入不发送，用完清除选择", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.click(header("qty"));
		await user.type(screen.getByRole("searchbox"), "0");
		await vi.waitFor(() => expect(grid().map((r) => r[0])).toEqual(["2", "6"]));
		await user.clear(screen.getByRole("searchbox"));
		await vi.waitFor(() => expect(grid()).toHaveLength(4));
		// 视图里的前两行是文件的第 3–4 行（一条记录）与第 2 行
		await user.click(screen.getByRole("rowheader", { name: "3" }));
		await user.click(screen.getByRole("rowheader", { name: "6" }));
		await user.click(button(t("quoteRows")));
		expect(getComposerDraft("T-1").insert?.text ?? "").toBe(
			[
				`\`${PATH}\` ${i18n.t("review.quote.lines", { range: `3–4${t("quote.separator")}6` })}`,
				"```csv",
				'"跨\n行",9\nc,100',
				"```",
			].join("\n"),
		);
		expect(screen.queryByRole("button", { name: t("quoteRows") })).toBeNull();
	});

	it("筛掉的行不再算选中", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.click(screen.getByRole("rowheader", { name: "2" }));
		await user.click(screen.getByRole("rowheader", { name: "6" }));
		await user.type(screen.getByRole("searchbox"), "c");
		await vi.waitFor(() => expect(grid()).toHaveLength(1));
		expect(screen.getByRole("status")).toHaveTextContent(
			t("selectedRows", { n: "1" }),
		);
	});

	it("键盘：移动、扩选、复制矩形选区；Esc 取消", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		screen.getByRole("grid").focus();
		await user.keyboard("{ArrowDown}{Shift>}{ArrowDown}{ArrowRight}{/Shift}");
		expect(screen.getByRole("status")).toHaveTextContent(
			t("selectedCells", { rows: "2", cols: "2" }),
		);
		await user.keyboard("{Control>}c{/Control}");
		expect(writeText).toHaveBeenCalledWith('"跨\n行"\t9\na\t');
		await vi.waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				i18n.t("common.copied"),
			),
		);
		await user.keyboard("{Escape}");
		expect(
			screen.queryByRole("button", { name: t("copySelection") }),
		).toBeNull();
	});

	it("键盘移到表头按回车排序；空格选整行", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		screen.getByRole("grid").focus();
		await user.keyboard("{ArrowRight}{ArrowUp}{Enter}");
		expect(header("qty")).toHaveAttribute("aria-sort", "ascending");
		await user.keyboard("{ArrowDown}{Control>}{Home}{/Control} ");
		await user.click(button(t("copySelection")));
		expect(writeText).toHaveBeenCalledWith('"跨\n行"\t9');
	});

	it("拖选只在按住时扩展；手指按下不选，点按才选", async () => {
		show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		const cell = (name: string) => screen.getByRole("gridcell", { name });
		const status = screen.getByRole("status");
		fireEvent.pointerOver(cell("100"), { buttons: 0 });
		expect(status).toHaveTextContent(t("total", { n: "4" }));
		fireEvent.pointerDown(cell("b"), { button: 0, pointerType: "mouse" });
		fireEvent.pointerOver(cell("100"), { buttons: 1 });
		fireEvent.pointerUp(cell("100"));
		expect(status).toHaveTextContent(
			t("selectedCells", { rows: "4", cols: "2" }),
		);
		const touch = new Event("pointerdown", { bubbles: true });
		Object.assign(touch, { button: 0, pointerType: "touch" });
		fireEvent(cell("a"), touch);
		expect(status).toHaveTextContent(
			t("selectedCells", { rows: "4", cols: "2" }),
		);
		fireEvent.click(cell("a"));
		expect(status).toHaveTextContent(
			t("selectedCells", { rows: "1", cols: "1" }),
		);
	});

	it("光标在表头上时按住 Shift 点格子：只选这一格，复制的就是它", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		screen.getByRole("grid").focus();
		await user.keyboard("{ArrowUp}{Shift>}");
		await user.click(screen.getByRole("gridcell", { name: "9" }));
		await user.keyboard("{/Shift}");
		await user.click(button(t("copySelection")));
		expect(writeText).toHaveBeenCalledWith("9");
	});

	it("触屏：点「扩选」再点另一格，选中两者之间的矩形", async () => {
		vi.stubGlobal("matchMedia", (q: string) => ({
			matches: q.includes("coarse"),
			media: q,
			addEventListener: () => {},
			removeEventListener: () => {},
		}));
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.click(screen.getByRole("gridcell", { name: "b" }));
		await user.click(button(t("extend")));
		await user.click(screen.getByRole("gridcell", { name: "9" }));
		expect(screen.getByRole("status")).toHaveTextContent(
			t("selectedCells", { rows: "2", cols: "2" }),
		);
		await user.click(screen.getByRole("gridcell", { name: "a" }));
		expect(screen.getByRole("status")).toHaveTextContent(
			t("selectedCells", { rows: "1", cols: "1" }),
		);
	});

	it("复制之后换了筛选：显示新的行数，不再显示已复制", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.click(screen.getByRole("rowheader", { name: "6" }));
		await user.click(button(t("copySelection")));
		const status = screen.getByRole("status");
		await vi.waitFor(() =>
			expect(status).toHaveTextContent(i18n.t("common.copied")),
		);
		await user.type(screen.getByRole("searchbox"), "b");
		await vi.waitFor(() =>
			expect(status).toHaveTextContent(t("matches", { shown: 1, total: 4 })),
		);
	});

	it("只读到文件开头且连第一行都不完整：说明原因，不说是空表", () => {
		show(<CsvPreview text={'"a,b'} name="a.csv" path={PATH} partial />);
		expect(screen.getByText(t("noCompleteRow"))).toBeTruthy();
	});

	it("列太多：写明只显示并筛选前 200 列", async () => {
		const text = `${Array.from({ length: 250 }, (_, i) => `h${i}`).join(",")}\n${Array.from({ length: 250 }, (_, i) => `v${i}`).join(",")}\n`;
		const user = show(<CsvPreview text={text} name="a.csv" path={PATH} />);
		expect(
			screen.getByText(t("columnsCapped", { n: 200, total: 250 })),
		).toBeTruthy();
		await user.type(screen.getByRole("searchbox"), "v249");
		expect(await screen.findByText(t("noMatches"))).toBeTruthy();
	});

	it("不当首行是表头时首行也是数据，可以排序与引用", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.click(button(t("header")));
		expect(grid()[0]).toEqual(["1", "name", "qty"]);
		expect(header("A")).toBeTruthy();
	});

	it("没有线程的页面只能复制，不能引用", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />, null);
		await user.click(screen.getByRole("rowheader", { name: "2" }));
		expect(button(t("copySelection"))).toBeTruthy();
		expect(screen.queryByRole("button", { name: t("quoteRows") })).toBeNull();
	});

	it("超过载入上限：始终写明只载入了前 N 行，筛选、排序时写明只对这些行生效", async () => {
		const text = `k,v\n${Array.from({ length: MAX_TABLE_ROWS }, (_, i) => `r${i},${i}`).join("\n")}\n`;
		const user = show(<CsvPreview text={text} name="a.csv" path={PATH} />);
		const n = "10,000";
		expect(screen.getByText(t("rowsCapped", { n }))).toBeTruthy();
		await user.click(header("v"));
		expect(screen.getByText(t("sortedPartial", { n }))).toBeTruthy();
		await user.type(screen.getByRole("searchbox"), "r9998");
		expect(await screen.findByText(t("filteredPartial", { n }))).toBeTruthy();
		expect(grid()).toEqual([["10000", "r9998", "9998"]]);
	});

	it("没有截断时不出现部分载入的提示", async () => {
		const user = show(<CsvPreview text={CSV} name="a.csv" path={PATH} />);
		await user.type(screen.getByRole("searchbox"), "b");
		await vi.waitFor(() => expect(grid()).toHaveLength(1));
		expect(screen.queryByText(t("filteredPartial", { n: "6" }))).toBeNull();
	});
});

describe("电子表格数据表", () => {
	function workbook() {
		const wb = utils.book_new();
		// 数据从第 3 行、第 2 列开始；日期与货币显示的文字和大小顺序不一致
		const ws = utils.aoa_to_sheet([], {});
		utils.sheet_add_aoa(
			ws,
			[
				["日期", "金额"],
				[45000, 1200],
				[44000, 30],
				[46000, 200],
			],
			{ origin: "B3" },
		);
		for (const [ref, z] of [
			["B4", "m/d/yy"],
			["B5", "m/d/yy"],
			["B6", "m/d/yy"],
			["C4", '"¥"#,##0'],
			["C5", '"¥"#,##0'],
			["C6", '"¥"#,##0'],
		] as const)
			ws[ref].z = z;
		ws["!ref"] = "B3:C6";
		utils.book_append_sheet(wb, ws, "一月");
		utils.book_append_sheet(wb, utils.aoa_to_sheet([["x"]]), "二月");
		return new Blob([write(wb, { type: "array", bookType: "xlsx" })]);
	}

	it("按原始数值排序；行号、列字母与原表一致；引用带工作表名", async () => {
		const user = show(
			<SheetJsPreview blob={workbook()} name="b.xlsx" path="/r/b.xlsx" />,
		);
		await screen.findByRole("grid");
		await user.click(header("C"));
		// 首行（表头文字）是文本，排在数字之后；前两行是空行，排在最后
		expect(grid().map((r) => [r[0], r[2]])).toEqual([
			["5", "¥30"],
			["6", "¥200"],
			["4", "¥1,200"],
			["3", "金额"],
			["1", ""],
			["2", ""],
		]);
		await user.click(header("B"));
		expect(grid().map((r) => r[0])).toEqual(["5", "4", "6", "3", "1", "2"]);
		await user.click(screen.getByRole("rowheader", { name: "4" }));
		await user.click(button(t("quoteRows")));
		const [head, , body] = (getComposerDraft("T-1").insert?.text ?? "").split(
			"\n",
		);
		expect(head).toBe(
			`\`/r/b.xlsx\` ${t("quote.sheet", { name: "一月" })} ${i18n.t("review.quote.lines", { range: "4" })}`,
		);
		expect(body).toMatch(/^[^\t]+\t¥1,200$/);
	});

	it("#NULL! 单元格显示为错误文字，筛选与排序不出错", async () => {
		const ws = utils.aoa_to_sheet([["a"], ["b"], ["c"]]);
		ws.A2 = { t: "e", v: 0, w: "#NULL!" };
		const wb = utils.book_new();
		utils.book_append_sheet(wb, ws, "S");
		const blob = new Blob([write(wb, { type: "array", bookType: "xlsx" })]);
		const user = show(
			<SheetJsPreview blob={blob} name="b.xlsx" path="/r/b.xlsx" />,
		);
		await screen.findByRole("grid");
		await user.click(header("a"));
		await user.type(screen.getByRole("searchbox"), "null");
		await vi.waitFor(() => expect(grid()).toEqual([["2", "#NULL!"]]));
	});

	it("没有声明范围的工作表超过上限时仍写明只载入了前 N 行", async () => {
		const wb = utils.book_new();
		utils.book_append_sheet(
			wb,
			utils.aoa_to_sheet(
				Array.from({ length: MAX_TABLE_ROWS + 1 }, (_, i) => [i]),
			),
			"S",
		);
		// 未压缩的包里直接把 <dimension> 抹成空白
		const bytes = Buffer.from(write(wb, { type: "array", bookType: "xlsx" }));
		const at = bytes.indexOf("<dimension");
		expect(at).toBeGreaterThan(0);
		bytes.fill(" ", at, bytes.indexOf("/>", at) + 2);
		show(
			<SheetJsPreview
				blob={new Blob([bytes])}
				name="b.xlsx"
				path="/r/b.xlsx"
			/>,
		);
		expect(
			await screen.findByText(t("rowsCapped", { n: "10,000" })),
		).toBeTruthy();
		expect(screen.getByRole("status")).toHaveTextContent(
			t("total", { n: "10,000" }),
		);
	});
});
