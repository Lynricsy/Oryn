/**
 * 输入框候选的合并层（M47，`docs/plan-m47.md`「A. 常用语与习惯」）：把 Core 的下一条消息预测、主人的常用语与控制面学到的
 * 习惯合成输入框里的灰字与输入框上方的小条。只在 Web 做，不动 `predictionView` 的 Core 规则。
 *
 * - 灰字：Core 候选优先（原样，去掉助手口吻的）；空草稿且没有 Core 候选时用最高分习惯补位；草稿非空、Core 没有
 *   匹配时从「常用语 + 习惯」里按前缀做本地补全。
 * - 小条：常用语（主人置顶）+ 最多 2 个习惯，跟 Core 候选与当前灰字去重，总数不超过 4。
 * - 去重口径与控制面 `composer.Key` 相同：NFKC、小写、空白折叠成一个空格、去掉首尾引号与标点。
 * - 助手口吻前缀与控制面 `composer.IsAssistantOffer` 同一张表（`let me know` 例外）。
 */
import {
	type PredictionInput,
	type PredictionView,
	predictionView,
} from "./composer-prediction";

/** 首尾要去掉的空白、标点（Unicode P 类）与几个符号（同控制面 `edgeTrim`）。 */
const EDGE = /^[\s\p{P}`~～…]+|[\s\p{P}`~～…]+$/gu;

/** 去重与匹配用的归一化键（同控制面 `composer.Key`）；全是标点时为空串。 */
export function composerKey(text: string): string {
	return text
		.normalize("NFKC")
		.toLowerCase()
		.split(/\s+/u)
		.filter(Boolean)
		.join(" ")
		.replace(EDGE, "");
}

/** 助手口吻的开头（小写，同控制面 `offerPrefixes`）：主人不会这样跟 Bot 说话。 */
const OFFER_PREFIXES = [
	"要不要我",
	"需不需要我",
	"需要我",
	"我可以帮你",
	"我可以为你",
	"我来帮你",
	"我帮你",
	"让我来",
	"would you like me",
	"shall i",
	"do you want me",
	"let me",
	"i can help you",
	"i'll help you",
	"i will help you",
] as const;

/** 以助手口吻前缀开头、其实是主人在提要求的说法。 */
const OFFER_EXCEPTIONS = ["let me know"] as const;

