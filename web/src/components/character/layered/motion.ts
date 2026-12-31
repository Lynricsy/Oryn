/** 图层角色的动作：某个动作在某一刻想要的姿势。真正的位置由 `puppet.ts` 里的弹簧追上去。 */
import type { CharacterAction } from "../format";
import type { LayeredPack, LipName } from "./format";

const { PI, sin } = Math;
const clamp = (v: number) => Math.min(1, Math.max(0, v));
const mix = (a: number, b: number, k: number) => a + (b - a) * k;
export const ease = (v: number) => {
	const k = clamp(v);
	return k * k * (3 - 2 * k);
};
/** 冲过头一点再回来。 */
export const overshoot = (v: number) => {
	const k = clamp(v) - 1;
	return 1 + 2.2 * k ** 3 + 1.2 * k ** 2;
};
/** 起、停、收：`a` 毫秒内起来，`b` 开始收，`end` 收完。 */
const hold = (t: number, a: number, b: number, end: number) =>
	ease(t / a) * (1 - ease((t - b) / (end - b)));
/** 固定的随机数：同一个种子、同一个序号总是同一个值。 */
export const noise = (seed: number, i: number) => {
	const v = sin(seed * 91.7 + i * 127.1 + 11.3) * 43758.5453;
	return v - Math.floor(v);
};
/** 间隔带随机的节拍：现在在第几拍、这一拍开始了多久。 */
function beatOf(seed: number, t: number, base: number, spread: number) {
	const start = (j: number) => j * base + noise(seed, j) * spread;
	let i = Math.floor(t / base);
	if (t < start(i)) i--;
	return { i, at: t - start(i) };
}

export type EyeArt = "open" | "closed" | "happy" | "sad" | "wince" | "poke";
export type MouthArt = "rest" | "open" | "sad" | "o";
export type Held = "book" | "globe" | "terminal";
export type ArmArt = "rest" | "wave" | "think" | "hold" | "cover";

/** 姿势里的数字；手臂的 X、Y、R 是平移和转角。 */
export interface Numbers {
	headX: number;
	headY: number;
	headR: number;
	yaw: number;
	pitch: number;
	lean: number;
	breath: number;
	/** 往上是负的。 */
	jump: number;
	squash: number;
	/** 睁多大，1 是平时。 */
	lids: number;
	blush: number;
	lookX: number;
	lookY: number;
	browY: number;
	browR: number;
	earL: number;
	earR: number;
	tail: number;
	tailLift: number;
	wind: number;
	LX: number;
	LY: number;
	LR: number;
	RX: number;
	RY: number;
	RR: number;
	/** 桌上的东西：0 收在台面下，1 立在桌上。 */
	laptop: number;
	book: number;
	terminal: number;
	globe: number;
	/** 翻页走到哪，0 到 1。 */
	page: number;
	/** 纸飞机：拿在手里是 0，飞远是 1；没有是 -1。 */
	plane: number;
	sleepy: number;
	sweat: number;
	dots: number;
	/** 庆祝了多少毫秒；没在庆祝是 -1。 */
	confetti: number;
}
export interface Wish extends Numbers {
	eye: EyeArt;
	mouth: MouthArt;
	L: ArmArt;
	R: ArmArt;
	/** 平时放在桌上的手，挪到哪样东西前面扶着。 */
	grip: Held | null;
}

const REST: Wish = {
	headX: 0,
	headY: 0,
	headR: 0,
	yaw: 0,
	pitch: 0,
	lean: 0,
	breath: 0,
	jump: 0,
	squash: 0,
	lids: 1,
	blush: 0,
	lookX: 0,
	lookY: 0,
	browY: 0,
	browR: 0,
	earL: 0,
	earR: 0,
	tail: 0,
	tailLift: 0,
	wind: 0,
	LX: 0,
	LY: 0,
	LR: 0,
	RX: 0,
	RY: 0,
	RR: 0,
	laptop: 0,
	book: 0,
	terminal: 0,
	globe: 0,
	page: 0,
	plane: -1,
	sleepy: 0,
	sweat: 0,
	dots: 0,
	confetti: -1,
	eye: "open",
	mouth: "rest",
	L: "rest",
	R: "rest",
	grip: null,
};

