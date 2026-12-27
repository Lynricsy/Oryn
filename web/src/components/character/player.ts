/**
 * 在一个容器里播放角色：什么时候做什么由它定，怎么画交给 `Art`（矢量角色 `drawn.ts`，图层角色 `layered/art.ts`）。
 * 所有角色共用一个时钟：平静时约每秒 15 帧、有动作时约 30 帧，两帧之间真的歇着。看不见、页面在后台、外面叫停、
 * 或开了减少动态效果时一帧也不画。
 */
import type { Art } from "./art";
import { clamp } from "./curve";
import { DrawnArt } from "./drawn";
import type { Character, CharacterAction } from "./format";
import { LayeredArt } from "./layered/art";
import type { Look } from "./pose";

/** 闲着的小动作：刚闲下来等多久、之后隔多久；几个角色之间至少错开多久。 */
const FIRST_REST_MS = [9_000, 18_000] as const;
const NEXT_REST_MS = [22_000, 48_000] as const;
const TURN_MS = 9_000;
const SLEEP_AFTER_MS = 90_000;
/** 鼠标停住多久后，视线收回来。 */
const LOOK_MS = 2_600;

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

export class CharacterPlayer {
	private readonly host: HTMLElement;
	private readonly art: Art;
	private readonly watch: IntersectionObserver | undefined;
	private readonly look: Look = { x: 0, y: 0, on: 0 };
	private aim = { x: 0, y: 0, at: Number.NEGATIVE_INFINITY };
	/** 小动作播完要回到的动作。 */
	private base: CharacterAction = "idle";
	private action: CharacterAction = "idle";
	private startedAt = performance.now();
	/** 再过多久画下一帧。 */
	private step = 0;
	private drawnAt = Number.NEGATIVE_INFINITY;
	private restSince = this.startedAt;
	private nextRest = this.startedAt + between(FIRST_REST_MS);
	private lastRest: CharacterAction | null = null;
	private visible = true;
	private paused = false;
	private reduced = false;

	/** `onBroken`：图片加载不出来时叫一声，外面换成别的头像。 */
	constructor(host: HTMLElement, pack: Character, onBroken: () => void) {
		this.host = host;
		this.art =
			pack.v === 2
				? new LayeredArt(host, pack, () => this.refresh(), onBroken)
				: new DrawnArt(host, pack);
		this.refresh();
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
		if (this.art.once(action)) this.base = "idle";
		else if (action === this.base && !this.art.once(this.action)) return;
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
		// 动作接着原来的时间走，不从头再来一遍
		this.action = this.base;
		this.art.go(this.base, this.startedAt, true);
		this.refresh();
	}

	destroy(): void {
		leave(this);
		this.watch?.disconnect();
		this.art.destroy();
		this.host.replaceChildren();
	}

	/** 走到 `now`，返回多少毫秒后要再画；不用再画时是无穷大。 */
	advance(now: number): number {
		if (!this.visible || this.paused || this.still)
			return Number.POSITIVE_INFINITY;
		const left = this.drawnAt + this.step - now;
		if (left > 3) return left;
		const passed = Math.min(120, now - this.drawnAt);
		this.drawnAt = now;
		this.settle(now);
		this.follow(now, passed);
		this.step = this.art.paint(now, this.look, false);
		return this.step;
	}

	/** 只换姿势，不动：主人要求减少动态效果，或设备画不动。 */
	private get still(): boolean {
		return this.reduced || this.art.worn;
	}

	/** 马上照现在的样子画一帧：图片刚加载好，或刚变成不动。被叫停时也画摆好的姿势，不画动作的开头。 */
	private refresh(): void {
		const still = this.still || this.paused;
		this.step = this.art.paint(performance.now(), this.look, still);
		request();
	}

	private go(action: CharacterAction): void {
		this.action = action;
		this.startedAt = performance.now();
		this.art.go(action, this.startedAt, this.still);
		// 不动的时候没有「播完」：只播一遍的动作停在它的姿势上，直到换成别的
		if (this.still) this.refresh();
		else {
			this.step = 0;
			request();
		}
	}

	/** 播完的收尾；闲着时隔一阵来一个小动作，久了睡着。 */
	private settle(now: number): void {
		const length = this.art.once(this.action);
		if (length && now - this.startedAt > length) this.go(this.base);
		if (this.base !== "idle" || this.action !== "idle") return;
		if (now - this.restSince > SLEEP_AFTER_MS) {
			this.go("sleep");
			return;
		}
		if (now < this.nextRest || now - lastRest < TURN_MS) return;
		const { rests } = this.art;
		const choices =
			rests.length > 1 ? rests.filter((r) => r !== this.lastRest) : rests;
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
}
