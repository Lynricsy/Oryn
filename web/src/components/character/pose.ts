/** 某个动作在某一刻的姿势：一组数字，由 `rig.ts` 画出来；两个姿势可以直接按数字过渡。 */
import { clamp, cos, ease, envelope, mix, PI, sin, trackAt } from "./curve";
import {
	type CharacterAction,
	HOLD,
	MOVES_FROM,
	type Moves,
	ONCE,
	type Rig,
	STAGE,
} from "./format";
import { lifeAt, NO_LIFE } from "./life";

/** 全部是数字，换动作时逐项过渡。 */
export interface PoseNumbers {
	/** 身体：上下、压扁拉长、左右倾、离开台面的高度。 */
	by: number;
	sq: number;
	lean: number;
	jump: number;
	/** 头：平移与歪头角度。 */
	hx: number;
	hy: number;
	hr: number;
	/** 眼睛：睁开多少、左眼单独眯、笑弯、睁大、视线。 */
	eo: number;
	eoL: number;
	hap: number;
	wide: number;
	lx: number;
	ly: number;
	/** 嘴：张开、宽窄、嘴角（负为下弯）。 */
	mo: number;
	mw: number;
	mc: number;
	/** 眉毛：显不显、往里皱、抬高。 */
	br: number;
	ba: number;
	bh: number;
	/** 两只手：位置、角度、平放程度、手肘往外鼓多少。 */
	Lx: number;
	Ly: number;
	Rx: number;
	Ry: number;
	lr: number;
	rr: number;
	lf: number;
	rf: number;
	bl: number;
	bR: number;
	ear: number;
	earSide: number;
	tail: number;
	/** 道具：1 是完全拿出来。 */
	lap: number;
	book: number;
	page: number;
	term: number;
	scope: number;
	plane: number;
	fly: number;
	cup: number;
	steam: number;
	tip: number;
	/** 小符号：睡着的 z、彩纸、汗、眼泪、招手线。 */
	zzz: number;
	conf: number;
	sweat: number;
	tear: number;
	wave: number;
}
/** 角色自己的一个部件：平移、转动、缩放、透明度。 */
interface OwnMove {
	x: number;
	y: number;
	r: number;
	s: number;
	o: number;
}
export interface Pose extends PoseNumbers {
	/** 这个动作开始了多久（毫秒），不参与过渡。 */
	t: number;
	own: Readonly<Record<string, OwnMove>>;
	action: CharacterAction;
	/** 正从哪个动作过渡来、过渡到哪了。 */
	was?: CharacterAction;
	k?: number;
}
export interface Look {
	x: number;
	y: number;
	/** 1 = 正看着鼠标，自己的视线游走让开。 */
	on: number;
}
const AHEAD: Look = { x: 0, y: 0, on: 0 };
const STILL: OwnMove = { x: 0, y: 0, r: 0, s: 1, o: 1 };

function rest(rig: Rig): PoseNumbers {
	const [l, r] = rig.hands;
	return {
		by: 0,
		sq: 1,
		lean: 0,
		jump: 0,
		hx: 0,
		hy: 0,
		hr: 0,
		eo: 1,
		eoL: 0,
		hap: 0,
		wide: 0,
		lx: 0,
		ly: 0,
		mo: 0,
		mw: 1,
		mc: 1,
		br: 0,
		ba: 0,
		bh: 0,
		Lx: l[0],
		Ly: l[1],
		Rx: r[0],
		Ry: r[1],
		lr: 0,
		rr: 0,
		lf: 1,
		rf: 1,
		bl: 1,
		bR: 1,
		ear: 0,
		earSide: 0,
		tail: 0,
		lap: 0,
		book: 0,
		page: 0,
		term: 0,
		scope: 0,
		plane: 0,
		fly: 0,
		cup: 0,
		steam: 0,
		tip: 0,
		zzz: 0,
		conf: 0,
		sweat: 0,
		tear: 0,
		wave: 0,
	};
}

