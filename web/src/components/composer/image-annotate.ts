/**
 * 图片编辑（T28）的纯逻辑：标记模型、撤销 / 重做、命中与变形、把图和标记画到画布上、导出扁平化 PNG。
 *
 * 坐标与线宽一律用原图像素。一张图的编辑是一组标记加一个裁剪框（{@link AnnotateDoc}），每次改动存一份快照，撤销一次退一步。
 * 打码是不透明的实色块（不用模糊、像素化：可能被还原，也可能透出轮廓）。导出时在新画布上重画、`toBlob("image/png")`，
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

/** 颜色与线宽（原图像素）；文字的字号、编号的半径由线宽推出。 */
export interface MarkStyle {
	color: string;
	size: number;
}

export type StyledMark = { id: number } & MarkStyle &
	(
		| { kind: "pen" | "highlighter"; points: readonly Point[] }
		| { kind: "arrow"; from: Point; to: Point }
		| { kind: "rect" | "ellipse"; rect: Rect }
		| { kind: "text"; at: Point; text: string }
		| { kind: "number"; at: Point; n: number }
	);
export type Mark = StyledMark | { id: number; kind: "redact"; rect: Rect };

export type AnnotateTool = "select" | "crop" | Mark["kind"];

/** 一张图上的全部编辑；`crop` 为空时是整张图。 */
export interface AnnotateDoc {
	marks: readonly Mark[];
	crop: Rect | null;
}

export interface AnnotateHistory {
	past: readonly AnnotateDoc[];
	now: AnnotateDoc;
	future: readonly AnnotateDoc[];
}

export const EMPTY_HISTORY: AnnotateHistory = {
	past: [],
	now: { marks: [], crop: null },
	future: [],
};

/** 记下一次改动：清空可重做的那一串。 */
export function commitDoc(
	h: AnnotateHistory,
	now: AnnotateDoc,
): AnnotateHistory {
	return { past: [...h.past, h.now], now, future: [] };
}

export function undoDoc(h: AnnotateHistory): AnnotateHistory {
	const now = h.past.at(-1);
	if (!now) return h;
	return { past: h.past.slice(0, -1), now, future: [h.now, ...h.future] };
}

export function redoDoc(h: AnnotateHistory): AnnotateHistory {
	const now = h.future[0];
	if (!now) return h;
	return { past: [...h.past, h.now], now, future: h.future.slice(1) };
}

/** 换掉 id 相同的标记，没有就加在最上面。 */
export function putMark(doc: AnnotateDoc, mark: Mark): AnnotateDoc {
	const known = doc.marks.some((m) => m.id === mark.id);
	return {
		...doc,
		marks: known
			? doc.marks.map((m) => (m.id === mark.id ? mark : m))
			: [...doc.marks, mark],
	};
}

export function removeMark(doc: AnnotateDoc, id: number): AnnotateDoc {
	return { ...doc, marks: doc.marks.filter((m) => m.id !== id) };
}

export function hasRedaction(doc: AnnotateDoc): boolean {
	return doc.marks.some((m) => m.kind === "redact");
}

/** 下一个编号：图上最大的加一。 */
export function nextNumber(doc: AnnotateDoc): number {
	return (
		Math.max(0, ...doc.marks.map((m) => (m.kind === "number" ? m.n : 0))) + 1
	);
}

/** 两点围成的矩形，限制在 `bounds` 里、取整到像素（打码边缘不留半透明的抗锯齿像素）。 */
export function rectFrom(a: Point, b: Point, bounds: Rect): Rect {
	const x0 = Math.max(bounds.x, Math.floor(Math.min(a.x, b.x)));
	const y0 = Math.max(bounds.y, Math.floor(Math.min(a.y, b.y)));
	const x1 = Math.min(bounds.x + bounds.w, Math.ceil(Math.max(a.x, b.x)));
	const y1 = Math.min(bounds.y + bounds.h, Math.ceil(Math.max(a.y, b.y)));
	return { x: x0, y: y0, w: Math.max(0, x1 - x0), h: Math.max(0, y1 - y0) };
}