export const ONCE: Partial<Record<CharacterAction, number>> = {
	done: 3000,
	stretch: 3600,
	sip: 5600,
	poke: 1100,
};
/** 终端上一轮命令跑多久。 */
export const SHELL_MS = 4200;
/** 不动的时候停在哪一刻（毫秒）。 */
export const HOLD: Partial<Record<CharacterAction, number>> = {
	run: 1500,
	read: 1500,
	shell: 3300,
	call: 300,
	wait: 1330,
	err: 1600,
	done: 700,
	think: 1600,
	stretch: 1700,
	sip: 2700,
	sleep: 4000,
	poke: 260,
};

/** 各嘴型占多少，剩下的归平时的嘴。 */
export type LipMix = Partial<Record<Exclude<LipName, "rest">, number>>;

/** `a` 到 `b` 起来，`c` 到 `d` 收完。 */
const span = (t: number, a: number, b: number, c: number, d: number) =>
	ease((t - a) / (b - a)) * (1 - ease((t - c) / (d - c)));

/** 嘴追得多紧：刚换动作时软一点，被打断也不会一下跳过去。 */
export const lipStiffness = (t: number) => mix(420, 1500, ease(t / 320));

/** 两只笑眼成对提供才切换反应，旧包继续用挤眼动作。 */
export const smilesOnPoke = (parts?: LayeredPack["parts"]) =>
	!!(parts?.["eye0:poke"] && parts["eye1:poke"]);

/** 有唇线的角色这一刻嘴要什么样。要和嘴对上的眼睛、杯子也在这里改 `p`；没有唇线的角色不经过这里。 */
export function speak(
	p: Wish,
	action: CharacterAction,
	t: number,
	parts?: LayeredPack["parts"],
): LipMix {
	if (action === "run" && parts?.["fx:laptop"])
		return { o: span(t % 5200, 4320, 4480, 5000, 5180) };
	const s = t / 1000;
	switch (action) {
		case "wait": {
			// 一声短，一声长
			const at = t % 4400;
			const call = (from: number, to: number) =>
				ease((at - from) / 190) *
				(1 - 0.38 * ease((at - from - 260) / 420)) *
				(1 - ease((at - to + 260) / 260));
			const long = call(1060, 2480) * (0.95 + 0.1 * sin((at - 1060) / 130));
			return { open: Math.max(call(60, 990), long) };
		}
		case "err":
			return { sad: 0.93 + 0.07 * sin(s * 7.3) * sin(s * 0.9) };
		case "done":
			return { open: span(t, 40, 180, 2540, 2800) * (0.9 - p.jump * 0.011) };
		case "think": {
			const press = span(t % 4600, 2700, 2900, 3600, 3820);
			return { o: (1 - press) * (0.92 + 0.13 * sin(s * 1.7)), press };
		}
		case "stretch":
			// 哈欠由小到大再收回，嘴收好了才睁眼
			return {
				o: Math.max(
					span(t, 220, 440, 560, 1300),
					span(t, 2150, 2700, 2760, 2960),
				),
				yawn: span(t, 520, 1400, 2100, 2760) * (1 + 0.035 * sin(s * 27)),
			};
		case "sip": {
			// 抿着杯沿喝两小口，放下杯子抿一下，再舒一口气
			const gulp = t > 2080 && t < 3240 ? sin(((t - 2080) / 580) * PI) ** 2 : 0;
			p.LY -= 0.5 * gulp;
			p.RY -= 0.5 * gulp;
			if (t >= 3300 && t < 4900) p.eye = "happy";
			return {
				purse: span(t, 1500, 1860, 3330, 3540) * (1 - 0.12 * gulp),
				press: span(t, 3360, 3560, 3760, 3920),
				open:
					ease((t - 3880) / 220) *
					(1 - 0.4 * ease((t - 4180) / 380)) *
					(1 - ease((t - 4570) / 290)),
			};
		}
		case "poke":
			if (smilesOnPoke(parts)) {
				// 轻轻吸气，笑起来，再接回原来的睁眼笑。
				return {
					o: 0.85 * span(t, 0, 100, 160, 285),
					open:
						span(t, 180, 320, 950, 1130) *
						mix(0.64, 0.9, ease((t - 640) / 150)),
				};
			}
			return {
				sad: 1 - ease((t - 600) / 120),
				open: 0.9 * span(t, 640, 790, 950, 1130),
			};
		default:
			return p.mouth === "rest" ? {} : { [p.mouth]: 1 };
	}
}