/** 头上一点经过低头、歪头之后落在哪（手要够得着它）。 */
function onHead(p: PoseNumbers, rig: Rig, x: number, y: number) {
	if (rig.pack.onePiece) {
		const a = ((p.hr * 0.55 + p.lean) * PI) / 180;
		const dx = x - STAGE.width / 2;
		const dy = (y - STAGE.table) * (1 - p.hy * 0.0055);
		return [
			STAGE.width / 2 + dx * cos(a) - dy * sin(a) + p.hx * 0.5,
			STAGE.table + dx * sin(a) + dy * cos(a) + p.jump,
		] as const;
	}
	const [px, py] = rig.neck;
	const a = ((p.hr + p.lean) * PI) / 180;
	const dx = x - px;
	const dy = y - py;
	return [
		px + dx * cos(a) - dy * sin(a) + p.hx,
		py + dx * sin(a) + dy * cos(a) + p.hy + p.by + p.jump,
	] as const;
}

type Act = (p: PoseNumbers, t: number, rig: Rig) => void;

/** 敲键盘；`edit` 更快，敲一阵停下来看一眼。 */
const typing =
	(speed: number, stops: boolean): Act =>
	(p, t) => {
		const s = t / 1000;
		const beat = s * 9.5 * speed;
		const on = stops && t % 4200 > 3300 ? 0 : 1;
		Object.assign(p, {
			lap: 1,
			hy: 4 + sin(beat / 2) * 0.5,
			hr: on ? 0 : 4,
			Lx: 141 + sin(s * 2.1) * 4 * on,
			Rx: 199 + sin(s * 1.7) * 4 * on,
			Ly: 190 - Math.max(0, sin(beat)) * 6 * on,
			Ry: 190 - Math.max(0, sin(beat + PI)) * 6 * on,
			tail: sin(s * 2.4) * 5,
			lx: sin(s * 1.3) * 1.8,
			ly: on ? 2.6 : -1.5,
			mc: 0.55,
			br: on ? 0 : 0.9,
			bh: on ? 0 : 1.5,
		});
	};

