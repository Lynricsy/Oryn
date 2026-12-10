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

/**
 * 文件类型 → Nerd Font 字形（Seti / Devicons 语言图标，文档、媒体、压缩包用 Font Awesome 的文件图标；码位都已在
 * 内置的 Symbols Nerd Font Mono 里核对过）。键是小写扩展名，或无扩展名的整个文件名（`dockerfile`）。
 */
const FILE_GLYPH: Record<string, string> = {
	ts: "\uE628",
	tsx: "\uE628",
	mts: "\uE628",
	cts: "\uE628",
	js: "\uE60C",
	jsx: "\uE60C",
	mjs: "\uE60C",
	cjs: "\uE60C",
	py: "\uE606",
	go: "\uE627",
	rs: "\uE7A8",
	json: "\uE60B",
	jsonc: "\uE60B",
	md: "\uF48A",
	mdx: "\uF48A",
	markdown: "\uF48A",
	html: "\uE736",
	htm: "\uE736",
	css: "\uE749",
	scss: "\uE749",
	less: "\uE749",
	sh: "\uE795",
	bash: "\uE795",
	zsh: "\uE795",
	fish: "\uE795",
	yml: "\uE6A8",
	yaml: "\uE6A8",
	toml: "\uE6B2",
	ini: "\uE615",
	conf: "\uE615",
	cfg: "\uE615",
	env: "\uE615",
	swift: "\uE755",
	java: "\uE738",
	kt: "\uE634",
	kts: "\uE634",
	c: "\uE61E",
	h: "\uE61E",
	cpp: "\uE61D",
	cc: "\uE61D",
	cxx: "\uE61D",
	hpp: "\uE61D",
	rb: "\uE739",
	php: "\uE73D",
	vue: "\uE6A0",
	svg: "\uE698",
	sql: "\uE706",
	db: "\uE706",
	sqlite: "\uE706",
	csv: "\uE64A",
	tsv: "\uE64A",
	lock: "\uE672",
	dockerfile: "\uE7B0",
	pdf: "\uF1C1",
	doc: "\uF1C2",
	docx: "\uF1C2",
	xls: "\uF1C3",
	xlsx: "\uF1C3",
	ppt: "\uF1C4",
	pptx: "\uF1C4",
	png: "\uF1C5",
	jpg: "\uF1C5",
	jpeg: "\uF1C5",
	gif: "\uF1C5",
	webp: "\uF1C5",
	avif: "\uF1C5",
	heic: "\uF1C5",
	zip: "\uF1C6",
	tar: "\uF1C6",
	gz: "\uF1C6",
	tgz: "\uF1C6",
	"7z": "\uF1C6",
	rar: "\uF1C6",
	mp3: "\uF1C7",
	wav: "\uF1C7",
	flac: "\uF1C7",
	m4a: "\uF1C7",
	ogg: "\uF1C7",
	mp4: "\uF1C8",
	mov: "\uF1C8",
	webm: "\uF1C8",
	mkv: "\uF1C8",
	txt: "\uF15C",
	log: "\uF15C",
};

/** 文件的类型图标：按扩展名（或 `Dockerfile` 这类整名）认，认不出时用通用的文件图标。 */
export function fileGlyph(name: string): string {
	const base = (name.split(/[\\/]/).at(-1) ?? name).toLowerCase();
	const dot = base.lastIndexOf(".");
	const key = dot > 0 ? base.slice(dot + 1) : base;
	// 只认表里自己的键：`__proto__`、`constructor` 这类扩展名不能读到原型上的东西
	return (
		(Object.hasOwn(FILE_GLYPH, key) && FILE_GLYPH[key]) || GLYPH.mentionFile
	);
}

/** 所有占位字形（种类图标、文件类型图标与厂商 logo）：输入框据此认出「字形开头」的占位。 */
const ALL = new Set<string>([
	...Object.values(GLYPH),
	...Object.values(FILE_GLYPH),
	...Object.values(BRAND_GLYPH),
]);

/** `ch`（一个码点）是不是占位字形。 */
export function isTokenGlyph(ch: string): boolean {
	return ALL.has(ch);
}
