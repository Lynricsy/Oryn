/**
 * Jupyter Notebook（nbformat 4）的解析，以及「把单元格交给 agent」插入输入框的引用格式。
 * 文件内容不可信：渲染与引用都只依赖 `parseNotebook` 产出的形状。
 */
import i18n from "../../../i18n";
import { quoteFence } from "../../../state/review-drafts";

export type MultiLine = string | string[];

export interface NbOutput {
	output_type: "stream" | "execute_result" | "display_data" | "error";
	name?: string;
	text?: MultiLine;
	data?: Record<string, MultiLine | object>;
	ename?: string;
	evalue?: string;
	traceback?: string[];
	execution_count?: number | null;
}

export interface NbCell {
	cell_type: "markdown" | "code" | "raw";
	source: MultiLine;
	outputs?: NbOutput[];
	execution_count?: number | null;
}

export interface Notebook {
	cells: NbCell[];
	metadata?: {
		kernelspec?: { language?: string; display_name?: string };
		language_info?: { name?: string };
	};
}

export const ANSI = new RegExp(
	`${String.fromCharCode(27)}\\[[0-9;?]*[A-Za-z]`,
	"g",
);

export function joined(v: MultiLine | undefined): string {
	return Array.isArray(v) ? v.join("") : (v ?? "");
}

