/** 不用 WebGL 画一张：只在拿不到 WebGL、或设备带不动时画静止的姿势。一格一格贴，比 WebGL 慢，所以不拿来放动画。 */
import { STAGE } from "../format";
import { type LayeredPack, type LayerPart, VIEW } from "./format";
import type { Images } from "./load";
import { type Paint, partOf, type Warp } from "./scene";

/** 相邻两格多贴一点，中间不露缝（画布单位）。 */
const LAP = 0.35;

export function drawFlat(
	target: CanvasRenderingContext2D,
	pack: LayeredPack,
	images: Images,
	scene: (paint: Paint) => void,
): void {
	const { width, height } = target.canvas;
	const scale = width / VIEW.width;
	target.setTransform(1, 0, 0, 1, 0, 0);
	target.clearRect(0, 0, width, height);
	const spare = document.createElement("canvas");
	spare.width = width;
	spare.height = height;
	const side = spare.getContext("2d");

	scene((id, warp, { alpha = 1, free = false, within } = {}) => {
		const part = partOf(pack, id);
		const image = images.get(id);
		if (!part || !image || alpha < 0.01) return;
		target.save();
		target.globalAlpha = alpha;
		if (!free) {
			target.beginPath();
			target.rect(0, 0, width, (STAGE.table + 0.3 - VIEW.y) * scale);
			target.clip();
		}
		const cover = within && partOf(pack, within.part);
		const shape = within && images.get(within.part);
		if (within && cover && shape && side) {
			side.globalCompositeOperation = "source-over";
			side.clearRect(0, 0, width, height);
			stick(side, part, image, warp, scale);
			side.globalCompositeOperation = "destination-in";
			stick(side, cover, shape, within.warp, scale);
			target.drawImage(spare, 0, 0);
		} else stick(target, part, image, warp, scale);
		target.restore();
	});
}

function stick(
	ctx: CanvasRenderingContext2D,
	{ box: [x0, y0, w, h], mesh, bend, sheet }: LayerPart,
	image: HTMLImageElement,
	warp: Warp,
	scale: number,
): void {
	const [cols, rows] = mesh ?? (bend || sheet ? [5, 9] : [1, 1]);
	const cw = w / cols;
	const ch = h / rows;
	const px = image.naturalWidth / w;
	const py = image.naturalHeight / h;
	for (let j = 0; j < rows; j++)
		for (let i = 0; i < cols; i++) {
			const x = x0 + i * cw;
			const y = y0 + j * ch;
			const a = warp(x, y);
			const b = warp(x + cw, y);
			const c = warp(x, y + ch);
			const d = warp(x + cw, y + ch);
			// 一格当成平行四边形：右、下两边各取两侧的平均
			const ux = (b[0] - a[0] + d[0] - c[0]) / 2 / cw;
			const uy = (b[1] - a[1] + d[1] - c[1]) / 2 / cw;
			const vx = (c[0] - a[0] + d[0] - b[0]) / 2 / ch;
			const vy = (c[1] - a[1] + d[1] - b[1]) / 2 / ch;
			const lapX = i < cols - 1 ? LAP : 0;
			const lapY = j < rows - 1 ? LAP : 0;
			ctx.save();
			ctx.transform(
				ux * scale,
				uy * scale,
				vx * scale,
				vy * scale,
				(a[0] - VIEW.x) * scale,
				(a[1] - VIEW.y) * scale,
			);
			ctx.drawImage(
				image,
				i * cw * px,
				j * ch * py,
				(cw + lapX) * px,
				(ch + lapY) * py,
				0,
				0,
				cw + lapX,
				ch + lapY,
			);
			ctx.restore();
		}
}
