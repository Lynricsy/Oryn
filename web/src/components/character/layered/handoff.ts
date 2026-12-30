import { STAGE } from "../format";
import type { LayeredPack, LayerPart, Point } from "./format";
import { type ArmArt, ease } from "./motion";
import type { Warp } from "./scene";

/** 桌面手与另一张画共用的掌心位置。只在换姿势时根据锚点计算一次。 */
export interface Handoff {
	at: Point;
	dir: number;
	draped: boolean;
	pose: "wave" | "hold";
	palm: Point;
}

export function handoff(
	{ parts }: LayeredPack,
	side: "L" | "R",
	from: ArmArt,
	to: ArmArt,
): Handoff | undefined {
	const pose = from === "rest" ? to : to === "rest" ? from : null;
	const arm = parts[`arm${side}:rest`];
	const box = parts[`hand${side}:free`]?.box;
	if (!arm?.pivot || !arm.tip || !box) return;
	const dir = side === "L" ? -1 : 1;
	// 桌面以下还有一段布料的长袖不能随手绕肘转，否则会把裁边翻上来。
	const draped = arm.box[1] + arm.box[3] > STAGE.table + 6;
	const palm: Point = [box[0] + box[2] / 2, box[1] + box[3] / 2];
	if (pose === "hold") {
		const cup = parts["arms:hold"];
		if (
			!cup?.reach ||
			!cup.tip ||
			!cup.pivot ||
			!parts["handL:free"] ||
			!parts["handR:free"] ||
			!parts["armL:rest"]?.tip ||
			!parts["armR:rest"]?.tip ||
			!parts["armL:rest"]?.pivot ||
			!parts["armR:rest"]?.pivot
		)
			return;
		// 手指落在杯沿两侧，杯子在桌面与平捧位置之间接手。
		const x = cup.pivot[0] + dir * (cup.reach.rim[0] + 3);
		const y = cup.tip[1] + (STAGE.table - cup.tip[1]) * 0.42;
		return { at: [x, y], dir, draped, pose, palm };
	}
	const wave = parts[`arm${side}:wave`];
	if (pose !== "wave" || !wave?.front || !wave.tip || !wave.pivot) return;
	const [x, y] = arm.pivot;
	const at: Point = draped
		? [x + dir * 22, (y + arm.tip[1]) / 2]
		: [x + dir * 25, (y + wave.pivot[1]) / 2 - 4];
	return { at, dir, draped, pose, palm };
}

/** 将当前姿势收向交接点。桌面手掌只平移，短袖绕关节沿身体外侧转，长袖自然下垂。 */
export function passingArm(
	{ at, dir, draped, pose, palm }: Handoff,
	weight: number,
	part: LayerPart,
	resting: boolean,
	free: boolean,
): Warp | undefined {
	if (!part.pivot || !part.tip) return;
	const [, top, width, height] = part.box;
	const px = resting ? palm[0] : part.tip[0];
	// 有的举手图把 tip 放在指尖，向掌心退一小段再对齐。
	const py = resting
		? palm[1]
		: Math.max(part.tip[1], top + Math.min(14, height / 4));
	const mx = (at[0] - px) * weight;
	const my = (at[1] - py) * weight;
	if (draped) {
		if (free) return (x, y) => [x + mx, y + my];
		if (resting) {
			const above = Math.max(1, py - top);
			const below = Math.max(1, top + height - py);
			return (x, y) => {
				const near = Math.min(1, Math.max(0, (y - top) / above));
				const over = ease((y - py) / below);
				// 袖里随提腕向身侧轻收，避免下摆变成一截竖直的布管。
				return [
					x + mx * near - dir * weight * 10 * over,
					y + my * near * (1 - over),
				];
			};
		}
		const span = Math.max(1, width * 0.46);
		return (x, y) => [
			x + mx,
			y + my * (1 - 0.68 * ease((dir * (px - x)) / span)),
		];
	}

	// 用两条臂向量的叉积与点积求最短转角，避免角度跨圈导致手指倒翻。
	const [sx, sy] = part.pivot;
	const dx = px - sx,
		dy = py - sy;
	const ex = at[0] - sx,
		ey = at[1] - sy;
	const ratio = Math.hypot(ex, ey) / (Math.hypot(dx, dy) || 1);
	const scale = 1 + (Math.min(1, Math.max(0.45, ratio)) - 1) * weight;
	const rad = Math.atan2(dx * ey - dy * ex, dx * ex + dy * ey) * weight;
	const c = Math.cos(rad) * scale,
		s = Math.sin(rad) * scale;
	const tx =
		pose === "hold"
			? px + mx
			: sx + dx * c - dy * s + dir * 4 * Math.sin(weight * Math.PI);
	const ty = pose === "hold" ? py + my : sy + dx * s + dy * c;
	if (free) return (x, y) => [tx + x - px, ty + y - py];
	return (x, y) => [
		tx + (x - px) * c - (y - py) * s,
		ty + (x - px) * s + (y - py) * c,
	];
}
