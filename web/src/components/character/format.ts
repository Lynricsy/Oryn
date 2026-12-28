/**
 * 矢量角色包（格式第 1 版）：只描述长相，动作、表情、手臂和道具都由播放器画（见 docs/design/character.md）。
 * 图层拼的角色是第 2 版，见 `layered/format.ts`。
 * 坐标一律是台面画布 340 × 216，台面在 y = 206，头顶可以往上溢出。
 */

import type { LayeredPack } from "./layered/format";

export const FORMAT_VERSION = 1;
export const STAGE = { width: 340, height: 216, table: 206 } as const;

/** 五种状态：外面只会传这些。 */
export type CharacterState = "idle" | "run" | "wait" | "err" | "done";
/** 正在做的事：只在 `run` 时细分。 */
export type CharacterWork =
	| "think"
	| "read"
	| "edit"
	| "shell"
	| "web"
	| "call";
/** 播放器自己安排的动作：闲着时的小动作、睡着、被点一下。 */
type CharacterRest = "stretch" | "sip" | "yawn" | "sleep" | "poke";
export type CharacterAction = CharacterState | CharacterWork | CharacterRest;

/** 一个颜色，或 [浅色主题, 深色主题]；写成 `#rrggbb`。 */
export type Paint = string | readonly [light: string, dark: string];
type Point = readonly [x: number, y: number];
type Box = readonly [x: number, y: number, side: number];

type GradientStop = readonly [offset: number, color: string, opacity?: number];
export type Gradient =
	| {
			type: "linear";
			from: Point;
			to: Point;
			stops: readonly GradientStop[];
	  }
	| { type: "radial"; at: Point; r: number; stops: readonly GradientStop[] };

/** 画的前后，从后到前；`prop` 在手臂后面，`hold` 在手前面。 */
export type Layer =
	| "back"
	| "behind"
	| "body"
	| "head"
	| "front"
	| "prop"
	| "hold";

export interface Part {
	id: string;
	/** 跟着谁动；`stage` 不动。 */
	on: "body" | "head" | "stage";
	/** 画在哪一层；不写时 body → body、head → head、stage → prop。 */
	layer?: Layer;
	/** 再跟着另一个部件动；不影响画在哪一层。 */
	parent?: string;
	/** 转轴，静止时的画布坐标。 */
	pivot?: Point;
	idle?: "sway" | "twitch" | "bob" | "spin";
	/** 只在这些动作里出现。 */
	only?: readonly CharacterAction[];
	/**
	 * 画的是什么。颜色写 `$名字`，渐变写 `url(#名字)`。
	 */
	svg: string;
}

export interface Face {
	eyes?: readonly [Point, Point];
	eye?: {
		size?: number;
		style?: "gloss" | "led" | "dot";
		iris?: readonly [string, string?];
		ink?: string;
	};
	mouth?: Point;
	mouthStyle?: "smile" | "cat" | "none";
	ink?: string;
	brow?: number;
	browInk?: string;
}

export interface Arms {
	from?: readonly [Point, Point];
	rest?: readonly [Point, Point];
	color: string;
	palm?: string;
	line?: string;
	width?: number;
	hand?: "paw" | "human" | "claw" | "mitten";
}

/** 数字是定值；数组按一轮均分成关键帧。 */
export type Track = number | readonly number[];
export interface Move {
	x?: Track;
	y?: Track;
	r?: Track;
	s?: Track;
	o?: Track;
}
/** 某个动作里，角色自己的部件（或 `head`）怎么动；`ms` 是一轮多久。 */
export type Moves = { ms?: number } & {
	readonly [part: string]: Move | number | undefined;
};

export interface CharacterPack {
	v: typeof FORMAT_VERSION;
	name: string;
	about?: string;
	colors: Readonly<Record<string, Paint>>;
	gradients?: Readonly<Record<string, Gradient>>;
	parts: readonly Part[];
	face?: Face;
	arms?: Arms;
	/** 低头、歪头的转轴。 */
	neck?: Point;
	/** 头和身子是一整块（茶壶、箱子）。 */
	onePiece?: boolean;
	moves?: Partial<Record<CharacterAction, Moves>>;
	avatar?: {
		box?: Box;
		/** 小头像里不画的部件。 */
		hide?: readonly string[];
		/** 小头像里垫在头后面的肩膀。 */
		bust?: string;
		/** 不大于 {@link SMALL_AVATAR} 时改用这一份单独的画稿，坐标自己定。 */
		small?: { box: Box; parts: readonly Part[]; face?: Face };
	};
}

/** 矢量画的角色（第 1 版），或图层拼的角色（第 2 版）。 */
export type Character = CharacterPack | LayeredPack;

export const SMALL_AVATAR = 32;

/** 没有自己的动作时，用哪一个动作里的部件动法。 */
export const MOVES_FROM: Partial<Record<CharacterAction, CharacterAction>> = {
	think: "run",
	read: "run",
	edit: "run",
	shell: "run",
	web: "run",
	call: "run",
};

/** 只播一遍就回到底下那个状态的动作（毫秒）。 */
export const ONCE: Partial<Record<CharacterAction, number>> = {
	done: 2600,
	stretch: 3400,
	sip: 5200,
	yawn: 3000,
	poke: 900,
};

/** 减少动态效果时停在哪一刻（毫秒）。 */
export const HOLD: Partial<Record<CharacterAction, number>> = {
	think: 600,
	shell: 900,
	web: 500,
	call: 300,
	wait: 380,
	err: 700,
	done: 420,
	stretch: 1500,
	sip: 2300,
	yawn: 1300,
	sleep: 1600,
	poke: 160,
};

/** 补齐默认值、算好锚点的角色。 */
export interface Rig {
	pack: CharacterPack;
	seed: number;
	eyes: readonly [Point, Point];
	/** 两眼正中的 x。 */
	cx: number;
	eye: {
		size: number;
		style: "gloss" | "led" | "dot";
		iris: readonly [string, string?];
		ink: string;
	};
	mouth: Point;
	mouthStyle: "smile" | "cat" | "none";
	ink: string;
	brow: number;
	browInk: string;
	neck: Point;
	hands: readonly [Point, Point];
}

export function rigOf(pack: CharacterPack, seed = 0): Rig {
	const f = pack.face ?? {};
	const eyes = f.eyes ?? [
		[138, 101],
		[202, 101],
	];
	const cx = (eyes[0][0] + eyes[1][0]) / 2;
	const size = f.eye?.size ?? 1;
	return {
		pack,
		seed,
		eyes,
		cx,
		eye: {
			size,
			style: f.eye?.style ?? "gloss",
			iris: f.eye?.iris ?? ["#4a5568", "#9fb0c4"],
			ink: f.eye?.ink ?? "#26303f",
		},
		mouth: f.mouth ?? [cx, eyes[0][1] + 25],
		mouthStyle: f.mouthStyle ?? "smile",
		ink: f.ink ?? "#5a6478",
		brow: f.brow ?? eyes[0][1] - 17 * size,
		browInk: f.browInk ?? "#6b7890",
		neck: pack.neck ?? [cx, 150],
		hands: pack.arms?.rest ?? [
			[138, 205],
			[202, 205],
		],
	};
}
