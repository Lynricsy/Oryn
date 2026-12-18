/**
 * Markdown 部件（富块、代码块、标题锚点、脚注）的文案：应用经 i18next 给出（`app-text.ts`），沙箱里的文档查看器给自己的
 * 文案表（查看器不打包应用的 i18n）。部件只从这里取文案，不直接 import 应用模块。
 */
import { createContext, useContext } from "react";

export interface MarkdownText {
	/** 告示与折叠的缺省标题（`note`、`details` 等）；不认识的名字原样返回。 */
	directive(name: string): string;
	/** 第 n 个没写标题的标签页。 */
	tab(n: number): string;
	/** 行内标签 `[INFERENCE]` 的文字与悬停说明。 */
	tag(name: string): string;
	tagHint: string;
	expandCode(lines: number): string;
	collapseCode: string;
	anchor: string;
	/** 脚注区的标题（读屏）与返回正文链接的说明。 */
	footnotes: string;
	footnoteBack: string;
}

const MarkdownTextContext = createContext<MarkdownText | null>(null);

export const MarkdownTextProvider = MarkdownTextContext.Provider;

export function useMarkdownText(): MarkdownText {
	const text = useContext(MarkdownTextContext);
	if (!text) throw new Error("Markdown 部件缺少 MarkdownTextProvider");
	return text;
}