/** 从 `a` 拖到 `b` 时保持宽高比 `ratio`（按住 Shift），碰到 `bounds` 的边就停。 */
export function keepRatio(
	a: Point,
	b: Point,
	ratio: number,
	bounds: Rect,
): Point {
	const left = b.x < a.x;
	const up = b.y < a.y;
	const w = Math.min(
		Math.max(Math.abs(b.x - a.x), Math.abs(b.y - a.y) * ratio),
		left ? a.x - bounds.x : bounds.x + bounds.w - a.x,
		(up ? a.y - bounds.y : bounds.y + bounds.h - a.y) * ratio,
	);
	return { x: a.x + (left ? -w : w), y: a.y + (up ? -w : w) / ratio };
}

/** 箭头终点吸附到最近的 45° 方向（按住 Shift）。 */
export function snapAngle(from: Point, to: Point): Point {
	const step = Math.PI / 4;
	const angle =
		Math.round(Math.atan2(to.y - from.y, to.x - from.x) / step) * step;
	const len = Math.hypot(to.x - from.x, to.y - from.y);
	return {
		x: from.x + Math.cos(angle) * len,
		y: from.y + Math.sin(angle) * len,
	};
}

/** 矩形上的一个把手：-1 / 0 / 1 是左（上）边、中间、右（下）边。 */
export interface RectHandle {
	x: -1 | 0 | 1;
	y: -1 | 0 | 1;
}

export const CORNERS: readonly RectHandle[] = [
	{ x: -1, y: -1 },
	{ x: 1, y: -1 },
	{ x: 1, y: 1 },
	{ x: -1, y: 1 },
];
export const CROP_HANDLES: readonly RectHandle[] = [
	...CORNERS,
	{ x: 0, y: -1 },
	{ x: 1, y: 0 },
	{ x: 0, y: 1 },
	{ x: -1, y: 0 },
];

export function handlePoint(r: Rect, h: RectHandle): Point {
	return { x: r.x + ((h.x + 1) / 2) * r.w, y: r.y + ((h.y + 1) / 2) * r.h };
}

/** 把一个把手拖到 `p`，对面的边不动；拖过对面就翻过去。`ratio` 给出时四角保持这个宽高比。 */
export function resizeRect(
	r: Rect,
	h: RectHandle,
	p: Point,
	bounds: Rect,
	ratio?: number,
): Rect {
	const fixed = {
		x: h.x < 0 ? r.x + r.w : r.x,
		y: h.y < 0 ? r.y + r.h : r.y,
	};
	const free = {
		x: h.x === 0 ? r.x + r.w : p.x,
		y: h.y === 0 ? r.y + r.h : p.y,
	};
	return rectFrom(
		fixed,
		ratio && h.x !== 0 && h.y !== 0
			? keepRatio(fixed, free, ratio, bounds)
			: free,
		bounds,
	);
}

/** 平移裁剪框，不出 `bounds`。 */
export function moveRect(r: Rect, dx: number, dy: number, bounds: Rect): Rect {
	return {
		...r,
		x: Math.min(
			bounds.x + bounds.w - r.w,
			Math.max(bounds.x, Math.round(r.x + dx)),
		),
		y: Math.min(
			bounds.y + bounds.h - r.h,
			Math.max(bounds.y, Math.round(r.y + dy)),
		),
	};
}

export function moveMark(mark: Mark, dx: number, dy: number): Mark {
	const by = (p: Point): Point => ({ x: p.x + dx, y: p.y + dy });
	switch (mark.kind) {
		case "pen":
		case "highlighter":
			return { ...mark, points: mark.points.map(by) };
		case "arrow":
			return { ...mark, from: by(mark.from), to: by(mark.to) };
		case "text":
		case "number":
			return { ...mark, at: by(mark.at) };
		default:
			return {
				...mark,
				// 打码边缘对齐像素
				rect: {
					...mark.rect,
					x: Math.round(mark.rect.x + dx),
					y: Math.round(mark.rect.y + dy),
				},
			};
	}
}

/** 选中时能拖的把手：箭头两端，矩形、椭圆与打码的四角。 */
export function markHandles(mark: Mark): Point[] {
	if (mark.kind === "arrow") return [mark.from, mark.to];
	if ("rect" in mark) return CORNERS.map((h) => handlePoint(mark.rect, h));
	return [];
}

