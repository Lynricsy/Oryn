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

export const previewSamples: Record<string, string> = {
	"workspace/repo/demo.sqlite": "SQLite format 3\0",
	// 扩展名是 .db 但不是 SQLite：应回退到二进制提示
	"workspace/repo/thumbs.db": "\0\u0001not a database\0",
	"workspace/repo/analysis.ipynb": JSON.stringify(NOTEBOOK, null, 1),
};
