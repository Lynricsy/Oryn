/** 图层角色的身体：每个动作量是一根弹簧，头发、尾巴、袖子再晚一拍。只算数字，不画。 */
import { type CharacterAction, STAGE } from "../format";
import type { Look } from "../pose";
import type { LayeredPack } from "./format";
import { type Handoff, handoff } from "./handoff";
import { Lips } from "./lips";
import {
	type ArmArt,
	type EyeArt,
	ease,
	type Held,
	HOLD,
	lipStiffness,
	type MouthArt,
	type Numbers,
	smilesOnPoke,
	speak,
	type Wish,
	wish,
} from "./motion";

/** 每秒算 120 步：弹簧在低帧率下也不会散。 */
/** 手尖离嘴多近才算托着腮（画布单位）。 */
const CHIN = 20;
const STEP = 1 / 120;
/** 弹簧硬度；没写的直接到位。 */
const STIFF: Partial<Record<keyof Numbers, number>> = {
	headX: 150,
	headY: 150,
	headR: 120,
	yaw: 90,
	pitch: 90,
	lean: 90,
	squash: 420,
	tail: 60,
	tailLift: 55,
	LX: 220,
	LY: 260,
	LR: 240,
	RX: 220,
	RY: 260,
	RR: 240,
	browY: 260,
	browR: 260,
	earL: 320,
	earR: 320,
	laptop: 150,
	blush: 40,
	book: 150,
	terminal: 150,
	globe: 150,
	sweat: 80,
	lookX: 700,
	lookY: 700,
};
/** 阻尼：小于 1 会冲过头再回来。 */
const DAMP: Partial<Record<keyof Numbers, number>> = {
	squash: 0.42,
	headR: 0.62,
	headX: 0.6,
	headY: 0.62,
	tail: 0.5,
	tailLift: 0.42,
	earL: 0.38,
	earR: 0.38,
	LR: 0.55,
	RR: 0.55,
	laptop: 0.75,
	blush: 1,
	book: 0.75,
	terminal: 0.75,
	globe: 0.75,
	yaw: 0.75,
	pitch: 0.75,
	lookX: 1,
	lookY: 1,
};

class Spring {
	x: number;
	v = 0;
	constructor(x: number) {
		this.x = x;
	}
	pull(to: number, stiff: number, damp: number): void {
		this.v +=
			((to - this.x) * stiff - this.v * 2 * damp * Math.sqrt(stiff)) * STEP;
		this.x += this.v * STEP;
	}
}

/** 换手臂的画：`k` 从 0 走到 1。 */
export interface ArmSwap {
	was: ArmArt | null;
	now: ArmArt;
	k: number;
	pass?: Handoff;
	/** 伸懒腰举起的独立手掌，换图后还要等弹簧落稳。 */
	landing: number;
}
type Side = "L" | "R";

export class Puppet {
	readonly pack: LayeredPack;
	readonly arms: Record<Side, ArmSwap> = {
		L: { was: null, now: "rest", k: 1, landing: 0 },
		R: { was: null, now: "rest", k: 1, landing: 0 },
	};
	eye: EyeArt = "open";
	mouth: MouthArt = "rest";
	/** 角色带唇线时用它画嘴，不换图。 */
	readonly lips: Lips | undefined;
	/** 手扶着哪些还立着的东西：这时平时的手画在前面。 */
	readonly held = new Set<Held>();
	/** 换嘴形走了多少，0 到 1。 */
	mouthK = 1;
	/** 出现了多少秒。 */
	time = 0;
	private readonly seed: number;
	/** 身体画到台面以下多深：跳起来不能超过它，不然底下露空。 */
	private readonly hem: number;
	/** 托腮的手够得到脸；个子矮、脸圆的够不到。 */
	private readonly chin: boolean;
	private readonly passes: Record<
		Side,
		Record<Handoff["pose"], Handoff | undefined>
	>;
	private readonly springs: Record<keyof Numbers, Spring>;
	/** 会弯的部件：根部和尖端各一根弹簧，值是转了多少度。 */
	readonly sway: ReadonlyMap<string, readonly [root: Spring, tip: Spring]>;
	/** 正在做什么。 */
	action: CharacterAction = "idle";
	private since = 0;
	/** 主动闭眼的进度，和自然眨眼分开，动作中途被打断也能从原处睁开。 */
	private closure = 0;
	/** 只在动态笑眼反应中整耳外转；被打断时仍从当前进度渐退。 */
	private turnEars = false;
	private earProgress = 0;
	get earHold(): number {
		return ease(this.earProgress);
	}

