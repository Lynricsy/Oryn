/**
 * JSONL（每行一条 JSON）的读取：先只切行、记下每条记录的行号与位置，内容到显示或筛选时才解析，不把整份文件的对象留在内存里。
 * 空行不算记录；解析失败的行仍是一条记录，由界面标红。换行的认法与源码编辑器一致（CRLF / LF / CR），行号才对得上。
 */

/** 最多载入的记录数。 */
export const MAX_JSONL_RECORDS = 100_000;

export interface JsonlDoc {
	text: string;
	/** 第 i 条记录的行号（从 1 开始）与它在 `text` 里的起止位置（不含换行） */
	lines: number[];
	starts: number[];
	ends: number[];
	/** 后面还有没载入的内容 */
	truncated: boolean;
	/** 载入到第几行（含空行） */
	loadedLines: number;
}

/** `partial`：`text` 只是文件的开头，末尾没有换行收尾的那一行是残缺的，不载入。 */
export function splitJsonl(
	text: string,
	maxRecords = MAX_JSONL_RECORDS,
	partial = false,
): JsonlDoc {
	const doc: JsonlDoc = {
		text,
		lines: [],
		starts: [],
		ends: [],
		truncated: partial,
		loadedLines: 0,
	};
	let at = text.charCodeAt(0) === 0xfeff ? 1 : 0;
	let cr = text.indexOf("\r", at);
	let lf = text.indexOf("\n", at);
	while (at < text.length) {
		if (cr !== -1 && cr < at) cr = text.indexOf("\r", at);
		if (lf !== -1 && lf < at) lf = text.indexOf("\n", at);
		const brk = cr === -1 ? lf : lf === -1 ? cr : Math.min(cr, lf);
		if (brk === -1 && partial) break;
		const end = brk === -1 ? text.length : brk;
		const blank = text.slice(at, end).trim() === "";
		if (!blank && doc.lines.length === maxRecords) {
			doc.truncated = true;
			break;
		}
		doc.loadedLines++;
		if (!blank) {
			doc.lines.push(doc.loadedLines);
			doc.starts.push(at);
			doc.ends.push(end);
		}
		if (brk === -1) break;
		at = text.startsWith("\r\n", brk) ? brk + 2 : brk + 1;
	}
	return doc;
}

/** 第 i 条记录的原文。 */
export function recordText(doc: JsonlDoc, i: number): string {
	return doc.text.slice(doc.starts[i], doc.ends[i]);
}

/** 超出安全范围的整数按原文保留为 BigInt（浏览器支持 `context.source` 时），否则长 id 的末几位会被改掉。 */
function keepBigInt(
	_key: string,
	value: unknown,
	context?: { source?: string },
): unknown {
	return typeof value === "number" &&
		!Number.isSafeInteger(value) &&
		context?.source !== undefined &&
		/^-?\d+$/.test(context.source)
		? BigInt(context.source)
		: value;
}

export type ParsedRecord =
	| { ok: true; value: unknown }
	| { ok: false; reason: string };

export function parseRecord(text: string): ParsedRecord {
	try {
		return {
			ok: true,
			value: /\d{16}/.test(text)
				? JSON.parse(text, keepBigInt)
				: JSON.parse(text),
		};
	} catch (e) {
		return { ok: false, reason: e instanceof Error ? e.message : String(e) };
	}
}

export function isContainer(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null;
}

/**
 * 字段路径（`user.id`、`messages.0.role`）对应的值是否有一个满足 `test`。
 * 键名本身可以含点：`{"a.b":1}` 与 `{"a":{"b":1}}` 都能用 `a.b` 找到。
 */
export function someAtPath(
	value: unknown,
	path: string,
	test: (v: unknown) => boolean,
): boolean {
	if (!isContainer(value)) return false;
	if (Object.hasOwn(value, path) && test(value[path])) return true;
	for (
		let dot = path.indexOf(".");
		dot !== -1;
		dot = path.indexOf(".", dot + 1)
	) {
		const key = path.slice(0, dot);
		if (
			Object.hasOwn(value, key) &&
			someAtPath(value[key], path.slice(dot + 1), test)
		)
			return true;
	}
	return false;
}

