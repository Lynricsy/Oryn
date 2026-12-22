/** 主线程工作区里用来演示文件预览的样例文件。 */

const CHART =
	'<svg xmlns="http://www.w3.org/2000/svg" width="240" height="120"><g fill="#4c8bf5"><rect x="20" y="60" width="40" height="50"/><rect x="100" y="30" width="40" height="80"/><rect x="180" y="10" width="40" height="100"/></g></svg>';

const NOTEBOOK = {
	nbformat: 4,
	nbformat_minor: 5,
	metadata: {
		kernelspec: {
			display_name: "Python 3",
			language: "python",
			name: "python3",
		},
	},
	cells: [
		{
			cell_type: "markdown",
			metadata: {},
			source: ["# 事件统计\n", "\n", "按天汇总 `events` 表。"],
		},
		{
			cell_type: "code",
			metadata: {},
			execution_count: 1,
			source: ["import pandas as pd\n", "df = load_events()\n", "df.head(2)"],
			outputs: [
				{
					output_type: "execute_result",
					execution_count: 1,
					metadata: {},
					data: {
						"text/plain":
							"   id       name\n0   1  Event 001\n1   2  Event 002",
					},
				},
			],
		},
		{
			cell_type: "code",
			metadata: {},
			execution_count: 2,
			source: "df.groupby('day').size().plot.bar()",
			outputs: [
				{
					output_type: "display_data",
					metadata: {},
					data: { "image/svg+xml": CHART, "text/plain": "<Figure>" },
				},
			],
		},
		{
			cell_type: "code",
			metadata: {},
			execution_count: 3,
			source: "df['total'].sum()",
			outputs: [
				{
					output_type: "error",
					ename: "KeyError",
					evalue: "'total'",
					traceback: ["Traceback (most recent call last)", "KeyError: 'total'"],
				},
			],
		},
	],
};

/** 含空行（第 5 行）、无法解析的行（第 8 行）与末尾没有换行的最后一行。 */
function eventsJsonl(): string {
	const lines = Array.from({ length: 400 }, (_, i) =>
		JSON.stringify({
			id: i + 1,
			type: ["message", "tool_call", "tool_result"][i % 3],
			ok: i % 7 !== 0,
			user: { id: `u${i % 5}`, name: ["小林", "阿岚", "Sam"][i % 3] },
			tags: i % 2 ? ["web", "预览"] : [],
			duration: i % 11 === 0 ? null : (i * 37) % 900,
			text: i % 50 === 3 ? "一段比较长的输出。\n".repeat(60) : `第 ${i + 1} 条`,
		}),
	);
	lines[4] = "";
	lines[7] = '{"id": 8, "type": "message", "text": "写到一半就断了';
	return lines.join("\n");
}

/** 12,000 行，超过表格的载入上限；第 3 行的备注跨两行，有空值。 */
function ordersCsv(): string {
	const rows = Array.from({ length: 12_000 }, (_, i) =>
		[
			`O-${String(i + 1).padStart(5, "0")}`,
			["上海", "杭州", "成都", "Berlin"][i % 4],
			(i * 7919) % 1000,
			i % 9 === 0 ? "" : ((i * 104_729) % 500_000) / 100,
			i === 1 ? '"先付定金，\n尾款月底"' : "",
		].join(","),
	);
	return `订单号,城市,数量,金额,备注\n${rows.join("\n")}\n`;
}

export const previewSamples: Record<string, string> = {
	"workspace/repo/events.jsonl": eventsJsonl(),
	"workspace/repo/orders.csv": ordersCsv(),
	"workspace/repo/demo.sqlite": "SQLite format 3\0",
	// 扩展名是 .db 但不是 SQLite：应回退到二进制提示
	"workspace/repo/thumbs.db": "\0\u0001not a database\0",
	"workspace/repo/analysis.ipynb": JSON.stringify(NOTEBOOK, null, 1),
};
