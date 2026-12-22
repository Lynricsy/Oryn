/**
 * 只读表格：CSV / TSV、电子表格与 SQLite 共用。行号 + 列字母（A、B…AA）或给定的列名，表头与行号列粘性固定；
 * 行按视口虚拟化（可交互时列也是），单元格是纯文本（React 转义），不解释任何公式或 HTML。`null` 显示为浅色斜体 NULL，空串留白。
 * 给了 `interaction` 时是可用键盘操作的网格（选区、排序表头），状态由调用方持有；不给时只显示（SQLite）。
 */
import { useVirtualizer } from "@tanstack/react-virtual";
import {
	type KeyboardEvent,
	type MouseEvent,
	memo,
	type ReactNode,
	useEffect,
	useId,
	useMemo,
	useRef,
} from "react";
import { TEXT_SCALE, useTheme } from "../../../state/theme";
import { Icon } from "../../ui/icons";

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

/** 这些行需要显示的列数：最宽的一行，不超过 `MAX_GRID_COLS`。 */
export function gridColumnCount(rows: readonly (readonly unknown[])[]): number {
	return Math.min(
		MAX_GRID_COLS,
		rows.reduce((m, r) => Math.max(m, r.length), 0),
	);
}

/** 网格里的位置，按显示顺序计：`r` 为 -1 是表头，`c` 为 -1 是行号列。 */
export interface GridPos {
	r: number;
	c: number;
}

export interface GridRange {
	r0: number;
	r1: number;
	c0: number;
	c1: number;
}

export interface GridInteraction {
	label: string;
	/** 行号列提示 */
	rowHint: string;
	sort: { col: number; desc: boolean } | null;
	cursor: GridPos | null;
	/** 选中的矩形；与 `picked` 至多一个有值 */
	range: GridRange | null;
	/** 该行是否整行选中 */
	picked: (r: number) => boolean;
	/** 点按一格、行号或表头；`menu` 表示右键按下，随后会弹出菜单 */
	onPress: (at: GridPos, how: { shift: boolean; menu: boolean }) => void;
	/** 鼠标按住拖到另一格 */
	onDrag: (at: GridPos) => void;
	onKeyDown: (e: KeyboardEvent) => void;
}

const CELL =
	"shrink-0 truncate border-border border-r border-b px-2 leading-[26px]";
const CURSOR = "outline-2 outline-[var(--ring)] -outline-offset-2";

