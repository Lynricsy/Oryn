/**
 * CSV / TSV 解析（RFC 4180）：字段可用双引号包裹，引号内的分隔符、换行与 `""` 转义原样保留；行尾接受 CRLF / LF / CR。
 * 只解析前 `maxRows` 行，`truncated` 表示还有更多行。`partial` 表示 `text` 本身只是文件的开头：
 * 末尾那条没有换行收尾的记录是残缺的，不计入结果，`truncated` 恒为真。
 */
export interface CsvTable {
	rows: string[][];
	truncated: boolean;
	/** `lines[i]` 是第 i 条记录在文件里的起始行号（从 1 开始）；末尾多一项，是最后一条记录之后的行号 */
	lines: number[];
	/** `offsets[i]` 是第 i 条记录在 `text` 里的起始位置；末尾多一项，是最后一条记录的结束位置（含换行） */
	offsets: number[];
}

export function parseDelimited(
	text: string,
	delimiter: "," | "\t",
	maxRows: number,
	partial = false,
): CsvTable {
	const rows: string[][] = [];
	let row: string[] = [];
	let field = "";
	let quoted = false;
	let line = 1;
	let i = text.charCodeAt(0) === 0xfeff ? 1 : 0;
	const lines = [line];
	const offsets = [i];
	const endRow = (next: number) => {
		row.push(field);
		rows.push(row);
		lines.push(line);
		offsets.push(next);
		row = [];
		field = "";
	};
	for (; i < text.length; i++) {
		const c = text[i];
		if (quoted) {
			if (c !== '"') {
				field += c;
				// CRLF 只在 LF 处计一行
				if (c === "\n" || (c === "\r" && text[i + 1] !== "\n")) line++;
			} else if (text[i + 1] === '"') {
				field += '"';
				i++;
			} else quoted = false;
			continue;
		}
		if (c === '"' && field === "") quoted = true;
		else if (c === delimiter) {
			row.push(field);
			field = "";
		} else if (c === "\n" || c === "\r") {
			if (c === "\r" && text[i + 1] === "\n") i++;
			line++;
			endRow(i + 1);
			if (rows.length === maxRows)
				return {
					rows,
					truncated: partial || i + 1 < text.length,
					lines,
					offsets,
				};
		} else field += c;
	}
	// 末尾没有换行的最后一行
	if (!partial && (field !== "" || row.length > 0)) {
		line++;
		endRow(text.length);
	}
	return { rows, truncated: partial, lines, offsets };
}
