/** 把姿势变成一张张要画的部件：从后到前，每张给出「原来的点现在在哪」。怎么画由后端定（`gl.ts`、`flat.ts`）。 */
import { STAGE } from "../format";
import type { LayeredPack, LayerPart, Point } from "./format";
import { type Handoff, passingArm } from "./handoff";
import type { Lips } from "./lips";
import {
	type ArmArt,
	ease,
	noise,
	overshoot,
	SHELL_MS,
	smilesOnPoke,
} from "./motion";
import { PROPS } from "./props";
import type { Puppet } from "./puppet";

export type Warp = (x: number, y: number) => Point;
export interface Quad {
	alpha?: number;
	/** 不被台面裁掉。 */
	free?: boolean;
	/** 画的是唇线，不是包里的部件。 */
	lips?: Lips;
	/** 只画在另一个部件盖住的地方（瞳孔不出眼白）：那个部件怎么动，以及这里的点落在它的哪里（0 到 1）。 */
	within?: { part: string; warp: Warp; uv: Warp };
}
export type Paint = (id: string, warp: Warp, quad?: Quad) => void;

/** 角色自己的部件，没有时用播放器自带的道具。 */
export const partOf = (pack: LayeredPack, id: string): LayerPart | undefined =>
	pack.parts[id] ?? PROPS[id];

/** 弯曲用的网格，列 × 行；不会变形的一格就够。双手合画的一张要在横向上分开抬。 */
export const meshOf = (part: LayerPart): Point =>
	part.mesh ?? (part.bend || part.sheet ? [5, 9] : part.tip ? [8, 8] : [1, 1]);

const RAD = Math.PI / 180;
const CX = STAGE.width / 2;
const DESK = STAGE.table;
const PETALS = 30;
/** 换手时把角度分给两张图，桌面那张只轻摆，不在半路撞上限幅停住。 */
const REST_TURN = 8;
const { cos, sin } = Math;
const clamp = (v: number, a = 0, b = 1) => Math.min(b, Math.max(a, v));
function spin(x: number, y: number, [px, py]: Point, angle: number): Point {
	const c = cos(angle);
	const s = sin(angle);
	return [px + (x - px) * c - (y - py) * s, py + (x - px) * s + (y - py) * c];
}

