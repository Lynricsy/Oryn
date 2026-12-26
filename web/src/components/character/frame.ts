/** 把一个姿势变成每个节点的 SVG 属性（键见 `markup.ts` 的 `data-k`）。 */
import { clamp, cos, ease, mix, num, PI, sin } from "./curve";
import type { Rig } from "./format";
import { STAGE } from "./format";
import { CONFETTI } from "./markup";
import type { Pose } from "./pose";

export type Attrs = Record<string, string>;
export type Frame = Record<string, Attrs>;

const CX = STAGE.width / 2;
const CY = STAGE.table;
/** 用 `inherit` 而不是 `visible`：外层藏起来时，角色也要跟着藏。 */
const shown = (v: number): Attrs =>
	v > 0.02
		? { opacity: num(clamp(v)), visibility: "inherit" }
		: { visibility: "hidden" };
const only = (yes: boolean): Attrs => ({
	visibility: yes ? "inherit" : "hidden",
});

function bodyFrame(out: Frame, rig: Rig, p: Pose): void {
	const lean = `rotate(${num(p.lean)} ${CX} ${CY})`;
	const squash = `translate(${CX} ${CY}) scale(${num(2 - p.sq)} ${num(p.sq)}) translate(${-CX} ${-CY})`;
	out.root = { transform: `translate(0 ${num(p.jump)})` };
	// 固定在台面上的部件画在同一个根里，跳起来时要抵消掉
	out.stage = { transform: `translate(0 ${num(-p.jump)})` };
	out.seat = { transform: `${lean} ${squash}` };
	out.body = { transform: `${lean} ${squash} translate(0 ${num(p.by)})` };
	const [nx, ny] = rig.neck;
	out.head = {
		transform: rig.pack.onePiece
			? `translate(${num(CX + p.hx * 0.5)} ${CY}) rotate(${num(p.hr * 0.55 + p.lean)}) scale(${num((2 - p.sq) * (1 + p.hy * 0.003))} ${num(p.sq * (1 - p.hy * 0.0055) * (1 - p.by * 0.004))}) translate(${-CX} ${-CY})`
			: `translate(${num(p.hx + p.lean * 1.7)} ${num(p.hy + p.by + (1 - p.sq) * 60)}) rotate(${num(p.hr + p.lean)} ${nx} ${ny})`,
	};
}

function partsFrame(out: Frame, rig: Rig, p: Pose): void {
	const s = p.t / 1000;
	for (const part of rig.pack.parts) {
		const [x, y] = part.pivot ?? [CX, 150];
		const own = p.own[part.id];
		let r = own?.r ?? 0;
		let dy = 0;
		if (part.idle === "sway") r += p.tail;
		else if (part.idle === "bob") dy = sin(s * 2.2) * 1.4;
		else if (part.idle === "spin") r += (s * 40) % 360;
		else if (part.idle === "twitch") {
			const left = x < rig.cx;
			// 小抖只动一只，幅度大时两只一起
			const mine =
				p.earSide === 0 || p.earSide === (left ? 1 : 2) || Math.abs(p.ear) > 8;
			if (mine) r += left ? -p.ear : p.ear;
			dy = Math.max(0, p.ear - 9) * 0.3;
		}
		const steps: string[] = [];
		if (own && (own.x || own.y))
			steps.push(`translate(${num(own.x)} ${num(own.y)})`);
		if (r || dy)
			steps.push(`translate(0 ${num(dy)}) rotate(${num(r)} ${x} ${y})`);
		if (own && own.s !== 1)
			steps.push(
				`translate(${x} ${y}) scale(${num(own.s)}) translate(${-x} ${-y})`,
			);
		const at: Attrs = { transform: steps.join(" ") };
		if (part.only) {
			const now = part.only.includes(p.action) ? 1 : 0;
			const was = p.was && part.only.includes(p.was) ? 1 : 0;
			Object.assign(at, shown(mix(was, now, p.k ?? 1) * (own?.o ?? 1)));
		} else at.opacity = own && own.o !== 1 ? num(own.o) : "";
		out[`p:${part.id}`] = at;
	}
}

