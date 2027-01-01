import { type Plugin, parseAst } from "vite";

/**
 * 正则的向后断言 `(?<=…)` / `(?<!…)` 到 Safari 16.4 才认，最低支持的是 iOS 15（docs/plan-m52.md）：写成字面量时整个文件
 * 解析不了，在运行时拼出来时跑到那一句就抛错，首屏上出现一处页面就打不开。构建工具不会改写它。
 *
 * 查的是打包结果：留在产物里的每个模块，源码与第三方包都算，报错指到具体文件。原样复制的第三方成品
 * （`pdfjs/`、`office/`、`sandbox/lib/`）与 `public/` 不经过打包，不在此列。
 */
const LOOKBEHIND = /\(\?<[=!]/;

/** 只在运行时拼、并且认不得时有退路或只影响自己那个功能的；字面量不在放行之列。 */
const RUNTIME_OK = [
	// 构造失败时退回不带断言的写法
	/\/node_modules\/(?:yaml|marked)\//,
	// 只在导出 Word、画 elk 布局的 mermaid 图时用到
	/\/node_modules\/(?:docx|elkjs|mermaid)\//,
	// 单独一块，取不成时命令没有颜色
	/\/src\/lib\/shell-grammar\.ts$/,
];

/** 代码里的向后断言（注释不算）：字面量，或写在字符串里、运行时才拼成正则的。 */
export function findLookbehind(code: string): "literal" | "string" | null {
	if (!LOOKBEHIND.test(code)) return null;
	let found: "string" | null = null;
	const stack: unknown[] = [parseAst(code)];
	while (stack.length > 0) {
		const node = stack.pop();
		if (typeof node !== "object" || node === null) continue;
		if ("regex" in node) {
			const { pattern } = node.regex as { pattern: string };
			if (LOOKBEHIND.test(pattern)) return "literal";
		} else if ("type" in node) {
			const text =
				node.type === "Literal" && "value" in node
					? node.value
					: node.type === "TemplateElement" && "value" in node
						? (node.value as { raw: string }).raw
						: null;
			if (typeof text === "string" && LOOKBEHIND.test(text)) found = "string";
		}
		stack.push(...Object.values(node));
	}
	return found;
}

export function rejectLookbehind(): Plugin {
	return {
		name: "oryn-reject-lookbehind",
		apply: "build",
		generateBundle(_, bundle) {
			const bad = new Set<string>();
			for (const chunk of Object.values(bundle)) {
				if (chunk.type !== "chunk") continue;
				for (const [id, { code }] of Object.entries(chunk.modules)) {
					const found = code && findLookbehind(code);
					if (!found) continue;
					if (found === "string" && RUNTIME_OK.some((re) => re.test(id)))
						continue;
					bad.add(`  ${id}（打进 ${chunk.fileName}）`);
				}
			}
			if (bad.size > 0)
				this.error(
					`正则用了向后断言 (?<=…) / (?<!…)，iOS 16.4 以前不认，页面会打不开：\n${[...bad].join("\n")}\n改法见 src/lib/not-after.ts。`,
				);
		},
	};
}
