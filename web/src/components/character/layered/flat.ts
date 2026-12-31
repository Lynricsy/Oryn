/** 不用 WebGL 画一张：只在拿不到 WebGL、或设备带不动时画静止的姿势。一格一格贴，比 WebGL 慢，所以不拿来放动画。 */
import { STAGE } from "../format";
import { type LayeredPack, type LayerPart, VIEW } from "./format";
import { LIP_PART } from "./lips";
import type { Images } from "./load";
import { meshOf, type Paint, partOf, type Warp } from "./scene";

/** 相邻两格重叠几个像素。格子的边会被抹半透明，重叠太窄就会透出底色，看着像网格线。 */
const LAP = 2.5;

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
	const iris = sheet(width, height);
	const white = sheet(width, height);

	scene((id, warp, { alpha = 1, free = false, within, lips } = {}) => {
		lips?.refresh();
		const part = lips ? LIP_PART : partOf(pack, id);
		const image = lips ? lips.canvas : images.get(id);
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
		if (within && cover && shape && iris && white) {
			// 先各自拼好整张，再裁一次：分格的部件逐格裁会把别的格子也裁没
			white.clearRect(0, 0, width, height);
			stick(white, cover, shape, within.warp, scale);
			iris.globalCompositeOperation = "source-over";
			iris.clearRect(0, 0, width, height);
			stick(iris, part, image, warp, scale);
			iris.globalCompositeOperation = "destination-in";
			iris.drawImage(white.canvas, 0, 0);
			target.drawImage(iris.canvas, 0, 0);
		} else stick(target, part, image, warp, scale);
		target.restore();
	});
}

function sheet(width: number, height: number) {
	const canvas = document.createElement("canvas");
	canvas.width = width;
	canvas.height = height;
	return canvas.getContext("2d");
}

function stick(
	ctx: CanvasRenderingContext2D,
	part: LayerPart,
	image: HTMLImageElement | HTMLCanvasElement,
	warp: Warp,
	scale: number,
): void {
	const [x0, y0, w, h] = part.box;
	const [cols, rows] = meshOf(part);
	const cw = w / cols;
	const ch = h / rows;
	const [iw, ih] =
		image instanceof HTMLCanvasElement
			? [image.width, image.height]
			: [image.naturalWidth, image.naturalHeight];
	const px = iw / w;
	const py = ih / h;
	const lap = LAP / scale;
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
			const lapX = i < cols - 1 ? lap : 0;
			const lapY = j < rows - 1 ? lap : 0;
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
