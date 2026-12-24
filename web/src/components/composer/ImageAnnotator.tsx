/**
 * 图片标注副本（T28）：在原图上裁剪、画箭头、放编号标记、打码（实色块），可撤销 / 重做，完成时扁平化成一份 PNG 副本交给调用方。
 * 打码只在 `canRedact` 时提供（输入框里、发送之前）：别处的图已经发出或不在待发内容里，遮不住，缺省没有。
 * 原图不被修改；取消不产生任何文件。指针事件统一处理鼠标与触屏（画布 `touch-action: none`，拖动不滚动页面）。
 * `origin` 决定对话框里关于原图去向的说明：草稿里已上传的原图会被副本替换、不随消息发送；聊天里的图片只加一份副本。
 * 给了 `redactedExit`（原图在草稿里）时，画着打码的任何退出方式（取消、Esc、点遮罩、返回手势）都先询问原图怎么办。
 */
import {
	type ReactNode,
	type PointerEvent as ReactPointerEvent,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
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
import { Icon, type IconName } from "../ui/icons";
import { Button, Dialog, describeError, Spinner } from "../ui/primitives";
import {
	type AnnotateHistory,
	type AnnotateOp,
	type AnnotateTool,
	annotatedName,
	cropOf,
	EMPTY_HISTORY,
	exportAnnotatedPng,
	type LoadedImage,
	loadAnnotatorImage,
	nextNumber,
	type Point,
	pushOp,
	rectFrom,
	redoOp,
	renderAnnotations,
	undoOp,
} from "./image-annotate";

/** 原图从哪来：草稿里已上传的、只在本机的，或聊天消息里的。 */
export type AnnotateOrigin = "uploaded" | "local" | "chat";

const TOOLS: readonly { tool: AnnotateTool; icon: IconName }[] = [
	{ tool: "crop", icon: "frameCorners" },
	{ tool: "arrow", icon: "arrowUpRight" },
	{ tool: "number", icon: "listNumbers" },
	{ tool: "redact", icon: "rectangle" },
];

/** 小于这个边长（原图像素）的拖动当作误触，不落定。 */
const MIN_DRAG = 4;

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
}: {
	/** 原图：本机选的文件，或它的地址（登记过的本机 blob、data URL、同源附件地址） */
	src: string | Blob;
	name: string;
	origin: AnnotateOrigin;
	onCancel: () => void;
	/**
	 * 完成：扁平化后的 PNG 副本，以及里面有没有打码。返回拒绝原因或抛出时对话框不关，保留编辑供重试。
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
}): ReactNode {
	const { t } = useTranslation();
	const [image, setImage] = useState<LoadedImage | null>(null);
	const [loadError, setLoadError] = useState<unknown>(null);
	const [tool, setTool] = useState<AnnotateTool>(
		canRedact ? "redact" : "arrow",
	);
	const [history, setHistory] = useState<AnnotateHistory>(EMPTY_HISTORY);
	const [draft, setDraft] = useState<AnnotateOp | null>(null);
	const [saving, setSaving] = useState(false);
	const [saveError, setSaveError] = useState<unknown>(null);
	/** 上一次「完成」没被采用的原因；编辑保留，改小后可再试 */
	const [refusal, setRefusal] = useState<string | null>(null);
	/** 正在询问带着打码退出时原图怎么办 */
	const [exiting, setExiting] = useState(false);
	const canvasRef = useRef<HTMLCanvasElement>(null);
	const dragFrom = useRef<Point | null>(null);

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

	const view = image ? cropOf(history.ops, image.width, image.height) : null;

	// 每次操作变化重画（画布尺寸跟随裁剪框；改 width/height 会清空画布，必须先于绘制）
	useEffect(() => {
		const canvas = canvasRef.current;
		if (!canvas || !image || !view) return;
		if (canvas.width !== view.w) canvas.width = view.w;
		if (canvas.height !== view.h) canvas.height = view.h;
		const ctx = canvas.getContext("2d");
		if (!ctx) return;
		renderAnnotations(
			ctx,
			image.source,
			image.width,
			image.height,
			history.ops,
			draft,
		);
	}, [image, view, history.ops, draft]);

	/** 指针位置 → 原图像素坐标（限制在当前裁剪框里）。 */
	const toImage = (e: ReactPointerEvent<HTMLCanvasElement>): Point | null => {
		if (!view) return null;
		const r = e.currentTarget.getBoundingClientRect();
		if (r.width === 0 || r.height === 0) return null;
		const x = view.x + ((e.clientX - r.left) * view.w) / r.width;
		const y = view.y + ((e.clientY - r.top) * view.h) / r.height;
		return {
			x: Math.min(view.x + view.w, Math.max(view.x, x)),
			y: Math.min(view.y + view.h, Math.max(view.y, y)),
		};
	};

	const opFor = (a: Point, b: Point): AnnotateOp | null => {
		if (!view) return null;
		if (tool === "arrow") return { kind: "arrow", from: a, to: b };
		if (tool === "number") return null;
		const rect = rectFrom(a, b, view);
		return tool === "crop" ? { kind: "crop", rect } : { kind: "redact", rect };
	};

	const onPointerDown = (e: ReactPointerEvent<HTMLCanvasElement>) => {
		if (e.button !== 0 || saving) return;
		const p = toImage(e);
		if (!p) return;
		e.preventDefault();
		e.currentTarget.setPointerCapture?.(e.pointerId);
		if (tool === "number") {
			setHistory((h) =>
				pushOp(h, { kind: "number", at: p, n: nextNumber(h.ops) }),
			);
			return;
		}
		dragFrom.current = p;
		{ const q = e.currentTarget.getBoundingClientRect(); console.log(`ZZ down tool=${tool} c=${e.clientX},${e.clientY} rect=${q.left},${q.top},${q.width},${q.height} view=${JSON.stringify(view)} p=${JSON.stringify(p)}`); }
		setDraft(null);
	};

	const onPointerMove = (e: ReactPointerEvent<HTMLCanvasElement>) => {
		const from = dragFrom.current;
		if (!from) return;
		const p = toImage(e);
		if (p) setDraft(opFor(from, p));
	};

	const onPointerUp = (e: ReactPointerEvent<HTMLCanvasElement>) => {
		const from = dragFrom.current;
		dragFrom.current = null;
		setDraft(null);
		if (!from) return;
		const p = toImage(e) ?? from;
		const op = opFor(from, p);
		if (!op) return;
		const big =
			op.kind === "arrow"
				? Math.hypot(op.to.x - op.from.x, op.to.y - op.from.y) >= MIN_DRAG
				: "rect" in op && op.rect.w >= MIN_DRAG && op.rect.h >= MIN_DRAG;
		{ const q = e.currentTarget.getBoundingClientRect(); console.log(`ZZ up tool=${tool} c=${e.clientX},${e.clientY} rect=${q.left},${q.top},${q.width},${q.height} big=${big} op=${JSON.stringify(op)}`); }
		if (big) setHistory((h) => pushOp(h, op));
	};

	const onPointerCancel = () => {
		dragFrom.current = null;
		setDraft(null);
	};

	const done = async () => {
		if (!image) return;
		setSaving(true);
		setSaveError(null);
		setRefusal(null);
		try {
			const blob = await exportAnnotatedPng(image, history.ops);
			console.log(`ZZ export ${name} ${image.width}x${image.height} ops=${JSON.stringify(history.ops)}`);
			const refused = await onDone(
				new File([blob], annotatedName(name), { type: "image/png" }),
				history.ops.some((o) => o.kind === "redact"),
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

	useUnsaved(!!exportable && history.ops.length > 0);
	const saveCopy = async () => {
		if (!image) return;
		const url = createImageUrl(await exportAnnotatedPng(image, history.ops));
		downloadImage(url, annotatedName(name));
		setTimeout(() => revokeImageUrl(url), 60_000);
	};

	const redacted = [...history.ops, draft].some((o) => o?.kind === "redact");
	const onRedactedChangeRef = useRef(onRedactedChange);
	onRedactedChangeRef.current = onRedactedChange;
	// layout effect：和这次重画同一拍通知，画完紧接着被卸载也来得及标记原图
	useLayoutEffect(() => {
		onRedactedChangeRef.current?.(redacted);
	}, [redacted]);

	const requestExit = () => {
		if (saving) return;
		if (redacted && redactedExit) setExiting(true);
		else onCancel();
	};
	// 画过打码就一直拦着返回手势：撤销后不撤标记，否则随后的重画会和异步的 history.back() 抢先后
	const drewRedaction = [...history.ops, ...history.undone].some(
		(o) => o.kind === "redact",
	);
	useBackGuard(!!redactedExit && drewRedaction, requestExit);

	return (
		<Dialog
			open
			size="xl"
			title={t("imageAnnotator.title")}
			onClose={saving ? undefined : requestExit}
			footer={
				<div className="flex flex-wrap items-center justify-end gap-2">
					{refusal !== null && (
						<p
							role="alert"
							data-testid="annotator-refusal"
							className="min-w-0 flex-auto rounded-lg bg-err/8 px-3 py-2 text-err text-xs"
						>
							{t("imageAnnotator.notReplaced", { reason: refusal })}
						</p>
					)}
					<Button onClick={requestExit} disabled={saving}>
						{t("common.cancel")}
					</Button>
					<Button
						variant="primary"
						onClick={() => void done()}
						disabled={!image || saving}
					>
						{saving && <Spinner size={12} />}
						{t("imageAnnotator.done")}
					</Button>
				</div>
			}
		>
			<div className="flex flex-col gap-3">
				{typeof notice !== "string" ? (
					notice
				) : (
					<p
						role="status"
						data-testid="annotator-notice"
						className="rounded-lg bg-warn/10 px-3 py-2 text-fg text-xs"
					>
						{notice}
					</p>
				)}
				<p
					data-testid="annotator-origin"
					className={`rounded-lg px-3 py-2 text-xs ${redacted ? "bg-warn/10 text-fg" : "bg-inset text-muted"}`}
				>
					{t(`imageAnnotator.origin.${origin}`)}
				</p>
				{!canRedact && (
					<p
						data-testid="annotator-no-redact"
						className="rounded-lg bg-inset px-3 py-2 text-fg text-xs"
					>
						{t("imageAnnotator.noRedact")}
					</p>
				)}
				{resumes && (
					<p className="rounded-lg bg-warn/10 px-3 py-2 text-fg text-xs">
						{t("imageAnnotator.resumes")}
					</p>
				)}
				{onUseOriginal && (
					<div
						data-testid="annotator-base"
						className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-inset px-3 py-2 text-muted text-xs"
					>
						<span>{t("imageAnnotator.onCopy")}</span>
						<Button size="sm" disabled={saving} onClick={onUseOriginal}>
							{t("imageAnnotator.useOriginal")}
						</Button>
					</div>
				)}
				<div
					role="toolbar"
					aria-label={t("imageAnnotator.tools")}
					className="flex flex-wrap items-center gap-1"
				>
					{TOOLS.filter((x) => canRedact || x.tool !== "redact").map(
						({ tool: id, icon }) => (
							<button
								key={id}
								type="button"
								aria-pressed={tool === id}
								onClick={() => setTool(id)}
								className={`inline-flex h-9 items-center gap-1.5 rounded-lg px-2.5 text-xs transition-colors duration-150 ${tool === id ? "bg-accent text-accent-fg" : "bg-inset text-fg hover:bg-hover"}`}
							>
								<Icon name={icon} size={15} />
								{t(`imageAnnotator.tool.${id}`)}
							</button>
						),
					)}
				</div>
				{/* 提示与撤销 / 重做同一行：手机宽度下工具条不折行 */}
				<div className="flex items-center gap-1">
					<p className="min-w-0 flex-1 text-faint text-xs">
						{t(`imageAnnotator.hint.${tool}`)}
					</p>
					<button
						type="button"
						aria-label={t("imageAnnotator.undo")}
						title={t("imageAnnotator.undo")}
						disabled={history.ops.length === 0 || saving}
						onClick={() => setHistory(undoOp)}
						className="inline-flex size-9 items-center justify-center rounded-lg bg-inset text-fg hover:bg-hover disabled:opacity-40"
					>
						<Icon name="undo" size={15} />
					</button>
					<button
						type="button"
						aria-label={t("imageAnnotator.redo")}
						title={t("imageAnnotator.redo")}
						disabled={history.undone.length === 0 || saving}
						onClick={() => setHistory(redoOp)}
						className="inline-flex size-9 items-center justify-center rounded-lg bg-inset text-fg hover:bg-hover disabled:opacity-40"
					>
						<Icon name="redo" size={15} />
					</button>
				</div>
				{canRedact && (tool === "redact" || redacted) && (
					<p
						data-testid="annotator-scope"
						className="rounded-lg bg-warn/10 px-3 py-2 text-fg text-xs"
					>
						{t("imageAnnotator.scope")}
					</p>
				)}
				<div className="flex min-h-40 items-center justify-center rounded-lg bg-inset p-2">
					{loadError ? (
						<p role="alert" className="text-err text-xs">
							{t("imageAnnotator.loadFailed", {
								error: describeError(loadError, t),
							})}
						</p>
					) : !image ? (
						<Spinner size={16} />
					) : (
						<canvas
							ref={canvasRef}
							data-testid="annotator-canvas"
							aria-label={t("imageAnnotator.canvas", { name })}
							className="block h-auto max-h-[55dvh] w-auto max-w-full touch-none select-none"
							style={{ cursor: tool === "number" ? "copy" : "crosshair" }}
							onPointerDown={onPointerDown}
							onPointerMove={onPointerMove}
							onPointerUp={onPointerUp}
							onPointerCancel={onPointerCancel}
						/>
					)}
				</div>
				{saveError !== null && (
					<p role="alert" className="text-err text-xs">
						{describeError(saveError, t)}
					</p>
				)}
				{exportable && saveError !== null && (
					<div className="flex flex-wrap gap-2">
						<Button size="sm" onClick={() => void saveCopy()}>
							{t("imageAnnotator.download")}
						</Button>
						{canCopyImage() && image && (
							<Button
								size="sm"
								onClick={() =>
									void copyPng(exportAnnotatedPng(image, history.ops)).then(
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
		</Dialog>
	);
}