/** 把 {@link markHandles} 的第 `index` 个把手拖到 `p`。 */
export function dragMarkHandle(
	mark: Mark,
	index: number,
	p: Point,
	bounds: Rect,
	constrain: boolean,
): Mark {
	if (mark.kind === "arrow") {
		const end = index === 0 ? "from" : "to";
		const other = index === 0 ? mark.to : mark.from;
		return { ...mark, [end]: constrain ? snapAngle(other, p) : p };
	}
	const corner = CORNERS[index];
	if (!("rect" in mark) || !corner) return mark;
	const { rect } = mark;
	return {
		...mark,
		rect: resizeRect(
			rect,
			corner,
			p,
			bounds,
			constrain ? rect.w / rect.h : undefined,
		),
	};
}

const FONT =
	'system-ui, -apple-system, "PingFang SC", "Noto Sans CJK SC", sans-serif';
export const TEXT_LINE = 1.25;
export const TEXT_WEIGHT = 600;
export const textFont = (size: number): string =>
	`${TEXT_WEIGHT} ${size}px ${FONT}`;
export const TEXT_FAMILY = FONT;

/** 文字的字号（原图像素）。 */
export function fontSizeOf(style: MarkStyle): number {
	return style.size * 6;
}

function badgeRadius(style: MarkStyle): number {
	return style.size * 3.6;
}

let measurer: CanvasRenderingContext2D | null | undefined;

/** 一段文字占的宽高（原图像素）。 */
export function textSize(
	text: string,
	style: MarkStyle,
): { w: number; h: number } {
	measurer ??= document.createElement("canvas").getContext("2d");
	const font = fontSizeOf(style);
	const lines = text.split("\n");
	if (!measurer) return { w: font, h: lines.length * font * TEXT_LINE };
	measurer.font = textFont(font);
	let w = 0;
	for (const line of lines) w = Math.max(w, measurer.measureText(line).width);
	return { w, h: lines.length * font * TEXT_LINE };
}

/** 标记的外框，含线宽。 */
export function markBounds(mark: Mark): Rect {
	switch (mark.kind) {
		case "redact":
			return mark.rect;
		case "text":
			return { ...mark.at, ...textSize(mark.text, mark) };
		case "number": {
			const r = badgeRadius(mark);
			return { x: mark.at.x - r, y: mark.at.y - r, w: r * 2, h: r * 2 };
		}
		case "rect":
		case "ellipse": {
			const half = mark.size / 2;
			const { x, y, w, h } = mark.rect;
			return {
				x: x - half,
				y: y - half,
				w: w + mark.size,
				h: h + mark.size,
			};
		}
		default: {
			const points = mark.kind === "arrow" ? [mark.from, mark.to] : mark.points;
			const half = strokeWidth(mark) / 2;
			let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity];
			for (const p of points) {
				x0 = Math.min(x0, p.x);
				y0 = Math.min(y0, p.y);
				x1 = Math.max(x1, p.x);
				y1 = Math.max(y1, p.y);
			}
			return {
				x: x0 - half,
				y: y0 - half,
				w: x1 - x0 + half * 2,
				h: y1 - y0 + half * 2,
			};
		}
	}
}

export function inRect(p: Point, r: Rect, slack = 0): boolean {
	return (
		p.x >= r.x - slack &&
		p.y >= r.y - slack &&
		p.x <= r.x + r.w + slack &&
		p.y <= r.y + r.h + slack
	);
}

function segmentDistance(p: Point, a: Point, b: Point): number {
	const dx = b.x - a.x;
	const dy = b.y - a.y;
	const len = dx * dx + dy * dy;
	const at =
		len === 0
			? 0
			: Math.min(1, Math.max(0, ((p.x - a.x) * dx + (p.y - a.y) * dy) / len));
	return Math.hypot(p.x - a.x - at * dx, p.y - a.y - at * dy);
}

/** 点在标记的墨迹上（空心形状只算描边）。 */
function onInk(mark: Mark, p: Point, slack: number): boolean {
	switch (mark.kind) {
		case "redact":
		case "text":
		case "number":
			return inRect(p, markBounds(mark), slack);
		case "arrow":
			return segmentDistance(p, mark.from, mark.to) <= mark.size / 2 + slack;
		case "rect": {
			const edge = mark.size / 2 + slack;
			const { x, y, w, h } = mark.rect;
			return (
				inRect(p, mark.rect, edge) &&
				!(
					p.x > x + edge &&
					p.y > y + edge &&
					p.x < x + w - edge &&
					p.y < y + h - edge
				)
			);
		}
		case "ellipse": {
			const edge = mark.size / 2 + slack;
			const { x, y, w, h } = mark.rect;
			const dx = p.x - x - w / 2;
			const dy = p.y - y - h / 2;
			const outer = Math.hypot(dx / (w / 2 + edge), dy / (h / 2 + edge));
			if (outer > 1) return false;
			const [rx, ry] = [w / 2 - edge, h / 2 - edge];
			return rx <= 0 || ry <= 0 || Math.hypot(dx / rx, dy / ry) >= 1;
		}
		default: {
			const reach = strokeWidth(mark) / 2 + slack;
			const [first] = mark.points;
			return mark.points.some(
				(q, i) =>
					segmentDistance(p, mark.points[i - 1] ?? first ?? q, q) <= reach,
			);
		}
	}
}

