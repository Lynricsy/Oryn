/** 图层角色的画法：姿势由 `puppet.ts` 算，画面用 WebGL；拿不到或带不动时停在一张静止的姿势上。 */
import { type Art, BUSY_MS, CALM_MS } from "../art";
import { type CharacterAction, STAGE } from "../format";
import type { Look } from "../pose";
import { drawFlat } from "./flat";
import { type LayeredPack, VIEW } from "./format";
import { GlSurface } from "./gl";
import { type Images, imagesOf } from "./load";
import { ONCE } from "./motion";
import { Puppet } from "./puppet";
import { paintScene } from "./scene";
import { Strain } from "./strain";

/** 部件图片一般是画布的 3.2 倍，再大只会糊。 */
const MAX_SCALE = 3.2;
/** 隔得太久（页面切走再回来）只当过了这么久。 */
const MAX_GAP_MS = 120;

/** 屏幕清晰度变了（换显示器、缩放页面）时叫一声；返回取消。 */
function watchDensity(changed: () => void): () => void {
	let query: MediaQueryList | undefined;
	const arm = () => {
		query?.removeEventListener("change", again);
		query = window.matchMedia?.(`(resolution: ${window.devicePixelRatio}dppx)`);
		query?.addEventListener("change", again);
	};
	const again = () => {
		arm();
		changed();
	};
	arm();
	return () => query?.removeEventListener("change", again);
}

const onStage = new Set<LayeredArt>();
/** 台上没人时换新的，下次从头量。 */
let strain = new Strain();

export class LayeredArt implements Art {
	readonly rests: readonly CharacterAction[];
	worn: boolean;
	private readonly pack: LayeredPack;
	private readonly wake: () => void;
	private readonly canvas: HTMLCanvasElement;
	private readonly target: CanvasRenderingContext2D;
	private readonly surface: GlSurface | null;
	private readonly watch: ResizeObserver | undefined;
	private readonly unwatchDensity: () => void;
	private images: Images | undefined;
	private puppet: Puppet;
	private readonly seed = Math.random() * 7;
	private action: CharacterAction = "idle";
	/** 外层有多大（CSS 像素）。 */
	private size: readonly [number, number] = [0, 0];
	private last: number | undefined;
	private wanted = 0;
	private gone = false;

	/** `wake`：准备好了，或要停下了，请马上画一帧。`onBroken`：图片取不到。 */
	constructor(
		host: HTMLElement,
		pack: LayeredPack,
		wake: () => void,
		onBroken: () => void,
	) {
		this.pack = pack;
		this.wake = wake;
		this.puppet = new Puppet(pack, this.seed);
		this.surface = GlSurface.get();
		this.worn = !this.surface || strain.level > 1;
		this.rests = [
			...(pack.parts["armL:wave"] ? (["stretch"] as const) : []),
			...(pack.parts["arms:hold"] ? (["sip"] as const) : []),
		];
		this.canvas = document.createElement("canvas");
		this.canvas.ariaHidden = "true";
		// 画布比容器高出头顶那一截；宽高比由 object-fit 保住，脚贴底边
		this.canvas.style.cssText = `position:absolute;left:0;bottom:0;width:100%;height:${(VIEW.height / STAGE.height) * 100}%;object-fit:contain;object-position:bottom;pointer-events:none`;
		const target = this.canvas.getContext("2d");
		if (!target) throw new Error("画布开不出来");
		this.target = target;
		host.replaceChildren(this.canvas);
		this.size = [host.clientWidth, host.clientHeight];
		// 停着的时候也要跟着变清楚；姿势不动
		const sharpen = () => {
			if (this.images && this.fit()) this.draw(this.images);
		};
		this.unwatchDensity = watchDensity(sharpen);
		if (typeof ResizeObserver !== "undefined") {
			this.watch = new ResizeObserver(() => {
				this.size = [host.clientWidth, host.clientHeight];
				sharpen();
			});
			this.watch.observe(host);
		}
		onStage.add(this);
		imagesOf(pack).then(
			(images) => {
				if (this.gone) return;
				this.images = images;
				this.surface?.keep(images);
				this.wake();
			},
			() => {
				if (!this.gone) onBroken();
			},
		);
	}

	once(action: CharacterAction): number | undefined {
		return ONCE[action];
	}

	go(action: CharacterAction, _now: number, still: boolean): void {
		this.action = action;
		if (!still) this.puppet.go(action);
	}

	/** 从此不动，停在当时的姿势上。 */
	giveUp(): void {
		this.worn = true;
		this.wake();
	}

	paint(now: number, look: Look, still: boolean): number {
		const { images } = this;
		if (!images) return Number.POSITIVE_INFINITY;
		if (this.surface?.lost && !this.worn) {
			this.worn = true;
			still = true;
		}
		if (still) {
			// 恢复动起来时，从停着的这个姿势接着
			this.last = undefined;
			this.puppet = Puppet.still(this.pack, this.action, this.seed);
			this.draw(images);
			return BUSY_MS;
		}
		// 不动的时候换过动作：从那个姿势接着做现在的
		if (this.puppet.action !== this.action) this.puppet.go(this.action);
		const gap = this.last === undefined ? 16 : now - this.last;
		this.puppet.run(Math.min(MAX_GAP_MS, gap), look);
		const began = performance.now();
		this.draw(images);
		if (this.last !== undefined && gap < 1000) {
			const done = performance.now();
			strain.add(done, done - began, this.wanted, gap);
			if (strain.level > 1) for (const art of onStage) art.giveUp();
		}
		this.last = now;
		this.wanted =
			(this.puppet.lively ? BUSY_MS : CALM_MS) * (strain.level > 0 ? 2 : 1);
		return this.wanted;
	}

	destroy(): void {
		this.gone = true;
		this.watch?.disconnect();
		this.unwatchDensity();
		onStage.delete(this);
		if (onStage.size === 0) strain = new Strain();
		if (this.images) this.surface?.drop(this.images);
	}

	private draw(images: Images): void {
		this.fit();
		const scene = (paint: Parameters<typeof paintScene>[1]) =>
			paintScene(this.puppet, paint);
		if (this.surface && !this.surface.lost)
			this.surface.draw(this.target, this.pack, images, scene);
		else drawFlat(this.target, this.pack, images, scene);
	}

	/** 画布够不够清楚。外层会在滚动时连续缩放：差得不多时让浏览器缩，不重开画布。返回有没有重开。 */
	private fit(): boolean {
		const [width, height] = this.size;
		const { canvas } = this;
		const scale = Math.min(
			MAX_SCALE,
			Math.min(width / STAGE.width, height / STAGE.height) *
				(window.devicePixelRatio || 1),
		);
		const w = Math.round(VIEW.width * scale);
		const h = Math.round(VIEW.height * scale);
		const near = canvas.width / canvas.height;
		const same = Math.abs(near / (VIEW.width / VIEW.height) - 1) < 0.02;
		if (w < 2 || (same && Math.abs(w / canvas.width - 1) < 0.2)) return false;
		canvas.width = w;
		canvas.height = h;
		return true;
	}
}
