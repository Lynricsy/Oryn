/**
 * 图片编辑器（T28）：与灯箱同一套全屏深色舞台，图片居中，工具坞浮在下方。画笔、荧光笔、箭头、矩形、椭圆、文字、编号、打码与裁剪；
 * 「选择」可移动、改大小、改样式、删除已画的标记；滚轮 / 双指缩放平移。完成时扁平化成一份 PNG 副本交给调用方。
 * 打码只在 `canRedact` 时提供（输入框里、发送之前）：别处的图已经发出或不在待发内容里，遮不住，缺省没有。
 * 原图不被修改；取消不产生任何文件。指针事件统一处理鼠标与触屏（舞台 `touch-action: none`，拖动不滚动页面）。
 * `origin` 决定说明里原图的去向：草稿里已上传的原图会被副本替换、不随消息发送；聊天里的图片只加一份副本。
 * 给了 `redactedExit`（原图在草稿里）时，画着打码的任何退出方式（取消、Esc、返回手势）都先询问原图怎么办。
 */
import {
	type CSSProperties,
	type ReactNode,
	type PointerEvent as ReactPointerEvent,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useBackGuard } from "../../lib/back-guard";
import {
	canCopyImage,
	copyPng,
	downloadImage,
} from "../../lib/context-menu/image-actions";
import { createImageUrl, revokeImageUrl } from "../../lib/image-blob";
import { useUnsaved } from "../../lib/leave-page";
import { showToast } from "../../state/toasts";
import { ChromeBar, ChromeLead, ChromeTail } from "../layout/WindowControls";
import { Icon, type IconName } from "../ui/icons";
import {
	DockBtn,
	LIGHTBOX_GLASS,
	useLightboxLayer,
} from "../ui/lightbox-chrome";
import { Button, Dialog, describeError, Spinner } from "../ui/primitives";
import {
	type AnnotateDoc,
	type AnnotateHistory,
	type AnnotateTool,
	annotatedName,
	CROP_HANDLES,
	commitDoc,
	dragMarkHandle,
	EMPTY_HISTORY,
	exportAnnotatedPng,
	fontSizeOf,
	handlePoint,
	hasRedaction,
	hitMark,
	inRect,
	keepRatio,
	type LoadedImage,
	loadAnnotatorImage,
	MARK_COLORS,
	type Mark,
	type MarkStyle,
	markBounds,
	markHandles,
	moveMark,
	moveRect,
	nextNumber,
	type Point,
	putMark,
	type Rect,
	type RectHandle,
	rectFrom,
	redoDoc,
	removeMark,
	renderAnnotations,
	resizeRect,
	snapAngle,
	strokeSizes,
	TEXT_FAMILY,
	TEXT_LINE,
	TEXT_WEIGHT,
	textSize,
	undoDoc,
} from "./image-annotate";

/** 原图从哪来：草稿里已上传的、只在本机的，或聊天消息里的。 */
export type AnnotateOrigin = "uploaded" | "local" | "chat";

const TOOLS: readonly { tool: AnnotateTool; icon: IconName; key: string }[] = [
	{ tool: "select", icon: "cursor", key: "V" },
	{ tool: "pen", icon: "penNib", key: "P" },
	{ tool: "highlighter", icon: "highlighter", key: "H" },
	{ tool: "arrow", icon: "arrowUpRight", key: "A" },
	{ tool: "rect", icon: "rectangle", key: "R" },
	{ tool: "ellipse", icon: "circle", key: "O" },
	{ tool: "text", icon: "textT", key: "T" },
	{ tool: "number", icon: "numberCircle", key: "N" },
	{ tool: "redact", icon: "eyeSlash", key: "B" },
	{ tool: "crop", icon: "crop", key: "C" },
];
const SIZE_NAMES = ["thin", "medium", "thick"] as const;

/** 小于这个边长（原图像素）的拖动当作误触，不落定。 */
const MIN_DRAG = 4;
/** 适应窗口时小图最多放大到几倍；手动最多放大到一个原图像素占几个 CSS 像素。 */
const FIT_SCALE = 2;
const MAX_SCALE = 8;
/** 图片与舞台边缘的留白：把手伸得出去。 */
const STAGE_PAD = 20;
/** 按下时离把手、标记多近算点中（CSS 像素）。 */
const REACH = { mouse: 9, touch: 18 } as const;
/** 触屏上小于 16px 的输入框获得焦点时 iOS 会放大整页：按这个字号排、再用 transform 缩小。 */
const MIN_INPUT_FONT = 16;

const FIT_VIEW = { zoom: 1, x: 0, y: 0 };

let markSeq = 0;

/** 正在输入的文字：新的，或改已有的那一段。 */
interface TextEdit extends MarkStyle {
	id: number;
	at: Point;
	text: string;
}

/** 一次按下到松开。`apply` 由指针位置算出这一刻的编辑结果；太小、不成立时为空。 */
type Gesture =
	| {
			kind: "edit";
			apply: (p: Point, shift: boolean) => AnnotateDoc | null;
			/** 没有拖动就松开 */
			tap?: () => void;
			from: Point;
	  }
	| { kind: "tap"; run: () => void }
	| { kind: "pan"; startX: number; startY: number; x: number; y: number }
	| {
			kind: "pinch";
			dist: number;
			midX: number;
			midY: number;
			view: typeof FIT_VIEW;
	  };

