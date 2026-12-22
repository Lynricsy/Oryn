/**
 * 只读表格：CSV / TSV、电子表格与 SQLite 共用。行号 + 列字母（A、B…AA）或给定的列名，表头与行号列粘性固定；
 * 行按视口虚拟化，单元格是纯文本（React 转义），不解释任何公式或 HTML。`null` 显示为浅色斜体 NULL，空串留白。
 */
import { useVirtualizer } from "@tanstack/react-virtual";
import { type ReactNode, useEffect, useMemo, useRef } from "react";
import { TEXT_SCALE, useTheme } from "../../../state/theme";

/** 以下尺寸是标准文字大小下的像素；行高类名由 CSS 按文字大小缩放，这里的数值要乘同一系数。 */
const ROW_H = 26;
const COL_W = 144;
const NUM_W = 52;
/** 显示的最多列数（更宽的表在右侧截断）。 */
export const MAX_GRID_COLS = 200;

/** 0 → A，25 → Z，26 → AA。 */
export function columnName(i: number): string {
	let s = "";
	for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26))
		s = String.fromCharCode(65 + ((n - 1) % 26)) + s;
	return s;
}

export function DataGrid({
	rows,
	columns,
	startRow = 0,
}: {
	rows: (string | null)[][];
	/** 列名；省略时用列字母 */
	columns?: string[];
	/** 第一行之前有多少行（分页时行号接着上一页） */
	startRow?: number;
}): ReactNode {
	const scrollRef = useRef<HTMLDivElement>(null);
	const scale = useTheme((s) => TEXT_SCALE[s.textScale]);
	const rowH = ROW_H * scale;
	const colW = COL_W * scale;
	// 行号位数多时加宽，约 8px 一位
	const numW =
		Math.max(NUM_W, String(startRow + rows.length).length * 8 + 20) * scale;
	const cols = useMemo(
		() =>
			Math.min(
				MAX_GRID_COLS,
				columns?.length ?? rows.reduce((m, r) => Math.max(m, r.length), 0),
			),
		[rows, columns],
	);
	const rowV = useVirtualizer({
		count: rows.length,
		getScrollElement: () => scrollRef.current,
		estimateSize: () => rowH,
		overscan: 12,
	});
	// biome-ignore lint/correctness/useExhaustiveDependencies: 行高变了才需要让虚拟列表丢掉缓存的尺寸
	useEffect(() => rowV.measure(), [rowH]);
	const width = numW + cols * colW;
	const cell =
		"shrink-0 truncate border-border border-r border-b px-2 leading-[26px]";
	return (
		<div
			ref={scrollRef}
			className="h-full overflow-auto font-mono text-xs tabular-nums"
		>
			<div style={{ width, height: rowH + rowV.getTotalSize() }}>
				<div
					className="sticky top-0 z-10 flex bg-panel text-faint"
					style={{ width, height: rowH }}
				>
					<div
						className={`${cell} sticky left-0 bg-panel`}
						style={{ width: numW }}
					/>
					{Array.from({ length: cols }, (_, c) => (
						<div
							key={columnName(c)}
							className={`${cell} ${columns ? "font-medium" : "text-center"}`}
							style={{ width: colW }}
							title={columns?.[c]}
						>
							{columns?.[c] ?? columnName(c)}
						</div>
					))}
				</div>
				<div className="relative" style={{ height: rowV.getTotalSize() }}>
					{rowV.getVirtualItems().map((v) => {
						const row = rows[v.index] ?? [];
						return (
							<div
								key={v.key}
								className="absolute left-0 flex"
								style={{
									top: 0,
									width,
									height: rowH,
									transform: `translateY(${v.start}px)`,
								}}
							>
								<div
									className={`${cell} sticky left-0 bg-panel text-right text-faint`}
									style={{ width: numW }}
								>
									{startRow + v.index + 1}
								</div>
								{Array.from({ length: cols }, (_, c) => {
									const value = row[c];
									return (
										<div
											key={columnName(c)}
											className={cell}
											style={{ width: colW }}
											title={value && value.length > 16 ? value : undefined}
										>
											{value === null ? (
												<span className="text-faint italic">NULL</span>
											) : (
												value
											)}
										</div>
									);
								})}
							</div>
						);
					})}
				</div>
			</div>
		</div>
	);
}