/** 点中的标记：先找墨迹，最上面的优先；都没有再算空心形状的内部。 */
export function hitMark(
	marks: readonly Mark[],
	p: Point,
	slack: number,
): Mark | undefined {
	return (
		marks.findLast((m) => onInk(m, p, slack)) ??
		marks.findLast(
			(m) => (m.kind === "rect" || m.kind === "ellipse") && inRect(p, m.rect),
		)
	);
}

/** 三档线宽，随图片尺寸缩放，缩略显示时仍看得清。 */
export function strokeSizes(
	width: number,
	height: number,
): readonly [number, number, number] {
	const base = Math.max(3, Math.min(width, height) * 0.006);
	return [
		Math.max(2, Math.round(base * 0.6)),
		Math.round(base),
		Math.round(base * 1.8),
	];
}

export const REDACT_COLOR = "#000000";
/** 标记颜色：画进图片的像素，与界面主题无关。 */
export const MARK_COLORS = [
	{ name: "red", value: "#e5484d" },
	{ name: "yellow", value: "#ffc53d" },
	{ name: "green", value: "#2fb36d" },
	{ name: "blue", value: "#2f7df6" },
	{ name: "black", value: "#16181d" },
	{ name: "white", value: "#ffffff" },
] as const;

/** 编号圆点上的数字与描边用什么颜色才看得清。 */
function contrastOf(color: string): string {
	const n = Number.parseInt(color.slice(1), 16);
	const luma = 0.299 * (n >> 16) + 0.587 * ((n >> 8) & 255) + 0.114 * (n & 255);
	return luma > 170 ? "#16181d" : "#ffffff";
}

function strokeWidth(mark: StyledMark): number {
	return mark.kind === "highlighter" ? mark.size * 5 : mark.size;
}

function drawArrow(
	ctx: CanvasRenderingContext2D,
	{ from, to, size }: Extract<StyledMark, { kind: "arrow" }>,
) {
	const angle = Math.atan2(to.y - from.y, to.x - from.x);
	// 箭头很短时箭尖也跟着缩小，不倒着长出去
	const head = Math.min(
		size * 4.5,
		Math.hypot(to.x - from.x, to.y - from.y) * 0.7,
	);
	ctx.beginPath();
	ctx.moveTo(from.x, from.y);
	// 线段止于箭头根部，箭尖不被圆头线帽撑钝
	ctx.lineTo(
		to.x - Math.cos(angle) * head * 0.8,
		to.y - Math.sin(angle) * head * 0.8,
	);
	ctx.stroke();
	ctx.beginPath();
	ctx.moveTo(to.x, to.y);
	for (const side of [-1, 1])
		ctx.lineTo(
			to.x - Math.cos(angle + (side * Math.PI) / 7) * head,
			to.y - Math.sin(angle + (side * Math.PI) / 7) * head,
		);
	ctx.closePath();
	ctx.fill();
}

/** 手绘线：相邻两点的中点之间用二次曲线连起来，去掉折角。 */
function drawStroke(ctx: CanvasRenderingContext2D, points: readonly Point[]) {
	const [first] = points;
	if (!first) return;
	ctx.beginPath();
	ctx.moveTo(first.x, first.y);
	for (let i = 1; i < points.length - 1; i++) {
		const a = points[i] as Point;
		const b = points[i + 1] as Point;
		ctx.quadraticCurveTo(a.x, a.y, (a.x + b.x) / 2, (a.y + b.y) / 2);
	}
	const last = points.at(-1) ?? first;
	ctx.lineTo(last.x, last.y);
	ctx.stroke();
}