export interface ImageAnnotatorProps {
	/** 原图：本机选的文件，或它的地址（登记过的本机 blob、data URL、同源附件地址） */
	src: string | Blob;
	name: string;
	origin: AnnotateOrigin;
	onCancel: () => void;
	/**
	 * 完成：扁平化后的 PNG 副本，以及里面有没有打码。返回拒绝原因或抛出时编辑器不关，保留编辑供重试。
	 */
	onDone: (
		file: File,
		redacted: boolean,
	) => string | undefined | Promise<string | undefined>;
	/** 能打码：只有输入框里要随这次发送的图 */
	canRedact?: boolean;
	/** 要让主人知道的事（那条排队的消息已经送达、被移走；这张图以前发过……） */
	notice?: ReactNode;
	/** 聊天里的图：离开页面前先确认，放不回去时可以另存、复制 */
	exportable?: boolean;
	/** 有打码时退出的两种去向；不给则照常走 `onCancel`，不询问 */
	redactedExit?: { onRemove: () => void; onKeep: () => void };
	/** 当前编辑里有没有打码（撤销掉的不算），随每次变化通知 */
	onRedactedChange?: (redacted: boolean) => void;
	/** 底图是已打码的那份时，改用主人点的这一份 */
	onUseOriginal?: () => void;
	/** 上次在这张图上的打码没有画完：这次画完就算补完 */
	resumes?: boolean;
}