/** 一直都在的轻微动作：呼吸、起伏、眨眼、耳朵、视线，各走各的节奏。 */
function life(seed: number, t: number): Partial<Wish> & { shut: number } {
	const s = t / 1000 + seed * 17;
	const breath = sin(s * 1.62 + 0.9 * sin(s * 0.137 + seed));

	const blinkAt = (x: number) =>
		x > 0 && x < 190 ? sin((x / 190) * PI) ** 0.7 : 0;
	const blink = beatOf(seed + 1, t, 4000, 2400);
	const twice = noise(seed + 2, blink.i) < 0.22;

	const ear = beatOf(seed + 3, t, 6800, 3800);
	const flick =
		ear.at < 460 ? sin((ear.at / 460) * PI * 2) * 5.5 * (1 - ear.at / 460) : 0;
	const side = noise(seed + 5, ear.i);

	const gaze = beatOf(seed + 6, t, 3600, 2200);
	const aim = (i: number) =>
		noise(seed + 7, i) < 0.45
			? ([0, 0] as const)
			: ([
					(noise(seed + 8, i) - 0.5) * 2,
					(noise(seed + 9, i) - 0.55) * 1.5,
				] as const);
	const [x0, y0] = aim(gaze.i - 1);
	const [x1, y1] = aim(gaze.i);
	const quick = ease(gaze.at / 240);
	// 眼睛先到，头慢慢跟上
	const slow = ease((gaze.at - 90) / 900);

	return {
		breath: (0.62 + 0.16 * sin(s * 0.21 + seed * 2)) * (breath + 1),
		lean: 0.45 * sin(s * 0.41 + seed) + 0.3 * sin(s * 0.173 + seed * 3),
		headR: 1.1 * sin(s * 0.37 + seed * 1.7) + 0.7 * sin(s * 0.223 + seed * 5),
		tail: 5 * sin(s * 0.93 + 0.8 * sin(s * 0.19)) + 2.4 * sin(s * 0.41 + seed),
		wind: 0.7 * sin(s * 0.83 + seed) + 0.5 * sin(s * 1.31 + 2 * seed),
		shut: Math.max(blinkAt(blink.at), twice ? blinkAt(blink.at - 260) : 0),
		earL: side < 0.65 ? flick : 0,
		earR: side > 0.35 ? flick : 0,
		lookX: mix(x0, x1, quick),
		lookY: mix(y0, y1, quick),
		yaw: mix(x0, x1, slow) * 0.55,
		pitch: mix(y0, y1, slow) * 0.4,
	};
}

