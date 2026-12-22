/**
 * 图片标注副本（T28）的纯逻辑：操作模型、撤销 / 重做、按操作把图画到画布上、导出扁平化 PNG。
 *
 * 坐标一律用原图像素坐标；裁剪也是一个操作（最后一次生效，可撤销），其余操作画在裁剪框里。
 * 打码是不透明的实色块（不用模糊：模糊可被还原，也可能透出轮廓）。导出时在新画布上重画、`toBlob("image/png")`，
 * 浏览器只写像素，不带原图的 EXIF / XMP 等元数据（方向在解码时已经转正）。
 */
import i18n from "../../i18n";
import { readImageBlob } from "../../lib/image-blob";

export interface Point {
	x: number;
	y: number;
}

export interface Rect {
	x: number;
	y: number;
	w: number;
	h: number;
}

export type AnnotateTool = "crop" | "arrow" | "number" | "redact";

export type AnnotateOp =
	| { kind: "crop"; rect: Rect }
	| { kind: "redact"; rect: Rect }
	| { kind: "arrow"; from: Point; to: Point }
	| { kind: "number"; at: Point; n: number };

/** 已应用的操作与可重做的操作（撤销把最后一个应用的操作挪进 `undone`）。 */
export interface AnnotateHistory {
	ops: readonly AnnotateOp[];
	undone: readonly AnnotateOp[];
}

export const EMPTY_HISTORY: AnnotateHistory = { ops: [], undone: [] };

/** 新操作：清空可重做的那一串。 */
export function pushOp(h: AnnotateHistory, op: AnnotateOp): AnnotateHistory {
	return { ops: [...h.ops, op], undone: [] };
}

export function undoOp(h: AnnotateHistory): AnnotateHistory {
	const last = h.ops[h.ops.length - 1];
	if (!last) return h;
	return { ops: h.ops.slice(0, -1), undone: [...h.undone, last] };
}

export function redoOp(h: AnnotateHistory): AnnotateHistory {
	const next = h.undone[h.undone.length - 1];
	if (!next) return h;
	return { ops: [...h.ops, next], undone: h.undone.slice(0, -1) };
}

/** 当前生效的裁剪框（没有裁剪时是整张图）。 */
export function cropOf(
	ops: readonly AnnotateOp[],
	width: number,
	height: number,
): Rect {
	for (let i = ops.length - 1; i >= 0; i--) {
		const op = ops[i];
		if (op?.kind === "crop") return op.rect;
	}
	return { x: 0, y: 0, w: width, h: height };
}

/** 下一个编号标记的数字（撤销掉的不占号）。 */
export function nextNumber(ops: readonly AnnotateOp[]): number {
	return ops.filter((o) => o.kind === "number").length + 1;
}

/** 两点围成的矩形，限制在 `bounds` 里、取整到像素（打码边缘不留半透明的抗锯齿像素）。 */
export function rectFrom(a: Point, b: Point, bounds: Rect): Rect {
	const x0 = Math.max(bounds.x, Math.floor(Math.min(a.x, b.x)));
	const y0 = Math.max(bounds.y, Math.floor(Math.min(a.y, b.y)));
	const x1 = Math.min(bounds.x + bounds.w, Math.ceil(Math.max(a.x, b.x)));
	const y1 = Math.min(bounds.y + bounds.h, Math.ceil(Math.max(a.y, b.y)));
	return { x: x0, y: y0, w: Math.max(0, x1 - x0), h: Math.max(0, y1 - y0) };
}

/** 标记的线宽与编号半径随图片尺寸缩放，缩略显示时仍看得清。 */
function strokeOf(width: number, height: number): number {
	return Math.max(3, Math.round(Math.min(width, height) * 0.006));
}

export const REDACT_COLOR = "#000000";
const MARK_COLOR = "#e5484d";

function drawArrow(
	ctx: CanvasRenderingContext2D,
	from: Point,
	to: Point,
	stroke: number,
) {
	const angle = Math.atan2(to.y - from.y, to.x - from.x);
	const head = stroke * 4.5;
	ctx.save();
	ctx.strokeStyle = MARK_COLOR;
	ctx.fillStyle = MARK_COLOR;
	ctx.lineWidth = stroke;
	ctx.lineCap = "round";
	// 线段止于箭头根部，箭尖不被圆头线帽撑钝
	const bx = to.x - Math.cos(angle) * head * 0.8;
	const by = to.y - Math.sin(angle) * head * 0.8;
	ctx.beginPath();
	ctx.moveTo(from.x, from.y);
	ctx.lineTo(bx, by);
	ctx.stroke();
	ctx.beginPath();
	ctx.moveTo(to.x, to.y);
	ctx.lineTo(
		to.x - Math.cos(angle - Math.PI / 7) * head,
		to.y - Math.sin(angle - Math.PI / 7) * head,
	);
	ctx.lineTo(
		to.x - Math.cos(angle + Math.PI / 7) * head,
		to.y - Math.sin(angle + Math.PI / 7) * head,
	);
	ctx.closePath();
	ctx.fill();
	ctx.restore();
}

