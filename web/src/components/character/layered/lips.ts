/**
 * 用唇线画的嘴：各嘴型的数一一对应，换嘴型时每个数连续地变。任何时刻只有一张嘴，中途打断就从当时的形状接着走。
 */
import type { LayeredPack, LayerPart, LipShape } from "./format";
import type { LipMix } from "./motion";

/** 嘴画在多大一块上，原点是 `rig.mouth`。 */
export const LIP_PART: LayerPart = { box: [-10, -6.5, 20, 20] };
/** 每个画布单位几像素：最清楚的画布是 3.2，画大一倍再缩。 */
const DETAIL = 6.4;
/** 变得比这还少就不重画。 */
const SAME = 0.004;

const numbersOf = (m: LipShape): number[] => [
	...m.up,
	...m.lo,
	...m.mid,
	...m.tongue,
	m.w,
	...[m.line, m.deep, m.red, m.pink].flatMap((c) =>
		[1, 3, 5].map((i) => Number.parseInt(c.slice(i, i + 2), 16)),
	),
];

export class Lips {
	readonly canvas = document.createElement("canvas");
	private readonly shapes: ReadonlyMap<string, readonly number[]>;
	private readonly rest: readonly number[];
	private readonly now: number[];
	private readonly speed: number[];
	/** 画布上现在是什么形状。 */
	private shown: readonly number[] = [];
	private drawn = 0;

	constructor(mouth: NonNullable<LayeredPack["mouth"]>) {
		this.shapes = new Map(
			Object.entries(mouth).map(([name, m]) => [name, numbersOf(m)]),
		);
		this.rest = numbersOf(mouth.rest);
		this.now = [...this.rest];
		this.speed = this.now.map(() => 0);
		this.canvas.width = LIP_PART.box[2] * DETAIL;
		this.canvas.height = LIP_PART.box[3] * DETAIL;
	}

	/** 往 `mix` 那个样子走一步；不回弹。 */
	pull(mix: LipMix, stiff: number, step: number): void {
		const { now, speed, rest } = this;
		const aims = Object.entries(mix).flatMap(([name, share]) => {
			const shape = this.shapes.get(name);
			return shape && share ? [{ shape, share }] : [];
		});
		const damp = 2 * Math.sqrt(stiff);
		for (let i = 0; i < now.length; i++) {
			const from = rest[i] ?? 0;
			let to = from;
			for (const { shape, share } of aims)
				to += share * ((shape[i] ?? from) - from);
			const at = now[i] ?? 0;
			const v =
				(speed[i] ?? 0) + ((to - at) * stiff - (speed[i] ?? 0) * damp) * step;
			speed[i] = v;
			now[i] = at + v * step;
		}
	}

	/** 嘴角、唇线还在动：这时要多画几帧。 */
	get moving(): boolean {
		return this.speed.slice(0, 12).some((v) => Math.abs(v) > 1);
	}

	/** 把画布画成现在的样子，返回画到第几张；没变就不重画。 */
	refresh(): number {
		const { now, shown } = this;
		if (now.some((n, i) => !(Math.abs(n - (shown[i] ?? Number.NaN)) <= SAME))) {
			this.shown = [...now];
			this.drawn++;
			this.paint();
		}
		return this.drawn;
	}

	private paint(): void {
		const ctx = this.canvas.getContext("2d");
		if (!ctx) return;
		const n = (i: number) => this.now[i] ?? 0;
		const colour = (i: number) =>
			`rgb(${[0, 1, 2].map((j) => Math.round(Math.min(255, Math.max(0, n(i + j))))).join(",")})`;
		const [left, top, width, height] = LIP_PART.box;
		ctx.setTransform(DETAIL, 0, 0, DETAIL, -left * DETAIL, -top * DETAIL);
		ctx.clearRect(left, top, width, height);

		const line = new Path2D();
		line.moveTo(-n(0), n(1));
		line.bezierCurveTo(-n(2), n(3), -n(4), n(5), 0, n(6));
		line.bezierCurveTo(n(4), n(5), n(2), n(3), n(0), n(1));
		line.bezierCurveTo(n(7), n(8), n(9), n(10), 0, n(11));
		line.bezierCurveTo(-n(9), n(10), -n(7), n(8), -n(0), n(1));
		line.closePath();

		ctx.save();
		ctx.clip(line);
		ctx.fillStyle = colour(22);
		ctx.fillRect(left, top, width, height);
		for (const [at, fill] of [
			[12, 25],
			[15, 28],
		] as const) {
			ctx.fillStyle = colour(fill);
			ctx.beginPath();
			ctx.ellipse(
				0,
				n(at),
				Math.max(0, n(at + 1)),
				Math.max(0, n(at + 2)),
				0,
				0,
				Math.PI * 2,
			);
			ctx.fill();
		}
		ctx.restore();

		ctx.strokeStyle = colour(19);
		ctx.lineWidth = n(18);
		ctx.lineJoin = "round";
		ctx.lineCap = "round";
		ctx.stroke(line);
	}
}
