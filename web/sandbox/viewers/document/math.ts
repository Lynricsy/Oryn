// 文档查看器的数学公式插件（构建成 dist/sandbox/viewers/document-math.js）：正文里有 `$…$` 时查看器才从帧根加载它，
// 免得没有公式的文档也下载 KaTeX。KaTeX 的样式与字体在 `_oryn/viewer/katex/`，由查看器按需插入 `<link>`。
import rehypeKatex from "rehype-katex";
import remarkMath from "remark-math";

export const remark = [remarkMath];
export const rehype = [rehypeKatex];