/** `t` 是这个动作开始了多久，`alive` 是角色出现了多久；`chin` 是托腮的手够不够得到脸。 */
export function wish(
	action: CharacterAction,
	t: number,
	alive: number,
	seed: number,
	chin = true,
	parts?: LayeredPack["parts"],
): Wish {
	const { shut, ...small } = life(seed, alive);
	const p: Wish = { ...REST, ...small };
	const s = t / 1000;
	// 有大动作时，身子和头的起伏收一点
	const quiet = action === "sleep" ? 0.35 : ONCE[action] ? 0.55 : 1;
	p.lean *= quiet;
	p.headR *= quiet;
	p.yaw *= quiet;
	p.pitch *= quiet;
	let lids = 1 - shut;

	switch (action) {
		case "idle":
			break;
		case "wait": {
			const on = t % 4400 < 2500 ? 1 : 0.18;
			const w = sin(s * 9.2);
			const up = overshoot(t / 420);
			Object.assign(p, {
				R: "wave",
				RR: (w * 13 * on + 2) * up,
				RY: (1 - up) * 8 - Math.abs(w) * on,
				headR: -5 + sin(s * 2.1) * 1.6,
				yaw: 0.45,
				pitch: -0.35,
				lookX: 0,
				lookY: -0.15,
				browY: 2.6,
				mouth: on > 0.5 ? "open" : "rest",
				tail: sin(s * 4.2) * 8 * (0.45 + on * 0.55),
				lean: -1.2,
				earL: p.earL - 5,
				earR: p.earR - 5,
			} satisfies Partial<Wish>);
			break;
		}
		case "err": {
			const shake = t < 800 ? sin(t / 34) * (1 - t / 800) * 2.4 : 0;
			const peek = t % 5000 > 3400 && t % 5000 < 4600;
			Object.assign(p, {
				L: "cover",
				R: "cover",
				headX: shake,
				headY: 7 + sin(s * 1.3) * 0.6,
				headR: -3 + sin(s * 0.8) * 1.4,
				pitch: 0.7,
				yaw: peek ? 0.35 : -0.3,
				lookX: peek ? 0.7 : -0.6,
				lookY: peek ? -0.6 : 0.8,
				browY: 2.4,
				browR: 1.5,
				earL: 34,
				earR: 34,
				tail: sin(s * 1.2) * 3,
				tailLift: -26,
				sweat: 1,
				eye: "sad",
				mouth: "sad",
				LY: 8 + sin(s * 1.6) * 0.8,
				RY: 8 + sin(s * 1.6 + 0.4) * 0.8,
				squash: -0.012,
			} satisfies Partial<Wish>);
			lids = Math.min(lids, 0.93);
			break;
		}
		case "done": {
			const e = hold(t, 260, 2500, 3000);
			const ph = (t - 180) / 560;
			const hop = t > 180 && t < 2420 ? Math.abs(sin(ph * PI)) : 0;
			const land =
				t > 180 && t < 2500
					? Math.max(0, 1 - Math.abs((ph % 1) - 0.02) * 9)
					: 0;
			const crouch = t < 180 ? sin((t / 180) * PI) : 0;
			const w = sin(s * 11);
			const arms = e > 0.4 ? "wave" : "rest";
			Object.assign(p, {
				L: arms,
				R: arms,
				LR: (w * 7 + 4) * e,
				RR: (w * 7 - 4) * e,
				LY: -5 * e,
				RY: -5 * e,
				jump: -hop * 11 * e,
				squash: -0.05 * crouch - 0.04 * land * e + 0.022 * hop * e,
				headR: sin(s * 5.6) * 4.5 * e,
				pitch: -0.5 * e,
				eye: e > 0.35 ? "happy" : "open",
				mouth: e > 0.2 ? "open" : "rest",
				confetti: t,
				blush: 0.8 * e,
				tail: sin(s * 11) * 12 * e,
				tailLift: 9 * e,
				earL: -9 * hop,
				earR: -9 * hop,
			} satisfies Partial<Wish>);
			break;
		}
		case "think": {
			const tap =
				Math.floor(s / 0.42) % 7 < 2 ? sin(((s % 0.42) / 0.42) * PI) : 0;
			Object.assign(p, {
				R: "think",
				RY: -tap * 1.6,
				headR: -6 + sin(s * 0.9) * 1.6,
				yaw: -0.65,
				pitch: -0.55,
				lookX: -0.8 + sin(s * 0.7) * 0.25,
				lookY: -1,
				browY: 2.2,
				browR: -0.25,
				mouth: "o",
				dots: 1,
				tail: sin(s * 1.3) * 7,
				earL: p.earL + 2,
				earR: p.earR - 7,
			} satisfies Partial<Wish>);
			break;
		}
		case "stretch": {
			const e = hold(t, 900, 2350, 3500);
			const strain = t < 2300 ? sin(s * 27) * 0.7 * clamp((t - 1000) / 300) : 0;
			const crouch = t < 420 ? sin((t / 420) * PI) : 0;
			const arms = e > 0.35 ? "wave" : "rest";
			Object.assign(p, {
				L: arms,
				R: arms,
				LY: -15 * e + crouch * 2,
				RY: -19 * e + crouch * 2,
				LR: -15 * e + strain,
				RR: 15 * e + strain,
				squash: 0.045 * e - 0.02 * crouch,
				headY: -3 * e + crouch * 2.5,
				headR: -7 * e,
				pitch: -0.7 * e,
				eye: e > 0.4 ? "closed" : "open",
				mouth: e > 0.35 ? "o" : "rest",
				earL: 15 * e + strain * 2,
				earR: 15 * e + strain * 2,
				tail: strain * 2,
				tailLift: 13 * e,
			} satisfies Partial<Wish>);
			break;
		}
		case "sip": {
			const up = hold(t, 520, 4900, 5500);
			const drink = ease((t - 1500) / 520) * (1 - ease((t - 3300) / 520));
			const sigh = t > 3900 && t < 4900 ? 1 : 0;
			const arms = up > 0.3 ? "hold" : "rest";
			Object.assign(p, {
				L: arms,
				R: arms,
				LX: 1.5 * drink,
				RX: -1.5 * drink,
				LY: -22 * drink,
				RY: -22 * drink,
				headR: sigh * 5,
				pitch: mix(0.55, -0.6, drink) * up,
				headY: 1.5 * up - 2 * drink,
				lookY: 0.8 * up * (1 - drink),
				eye: drink > 0.55 || sigh ? "happy" : "open",
				mouth: sigh ? "open" : "rest",
				blush: ease((t - 3300) / 500) * up,
				tail: sin(s * 2) * (5 + sigh * 7),
			} satisfies Partial<Wish>);
			break;
		}
		case "sleep": {
			const b = sin(s * 1.02);
			const twitch = t % 6900;
			Object.assign(p, {
				// 轻轻低头，给下巴和领口留出空间，不靠把头埋进肩膀表现困意。
				headX: -1.5,
				headY: 5 + b * 0.65,
				headR: -5,
				pitch: 0.2,
				breath: b * 0.45 + 0.6,
				eye: "closed",
				sleepy: 1,
				blush: 0.25,
				earL: 12,
				earR: 12 + (twitch < 380 ? sin((twitch / 380) * PI * 2) * -11 : 0),
				tail: b * 2.5,
				tailLift: -9,
				LX: 4,
				RX: -4,
				lookX: 0,
				lookY: 0,
			} satisfies Partial<Wish>);
			break;
		}
		case "poke": {
			const q = clamp(t / 1100);
			const boing = sin(q * PI * 3.4) * (1 - q);
			const tilt = sin(q * 17) * 5 * (1 - q);
			const first = q < 0.62;
			Object.assign(p, {
				blush: 1 - q * 0.6,
				earL: -16 * (1 - q),
				earR: -16 * (1 - q),
				tail: sin(q * 30) * 9 * (1 - q),
				tailLift: 16 * (1 - q),
			} satisfies Partial<Wish>);
			if (smilesOnPoke(parts)) {
				// 抬头和耳朵回弹，不挤压脸。笑眼前后用几帧收放眼睑。
				const start = span(t, 0, 110, 170, 290);
				lids = mix(1.056 + start * 0.055, 0.23, span(t, 135, 230, 682, 805));
				p.headY = -3.2 * boing;
				p.headR = tilt * 0.5;
				p.browY = start * 2;
				p.eye = t >= 230 && first ? "poke" : "open";
				p.mouth = t < 200 ? "o" : "open";
			} else {
				const wince = parts?.["eye0:wince"] || parts?.["eye1:wince"];
				if (!first && wince) lids *= 1.056;
				p.squash = -0.065 * boing;
				p.headY = 4 * boing;
				p.headR = tilt;
				p.eye = first ? (wince ? "wince" : "closed") : "open";
				p.mouth = first ? "sad" : "open";
			}
			break;
		}
		case "read": {
			// 一行行往下看，看完翻一页
			const at = (t % 3600) / 3600;
			const line = ease(at / 0.72);
			const turn = clamp((at - 0.72) / 0.24);
			Object.assign(p, {
				book: 1,
				page: turn,
				grip: "book",
				LX: 4,
				RX: -4 - sin(turn * PI) * 30,
				LY: -2,
				RY: -2 - sin(turn * PI) * 9,
				headY: 4,
				headR: mix(-3.5, 3.5, line) * (1 - ease(turn)) - 3.5 * ease(turn),
				pitch: 0.75,
				lookX: turn > 0 ? 0.6 : mix(-1, 1, (line * 3) % 1),
				lookY: 0.7 + line * 0.35,
				browY: turn > 0 ? 1.6 : 0,
				tail: sin(s * 1.4) * 5,
			} satisfies Partial<Wish>);
			break;
		}
		case "shell": {
			// 托着腮盯屏幕，跑出结果时抬一下眉；手够不到脸的两手扶着屏幕
			const beat = t % SHELL_MS;
			const out = beat > 2900 && beat < 3900;
			Object.assign(p, {
				terminal: 1,
				R: chin ? "think" : "rest",
				RX: chin ? 0 : 7,
				RY: chin ? sin(s * 1.65) * 0.6 : -2,
				LX: chin ? 0 : -7,
				LY: chin ? 0 : -2,
				grip: chin ? null : "terminal",
				headX: 2,
				headY: 1 + sin(s * 0.9) * 0.5,
				headR: (chin ? 4 : 0) + sin(s * 0.8) * 0.8,
				pitch: 0.55,
				yaw: -0.2,
				lookX: out ? 0 : mix(-0.7, 0.7, (s * 0.9) % 1),
				lookY: 1.05,
				browY: out ? 3 : -0.6,
				browR: out ? 0 : -0.4,
				mouth: out ? "o" : "rest",
				tail: sin(s * 1.1) * 4,
				earL: p.earL - 4,
				earR: p.earR - 4,
			} satisfies Partial<Wish>);
			break;
		}
		case "web": {
			// 看着地球仪转，不时伸手拨一下
			const flick = clamp(1 - Math.abs((t % 2600) - 500) / 320);
			const sweep = sin(s * 1.15);
			Object.assign(p, {
				globe: 1,
				grip: "globe",
				RX: -5 - flick * 13,
				RY: -flick * 13,
				LX: 2,
				headX: sweep * 1.5,
				headY: 2,
				headR: -6 + sweep * 2.5,
				pitch: 0.35,
				yaw: sweep * 0.6,
				lookX: 0.25 + sweep * 0.7,
				lookY: 0.9,
				browY: 2.6,
				mouth: flick > 0.1 ? "open" : "rest",
				tail: sin(s * 3) * 7,
				earL: p.earL - 6,
				earR: p.earR - 6,
			} satisfies Partial<Wish>);
			break;
		}
		case "call": {
			// 抬手把纸飞机扔出去，目送一会儿，再拿一架
			const at = (t % 3400) / 3400;
			const aim = ease(at / 0.2) * (1 - ease((at - 0.2) / 0.06));
			const out = ease((at - 0.24) / 0.1) * (1 - ease((at - 0.74) / 0.2));
			Object.assign(p, {
				R: "wave",
				RR: -16 * aim + 15 * out,
				RX: 3 * out,
				plane: clamp((at - 0.25) / 0.5),
				headR: -4 * aim + 6 * out,
				yaw: 0.35 + out * 0.45,
				pitch: -0.25 - out * 0.45,
				lookX: 0.5 + out * 0.5,
				lookY: -0.3 - out * 0.6,
				lean: -1.4 * aim + 1.6 * out,
				browY: 1 + out * 1.8,
				mouth: out > 0.3 ? "open" : "rest",
				tail: sin(s * 4) * (4 + out * 7),
				earL: p.earL - 5 * out,
				earR: p.earR - 5 * out,
			} satisfies Partial<Wish>);
			break;
		}
		default: {
			// 改东西敲得又快又重；泛泛地在做时慢一些，隔一阵抬头看一眼
			const busy = action === "edit";
			const quick = action === "run" && parts?.["fx:laptop"];
			const key = s * (busy ? 15 : quick ? 11 : 9);
			const up = !busy && t % 5200 > 4300 ? 1 : 0;
			const down = 1 - up;
			const press = busy ? 6 : quick ? 4.5 : 4;
			Object.assign(p, {
				laptop: 1,
				LX: 15,
				RX: -15,
				LY: -9 - Math.max(0, sin(key)) * press * down,
				RY: -9 - Math.max(0, sin(key + PI)) * press * down,
				headY: 4 + sin(key / 2) * (busy ? 0.7 : 0.35) * down,
				headR: up ? 4 : sin(s * 0.8) * 1.2,
				pitch: up ? -0.5 : 0.85,
				yaw: sin(s * (busy ? 1.9 : 1.1)) * 0.35 * down + up * 0.5,
				lookX: sin(s * (busy ? 3.1 : 1.9)) * 0.7 * down + up * 0.7,
				lookY: up ? -0.9 : 1.05,
				browY: busy ? -0.8 : up * 2.5,
				browR: busy ? -0.5 : 0,
				mouth: up ? "o" : "rest",
				tail: sin(s * 2.1) * 8,
				earL: p.earL - 3,
				earR: p.earR - 3,
			} satisfies Partial<Wish>);
		}
	}
	p.lids = p.eye === "open" || p.eye === "sad" ? lids : 1;
	return p;
}
