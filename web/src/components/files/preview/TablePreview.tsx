/**
 * 可排序、筛选、选取的表格（CSV / TSV 与电子表格共用）：工具条 + DataGrid + 状态条。
 * - 点表头在升序、降序、原顺序之间切换；筛选是「某列（或任意列）含有文字」；
 * - 点或拖选单元格得到矩形选区（触屏用「扩选」再点另一角），点行号（可多选，Shift 选一段）选整行；复制为制表符分隔文本；
 * - 所选行可引用到输入框（不发送）：按解析结果里的下标取原始行号，与排序、筛选无关；
 * - `truncated` 时始终写明只载入了前多少行，筛选、排序时写明只对这些行生效。
 * 键盘：方向键移动（Shift 扩选，Ctrl 到边缘），Home / End / PageUp / PageDown，空格选整行，Ctrl+A 全选，
 * Ctrl+C 复制，表头上回车排序，Esc 取消选择。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	useDeferredValue,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { copyToClipboard } from "../../../lib/clipboard";
import {
	resolveAskThread,
	useContextTarget,
} from "../../../lib/context-menu/registry";
import { formatCount } from "../../../lib/format";
import {
	filterRows,
	looksLikeHeader,
	type SortKey,
	type SortState,
	sortKeyOf,
	sortRows,
	toTsv,
} from "../../../lib/table-view";
import { useCoarsePointer } from "../../../lib/viewport";
import { insertIntoComposer } from "../../../state/composer-drafts";
import {
	Button,
	EmptyState,
	type MenuItem,
	Select,
	TextInput,
	tabClass,
} from "../../ui/primitives";
import {
	columnName,
	DataGrid,
	type GridPos,
	type GridRange,
	MAX_GRID_COLS,
} from "./DataGrid";
import { PreviewNote } from "./PreviewNote";

const PAGE = 20;

/** 光标与选区。`order` 记下位置所对应的视图：排序或筛选换了视图，位置就作废。 */
interface Cells {
	order: readonly number[];
	cursor: GridPos;
	/** 矩形选区的另一角；null 时只有光标、没有选区 */
	anchor: GridPos | null;
}