	constructor(pack: LayeredPack, seed: number) {
		this.pack = pack;
		this.seed = seed;
		this.lips = pack.mouth && new Lips(pack.mouth);
		const passes = (side: Side) => ({
			wave: handoff(pack, side, "wave"),
			hold: handoff(pack, side, "hold"),
		});
		this.passes = { L: passes("L"), R: passes("R") };
		const [, top, , height] = pack.parts.body?.box ?? [0, 0, 0, 0];
		this.hem = Math.max(0, top + height - STAGE.table - 1);
		const [hand, mouth] = [pack.parts["armR:think"]?.tip, pack.rig.mouth];
		this.chin =
			!!hand && Math.hypot(hand[0] - mouth[0], hand[1] - mouth[1]) < CHIN;
		const numbers = Object.entries(this.want()).filter(
			(e): e is [string, number] => typeof e[1] === "number",
		);
		this.springs = Object.fromEntries(
			numbers.map(([k, v]) => [k, new Spring(v)]),
		) as Record<keyof Numbers, Spring>;
		this.sway = new Map(
			Object.entries(pack.parts)
				.filter(([, p]) => p.bend ?? p.sheet)
				.map(([id]) => [id, [new Spring(0), new Spring(0)]]),
		);
		// 先晃一秒半：一出来头发就已经在动，不是从僵直开始
		this.run(1500);
		this.since = this.time;
	}

	/** 某个动作停住不动的样子。 */
	static still(pack: LayeredPack, action: CharacterAction, seed = 1): Puppet {
		const made = new Puppet(pack, seed);
		made.go(action, true);
		made.run(HOLD[action] ?? HOLD.run ?? 0);
		// 不停在眨眼的半道上；闲着时看前方
		made.springs.lids.x = made.eye === "closed" ? 0 : 1;
		if (action === "idle") made.springs.lookX.x = made.springs.lookY.x = 0;
		return made;
	}

	go(action: CharacterAction, still = false): void {
		const smile = action === "poke" && smilesOnPoke(this.pack.parts);
		if (smile && this.action === "poke") {
			// 快速连点也要播完起手，已经笑起来就从笑眼接着播。
			if (this.elapsed < 230) return;
			if (this.eye === "poke") {
				this.since = this.time - 0.26;
				return;
			}
		}
		this.turnEars = smile && !still;
		this.action = action;
		this.since = this.time;
	}

	run(ms: number, look?: Look): void {
		for (let n = Math.max(1, Math.round(ms / 1000 / STEP)); n > 0; n--)
			this.step(look);
	}

	/** 现在这个动作做了多少毫秒。 */
	get elapsed(): number {
		return (this.time - this.since) * 1000;
	}

	value(name: keyof Numbers): number {
		return this.springs[name].x;
	}
	/** 还在动得明显：这时要多画几帧。 */
	get lively(): boolean {
		const { lids, earL, earR, headR, lookX } = this.springs;
		return (
			(this.action !== "idle" && this.action !== "sleep") ||
			(lids.x < 0.98 && this.closure < 1) ||
			Math.abs(earL.v) + Math.abs(earR.v) > 8 ||
			Math.abs(headR.v) > 12 ||
			Math.abs(lookX.v) > 1.5 ||
			!!this.lips?.moving ||
			this.arms.L.k < 1 ||
			this.arms.R.k < 1
		);
	}

	private want(): Wish {
		return wish(
			this.action,
			this.elapsed,
			this.time * 1000,
			this.seed,
			this.chin,
			this.pack.parts,
		);
	}