/** 眼睛睁、眯、笑成弯，用同一套数值过渡。 */
function eyesFrame(out: Frame, rig: Rig, p: Pose): void {
	const z = rig.eye.size;
	out.look = {
		transform:
			p.lx || p.ly ? `translate(${num(p.lx * z)} ${num(p.ly * z)})` : "",
	};
	rig.eyes.forEach(([x, y], i) => {
		const wink = i === 0 ? p.eoL : 0;
		const smile = clamp(Math.max(p.hap, wink * 0.6));
		const open = clamp((1 - smile) * p.eo * (1 + p.wide * 0.16), 0, 1.2);
		const arc = smile > 0.5 || open < 0.12;
		out[`eye${i}`] = {
			transform: `translate(${x} ${num(y + 4)}) scale(${num(1 + p.wide * 0.08)} ${num(Math.max(0.06, open))}) translate(${-x} ${-(y + 4)})`,
			...only(!arc),
		};
		const up = smile > 0.5 && !(wink && !p.hap);
		const w = 9 * z;
		const top = num(y + (up ? 3 : 2));
		out[`arc${i}`] = {
			d: `M${num(x - w)} ${top}Q${x} ${num(y + 3 + 12 * z * (up ? -1 : 0.55))} ${num(x + w)} ${top}`,
			...only(arc),
		};
	});
	out.brow = shown(p.br);
	const b = rig.brow - p.bh;
	const tilt = p.ba * 4.5;
	const w = 7.5 * Math.max(0.9, z);
	const top = num(b - (p.ba >= 0 ? 3 - p.ba * 2 : 1));
	const brow = (x: number, d: 1 | -1): Attrs => ({
		d: `M${num(x - w)} ${num(b + tilt * d)}Q${x} ${top} ${num(x + w)} ${num(b - tilt * d)}`,
	});
	out.browL = brow(rig.eyes[0][0], 1);
	out.browR = brow(rig.eyes[1][0], -1);
}

function mouthFrame(out: Frame, rig: Rig, p: Pose): void {
	if (rig.mouthStyle === "none") return;
	const [x, y] = rig.mouth;
	const open = p.mo > 0.12;
	const curl = p.mc;
	const w = 8 * p.mw;
	const low = num(y - curl * 1.2 + (curl < 0 ? 3 : 0));
	out.mouth = {
		d:
			rig.mouthStyle === "cat" && curl > 0.25
				? `M${num(x - w)} ${num(y - 1)}Q${num(x - w / 2)} ${num(y + 4.5 * curl)} ${x} ${y}Q${num(x + w / 2)} ${num(y + 4.5 * curl)} ${num(x + w)} ${num(y - 1)}`
				: `M${num(x - w * 0.9)} ${low}Q${x} ${num(y + curl * 6.5)} ${num(x + w * 0.9)} ${low}`,
		...only(!open),
	};
	out.maw = only(open);
	if (!open) return;
	const h = 11 * p.mo + 1;
	const u = (5.6 + p.mo * 2.4) * p.mw;
	out.mawIn = {
		d: `M${num(x - u)} ${num(y - 0.5)}Q${x} ${num(y + 1 - p.mo * 1.5)} ${num(x + u)} ${num(y - 0.5)}Q${num(x + u * 0.86)} ${num(y + h)} ${x} ${num(y + h)}Q${num(x - u * 0.86)} ${num(y + h)} ${num(x - u)} ${num(y - 0.5)}Z`,
	};
	const v = num(y + h * 0.74);
	out.tongue = {
		d: `M${num(x - u * 0.62)} ${v}Q${x} ${num(y + h * 0.36)} ${num(x + u * 0.62)} ${v}Q${x} ${num(y + h * 1.16)} ${num(x - u * 0.62)} ${v}Z`,
	};
}

function armsFrame(out: Frame, rig: Rig, p: Pose): void {
	const arms = rig.pack.arms;
	if (!arms) return;
	const from = arms.from ?? [
		[128, 184],
		[212, 184],
	];
	const size = (arms.width ?? 24) / 24;
	const limb = (
		side: "L" | "R",
		d: 1 | -1,
		shoulder: readonly [number, number],
		x: number,
		y: number,
		turn: number,
		rested: number,
		bend: number,
	) => {
		const sx = shoulder[0];
		const sy = shoulder[1] + p.by * 0.6;
		const flat = clamp(rested);
		// 手肘往外鼓；手离肩膀近时几乎是直的
		const out1 = clamp((Math.hypot(x - sx, y - sy) - 38) / 40);
		const ex = (sx + x) / 2 + d * bend * 15 * out1;
		const ey = (sy + y) / 2 + 9 * out1;
		const path = `M${num(sx)} ${num(sy)}Q${num(ex)} ${num(ey)} ${num(x)} ${num(y)}`;
		out[`arm${side}`] = { d: path };
		out[`armEdge${side}`] = { d: path, opacity: num(out1 * 0.85) };
		out[`hand${side}`] = {
			transform: `translate(${num(x)} ${num(y)}) rotate(${num(turn)}) scale(${num(size)})${flat < 0.5 ? " translate(0 -4)" : ""}`,
		};
		out[`palm${side}`] = {
			rx: num(mix(13.8, 17, flat)),
			ry: num(mix(13.4, 11.5, flat)),
			cy: flat < 0.5 ? "3" : "0",
		};
	};
	limb("L", -1, from[0], p.Lx, p.Ly, p.lr, p.lf, p.bl);
	limb("R", 1, from[1], p.Rx, p.Ry, p.rr, p.rf, p.bR);
}

/** 从台面下升上来的道具。 */
const rising = (v: number, far: number): Attrs => ({
	...shown(v * 2),
	transform: `translate(0 ${num((1 - ease(v)) * far)})`,
});