function isObject(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** 字符串或字符串数组；其它形状（数字、对象、混入非字符串的数组）一律视为缺省。 */
function multiLine(v: unknown): MultiLine | undefined {
	if (typeof v === "string") return v;
	if (Array.isArray(v) && v.every((s) => typeof s === "string")) return v;
	return undefined;
}

function optString(v: unknown): string | undefined {
	return typeof v === "string" ? v : undefined;
}

function optCount(v: unknown): number | null | undefined {
	return typeof v === "number" || v === null ? v : undefined;
}

function parseOutput(v: unknown): NbOutput | undefined {
	if (!isObject(v)) return undefined;
	const type = v.output_type;
	if (
		type !== "stream" &&
		type !== "execute_result" &&
		type !== "display_data" &&
		type !== "error"
	)
		return undefined;
	const traceback = v.traceback;
	return {
		output_type: type,
		name: optString(v.name),
		text: multiLine(v.text),
		data: isObject(v.data)
			? (v.data as Record<string, MultiLine | object>)
			: undefined,
		ename: optString(v.ename),
		evalue: optString(v.evalue),
		traceback:
			Array.isArray(traceback) && traceback.every((s) => typeof s === "string")
				? traceback
				: undefined,
		execution_count: optCount(v.execution_count),
	};
}

/**
 * 解析并规范化 nbformat 4：文件内容不可信，渲染只依赖这里产出的形状。单元不是对象或类型未知时整本判为无效；
 * 字段形状不对的按缺省处理，无法识别的输出丢弃。
 */
export function parseNotebook(text: string): Notebook {
	const raw: unknown = JSON.parse(text);
	if (!isObject(raw) || !Array.isArray(raw.cells))
		throw new Error("not an nbformat 4 notebook");
	const cells = raw.cells.map((c, i): NbCell => {
		if (!isObject(c)) throw new Error(`cell ${i + 1} is not an object`);
		const type = c.cell_type;
		if (type !== "markdown" && type !== "code" && type !== "raw")
			throw new Error(`cell ${i + 1} has an unknown cell_type`);
		return {
			cell_type: type,
			source: multiLine(c.source) ?? "",
			outputs: Array.isArray(c.outputs)
				? c.outputs.flatMap((o) => parseOutput(o) ?? [])
				: undefined,
			execution_count: optCount(c.execution_count),
		};
	});
	const meta = isObject(raw.metadata) ? raw.metadata : {};
	const ks = isObject(meta.kernelspec) ? meta.kernelspec : {};
	const li = isObject(meta.language_info) ? meta.language_info : {};
	return {
		cells,
		metadata: {
			kernelspec: {
				language: optString(ks.language),
				display_name: optString(ks.display_name),
			},
			language_info: { name: optString(li.name) },
		},
	};
}

export const IMAGE_TYPES = [
	"image/png",
	"image/jpeg",
	"image/gif",
	"image/webp",
];

/** 引用里每个单元格的文本输出最多保留的字数。 */
export const MAX_OUTPUT_QUOTE = 2000;

/** 单元格代码的高亮语言（来自内核元数据）。 */
export function notebookLang(nb: Notebook): string {
	return (
		nb.metadata?.kernelspec?.language ??
		nb.metadata?.language_info?.name ??
		"python"
	);
}

/** 错误输出的文本：优先 traceback，没有时用 `ename: evalue`；去掉 ANSI 转义。 */
export function errorText(out: NbOutput): string {
	return (out.traceback?.join("\n") ?? `${out.ename}: ${out.evalue}`).replace(
		ANSI,
		"",
	);
}

/** 超长时留首尾各一半（traceback 的结论在末尾），中间写明省略了多少字；不切开代理对。 */
function clipOutput(text: string): string {
	if (text.length <= MAX_OUTPUT_QUOTE) return text;
	const half = MAX_OUTPUT_QUOTE / 2;
	const head = text.slice(0, half).replace(/[\uD800-\uDBFF]$/, "");
	const tail = text.slice(-half).replace(/^[\uDC00-\uDFFF]/, "");
	return `${head}\n${i18n.t("files.preview.notebook.quote.omitted", {
		n: text.length - head.length - tail.length,
	})}\n${tail}`;
}

/** 一个输出的文字；没有合适的文字时给出它的 MIME，由调用方写成占位。 */
function summarize(out: NbOutput): { text?: string; mimes?: string[] } {
	if (out.output_type === "stream")
		return { text: joined(out.text).replace(ANSI, "") };
	if (out.output_type === "error") return { text: errorText(out) };
	const data = out.data ?? {};
	const images = Object.keys(data).filter((k) => k.startsWith("image/"));
	if (images.length > 0) return { mimes: images.slice(0, 1) };
	for (const type of ["text/plain", "text/markdown", "text/latex"]) {
		const v = multiLine(data[type]);
		if (v !== undefined) return { text: joined(v).replace(ANSI, "") };
	}
	const json = data["application/json"];
	if (json !== undefined) return { text: JSON.stringify(json, null, 2) };
	return { mimes: Object.keys(data) };
}

function fenced(text: string, lang = ""): string {
	const f = quoteFence(text);
	return `${f}${lang}\n${text}\n${f}`;
}

/**
 * 选中单元格的引用：首行是说明与路径，之后每个单元格依次是序号（从 1 开始）与类型、源码、输出摘要。
 * 文本输出按 `MAX_OUTPUT_QUOTE` 截断；图片只写占位，不带数据。
 */
export function formatCellsQuote(
	nb: Notebook,
	path: string,
	indexes: readonly number[],
): string {
	const t = i18n.getFixedT(null, null, "files.preview.notebook.quote");
	// 语言名来自文件：只接受能安全写在围栏后的字符
	const lang = /^[\w+#.-]+$/.exec(notebookLang(nb))?.[0] ?? "";
	const parts = [`${t("explain")}\`${path}\``];
	for (const i of indexes) {
		const cell = nb.cells[i];
		if (!cell) continue;
		const type = cell.cell_type;
		const count =
			typeof cell.execution_count === "number"
				? ` [${cell.execution_count}]`
				: "";
		parts.push(
			`${t("cell", { n: i + 1, type: `${t(`type.${type}`)}${count}` })}\n${fenced(
				joined(cell.source).replace(/\n+$/, ""),
				type === "code" ? lang : type === "markdown" ? "markdown" : "",
			)}`,
		);
		const outs = (cell.outputs ?? []).map(summarize);
		const text = outs
			.flatMap((o) => (o.text ? [o.text.replace(/\n+$/, "")] : []))
			.join("\n");
		if (text) parts.push(`${t("output")}\n${fenced(clipOutput(text))}`);
		const placeholders = outs
			.flatMap((o) => o.mimes ?? [])
			// MIME 是文件里的键名：不合格式的只写「未知类型」
			.map((m) => (/^[\w.+-]+\/[\w.+-]+$/.test(m) ? m : t("unknownType")))
			.map((mime) =>
				t(mime.startsWith("image/") ? "image" : "skipped", { mime }),
			);
		if (placeholders.length > 0) parts.push(placeholders.join("\n"));
	}
	return parts.join("\n\n");
}
