/**
 * 在一个容器里播放角色。所有角色共用一个时钟：平静时约每秒 15 帧、有动作时约 30 帧、换动作时跟着屏幕刷新，
 * 两帧之间真的歇着。看不见、页面在后台、外面叫停、或开了减少动态效果时一帧也不画。
 */
import { clamp } from "./curve";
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

const CALM_MS = 64;
const BUSY_MS = 32;
const BLEND_MS = 340;
const POKE_BLEND_MS = 130;
/** 闲着的小动作：刚闲下来等多久、之后隔多久；几个角色之间至少错开多久。 */
const FIRST_REST_MS = [9_000, 18_000] as const;
const NEXT_REST_MS = [22_000, 48_000] as const;
const TURN_MS = 9_000;
const SLEEP_AFTER_MS = 90_000;
/** 鼠标停住多久后，视线收回来。 */
const LOOK_MS = 2_600;
const RESTS = ["stretch", "sip", "yawn"] as const;

const between = ([a, b]: readonly [number, number]) =>
	a + Math.random() * (b - a);

const live = new Set<CharacterPlayer>();
let frame = 0;
let timer: ReturnType<typeof setTimeout> | undefined;
/** 上一个大动作是什么时候：同台的角色轮着来，不一起动。 */
let lastRest = Number.NEGATIVE_INFINITY;
let pointer: { x: number; y: number; at: number } | null = null;

function loop(now: number): void {
	frame = 0;
	let next = Number.POSITIVE_INFINITY;
	for (const player of live) next = Math.min(next, player.advance(now));
	if (next === Number.POSITIVE_INFINITY) return;
	if (next < 12) request();
	else timer = setTimeout(request, next - 8);
}
function request(): void {
	if (timer !== undefined) clearTimeout(timer);
	timer = undefined;
	if (!document.hidden && frame === 0) frame = requestAnimationFrame(loop);
}
const onPointer = (e: PointerEvent) => {
	if (e.pointerType === "mouse")
		pointer = { x: e.clientX, y: e.clientY, at: performance.now() };
};
function join(player: CharacterPlayer): void {
	if (live.size === 0) {
		document.addEventListener("visibilitychange", request);
		window.addEventListener("pointermove", onPointer, { passive: true });
	}
	live.add(player);
	request();
}
function leave(player: CharacterPlayer): void {
	live.delete(player);
	if (live.size > 0) return;
	document.removeEventListener("visibilitychange", request);
	window.removeEventListener("pointermove", onPointer);
	if (timer !== undefined) clearTimeout(timer);
	timer = undefined;
	cancelAnimationFrame(frame);
	frame = 0;
}

let instances = 0;

export class CharacterPlayer {
	private readonly host: HTMLElement;
	private readonly rig: Rig;
	private readonly nodes = new Map<string, Element[]>();
	private readonly painted = new Map<string, Attrs>();
	private readonly watch: IntersectionObserver | undefined;
	private readonly look: Look = { x: 0, y: 0, on: 0 };
	private aim = { x: 0, y: 0, at: Number.NEGATIVE_INFINITY };
	/** 小动作播完要回到的动作。 */
	private base: CharacterAction = "idle";
	private action: CharacterAction = "idle";
	private startedAt = performance.now();
	private from: Pose | null = null;
	private pose: Pose | null = null;
	private calm = false;
	private drawnAt = Number.NEGATIVE_INFINITY;
	private restSince = this.startedAt;
	private nextRest = this.startedAt + between(FIRST_REST_MS);
	private lastRest: CharacterAction | null = null;
	private visible = true;
	private paused = false;
	private reduced = false;

	constructor(host: HTMLElement, pack: CharacterPack) {
		this.host = host;
		this.rig = rigOf(pack, Math.random() * 7);
		host.innerHTML = `<svg viewBox="0 0 ${STAGE.width} ${STAGE.height}" preserveAspectRatio="xMidYMax meet" aria-hidden="true" style="display:block;width:100%;height:100%;overflow:visible;${colorVars(this.rig, true)}">${stageMarkup(this.rig, `ch${++instances}`)}</svg>`;
		for (const el of host.querySelectorAll("[data-k]")) {
			const key = el.getAttribute("data-k") ?? "";
			const same = this.nodes.get(key);
			if (same) same.push(el);
			else this.nodes.set(key, [el]);
			el.removeAttribute("data-k");
		}
		this.paint(this.startedAt);
		if (typeof IntersectionObserver !== "undefined") {
			this.watch = new IntersectionObserver((entries) => {
				this.visible = entries.at(-1)?.isIntersecting ?? true;
				if (this.visible) request();
			});
			this.watch.observe(host);
		}
		join(this);
	}