const ACTS: Partial<Record<CharacterAction, Act>> = {
	run: typing(0.6, false),
	edit: typing(1, true),
	// 一行行往下看，看完翻一页
	read(p, t) {
		const at = (t % 3600) / 3600;
		const turn = clamp((at - 0.72) / 0.24);
		Object.assign(p, {
			book: 1,
			page: turn,
			hy: 5,
			hr: mix(-3, 3, ease(at / 0.72)) * (1 - turn),
			lx: turn ? mix(2.5, -2.5, turn) : (((at / 0.72) * 3) % 1) * 5 - 2.5,
			ly: 3,
			mc: 0.45,
			Lx: 118,
			Ly: 186,
			Rx: 222 - sin(turn * PI) * 34,
			Ry: 186 - sin(turn * PI) * 12,
			lf: 0.35,
			rf: 0.35,
			lr: 24,
			rr: -24,
		});
	},
	// 托着下巴盯屏幕，手指偶尔敲一下，隔一阵抬头
	shell(p, t, rig) {
		const s = t / 1000;
		const at = t % 5200;
		const up = at > 4300;
		Object.assign(p, {
			term: 1,
			hy: up ? 5 : 9,
			hx: -3,
			hr: -4 + sin(s * 0.7),
			lx: sin(s * 3.1) * 2.6,
			ly: 2.8,
			eo: Math.min(p.eo, 0.86),
			wide: up ? 0.35 : 0,
			mc: up ? 1 : 0.1,
			br: up ? 0.9 : 0.7,
			ba: up ? 0 : -0.35,
			bh: up ? 2 : -1,
			Lx: rig.mouth[0] - 27,
			Ly: rig.mouth[1] + 28 + sin(s * 1.65),
			lf: 0.15,
			lr: 18,
			Rx: 214,
			Ry: 203 - (at % 700 < 110 ? 5 : 0),
		});
	},
	// 举着望远镜左右看
	web(p, t, rig) {
		const s = t / 1000;
		const sweep = sin(s * 1.15);
		Object.assign(p, {
			scope: 1,
			hr: -2 + sweep * 3.5,
			hx: sweep * 3 - 3,
			lean: sweep * 1.2,
			eoL: 1,
			mo: 0.16 + 0.1 * sin(s * 2.3),
			tail: sin(s * 3) * 6,
		});
		const [x, y] = onHead(p, rig, rig.eyes[1][0] + 36, rig.eyes[1][1] + 2);
		Object.assign(p, { Rx: x, Ry: y + 9, rf: 0, rr: -14, bR: 1.7 });
	},
	// 抬手把纸飞机扔出去，目送一会儿，再拿一架
	call(p, t) {
		const at = (t % 3400) / 3400;
		const back = ease(at / 0.2) * (1 - ease((at - 0.2) / 0.08));
		const out = ease((at - 0.2) / 0.1) * (1 - ease((at - 0.55) / 0.3));
		Object.assign(p, {
			fly: clamp((at - 0.27) / 0.5),
			plane: at < 0.92 ? 1 : 1 - (at - 0.92) / 0.08,
			Rx: 236 + back * 8 + out * 30,
			Ry: 158 - back * 24 - out * 2,
			rf: 0,
			rr: -12 + out * 30,
			lean: (out - back) * 2.4,
			lx: 1 + out * 2.4,
			ly: -1.6,
			hx: -2,
			hr: -back * 5 - 1 + out * 2,
			mo: 0.2 + out * 0.55,
			br: 0.8,
			bh: 1.5 + out * 2,
		});
	},
	think(p, t, rig) {
		const s = t / 1000;
		Object.assign(p, {
			hr: -5 + sin(s * 0.9) * 2,
			hx: -3,
			lx: 2.4 + sin(s * 0.9) * 0.6,
			ly: -3,
			mc: 0.05,
			mw: 0.7,
			br: 0.85,
			ba: 0.15,
			bh: 1.6,
		});
		const [x, y] = onHead(p, rig, rig.mouth[0] + 19, rig.mouth[1] + 24);
		// 手指在下巴上点两下，停一会儿
		const tap =
			Math.floor(s / 0.5) % 4 === 0 ? sin(((s % 0.5) / 0.5) * PI) * 4 : 0;
		Object.assign(p, { Rx: x, Ry: y - tap, rf: 0.1, rr: -26 });
	},
	// 招招手，歇一会儿再招
	wait(p, t) {
		const s = t / 1000;
		const w = sin(s * 6.4);
		const on = t % 4600 < 2700 ? 1 : 0.15;
		Object.assign(p, {
			hr: -4 + sin(s * 1.8) * 1.8,
			hx: -2,
			br: 0.9,
			bh: 2,
			ba: 0.25,
			mo: 0.5,
			wave: on,
			Rx: 262 + w * 7 * on,
			Ry: 122 + Math.abs(w) * 2,
			rf: 0,
			rr: 8 + w * 15 * on,
			tail: sin(s * 3.2) * 7,
		});
	},
	// 抱头
	err(p, t, rig) {
		const s = t / 1000;
		Object.assign(p, {
			hy: 8,
			hx: t < 700 ? sin(t / 38) * (1 - t / 700) * 2.6 : 0,
			hr: -2 + sin(s * 0.9),
			sq: 0.985,
			ear: 24,
			tail: -8,
			mc: -1,
			br: 1,
			ba: 1,
			lx: sin(s * 0.8) * 1.6,
			ly: 2.6,
			eo: Math.min(p.eo, 0.82),
			sweat: 1,
		});
		const y = rig.eyes[1][1] - 22;
		const l = onHead(p, rig, rig.cx - 74, y);
		const r = onHead(p, rig, rig.cx + 74, y);
		Object.assign(p, {
			Lx: l[0],
			Ly: l[1],
			Rx: r[0],
			Ry: r[1],
			lf: 0,
			rf: 0,
			lr: 34,
			rr: -34,
			bl: 2.6,
			bR: 2.6,
		});
	},
	// 举手蹦几下，撒彩纸
	done(p, t) {
		const e = envelope(t, 200, 2100, 2600);
		const hop = t < 2100 ? Math.abs(sin((t / 520) * PI)) : 0;
		const w = sin((t / 1000) * 12);
		Object.assign(p, {
			hap: ease(t / 160) * (1 - ease((t - 2300) / 260)),
			eo: 1,
			mo: 0.9 * e,
			conf: clamp(t / 2300),
			jump: -hop * 11 * e,
			sq: 1 + (hop - 0.5) * 0.035 * e,
			hr: w * 2.4 * e,
			ear: -8 * hop * e,
			tail: w * 9 * e,
			Lx: mix(p.Lx, 84 + w * 5, e),
			Ly: mix(p.Ly, 116, e),
			Rx: mix(p.Rx, 256 + w * 5, e),
			Ry: mix(p.Ry, 116, e),
			lf: 1 - e,
			rf: 1 - e,
			lr: -16 * e,
			rr: 16 * e,
			bl: 1.4,
			bR: 1.4,
		});
	},
	stretch(p, t) {
		const e = envelope(t, 900, 2300, 3400);
		const shake =
			t < 2300 ? sin((t / 1000) * 26) * 0.7 * clamp((t - 1000) / 300) : 0;
		Object.assign(p, {
			sq: 1 + 0.055 * e,
			hy: -4 * e,
			hr: -5 * e,
			hap: e > 0.45 ? 1 : 0,
			mc: mix(1, 0.4, e),
			mw: 1 - 0.25 * e,
			ear: 10 * e,
			tail: 12 * e,
			Lx: mix(p.Lx, 60 + shake, e),
			Ly: mix(p.Ly, 74, e),
			Rx: mix(p.Rx, 280 + shake, e),
			Ry: mix(p.Ry, 60, e),
			lf: 1 - e,
			rf: 1 - e,
			lr: -34 * e,
			rr: 34 * e,
			bl: 0.7,
			bR: 0.7,
		});
	},
	// 端起来，喝一口，放下
	sip(p, t, rig) {
		const up = ease(t / 700) * (1 - ease((t - 4500) / 650));
		const drink = ease((t - 1500) / 500) * (1 - ease((t - 3100) / 500));
		Object.assign(p, {
			cup: up,
			steam: up * (1 - drink),
			tip: drink,
			hr: -4 * drink,
			hy: 1 - 3 * drink,
			hap: drink > 0.6 ? 1 : 0,
			lx: 0.6,
			ly: up * (1 - drink) * 2.4,
		});
		const [x, y] = onHead(p, rig, rig.mouth[0] + 4, rig.mouth[1] + 13);
		Object.assign(p, {
			Rx: mix(p.Rx, mix(214, x + 25, drink), up),
			Ry: mix(p.Ry, mix(184, y + 8, drink), up),
			rf: 1 - up,
			rr: -20 * up,
		});
	},
	yawn(p, t, rig) {
		const e = envelope(t, 800, 1900, 2700);
		Object.assign(p, {
			mo: e * 1.7,
			mw: 1 + 0.35 * e,
			eo: mix(p.eo, 0.06, e),
			hr: -5 * e,
			hy: -3 * e,
			br: 0.7 * e,
			bh: 3 * e,
			ba: 0.4 * e,
			tear: e,
			ear: 12 * e,
		});
		const [x, y] = onHead(p, rig, rig.mouth[0] + 26, rig.mouth[1] + 22);
		Object.assign(p, {
			Rx: mix(p.Rx, x, e),
			Ry: mix(p.Ry, y + sin((t / 1000) * 8) * 1.5, e),
			rf: 1 - e,
			rr: -24 * e,
		});
	},
	sleep(p, t) {
		const breath = sin((t / 1000) * 1.05);
		const twitch = t % 6300;
		Object.assign(p, {
			hy: 27 + breath * 1.7,
			hr: -9,
			hx: -4,
			by: breath * 1.2 + 1.2,
			sq: 1 + breath * 0.011,
			eo: 0.05,
			mc: 0.5,
			mw: 0.75,
			zzz: 1,
			ear: 9 - (twitch < 300 ? sin((twitch / 300) * PI) * 9 : 0),
			tail: breath * 2,
			lx: 0,
			ly: 0,
			Lx: 122,
			Rx: 214,
			lr: 6,
			rr: -6,
		});
	},
	poke(p, t) {
		const k = clamp(t / 900);
		const j = sin(k * PI * 3) * (1 - k);
		Object.assign(p, {
			sq: 1 - 0.07 * j,
			hy: 5 * j,
			hr: sin(k * 16) * 4 * (1 - k),
			eo: 1,
			wide: k < 0.42 ? 1 : 0,
			hap: k >= 0.42 && k < 0.95 ? 1 : 0,
			mo: 0.55 * (1 - ease((k - 0.75) / 0.25)),
			ear: -14 * (1 - k),
		});
	},
};

