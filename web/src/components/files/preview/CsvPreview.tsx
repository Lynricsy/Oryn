/** CSV / TSV 的表格视图：解析前 `MAX_TABLE_ROWS` 行交给 TablePreview；行号是记录在文件里的起始行，引用附原文。 */
import { type ReactNode, useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { parseDelimited } from "../../../lib/csv";
import { extOf } from "../../../lib/preview-kind";
import { formatRowsQuote } from "../../../lib/table-view";
import { EmptyState } from "../../ui/primitives";
import TablePreview from "./TablePreview";

/** 表格视图最多显示的行数（CSV 与电子表格共用）。 */
export const MAX_TABLE_ROWS = 10_000;

export default function CsvPreview({
	text,
	name,
	path,
	partial = false,
}: {
	text: string;
	name: string;
	path: string;
	/** `text` 只是文件的开头（文件超过预览上限） */
	partial?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const lang = extOf(name) === "tsv" ? "tsv" : "csv";
	const table = useMemo(
		() =>
			parseDelimited(
				text,
				lang === "tsv" ? "\t" : ",",
				MAX_TABLE_ROWS,
				partial,
			),
		[text, lang, partial],
	);
	const numberOf = useCallback((i: number) => table.lines[i] ?? 0, [table]);
	const formatQuote = useCallback(
		(indexes: readonly number[]) =>
			formatRowsQuote({
				path,
				lang,
				rows: indexes.map((i) => ({
					from: table.lines[i] ?? 0,
					to: (table.lines[i + 1] ?? 1) - 1,
					text: text
						.slice(table.offsets[i], table.offsets[i + 1])
						.replace(/\r?\n$|\r$/, ""),
				})),
			}),
		[table, text, path, lang],
	);
	if (table.rows.length === 0)
		return (
			<EmptyState
				icon="table"
				title={t(
					table.truncated
						? "files.preview.table.noCompleteRow"
						: "files.preview.table.empty",
				)}
			/>
		);
	return (
		<TablePreview
			rows={table.rows}
			numberOf={numberOf}
			truncated={table.truncated}
			loadedLines={(table.lines.at(-1) ?? 1) - 1}
			formatQuote={formatQuote}
		/>
	);
}
