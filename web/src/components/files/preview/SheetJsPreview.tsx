/**
 * 电子表格的数据表视图：SheetJS 解析出每个工作表的显示文本（按单元格格式化，不求值公式、不渲染 HTML），
 * 交给 TablePreview；底部按工作表切换。每表只解析前 `MAX_TABLE_ROWS` 行。排序用单元格的原始数值，
 * 所以日期、货币等按大小而不是按显示的文字排。
 * 旧版 xls 可能是非 UTF 代码页（如 GBK），所以带上 SheetJS 的代码页表。
 */
import { type ReactNode, useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { type CellObject, read, set_cptable, utils } from "xlsx";
import * as cptable from "xlsx/dist/cpexcel.full.mjs";
import { focusKeys } from "../../../lib/roving";
import {
	formatRowsQuote,
	type SortKey,
	sortKeyOf,
	toTsv,
} from "../../../lib/table-view";
import { ErrorText, tabClass } from "../../ui/primitives";
import { Skeleton } from "../../ui/QueryState";
import { MAX_TABLE_ROWS } from "./CsvPreview";
import { MAX_GRID_COLS } from "./DataGrid";
import TablePreview from "./TablePreview";
import type { BlobPreviewProps } from "./types";

set_cptable(cptable);

interface Sheet {
	name: string;
	rows: string[][];
	/** 单元格（列下标从表的第一列起），排序时取原始数值 */
	cells: (CellObject | undefined)[][];
	/** `rows` 的第一列在表里是第几列（从 0 开始），以及这个表的有效区域共有多少列 */
	firstCol: number;
	totalCols: number;
	truncated: boolean;
}

async function loadSheets(blob: Blob): Promise<Sheet[]> {
	const wb = read(new Uint8Array(await blob.arrayBuffer()), {
		type: "array",
		dense: true,
		// 多读一行：没有声明范围的文件不会留下 `!fullref`，靠这一行才知道后面还有
		sheetRows: MAX_TABLE_ROWS + 1,
		cellFormula: false,
		cellHTML: false,
	});
	return wb.SheetNames.map((name) => {
		const ws = wb.Sheets[name];
		const cells: Sheet["cells"] = ws?.["!data"] ?? [];
		if (!ws?.["!ref"])
			return {
				name,
				rows: [],
				cells,
				firstCol: 0,
				totalCols: 0,
				truncated: false,
			};
		const { s, e } = utils.decode_range(ws["!ref"]);
		// `#NULL!` 即使给了 defval 也输出 null，下面换成它的错误文字
		const raw = utils.sheet_to_json<(string | null)[]>(ws, {
			header: 1,
			raw: false,
			defval: "",
			blankrows: true,
			// 从第 1 行起取：数据不从第一行开始时行号仍与原表一致；列只取显示得下的，免得一个很远的格子撑出海量空格
			range: {
				s: { r: 0, c: s.c },
				e: { r: e.r, c: Math.min(e.c, s.c + MAX_GRID_COLS - 1) },
			},
		});
		const rows = raw
			.slice(0, MAX_TABLE_ROWS)
			.map((row, r) =>
				row.map((v, c) => v ?? cells[r]?.[s.c + c]?.w ?? "#NULL!"),
			);
		// sheetRows 截断时 SheetJS 把原始范围留在 `!fullref`
		const full = ws["!fullref"] as string | undefined;
		return {
			name,
			rows,
			cells,
			firstCol: s.c,
			totalCols: e.c - s.c + 1,
			truncated:
				raw.length > rows.length ||
				(full !== undefined && utils.decode_range(full).e.r + 1 > rows.length),
		};
	});
}

function SheetTable({
	sheet,
	path,
	single,
}: {
	sheet: Sheet;
	path: string;
	/** 只有一个工作表：引用里不必写表名 */
	single: boolean;
}): ReactNode {
	const sortKey = useCallback(
		(i: number, col: number): SortKey => {
			const cell = sheet.cells[i]?.[sheet.firstCol + col];
			return cell?.t === "n" && typeof cell.v === "number"
				? cell.v
				: sortKeyOf(sheet.rows[i]?.[col]);
		},
		[sheet],
	);
	const formatQuote = useCallback(
		(indexes: readonly number[]) =>
			formatRowsQuote({
				path,
				sheet: single ? undefined : sheet.name,
				lang: "tsv",
				rows: indexes.map((i) => ({
					from: i + 1,
					to: i + 1,
					text: toTsv([sheet.rows[i] ?? []]),
				})),
			}),
		[sheet, path, single],
	);
	return (
		<TablePreview
			rows={sheet.rows}
			numberOf={sheetRowNumber}
			sortKey={sortKey}
			firstCol={sheet.firstCol}
			totalCols={sheet.totalCols}
			truncated={sheet.truncated}
			loadedLines={sheet.rows.length}
			formatQuote={formatQuote}
		/>
	);
}

const sheetRowNumber = (i: number) => i + 1;

export default function SheetJsPreview({
	blob,
	path,
}: BlobPreviewProps & { path: string }): ReactNode {
	const { t } = useTranslation();
	const [sheets, setSheets] = useState<Sheet[] | null>(null);
	const [error, setError] = useState<unknown>(null);
	const [active, setActive] = useState(0);

	useEffect(() => {
		let alive = true;
		setSheets(null);
		setError(null);
		setActive(0);
		loadSheets(blob).then(
			(s) => alive && setSheets(s),
			(e) => alive && setError(e),
		);
		return () => {
			alive = false;
		};
	}, [blob]);

	if (error)
		return (
			<div className="p-3">
				<ErrorText error={error} />
			</div>
		);
	if (!sheets)
		return (
			<div className="p-3">
				<Skeleton variant="block" height={320} />
			</div>
		);
	const sheet = sheets[active];
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="min-h-0 flex-1">
				{sheet && sheet.rows.length > 0 ? (
					<SheetTable
						key={active}
						sheet={sheet}
						path={path}
						single={sheets.length === 1}
					/>
				) : (
					<p className="p-3 text-faint text-sm">
						{t("files.preview.table.empty")}
					</p>
				)}
			</div>
			{sheets.length > 1 && (
				<div
					role="tablist"
					onKeyDown={focusKeys}
					aria-label={t("files.preview.table.sheets")}
					className="flex shrink-0 gap-0.5 overflow-x-auto border-border border-t px-2 py-1"
				>
					{sheets.map((s, i) => (
						<button
							key={s.name}
							type="button"
							role="tab"
							aria-selected={i === active}
							className={`${tabClass(i === active)} ${i === active ? "bg-hover" : ""} shrink-0`}
							onClick={() => setActive(i)}
						>
							{s.name}
						</button>
					))}
				</div>
			)}
		</div>
	);
}
