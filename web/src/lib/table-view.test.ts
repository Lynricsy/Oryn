/** 表格的排序（数字、文本、空值）、筛选、表头判断、复制与引用格式。 */
import { describe, expect, it } from "vitest";
import i18n from "../i18n";
import {
	filterRows,
	formatRowsQuote,
	looksLikeHeader,
	parseNumber,
	sortKeyOf,
	sortRows,
	toTsv,
} from "./table-view";

const lines = (range: string) => i18n.t("review.quote.lines", { range });

describe("sortRows", () => {
	const sorted = (values: string[], desc = false) =>
		sortRows(
			values.map((_, i) => i),
			(i) => sortKeyOf(values[i]),
			desc,
		).map((i) => values[i]);

	it("数字按大小而不是按字面：负数、千分位、百分数、科学计数", () => {
		expect(sorted(["10", "9", "1,234.5", "-3", "50%", "1e3"])).toEqual([
			"-3",
			"50%",
			"9",
			"10",
			"1e3",
			"1,234.5",
		]);
	});

	it("数字在文本前，降序反过来；空值不论升降都在最后", () => {
		const values = ["b", "", "2", "a", " ", "10"];
		expect(sorted(values)).toEqual(["2", "10", "a", "b", "", " "]);
		expect(sorted(values, true)).toEqual(["b", "a", "10", "2", "", " "]);
	});

	it("相等的行升降序都保持原来的先后", () => {
		const keys = [1, 0, 1, 0];
		const key = (i: number) => keys[i] ?? null;
		expect(sortRows([0, 1, 2, 3], key, false)).toEqual([1, 3, 0, 2]);
		expect(sortRows([0, 1, 2, 3], key, true)).toEqual([0, 2, 1, 3]);
	});

	it("超出安全范围的长编号按精确值排，不会被舍入成相等", () => {
		expect(
			sorted([
				"9007199254740993",
				"9007199254740992",
				"1.5",
				"-9007199254740995",
			]),
		).toEqual([
			"-9007199254740995",
			"1.5",
			"9007199254740992",
			"9007199254740993",
		]);
	});

	it("像数字但不是数字的文本按文本处理", () => {
		for (const s of ["1.2.3", "2026-12-22", "12,34", "-", "0x10", "e5"])
			expect(parseNumber(s)).toBeNull();
	});
});

describe("filterRows", () => {
	const rows = [["name", "city"], ["Ann", "Berlin"], ["Bert", "Oslo"], ["x"]];

	it("不分大小写；限定列时只看该列，短行不出错；跳过表头", () => {
		expect(filterRows(rows, 1, null, "BER")).toEqual([1, 2]);
		expect(filterRows(rows, 1, 1, "ber")).toEqual([1]);
		expect(filterRows(rows, 1, null, "name")).toEqual([]);
		expect(filterRows(rows, 1, 1, "")).toEqual([1, 2, 3]);
		// 没显示出来的列不参与
		expect(filterRows(rows, 1, null, "oslo", 1)).toEqual([]);
	});
});

describe("looksLikeHeader", () => {
	it("首行全是互不相同的非数字文字才算表头", () => {
		expect(
			looksLikeHeader([
				["id", "name"],
				["1", "a"],
			]),
		).toBe(true);
		expect(
			looksLikeHeader([
				["1", "a"],
				["2", "b"],
			]),
		).toBe(false);
		expect(
			looksLikeHeader([
				["a", ""],
				["2", "b"],
			]),
		).toBe(false);
		expect(
			looksLikeHeader([
				["a", "a"],
				["2", "b"],
			]),
		).toBe(false);
		expect(looksLikeHeader([["id", "name"]])).toBe(false);
	});
});

describe("toTsv", () => {
	it("含制表符、换行、引号的格子加引号", () => {
		expect(
			toTsv([
				["a", "b\tc"],
				['say "hi"', "x\ny"],
			]),
		).toBe('a\t"b\tc"\n"say ""hi"""\t"x\ny"');
	});
});

describe("formatRowsQuote", () => {
	const row = (n: number, text = `r${n}`) => ({ from: n, to: n, text });

	it("按原始行号升序，相邻的并成一段；跨行的记录写出起止", () => {
		expect(
			formatRowsQuote({
				path: "/r/a.csv",
				lang: "csv",
				rows: [row(9), row(4), { from: 5, to: 6, text: '"x\ny"' }],
			}),
		).toBe(
			[
				`\`/r/a.csv\` ${lines(`4–6${i18n.t("files.preview.table.quote.separator")}9`)}`,
				"```csv",
				'r4\n"x\ny"\nr9',
				"```",
			].join("\n"),
		);
	});

	it("电子表格带工作表名；内容里的 ``` 不截断代码块", () => {
		const text = formatRowsQuote({
			path: "b.xlsx",
			sheet: "一月",
			lang: "tsv",
			rows: [row(2, "```")],
		});
		expect(text.split("\n")).toEqual([
			`\`b.xlsx\` ${i18n.t("files.preview.table.quote.sheet", { name: "一月" })} ${lines("2")}`,
			"````tsv",
			"```",
			"````",
		]);
	});

	it("行太多：行号仍是完整范围，正文只附前 200 行并写明", () => {
		const text = formatRowsQuote({
			path: "a.csv",
			lang: "csv",
			rows: Array.from({ length: 5000 }, (_, i) => row(i + 2)),
		});
		expect(text).toContain(lines("2–5001"));
		expect(text).toContain("\nr201\n```");
		expect(text).not.toContain("r202");
		expect(text).toContain(
			i18n.t("files.preview.table.quote.cut", { shown: "200", total: "5,000" }),
		);
	});

	it("分散的行太多：列出前 30 段并给出总行数；超长的行截断", () => {
		const text = formatRowsQuote({
			path: "a.csv",
			lang: "csv",
			rows: Array.from({ length: 40 }, (_, i) =>
				row(i * 2 + 1, "x".repeat(9000)),
			),
		});
		const head = text.slice(0, text.indexOf("\n"));
		expect(head).toContain("59");
		expect(head).not.toContain("61");
		expect(head).toContain("40");
		expect(text.length).toBeLessThan(21_000);
	});
});