/**
 * 筛选框里的文字 → 等值判断。直接写的文字同时匹配字符串与数字、布尔、null（`1` 匹配 `"1"` 和 `1`）；
 * 写成带引号的 JSON 字符串（`"1"`、`""`）则只匹配字符串。对象与数组不参与比较。
 */
export function equalsText(text: string): (v: unknown) => boolean {
	const s = text.trim();
	if (s.length > 1 && s.startsWith('"') && s.endsWith('"')) {
		const quoted = parseRecord(s);
		if (quoted.ok) return (v) => v === quoted.value;
	}
	const n = s === "" ? Number.NaN : Number(s);
	return (v) =>
		typeof v === "string"
			? v === text
			: !isContainer(v) && (v === n || String(v) === s);
}

/**
 * 由树里的值得出筛选文字。字符串只匹配同样的字符串：会被认成别的意思的写成带引号的形式；
 * 数字、布尔与 null 按直接写的规则，也匹配写成字符串的同一个值（`1` 与 `"1"`）。
 */
export function textFor(value: unknown): string {
	if (typeof value !== "string") return String(value);
	const ambiguous =
		value.trim() !== value ||
		value === "" ||
		value.startsWith('"') ||
		// 控制字符（含换行）写不进单行输入框
		/\p{Cc}/u.test(value) ||
		!Number.isNaN(Number(value)) ||
		value === "true" ||
		value === "false" ||
		value === "null";
	return ambiguous ? JSON.stringify(value) : value;
}

/** 供选择的字段：最多收集这么多个、这么深。 */
const MAX_FIELDS = 300;
const MAX_FIELD_DEPTH = 3;

/** 把 `value` 里各级对象的字段路径加进 `into`（不进入数组）。 */
export function collectFields(
	value: unknown,
	into: Set<string>,
	prefix = "",
	depth = 1,
): void {
	if (!isContainer(value) || Array.isArray(value)) return;
	for (const key of Object.keys(value)) {
		if (into.size >= MAX_FIELDS) return;
		const child = value[key];
		into.add(prefix + key);
		if (depth < MAX_FIELD_DEPTH)
			collectFields(child, into, `${prefix}${key}.`, depth + 1);
	}
}

/** 每段连续占用主线程的时长上限（ms）。 */
const SLICE_MS = 8;

/**
 * 依次解析每条记录并交给 `visit`；每 `SLICE_MS` 让出一次主线程，让出前调用 `onSlice(已处理数)`。
 * 返回是否处理完：`signal` 中止后停在下一次让出处，返回 false。
 */
export async function scanRecords(
	doc: JsonlDoc,
	visit: (i: number, record: ParsedRecord) => void,
	signal: AbortSignal,
	onSlice?: (done: number) => void,
): Promise<boolean> {
	let started = performance.now();
	for (let i = 0; i < doc.lines.length; i++) {
		if (performance.now() - started > SLICE_MS) {
			onSlice?.(i);
			await new Promise((resolve) => setTimeout(resolve));
			if (signal.aborted) return false;
			started = performance.now();
		}
		visit(i, parseRecord(recordText(doc, i)));
	}
	return !signal.aborted;
}

/** 树里的一行：一个字段（或数组元素）。 */
export interface TreeNode {
	/** 记录内唯一的位置：各级键名的 JSON 数组 */
	id: string;
	/** 字段路径，与 `someAtPath` 的写法一致 */
	path: string;
	key: string;
	depth: number;
	value: unknown;
}

/** 把一条记录按当前展开的节点摊平成行；`isOpen` 只对对象与数组询问。 */
export function flattenTree(
	value: unknown,
	isOpen: (id: string) => boolean,
): TreeNode[] {
	const out: TreeNode[] = [];
	const walk = (v: Record<string, unknown>, keys: string[], path: string) => {
		for (const key of Object.keys(v)) {
			const child = v[key];
			const at = [...keys, key];
			const node: TreeNode = {
				id: JSON.stringify(at),
				path: path === "" ? key : `${path}.${key}`,
				key,
				depth: at.length,
				value: child,
			};
			out.push(node);
			if (isContainer(child) && isOpen(node.id)) walk(child, at, node.path);
		}
	};
	if (isContainer(value)) walk(value, [], "");
	return out;
}