function drawNumber(
	ctx: CanvasRenderingContext2D,
	at: Point,
	n: number,
	stroke: number,
) {
	const r = stroke * 4;
	ctx.save();
	ctx.fillStyle = MARK_COLOR;
	ctx.strokeStyle = "#ffffff";
	ctx.lineWidth = Math.max(2, stroke * 0.6);
	ctx.beginPath();
	ctx.arc(at.x, at.y, r, 0, Math.PI * 2);
	ctx.fill();
	ctx.stroke();
	ctx.fillStyle = "#ffffff";
	ctx.font = `600 ${Math.round(r * 1.1)}px system-ui, sans-serif`;
	ctx.textAlign = "center";
	ctx.textBaseline = "middle";
	ctx.fillText(String(n), at.x, at.y + r * 0.05);
	ctx.restore();
}

/** 画一个打码块：实色、完全不透明（关掉全局透明度与混合模式）。 */
function drawRedact(ctx: CanvasRenderingContext2D, rect: Rect) {
	ctx.save();
	ctx.globalAlpha = 1;
	ctx.globalCompositeOperation = "source-over";
	ctx.fillStyle = REDACT_COLOR;
	ctx.fillRect(rect.x, rect.y, rect.w, rect.h);
	ctx.restore();
}

/** 裁剪拖动中的预览：框外压暗、虚线框。 */
function drawCropPreview(
	ctx: CanvasRenderingContext2D,
	rect: Rect,
	view: Rect,
	stroke: number,
) {
	ctx.save();
	ctx.fillStyle = "rgba(0,0,0,0.45)";
	ctx.beginPath();
	ctx.rect(view.x, view.y, view.w, view.h);
	ctx.rect(rect.x, rect.y, rect.w, rect.h);
	ctx.fill("evenodd");
	ctx.strokeStyle = "#ffffff";
	ctx.lineWidth = Math.max(1, stroke / 2);
	ctx.setLineDash([stroke * 2, stroke * 1.5]);
	ctx.strokeRect(rect.x, rect.y, rect.w, rect.h);
	ctx.restore();
}

/**
 * 把原图与操作画到 `ctx`（画布尺寸 = 生效裁剪框尺寸）。`draft` 是正在拖动、尚未落定的操作，裁剪草稿只画预览。
 */
export function renderAnnotations(
	ctx: CanvasRenderingContext2D,
	image: CanvasImageSource,
	width: number,
	height: number,
	ops: readonly AnnotateOp[],
	draft?: AnnotateOp | null,
) {
	const view = cropOf(ops, width, height);
	const stroke = strokeOf(width, height);
	ctx.save();
	ctx.setTransform(1, 0, 0, 1, 0, 0);
	ctx.clearRect(0, 0, view.w, view.h);
	ctx.translate(-view.x, -view.y);
	ctx.drawImage(image, 0, 0, width, height);
	const all = draft && draft.kind !== "crop" ? [...ops, draft] : ops;
	for (const op of all) {
		if (op.kind === "redact") drawRedact(ctx, op.rect);
		else if (op.kind === "arrow") drawArrow(ctx, op.from, op.to, stroke);
		else if (op.kind === "number") drawNumber(ctx, op.at, op.n, stroke);
	}
	if (draft?.kind === "crop") drawCropPreview(ctx, draft.rect, view, stroke);
	ctx.restore();
}

/** 解码好的原图：可直接 `drawImage` 的源与像素尺寸。 */
export interface LoadedImage {
	source: CanvasImageSource;
	width: number;
	height: number;
}

/**
 * 取图并解码。`src` 是本机选的文件时直接用它；地址先读成 Blob（见 `readImageBlob`；外站图片读不到时报错，不让画布被
 * 跨域污染）。失败时抛出的错误带可直接显示的原因。
 */
export async function loadAnnotatorImage(
	src: string | Blob,
): Promise<LoadedImage> {
	const blob = typeof src === "string" ? await readImageBlob(src) : src;
	try {
		return await decodeImage(blob);
	} catch {
		throw new Error(i18n.t("imageRead.decode"));
	}
}

/** 有 `createImageBitmap` 用它（按 EXIF 方向转正），否则退到 `<img>`。 */
async function decodeImage(blob: Blob): Promise<LoadedImage> {
	if (typeof createImageBitmap === "function") {
		const bmp = await createImageBitmap(blob, {
			imageOrientation: "from-image",
		});
		return { source: bmp, width: bmp.width, height: bmp.height };
	}
	const url = URL.createObjectURL(blob);
	try {
		const img = new Image();
		img.src = url;
		await img.decode();
		return { source: img, width: img.naturalWidth, height: img.naturalHeight };
	} finally {
		URL.revokeObjectURL(url);
	}
}

/** 在新画布上重画一份（尺寸 = 裁剪框），导出不带元数据的 PNG。 */
export function exportAnnotatedPng(
	image: LoadedImage,
	ops: readonly AnnotateOp[],
	doc: Document = document,
): Promise<Blob> {
	const view = cropOf(ops, image.width, image.height);
	const canvas = doc.createElement("canvas");
	canvas.width = view.w;
	canvas.height = view.h;
	const ctx = canvas.getContext("2d");
	if (!ctx) return Promise.reject(new Error("canvas 2d unavailable"));
	renderAnnotations(ctx, image.source, image.width, image.height, ops);
	return new Promise((resolve, reject) =>
		canvas.toBlob(
			(b) => (b ? resolve(b) : reject(new Error("toBlob failed"))),
			"image/png",
		),
	);
}

/** 副本文件名：去掉原扩展名，加 `-annotated.png`。 */
export function annotatedName(name: string): string {
	const base = name.replace(/\.[^./\\]+$/, "") || "image";
	return `${base}-annotated.png`;
}