export default function TablePreview({
	rows,
	numberOf,
	sortKey,
	firstCol = 0,
	totalCols,
	truncated,
	loadedLines,
	formatQuote,
}: {
	rows: string[][];
	/** 第 i 行的原始行号 */
	numberOf: (i: number) => number;
	/** 单元格的排序键；省略时按文本推断 */
	sortKey?: (i: number, col: number) => SortKey;
	/** `rows` 的第一列在原表里是第几列（从 0 开始），决定列字母 */
	firstCol?: number;
	/** 原表的列数；省略时按最宽的一行 */
	totalCols?: number;
	/** 只载入了前 `loadedLines` 行 */
	truncated: boolean;
	loadedLines: number;
	/** 给定若干行（下标），得出插入输入框的引用 */
	formatQuote: (indexes: readonly number[]) => string;
}): ReactNode {
	const { t } = useTranslation();
	const [headerChoice, setHeaderChoice] = useState<boolean | null>(null);
	const [sort, setSort] = useState<SortState | null>(null);
	const [filterCol, setFilterCol] = useState("");
	const [query, setQuery] = useState("");
	const [cells, setCells] = useState<Cells | null>(null);
	/** 整行选中的行（下标），排序、筛选后仍指同一行 */
	const [picks, setPicks] = useState<{
		rows: string[][];
		set: ReadonlySet<number>;
		last: number;
	} | null>(null);
	/** 触屏扩选：下一次点按的格子成为选区的另一角 */
	const [extending, setExtending] = useState(false);

	const guessed = useMemo(() => looksLikeHeader(rows), [rows]);
	const header = headerChoice ?? guessed;
	const first = header ? 1 : 0;
	const width = useMemo(
		() => totalCols ?? rows.reduce((m, r) => Math.max(m, r.length), 0),
		[rows, totalCols],
	);
	const cols = Math.min(MAX_GRID_COLS, width);
	const columns = useMemo(() => {
		const head = header ? rows[0] : undefined;
		return (
			head &&
			Array.from(
				{ length: cols },
				(_, c) => head[c] || columnName(firstCol + c),
			)
		);
	}, [rows, header, cols, firstCol]);

	// 输入不等筛选：大表上先更新输入框，再算结果
	const q = useDeferredValue(query);
	const col = filterCol === "" ? null : Number(filterCol);
	const filtered = useMemo(
		() => filterRows(rows, first, col, q, cols),
		[rows, first, col, q, cols],
	);
	const order = useMemo(
		() =>
			sort
				? sortRows(
						filtered,
						(i) =>
							sortKey ? sortKey(i, sort.col) : sortKeyOf(rows[i]?.[sort.col]),
						sort.desc,
					)
				: filtered,
		[filtered, sort, sortKey, rows],
	);
	const view = useMemo(() => order.map((i) => rows[i] ?? []), [order, rows]);
	const viewNumber = useMemo(
		() => (r: number) => numberOf(order[r] ?? 0),
		[order, numberOf],
	);

	const at = cells?.order === order ? cells : null;
	const picked = picks?.rows === rows ? picks : null;
	// 筛掉的行不算选中：引用与复制只涉及看得见的行
	const pickedRows = useMemo(
		() => (picked ? order.filter((i) => picked.set.has(i)) : []),
		[picked, order],
	);
	const range: GridRange | null = at?.anchor
		? {
				r0: Math.min(at.anchor.r, at.cursor.r),
				r1: Math.max(at.anchor.r, at.cursor.r),
				c0: Math.min(at.anchor.c, at.cursor.c),
				c1: Math.max(at.anchor.c, at.cursor.c),
			}
		: null;
	const selectedRows = range ? order.slice(range.r0, range.r1 + 1) : pickedRows;

	const rootEl = useRef<HTMLDivElement | null>(null);
	// 归哪个线程由外层登记决定；没有线程的页面（设置、仓库浏览）不提供引用
	const [threadId, setThreadId] = useState<string | null>(null);
	useEffect(() => setThreadId(resolveAskThread(rootEl.current)), []);
	// 复制结果只对当时的选区有效：选区或视图一变（包括剪贴板还没返回时）就不再显示
	// biome-ignore lint/correctness/useExhaustiveDependencies: 这些变化正是换一个标记的时机
	const selection = useMemo(() => ({}), [cells, picks, order]);
	const [copied, setCopied] = useState<{ of: object; ok: boolean } | null>(
		null,
	);
	const copyResult = copied?.of === selection ? copied : null;

	const coarse = useCoarsePointer();
	const clear = () => {
		setPicks(null);
		setExtending(false);
		if (at) setCells({ ...at, anchor: null });
	};
	const move = (cursor: GridPos, extend: boolean) => {
		setPicks(null);
		// 光标在表头上时没有起点可扩
		const from = at && at.cursor.r >= 0 ? (at.anchor ?? at.cursor) : cursor;
		setCells({ order, cursor, anchor: extend ? from : cursor });
	};
	const cycleSort = (c: number) =>
		setSort((s) =>
			s?.col !== c
				? { col: c, desc: false }
				: s.desc
					? null
					: { col: c, desc: true },
		);
	const pick = (r: number, extend: boolean) => {
		const row = order[r];
		if (row === undefined) return;
		const set = new Set(picked?.set);
		const last = picked ? order.indexOf(picked.last) : -1;
		if (extend && last >= 0)
			for (const i of order.slice(Math.min(last, r), Math.max(last, r) + 1))
				set.add(i);
		else if (!set.delete(row)) set.add(row);
		setPicks({ rows, set, last: row });
		setCells({ order, cursor: { r, c: at?.cursor.c ?? 0 }, anchor: null });
	};
	const copy = () => {
		if (selectedRows.length === 0) return;
		const text = toTsv(
			selectedRows.map((i) => {
				const row = rows[i] ?? [];
				return range
					? Array.from(
							{ length: range.c1 - range.c0 + 1 },
							(_, k) => row[range.c0 + k] ?? "",
						)
					: row;
			}),
		);
		void copyToClipboard(text).then((ok) => setCopied({ of: selection, ok }));
	};
	const quote = (to: string) => {
		insertIntoComposer(to, formatQuote(selectedRows));
		clear();
	};

	const onKeyDown = (e: KeyboardEvent) => {
		if (e.altKey || cols === 0) return;
		const cur = at?.cursor ?? { r: 0, c: 0 };
		const lastRow = order.length - 1;
		const mod = e.ctrlKey || e.metaKey;
		const go = (r: number, c: number) => {
			const next = {
				r: Math.min(Math.max(r, -1), lastRow),
				c: Math.min(Math.max(c, 0), cols - 1),
			};
			// 表头不属于选区：移上去只放光标
			if (next.r < 0) {
				if (!e.shiftKey) setCells({ order, cursor: next, anchor: null });
			} else move(next, e.shiftKey);
		};
		switch (e.key) {
			case "ArrowDown":
				go(mod ? lastRow : cur.r + 1, cur.c);
				break;
			case "ArrowUp":
				go(mod ? 0 : cur.r - 1, cur.c);
				break;
			case "ArrowRight":
				go(cur.r, mod ? cols - 1 : cur.c + 1);
				break;
			case "ArrowLeft":
				go(cur.r, mod ? 0 : cur.c - 1);
				break;
			case "PageDown":
				go(cur.r + PAGE, cur.c);
				break;
			case "PageUp":
				go(Math.max(cur.r - PAGE, 0), cur.c);
				break;
			case "Home":
				go(mod ? 0 : cur.r, 0);
				break;
			case "End":
				go(mod ? lastRow : cur.r, cols - 1);
				break;
			case "Enter":
				if (cur.r !== -1) return;
				cycleSort(cur.c);
				break;
			case " ":
				if (cur.r === -1) cycleSort(cur.c);
				else pick(cur.r, e.shiftKey);
				break;
			case "Escape":
				if (selectedRows.length === 0) return;
				clear();
				break;
			case "a":
				if (!mod) return;
				setCells(at && { ...at, anchor: null });
				setPicks({ rows, set: new Set(order), last: order[0] ?? 0 });
				break;
			case "c":
				if (!mod || selectedRows.length === 0) return;
				copy();
				break;
			default:
				return;
		}
		e.preventDefault();
		e.stopPropagation();
	};

	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => {
			if (selectedRows.length === 0) return null;
			const to = req.askThreadId;
			const items: MenuItem[] = [
				{
					key: "copySelection",
					icon: "copy",
					label: t("files.preview.table.copySelection"),
					onSelect: copy,
				},
			];
			if (to)
				items.push({
					key: "quoteRows",
					icon: "quote",
					label: t("files.preview.table.quoteRows"),
					onSelect: () => quote(to),
				});
			return [{ key: "table", items }];
		},
	});

	const total = rows.length - first;
	const filtering = q !== "";
	const n = formatCount(loadedLines);
	return (
		<div
			ref={(el) => {
				rootEl.current = el;
				ctxRef(el);
			}}
			className="@container flex h-full min-h-0 flex-col"
		>
			{truncated && (
				<PreviewNote>
					{filtering
						? t("files.preview.table.filteredPartial", { n })
						: sort
							? t("files.preview.table.sortedPartial", { n })
							: t("files.preview.table.rowsCapped", { n })}
				</PreviewNote>
			)}
			{width > cols && (
				<PreviewNote>
					{t("files.preview.table.columnsCapped", {
						n: formatCount(cols),
						total: formatCount(width),
					})}
				</PreviewNote>
			)}
			<div className="flex shrink-0 flex-wrap items-center gap-1.5 border-border border-b px-2 py-1.5">
				<Select
					size="sm"
					className="w-32 shrink-0"
					aria-label={t("files.preview.table.filterColumn")}
					value={filterCol}
					options={[
						{ value: "", label: t("files.preview.table.allColumns") },
						...Array.from({ length: cols }, (_, c) => ({
							value: String(c),
							label: columns?.[c] ?? columnName(firstCol + c),
						})),
					]}
					onChange={setFilterCol}
				/>
				<TextInput
					type="search"
					className="h-7 w-auto! min-w-24 flex-1 py-0! text-xs!"
					aria-label={t("files.preview.table.filter")}
					placeholder={t("files.preview.table.filterPlaceholder")}
					value={query}
					onChange={(e) => setQuery(e.target.value)}
				/>
				<button
					type="button"
					aria-pressed={header}
					className={`${tabClass(header)} ${header ? "bg-hover" : ""}`}
					onClick={() => {
						setHeaderChoice(!header);
						setPicks(null);
					}}
				>
					{t("files.preview.table.header")}
				</button>
			</div>
			<div className="min-h-0 flex-1">
				{order.length === 0 && filtering ? (
					<EmptyState
						icon="search"
						title={t("files.preview.table.noMatches")}
					/>
				) : (
					<DataGrid
						rows={view}
						columns={columns}
						colCount={cols}
						firstCol={firstCol}
						numberOf={viewNumber}
						interaction={{
							label: t("files.preview.table.grid"),
							rowHint: t("files.preview.table.rowHint"),
							sort,
							cursor: at?.cursor ?? null,
							range,
							picked: (r) => !range && !!picked?.set.has(order[r] ?? -1),
							onPress: (p, { shift, menu }) => {
								const row = order[p.r];
								if (menu) {
									// 右键点在选区里时作用于整个选区，否则改选点中的这格
									const inside = range
										? p.r >= range.r0 &&
											p.r <= range.r1 &&
											p.c >= range.c0 &&
											p.c <= range.c1
										: row !== undefined && !!picked?.set.has(row);
									if (inside || p.r < 0) return;
									if (p.c >= 0) move(p, false);
									else pick(p.r, false);
								} else if (p.r < 0) cycleSort(p.c);
								else if (p.c < 0) pick(p.r, shift);
								else {
									move(p, shift || (extending && range !== null));
									setExtending(false);
								}
							},
							onDrag: (p) => {
								if (range && p.r >= 0 && p.c >= 0) move(p, true);
							},
							onKeyDown,
						}}
					/>
				)}
			</div>
			<div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-border border-t bg-raised px-3 py-1 text-muted text-xs">
				<span className="grow whitespace-nowrap tabular-nums" role="status">
					{copyResult
						? t(
								copyResult.ok
									? "common.copied"
									: "files.preview.table.copyFailed",
							)
						: range
							? t("files.preview.table.selectedCells", {
									rows: formatCount(range.r1 - range.r0 + 1),
									cols: formatCount(range.c1 - range.c0 + 1),
								})
							: selectedRows.length > 0
								? t("files.preview.table.selectedRows", {
										n: formatCount(selectedRows.length),
									})
								: filtering
									? t("files.preview.table.matches", {
											shown: formatCount(order.length),
											total: formatCount(total),
										})
									: t("files.preview.table.total", { n: formatCount(total) })}
				</span>
				{selectedRows.length > 0 ? (
					<span className="flex flex-wrap items-center gap-1">
						{coarse && range && (
							<Button
								size="sm"
								variant="ghost"
								aria-pressed={extending}
								className={extending ? "bg-active" : ""}
								onClick={() => setExtending(!extending)}
							>
								{t(
									extending
										? "files.preview.table.extending"
										: "files.preview.table.extend",
								)}
							</Button>
						)}
						<Button size="sm" variant="ghost" onClick={clear}>
							{t("common.clear")}
						</Button>
						<Button size="sm" icon="copy" onClick={copy}>
							{t("files.preview.table.copySelection")}
						</Button>
						{threadId && (
							<Button
								size="sm"
								variant="primary"
								icon="quote"
								onClick={() => quote(threadId)}
							>
								{t("files.preview.table.quoteRows")}
							</Button>
						)}
					</span>
				) : (
					<span className="text-faint">{t("files.preview.table.rowHint")}</span>
				)}
			</div>
		</div>
	);
}
