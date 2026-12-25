/**
 * JSONL 浏览：每条记录一行，展开成树；按字段等值筛选；底部操作条对当前记录复制原文、跳到原文所在行。
 * 解析失败的行保留并标红，筛选时单独计数，可点开只看这些行。
 * 记录和展开后的字段都摊平成一个虚拟列表；解析分段进行（`scanRecords`），筛选、收集字段时不占住主线程。
 * 键盘（树）：↑ ↓ 移动，→ 展开，← 收起或回到上级，Enter / 空格切换，Home / End 到首尾。
 */
import { useVirtualizer } from "@tanstack/react-virtual";
import {
	type KeyboardEvent,
	type ReactNode,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { copyToClipboard } from "../../../lib/clipboard";
import { formatCount } from "../../../lib/format";
import {
	collectFields,
	equalsText,
	flattenTree,
	isContainer,
	type JsonlDoc,
	MAX_JSONL_RECORDS,
	type ParsedRecord,
	parseRecord,
	recordText,
	scanRecords,
	someAtPath,
	splitJsonl,
	type TreeNode,
	textFor,
} from "../../../lib/jsonl";
import { TEXT_SCALE, useTheme } from "../../../state/theme";
import { Icon } from "../../ui/icons";
import { Button, EmptyState, TextInput, tabClass } from "../../ui/primitives";
import { PreviewNote } from "./PreviewNote";

/** 标准文字大小下一行的高度（px），按文字大小缩放。 */
const ROW_H = 26;
/** 记录行显示的原文长度；更长的由 CSS 截断也看不到，不必放进 DOM。 */
const SUMMARY_CHARS = 400;
/** 字符串收起时显示的长度，与展开后的上限（更长的到源码里看）。 */
const SHORT_CHARS = 300;
const LONG_CHARS = 50_000;
/** 筛选、收集字段期间更新界面的间隔（ms）。 */
const REPORT_MS = 100;

type Item =
	| { id: string; rec: number; kind: "record" }
	| { id: string; rec: number; kind: "invalid"; reason: string }
	| { id: string; rec: number; kind: "node"; node: TreeNode };

/** 全文件的字段名与解析失败的记录；`done` 之前只覆盖了前一部分。 */
interface Index {
	doc: JsonlDoc;
	fields: string[];
	invalid: number[];
	done: boolean;
}

function useIndex(doc: JsonlDoc): Index {
	const [index, setIndex] = useState<Index | null>(null);
	useEffect(() => {
		const ctl = new AbortController();
		const fields = new Set<string>();
		const invalid: number[] = [];
		void scanRecords(
			doc,
			(i, r) => {
				if (r.ok) collectFields(r.value, fields);
				else invalid.push(i);
			},
			ctl.signal,
		).then(
			(done) =>
				done && setIndex({ doc, fields: [...fields].sort(), invalid, done }),
		);
		return () => ctl.abort();
	}, [doc]);
	return index?.doc === doc
		? index
		: { doc, fields: [], invalid: [], done: false };
}

interface Matches {
	doc: JsonlDoc;
	field: string;
	value: string;
	records: number[];
	/** 已检查的记录数 */
	scanned: number;
}

/** 按字段等值筛选；`field` 为空时不筛选（null）。边查边给出已找到的记录。 */
function useMatches(
	doc: JsonlDoc,
	field: string,
	value: string,
): Matches | null {
	const [matches, setMatches] = useState<Matches | null>(null);
	useEffect(() => {
		if (field === "") return;
		const ctl = new AbortController();
		const test = equalsText(value);
		const records: number[] = [];
		const report = (scanned: number) =>
			setMatches({ doc, field, value, records: [...records], scanned });
		let reported = performance.now();
		void scanRecords(
			doc,
			(i, r) => {
				if (r.ok && someAtPath(r.value, field, test)) records.push(i);
			},
			ctl.signal,
			(scanned) => {
				if (ctl.signal.aborted || performance.now() - reported < REPORT_MS)
					return;
				reported = performance.now();
				report(scanned);
			},
		).then((done) => done && report(doc.lines.length));
		return () => ctl.abort();
	}, [doc, field, value]);
	if (field === "") return null;
	return matches?.doc === doc &&
		matches.field === field &&
		matches.value === value
		? matches
		: { doc, field, value, records: [], scanned: 0 };
}

function ScalarValue({
	value,
	open,
}: {
	value: unknown;
	open: boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (typeof value !== "string")
		return (
			<span className={value === null ? "text-faint italic" : "text-accent"}>
				{String(value)}
			</span>
		);
	const limit = open ? LONG_CHARS : SHORT_CHARS;
	const rest = value.length - limit;
	return (
		<span className="whitespace-pre-wrap text-fg [overflow-wrap:anywhere]">
			"{rest > 0 ? value.slice(0, limit) : value}"
			{rest > 0 && (
				<span className="text-faint">
					{t(
						open ? "files.preview.jsonl.clipped" : "files.preview.jsonl.more",
						{ n: formatCount(rest) },
					)}
				</span>
			)}
		</span>
	);
}

/** 可以展开的节点：非空的对象与数组，以及长字符串。 */
function expandable(value: unknown): boolean {
	return isContainer(value)
		? Object.keys(value).length > 0
		: typeof value === "string" && value.length > SHORT_CHARS;
}

export default function JsonlPreview({
	text,
	partial = false,
	onJumpToLine,
}: {
	text: string;
	/** `text` 只是文件的开头（文件超过预览上限） */
	partial?: boolean;
	/** 切到源码并选中这一行 */
	onJumpToLine: (line: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const doc = useMemo(
		() => splitJsonl(text, MAX_JSONL_RECORDS, partial),
		[text, partial],
	);
	const [field, setField] = useState("");
	const [value, setValue] = useState("");
	const [wantInvalid, setOnlyInvalid] = useState(false);
	/** 展开的记录与节点（`Item.id`），和光标一起绑在当时的内容上 */
	const [state, setState] = useState<{
		doc: JsonlDoc;
		open: ReadonlySet<string>;
		cursor: string | null;
	}>({ doc, open: new Set(), cursor: null });
	const { open, cursor } =
		state.doc === doc ? state : { open: new Set<string>(), cursor: null };
	const index = useIndex(doc);
	// 内容变了（如丢弃草稿）之后可能不再有无效行，此时照常显示全部
	const onlyInvalid = wantInvalid && index.invalid.length > 0;
	const path = field.trim();
	// 只填了字段还不算筛选；要找空字符串写 ""
	const matches = useMatches(doc, value === "" ? "" : path, value);
	const shown = onlyInvalid ? index.invalid : (matches?.records ?? null);
	const count = shown ? shown.length : doc.lines.length;
	// 复制结果只对当时的光标与筛选有效
	// biome-ignore lint/correctness/useExhaustiveDependencies: 这些变化正是换一个标记的时机
	const copyScope = useMemo(() => ({}), [state, shown]);
	const [copied, setCopied] = useState<{ of: object; ok: boolean } | null>(
		null,
	);
	const copyResult = copied?.of === copyScope ? copied : null;

	// 展开过的记录解析一次即可
	const parsed = useMemo(() => {
		const cache = new Map<number, ParsedRecord>();
		return (rec: number): ParsedRecord => {
			let r = cache.get(rec);
			if (!r) {
				r = parseRecord(recordText(doc, rec));
				cache.set(rec, r);
			}
			return r;
		};
	}, [doc]);
	const items = useMemo(() => {
		const out: Item[] = [];
		for (let k = 0; k < count; k++) {
			const rec = shown ? (shown[k] ?? 0) : k;
			const id = String(rec);
			out.push({ id, rec, kind: "record" });
			if (!open.has(id)) continue;
			const r = parsed(rec);
			if (!r.ok) {
				out.push({ id: `${id}!`, rec, kind: "invalid", reason: r.reason });
				continue;
			}
			// 记录本身不是对象或数组：当成一个没有键名的值
			const nodes = isContainer(r.value)
				? flattenTree(r.value, (n) => open.has(id + n))
				: [{ id: "[]", path: "", key: "", depth: 1, value: r.value }];
			for (const node of nodes)
				out.push({ id: id + node.id, rec, kind: "node", node });
		}
		return out;
	}, [count, shown, open, parsed]);

	const scrollRef = useRef<HTMLDivElement>(null);
	const scale = useTheme((s) => TEXT_SCALE[s.textScale]);
	const rowH = ROW_H * scale;
	const rowV = useVirtualizer({
		count: items.length,
		getScrollElement: () => scrollRef.current,
		estimateSize: () => rowH,
		getItemKey: (i) => items[i]?.id ?? i,
		overscan: 12,
	});
	// biome-ignore lint/correctness/useExhaustiveDependencies: 行高变了才需要让虚拟列表丢掉缓存的尺寸
	useEffect(() => rowV.measure(), [rowH]);

	const treeId = useId();
	const fieldsId = useId();
	// 只在需要时查找：光标可能在筛掉的记录上，此时视为没有
	const at = useMemo(
		() => (cursor === null ? -1 : items.findIndex((i) => i.id === cursor)),
		[items, cursor],
	);
	const current = items[at];

	const toggle = (item: Item, want = !open.has(item.id)) => {
		const next = new Set(open);
		if (want) next.add(item.id);
		else next.delete(item.id);
		setState({ doc, open: next, cursor: item.id });
	};
	const canOpen = (item: Item) =>
		item.kind === "record" ||
		(item.kind === "node" && expandable(item.node.value));
	const moveTo = (i: number) => {
		const next = items[Math.min(Math.max(i, 0), items.length - 1)];
		if (!next) return;
		setState({ doc, open, cursor: next.id });
		rowV.scrollToIndex(items.indexOf(next));
	};
	const onKeyDown = (e: KeyboardEvent) => {
		if (e.altKey || e.ctrlKey || e.metaKey) return;
		switch (e.key) {
			case "ArrowDown":
				moveTo(at + 1);
				break;
			case "ArrowUp":
				moveTo(at - 1);
				break;
			case "Home":
				moveTo(0);
				break;
			case "End":
				moveTo(items.length - 1);
				break;
			case "ArrowRight":
				if (!current) return;
				if (canOpen(current) && !open.has(current.id)) toggle(current, true);
				else if (current.kind === "record") moveTo(at + 1);
				break;
			case "ArrowLeft": {
				if (!current) return;
				if (open.has(current.id)) {
					toggle(current, false);
					break;
				}
				if (current.kind === "record") break;
				const depth = current.kind === "node" ? current.node.depth : 1;
				let up = at - 1;
				for (; up >= 0; up--) {
					const p = items[up];
					if (p?.kind !== "node" || p.node.depth < depth) break;
				}
				moveTo(up);
				break;
			}
			case "Enter":
			case " ":
				if (!current || !canOpen(current)) return;
				toggle(current);
				break;
			default:
				return;
		}
		e.preventDefault();
		e.stopPropagation();
	};

	const leaf =
		current?.kind === "node" &&
		current.node.path !== "" &&
		!isContainer(current.node.value)
			? current.node
			: null;
	const total = doc.lines.length;
	const n = formatCount(doc.loadedLines);
	const numW = Math.max(3, String(doc.loadedLines).length);
	const invalidCount = formatCount(index.invalid.length);
	return (
		<div className="@container flex h-full min-h-0 flex-col">
			{doc.truncated && (
				<PreviewNote>
					{matches
						? t("files.preview.jsonl.filteredPartial", { n })
						: t("files.preview.jsonl.partial", { n })}
				</PreviewNote>
			)}
			<div className="flex shrink-0 flex-wrap items-center gap-1.5 border-border border-b px-2 py-1.5">
				<TextInput
					className="h-7 w-auto! min-w-28 flex-1 py-0! font-mono text-xs!"
					aria-label={t("files.preview.jsonl.field")}
					placeholder={t("files.preview.jsonl.fieldPlaceholder")}
					list={fieldsId}
					autoComplete="off"
					autoCapitalize="off"
					spellCheck={false}
					value={field}
					onChange={(e) => {
						setField(e.target.value);
						setOnlyInvalid(false);
					}}
				/>
				<datalist id={fieldsId}>
					{index.fields.map((f) => (
						<option key={f} value={f} />
					))}
				</datalist>
				<span aria-hidden className="text-faint text-xs">
					=
				</span>
				<TextInput
					type="search"
					className="h-7 w-auto! min-w-28 flex-1 py-0! font-mono text-xs!"
					aria-label={t("files.preview.jsonl.value")}
					placeholder={t("files.preview.jsonl.valuePlaceholder")}
					autoCapitalize="off"
					spellCheck={false}
					value={value}
					onChange={(e) => {
						setValue(e.target.value);
						setOnlyInvalid(false);
					}}
				/>
				{index.invalid.length > 0 && (
					<button
						type="button"
						aria-pressed={onlyInvalid}
						title={t("files.preview.jsonl.onlyInvalid")}
						className={`${tabClass(onlyInvalid)} text-err! ${onlyInvalid ? "bg-hover" : ""}`}
						onClick={() => setOnlyInvalid(!onlyInvalid)}
					>
						<Icon name="alert" size={12} />
						{matches && !onlyInvalid
							? t("files.preview.jsonl.invalidSkipped", { n: invalidCount })
							: t("files.preview.jsonl.invalid", { n: invalidCount })}
					</button>
				)}
			</div>
			{items.length === 0 ? (
				<div className="min-h-0 flex-1">
					{total === 0 ? (
						<EmptyState
							icon="fileCode"
							title={t(
								doc.truncated
									? "files.preview.table.noCompleteRow"
									: "files.preview.jsonl.empty",
							)}
						/>
					) : matches && matches.scanned < total ? (
						<p className="p-3 text-faint text-sm">
							{t("files.preview.jsonl.scanning", {
								percent: Math.floor((matches.scanned / total) * 100),
							})}
						</p>
					) : (
						<EmptyState
							icon="search"
							title={t("files.preview.jsonl.noMatches")}
						/>
					)}
				</div>
			) : (
				<div
					ref={scrollRef}
					role="tree"
					tabIndex={0}
					aria-label={t("files.preview.jsonl.tree")}
					aria-activedescendant={current && `${treeId}-${current.id}`}
					onKeyDown={onKeyDown}
					onFocus={() => {
						if (!current) setState({ doc, open, cursor: items[0]?.id ?? null });
					}}
					className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden font-mono text-xs focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:-outline-offset-2"
				>
					<div className="relative" style={{ height: rowV.getTotalSize() }}>
						{rowV.getVirtualItems().map((v) => {
							const item = items[v.index];
							if (!item) return null;
							const isOpen = open.has(item.id);
							return (
								// biome-ignore lint/a11y/useKeyWithClickEvents: 键盘操作由外层的树统一处理（aria-activedescendant）
								// biome-ignore lint/a11y/useFocusableInteractive: 焦点始终在外层的树上，行滚出视野卸载时不会丢焦点
								<div
									key={v.key}
									ref={rowV.measureElement}
									data-index={v.index}
									id={`${treeId}-${item.id}`}
									role="treeitem"
									aria-level={
										item.kind === "node"
											? item.node.depth + 1
											: item.kind === "invalid"
												? 2
												: 1
									}
									aria-expanded={canOpen(item) ? isOpen : undefined}
									aria-selected={item.id === cursor}
									className={`absolute top-0 left-0 w-full ${item.id === cursor ? "bg-accent/12" : canOpen(item) ? "hover:bg-hover" : ""}`}
									style={{ transform: `translateY(${v.start}px)` }}
									onClick={() => {
										// 正在拖选文字时不当作点按
										if (window.getSelection()?.isCollapsed === false) return;
										if (canOpen(item)) toggle(item);
										else setState({ doc, open, cursor: item.id });
									}}
								>
									{item.kind === "record" ? (
										<RecordRow
											text={recordText(doc, item.rec)}
											line={doc.lines[item.rec] ?? 0}
											numW={numW}
											open={isOpen}
										/>
									) : item.kind === "invalid" ? (
										<InvalidBody
											text={recordText(doc, item.rec)}
											reason={item.reason}
										/>
									) : (
										<NodeRow node={item.node} open={isOpen} />
									)}
								</div>
							);
						})}
					</div>
				</div>
			)}
			<div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-border border-t bg-raised px-3 py-1 text-muted text-xs">
				<span className="grow whitespace-nowrap tabular-nums" role="status">
					{copyResult
						? t(
								copyResult.ok
									? "common.copied"
									: "files.preview.table.copyFailed",
							)
						: matches && !onlyInvalid
							? t("files.preview.jsonl.matches", {
									shown: formatCount(count),
									total: formatCount(total),
								}) +
								(matches.scanned < total && items.length > 0
									? ` · ${t("files.preview.jsonl.scanning", {
											percent: Math.floor((matches.scanned / total) * 100),
										})}`
									: "")
							: t("files.preview.jsonl.total", { n: formatCount(count) })}
				</span>
				{current && (
					<span className="flex min-w-0 flex-wrap items-center gap-1">
						{leaf && (
							<Button
								size="sm"
								variant="ghost"
								icon="funnel"
								title={`${leaf.path} = ${textFor(leaf.value).slice(0, SHORT_CHARS)}`}
								onClick={() => {
									setField(leaf.path);
									setValue(textFor(leaf.value));
									setOnlyInvalid(false);
								}}
							>
								{t("files.preview.jsonl.filterBy")}
							</Button>
						)}
						<Button
							size="sm"
							icon="copy"
							onClick={() =>
								void copyToClipboard(recordText(doc, current.rec)).then((ok) =>
									setCopied({ of: copyScope, ok }),
								)
							}
						>
							{t("files.preview.jsonl.copyRecord")}
						</Button>
						<Button
							size="sm"
							icon="code"
							onClick={() => onJumpToLine(doc.lines[current.rec] ?? 1)}
						>
							{t("files.preview.jsonl.jump", {
								n: doc.lines[current.rec] ?? 1,
							})}
						</Button>
					</span>
				)}
			</div>
		</div>
	);
}

function RecordRow({
	text,
	line,
	numW,
	open,
}: {
	text: string;
	line: number;
	/** 行号的位数 */
	numW: number;
	open: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const ok = useMemo(() => parseRecord(text).ok, [text]);
	return (
		<div
			className={`flex cursor-pointer items-center gap-1.5 px-2 leading-[26px] ${ok ? "" : "bg-err/10 text-err"}`}
		>
			<Icon
				name={open ? "chevronDown" : "chevronRight"}
				size={12}
				className="shrink-0 text-faint"
			/>
			<span
				className={`shrink-0 text-right tabular-nums ${ok ? "text-faint" : ""}`}
				style={{ width: `${numW}ch` }}
			>
				{line}
			</span>
			{!ok && (
				<span className="shrink-0 rounded-sm bg-err/15 px-1 font-sans text-2xs">
					{t("files.preview.jsonl.invalidBadge")}
				</span>
			)}
			<span className="min-w-0 flex-1 truncate">
				{text.slice(0, SUMMARY_CHARS)}
			</span>
		</div>
	);
}

function InvalidBody({
	text,
	reason,
}: {
	text: string;
	reason: string;
}): ReactNode {
	const { t } = useTranslation();
	const rest = text.length - LONG_CHARS;
	return (
		<div className="bg-err/10 px-3 py-1.5 text-err leading-relaxed">
			<p className="font-sans [overflow-wrap:anywhere]">
				{t("files.preview.jsonl.invalidReason", { reason })}
			</p>
			<p className="whitespace-pre-wrap [overflow-wrap:anywhere]">
				{text.slice(0, LONG_CHARS)}
				{rest > 0 && t("files.preview.jsonl.clipped", { n: formatCount(rest) })}
			</p>
		</div>
	);
}

function NodeRow({ node, open }: { node: TreeNode; open: boolean }): ReactNode {
	const { t } = useTranslation();
	const { value } = node;
	const can = expandable(value);
	return (
		<div
			className={`flex items-start gap-1 py-[3px] pr-3 leading-5 ${can ? "cursor-pointer" : ""}`}
			// 层级很深时不再继续缩进，窄屏上才留得出内容的位置
			style={{ paddingLeft: 24 + Math.min(node.depth - 1, 8) * 14 }}
		>
			<span className="flex h-5 w-3 shrink-0 items-center text-faint">
				{can && <Icon name={open ? "chevronDown" : "chevronRight"} size={12} />}
			</span>
			{node.key !== "" && (
				<span className="max-w-[45%] shrink-0 text-muted [overflow-wrap:anywhere]">
					{node.key}:
				</span>
			)}
			<span className="min-w-0 flex-1">
				{isContainer(value) ? (
					<span className="text-faint">
						{Array.isArray(value)
							? `[${t("files.preview.jsonl.items", { n: formatCount(value.length) })}]`
							: `{${t("files.preview.jsonl.keys", { n: formatCount(Object.keys(value).length) })}}`}
					</span>
				) : (
					<ScalarValue value={value} open={open} />
				)}
			</span>
		</div>
	);
}