export function ImageAnnotator({
	canRedact = false,
	notice,
	exportable,
	src,
	name,
	origin,
	onCancel,
	onDone,
	redactedExit,
	onRedactedChange,
	onUseOriginal,
	resumes,
}: ImageAnnotatorProps): ReactNode {
	const { t } = useTranslation();
	const infoId = useId();
	const [image, setImage] = useState<LoadedImage | null>(null);
	const [loadError, setLoadError] = useState<unknown>(null);
	const [tool, setTool] = useState<AnnotateTool>(
		// 接着上次的打码打开的
		resumes || onUseOriginal ? "redact" : "arrow",
	);
	const [color, setColor] = useState<string>(MARK_COLORS[0].value);
	const [level, setLevel] = useState(1);
	const [history, setHistory] = useState<AnnotateHistory>(EMPTY_HISTORY);
	/** 拖动途中的编辑结果，松开才落定 */
	const [draft, setDraft] = useState<AnnotateDoc | null>(null);
	const [selectedId, setSelectedId] = useState<number | null>(null);
	const [typing, setTyping] = useState<TextEdit | null>(null);
	const [stage, setStage] = useState<{ w: number; h: number } | null>(null);
	const [view, setView] = useState(FIT_VIEW);
	const [info, setInfo] = useState(false);
	/** 有改动时按过一次 Esc：再按一次才放弃 */
	const [discarding, setDiscarding] = useState(false);
	const [saving, setSaving] = useState(false);
	const [saveError, setSaveError] = useState<unknown>(null);
	/** 上一次「完成」没被采用的原因；编辑保留，改小后可再试 */
	const [refusal, setRefusal] = useState<string | null>(null);
	/** 正在询问带着打码退出时原图怎么办 */
	const [exiting, setExiting] = useState(false);
	const hostRef = useRef<HTMLDivElement>(null);
	const dialogRef = useRef<HTMLDivElement>(null);
	const stageRef = useRef<HTMLDivElement>(null);
	const canvasRef = useRef<HTMLCanvasElement>(null);
	const pointers = useRef(new Map<number, Point>());
	const gesture = useRef<Gesture | null>(null);
	/** 进入裁剪之前的工具，裁剪完回到它 */
	const beforeCrop = useRef<AnnotateTool>("arrow");
	// 一次事件里先收下正在输入的文字、再做别的：读写都经这两个 ref，不等重新渲染
	const historyRef = useRef(history);
	const typingRef = useRef(typing);

	useEffect(() => {
		let live = true;
		setImage(null);
		setLoadError(null);
		loadAnnotatorImage(src).then(
			(img) => {
				if (live) setImage(img);
			},
			(e: unknown) => {
				if (live) setLoadError(e);
			},
		);
		return () => {
			live = false;
		};
	}, [src]);

	const update = (next: AnnotateHistory) => {
		historyRef.current = next;
		setHistory(next);
		setDiscarding(false);
	};
	const commit = (doc: AnnotateDoc) =>
		update(commitDoc(historyRef.current, doc));
	const editText = (next: TextEdit | null) => {
		typingRef.current = next;
		setTyping(next);
	};
	/** 收下正在输入的文字；清空了就去掉那一段。 */
	const settleText = () => {
		const cur = typingRef.current;
		if (!cur) return;
		editText(null);
		const { now } = historyRef.current;
		const old = now.marks.find((m) => m.id === cur.id);
		const text = cur.text.trimEnd();
		if (text) {
			const mark: Mark = { ...cur, kind: "text", text };
			if (JSON.stringify(mark) !== JSON.stringify(old))
				commit(putMark(now, mark));
		} else if (old) commit(removeMark(now, cur.id));
	};

	const doc = draft ?? history.now;
	const cropping = tool === "crop";
	const full: Rect = {
		x: 0,
		y: 0,
		w: image?.width ?? 0,
		h: image?.height ?? 0,
	};
	const crop = doc.crop ?? full;
	// 裁剪时整张图都在，框外压暗；其余时候只显示裁剪后的那一块
	const { x: vx, y: vy, w: vw, h: vh } = cropping ? full : crop;
	const fit =
		image && stage && stage.w > 0 && stage.h > 0
			? Math.min(FIT_SCALE, stage.w / vw, stage.h / vh)
			: null;
	/** 一个原图像素占几个 CSS 像素。 */
	const scale = (fit ?? 1) * view.zoom;
	const selected =
		tool === "select" ? doc.marks.find((m) => m.id === selectedId) : undefined;
	const sizes = strokeSizes(full.w, full.h);
	const style: MarkStyle = { color, size: sizes[level] ?? sizes[1] };
	const styled =
		typing ?? (selected && selected.kind !== "redact" ? selected : undefined);

	// 画布尺寸跟随显示的那一块；改 width/height 会清空画布，必须先于绘制
	const typingId = typing?.id;
	useLayoutEffect(() => {
		const canvas = canvasRef.current;
		if (!canvas || !image) return;
		if (canvas.width !== vw) canvas.width = vw;
		if (canvas.height !== vh) canvas.height = vh;
		const ctx = canvas.getContext("2d");
		if (!ctx) return;
		renderAnnotations(
			ctx,
			image,
			// 正在改的那段文字由输入框显示
			typingId === undefined
				? doc.marks
				: doc.marks.filter((m) => m.id !== typingId),
			{ x: vx, y: vy, w: vw, h: vh },
		);
	}, [image, doc.marks, typingId, vx, vy, vw, vh]);

	useEffect(() => {
		const el = stageRef.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const observer = new ResizeObserver(() =>
			setStage({
				w: el.clientWidth - STAGE_PAD * 2,
				h: el.clientHeight - STAGE_PAD * 2,
			}),
		);
		observer.observe(el);
		return () => observer.disconnect();
	}, []);

	/** 缩放到 `zoom` 倍（1 = 适应窗口），`cx`、`cy` 处（相对舞台中心）的内容不动；平移不让图片离开舞台。 */
	const zoomView = (
		from: typeof FIT_VIEW,
		zoom: number,
		cx = 0,
		cy = 0,
		dx = 0,
		dy = 0,
	) => {
		const next = Math.min(
			Math.max(1, MAX_SCALE / (fit ?? 1)),
			Math.max(1, zoom),
		);
		const ratio = next / from.zoom;
		const clamp = (v: number, size: number, room = 0) => {
			const over = Math.max(0, (size * (fit ?? 1) * next - room) / 2);
			return Math.min(over, Math.max(-over, v));
		};
		setView({
			zoom: next,
			x: clamp(cx + dx - (cx - from.x) * ratio, vw, stage?.w),
			y: clamp(cy + dy - (cy - from.y) * ratio, vh, stage?.h),
		});
	};
	const fromCenter = (clientX: number, clientY: number): [number, number] => {
		const r = stageRef.current?.getBoundingClientRect();
		return r
			? [clientX - r.left - r.width / 2, clientY - r.top - r.height / 2]
			: [0, 0];
	};
	const onWheel = (e: WheelEvent) => {
		e.preventDefault();
		if (gesture.current) return;
		const factor = Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0022));
		zoomView(view, view.zoom * factor, ...fromCenter(e.clientX, e.clientY));
	};
	const onWheelRef = useRef(onWheel);
	onWheelRef.current = onWheel;
	useEffect(() => {
		const el = stageRef.current;
		if (!el) return;
		const listen = (e: WheelEvent) => onWheelRef.current(e);
		// non-passive：拦住浏览器自己的页面缩放
		el.addEventListener("wheel", listen, { passive: false });
		return () => el.removeEventListener("wheel", listen);
	}, []);

	const pickTool = (next: AnnotateTool) => {
		if (saving) return;
		settleText();
		setDiscarding(false);
		setSelectedId(null);
		// 再点一次裁剪：裁剪完，回到之前的工具
		const to = next === "crop" && cropping ? beforeCrop.current : next;
		if (to === "crop") beforeCrop.current = tool;
		if ((to === "crop") !== cropping) setView(FIT_VIEW);
		setTool(to);
	};
	const step = (move: (h: AnnotateHistory) => AnnotateHistory) => {
		if (saving || gesture.current) return;
		settleText();
		const before = historyRef.current.now.crop;
		update(move(historyRef.current));
		if (historyRef.current.now.crop !== before && !cropping) setView(FIT_VIEW);
	};
	const setStyle = (patch: Partial<MarkStyle>) => {
		if (typingRef.current) editText({ ...typingRef.current, ...patch });
		else if (selected && selected.kind !== "redact")
			commit(putMark(historyRef.current.now, { ...selected, ...patch }));
	};
	const removeSelected = () => {
		if (!selected) return;
		commit(removeMark(historyRef.current.now, selected.id));
		setSelectedId(null);
	};

	/** 指针位置 → 原图像素坐标，不限制在图里。 */
	const toImage = (e: { clientX: number; clientY: number }): Point | null => {
		const r = canvasRef.current?.getBoundingClientRect();
		if (!r || r.width === 0 || r.height === 0) return null;
		return {
			x: vx + ((e.clientX - r.left) * vw) / r.width,
			y: vy + ((e.clientY - r.top) * vh) / r.height,
		};
	};
	const visible: Rect = { x: vx, y: vy, w: vw, h: vh };
	const inside = (p: Point): Point => ({
		x: Math.min(vx + vw, Math.max(vx, p.x)),
		y: Math.min(vy + vh, Math.max(vy, p.y)),
	});
	const nearest = (points: readonly Point[], p: Point, reach: number) =>
		points.findIndex((h) => Math.hypot(h.x - p.x, h.y - p.y) <= reach);

	/** 按下时要做的事；空表示这里不能画。 */
	const begin = (raw: Point, reach: number): Gesture | null => {
		const { now } = historyRef.current;
		const from = inside(raw);
		const edit = (
			apply: (p: Point, shift: boolean) => AnnotateDoc | null,
			tap?: () => void,
		): Gesture => ({ kind: "edit", apply, tap, from });
		/** 拖动已有的东西：按位移算，没有动就不算改动。 */
		const drag = (
			apply: (dx: number, dy: number, shift: boolean) => AnnotateDoc | null,
			tap?: () => void,
		) =>
			edit((p, shift) => {
				const [dx, dy] = [p.x - from.x, p.y - from.y];
				return dx === 0 && dy === 0 ? null : apply(dx, dy, shift);
			}, tap);
		const move = (mark: Mark, tap?: () => void) =>
			drag((dx, dy) => putMark(now, moveMark(mark, dx, dy)), tap);

		if (cropping) {
			const box = now.crop ?? full;
			const cropTo = (r: Rect): AnnotateDoc | null =>
				r.w < MIN_DRAG || r.h < MIN_DRAG
					? null
					: { ...now, crop: r.w === full.w && r.h === full.h ? null : r };
			const handle: RectHandle | undefined =
				CROP_HANDLES[
					nearest(
						CROP_HANDLES.map((h) => handlePoint(box, h)),
						raw,
						reach,
					)
				];
			if (handle) {
				const at = handlePoint(box, handle);
				return drag((dx, dy, shift) =>
					cropTo(
						resizeRect(
							box,
							handle,
							{ x: at.x + dx, y: at.y + dy },
							full,
							shift ? box.w / box.h : undefined,
						),
					),
				);
			}
			if (now.crop && inRect(from, box))
				return drag((dx, dy) => cropTo(moveRect(box, dx, dy, full)));
			return edit((p, shift) =>
				cropTo(rectFrom(from, shift ? keepRatio(from, p, 1, full) : p, full)),
			);
		}

		if (tool === "select") {
			if (selected) {
				const handles = markHandles(selected);
				const index = nearest(handles, raw, reach);
				const at = handles[index];
				if (at)
					return drag((dx, dy, shift) => {
						const to = { x: at.x + dx, y: at.y + dy };
						const next = dragMarkHandle(selected, index, to, full, shift);
						return "rect" in next &&
							(next.rect.w < MIN_DRAG || next.rect.h < MIN_DRAG)
							? null
							: putMark(now, next);
					});
			}
			const hit = hitMark(now.marks, raw, reach / 2);
			setSelectedId(hit?.id ?? null);
			return hit ? move(hit) : null;
		}

		if (!inRect(raw, visible, reach)) return null;
		const id = ++markSeq;
		switch (tool) {
			case "text": {
				const hit = hitMark(
					now.marks.filter((m) => m.kind === "text"),
					raw,
					reach / 2,
				);
				if (hit?.kind === "text") return move(hit, () => editText({ ...hit }));
				return {
					kind: "tap",
					run: () =>
						editText({
							id,
							...style,
							// 光标落在点的位置：第一行以它为中线
							at: {
								x: from.x,
								y: from.y - (fontSizeOf(style) * TEXT_LINE) / 2,
							},
							text: "",
						}),
				};
			}
			case "number": {
				const hit = hitMark(
					now.marks.filter((m) => m.kind === "number"),
					raw,
					0,
				);
				if (hit) return move(hit);
				return {
					kind: "tap",
					run: () =>
						commit(
							putMark(now, {
								id,
								kind: "number",
								at: from,
								n: nextNumber(now),
								...style,
							}),
						),
				};
			}
			case "pen":
			case "highlighter": {
				const points = [from];
				return edit((p) => {
					points.push(p);
					return putMark(now, {
						id,
						kind: tool,
						points: points.slice(),
						...style,
					});
				});
			}
			case "arrow":
				return edit((p, shift) =>
					Math.hypot(p.x - from.x, p.y - from.y) < MIN_DRAG
						? null
						: putMark(now, {
								id,
								kind: "arrow",
								from,
								to: shift ? snapAngle(from, p) : p,
								...style,
							}),
				);
			default:
				return edit((p, shift) => {
					const rect = rectFrom(
						from,
						shift ? keepRatio(from, p, 1, visible) : p,
						visible,
					);
					if (rect.w < MIN_DRAG || rect.h < MIN_DRAG) return null;
					return putMark(
						now,
						tool === "redact"
							? { id, kind: "redact", rect }
							: { id, kind: tool, rect, ...style },
					);
				});
		}
	};

	const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
		if (saving || !image || e.target instanceof HTMLTextAreaElement) return;
		if (e.button !== 0 && e.button !== 1) return;
		e.preventDefault();
		setDiscarding(false);
		try {
			stageRef.current?.setPointerCapture(e.pointerId);
		} catch {
			// jsdom 不支持，或指针已经松开
		}
		pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
		const [a, b, more] = [...pointers.current.values()];
		if (more) return;
		if (a && b) {
			// 第二根手指落下：改为缩放平移，放弃第一根画的
			setDraft(null);
			const [midX, midY] = fromCenter((a.x + b.x) / 2, (a.y + b.y) / 2);
			gesture.current = {
				kind: "pinch",
				dist: Math.hypot(b.x - a.x, b.y - a.y) || 1,
				midX,
				midY,
				view,
			};
			return;
		}
		// 正在输入文字：这一下只结束输入
		if (typingRef.current) {
			settleText();
			return;
		}
		const pan: Gesture = {
			kind: "pan",
			startX: e.clientX,
			startY: e.clientY,
			x: view.x,
			y: view.y,
		};
		const raw = toImage(e);
		if (e.button === 1) gesture.current = pan;
		else if (raw) {
			const reach =
				REACH[e.pointerType === "touch" ? "touch" : "mouse"] / scale;
			gesture.current = begin(raw, reach) ?? (tool === "select" ? pan : null);
		}
	};

	const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
		const g = gesture.current;
		if (!g) {
			hover(e);
			return;
		}
		if (!pointers.current.has(e.pointerId)) return;
		pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
		if (g.kind === "pan")
			zoomView(
				{ ...view, x: g.x, y: g.y },
				view.zoom,
				0,
				0,
				e.clientX - g.startX,
				e.clientY - g.startY,
			);
		else if (g.kind === "pinch") {
			const [a, b] = [...pointers.current.values()];
			if (!a || !b) return;
			const [midX, midY] = fromCenter((a.x + b.x) / 2, (a.y + b.y) / 2);
			zoomView(
				g.view,
				(g.view.zoom * Math.hypot(b.x - a.x, b.y - a.y)) / g.dist,
				g.midX,
				g.midY,
				midX - g.midX,
				midY - g.midY,
			);
		} else if (g.kind === "edit") {
			// 手绘取回合并掉的中间点，画快了也不折
			const events = e.nativeEvent.getCoalescedEvents?.() ?? [];
			let next: AnnotateDoc | null = null;
			for (const at of events.length > 0 ? events : [e]) {
				const p = toImage(at);
				if (p) next = g.apply(inside(p), e.shiftKey);
			}
			setDraft(next);
		}
	};

	const onPointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
		if (!pointers.current.delete(e.pointerId)) return;
		const g = gesture.current;
		// 双指只剩一根时不接着画：全部松开才算结束
		if (g?.kind === "pinch" && pointers.current.size > 0) return;
		gesture.current = null;
		setDraft(null);
		if (g?.kind === "tap") g.run();
		if (g?.kind !== "edit") return;
		const at = toImage(e);
		const p = at ? inside(at) : g.from;
		// 手指抖动几个像素仍算点按
		if (g.tap && Math.hypot(p.x - g.from.x, p.y - g.from.y) * scale < 4) {
			g.tap();
			return;
		}
		const next = g.apply(p, e.shiftKey);
		if (next) commit(next);
	};

	const onPointerCancel = (e: ReactPointerEvent<HTMLDivElement>) => {
		pointers.current.delete(e.pointerId);
		if (pointers.current.size === 0) gesture.current = null;
		setDraft(null);
	};

	/** 没按下时按指针下面的东西换光标。 */
	const hover = (e: ReactPointerEvent<HTMLDivElement>) => {
		const el = stageRef.current;
		const p = toImage(e);
		if (!el || !p || e.pointerType === "touch") return;
		el.style.cursor = cursorAt(p, REACH.mouse / scale);
	};
	const cursorAt = (p: Point, reach: number): string => {
		if (cropping) {
			const h =
				CROP_HANDLES[
					nearest(
						CROP_HANDLES.map((c) => handlePoint(crop, c)),
						p,
						reach,
					)
				];
			if (h)
				return h.x === 0
					? "ns-resize"
					: h.y === 0
						? "ew-resize"
						: h.x === h.y
							? "nwse-resize"
							: "nesw-resize";
			return doc.crop && inRect(p, crop) ? "move" : "crosshair";
		}
		if (tool === "select") {
			if (selected && nearest(markHandles(selected), p, reach) >= 0)
				return "crosshair";
			if (hitMark(doc.marks, p, reach / 2)) return "move";
			return view.zoom > 1 ? "grab" : "default";
		}
		if (tool === "text") return "text";
		return tool === "number" ? "copy" : "crosshair";
	};

	const done = async () => {
		if (!image || saving) return;
		settleText();
		const { now } = historyRef.current;
		setSaving(true);
		setSaveError(null);
		setRefusal(null);
		try {
			const blob = await exportAnnotatedPng(image, now);
			const refused = await onDone(
				new File([blob], annotatedName(name), { type: "image/png" }),
				hasRedaction(now),
			);
			if (refused !== undefined) {
				setRefusal(refused);
				setSaving(false);
			}
		} catch (e) {
			setSaveError(e);
			setSaving(false);
		}
	};

	const dirty =
		history.now.marks.length > 0 || history.now.crop !== null || !!typing?.text;
	useUnsaved(!!exportable && dirty);
	const saveCopy = async () => {
		if (!image) return;
		const url = createImageUrl(await exportAnnotatedPng(image, history.now));
		downloadImage(url, annotatedName(name));
		setTimeout(() => revokeImageUrl(url), 60_000);
	};

	const redacted = hasRedaction(doc);
	const onRedactedChangeRef = useRef(onRedactedChange);
	onRedactedChangeRef.current = onRedactedChange;
	// layout effect：和这次重画同一拍通知，画完紧接着被卸载也来得及标记原图
	useLayoutEffect(() => {
		onRedactedChangeRef.current?.(redacted);
	}, [redacted]);

	const requestExit = () => {
		if (saving) return;
		settleText();
		if (redacted && redactedExit) setExiting(true);
		else onCancel();
	};
	// 画过打码就一直拦着返回手势：撤销后不撤标记，否则随后的重画会和异步的 history.back() 抢先后
	const drewRedaction =
		!!redactedExit &&
		[...history.past, history.now, ...history.future].some(hasRedaction);
	useBackGuard(drewRedaction, requestExit);

	/** Esc 逐层退：正在画的、选中的、裁剪；都没有才离开，有改动时要按两次。 */
	const onEscape = () => {
		if (gesture.current) {
			gesture.current = null;
			setDraft(null);
		} else if (selected) setSelectedId(null);
		else if (cropping) pickTool("crop");
		else if (dirty && !discarding && !(redacted && redactedExit))
			setDiscarding(true);
		else requestExit();
	};
	useLightboxLayer(hostRef, dialogRef, (e) => {
		if (e.isComposing || saving) return;
		const mod = e.metaKey || e.ctrlKey;
		const key = e.key.toLowerCase();
		if (e.target instanceof HTMLTextAreaElement) {
			if (key !== "escape" && !(mod && key === "enter")) return;
			e.preventDefault();
			settleText();
			dialogRef.current?.focus({ preventScroll: true });
			return;
		}
		if (e.altKey) return;
		const run = (action: () => void) => {
			e.preventDefault();
			action();
		};
		if (key === "escape") return run(onEscape);
		if (mod) {
			if (key === "z") run(() => step(e.shiftKey ? redoDoc : undoDoc));
			else if (key === "y") run(() => step(redoDoc));
			else if (key === "enter") run(() => void done());
			return;
		}
		if (key === "enter") {
			// 焦点在按钮上时由按钮处理
			if (cropping && !(e.target instanceof HTMLButtonElement))
				run(() => pickTool("crop"));
			return;
		}
		if (key === "delete" || key === "backspace") return run(removeSelected);
		if (key === "+" || key === "=")
			return run(() => zoomView(view, view.zoom * 1.5));
		if (key === "-") return run(() => zoomView(view, view.zoom / 1.5));
		if (key === "0") return run(() => setView(FIT_VIEW));
		const swatch = MARK_COLORS[Number(key) - 1];
		if (swatch) return run(() => pickColor(swatch.value));
		const to = TOOLS.find((x) => x.key.toLowerCase() === key);
		if (to && (canRedact || to.tool !== "redact")) run(() => pickTool(to.tool));
	});

	const pickColor = (value: string) => {
		setColor(value);
		setStyle({ color: value });
	};
	const pickSize = (index: number) => {
		setLevel(index);
		setStyle({ size: sizes[index] ?? sizes[1] });
	};

	const showStyle = styled || !["select", "crop", "redact"].includes(tool);
	const frame: CSSProperties | undefined = fit
		? {
				width: vw * scale,
				height: vh * scale,
				transform: `translate(${view.x}px, ${view.y}px)`,
			}
		: undefined;
	const onScreen = (p: Point): Point => ({
		x: (p.x - vx) * scale,
		y: (p.y - vy) * scale,
	});

	return createPortal(
		<div
			ref={hostRef}
			data-image-editor=""
			className="theme-dark lightbox-in fixed inset-0 z-50 select-none"
		>
			<div
				ref={dialogRef}
				role="dialog"
				aria-modal="true"
				aria-label={t("imageAnnotator.title")}
				aria-describedby={infoId}
				tabIndex={-1}
				className="relative flex h-full w-full flex-col overflow-hidden bg-black/92 text-white outline-none backdrop-blur-md"
			>
				<ChromeBar />
				<header
					data-window-drag=""
					className="relative z-20 flex items-center gap-2 px-3 pt-[max(0.75rem,env(safe-area-inset-top))] pb-2 sm:gap-3 sm:px-5"
				>
					<ChromeLead />
					<div
						className={`mr-auto hidden min-w-0 items-center gap-2 rounded-xl px-3 py-1.5 sm:flex ${LIGHTBOX_GLASS}`}
					>
						<span
							className="min-w-0 max-w-[36rem] truncate font-medium text-sm text-white/95"
							title={name}
						>
							{name}
						</span>
						{image && (
							<span className="shrink-0 font-mono text-white/55 text-xs tabular-nums">
								{crop.w} × {crop.h}
							</span>
						)}
					</div>
					<div
						className={`mr-auto flex shrink-0 items-center gap-1 rounded-xl p-1 sm:mr-0 ${LIGHTBOX_GLASS}`}
					>
						<DockBtn
							icon="undo"
							label={t("imageAnnotator.undo")}
							disabled={history.past.length === 0 || saving}
							onClick={() => step(undoDoc)}
						/>
						<DockBtn
							icon="redo"
							label={t("imageAnnotator.redo")}
							disabled={history.future.length === 0 || saving}
							onClick={() => step(redoDoc)}
						/>
						<span aria-hidden className="mx-0.5 h-4 w-px bg-white/15" />
						<DockBtn
							icon="info"
							label={t("imageAnnotator.about")}
							active={info}
							expanded={info}
							onClick={() => setInfo((v) => !v)}
						/>
					</div>
					<div className="flex shrink-0 items-center gap-2">
						<Button onClick={requestExit} disabled={saving}>
							{t(discarding ? "imageAnnotator.discard" : "common.cancel")}
						</Button>
						<Button
							variant="primary"
							onClick={() => void done()}
							busy={saving}
							disabled={!image}
						>
							{t("imageAnnotator.done")}
						</Button>
					</div>
					<ChromeTail />
				</header>

				<div className="relative z-10 mx-auto flex w-full max-w-2xl flex-col gap-1.5 px-3 text-xs empty:hidden">
					{refusal !== null && (
						<p
							role="alert"
							data-testid="annotator-refusal"
							className="rounded-lg bg-err/15 px-3 py-2 text-err"
						>
							{t("imageAnnotator.notReplaced", { reason: refusal })}
						</p>
					)}
					{saveError !== null && (
						<div className="flex flex-wrap items-center gap-2 rounded-lg bg-err/15 px-3 py-2">
							<p role="alert" className="min-w-0 flex-1 text-err">
								{describeError(saveError, t)}
							</p>
							{exportable && (
								<Button size="sm" onClick={() => void saveCopy()}>
									{t("imageAnnotator.download")}
								</Button>
							)}
							{exportable && canCopyImage() && image && (
								<Button
									size="sm"
									onClick={() =>
										void copyPng(exportAnnotatedPng(image, history.now)).then(
											() => showToast({ text: t("common.copied") }),
											(e: unknown) =>
												showToast({ text: describeError(e, t), tone: "err" }),
										)
									}
								>
									{t("imageAnnotator.copyPng")}
								</Button>
							)}
						</div>
					)}
					{typeof notice !== "string" ? (
						notice
					) : (
						<p
							role="status"
							data-testid="annotator-notice"
							className="rounded-lg bg-warn/15 px-3 py-2 text-fg"
						>
							{notice}
						</p>
					)}
					{resumes && (
						<p className="rounded-lg bg-warn/15 px-3 py-2 text-fg">
							{t("imageAnnotator.resumes")}
						</p>
					)}
					{onUseOriginal && (
						<div
							data-testid="annotator-base"
							className={`flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2 text-white/80 ${LIGHTBOX_GLASS}`}
						>
							<span>{t("imageAnnotator.onCopy")}</span>
							<Button size="sm" pending={saving} onClick={onUseOriginal}>
								{t("imageAnnotator.useOriginal")}
							</Button>
						</div>
					)}
					<div
						id={infoId}
						hidden={!info}
						className={`flex-col gap-1.5 rounded-lg px-3 py-2 text-white/80 ${info ? "flex" : ""} ${LIGHTBOX_GLASS}`}
					>
						<p data-testid="annotator-origin">
							{t(`imageAnnotator.origin.${origin}`)}
						</p>
						{!canRedact && (
							<p data-testid="annotator-no-redact">
								{t("imageAnnotator.noRedact")}
							</p>
						)}
					</div>
				</div>

				<div
					ref={stageRef}
					data-testid="annotator-stage"
					onPointerDown={onPointerDown}
					onPointerMove={onPointerMove}
					onPointerUp={onPointerUp}
					onPointerCancel={onPointerCancel}
					className="relative flex min-h-0 flex-1 touch-none items-center justify-center overflow-hidden p-5"
				>
					{loadError ? (
						<p role="alert" className="text-err text-sm">
							{t("imageAnnotator.loadFailed", {
								error: describeError(loadError, t),
							})}
						</p>
					) : !image ? (
						<Spinner size={18} />
					) : (
						<div className="relative shrink-0" style={frame}>
							<canvas
								ref={canvasRef}
								data-testid="annotator-canvas"
								aria-label={t("imageAnnotator.canvas", { name })}
								className="block h-full w-full rounded-sm shadow-[0_20px_60px_rgba(0,0,0,0.55)]"
							/>
							{cropping && (
								<CropFrame box={crop} view={visible} scale={scale} />
							)}
							{selected && (
								<SelectionFrame mark={selected} toScreen={onScreen} />
							)}
							{typing && (
								<TextInput
									edit={typing}
									at={onScreen(typing.at)}
									scale={scale}
									label={t("imageAnnotator.tool.text")}
									onChange={(text) => editText({ ...typing, text })}
									onDone={settleText}
								/>
							)}
						</div>
					)}
				</div>

				<footer className="relative z-20 flex flex-col items-center gap-2 px-3 pt-1 pb-[max(0.875rem,env(safe-area-inset-bottom))]">
					{canRedact && (tool === "redact" || redacted) && (
						<p
							data-testid="annotator-scope"
							className="max-w-2xl text-balance text-center text-warn-ink text-xs"
						>
							{t("imageAnnotator.scope")}
						</p>
					)}
					<div
						role="toolbar"
						aria-label={t("imageAnnotator.options")}
						// 点颜色时焦点留在正在输入的文字上
						onMouseDown={(e) => e.preventDefault()}
						className={`flex h-11 max-w-full items-center gap-1 rounded-xl px-1.5 ${LIGHTBOX_GLASS}`}
					>
						{showStyle ? (
							<StylePicker
								color={styled?.color ?? color}
								size={styled?.size ?? style.size}
								sizes={sizes}
								onColor={pickColor}
								onSize={pickSize}
							/>
						) : (
							<p className="px-2 text-white/75 text-xs">
								{t(
									selected
										? "imageAnnotator.hint.selected"
										: `imageAnnotator.hint.${tool as "select" | "crop" | "redact"}`,
								)}
							</p>
						)}
						{selected && (
							<DockBtn
								icon="trash"
								label={t("imageAnnotator.remove")}
								onClick={removeSelected}
							/>
						)}
						{cropping && (
							<>
								<Button
									size="sm"
									disabled={!history.now.crop}
									onClick={() => commit({ ...history.now, crop: null })}
								>
									{t("imageAnnotator.cropReset")}
								</Button>
								<Button
									size="sm"
									variant="primary"
									onClick={() => pickTool("crop")}
								>
									{t("imageAnnotator.cropApply")}
								</Button>
							</>
						)}
					</div>
					<div
						className={`flex w-full max-w-full items-center justify-center gap-0.5 rounded-2xl p-1 sm:w-auto ${LIGHTBOX_GLASS}`}
					>
						<div
							role="toolbar"
							aria-label={t("imageAnnotator.tools")}
							className="flex min-w-0 flex-1 items-center justify-between gap-0.5 sm:justify-start"
						>
							{TOOLS.filter((x) => canRedact || x.tool !== "redact").map(
								({ tool: id, icon, key }) => (
									<button
										key={id}
										type="button"
										aria-label={t(`imageAnnotator.tool.${id}`)}
										aria-pressed={tool === id}
										aria-keyshortcuts={key}
										title={`${t(`imageAnnotator.tool.${id}`)} (${key})`}
										onClick={() => pickTool(id)}
										className={`inline-flex h-9 w-9 min-w-0 shrink items-center justify-center rounded-lg transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-1 ${
											tool === id
												? "bg-white text-black"
												: "text-white/80 hover:bg-white/12 hover:text-white active:bg-white/20"
										}`}
									>
										<Icon name={icon} size={18} className="shrink-0" />
									</button>
								),
							)}
						</div>
						{/* 手机上双指缩放，按钮留给工具 */}
						<div className="hidden items-center gap-0.5 sm:flex">
							<span aria-hidden className="mx-1 h-4 w-px bg-white/15" />
							<DockBtn
								icon="zoomOut"
								label={t("image.lightbox.zoomOut")}
								disabled={view.zoom <= 1}
								onClick={() => zoomView(view, view.zoom / 1.5)}
							/>
							<button
								type="button"
								title={t("image.lightbox.reset")}
								onClick={() => setView(FIT_VIEW)}
								className="inline-flex h-8 min-w-14 items-center justify-center rounded-lg px-2 font-medium font-mono text-white/90 text-xs tabular-nums transition-colors duration-150 hover:bg-white/12 hover:text-white focus-visible:outline-2 focus-visible:outline-[var(--ring)]"
							>
								{`${Math.round(scale * 100)}%`}
							</button>
							<DockBtn
								icon="zoomIn"
								label={t("image.lightbox.zoomIn")}
								disabled={scale >= MAX_SCALE}
								onClick={() => zoomView(view, view.zoom * 1.5)}
							/>
						</div>
					</div>
				</footer>
			</div>
			{exiting && redactedExit && (
				<Dialog
					open
					title={t("imageAnnotator.exit.title")}
					onClose={() => setExiting(false)}
					footer={
						<>
							<Button onClick={redactedExit.onKeep}>
								{t("imageAnnotator.exit.keep")}
							</Button>
							<Button variant="danger" onClick={redactedExit.onRemove}>
								{t("imageAnnotator.exit.remove")}
							</Button>
							<Button
								variant="primary"
								autoFocus
								onClick={() => setExiting(false)}
							>
								{t("imageAnnotator.exit.continue")}
							</Button>
						</>
					}
				>
					<p className="text-muted text-sm">
						{t("imageAnnotator.exit.body", { name })}
					</p>
				</Dialog>
			)}
		</div>,
		document.body,
	);
}

