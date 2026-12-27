/** 矢量角色的画法：画面是一棵 SVG，每帧只改属性。 */
import { type Art, BUSY_MS, CALM_MS } from "./art";
import {
	type CharacterAction,
	type CharacterPack,
	ONCE,
	type Rig,
	rigOf,
	STAGE,
} from "./format";
import { type Attrs, stageFrame } from "./frame";
import { colorVars, stageMarkup } from "./markup";
import { blend, type Look, type Pose, poseAt, stillPose } from "./pose";

const BLEND_MS = 340;
const POKE_BLEND_MS = 130;

let instances = 0;

export class DrawnArt implements Art {
	readonly rests = ["stretch", "sip", "yawn"] as const;
	readonly worn = false;
	private readonly rig: Rig;
	private readonly nodes = new Map<string, Element[]>();
	private readonly painted = new Map<string, Attrs>();
	private action: CharacterAction = "idle";
	private startedAt = performance.now();
	private from: Pose | null = null;
	private pose: Pose | null = null;

	constructor(host: HTMLElement, pack: CharacterPack) {
		this.rig = rigOf(pack, Math.random() * 7);
		host.innerHTML = `<svg viewBox="0 0 ${STAGE.width} ${STAGE.height}" preserveAspectRatio="xMidYMax meet" aria-hidden="true" style="display:block;width:100%;height:100%;overflow:visible;${colorVars(this.rig, true)}">${stageMarkup(this.rig, `ch${++instances}`)}</svg>`;
		for (const el of host.querySelectorAll("[data-k]")) {
			const key = el.getAttribute("data-k") ?? "";
			const same = this.nodes.get(key);
			if (same) same.push(el);
			else this.nodes.set(key, [el]);
			el.removeAttribute("data-k");
		}
	}

	once(action: CharacterAction): number | undefined {
		return ONCE[action];
	}

	go(action: CharacterAction, now: number, still: boolean): void {
		this.from = still ? null : this.pose;
		this.action = action;
		this.startedAt = now;
	}

	destroy(): void {}

	paint(now: number, look: Look, still: boolean): number {
		const t = now - this.startedAt;
		let pose = still
			? stillPose(this.rig, this.action)
			: poseAt(this.rig, this.action, t, now, look);
		if (this.from) {
			const k = t / (this.action === "poke" ? POKE_BLEND_MS : BLEND_MS);
			if (k < 1) pose = blend(this.from, pose, k);
			else this.from = null;
		}
		const was = this.pose;
		this.pose = pose;
		const next = stageFrame(this.rig, pose);
		for (const [key, attrs] of Object.entries(next)) {
			const nodes = this.nodes.get(key);
			if (!nodes) continue;
			const old = this.painted.get(key);
			for (const [name, value] of Object.entries(attrs)) {
				if (old?.[name] === value) continue;
				for (const el of nodes)
					if (value) el.setAttribute(name, value);
					else el.removeAttribute(name);
			}
			this.painted.set(key, old ? Object.assign(old, attrs) : { ...attrs });
		}
		// 换动作的过渡跟着屏幕刷新
		if (this.from) return 0;
		// 只剩呼吸和慢慢的起伏时，少画几帧看不出差别
		const calm =
			(this.action === "idle" || this.action === "sleep") &&
			was !== null &&
			Math.abs(pose.eo - was.eo) < 0.005 &&
			Math.abs(pose.ear - was.ear) < 0.5 &&
			Math.abs(pose.lx - was.lx) < 0.12;
		return calm ? CALM_MS : BUSY_MS;
	}
}