function propsFrame(out: Frame, p: Pose): void {
	const s = p.t / 1000;
	out.lap = rising(p.lap, 46);
	out.book = rising(p.book, 46);
	out.term = rising(p.term, 60);
	out.glow = shown(p.term * (0.34 + 0.1 * sin(s * 7) * sin(s * 2.7)));
	out.cursor = { opacity: s % 1 < 0.55 ? "1" : "0" };
	out.page = only(p.book > 0 && p.page > 0.01);
	if (p.page > 0.01) {
		const k = cos(p.page * PI);
		const lift = sin(p.page * PI) * 22;
		const bend = num(CX + 28 * k);
		const edge = num(CX + 54 * k);
		out.page.d = `M170 157Q${bend} ${num(148 - lift)} ${edge} ${num(152 - lift)}V${num(196 - lift)}Q${bend} ${num(194 - lift)} 170 204Z`;
	}
	out.scope = shown(p.scope);
	out.tear = shown(p.tear);
	out.wave = shown(p.wave > 0.6 ? 0.8 : 0);
	out.sweat = {
		...shown(p.sweat),
		transform: `translate(0 ${num(p.sweat > 0.9 ? (s * 9) % 14 : 0)})`,
	};
	out.cup = {
		...shown(p.cup * 2),
		transform: `translate(${num(p.Rx - 25)} ${num(p.Ry - 6)}) rotate(${num(-22 * p.tip)}) scale(1.36)`,
	};
	out.steam = shown(p.steam * 0.9);
	if (p.steam > 0)
		for (const i of [0, 1]) {
			const w = sin(s * 2.4 + i * 2);
			const x = i * 8 - 4;
			out[`steam${i}`] = {
				d: `M${x} -18Q${num(x + 4 * w)} -23 ${x} -28Q${num(x - 4 * w)} -33 ${num(x + 2 * w)} -38`,
			};
		}
}

function planeFrame(out: Frame, p: Pose): void {
	const f = p.fly;
	if (p.plane <= 0.02) {
		out.plane = only(false);
		out.trail = only(false);
		return;
	}
	const x = f ? mix(266, 420, f) : p.Rx + 8;
	const y = f ? 140 - 74 * sin(f * PI * 0.62) : p.Ry - 14;
	const turn = f ? -26 + 46 * f : -14;
	out.plane = {
		...shown(p.plane * (f > 0.7 ? 1 - (f - 0.7) / 0.3 : 1)),
		transform: `translate(${num(x)} ${num(y)}) rotate(${num(turn)}) scale(${num(1 - f * 0.25)})`,
	};
	out.trail = {
		...shown(f > 0.06 && f < 0.95 ? 0.7 * (1 - f) : 0),
		d: `M266 138Q${num(mix(266, 330, f))} ${num(mix(138, 78, f))} ${num(x - 20)} ${num(y + 4)}`,
	};
}

function signsFrame(out: Frame, p: Pose): void {
	out.zzz = shown(p.zzz);
	if (p.zzz > 0.02)
		for (const i of [0, 1, 2]) {
			const k = ((p.t / 1000) * 0.32 + i / 3) % 1;
			out[`z${i}`] = {
				transform: `translate(${num(226 + k * 40 + sin(k * 7) * 4)} ${num(92 - k * 62)}) scale(${num(0.55 + k * 0.75)})`,
				opacity: num(sin(k * PI)),
			};
		}
	const flying = p.conf > 0.03 && p.conf < 1;
	out.conf = only(flying);
	if (!flying) return;
	CONFETTI.forEach(([dx, dy], i) => {
		const k = clamp(p.conf * 1.25 - i * 0.012);
		const far = 1 - (1 - k) ** 3;
		out[`c${i}`] = {
			transform: `translate(${num(CX + dx * far * 1.25)} ${num(112 + dy * far * 0.72 + 90 * k * k)}) rotate(${num(k * (i % 2 ? 420 : -360))})`,
			opacity: num(1 - ease((k - 0.62) / 0.38)),
		};
	});
}

/** 台面上的一帧。 */
export function stageFrame(rig: Rig, p: Pose): Frame {
	const out: Frame = {};
	bodyFrame(out, rig, p);
	partsFrame(out, rig, p);
	eyesFrame(out, rig, p);
	mouthFrame(out, rig, p);
	armsFrame(out, rig, p);
	propsFrame(out, p);
	planeFrame(out, p);
	signsFrame(out, p);
	return out;
}

/** 小头像：头不动，只画表情；只在某些状态出现的部件照样按状态显隐。 */
export function headFrame(rig: Rig, p: Pose): Frame {
	const out: Frame = {};
	eyesFrame(out, rig, p);
	mouthFrame(out, rig, p);
	for (const { id, only: when } of rig.pack.parts)
		if (when) out[`p:${id}`] = only(when.includes(p.action));
	return out;
}