/** 角色自己的部件在这个动作里怎么动；`head` 直接加到头上。 */
function ownMoves(
	p: PoseNumbers,
	moves: Moves | undefined,
	action: CharacterAction,
	t: number,
): Record<string, OwnMove> {
	const own: Record<string, OwnMove> = {};
	if (!moves) return own;
	const ms = clamp(moves.ms ?? 1200, 200, 8000);
	const at = (t % ms) / ms;
	const length = ONCE[action];
	// 只播一遍的动作，最后一小段收回原位
	const keep = length ? 1 - ease((clamp(t / length) - 0.88) / 0.12) : 1;
	for (const [id, move] of Object.entries(moves)) {
		if (typeof move !== "object") continue;
		const x = trackAt(move.x ?? 0, at) * keep;
		const y = trackAt(move.y ?? 0, at) * keep;
		const r = trackAt(move.r ?? 0, at) * keep;
		if (id === "head") {
			p.hx += x;
			p.hy += y;
			p.hr += r;
			continue;
		}
		own[id] = {
			x,
			y,
			r,
			s: mix(1, trackAt(move.s ?? 1, at), keep),
			o: trackAt(move.o ?? 1, at),
		};
	}
	return own;
}

/** `t` 是这个动作开始了多久；`now` 是一直往前走的时间，换动作时不归零；null = 静止，不带轻微动作。 */
export function poseAt(
	rig: Rig,
	action: CharacterAction,
	t: number,
	now: number | null,
	look: Look = AHEAD,
): Pose {
	const p = rest(rig);
	const life = now === null ? NO_LIFE : lifeAt(rig.seed, now);
	const wander = 1 - clamp(look.on);
	const lids = 1 - 0.94 * life.shut;
	p.eo = lids;
	p.lx = look.x * 2.8 + life.lx * wander;
	p.ly = look.y * 2.4 + life.ly * wander;
	p.hr = look.x * 1.6;
	p.hx = look.x * 1.5;
	ACTS[action]?.(p, t, rig);
	// 叠上轻微动作：睡着时不眨眼不张望，动作幅度大时让一让
	const calm = action === "sleep" ? 0.35 : ONCE[action] ? 0.6 : 1;
	if (action !== "sleep") {
		p.by += life.by;
		p.sq *= life.sq;
		if (action !== "poke" && action !== "done") p.eo = Math.min(p.eo, lids);
	}
	p.lean += life.lean * calm;
	p.hr += life.hr * calm;
	p.hx += life.hx * calm;
	p.tail += life.tail * calm;
	if (Math.abs(p.ear) < 0.5) {
		p.ear = life.ear;
		p.earSide = life.earSide;
	} else p.ear += life.ear * 0.5;
	const { moves } = rig.pack;
	const from = MOVES_FROM[action];
	const own = ownMoves(
		p,
		moves?.[action] ?? (from && moves?.[from]),
		action,
		t,
	);
	return { ...p, t, own, action };
}

