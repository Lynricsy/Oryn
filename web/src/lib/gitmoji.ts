/**
 * 提交标题里的 gitmoji（https://gitmoji.dev）：`:sparkles:` 这类短码换成 emoji（GitHub 也这样显示），
 * 并把标题开头（或 Conventional Commits 前缀 `type(scope): ` 之后）的那个 gitmoji 拆出来，给提交行当前导图标。
 */

/** gitmoji 规范里的全部短码（含 GitHub 的同义短码 `:pencil:`），短码 → emoji。 */
const SHORTCODES: Readonly<Record<string, string>> = {
	art: "🎨",
	zap: "⚡️",
	fire: "🔥",
	bug: "🐛",
	ambulance: "🚑️",
	sparkles: "✨",
	memo: "📝",
	pencil: "📝",
	rocket: "🚀",
	lipstick: "💄",
	tada: "🎉",
	white_check_mark: "✅",
	lock: "🔒️",
	closed_lock_with_key: "🔐",
	bookmark: "🔖",
	rotating_light: "🚨",
	construction: "🚧",
	green_heart: "💚",
	arrow_down: "⬇️",
	arrow_up: "⬆️",
	pushpin: "📌",
	construction_worker: "👷",
	chart_with_upwards_trend: "📈",
	recycle: "♻️",
	heavy_plus_sign: "➕",
	heavy_minus_sign: "➖",
	wrench: "🔧",
	hammer: "🔨",
	globe_with_meridians: "🌐",
	pencil2: "✏️",
	poop: "💩",
	rewind: "⏪️",
	twisted_rightwards_arrows: "🔀",
	package: "📦️",
	alien: "👽️",
	truck: "🚚",
	page_facing_up: "📄",
	boom: "💥",
	bento: "🍱",
	wheelchair: "♿️",
	bulb: "💡",
	beers: "🍻",
	speech_balloon: "💬",
	card_file_box: "🗃️",
	loud_sound: "🔊",
	mute: "🔇",
	busts_in_silhouette: "👥",
	children_crossing: "🚸",
	building_construction: "🏗️",
	iphone: "📱",
	clown_face: "🤡",
	egg: "🥚",
	see_no_evil: "🙈",
	camera_flash: "📸",
	alembic: "⚗️",
	mag: "🔍️",
	label: "🏷️",
	seedling: "🌱",
	triangular_flag_on_post: "🚩",
	goal_net: "🥅",
	dizzy: "💫",
	wastebasket: "🗑️",
	passport_control: "🛂",
	adhesive_bandage: "🩹",
	monocle_face: "🧐",
	coffin: "⚰️",
	test_tube: "🧪",
	necktie: "👔",
	stethoscope: "🩺",
	bricks: "🧱",
	technologist: "🧑‍💻",
	money_with_wings: "💸",
	thread: "🧵",
	safety_vest: "🦺",
	airplane: "✈️",
	"t-rex": "🦖",
};

const SHORTCODE_RE = /:([a-z0-9_+-]+):/g;
/** 开头的可选 Conventional Commits 前缀（`type(scope)!: `），随后是一个 emoji 或短码，再是空白与正文 */
const LEAD_RE =
	/^([A-Za-z]+(?:\([^)]*\))?!?:\s*)?(\p{Extended_Pictographic}(?:\uFE0F|\u200D\p{Extended_Pictographic})*\uFE0F?|:[a-z0-9_+-]+:)\s+(\S.*)$/su;

/** 把已知的 gitmoji 短码换成 emoji；不认识的短码原样保留。 */
export function emojify(text: string): string {
	if (!text.includes(":")) return text;
	return text.replace(SHORTCODE_RE, (m, code: string) => SHORTCODES[code] ?? m);
}

export interface CommitSubject {
	/** 拆出来的 gitmoji（emoji 形式）；没有时缺省 */
	glyph?: string;
	/** 去掉 gitmoji 后的标题（短码已换成 emoji），Conventional Commits 前缀保留 */
	text: string;
}

