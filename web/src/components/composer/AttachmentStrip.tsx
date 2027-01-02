/**
 * 消息附件条：图片附件渲染缩略图并支持点击放大（ImageViewer），其余文件渲染文件类型图标（FileTypeIcon）。
 * 独立拆出以让首页（HomePage）在尚无附件时不把 ~396KB 的文件图标表与灯箱拉进冷启动主包。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatBytes, formatDateTime } from "../../lib/format";
import type { WithheldKind } from "../../state/withheld";
import { Badge, Meter } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import { Button, Dialog, Spinner } from "../ui/primitives";
import {
	type AttachmentItem,
	annotateSource,
	attachmentThumbSrc,
	fileContentUrl,
} from "./attachments-core";
import { ImageAnnotator } from "./ImageAnnotator";
import type { WithheldReview } from "./useDraftAttachments";
import type { ImageEdit } from "./useImageAnnotation";

const HELD_TEXT = {
	plain: "attachments.withheld",
	partial: "attachments.withheldPartial",
	unfinished: "attachments.withheldUnfinished",
	unsure: "attachments.unsure",
} as const satisfies Record<WithheldKind, string>;

const REVIEW_TEXT = {
	plain: "attachments.review.plain",
	partial: "attachments.review.partial",
	unfinished: "attachments.review.unfinished",
	unsure: "attachments.review.unsure",
} as const satisfies Record<WithheldKind, string>;

/** 附件卡片文件名下面的一行：错误、不可发送的说明、处理 / 上传进度，或大小。 */
function AttachmentStatus({ it }: { it: AttachmentItem }) {
	const { t } = useTranslation();
	const percent = Math.round(it.progress * 100);
	if (it.status === "error")
		return <span className="block truncate text-err">{it.error}</span>;
	if (it.withheld)
		return (
			<span className="block text-warn-ink">{t(HELD_TEXT[it.withheld])}</span>
		);
	if (it.status === "preparing")
		return (
			<span className="flex items-center gap-1.5 text-2xs text-faint">
				<span
					aria-hidden
					className="attachment-indeterminate inline-block h-1.5 w-14 shrink-0"
				/>
				{t("attachments.preparing")}
			</span>
		);
	if (it.status === "uploading")
		return (
			<span className="flex items-center gap-1.5 text-2xs text-faint tabular-nums">
				<Meter
					value={percent}
					tone="accent"
					label={t("attachments.uploading", { percent })}
					className="w-16"
				/>
				{t("attachments.uploading", { percent })}
			</span>
		);
	return (
		<span className="flex min-w-0 items-center gap-1.5 text-2xs text-faint tabular-nums">
			{formatBytes(it.size)}
			{it.fileOnly && <Badge>{t("attachments.fileOnly")}</Badge>}
		</span>
	);
}

function ReviewFigure({
	src,
	label,
	note,
}: {
	src?: string;
	label: string;
	/** 没有图可看时的说明 */
	note?: string;
}) {
	const { t } = useTranslation();
	const [gone, setGone] = useState(false);
	return (
		<figure className="flex min-w-0 flex-col gap-1.5">
			<figcaption className="text-muted text-xs">{label}</figcaption>
			{src && !gone ? (
				<img
					src={src}
					alt={label}
					onError={() => setGone(true)}
					className="max-h-[45dvh] w-full rounded-lg bg-inset object-contain"
				/>
			) : (
				<p className="rounded-lg bg-inset px-3 py-6 text-center text-muted text-xs">
					{note ?? t("attachments.review.gone")}
				</p>
			)}
		</figure>
	);
}

/**
 * 处理一份不可发送的图片：与它缺的那几份打码副本并排，看清各遮了哪里；没画完的打码逐个放弃；默认回去补遮。
 * 情况在打开时取一次，确认只对显示出来的这些打码生效；之后又有打码时确认不生效，换成最新情况重新看。
 */