	/** 换成某个动作；只播一遍的播完回到空闲。 */
	play(action: CharacterAction): void {
		if (ONCE[action]) this.base = "idle";
		else if (action === this.base && !ONCE[this.action]) return;
		else this.base = action;
		this.restSince = performance.now();
		// 刚忙完先安静待着，不马上伸懒腰
		this.nextRest = this.restSince + between(FIRST_REST_MS);
		this.go(action);
	}

	/** 被点了一下；睡着的会醒。 */
	poke(): void {
		if (this.action === "sleep") this.base = "idle";
		this.restSince = performance.now();
		this.go("poke");
	}

	setPaused(paused: boolean): void {
		this.paused = paused;
		if (!paused) request();
	}

	/** 减少动态效果：只换姿势，不动。 */
	setReduced(reduced: boolean): void {
		if (this.reduced === reduced) return;
		this.reduced = reduced;
		this.action = this.base;
		this.from = null;
		this.paint(performance.now());
		request();
	}

	destroy(): void {
		leave(this);
		this.watch?.disconnect();
		this.host.replaceChildren();
	}

	/** 走到 `now`，返回多少毫秒后要再画；不用再画时是无穷大。 */
	advance(now: number): number {
		if (!this.visible || this.paused || this.reduced)
			return Number.POSITIVE_INFINITY;
		const left = this.drawnAt + this.step - now;
		if (left > 3) return left;
		const passed = Math.min(120, now - this.drawnAt);
		this.drawnAt = now;
		this.settle(now);
		this.follow(now, passed);
		this.paint(now);
		return this.step;
	}

	private get step(): number {
		return this.from ? 0 : this.calm ? CALM_MS : BUSY_MS;
	}

	private go(action: CharacterAction): void {
		this.from = this.reduced ? null : this.pose;
		this.action = action;
		this.startedAt = performance.now();
		if (this.reduced) {
			// 不动的时候没有「播完」：只播一遍的动作停在它的姿势上，直到换成别的
			this.paint(this.startedAt);
			return;
		}
		request();
	}

	/** 播完的收尾；闲着时隔一阵来一个小动作，久了睡着。 */
	private settle(now: number): void {
		const length = ONCE[this.action];
		if (length && now - this.startedAt > length) this.go(this.base);
		if (this.base !== "idle" || this.action !== "idle") return;
		if (now - this.restSince > SLEEP_AFTER_MS) {
			this.go("sleep");
			return;
		}
		if (now < this.nextRest || now - lastRest < TURN_MS) return;
		const choices = RESTS.filter((r) => r !== this.lastRest);
		const rest = choices[Math.floor(Math.random() * choices.length)];
		if (!rest) return;
		lastRest = now;
		this.lastRest = rest;
		this.nextRest = now + between(NEXT_REST_MS);
		this.go(rest);
	}

	/** 视线追着鼠标，停住一会儿就收回来。 */
	private follow(now: number, passed: number): void {
		if (pointer && pointer.at > this.aim.at) {
			const box = this.host.getBoundingClientRect();
			this.aim = {
				x: clamp((pointer.x - box.left - box.width / 2) / 320, -1, 1),
				y: clamp((pointer.y - box.top - box.height / 2) / 240, -1, 1),
				at: pointer.at,
			};
		}
		const on = now - this.aim.at < LOOK_MS;
		const k = 1 - 0.994 ** passed;
		this.look.x += ((on ? this.aim.x : 0) - this.look.x) * k;
		this.look.y += ((on ? this.aim.y : 0) - this.look.y) * k;
		this.look.on += ((on ? 1 : 0) - this.look.on) * 0.1;
	}

	private paint(now: number): void {
		const t = now - this.startedAt;
		let pose = this.reduced
			? stillPose(this.rig, this.action)
			: poseAt(this.rig, this.action, t, now, this.look);
		if (this.from) {
			const k = t / (this.action === "poke" ? POKE_BLEND_MS : BLEND_MS);
			if (k < 1) pose = blend(this.from, pose, k);
			else this.from = null;
		}
		const was = this.pose;
		this.pose = pose;
		// 只剩呼吸和慢慢的起伏时，少画几帧看不出差别
		this.calm =
			(this.action === "idle" || this.action === "sleep") &&
			was !== null &&
			Math.abs(pose.eo - was.eo) < 0.005 &&
			Math.abs(pose.ear - was.ear) < 0.5 &&
			Math.abs(pose.lx - was.lx) < 0.12;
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
	}
}
