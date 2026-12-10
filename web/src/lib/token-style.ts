/**
 * 占位药丸的配色与形状：输入框占位（镜像层绘制）与转录里的用户气泡 chip 共用这一份，发送前后看起来一样。
 * 按种类（`paste | secret | image | file | mention`）与提及类别（`@` 菜单的作用域：files、models、chat、vcs、mcp、ssh、secrets）取色调；
 * 色调只用主题色（`index.css` 的 `--color-*`），浅色 / 深色主题自动跟随。药丸是面板底色（浅色主题为白）加色调描边，
 * 描边用内嵌 ring（box-shadow），不占宽度，输入框镜像层里也不会挪动文字。
 *
 * - `tokenPillClass(kind, category)`：完整的药丸类名（形状 + 内边距 + 底色 + 描边 + 文字色），用在普通 DOM 元素上；
 * - 输入框镜像层不能改文字的位置：用 `TOKEN_PILL_SHAPE` + `TOKEN_PILL_SURFACE` + `tokenTone(kind, category).ring`，
 *   内边距用 padding 配等量负 margin 抵消；
 * - `tokenTone(...).glyph`：图标字形与编号（`#N`）的颜色；`.bg` 是同色调的浅底（菜单里选中的作用域等）；
 * - `splitTokenNumber(label)`：把标签里的编号（`#N`，可带仓库名前缀）拆出来单独上色、加粗。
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

/** 色调 → 浅底、文字色、图标色、描边色（Tailwind 类名，需写全名才能被扫描到）。 */
export const TOKEN_TONE: Record<
	TokenTone,
	{ bg: string; fg: string; glyph: string; ring: string }
> = {
	accent: {
		bg: "bg-accent/12",
		fg: "text-accent-ink",
		glyph: "text-accent",
		ring: "inset-ring-accent/55",
	},
	warn: {
		bg: "bg-warn/18",
		fg: "text-warn-ink",
		glyph: "text-warn-ink",
		ring: "inset-ring-warn/65",
	},
	read: {
		bg: "bg-cat-read/15",
		fg: "text-fg",
		glyph: "text-cat-read",
		ring: "inset-ring-cat-read/55",
	},
	agent: {
		bg: "bg-cat-agent/15",
		fg: "text-fg",
		glyph: "text-cat-agent",
		ring: "inset-ring-cat-agent/55",
	},
	edit: {
		bg: "bg-cat-edit/15",
		fg: "text-fg",
		glyph: "text-cat-edit",
		ring: "inset-ring-cat-edit/55",
	},
	web: {
		bg: "bg-cat-web/15",
		fg: "text-fg",
		glyph: "text-cat-web",
		ring: "inset-ring-cat-web/55",
	},
	exec: {
		bg: "bg-cat-exec/15",
		fg: "text-fg",
		glyph: "text-cat-exec",
		ring: "inset-ring-cat-exec/55",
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

/** 药丸形状（输入框镜像层与气泡 chip 一致）。 */
export const TOKEN_PILL_SHAPE = "rounded-md";
/** 药丸底色与描边宽度（描边颜色取 `tokenTone(...).ring`）：内嵌 ring（`inset-ring`，不与名为 `inset` 的主题色冲突）不占宽度。 */
export const TOKEN_PILL_SURFACE = "bg-panel inset-ring-1";
/** 药丸内边距（只用于普通 DOM 元素，镜像层用 padding 配负 margin）。 */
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

/** 完整的药丸类名：形状、内边距、底色、描边、文字色。 */
export function tokenPillClass(
	kind: TokenKind,
	category?: TokenCategory,
): string {
	const tone = tokenTone(kind, category);
	return `${TOKEN_PILL_SHAPE} ${TOKEN_PILL_PAD} ${TOKEN_PILL_SURFACE} ${tone.ring} ${tone.fg}`;
}

/** 普通 DOM 里编号（`#N`）的样式：等宽、加粗（颜色另取 `tokenTone(...).glyph`）。 */
export const TOKEN_NUMBER = "font-mono font-semibold";
/**
 * 输入框镜像层里编号的样式：字宽必须与文本框里的透明文字一致，不能换字体或字重——用同色细描边加粗（不改字宽），
 * 数字用等宽数字（镜像层与文本框同样开 `tabular-nums`，见 `MIRRORED_INPUT`）。
 */
export const TOKEN_NUMBER_MIRROR = "[-webkit-text-stroke:0.45px_currentColor]";

const NUMBER_RE = /^(\S*?)(#\d+)(?=$|\s)/u;

/** 把标签开头的编号拆出来：`#2 · 40 行` → `["", "#2", " · 40 行"]`，`repo#24` → `["repo", "#24", ""]`；没有编号返回 null。 */
export function splitTokenNumber(
	label: string,
): [before: string, num: string, after: string] | null {
	const m = NUMBER_RE.exec(label);
	if (!m) return null;
	const [all, before = "", num = ""] = m;
	return [before, num, label.slice(all.length)];
}