function ReviewDialog({
	it,
	kind,
	review,
	onAnnotate,
	onClose,
}: {
	it: AttachmentItem;
	kind: WithheldKind;
	review: WithheldReview;
	onAnnotate?: () => void;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const [seen, setSeen] = useState(() => review.detail(it.key));
	const [changed, setChanged] = useState(false);
	const [busy, setBusy] = useState(false);
	if (!seen) return null;
	const confirm = async () => {
		setBusy(true);
		const ok = await review.confirm(seen);
		setBusy(false);
		if (ok) return onClose();
		setSeen(review.detail(it.key));
		setChanged(true);
	};
	const abandon = async (mark: string) => {
		setBusy(true);
		await review.abandon(seen, mark);
		setBusy(false);
		setSeen(review.detail(it.key));
	};
	return (
		<Dialog
			open
			size={seen.missing.length > 0 ? "xl" : undefined}
			title={t("attachments.review.title")}
			onClose={onClose}
			footer={
				<>
					{!onAnnotate && (
						<Button autoFocus onClick={onClose}>
							{t("common.close")}
						</Button>
					)}
					<Button pending={busy} onClick={() => void confirm()}>
						{t("attachments.review.confirm")}
					</Button>
					{onAnnotate && (
						<Button
							variant="primary"
							autoFocus
							onClick={() => {
								onClose();
								onAnnotate();
							}}
						>
							{t("attachments.review.redact")}
						</Button>
					)}
				</>
			}
		>
			<div className="flex flex-col gap-3">
				{changed && (
					<p
						role="alert"
						className="rounded-lg bg-warn/10 px-3 py-2 text-fg text-sm"
					>
						{t("attachments.review.changed")}
					</p>
				)}
				<p className="text-sm">{t(REVIEW_TEXT[kind], { name: it.name })}</p>
				{seen.unfinished.map((r) => (
					<div
						key={r.mark}
						className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-inset px-3 py-2 text-sm"
					>
						<span>
							{t("attachments.review.unfinishedAt", {
								time: formatDateTime(r.at),
							})}
						</span>
						<Button
							size="sm"
							pending={busy}
							onClick={() => void abandon(r.mark)}
						>
							{t("attachments.review.abandon")}
						</Button>
					</div>
				))}
				<div
					className={`grid gap-3 ${seen.missing.length > 0 ? "sm:grid-cols-2" : ""}`}
				>
					<ReviewFigure
						src={attachmentThumbSrc(it)}
						label={t("attachments.review.this")}
					/>
					{seen.missing.map((r) => (
						<ReviewFigure
							key={r.mark}
							src={r.ref && fileContentUrl(r.ref)}
							label={t("attachments.review.other", {
								time: formatDateTime(r.at),
							})}
							note={r.elsewhere ? t("attachments.review.elsewhere") : undefined}
						/>
					))}
				</div>
			</div>
		</Dialog>
	);
}

export function AttachmentStrip({
	items,
	kept = false,
	onRemove,
	onRetry,
	onAnnotate,
	editor,
	review,
	extra,
}: {
	items: AttachmentItem[];
	/** 附件条按草稿留在组件外（线程、首页）：换页后接着上传，不用先确认 */
	kept?: boolean;
	onRemove: (key: string) => void;
	/** 没传上的再传一次 */
	onRetry: (key: string) => void;
	/** 图片附件的「编辑」（T28）：编辑后的副本替换这个附件；不给则不显示入口 */
	onAnnotate?: (key: string) => void;
	/** 正在编辑的图。编辑器随附件条一起加载：看得到「编辑」按钮时，断网、更新之后也打得开 */
	editor?: ImageEdit | null;
	/** 不可发送的图片：主人看过之后补遮、放弃没画完的打码或确认发送 */
	review?: WithheldReview;
	/** 排在附件后面的卡片（`<li>`，如输入框里折叠的粘贴与密钥，见 `TokenCards`） */
	extra?: ReactNode;
}) {
	const { t } = useTranslation();
	const [previewIndex, setPreviewIndex] = useState<number | null>(null);
	const [reviewing, setReviewing] = useState<string | null>(null);
	const reviewItem = items.find((i) => i.key === reviewing && i.withheld);
	const gallery: LightboxImage[] = [];
	const galleryIndexByKey = new Map<string, number>();
	const galleryKeys: string[] = [];
	for (const it of items) {
		const thumb = attachmentThumbSrc(it);
		if (thumb) {
			galleryIndexByKey.set(it.key, gallery.length);
			galleryKeys.push(it.key);
			gallery.push({
				src: thumb,
				alt: it.name,
				caption: it.name,
				filename: it.name,
			});
		}
	}
	return (
		<>
			{/* 编辑途中附件可能被别的设备清空：编辑器的位置不随附件条有无而变，画的内容不丢 */}
			{editor && <ImageAnnotator key={editor.id} {...editor} />}
			{(items.length > 0 || !!extra) && (
				<ul
					data-testid="attachment-strip"
					// 附件很多时在这里滚动，不把输入框顶出屏幕
					className="flex max-h-[30dvh] flex-wrap gap-2 overflow-y-auto px-3 pt-3"
				>
					{items.map((it) => {
						const busy = it.status === "preparing" || it.status === "uploading";
						const thumb = attachmentThumbSrc(it);
						const gIdx = galleryIndexByKey.get(it.key);
						const annotatable = !!onAnnotate && !!annotateSource(it);
						return (
							<li
								key={it.key}
								data-status={it.status}
								data-unsaved={busy && !kept ? "upload" : undefined}
								className={`attachment-chip-in relative flex ${it.withheld ? "max-w-80" : "max-w-60"} items-center gap-2 rounded-lg border bg-panel py-1 pr-4.5 pl-1 text-xs shadow-xs ${
									it.status === "error"
										? "border-err/50"
										: it.withheld
											? "border-warn/50"
											: busy
												? "border-accent/40"
												: "border-border"
								}`}
								title={it.errorDetail ?? it.error ?? it.name}
							>
								{thumb ? (
									<button
										type="button"
										onClick={() => {
											if (gIdx !== undefined) setPreviewIndex(gIdx);
										}}
										aria-label={`${it.name} — ${t("image.lightbox.fullscreen")}`}
										title={
											it.errorDetail ??
											it.error ??
											`${it.name} · ${t("image.lightbox.fullscreen")}`
										}
										className="flex min-w-0 flex-1 cursor-zoom-in items-center gap-2 rounded-md text-left focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2"
									>
										<span className="relative h-10 w-10 shrink-0 overflow-hidden rounded-md bg-inset">
											<img
												src={thumb}
												alt={it.name}
												className={`h-full w-full object-cover transition-opacity duration-150 ${
													busy ? "opacity-60" : "opacity-100"
												}`}
											/>
											{busy && (
												<span
													aria-hidden
													className="absolute inset-0 flex items-center justify-center bg-bg/35 text-accent-ink backdrop-blur-[1px]"
												>
													<Spinner size={14} />
												</span>
											)}
										</span>
										<span className="flex min-w-0 flex-col gap-1">
											<span className="block truncate font-medium text-fg">
												{it.name}
											</span>
											<AttachmentStatus it={it} />
										</span>
									</button>
								) : (
									<>
										<span className="relative flex h-10 w-10 shrink-0 items-center justify-center rounded-md bg-inset text-faint">
											<FileTypeIcon name={it.name} size={22} />
											{busy && (
												<span
													aria-hidden
													className="absolute inset-0 flex items-center justify-center rounded-md bg-inset/75 text-accent-ink"
												>
													<Spinner size={14} />
												</span>
											)}
										</span>
										<span className="flex min-w-0 flex-col gap-1">
											<span className="block truncate font-medium text-fg">
												{it.name}
											</span>
											<AttachmentStatus it={it} />
										</span>
									</>
								)}
								{it.status === "error" && it.source && (
									<Button
										size="sm"
										className="shrink-0"
										aria-label={t("attachments.retry", { name: it.name })}
										onClick={() => onRetry(it.key)}
									>
										{t("actionError.retry")}
									</Button>
								)}
								{it.withheld && review && (
									<Button
										size="sm"
										className="shrink-0"
										aria-label={t("attachments.sendOriginal", {
											name: it.name,
										})}
										title={t("attachments.sendOriginal", { name: it.name })}
										onClick={() => setReviewing(it.key)}
									>
										{t("attachments.restoreOriginal")}
									</Button>
								)}
								{annotatable && (
									<button
										type="button"
										aria-label={t("imageAnnotator.open", { name: it.name })}
										title={t("imageAnnotator.open", { name: it.name })}
										className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted transition-colors duration-150 hover:bg-hover hover:text-fg"
										onClick={() => onAnnotate?.(it.key)}
									>
										<Icon name="penNib" size={14} />
									</button>
								)}
								<button
									type="button"
									aria-label={t("attachments.remove", { name: it.name })}
									className="absolute -top-1.5 -right-1.5 flex h-5 w-5 items-center justify-center rounded-full bg-ink text-ink-fg shadow-xs transition-[scale] duration-150 hover:scale-110"
									onClick={() => onRemove(it.key)}
								>
									<Icon name="close" size={11} weight="bold" />
								</button>
							</li>
						);
					})}
					{extra}
				</ul>
			)}
			{reviewItem?.withheld && review && (
				<ReviewDialog
					key={reviewItem.key}
					it={reviewItem}
					kind={reviewItem.withheld}
					review={review}
					onAnnotate={
						onAnnotate && annotateSource(reviewItem)
							? () => onAnnotate(reviewItem.key)
							: undefined
					}
					onClose={() => setReviewing(null)}
				/>
			)}
			{previewIndex !== null && gallery.length > 0 && (
				<ImageViewer
					images={gallery}
					initialIndex={previewIndex}
					onClose={() => setPreviewIndex(null)}
					// 预览里的「标注副本」与附件条上的「标注」相同：副本替换这个附件
					onAnnotate={
						onAnnotate
							? (index) => {
									const key = galleryKeys[index];
									const it = items.find((i) => i.key === key);
									if (!key || !it || !annotateSource(it)) return;
									setPreviewIndex(null);
									onAnnotate(key);
								}
							: null
					}
				/>
			)}
		</>
	);
}