export function parseCommitSubject(subject: string): CommitSubject {
	const m = LEAD_RE.exec(subject);
	if (m) {
		const [, prefix = "", lead = "", rest = ""] = m;
		const glyph = lead.startsWith(":") ? SHORTCODES[lead.slice(1, -1)] : lead;
		if (glyph) return { glyph, text: emojify(prefix + rest) };
	}
	return { text: emojify(subject) };
}

/** 常见 Conventional Commits 类型的图：标题里没写 gitmoji 时用。 */
const TYPE_GLYPHS: Readonly<Record<string, string>> = {
	feat: "✨",
	fix: "🐛",
	docs: "📝",
	test: "✅",
	refactor: "♻️",
	perf: "⚡️",
	style: "🎨",
	build: "📦️",
	ci: "👷",
	chore: "🔧",
	merge: "🔀",
	revert: "⏪️",
};
/** 按类型归类时用的几种；`ci` 与 `build` 合成一种，`merge`、`revert` 不单列。 */
export const COMMIT_KINDS = [
	"feat",
	"fix",
	"perf",
	"refactor",
	"style",
	"docs",
	"test",
	"build",
	"chore",
] as const;
export type CommitKind = (typeof COMMIT_KINDS)[number];

/** 没写类型时，从 gitmoji 认出是哪一种（只收含义明确的） */
const GLYPH_KIND: Readonly<Record<string, CommitKind>> = {
	"✨": "feat",
	"🎉": "feat",
	"🐛": "fix",
	"🚑": "fix",
	"🚑️": "fix",
	"🩹": "fix",
	"🔒": "fix",
	"🔒️": "fix",
	"⚡": "perf",
	"⚡️": "perf",
	"♻️": "refactor",
	"💄": "style",
	"🎨": "style",
	"📝": "docs",
	"✅": "test",
	"👷": "build",
	"💚": "build",
	"📦️": "build",
	"🔧": "chore",
	"🔖": "chore",
};

/** 一种提交的图，用在分组标题上。 */
export const kindGlyph = (kind: CommitKind): string => TYPE_GLYPHS[kind] ?? "";

function kindOf(type: string, glyph?: string): CommitKind | undefined {
	if (type === "ci") return "build";
	return (COMMIT_KINDS.find((k) => k === type) ??
		(glyph && GLYPH_KIND[glyph]) ??
		undefined) as CommitKind | undefined;
}

const TYPE_RE = /^([A-Za-z]+)(?:\(([^)]*)\))?!?:\s*/;
const PULL_RE = /\s*\(#(\d+)\)$/;

export interface CommitTitle {
	/** 提交类型的图：标题里的 gitmoji，没有时按类型取；认不出类型时缺省 */
	glyph?: string;
	/** 哪一种提交；合并提交与认不出的没有 */
	kind?: CommitKind;
	/** `type(scope):` 里的 scope */
	scope?: string;
	/** 标题结尾 `(#123)` 里的编号 */
	pull?: number;
	/** 去掉类型前缀、gitmoji 与结尾编号的标题；去完什么都不剩时是原文 */
	title: string;
}

/** 把提交标题拆成类型的图、scope、PR 编号与读得顺的正文；不认识的前缀（如 `lib: `）原样留在正文里。 */
export function describeCommit(subject: string): CommitTitle {
	const { glyph, text } = parseCommitSubject(subject);
	const head = TYPE_RE.exec(text);
	const type = TYPE_GLYPHS[head?.[1]?.toLowerCase() ?? ""];
	const rest = head && type ? text.slice(head[0].length) : text;
	const pull = PULL_RE.exec(rest);
	const scope = type && head?.[2];
	const icon =
		glyph ??
		type ??
		(/^Merge (pull request|branch|remote-tracking|tag|commit)\b/.test(rest)
			? TYPE_GLYPHS.merge
			: undefined);
	const kind = kindOf(type ? (head?.[1]?.toLowerCase() ?? "") : "", glyph);
	return {
		...(icon ? { glyph: icon } : {}),
		...(kind ? { kind } : {}),
		...(scope ? { scope } : {}),
		...(pull ? { pull: Number(pull[1]) } : {}),
		title: (pull ? rest.slice(0, pull.index) : rest) || text,
	};
}