/** 判定口吻前去掉的开头空白、引号与标点（同控制面 `leadingNoise`）。 */
const LEADING_NOISE =
	/^[\s"'“”‘’`「」『』（）()【】[\]<>《》.,，。、!！?？:：;；~～…\-—*_#>]+/u;

const LATIN_LETTER = /^[A-Za-z]$/;

/** text 是不是助手主动提出帮忙的口吻（「要不要我…」「Would you like me…」）；拉丁前缀要落在词边界上。 */
export function isAssistantOffer(text: string): boolean {
	const s = text
		.normalize("NFKC")
		.toLowerCase()
		.replace(/[’‘]/g, "'")
		.replace(LEADING_NOISE, "")
		.split(/\s+/u)
		.filter(Boolean)
		.join(" ");
	if (s === "") return false;
	if (OFFER_EXCEPTIONS.some((p) => s.startsWith(p))) return false;
	return OFFER_PREFIXES.some((p) => {
		if (!s.startsWith(p)) return false;
		const last = p.at(-1) ?? "";
		const next = [...s.slice(p.length)][0] ?? "";
		return !(LATIN_LETTER.test(last) && LATIN_LETTER.test(next));
	});
}

/** Core 候选里能给主人看的：去掉助手口吻与空白候选，顺序不变。 */
export function coreChoices(core: readonly string[]): string[] {
	return core.filter((c) => c.trim() !== "" && !isAssistantOffer(c));
}

/** 按归一化键去重（保留首次出现的原文），跳过键为空的与 `exclude` 里已有的。 */
function dedupe(texts: Iterable<string>, exclude: Set<string>): string[] {
	const out: string[] = [];
	for (const t of texts) {
		const k = composerKey(t);
		if (k === "" || exclude.has(k)) continue;
		exclude.add(k);
		out.push(t);
	}
	return out;
}

/** 小条的总数上限与其中习惯的上限。 */
export const STRIP_MAX = 4;
export const STRIP_HABITS = 2;

export interface StripItem {
	text: string;
	kind: "phrase" | "habit";
}

/**
 * 小条：常用语在前（主人置顶）、习惯在后。习惯留出至多 2 个位子，其余给常用语，总数 ≤ 4；跟 `exclude`（Core 候选、
 * 当前灰字）按归一化键去重。
 */
export function stripItems(input: {
	phrases: readonly string[];
	habits: readonly string[];
	exclude?: readonly string[];
}): StripItem[] {
	const seen = new Set((input.exclude ?? []).map(composerKey));
	const phrases = dedupe(input.phrases, new Set(seen));
	// 习惯与常用语也互相去重（常用语优先）
	for (const p of phrases) seen.add(composerKey(p));
	const habits = dedupe(input.habits, seen).slice(0, STRIP_HABITS);
	const phraseRoom = STRIP_MAX - habits.length;
	return [
		...phrases
			.slice(0, phraseRoom)
			.map((text) => ({ text, kind: "phrase" as const })),
		...habits.map((text) => ({ text, kind: "habit" as const })),
	];
}

/** 本地前缀补全至少要打这么多个字符（太短时匹配面太宽，灰字乱跳）。 */
export const LOCAL_MIN_CHARS = 2;

export interface ComposerGhostInput extends Omit<PredictionInput, "choices"> {
	/** Core 预测原样（这里过滤助手口吻） */
	core: readonly string[];
	phrases: readonly string[];
	/** 习惯候选，已按分数排序 */
	habits: readonly string[];
	/** Core 灰字与习惯补位的额外条件（agent 空闲）；本地前缀补全不受它限制（回合进行中也能补全引导消息） */
	coreEnabled: boolean;
}

export type GhostSource = "core" | "habit" | "local";

export interface ComposerGhostView extends PredictionView {
	/** 灰字的来源；没有灰字时为 null */
	source: GhostSource | null;
}

const NONE: ComposerGhostView = { ghost: null, cycle: null, source: null };

/** 不区分大小写的前缀（大小写变换不改长度时才认，否则灰字的切分会错位）。 */
function startsWithLoose(choice: string, draft: string): boolean {
	if (choice.startsWith(draft)) return true;
	const head = choice.slice(0, draft.length);
	const a = head.toLowerCase();
	const b = draft.toLowerCase();
	return a.length === head.length && b.length === draft.length && a === b;
}

/**
 * 灰字：先按 Core 规则（`predictionView`）；Core 没有灰字也没有轮换时，空草稿用最高分习惯补位，非空草稿从常用语与习惯里
 * 找第一个以草稿开头（不区分大小写）且更长的做本地补全。刚从候选插入、草稿未再改动时不再延伸（同 Core）。
 */
export function composerGhost(input: ComposerGhostInput): ComposerGhostView {
	const { draft, caret, enabled, inserted, coreEnabled } = input;
	const core = coreChoices(input.core);
	const v = predictionView({
		choices: core,
		draft,
		caret,
		enabled: enabled && coreEnabled,
		inserted,
	});
	if (v.ghost || v.cycle) return { ...v, source: "core" };
	if (!enabled || draft.includes("\n") || caret < draft.length) return NONE;
	if (inserted !== null && draft === inserted) return NONE;
	if (draft === "") {
		if (!coreEnabled || core.length > 0) return NONE;
		const top = input.habits.find((h) => composerKey(h) !== "");
		return top === undefined
			? NONE
			: { ghost: { choice: top, suffix: top }, cycle: null, source: "habit" };
	}
	if ([...draft.trim()].length < LOCAL_MIN_CHARS) return NONE;
	const pool = dedupe([...input.phrases, ...input.habits], new Set());
	const choice = pool.find(
		(c) => c.length > draft.length && startsWithLoose(c, draft),
	);
	if (choice === undefined) return NONE;
	return {
		ghost: { choice, suffix: choice.slice(draft.length) },
		cycle: null,
		source: "local",
	};
}

/** 一次展示的全部候选（灰字在前，再是小条），按归一化键去重；供 `shown` / `feedback` 上报。 */
export function shownSet(
	ghost: string | null,
	strip: readonly StripItem[],
): string[] {
	return dedupe(
		[...(ghost === null ? [] : [ghost]), ...strip.map((s) => s.text)],
		new Set(),
	);
}

/** 展示集合的签名（与顺序无关）：同一组不重复登记。 */
export function shownSignature(shown: readonly string[]): string {
	return shown.map(composerKey).sort().join("\n");
}
