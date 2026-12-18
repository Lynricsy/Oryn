/**
 * 对话与文档查看器共用的 Markdown 清洗白名单（rehype-sanitize）：GitHub 的缺省集合，加上富块、行内标签、`<mark>`、
 * 数学公式与代码块标题写的标记属性。内嵌与引用（M51）在 Markdown.tsx 里另行放宽。
 */
import { defaultSchema } from "rehype-sanitize";

/** 富块（`lib/markdown/syntax.ts`）写的标记属性：只放行固定的名字，值由组件按词汇解读。 */
export const DIRECTIVE_DIV = [
	"dataDirective",
	"dataKind",
	"dataLabel",
	"dataUnclosed",
	"dataDirTitle",
];

export const markdownSchema = {
	...defaultSchema,
	// `<mark>`（行内 `<mark>…</mark>`，见 `lib/markdown/tidy.ts`）；`<kbd>` 默认已放行
	tagNames: [...(defaultSchema.tagNames ?? []), "mark"],
	attributes: {
		...defaultSchema.attributes,
		code: [
			["className", /^language-./, "math-inline", "math-display"],
			// info string 语言之后的部分（`lib/markdown/tidy.ts`），代码块标题用
			"dataMeta",
		],
		span: [
			...(defaultSchema.attributes?.span ?? []),
			["className", "math-inline", "math-display"],
			// 名字提及（`mentions.ts`）；只在调用方给的名字表里命中才换成芯片
			"dataMention",
			"dataTag",
			"dataStat",
			"dataNode",
		],
		div: [
			...(defaultSchema.attributes?.div ?? []),
			["className", "math-display"],
			...DIRECTIVE_DIV,
		],
		ul: [
			...(defaultSchema.attributes?.ul ?? []),
			"dataSteps",
			"dataStats",
			"dataTree",
		],
		ol: [
			...(defaultSchema.attributes?.ol ?? []),
			"dataSteps",
			"dataStats",
			"dataTree",
		],
		li: [
			...(defaultSchema.attributes?.li ?? []),
			"dataStatus",
			"dataN",
			"dataDir",
		],
	},
};

/** 正文里有 `$…$`、`$$…$$`、`\(`、`\[` 之类数学公式时为真（决定是否加载 KaTeX）。 */
export const MATH_RE =
	/\$\$[\s\S]+?\$\$|\\\(|\\\[|(?:^|[^\\$\w])\$[^\s$][^$\n]*?[^\s\\$]\$(?!\w)/;