/** 六种颜色与三档粗细。 */
function StylePicker({
	color,
	size,
	sizes,
	onColor,
	onSize,
}: MarkStyle & {
	sizes: readonly number[];
	onColor: (color: string) => void;
	onSize: (index: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{MARK_COLORS.map(({ name, value }, i) => (
				<button
					key={value}
					type="button"
					aria-label={t(`imageAnnotator.color.${name}`)}
					aria-pressed={color === value}
					title={`${t(`imageAnnotator.color.${name}`)} (${i + 1})`}
					onClick={() => onColor(value)}
					className="group grid h-8 w-8 shrink-0 place-items-center rounded-lg focus-visible:outline-2 focus-visible:outline-[var(--ring)]"
				>
					<span
						style={{ backgroundColor: value }}
						className={`h-5 w-5 rounded-full ring-offset-2 ring-offset-[#12151c] transition-shadow duration-150 ${
							color === value
								? "ring-2 ring-white"
								: "ring-1 ring-white/30 group-hover:ring-white/70"
						}`}
					/>
				</button>
			))}
			<span aria-hidden className="mx-1 h-4 w-px bg-white/15" />
			{SIZE_NAMES.map((name, i) => (
				<button
					key={name}
					type="button"
					aria-label={t(`imageAnnotator.size.${name}`)}
					aria-pressed={size === sizes[i]}
					title={t(`imageAnnotator.size.${name}`)}
					onClick={() => onSize(i)}
					className={`grid h-8 w-8 shrink-0 place-items-center rounded-lg transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-[var(--ring)] ${
						size === sizes[i] ? "bg-white/20" : "hover:bg-white/12"
					}`}
				>
					<span
						className="w-4 rounded-full bg-white"
						style={{ height: 2 + i * 2 }}
					/>
				</button>
			))}
		</>
	);
}

/** 裁剪框：框外压暗，三分线与八个把手。 */
function CropFrame({
	box,
	view,
	scale,
}: {
	box: Rect;
	view: Rect;
	scale: number;
}): ReactNode {
	const [x, y, w, h] = [box.x, box.y, box.w, box.h].map((v) => v * scale) as [
		number,
		number,
		number,
		number,
	];
	const thirds = [1, 2]
		.map((i) => `M${x + (w * i) / 3} ${y}v${h}M${x} ${y + (h * i) / 3}h${w}`)
		.join("");
	return (
		<svg
			aria-hidden="true"
			className="pointer-events-none absolute inset-0 h-full w-full overflow-visible"
		>
			<path
				fillRule="evenodd"
				className="fill-black/60"
				d={`M0 0h${view.w * scale}v${view.h * scale}h${-view.w * scale}zM${x} ${y}h${w}v${h}h${-w}z`}
			/>
			<path d={thirds} className="fill-none stroke-white/35" />
			<rect
				x={x}
				y={y}
				width={w}
				height={h}
				strokeWidth={1.5}
				className="fill-none stroke-white"
			/>
			{CROP_HANDLES.map((c) => {
				const p = handlePoint({ x, y, w, h }, c);
				return (
					<rect
						key={`${c.x},${c.y}`}
						x={p.x - 5}
						y={p.y - 5}
						width={10}
						height={10}
						rx={2.5}
						className="fill-white stroke-black/50"
					/>
				);
			})}
		</svg>
	);
}

/** 选中的标记：虚线外框与能拖的把手。 */
function SelectionFrame({
	mark,
	toScreen,
}: {
	mark: Mark;
	toScreen: (p: Point) => Point;
}): ReactNode {
	// 能改大小的把手就在框角上；其余的框离墨迹留一点空
	const b = "rect" in mark ? mark.rect : markBounds(mark);
	const pad = "rect" in mark ? 0 : 4;
	const a = toScreen(b);
	const z = toScreen({ x: b.x + b.w, y: b.y + b.h });
	const box = {
		x: a.x - pad,
		y: a.y - pad,
		width: z.x - a.x + pad * 2,
		height: z.y - a.y + pad * 2,
		rx: pad,
	};
	return (
		<svg
			aria-hidden="true"
			className="pointer-events-none absolute inset-0 h-full w-full overflow-visible"
		>
			{mark.kind !== "arrow" && (
				<>
					{/* 深色底线让虚线在浅色图上也看得见 */}
					<rect
						{...box}
						strokeWidth={2.5}
						className="fill-none stroke-black/45"
					/>
					<rect
						{...box}
						strokeWidth={1.25}
						strokeDasharray="5 4"
						className="fill-none stroke-white"
					/>
				</>
			)}
			{markHandles(mark).map((h, i) => {
				const p = toScreen(h);
				return (
					<circle
						// biome-ignore lint/suspicious/noArrayIndexKey: 把手的个数与次序固定
						key={i}
						cx={p.x}
						cy={p.y}
						r={5.5}
						strokeWidth={1.5}
						className="fill-white stroke-black/60"
					/>
				);
			})}
		</svg>
	);
}

/** 直接在图上输入文字，字形与画出来的一致。 */
function TextInput({
	edit,
	at,
	scale,
	label,
	onChange,
	onDone,
}: {
	edit: TextEdit;
	at: Point;
	scale: number;
	label: string;
	onChange: (text: string) => void;
	onDone: () => void;
}): ReactNode {
	const ref = useRef<HTMLTextAreaElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		el?.focus({ preventScroll: true });
		el?.setSelectionRange(el.value.length, el.value.length);
	}, []);
	const shown = fontSizeOf(edit) * scale;
	const font = Math.max(MIN_INPUT_FONT, shown);
	const ratio = font / fontSizeOf(edit);
	const size = textSize(edit.text, edit);
	return (
		<textarea
			ref={ref}
			aria-label={label}
			value={edit.text}
			onChange={(e) => onChange(e.target.value)}
			onBlur={onDone}
			spellCheck={false}
			wrap="off"
			className="absolute resize-none select-text overflow-hidden whitespace-pre border-0 bg-transparent p-0 outline-1 outline-current outline-offset-4 outline-dashed"
			style={{
				left: at.x,
				top: at.y,
				// 多留一个字的宽度放光标和正在组的字
				width: size.w * ratio + font,
				height: size.h * ratio,
				color: edit.color,
				caretColor: edit.color,
				fontFamily: TEXT_FAMILY,
				fontWeight: TEXT_WEIGHT,
				fontSize: font,
				lineHeight: TEXT_LINE,
				transform: `scale(${shown / font})`,
				transformOrigin: "0 0",
			}}
		/>
	);
}