	private step(look?: Look): void {
		this.time += STEP;
		const to = this.want();
		this.lips?.pull(
			speak(to, this.action, this.elapsed, this.pack.parts),
			lipStiffness(this.elapsed),
			STEP,
		);
		if (look && look.on > 0) {
			const toward = (from: number, aim: number) =>
				from + (aim - from) * look.on;
			to.lookX = toward(to.lookX, look.x);
			to.lookY = toward(to.lookY, look.y);
			to.yaw = toward(to.yaw, look.x * 0.9);
			to.pitch = toward(to.pitch, look.y * 0.8);
		}
		to.jump = Math.max(to.jump, -this.hem);
		if (to.eye === "closed") {
			this.closure = Math.min(1, this.closure + STEP / 0.15);
		} else if (this.closure) {
			this.closure = Math.max(0, this.closure - STEP / 0.14);
		}
		if (this.closure) to.lids = Math.min(to.lids, 1 - ease(this.closure));

		// 弹簧在背后继续跟随轻微外张的目标，松开时不会弹回原来的大幅收耳。
		if (this.turnEars)
			to.earL = to.earR = 2.5 * (1 - ease(this.elapsed / 1100));
		if (this.turnEars && this.elapsed < 690) {
			this.earProgress = Math.min(1, this.earProgress + STEP / 0.225);
		} else if (this.earProgress) {
			this.earProgress = Math.max(0, this.earProgress - STEP / 0.41);
		}

		const s = this.springs;
		const turnWas = s.headR.x + s.lean.x;
		const slideWas = s.headX.x + s.yaw.x * 3;
		for (const name of Object.keys(s) as (keyof Numbers)[]) {
			const stiff = STIFF[name];
			if (name === "laptop" && this.pack.parts["fx:laptop"])
				s.laptop.pull(to.laptop, 120, 0.8);
			else if (stiff) s[name].pull(to[name], stiff, DAMP[name] ?? 0.72);
			else s[name].x = to[name];
		}
		this.follow(
			(s.headR.x + s.lean.x - turnWas) / STEP,
			(s.headX.x + s.yaw.x * 3 - slideWas) / STEP,
		);
		const { L, R } = this.arms;
		// 捧杯只有一张双手图。若被单侧动作打断，两边必须同时切图，
		// 不能让一边走桌面交接，另一边已经单独举手。
		const paired = to.L === "hold" || L.now === "hold";
		const together = !paired || (L.now === R.now && to.L === to.R);
		const canReverse = !paired || (L.was === R.was && L.k === R.k);
		for (const side of ["L", "R"] as const) {
			const arm = this.arms[side];
			if (arm.now !== to[side]) {
				// 抬手途中收回（或反过来）沿同一条路折返，不从终点重播。
				const reverse = canReverse && arm.pass && arm.was === to[side];
				arm.was = arm.now;
				arm.now = to[side];
				const other =
					arm.was === "rest" ? arm.now : arm.now === "rest" ? arm.was : null;
				arm.pass =
					together && (other === "wave" || other === "hold")
						? this.passes[side][other]
						: undefined;
				arm.k = reverse ? 1 - arm.k : 0;
			}
			if (arm.k < 1) {
				const travel = arm.pass?.pose === "wave" ? 0.36 : arm.pass ? 0.3 : 0.2;
				arm.k = Math.min(1, arm.k + STEP / travel);
				if (arm.k === 1) arm.pass = undefined;
			}
			// 庆祝、招手也用 wave，但收手走的是另一条曲线。记住举手的来源，
			// 被打断时只约束仍要回桌的那一侧，不挡住敲键等主动抬手。
			if (arm.now !== "rest") {
				arm.landing =
					this.action === "stretch" && this.pack.parts[`hand${side}:free`]
						? 1
						: 0;
			} else if (arm.landing && arm.k === 1) {
				const y = s[`${side}Y`];
				const r = s[`${side}R`];
				// 只看位置会在经过零点时提前解锁。把 50ms 内的位移也计入，
				// 剩不到 0.2 个画布单位或度时渐渐放开，不能在下一次回弹时重新锁住。
				const motion = Math.max(
					Math.abs(y.x),
					Math.abs(r.x),
					Math.abs(y.v) / 20,
					Math.abs(r.v) / 20,
				);
				arm.landing =
					this.action !== "stretch" && to[`${side}Y`] !== 0
						? 0
						: Math.min(arm.landing, ease((motion - 0.05) / 0.15));
			}
		}
		this.eye = to.eye;
		// 手里的东西还立着就不松手，不然手会一下跑到后面去
		if (to.grip) this.held.add(to.grip);
		for (const id of this.held)
			if (id !== to.grip && this.springs[id].x < 0.3) this.held.delete(id);
		if (this.mouth !== to.mouth) {
			this.mouth = to.mouth;
			this.mouthK = 0;
		}
		this.mouthK = Math.min(1, this.mouthK + STEP / 0.14);
	}

	/** 软的部件：头和身子转得越快甩得越开，根部先动，尖端晚一拍。 */
	private follow(turning: number, sliding: number): void {
		const s = this.springs;
		for (const [id, [root, tip]] of this.sway) {
			const part = this.pack.parts[id];
			const f = part?.bend ?? part?.sheet;
			if (!part || !f) continue;
			// 每个部件的相位不同，不会一起晃
			const phase = (part.box[0] * 0.037 + part.box[1] * 0.021) % 6;
			const lag =
				part.on === "head"
					? -turning * 0.075 - sliding * 0.11
					: -s.lean.v * 0.2;
			const drift =
				Math.sin(this.time * 1.17 + phase) * 0.9 +
				Math.sin(this.time * 0.61 + phase * 2.1) * 0.8 +
				s.wind.x * 0.5;
			let to = lag * (f.soft ?? 1) + drift * (f.idle ?? 1);
			if (part.bend?.drive) to += s[part.bend.drive].x * (part.bend.gain ?? 1);
			if (part.bend?.lift) to += s.tailLift.x * part.bend.lift;
			const stiff = f.k ?? 70;
			root.pull(to, stiff, f.z ?? 0.34);
			tip.pull(root.x * 1.25, stiff * 0.42, 0.3);
		}
	}
}
