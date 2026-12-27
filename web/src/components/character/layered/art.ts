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

const onStage = new Set<LayeredArt>();
/** 台上没人时换新的，下次从头量。 */
let strain = new Strain();

export class LayeredArt implements Art {
	readonly rests: readonly CharacterAction[];
	worn: boolean;
	private readonly pack: LayeredPack;
	private readonly wake: () => void;
	private readonly canvas: HTMLCanvasElement;
	private readonly target: CanvasRenderingContext2D | null;
	private readonly surface: GlSurface | null;
	private readonly watch: ResizeObserver | undefined;
	private images: Images | undefined;
	private puppet: Puppet;
	private action: CharacterAction = "idle";
	private scale = 1;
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
		this.puppet = new Puppet(pack, Math.random() * 7);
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
		this.target = this.canvas.getContext("2d");
		host.replaceChildren(this.canvas);
		this.fit(host.clientWidth, host.clientHeight);
		if (typeof ResizeObserver !== "undefined") {
			this.watch = new ResizeObserver(() =>
				this.fit(host.clientWidth, host.clientHeight),
			);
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
			this.last = undefined;
			this.draw(images, Puppet.still(this.pack, this.action));
			// 恢复动起来时，从现在这个动作接着
			this.puppet.go(this.action);
			return BUSY_MS;
		}
		const gap = this.last === undefined ? 16 : now - this.last;
		this.puppet.run(Math.min(MAX_GAP_MS, gap), look);
		const began = performance.now();
		this.draw(images, this.puppet);
		if (this.last !== undefined && gap < 1000) {
			strain.add(performance.now() - began, this.wanted, gap, onStage.size);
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
		onStage.delete(this);
		if (onStage.size === 0) strain = new Strain();
		if (this.images && !this.surface?.lost) this.surface?.drop(this.images);
	}

	private draw(images: Images, puppet: Puppet): void {
		if (!this.target) return;
		const scene = (paint: Parameters<typeof paintScene>[1]) =>
			paintScene(puppet, paint);
		const width = Math.round(VIEW.width * this.scale);
		if (this.canvas.width !== width) {
			this.canvas.width = width;
			this.canvas.height = Math.round(VIEW.height * this.scale);
		}
		if (this.surface && !this.surface.lost)
			this.surface.draw(this.target, this.pack, images, scene);
		else drawFlat(this.target, this.pack, images, scene);
	}

	/** 外层会在滚动时连续缩放：差得不多时让浏览器缩，不重开画布。 */
	private fit(width: number, height: number): void {
		const want = Math.min(
			MAX_SCALE,
			Math.min(width / STAGE.width, height / STAGE.height) *
				(window.devicePixelRatio || 1),
		);
		if (want <= 0 || Math.abs(want / this.scale - 1) < 0.2) return;
		this.scale = want;
		if (this.images) this.wake();
	}
}