function drawText(
	ctx: CanvasRenderingContext2D,
	mark: Extract<StyledMark, { kind: "text" }>,
) {
	const font = fontSizeOf(mark);
	const line = font * TEXT_LINE;
	ctx.font = textFont(font);
	ctx.textBaseline = "alphabetic";
	// 与输入时的 textarea 对齐：字形在行高里垂直居中
	const m = ctx.measureText("x");
	const ascent = m.fontBoundingBoxAscent ?? font * 0.92;
	const descent = m.fontBoundingBoxDescent ?? font * 0.24;
	const base = (line - ascent - descent) / 2 + ascent;
	mark.text.split("\n").forEach((text, i) => {
		ctx.fillText(text, mark.at.x, mark.at.y + i * line + base);
	});
}

function drawNumber(
	ctx: CanvasRenderingContext2D,
	mark: Extract<StyledMark, { kind: "number" }>,
) {
	const { at, n } = mark;
	const r = badgeRadius(mark);
	const ink = contrastOf(mark.color);
	ctx.strokeStyle = ink;
	ctx.lineWidth = Math.max(1.5, mark.size * 0.5);
	ctx.beginPath();
	ctx.arc(at.x, at.y, r - ctx.lineWidth / 2, 0, Math.PI * 2);
	ctx.fill();
	ctx.stroke();
	ctx.fillStyle = ink;
	ctx.font = textFont(Math.round(r * (n > 99 ? 0.8 : 1.1)));
	ctx.textAlign = "center";
	ctx.textBaseline = "middle";
	ctx.fillText(String(n), at.x, at.y + r * 0.05);
}

function drawMark(ctx: CanvasRenderingContext2D, mark: Mark) {
	ctx.save();
	if (mark.kind === "redact") {
		// 实色、完全不透明
		ctx.globalAlpha = 1;
		ctx.globalCompositeOperation = "source-over";
		ctx.fillStyle = REDACT_COLOR;
		ctx.fillRect(mark.rect.x, mark.rect.y, mark.rect.w, mark.rect.h);
		ctx.restore();
		return;
	}
	ctx.strokeStyle = mark.color;
	ctx.fillStyle = mark.color;
	ctx.lineWidth = strokeWidth(mark);
	ctx.lineCap = "round";
	ctx.lineJoin = "round";
	switch (mark.kind) {
		case "highlighter":
			// 正片叠底：底下的文字照样清楚
			ctx.globalCompositeOperation = "multiply";
			ctx.globalAlpha = 0.5;
			drawStroke(ctx, mark.points);
			break;
		case "pen":
			drawStroke(ctx, mark.points);
			break;
		case "arrow":
			drawArrow(ctx, mark);
			break;
		case "rect":
			ctx.strokeRect(mark.rect.x, mark.rect.y, mark.rect.w, mark.rect.h);
			break;
		case "ellipse": {
			const { x, y, w, h } = mark.rect;
			ctx.beginPath();
			ctx.ellipse(x + w / 2, y + h / 2, w / 2, h / 2, 0, 0, Math.PI * 2);
			ctx.stroke();
			break;
		}
		case "text":
			drawText(ctx, mark);
			break;
		case "number":
			drawNumber(ctx, mark);
			break;
	}
	ctx.restore();
}

/** 解码好的原图：可直接 `drawImage` 的源与像素尺寸。 */
export interface LoadedImage {
	source: CanvasImageSource;
	width: number;
	height: number;
}

/** 把原图与标记画到 `ctx`；画布尺寸等于 `view`，它是要显示的那一块原图。 */
export function renderAnnotations(
	ctx: CanvasRenderingContext2D,
	image: LoadedImage,
	marks: readonly Mark[],
	view: Rect,
) {
	ctx.save();
	ctx.setTransform(1, 0, 0, 1, 0, 0);
	ctx.clearRect(0, 0, view.w, view.h);
	ctx.translate(-view.x, -view.y);
	ctx.drawImage(image.source, 0, 0, image.width, image.height);
	for (const mark of marks) drawMark(ctx, mark);
	ctx.restore();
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
	doc: AnnotateDoc,
): Promise<Blob> {
	const view = doc.crop ?? { x: 0, y: 0, w: image.width, h: image.height };
	const canvas = document.createElement("canvas");
	canvas.width = view.w;
	canvas.height = view.h;
	const ctx = canvas.getContext("2d");
	if (!ctx) return Promise.reject(new Error("canvas 2d unavailable"));
	renderAnnotations(ctx, image, doc.marks, view);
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
