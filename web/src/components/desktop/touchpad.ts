/**
 * 触屏手势：整块画面当触控板用，手指落在哪里都不影响指针在哪里。
 * - 单指滑移动指针；点一下按左键，抬手就发，不等第二下（连点两下是两次点击，远端自己认成双击）。
 * - 按住 {@link HOLD_MS} 再抬手是右键；再滑是拖动。抬手后 {@link DROP_MS} 内放回来接着拖，手指到了屏幕边也拖得完。
 * - 双指先定下是滚动还是放大，一次手势中途不换。
 * - 任何打断（系统手势、断线、交还）都松开按着的键。
 * 只看不操作时（`live` 为假）没有点击与拖动，单指滑只用来看别处。
 */

const SLOP = 6;
export const HOLD_MS = 500;
export const DROP_MS = 450;
/** 双指走出这么远才判定是滚动还是放大 */
const PINCH_SLOP = 14;
const PAN_SLOP = 10;
/** 每滑过这么远滚一格 */
export const SCROLL_STEP = 24;

export const LEFT = 1;
export const RIGHT = 4;

export interface PadHost {
	/** 手指滑过的距离，屏幕像素 */
	move(dx: number, dy: number): void;
	/** 按着的键变了：0 = 全松开 */
	buttons(mask: number): void;
	/** 滚几格：正数往下、往右 */
	scroll(x: number, y: number): void;
	/** 相对手势开始时的倍数；`done` = 手势结束 */
	zoom(factor: number, done: boolean): void;
	/** 按住够久了：给一下震动 */
	held(): void;
}

type Point = { x: number; y: number };
type Mode =
	| "none"
	| "point"
	| "held"
	| "drag"
	| "two"
	| "zoom"
	| "scroll"
	| "pan";

const middle = (a: Point, b: Point): Point => ({
	x: (a.x + b.x) / 2,
	y: (a.y + b.y) / 2,
});
const apart = (a: Point, b: Point): number => Math.hypot(a.x - b.x, a.y - b.y);

export class TouchPad {
	private readonly points = new Map<number, Point>();
	private mode: Mode = "none";
	private live = false;
	private moved = 0;
	private pressed = false;
	private hold: ReturnType<typeof setTimeout> | undefined;
	private drop: ReturnType<typeof setTimeout> | undefined;
	private from = { gap: 1, mid: { x: 0, y: 0 } };
	private scrolled: Point = { x: 0, y: 0 };
	private factor = 1;

	private readonly host: PadHost;

	constructor(host: PadHost) {
		this.host = host;
	}

	down(id: number, x: number, y: number, live: boolean) {
		this.points.set(id, { x, y });
		clearTimeout(this.hold);
		if (this.points.size === 1) {
			this.live = live;
			this.moved = 0;
			if (this.drop !== undefined) {
				// 刚放手又放回来：同一次拖动接着走
				clearTimeout(this.drop);
				this.drop = undefined;
				this.mode = "drag";
				return;
			}
			this.mode = "point";
			if (live)
				this.hold = setTimeout(() => {
					if (this.mode !== "point" || this.moved >= SLOP) return;
					this.mode = "held";
					this.host.held();
				}, HOLD_MS);
			return;
		}
		// 第二根手指：放下正拖着的东西
		this.release();
		if (this.points.size !== 2) return;
		const [a, b] = [...this.points.values()] as [Point, Point];
		this.mode = "two";
		this.from = { gap: Math.max(1, apart(a, b)), mid: middle(a, b) };
		this.scrolled = this.from.mid;
	}

	move(id: number, x: number, y: number) {
		const old = this.points.get(id);
		if (!old) return;
		this.points.set(id, { x, y });
		const { mode } = this;
		if (mode === "point" || mode === "held" || mode === "drag") {
			const dx = x - old.x;
			const dy = y - old.y;
			this.moved += Math.hypot(dx, dy);
			if (this.moved < SLOP) return;
			if (mode === "held") this.mode = "drag";
			if (this.mode === "drag" && !this.pressed) {
				this.pressed = true;
				this.host.buttons(LEFT);
			}
			this.host.move(dx, dy);
			return;
		}
		if (this.points.size !== 2) return;
		const [a, b] = [...this.points.values()] as [Point, Point];
		const gap = apart(a, b);
		const mid = middle(a, b);
		if (mode === "two") {
			const spread = Math.abs(gap - this.from.gap);
			const went = apart(mid, this.from.mid);
			if (spread > PINCH_SLOP && spread > went) this.mode = "zoom";
			// 只看时没有滚动，双指滑也是看别处
			else if (went > PAN_SLOP) this.mode = this.live ? "scroll" : "pan";
		}
		if (this.mode === "zoom") {
			this.factor = gap / this.from.gap;
			this.host.zoom(this.factor, false);
		} else if (this.mode === "scroll") {
			// 内容跟着手指走：手指往上，页面往下滚
			const sx = Math.trunc((this.scrolled.x - mid.x) / SCROLL_STEP);
			const sy = Math.trunc((this.scrolled.y - mid.y) / SCROLL_STEP);
			if (sx === 0 && sy === 0) return;
			this.scrolled = {
				x: this.scrolled.x - sx * SCROLL_STEP,
				y: this.scrolled.y - sy * SCROLL_STEP,
			};
			this.host.scroll(sx, sy);
		} else if (this.mode === "pan") {
			this.host.move(mid.x - this.scrolled.x, mid.y - this.scrolled.y);
			this.scrolled = mid;
		}
	}

	up(id: number) {
		if (!this.points.delete(id)) return;
		clearTimeout(this.hold);
		if (this.mode === "zoom") this.host.zoom(this.factor, true);
		if (this.points.size > 0) {
			// 剩下的那根手指不接着移动指针
			this.mode = "none";
			return;
		}
		const { mode } = this;
		this.mode = "none";
		if (mode === "drag" && this.pressed)
			this.drop = setTimeout(() => {
				this.drop = undefined;
				this.release();
			}, DROP_MS);
		else if (mode === "held") this.click(RIGHT);
		else if (mode === "point" && this.live && this.moved < SLOP)
			this.click(LEFT);
	}

	/** 打断：松开按着的键，忘掉还在屏幕上的手指。 */
	cancel() {
		clearTimeout(this.hold);
		clearTimeout(this.drop);
		this.drop = undefined;
		this.points.clear();
		this.mode = "none";
		this.release();
	}

	private click(button: number) {
		this.host.buttons(button);
		this.host.buttons(0);
	}

	private release() {
		if (!this.pressed) return;
		this.pressed = false;
		this.host.buttons(0);
	}
}