export function paintScene(puppet: Puppet, paint: Paint): void {
	const { pack, time } = puppet;
	const { rig, parts } = pack;
	const v = puppet.value.bind(puppet);
	const turn = (v("headR") + v("lean")) * RAD;
	const yaw = v("yaw");
	const pitch = v("pitch");
	const lean = v("lean");

	/** 跟着身子：越往上动得越多，台面上的一头不动。 */
	const body = (x: number, y: number, pin = 1): Point => {
		const up = clamp((DESK - y) / 60) * pin;
		return [
			CX + (x + lean * up * 0.9 - CX) * (1 - v("squash") * 0.8),
			DESK + (y - v("breath") * up - DESK) * (1 + v("squash")) + v("jump"),
		];
	};
	/** 跟着头：越靠前的部件转头时走得越远，看着就有厚度。 */
	const head = (x: number, y: number, depth: number): Point => {
		const px = x + yaw * (depth * 3.1 + 1.2);
		const py = y + pitch * (depth * 2.5 + 1);
		const [hx, hy] = spin(
			rig.face[0] +
				(px - rig.face[0]) * (1 - Math.abs(yaw) * 0.018) +
				v("headX") +
				lean * 1.2,
			py + v("headY"),
			rig.neck,
			turn,
		);
		return body(hx, hy);
	};
	const onFace = (x: number, y: number) => head(x, y, 1.1);

	/** 软的部件自己弯了多少。 */
	const flex = (id: string): Warp => {
		const part = parts[id];
		const springs = puppet.sway.get(id);
		if (!springs || !part) return (x, y) => [x, y];
		const root = springs[0].x;
		const extra = springs[1].x - root;
		if (part.bend) {
			const { from, to, pow = 0.8, drive, gain = 1 } = part.bend;
			const hold = drive === "earL" || drive === "earR" ? puppet.earHold : 0;
			// 笑起来时整只耳朵绕根部转同一个角度，不把三角形拉成弯钩。
			const turn = 2 * gain * hold;
			if (hold === 1) return (x, y) => spin(x, y, from, turn * RAD);
			const dx = to[0] - from[0];
			const dy = to[1] - from[1];
			const length2 = dx * dx + dy * dy || 1;
			return (x, y) => {
				const u = clamp(
					((x - from[0]) * dx + (y - from[1]) * dy) / length2,
					0,
					1.25,
				);
				const bend = root * u ** pow + extra * u * u * 1.3;
				return spin(x, y, from, (bend * (1 - hold) + turn) * RAD);
			};
		}
		const [top, bottom] = part.sheet?.y ?? [0, 1];
		const length = bottom - top;
		const wave = part.sheet?.wave ?? 0.7;
		return (x, y) => {
			const u = clamp((y - top) / length, 0, 1.2);
			const ripple = sin(time * 1.05 - u * 2.1 + x * 0.045) * wave * u;
			const swing = root * u ** 1.4 + extra * u * u * 1.4;
			return [x - swing * RAD * length + ripple, y];
		};
	};

	/** 双手合画的一张：中间的手和杯子整块抬起，不变形；小臂斜着跟上去，肩不动。 */
	const bothArms = (pose: ArmArt, front: boolean, gone: number) => {
		const id = `arms:${pose}`;
		const part = parts[id];
		if (!part?.tip || !!part.front !== front) return;
		const [middle] = part.tip;
		const reach = part.box[2] / 2;
		const bent = flex(id);
		const { reach: grip, pivot } = part;
		// 手掌能独立抬起的角色换双手姿势时，只收手，不把肩膀一起拉下去。
		const pinned = parts["handL:free"] && parts["handR:free"] && pivot;
		if (grip && pivot) {
			// 抬到嘴边时杯沿对准嘴的实际位置，头歪着也贴得上；倾杯时杯口压扁
			const near = clamp((v("LY") + v("RY")) / -44, 0, 1.1);
			const tilt = ease(near);
			const [half, rimY, squash] = grip.rim;
			const [cupX, cupY, below] = grip.cup;
			const lip = onFace(rig.mouth[0], rig.mouth[1] + below);
			const cup = body(cupX, cupY + (rimY - cupY) * squash * tilt);
			const dx = (lip[0] - cup[0]) * near;
			const dy = (lip[1] - cup[1]) * near;
			const tall = pivot[1] - part.tip[1];
			const cupPass = puppet.arms.L.pass;
			const descent = cupPass ? (cupPass.at[1] - part.tip[1]) * gone : 0;
			const span = Math.max(1, grip.far - half);
			// 长袖落下时整只杯子下移，袖根只跟少许；按整张合图的宽度
			// 分摊落差，不能把剪切都挤在杯子和肩之间的一小段白褶上。
			const outer = Math.max(1, reach - half);
			paint(id, (x0, y0) => {
				const [x, y] = bent(x0, y0);
				const off = Math.abs(x - pivot[0]);
				const aside = ease((off - grip.near) / (grip.far - grip.near));
				const lift = ease(((pivot[1] - y) / tall) * 1.15);
				const share = lift * (1 + (grip.side - 1) * aside);
				const flat =
					y < rimY
						? (rimY - y) * squash * tilt * (1 - ease((off - half) / 5))
						: 0;
				const drop = cupPass
					? descent *
						(cupPass.draped
							? 1 - 0.72 * clamp((off - half) / outer)
							: (1 - ease((off - half) / span)) * (0.45 + 0.55 * lift))
					: gone * 34 * (pinned ? lift : 1);
				return body(x + dx * share, y + flat + dy * share + drop);
			});
			return;
		}
		const lift = ((v("LY") + v("RY")) / 2) * (part.rise ?? 1);
		const tall = pivot ? pivot[1] - part.tip[1] : 0;
		paint(id, (x0, y0) => {
			const [x, y] = bent(x0, y0);
			if (pinned && tall > 0)
				return body(
					x,
					y + (gone * 34 + lift) * ease(((pinned[1] - y) / tall) * 1.15),
				);
			const out = Math.abs(x0 - middle) / reach;
			return body(x, y + gone * 34 + lift * (1 - ease((out - 0.42) / 0.58)));
		});
	};
	/** 现在显示哪张手臂，换手时带着转多少度。 */
	const posture = (side: "L" | "R") => {
		const { was, now, k, pass } = puppet.arms[side];
		// 长袖在桌沿交接，把主要行程留给抬手图。收手时沿相同的路径倒放。
		const deskShare = pass?.draped ? (pass.pose === "wave" ? 0.24 : 0.38) : 0.5;
		const split = !pass ? 0.45 : was === "rest" ? deskShare : 1 - deskShare;
		const shown = was && k < split ? was : now;
		if (pass) {
			const weight = ease(k < split ? k / split : (1 - k) / (1 - split));
			return {
				shown,
				id: `arm${side}:${shown}`,
				away: weight,
				swing: 0,
				swap: weight,
				pass,
			};
		}
		const done = ease(k);
		const changing = was !== null && k < 1;
		/** 换手走到哪：0 是到位。 */
		const away = changing ? (shown === was ? done : 1 - done) : 0;
		const angleOf = (pose: ArmArt) =>
			parts[`arm${side}:${pose}`]?.angle ??
			parts[`arm${side}:rest`]?.angle ??
			0;
		const paired = parts[`arms:${was}`] || parts[`arms:${now}`];
		const turn = changing && !paired ? (angleOf(now) - angleOf(was)) * 0.5 : 0;
		// 没画过的姿势退回平时那只
		const id = parts[`arm${side}:${shown}`]
			? `arm${side}:${shown}`
			: `arm${side}:rest`;
		const arc = id.endsWith(":rest")
			? clamp(turn, -REST_TURN, REST_TURN)
			: turn;
		const swing = arc * (shown === was ? away : -away);
		const swap =
			changing && (was === "rest" || now === "rest") ? away : undefined;
		return { shown, away, swing, id, swap, pass: undefined };
	};
	/** 单只手臂绕肩转、带着手走。 */
	const armWarp = (
		side: "L" | "R",
		id: string,
		swing: number,
		swap: number | undefined,
		pass?: Handoff,
		free = false,
	): Warp | null => {
		const part = parts[id];
		if (!part?.pivot) return null;
		const resting = id.endsWith(":rest");
		const shoulder = part.pivot;
		const wrist = part.tip ?? shoulder;
		const deskHand =
			!resting && swap ? parts[`arm${side}:rest`]?.tip : undefined;
		const dx = wrist[0] - shoulder[0];
		const dy = wrist[1] - shoulder[1];
		const length2 = dx * dx + dy * dy || 1;
		const bent = flex(id);
		const [slideX, slideY, angle] = [
			v(`${side}X`),
			v(`${side}Y`),
			v(`${side}R`),
		];
		const transfer =
			pass && swap ? passingArm(pass, swap, part, resting, free) : undefined;
		if (transfer && resting) {
			if (pass?.draped)
				return (x, y) => {
					const [tx, ty] = transfer(x, y);
					const [bx, by] = body(tx, ty);
					return [bx, Math.max(ty, by)];
				};
			return (x, y) => body(...transfer(x, y));
		}
		return (x0, y0) => {
			let [x, y] = bent(x0, y0);
			const along = ease(
				clamp(((x - shoulder[0]) * dx + (y - shoulder[1]) * dy) / length2) *
					1.3,
			);
			const [rx, ry] = spin(
				x,
				y,
				shoulder,
				(angle * (0.35 + 0.65 * along) + swing) * RAD,
			);
			if (transfer && swap) {
				const [tx, ty] = transfer(x, y);
				// 靠近交接点时逐渐卸去挥动弹簧的偏移，两张图共享同一个落点。
				return body(
					tx + (rx - x + slideX * along) * (1 - swap),
					ty + (ry - y + slideY * along) * (1 - swap),
				);
			}
			x = rx;
			y = ry;
			// 平时袖口搁在台面上：贴着台面的地方少动
			const loose = resting && !free ? clamp((DESK - y) / 20) : 1;
			x += slideX * along * (resting ? 0.4 + 0.6 * loose : 1);
			y += slideY * along * loose;
			// 换图前后把举起的手往桌边带，大半行程平移，余下的等比收拢。
			// 不能按沿手臂的距离拉扯，托腮时网格会翻折。
			if (deskHand && swap) {
				x += ((deskHand[0] - wrist[0]) * 0.65 + (deskHand[0] - x) * 0.3) * swap;
				y += ((deskHand[1] - wrist[1]) * 0.65 + (deskHand[1] - y) * 0.3) * swap;
			}
			const at = body(x, y, resting ? 1 - along * 0.92 : 1);
			// 平时袖口在桌下是沿边缘延展的像素。换手期间连同跳跃一起约束，
			// 让桌沿上下两个网格点插值后，原来在桌下的部分仍在桌下。
			if (!resting || at[1] >= y0) return at;
			if (swap !== undefined) return [at[0], y0];
			const { landing } = puppet.arms[side];
			return landing ? [at[0], at[1] + (y0 - at[1]) * landing] : at;
		};
	};
	const arms = (front: boolean) => {
		for (const side of ["L", "R"] as const) {
			const { shown, away, swing, id, swap, pass } = posture(side);
			if (parts[`arms:${shown}`]) {
				if (side === "L") bothArms(shown, front, away);
				continue;
			}
			const move = armWarp(side, id, swing, swap, pass);
			if (!move) continue;
			const resting = id.endsWith(":rest");
			const forward = !!parts[id]?.front;
			// 扶着东西时，平时的手挪到前面画；另画了一张手的，袖子留在后面。敲键盘时手在电脑后面
			const ahead = resting
				? puppet.held.size > 0 || (forward && v("laptop") < 0.3)
				: forward;
			const palm = `hand${side}:free`;
			const independent = !!parts[palm];
			const hand = independent ? palm : `hand${side}:rest`;
			if (resting && parts[hand]) {
				if (!front) paint(id, move);
				if (front === ahead) {
					const lift = independent
						? armWarp(side, id, swing, swap, pass, true)
						: move;
					if (lift) paint(hand, lift, { free: true });
				}
			} else if (front === ahead) paint(id, move);
		}
	};

	const eye = (i: 0 | 1) => {
		const [ex, base] = rig.eyes[i];
		const lids = Math.max(0.05, v("lids"));
		const name = `eye${i}`;
		const look = puppet.eye;
		const closed = `${name}:closed`;
		const art =
			look === "open" ||
			look === "closed" ||
			(look === "sad" && !parts[`${name}:sad`]);
		if (!art || lids <= 0.18) {
			const drawn = `${name}:${look}`;
			paint(!art && parts[drawn] ? drawn : closed, onFace);
			return;
		}
		// 眼白向闭眼线收拢，瞳孔不压，只被裁掉。合眼前把睫毛平滑交给闭眼图。
		// 笑眼前后只收拢当前眼睑，不能叠上睡着的下弯眼线。
		const smiling = puppet.action === "poke" && smilesOnPoke(parts);
		// 笑眼贴图可能还包含嘴和腮红，不能拿它的图盒中心定位眼睛。
		const box = parts[`${name}:white`]?.box;
		const target = smiling ? box : parts[closed]?.box;
		const center = target ? target[1] + target[3] / 2 : base;
		const closing = ease((0.9 - lids) / 0.72);
		const shift = (center - base) * (smiling ? Math.max(0, 1 - lids) : closing);
		const shut = smiling ? 0 : ease((0.36 - lids) / 0.18);
		const opening = Math.max(0.01, lids * (1 - shut));
		const opacity = shut > 0 ? { alpha: 1 - shut } : undefined;
		const white: Warp = (x, y) =>
			onFace(x, base + shift + (y - base) * opening);
		paint(`${name}:white`, white, opacity);
		if (box) {
			const dx = v("lookX") * (rig.look?.[0] ?? 2.3);
			const dy = v("lookY") * (rig.look?.[1] ?? 1.7);
			paint(`${name}:iris`, (x, y) => onFace(x + dx, y + dy), {
				alpha: 1 - shut,
				within: {
					part: `${name}:white`,
					warp: white,
					uv: (x, y) => [
						(x + dx - box[0]) / box[2],
						(base + (y + dy - base - shift) / opening - box[1]) / box[3],
					],
				},
			});
		}
		const slant = v("browR") * (i ? 1 : -1) * 6 * RAD;
		// 有些角色把下眼线也画在睫毛图里，闭合时两端都要贴着眼白。
		paint(
			`${name}:lash`,
			(x0, y0) => {
				const [x, y] = spin(x0, y0, [ex, base - 9], slant);
				const thickness = (y - base) * 0.25 * (1 - opening) * (1 - closing);
				return onFace(x, base + shift + (y - base) * opening + thickness);
			},
			opacity,
		);
		if (shut > 0) paint(closed, onFace, { alpha: shut });
	};
	const brow = (i: 0 | 1) => {
		const slant = v("browR") * (i ? 1 : -1) * 11 * RAD;
		const drawn = `brow${i}:${puppet.eye}`;
		paint(parts[drawn] ? drawn : `brow${i}`, (x0, y0) => {
			const [x, y] = spin(x0, y0, rig.brows[i], slant);
			return onFace(x, y - v("browY"));
		});
	};
	const mouth = () => {
		if (puppet.lips) {
			const [mx, my] = rig.mouth;
			paint("@mouth", (x, y) => onFace(mx + x, my + y), { lips: puppet.lips });
			return;
		}
		const drawn = `mouth:${puppet.mouth}`;
		const id = partOf(pack, drawn) ? drawn : "mouth:rest";
		const box = partOf(pack, id)?.box;
		if (!box) return;
		// 角色自己的嘴画在原位；公用的那张按中心放过去
		const [cx, cy] = parts[id]
			? rig.mouth
			: [box[0] + box[2] / 2, box[1] + box[3] / 2];
		const k = 0.55 + 0.45 * overshoot(puppet.mouthK);
		paint(id, (x, y) =>
			onFace(
				rig.mouth[0] + (x - cx) * (0.8 + 0.2 * k),
				rig.mouth[1] + (y - cy) * k,
			),
		);
	};

	/** 桌上的东西：从台面下升起来，不跟着身子晃。 */
	const desk = () => {
		const rising = (name: "laptop" | "book" | "terminal" | "globe") => {
			const k = v(name);
			const depth = DESK + 2 - (PROPS[name]?.box[1] ?? DESK);
			const up: Warp = (x, y) => [x, y + (1 - k) * depth];
			return k > 0.01 ? up : null;
		};
		const laptop = rising("laptop");
		if (laptop && !parts["fx:laptop"]) paint("laptop", laptop);

		const book = rising("book");
		if (book) {
			const turn = v("page");
			if (turn > 0 && turn < 1)
				paint("page", (x, y) => {
					const out = (x - CX) * cos(turn * Math.PI);
					return book(CX + out, y - (sin(turn * Math.PI) * (x - CX)) / 9);
				});
			paint("book", book);
		}

		const terminal = rising("terminal");
		if (terminal) {
			paint("terminal", terminal);
			// 一行行出字，跑完清掉再来
			const t = puppet.elapsed % SHELL_MS;
			const line = Math.min(4, Math.floor(t / 700));
			for (let i = 0; i <= line; i++) {
				const typed = ease((t - i * 700) / 520);
				const down = i * 8.6;
				const long = 1 - ((i * 7) % 5) * 0.13;
				paint("prompt", (x, y) => terminal(x, y + down));
				paint("code", (x, y) =>
					terminal(130 + (x - 130) * typed * long, y + down),
				);
				if (i === line && (typed < 1 || time % 1 < 0.55))
					paint("cursor", (x, y) =>
						terminal(132 + 63 * typed * long + x, 161.5 + down + y),
					);
			}
		}

		const globe = rising("globe");
		const ball = PROPS.globe?.box;
		if (globe && ball) {
			const [left, top, width, height] = ball;
			// 陆地两份首尾相接，转过一份就回到开头
			const shift = (time * 15) % 56;
			paint("globeStand", globe);
			paint("globe", globe);
			paint("land", (x, y) => globe(x - shift, y), {
				within: {
					part: "globe",
					warp: globe,
					uv: (x, y) => [(x - shift - left) / width, (y - top) / height],
				},
			});
			paint("globeShine", globe);
		}
	};
	/** 纸飞机：先捏在举起的手里，扔出去越飞越远。 */
	const plane = () => {
		const fly = v("plane");
		const { shown, swing, id, swap, pass } = posture("R");
		// 手举起来了才有飞机；没画过举手的，从平时那只手里飞出去
		if (fly < 0 || fly >= 1 || shown !== "wave") return;
		const tip = parts[id]?.tip ?? parts[id]?.pivot;
		const move = armWarp("R", id, swing, swap, pass);
		if (!tip || !move) return;
		const out = 1 - (1 - fly) ** 2;
		const [hx, hy] = move(tip[0], tip[1]);
		const at: Point = [hx + out * 86, hy - out * 88 + sin(fly * 5) * 6];
		const size = 1.15 - out * 0.6;
		paint(
			"plane",
			(x, y) =>
				spin(at[0] + x * size, at[1] + y * size, at, (-14 - out * 16) * RAD),
			{ alpha: 1 - ease((fly - 0.72) / 0.28), free: true },
		);
	};

	/** 彩纸：一半在角色后面，一半在前面。 */
	const confetti = (half: 0 | 1) => {
		const t = v("confetti");
		if (t < 0 || t > 2900) return;
		for (let i = half; i < PETALS; i += 2) {
			const u = (t - (i % 11) * 24 - 160) / 2500;
			if (u <= 0 || u >= 1) continue;
			const id = `petal${i % 3}`;
			const box = partOf(pack, id)?.box;
			if (!box) continue;
			const aim = -Math.PI / 2 + (noise(3, i) - 0.5) * 2.7;
			const reach = (70 + noise(5, i) * 75) * (1 - (1 - u) ** 3);
			const cx = CX + cos(aim) * reach * 1.35 + sin(u * 7 + i) * 6;
			const cy = 96 + sin(aim) * reach * 0.95 + 95 * u * u;
			const size = 0.75 + noise(7, i) * 0.55;
			const angle = u * (4 + noise(9, i) * 7) * (i % 2 ? 1 : -1);
			const flip = cos(u * 11 + i * 2);
			paint(
				id,
				(x, y) =>
					spin(
						cx + (x - box[0] - box[2] / 2) * size * flip,
						cy + (y - box[1] - box[3] / 2) * size,
						[cx, cy],
						angle,
					),
				{ alpha: 1 - ease((u - 0.7) / 0.3), free: true },
			);
		}
	};

	confetti(0);
	for (const id of pack.order) {
		if (id === "@armsBack") arms(false);
		else if (id === "@armsFront") arms(true);
		else if (id === "@eyes") {
			eye(0);
			eye(1);
		} else if (id === "@brows") {
			brow(0);
			brow(1);
		} else if (id === "@mouth") mouth();
		else if (id === "@desk") desk();
		else {
			const part = parts[id];
			if (!part) continue;
			const alpha =
				id === "fx:blush" ? v("blush") : id === "fx:laptop" ? v("laptop") : 1;
			if (alpha < 0.01) continue;
			const opacity = alpha < 1 ? { alpha } : undefined;
			const bent = flex(id);
			if (part.on === "stage") paint(id, bent, { free: true, ...opacity });
			else if (part.on === "head")
				paint(
					id,
					(x, y) => {
						const at = bent(x, y);
						return head(at[0], at[1], part.depth ?? 0);
					},
					opacity,
				);
			else
				paint(
					id,
					(x, y) => {
						const at = bent(x, y);
						return body(at[0], at[1]);
					},
					opacity,
				);
		}
	}

	if (v("sweat") > 0.01) {
		const u = (time * 0.55) % 1;
		const [dx, dy] = [rig.face[0] - 171, rig.face[1] - 96];
		paint(
			"sweat",
			(x, y) => head(STAGE.width - x + dx, y + dy + 6 + u * 7, 1),
			{ alpha: clamp(v("sweat") * (1 - u ** 3) * ease(u * 6)) },
		);
	}
	const floating = (id: string, at: Point, size: number, alpha: number) => {
		const box = partOf(pack, id)?.box;
		if (!box || alpha < 0.01) return;
		const [cx, cy] = [box[0] + box[2] / 2, box[1] + box[3] / 2];
		paint(id, (x, y) => [at[0] + (x - cx) * size, at[1] + (y - cy) * size], {
			alpha,
			free: true,
		});
	};
	for (let i = 0; i < 3; i++) {
		const rise = (time * 0.3 + i / 3) % 1;
		floating(
			"z",
			[236 + rise * 34 + sin(rise * 7) * 4, 84 - rise * 58],
			0.45 + rise * 0.75,
			v("sleepy") * sin(rise * Math.PI),
		);
		const u = (time * 1.1 - i * 0.18 + 1) % 1;
		const hop = u < 0.4 ? sin((u / 0.4) * Math.PI) * 3 : 0;
		floating("dot", [232 + i * 8, 34 - hop], 1, v("dots") * 0.85);
	}
	plane();
	confetti(1);
}
