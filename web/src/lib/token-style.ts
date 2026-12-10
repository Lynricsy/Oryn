/**
 * 占位的配色：输入框占位（镜像层绘制）与转录里的用户气泡占位共用这一份，发送前后看起来一样。
 * 按种类（`paste | secret | image | file | mention`）与提及类别（`@` 菜单的作用域：files、models、chat、vcs、mcp、ssh、secrets）
 * 取色调；色调只用主题色（`index.css` 的 `--color-*`），浅色 / 深色主题自动跟随。
 * 占位没有底色与边框：图标与文字整体染成色调色并加粗，额外信息（行数、文件名等）放在输入框上方的卡片里。
 *
 * - `tokenTone(kind, category).ink`：整个占位（图标 + 文字）的颜色；
 * - `tokenTone(...).glyph`：单独的图标色（菜单行首图标）；`.bg` 是同色调的浅底（菜单里选中的作用域、引用高亮）；
 * - `TOKEN_WEIGHT`：普通 DOM 里的加粗；输入框镜像层不能改字重（字宽须与文本框里的透明文字一致），用
 *   `TOKEN_WEIGHT_MIRROR` 的同色细描边加粗。
 */

export type TokenKind = "paste" | "secret" | "image" | "file" | "mention";

/** 提及的类别（同 `@` 菜单的作用域）。 */
export type TokenCategory =
	| "files"
	| "models"
	| "chat"
	| "vcs"
	| "mcp"
	| "ssh"
	| "secrets";

export type TokenTone =
	| "accent"
	| "warn"
	| "read"
	| "agent"
	| "edit"
	| "web"
	| "exec";

/** 色调 → 浅底、占位文字色、图标色（Tailwind 类名，需写全名才能被扫描到）。文字色往正文色里混一点，保证对比度。 */
export const TOKEN_TONE: Record<
	TokenTone,
	{ bg: string; ink: string; glyph: string }
> = {
	accent: {
		bg: "bg-accent/12",
		ink: "text-accent-ink",
		glyph: "text-accent",
	},
	warn: {
		bg: "bg-warn/18",
		ink: "text-warn-ink",
		glyph: "text-warn-ink",
	},
	read: {
		bg: "bg-cat-read/15",
		ink: "text-[color-mix(in_oklab,var(--cat-read)_85%,var(--fg))]",
		glyph: "text-cat-read",
	},
	agent: {
		bg: "bg-cat-agent/15",
		ink: "text-[color-mix(in_oklab,var(--cat-agent)_85%,var(--fg))]",
		glyph: "text-cat-agent",
	},
	edit: {
		bg: "bg-cat-edit/15",
		ink: "text-[color-mix(in_oklab,var(--cat-edit)_80%,var(--fg))]",
		glyph: "text-cat-edit",
	},
	web: {
		bg: "bg-cat-web/15",
		ink: "text-[color-mix(in_oklab,var(--cat-web)_85%,var(--fg))]",
		glyph: "text-cat-web",
	},
	exec: {
		bg: "bg-cat-exec/15",
		ink: "text-[color-mix(in_oklab,var(--cat-exec)_85%,var(--fg))]",
		glyph: "text-cat-exec",
	},
};

/** 提及类别 → 色调。 */
const CATEGORY_TONE: Record<TokenCategory, TokenTone> = {
	files: "read",
	models: "accent",
	chat: "agent",
	vcs: "edit",
	mcp: "web",
	ssh: "exec",
	secrets: "warn",
};

/** 浅底高亮的形状（引用高亮等）。 */
export const TOKEN_PILL_SHAPE = "rounded-md";

/** 普通 DOM 里占位的字重。 */
export const TOKEN_WEIGHT = "font-semibold";
/** 输入框镜像层里占位的加粗：同色细描边，不改字宽。 */
export const TOKEN_WEIGHT_MIRROR = "[-webkit-text-stroke:0.4px_currentColor]";

/** 种类与类别对应的色调：密钥一律警示色；提及按类别；图片与附件同 `@` 文件的色调；粘贴用强调色。 */
export function tokenTone(
	kind: TokenKind,
	category?: TokenCategory,
): (typeof TOKEN_TONE)[TokenTone] {
	if (kind === "secret") return TOKEN_TONE.warn;
	if (kind === "image" || kind === "file")
		return TOKEN_TONE[CATEGORY_TONE.files];
	if (kind === "mention" && category)
		return TOKEN_TONE[CATEGORY_TONE[category]];
	return TOKEN_TONE.accent;
}

/** 普通 DOM 里占位的类名：色调文字色 + 加粗。 */
export function tokenPillClass(
	kind: TokenKind,
	category?: TokenCategory,
): string {
	return `${TOKEN_WEIGHT} ${tokenTone(kind, category).ink}`;
}