/** 静止画面：没有轻微动作，停在这个动作最好认的一刻。 */
export const stillPose = (rig: Rig, action: CharacterAction): Pose =>
	poseAt(rig, action, HOLD[action] ?? 0, null);

/** 只往前走的进度：翻页、纸飞机、彩纸。中途换动作时接着走完，不倒回去。 */
const ONE_WAY = ["page", "fly", "conf"] as const;

/** 从 `a` 过渡到 `b`；角色自己的部件也一起过渡。 */
export function blend(a: Pose, b: Pose, k: number): Pose {
	const e = ease(k);
	const out: Pose = { ...b, was: a.action, k: e };
	for (const key of Object.keys(b) as (keyof Pose)[]) {
		if (key === "t" || key === "own" || key === "action") continue;
		if (key === "was" || key === "k") continue;
		out[key] = mix(a[key], b[key], e);
	}
	for (const key of ONE_WAY)
		out[key] = b[key] > 0 || a[key] === 0 ? b[key] : mix(a[key], 1, e);
	const own: Record<string, OwnMove> = {};
	for (const id of new Set([...Object.keys(a.own), ...Object.keys(b.own)])) {
		const u = a.own[id] ?? STILL;
		const v = b.own[id] ?? STILL;
		own[id] = {
			x: mix(u.x, v.x, e),
			y: mix(u.y, v.y, e),
			r: mix(u.r, v.r, e),
			s: mix(u.s, v.s, e),
			o: mix(u.o, v.o, e),
		};
	}
	out.own = own;
	return out;
}
