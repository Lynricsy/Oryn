/**
 * 输入框占位与提及 chip 的字形：textarea 只能画文字，所以图标用私有区字形，靠 `--sans` / `--mono` 字体栈里的
 * 两套图标字体画出来——Nerd Font（Symbols Nerd Font Mono，种类图标）与 Lobe Icons Font（U+F4000 起，AI 厂商 logo）。
 * 私有区字符用户几乎不会手打，所以「字形开头」就能可靠地认出一个占位；具体映射到哪个值由输入区的占位表决定。
 */
import { type Brand, modelBrand } from "./model-brand";

/** 种类图标（Nerd Font 码位）。 */
export const GLYPH = {
	/** 折叠的长文本粘贴（fa-paste） */
	paste: "\uF0EA",
	/** 密钥（fa-key） */
	secret: "\uF084",
	/** 图片附件（fa-image） */
	image: "\uF03E",
	/** 文件附件（fa-paperclip） */
	file: "\uF0C6",
	/** 提及：文件（fa-file） */
	mentionFile: "\uF15B",
	/** 提及：目录（fa-folder） */
	folder: "\uF07B",
	/** 提及：认不出厂商的模型（oct-cpu） */
	model: "\uF4BC",
	/** 提及：子 agent（md-robot） */
	agent: "\u{F06A9}",
	/** 提及：会话（fa-history） */
	session: "\uF1DA",
	/** 提及：git 分支（oct-git-branch） */
	branch: "\uF418",
	/** 提及：git 提交（oct-git-commit） */
	commit: "\uF417",
	/** 提及：git 标签（oct-tag） */
	tag: "\uF412",
	/** 提及：改动（oct-diff） */
	diff: "\uF440",
	/** 提及：PR（oct-git-pull-request） */
	pr: "\uF407",
	/** 提及：issue（oct-issue-opened） */
	issue: "\uF41B",
	/** 提及：MCP（Lobe Icons 的 mcp） */
	mcp: "\u{F40B1}",
	/** 提及：SSH 主机（fa-server） */
	ssh: "\uF233",
} as const;

export type GlyphKind = keyof typeof GLYPH;

/** 厂商品牌 → Lobe Icons Font 码位（码位取自 lobe-icons.css；认不出的品牌没有条目）。 */
const BRAND_GLYPH: Record<Brand, string> = {
	anthropic: "\u{F4036}", // claude
	openai: "\u{F40D0}",
	gemini: "\u{F406B}",
	xai: "\u{F4079}", // grok
	deepseek: "\u{F4055}",
	qwen: "\u{F40E8}",
	moonshot: "\u{F4092}", // kimi
	zhipu: "\u{F4134}",
	mistral: "\u{F40BB}",
	meta: "\u{F40B5}",
	minimax: "\u{F40BA}",
	cohere: "\u{F4041}",
	aws: "\u{F40C9}", // nova
	doubao: "\u{F405B}",
	wenxin: "\u{F4121}",
	hunyuan: "\u{F4083}",
	stepfun: "\u{F4103}",
	zeroone: "\u{F4133}",
	microsoft: "\u{F40B8}",
	nvidia: "\u{F40CD}",
	ibm: "\u{F4085}",
	perplexity: "\u{F40DA}",
	baichuan: "\u{F4023}",
	internlm: "\u{F408D}",
	ai21: "\u{F4006}",
	xiaomi: "\u{F4126}", // xiaomimimo
	longcat: "\u{F40A9}",
	inclusionai: "\u{F415C}", // ling
	liquid: "\u{F40A2}",
	exa: "\u{F4060}",
};

/** 品牌的 logo 字形。 */
export function brandGlyph(brand: Brand): string {
	return BRAND_GLYPH[brand];
}

/** 模型的 logo 字形：按模型名 / provider 认厂商，认不出时用通用的芯片图标。 */
export function modelGlyph(model?: string, provider?: string): string {
	const brand = modelBrand(model, provider);
	return brand ? BRAND_GLYPH[brand] : GLYPH.model;
}

/** 所有占位字形（种类图标与厂商 logo）：输入框据此认出「字形开头」的占位。 */
const ALL = new Set<string>([
	...Object.values(GLYPH),
	...Object.values(BRAND_GLYPH),
]);

/** `ch`（一个码点）是不是占位字形。 */
export function isTokenGlyph(ch: string): boolean {
	return ALL.has(ch);
}
