import { STAGE } from "../format";
import type { LayeredPack, LayerPart, Point } from "./format";
import { ease } from "./motion";
import type { Warp } from "./scene";

/** 桌面手与另一张画共用的掌心位置。角色初始化时确定，起手和收手共用。 */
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
	pose: Handoff["pose"],
): Handoff | undefined {
	const arm = parts[`arm${side}:rest`];
	const box = parts[`hand${side}:free`]?.box;
	if (!arm?.pivot || !arm.tip || !box) return;
	const dir = side === "L" ? -1 : 1;
	// 桌面以下还有一段布料的长袖不能随手绕肘转，否则会把裁边翻上来。
	const hangs = (part: LayerPart) =>
		part.box[1] + part.box[3] > STAGE.table + 6;
	const palm: Point = [box[0] + box[2] / 2, box[1] + box[3] / 2];
	// 平放的长袖在桌沿以下只有延展纹理，交接时只让手掌离桌少许。
	const low = palm[1] - box[3] / 3;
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
		// 合图的切换时刻和杯高两侧必须相同，即使左右袖子的长度不一。
		const draped = hangs(parts["armL:rest"]) || hangs(parts["armR:rest"]);
		const y = draped
			? STAGE.table - 12
			: cup.tip[1] + (STAGE.table - cup.tip[1]) * 0.42;
		return { at: [x, y], dir, draped, pose, palm };
	}
	const wave = parts[`arm${side}:wave`];
	if (!wave?.front || !wave.tip || !wave.pivot) return;
	const [x, y] = arm.pivot;
	const draped = hangs(arm);
	// 举手图也垂到桌沿时，整幅图包含肩褶和下摆。沿用原本绕肩的路线
	// 和时序，不把它当作独立前臂拉到桌面交接。捧杯合图不受此限制。
	if (draped && wave.box[1] + wave.box[3] >= STAGE.table) return;
	const at: Point = draped
		? [x + dir * 18, low]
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
	const [, top, , height] = part.box;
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
			// 袖面只横向跟手。不能抬高桌沿相邻的网格行，否则插值后会露出袖里。
			return (x, y) => [x + mx * ease((y - top) / above), y];
		}
		// 掌心落向桌沿时前臂外转，靠身体一侧的袖根少动。
		// 限制转角，长袖下摆不能横扫到另一侧。
		const turn = (dir * weight * Math.PI) / 6;
		const span = Math.max(1, Math.abs(px - part.pivot[0]));
		const c = Math.cos(turn),
			s = Math.sin(turn);
		return (x, y) => {
			const dx = x - px,
				dy = y - py;
			const inner = ease((-dir * dx - span * 0.44) / span);
			const down = dy - my * 0.42 * inner;
			const u = dx * c - down * s;
			const v = dx * s + down * c;
			return [px + mx + u, py + my + v];
		};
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
	if (!resting && scale < 1) {
		// 折臂不等于缩手。沿臂轴过渡，掌心路径和肘点不动，手指只缩一小部分。
		const length2 = dx * dx + dy * dy || 1;
		const restore = 0.7 * (1 / scale - 1);
		return (x, y) => {
			const along = ((x - sx) * dx + (y - sy) * dy) / length2;
			const k = 1 + restore * ease((along - 0.35) / 0.65);
			return [
				tx + k * ((x - px) * c - (y - py) * s),
				ty + k * ((x - px) * s + (y - py) * c),
			];
		};
	}
	return (x, y) => [
		tx + (x - px) * c - (y - py) * s,
		ty + (x - px) * s + (y - py) * c,
	];
}
