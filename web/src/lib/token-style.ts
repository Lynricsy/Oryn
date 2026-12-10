/**
 * 占位药丸的配色与形状：输入框占位（覆盖层画底色）与转录里的用户气泡 chip 共用这一份，发送前后看起来一样。
 * 按种类（`paste | secret | image | file | mention`）与提及类别（`@` 菜单的作用域：files、models、chat、vcs、mcp、ssh、secrets）取色调；
 * 色调只用主题色（`index.css` 的 `--color-*`），浅色 / 深色主题自动跟随。
 *
 * - `tokenPillClass(kind, category)`：完整的药丸类名（形状 + 内边距 + 底色 + 文字色），用在普通 DOM 元素上；
 * - 输入框覆盖层只能画底色、不能改 textarea 文字的位置：用 `TOKEN_PILL_SHAPE` + `tokenTone(kind, category).bg`，不加内边距；
 * - `tokenTone(...).glyph`：图标字形的颜色（文字色之外单独给图标上色时用）。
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

/** 色调 → 底色、文字色、图标色（Tailwind 类名，需写全名才能被扫描到）。 */
export const TOKEN_TONE: Record<
	TokenTone,
	{ bg: string; fg: string; glyph: string }
> = {
	accent: { bg: "bg-accent/12", fg: "text-accent-ink", glyph: "text-accent" },
	warn: { bg: "bg-warn/18", fg: "text-warn-ink", glyph: "text-warn-ink" },
	read: { bg: "bg-cat-read/15", fg: "text-fg", glyph: "text-cat-read" },
	agent: { bg: "bg-cat-agent/15", fg: "text-fg", glyph: "text-cat-agent" },
	edit: { bg: "bg-cat-edit/15", fg: "text-fg", glyph: "text-cat-edit" },
	web: { bg: "bg-cat-web/15", fg: "text-fg", glyph: "text-cat-web" },
	exec: { bg: "bg-cat-exec/15", fg: "text-fg", glyph: "text-cat-exec" },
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

/** 药丸形状（输入框覆盖层与气泡 chip 一致）。 */
export const TOKEN_PILL_SHAPE = "rounded-md";
/** 药丸内边距（只用于普通 DOM 元素，覆盖层不加）。 */
export const TOKEN_PILL_PAD = "px-1";

/** 种类与类别对应的色调：密钥一律警示色；提及按类别；粘贴、图片、附件用强调色。 */
export function tokenTone(
	kind: TokenKind,
	category?: TokenCategory,
): (typeof TOKEN_TONE)[TokenTone] {
	if (kind === "secret") return TOKEN_TONE.warn;
	if (kind === "mention" && category)
		return TOKEN_TONE[CATEGORY_TONE[category]];
	return TOKEN_TONE.accent;
}

/** 完整的药丸类名：形状、内边距、底色、文字色。 */
export function tokenPillClass(
	kind: TokenKind,
	category?: TokenCategory,
): string {
	const tone = tokenTone(kind, category);
	return `${TOKEN_PILL_SHAPE} ${TOKEN_PILL_PAD} ${tone.bg} ${tone.fg}`;
}