const Row = memo(function Row({
	row,
	r,
	first,
	last,
	start,
	height,
	width,
	numW,
	colW,
	number,
	id,
	rowHint,
	picked = false,
	from = -1,
	to = -1,
	cursor = null,
}: {
	row: readonly (string | null)[];
	r: number;
	/** 渲染的列（含两端），左边没渲染的留空 */
	first: number;
	last: number;
	start: number;
	height: number;
	width: number;
	numW: number;
	colW: number;
	number: number;
	/** 可交互时各格 id 的前缀 */
	id?: string;
	rowHint?: string;
	picked?: boolean;
	/** 选中的列范围（含两端），-1 为没有 */
	from?: number;
	to?: number;
	/** 光标所在列；不在本行时为 null */
	cursor?: number | null;
}): ReactNode {
	return (
		<div
			{...(id && {
				role: "row",
				"aria-rowindex": r + 2,
				"aria-selected": picked,
			})}
			className="absolute left-0 flex"
			style={{
				top: 0,
				width,
				height,
				transform: `translateY(${start}px)`,
			}}
		>
			<div
				{...(id && { role: "rowheader", "data-r": r, "data-c": -1 })}
				title={rowHint}
				className={`${CELL} sticky left-0 bg-panel text-right ${picked ? "font-medium text-accent" : "text-faint"} ${id ? "cursor-pointer hover:text-fg" : ""}`}
				style={{ width: numW }}
			>
				{number}
			</div>
			{first > 0 && (
				<div className="shrink-0" style={{ width: first * colW }} />
			)}
			{Array.from({ length: last - first + 1 }, (_, k) => {
				const c = first + k;
				const value = row[c];
				const on = picked || (c >= from && c <= to);
				return (
					<div
						key={columnName(c)}
						{...(id && {
							id: `${id}-${r}-${c}`,
							role: "gridcell",
							"aria-colindex": c + 2,
							"aria-selected": on,
							"data-r": r,
							"data-c": c,
						})}
						className={`${CELL} ${on ? "bg-accent/12" : ""} ${cursor === c ? CURSOR : ""}`}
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
});

function posOf(target: EventTarget): GridPos | null {
	const el =
		target instanceof Element ? target.closest<HTMLElement>("[data-c]") : null;
	return el ? { r: Number(el.dataset.r), c: Number(el.dataset.c) } : null;
}

export function DataGrid({
	rows,
	columns,
	colCount,
	firstCol = 0,
	startRow = 0,
	numberOf,
	interaction,
}: {
	rows: (string | null)[][];
	/** 列名；省略时用列字母 */
	columns?: string[];
	/** 列数；省略时按列名，没有列名时按最宽的一行 */
	colCount?: number;
	/** 第一列是第几列（从 0 开始），决定列字母 */
	firstCol?: number;
	/** 第一行之前有多少行（分页时行号接着上一页） */
	startRow?: number;
	/** 第 r 行显示的行号；省略时从 `startRow` 起连续编号 */
	numberOf?: (r: number) => number;
	interaction?: GridInteraction;
}): ReactNode {
	const scrollRef = useRef<HTMLDivElement>(null);
	const gridId = useId();
	const scale = useTheme((s) => TEXT_SCALE[s.textScale]);
	const rowH = ROW_H * scale;
	const colW = COL_W * scale;
	const maxNumber = useMemo(() => {
		if (!numberOf) return startRow + rows.length;
		let max = 0;
		for (let r = 0; r < rows.length; r++) max = Math.max(max, numberOf(r));
		return max;
	}, [rows, startRow, numberOf]);
	// 行号位数多时加宽，约 8px 一位
	const numW = Math.max(NUM_W, String(maxNumber).length * 8 + 20) * scale;
	const cols = useMemo(
		() =>
			colCount ??
			(columns
				? Math.min(MAX_GRID_COLS, columns.length)
				: gridColumnCount(rows)),
		[rows, columns, colCount],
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
	// 可交互的表列数可能很多、又常重画（选区、排序）：只渲染视口里的列。只读的表照旧渲染全部
	const colV = useVirtualizer({
		horizontal: true,
		enabled: interaction !== undefined,
		count: cols,
		getScrollElement: () => scrollRef.current,
		estimateSize: () => colW,
		overscan: 3,
	});
	// biome-ignore lint/correctness/useExhaustiveDependencies: 同上，列宽变了丢掉缓存的尺寸
	useEffect(() => colV.measure(), [colW]);
	const visible = colV.getVirtualItems();
	const first = interaction ? (visible[0]?.index ?? 0) : 0;
	const last = interaction ? (visible.at(-1)?.index ?? -1) : cols - 1;

	// 光标移出可视范围时滚过去；表头与行号列是粘性的，要让出它们占的位置
	const cursor = interaction?.cursor ?? null;
	useEffect(() => {
		const el = scrollRef.current;
		if (!el || !cursor) return;
		if (cursor.r >= 0) {
			const top = cursor.r * rowH;
			if (top < el.scrollTop) el.scrollTop = top;
			else if (top + 2 * rowH > el.scrollTop + el.clientHeight)
				el.scrollTop = top + 2 * rowH - el.clientHeight;
		}
		if (cursor.c >= 0) {
			const left = cursor.c * colW;
			if (left < el.scrollLeft) el.scrollLeft = left;
			else if (left + colW + numW > el.scrollLeft + el.clientWidth)
				el.scrollLeft = left + colW + numW - el.clientWidth;
		}
	}, [cursor, rowH, colW, numW]);

	// 手指按下还可能是滚动，等到成为点击才算；鼠标按下即选中并可拖动
	const touch = useRef(false);
	const pressed = useRef(false);
	const press = (e: MouseEvent, shift: boolean, menu: boolean) => {
		const at = posOf(e.target);
		if (at) interaction?.onPress(at, { shift, menu });
	};
	const handlers = interaction && {
		role: "grid",
		tabIndex: 0,
		"aria-label": interaction.label,
		"aria-rowcount": rows.length + 1,
		"aria-colcount": cols + 1,
		"aria-multiselectable": true,
		"aria-activedescendant": cursor
			? `${gridId}-${cursor.r}-${cursor.c}`
			: undefined,
		onKeyDown: interaction.onKeyDown,
		onPointerDown: (e: React.PointerEvent) => {
			touch.current = e.pointerType === "touch";
			if (touch.current || (e.button !== 0 && e.button !== 2)) return;
			pressed.current = e.button === 0;
			press(e, e.shiftKey, e.button === 2);
		},
		onPointerOver: (e: React.PointerEvent) => {
			if (!pressed.current) return;
			// 在窗口外松开时收不到 pointerup
			if ((e.buttons & 1) === 0) pressed.current = false;
			else {
				const at = posOf(e.target);
				if (at) interaction.onDrag(at);
			}
		},
		onPointerUp: () => {
			pressed.current = false;
		},
		onClick: (e: MouseEvent) => {
			if (touch.current) press(e, false, false);
		},
	};

	return (
		<div
			ref={scrollRef}
			className={`h-full overflow-auto font-mono text-xs tabular-nums ${interaction ? "cursor-cell touch-manipulation select-none focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:-outline-offset-2" : ""}`}
			{...handlers}
		>
			<div style={{ width, height: rowH + rowV.getTotalSize() }}>
				<div
					{...(interaction && { role: "row", "aria-rowindex": 1 })}
					className="sticky top-0 z-10 flex bg-panel text-faint"
					style={{ width, height: rowH }}
				>
					<div
						role={interaction ? "presentation" : undefined}
						className={`${CELL} sticky left-0 bg-panel`}
						style={{ width: numW }}
					/>
					{first > 0 && (
						<div className="shrink-0" style={{ width: first * colW }} />
					)}
					{Array.from({ length: last - first + 1 }, (_, k) => {
						const c = first + k;
						const name = columns?.[c] ?? columnName(firstCol + c);
						const align = columns ? "font-medium" : "text-center";
						if (!interaction)
							return (
								<div
									key={columnName(c)}
									className={`${CELL} ${align}`}
									style={{ width: colW }}
									title={columns?.[c]}
								>
									{name}
								</div>
							);
						const sorted =
							interaction.sort?.col === c ? interaction.sort : null;
						return (
							// biome-ignore lint/a11y/useFocusableInteractive: 焦点在外层的网格上，光标用 aria-activedescendant 表示
							// biome-ignore lint/a11y/useSemanticElements: 虚拟化的网格用不了 <table>
							<div
								key={columnName(c)}
								id={`${gridId}--1-${c}`}
								role="columnheader"
								aria-colindex={c + 2}
								aria-sort={
									sorted
										? sorted.desc
											? "descending"
											: "ascending"
										: undefined
								}
								data-r={-1}
								data-c={c}
								className={`${CELL} ${align} flex cursor-pointer items-center gap-1 hover:text-fg ${sorted ? "text-fg" : ""} ${cursor?.r === -1 && cursor.c === c ? CURSOR : ""}`}
								style={{ width: colW }}
								title={name}
							>
								<span className="min-w-0 flex-1 truncate">{name}</span>
								<Icon
									name={
										sorted
											? sorted.desc
												? "chevronDown"
												: "chevronUp"
											: "caretUpDown"
									}
									size={11}
									className={`shrink-0 ${sorted ? "text-accent" : ""}`}
								/>
							</div>
						);
					})}
				</div>
				<div
					role={interaction ? "rowgroup" : undefined}
					className="relative"
					style={{ height: rowV.getTotalSize() }}
				>
					{rowV.getVirtualItems().map((v) => {
						const r = v.index;
						const range = interaction?.range;
						const inRange = range && r >= range.r0 && r <= range.r1;
						return (
							<Row
								key={v.key}
								row={rows[r] ?? []}
								r={r}
								first={first}
								last={last}
								start={v.start}
								height={rowH}
								width={width}
								numW={numW}
								colW={colW}
								number={numberOf ? numberOf(r) : startRow + r + 1}
								id={interaction && gridId}
								rowHint={interaction?.rowHint}
								picked={interaction?.picked(r)}
								from={inRange ? range.c0 : -1}
								to={inRange ? range.c1 : -1}
								cursor={cursor?.r === r ? cursor.c : null}
							/>
						);
					})}
				</div>
			</div>
		</div>
	);
}
