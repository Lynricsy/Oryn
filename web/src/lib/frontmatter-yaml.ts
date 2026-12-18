/**
 * 编辑用的 frontmatter（完整 YAML，`yaml` 包）：设置页的 frontmatter 表单读写文件。展示用的小解析器在 `frontmatter.ts`，
 * 两者认同一种开头与闭合行（`splitBlock`）。
 */
import { isMap, parseDocument, stringify } from "yaml";
import { splitBlock } from "./frontmatter";

export interface ParsedFrontmatter {
	/** frontmatter 映射（完整 YAML 语义：数字、布尔、嵌套结构都按 YAML 取值）；没有 frontmatter 时为空对象。 */
	data: Record<string, unknown>;
	/** frontmatter 之后的正文（去掉开头空行）；出错时为整份原文，调用方可回落到原文编辑。 */
	body: string;
	/** frontmatter 存在但无法解析时的原因。 */
	error?: string;
}

/** 解析编辑用的 frontmatter；首行不是 `---` 时整份文本都是正文。 */
export function parseFrontmatter(text: string): ParsedFrontmatter {
	const split = splitBlock(text);
	if (split.kind === "none") return { data: {}, body: split.src };
	if (split.kind === "unclosed") {
		return { data: {}, body: split.src, error: "frontmatter 缺少闭合的 ---" };
	}
	const doc = parseDocument(split.block);
	const err = doc.errors[0];
	if (err) return { data: {}, body: split.src, error: err.message };
	if (doc.contents === null) return { data: {}, body: split.body };
	if (!isMap(doc.contents)) {
		return { data: {}, body: split.src, error: "frontmatter 不是键值映射" };
	}
	return { data: doc.toJS() as Record<string, unknown>, body: split.body };
}

/**
 * 生成 `---\n<yaml>---\n\n<正文>`；值为 undefined 的键略去，没有字段时只输出正文。
 * 与 `parseFrontmatter` 往返一致（正文不以空行开头时）。长字符串不折行（`lineWidth: 0`）。
 */
export function stringifyFrontmatter(
	data: Record<string, unknown>,
	body: string,
): string {
	const fields = Object.fromEntries(
		Object.entries(data).filter(([, v]) => v !== undefined),
	);
	if (Object.keys(fields).length === 0) return body;
	const head = `---\n${stringify(fields, { lineWidth: 0 })}---\n`;
	return body === "" ? head : `${head}\n${body}`;
}
