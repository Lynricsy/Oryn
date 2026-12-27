/**
 * 图层角色（格式第 2 版）：每个部件是一张透明底图片或一段矢量，画在同一张画布上，播放器让它们各自弯曲、跟随。
 * 角色包只有长相和锚点，没有动作，也没有脚本。坐标同第 1 版：340 × 216，台面在 y = 206，头顶可以往上溢出。
 */
export type Point = readonly [x: number, y: number];

/** 绕 `from` 弯，越靠近 `to` 转得越多、越晚到：耳朵、尾巴、发束。 */
export interface Bend extends Spring {
	from: Point;
	to: Point;
	/** 越大越集中在尖端。 */
	pow?: number;
	/** 跟着哪个动作量走（耳朵、尾巴、挥手），乘多少。 */
	drive?: "earL" | "earR" | "tail" | "LR" | "RR";
	gain?: number;
	/** 出错时尾巴垂下多少。 */
	lift?: number;
}
/** 整片往一侧荡，越往下越多：后发、斗篷、裙摆、刘海。 */
export interface Sheet extends Spring {
	y: Point;
	wave?: number;
}
interface Spring {
	/** 头和身子一动，它跟着甩多少。 */
	soft?: number;
	/** 弹簧硬度和阻尼。 */
	k?: number;
	z?: number;
	/** 什么都没发生时自己晃多少。 */
	idle?: number;
}

export interface LayerPart {
	/** 在画布上的位置：左、上、宽、高。 */
	box: readonly [x: number, y: number, width: number, height: number];
	/** 图片地址（本包内的），或一段矢量；恰好一个。 */
	img?: string;
	svg?: string;
	/** 跟着谁动；`stage` 不动。缺省 `body`。 */
	on?: "body" | "head" | "stage";
	/** 头上的前后：转头时错开多少，-1（后发）到 1.1（眼睛）。 */
	depth?: number;
	bend?: Bend;
	sheet?: Sheet;
	/** 弯曲用的网格，列 × 行。 */
	mesh?: Point;
	/** 手臂：肩、手、平时朝哪边（度），是不是画在身子前面。 */
	pivot?: Point;
	tip?: Point;
	angle?: number;
	front?: boolean;
	/** 双手合画的一张：抬手时跟着升多少。 */
	rise?: number;
}

export interface LayeredPack {
	v: 2;
	name: string;
	about?: string;
	rig: {
		neck: Point;
		/** 脸的正中。 */
		face: Point;
		/** 两只眼睛的中线 x 与下眼睑 y。 */
		eyes: readonly [Point, Point];
		brows: readonly [Point, Point];
		mouth: Point;
		/** 视线最多带着瞳孔走多远。 */
		look?: Point;
	};
	/**
	 * 从后到前。除了部件名，还有几个位置由播放器按当时的动作放东西：`@armsBack`、`@armsFront`、`@eyes`、
	 * `@brows`、`@mouth`、`@desk`（桌上的电脑、书这些）。
	 */
	order: readonly string[];
	/**
	 * 播放器认得的名字：`body`；`eye0:` / `eye1:` 加 `white`、`iris`、`lash`、`closed`，可选 `happy`、`sad`；
	 * `brow0` / `brow1`，可选 `:happy`、`:sad`、`:closed`；`mouth:rest`，可选 `:open`、`:sad`、`:o`；`armL:` / `armR:` 加
	 * `rest`，可选 `wave`、`think`；`handL:rest` / `handR:rest` 可选，是平时那只的手，袖子会被斗篷盖住时另给一张；`arms:hold`、`arms:cover` 是双手合画的一张。缺了可选的就退回平时那张。
	 */
	parts: Readonly<Record<string, LayerPart>>;
	/** 正方形的小头像：`small` 是单独画的图标，32 像素以内用；`head` 是头部特写。缺一个就用另一个。 */
	avatar?: { small?: string; head?: string };
}

/** 画布往上多出 30：头顶的耳朵、跳起来时要用。 */
export const VIEW = { x: 0, y: -30, width: 340, height: 246 } as const;
