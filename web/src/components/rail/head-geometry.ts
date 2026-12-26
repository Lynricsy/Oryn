/**
 * 右侧栏页头的收放：只由滚过的距离决定，每一处都连续，停在哪里都是完整的一屏。
 *
 * - 前一段：形象居中站在台面上，跟着台面一起变矮，名字和状态一直贴在下面。
 * - 最后一段（`BAR_RUN`）：形象先滑到左边，名字随后上来排在它右边，变成一条。
 */

/** 名字和状态两行（含上下留白）、收起后那一条的高度。 */
export const HEAD_TEXT = 68;
export const HEAD_BAR = 44;
/** 开始往左收时台面还剩的高度；从这里到那一条要再滚过 `BAR_RUN`。 */
const LAST_LEDGE = 52;
export const BAR_RUN = LAST_LEDGE + HEAD_TEXT - HEAD_BAR;
/** 收起后单个头像、几个头像叠在一起时每个的边长。 */
export const BAR_AVATAR = 30;
export const BAR_AVATAR_MANY = 24;
const BAR_AVATAR_STEP = 14;
/** 收起后头像的左边缘：手机左上角还有返回箭头。 */
export const BAR_LEFT = 14;
export const BAR_LEFT_COMPACT = 38;

export interface HeadInput {
	/** 栏宽 */
	width: number;
	/** 在最上面时台面的高度 */
	stage: number;
	/** 已经滚过的距离（0 到 `stage + HEAD_TEXT - HEAD_BAR`） */
	scrolled: number;
	/** 台面上站了几个 */
	count: number;
	/** 台面最大时形象的高，和它的半宽与高之比 */
	figure: number;
	halfRatio: number;
	/** 收起后头像的左边缘 */
	barLeft: number;
	/** 名字、状态没缩小时的宽 */
	titleWidth: number;
	lineWidth: number;
}

export interface HeadGeometry {
	/** 页头（不含分页）的高 */
	height: number;
	/** 台面那条线到顶的距离 */
	ledge: number;
	/** 形象的高、中线、底边 */
	size: number;
	centerX: number;
	bottom: number;
	/** 大的形象淡成小头像的进度（0 大，1 小） */
	small: number;
	/** 最后一段的进度（0 还居中，1 已收成一条） */
	bar: number;
	/** 背景、台面线的不透明度 */
	sky: number;
	shelf: number;
	title: { x: number; y: number; scale: number };
	line: { x: number; y: number; scale: number };
}

const clamp = (t: number) => Math.min(1, Math.max(0, t));
const lerp = (a: number, b: number, t: number) => a + (b - a) * t;
const smooth = (t: number) => {
	const x = clamp(t);
	return x * x * (3 - 2 * x);
};

export function headGeometry(i: HeadInput): HeadGeometry {
	const solo = i.count === 1;
	const total = i.stage + HEAD_TEXT - HEAD_BAR;
	const s = Math.min(Math.max(0, i.scrolled), total);
	const height = i.stage + HEAD_TEXT - s;
	const bar = clamp((s - (total - BAR_RUN)) / BAR_RUN);
	const tall = Math.max(height - HEAD_TEXT, LAST_LEDGE);
	const shrink = clamp((i.stage - tall) / Math.max(1, i.stage - LAST_LEDGE));
	// 前一段按台面高度缩；几个站在一起的头顶要留气泡，越矮留得越少
	const last = LAST_LEDGE * (solo ? 0.85 : 0.72);
	const ratio = lerp(i.figure / i.stage, last / LAST_LEDGE, shrink);
	const end = solo ? BAR_AVATAR : BAR_AVATAR_MANY;
	const size = bar > 0 ? lerp(last, end, smooth(bar)) : tall * ratio;

	const slide = smooth(bar / 0.6);
	const half = lerp(
		size * i.halfRatio,
		solo ? end / 2 : (end + (i.count - 1) * BAR_AVATAR_STEP) / 2,
		slide,
	);
	const centerX = lerp(i.width / 2, i.barLeft + half, slide);
	const bottom =
		bar > 0 ? lerp(LAST_LEDGE, HEAD_BAR / 2 + end / 2, smooth(bar)) : tall;

	const shrinkText = smooth(bar);
	const titleScale = lerp(1, 0.65, shrinkText);
	const lineScale = lerp(1, 0.85, shrinkText);
	const textX =
		i.barLeft + (solo ? end : end + (i.count - 1) * BAR_AVATAR_STEP) + 9;
	const y = lerp(tall + 6, 4, bar ** 1.3);
	return {
		height,
		ledge: bar > 0 ? Math.min(LAST_LEDGE, height) : tall,
		size,
		centerX,
		bottom,
		small: solo ? clamp((58 - size) / 8) : clamp((46 - size) / 6),
		bar,
		sky: 1 - smooth(bar / 0.8),
		shelf: clamp((tall - LAST_LEDGE - 12) / 40),
		title: {
			x: lerp(Math.max(12, (i.width - i.titleWidth) / 2), textX, slide),
			y,
			scale: titleScale,
		},
		line: {
			x: lerp(
				Math.max(12, (i.width - i.lineWidth) / 2),
				textX - 10 * lineScale,
				slide,
			),
			y: y + 27 * titleScale - 3 * shrinkText,
			scale: lineScale,
		},
	};
}
