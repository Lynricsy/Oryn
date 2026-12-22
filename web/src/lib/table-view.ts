/**
 * 表格预览的排序、筛选、复制与引用（CSV / TSV 与电子表格共用）。
 * 行始终以解析结果里的下标表示：排序、筛选只产出下标的新顺序，原始行号由下标查得，不会随视图变化。
 */
import i18n from "../i18n";
import { quoteFence } from "../state/review-drafts";
import { formatCount } from "./format";

/** 单元格的排序键：数字（超出安全范围的整数为 bigint，长编号才不会被舍入成相等）、文本，或空（null）。 */
export type SortKey = number | bigint | string | null;

export interface SortState {
	col: number;
	desc: boolean;
}

const NUMBER = /^[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)?(?:\.\d+)?(?:e[+-]?\d+)?%?$/i;

/** 按数字比较的文本：整数、小数、科学计数、千分位（`1,234.5`）与百分数；其余为 null。 */
export function parseNumber(text: string): number | bigint | null {
	const s = text.trim();
	if (!/\d/.test(s) || !NUMBER.test(s)) return null;
	const percent = s.endsWith("%");
	const plain = (percent ? s.slice(0, -1) : s).replaceAll(",", "");
	const n = Number(plain);
	if (!Number.isFinite(n)) return null;
	if (!percent && !Number.isSafeInteger(n) && /^[+-]?\d+$/.test(plain))
		return BigInt(plain);
	return percent ? n / 100 : n;
}

export function sortKeyOf(text: string | undefined): SortKey {
	if (text === undefined || text.trim() === "") return null;
	return parseNumber(text) ?? text;
}

const collator = new Intl.Collator(undefined, { numeric: true });

/**
 * 按一列排序，返回新的下标顺序。数字排在文本前，降序时反过来；空值不论升降都在最后；相等时保持原来的先后。
 */
export function sortRows(
	order: readonly number[],
	keyOf: (row: number) => SortKey,
	desc: boolean,
): number[] {
	const keyed = order.map((row) => ({ row, key: keyOf(row) }));
	const sign = desc ? -1 : 1;
	keyed.sort((a, b) => {
		const x = a.key;
		const y = b.key;
		if (x === null || y === null)
			return x === y ? a.row - b.row : x === null ? 1 : -1;
		const d =
			typeof x === "string"
				? typeof y === "string"
					? collator.compare(x, y)
					: 1
				: typeof y === "string" || x < y
					? -1
					: x > y
						? 1
						: 0;
		return d === 0 ? a.row - b.row : d * sign;
	});
	return keyed.map((k) => k.row);
}

/**
 * `first` 起的各行里，`col` 列（null 为前 `cols` 列中的任意一列，即显示出来的列）含有 `query` 的行，不分大小写；
 * `query` 为空时是全部行。
 */
export function filterRows(
	rows: readonly (readonly string[])[],
	first: number,
	col: number | null,
	query: string,
	cols = Number.POSITIVE_INFINITY,
): number[] {
	const q = query.toLowerCase();
	const out: number[] = [];
	for (let i = first; i < rows.length; i++) {
		const row = rows[i];
		if (!row) continue;
		if (
			q === "" ||
			(col === null
				? row.some((v, c) => c < cols && v.toLowerCase().includes(q))
				: row[col]?.toLowerCase().includes(q))
		)
			out.push(i);
	}
	return out;
}

/** 首行像不像表头：每格都有字、互不相同、都不是数字，并且下面还有数据。 */
export function looksLikeHeader(rows: readonly (readonly string[])[]): boolean {
	const head = rows[0];
	return (
		head !== undefined &&
		rows.length > 1 &&
		head.every((v) => v.trim() !== "" && parseNumber(v) === null) &&
		new Set(head).size === head.length
	);
}

/** 制表符分隔的文本，可直接粘进电子表格；含制表符、换行或引号的格子加引号。 */
export function toTsv(rows: readonly (readonly string[])[]): string {
	return rows
		.map((r) =>
			r
				.map((v) => (/["\t\r\n]/.test(v) ? `"${v.replaceAll('"', '""')}"` : v))
				.join("\t"),
		)
		.join("\n");
}

/** 引用里列出的行号段数上限；更多时只列前面这些并给出总行数。 */
const MAX_RANGES = 30;
/** 引用正文的上限：行数与字数，先到为准。 */
const MAX_QUOTE_ROWS = 200;
const MAX_QUOTE_CHARS = 20_000;

export interface QuotedRow {
	/** 原始行号；一条记录跨多行时 `from` < `to` */
	from: number;
	to: number;
	text: string;
}

/**
 * 选中行的引用：首行「`路径` 第 3–5、9 行」（电子表格另有工作表名），之后是这些行内容的代码块。
 * 一律按原始行号升序，与视图里的排序无关；太多时正文只附前面一部分并写明。
 */
export function formatRowsQuote({
	path,
	sheet,
	lang,
	rows,
}: {
	path: string;
	sheet?: string;
	lang: string;
	rows: readonly QuotedRow[];
}): string {
	const t = i18n.getFixedT(null, null, "files.preview.table.quote");
	const count = formatCount(rows.length);
	const sorted = [...rows].sort((a, b) => a.from - b.from);
	const ranges: { from: number; to: number }[] = [];
	for (const r of sorted) {
		const last = ranges.at(-1);
		if (last && r.from <= last.to + 1) last.to = Math.max(last.to, r.to);
		else ranges.push({ from: r.from, to: r.to });
	}
	const range = ranges
		.slice(0, MAX_RANGES)
		.map((r) => (r.from === r.to ? `${r.from}` : `${r.from}–${r.to}`))
		.join(t("separator"));
	const where =
		ranges.length > MAX_RANGES
			? t("manyLines", { range, total: count })
			: i18n.t("review.quote.lines", { range });

	const body: string[] = [];
	let chars = 0;
	let cut = false;
	for (const r of sorted) {
		if (body.length === MAX_QUOTE_ROWS || chars >= MAX_QUOTE_CHARS) {
			cut = true;
			break;
		}
		const room = MAX_QUOTE_CHARS - chars;
		if (r.text.length > room) cut = true;
		body.push(r.text.slice(0, room));
		chars += r.text.length + 1;
	}
	const text = body.join("\n");
	const f = quoteFence(text);
	const out = [
		`\`${path}\` ${sheet === undefined ? "" : `${t("sheet", { name: sheet })} `}${where}`,
		`${f}${lang}`,
		text,
		f,
	];
	if (cut)
		out.push(t("cut", { shown: formatCount(body.length), total: count }));
	return out.join("\n");
}
