/**
 * 消息附件条：图片附件渲染缩略图并支持点击放大（ImageViewer），其余文件渲染文件类型图标（FileTypeIcon）。
 * 独立拆出以让首页（HomePage）在尚无附件时不把 ~396KB 的文件图标表与灯箱拉进冷启动主包。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatBytes } from "../../lib/format";
import { Badge, Meter } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";
import {
	type AttachmentItem,
	annotateSource,
	attachmentThumbSrc,
} from "./attachments-core";

export function AttachmentStrip({
	items,
	onRemove,
	onAnnotate,
	extra,
}: {
	items: AttachmentItem[];
	onRemove: (key: string) => void;
	/** 图片附件的「标注」（T28）：标注副本替换这个附件；不给则不显示入口 */
	onAnnotate?: (key: string) => void;
	/** 排在附件后面的卡片（`<li>`，如输入框里折叠的粘贴与密钥，见 `TokenCards`） */
	extra?: ReactNode;
}) {
	const { t } = useTranslation();
	const [previewIndex, setPreviewIndex] = useState<number | null>(null);
	if (items.length === 0 && !extra) return null;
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
			<ul
				data-testid="attachment-strip"
				className="flex flex-wrap gap-2 px-3 pt-3"
			>
				{items.map((it) => {
					const percent = Math.round(it.progress * 100);
					const busy = it.status === "preparing" || it.status === "uploading";
					const thumb = attachmentThumbSrc(it);
					const gIdx = galleryIndexByKey.get(it.key);
					const annotatable = !!onAnnotate && !!annotateSource(it);
					return (
						<li
							key={it.key}
							data-status={it.status}
							className={`attachment-chip-in relative flex max-w-60 items-center gap-2 rounded-lg border bg-panel py-1 pr-2.5 pl-1 text-xs shadow-xs ${
								it.status === "error"
									? "border-err/50"
									: busy
										? "border-accent/40"
										: "border-border"
							}`}
							title={it.error ?? it.name}
						>
							{thumb ? (
								<button
									type="button"
									onClick={() => {
										if (gIdx !== undefined) setPreviewIndex(gIdx);
									}}
									aria-label={`${it.name} — ${t("image.lightbox.fullscreen")}`}
									title={
										it.error ?? `${it.name} · ${t("image.lightbox.fullscreen")}`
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
										{it.status === "error" ? (
											<span className="block truncate text-err">
												{it.error}
											</span>
										) : it.status === "preparing" ? (
											<span className="flex items-center gap-1.5 text-2xs text-faint">
												<span
													aria-hidden
													className="attachment-indeterminate inline-block h-1.5 w-14 shrink-0"
												/>
												{t("attachments.preparing")}
											</span>
										) : it.status === "uploading" ? (
											<span className="flex items-center gap-1.5 text-2xs text-faint tabular-nums">
												<Meter
													value={percent}
													tone="accent"
													label={t("attachments.uploading", { percent })}
													className="w-16"
												/>
												{t("attachments.uploading", { percent })}
											</span>
										) : (
											<span className="flex min-w-0 items-center gap-1.5 text-2xs text-faint tabular-nums">
												{formatBytes(it.size)}
												{it.fileOnly && (
													<Badge>{t("attachments.fileOnly")}</Badge>
												)}
											</span>
										)}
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
										{it.status === "error" ? (
											<span className="block truncate text-err">
												{it.error}
											</span>
										) : it.status === "preparing" ? (
											<span className="flex items-center gap-1.5 text-2xs text-faint">
												<span
													aria-hidden
													className="attachment-indeterminate inline-block h-1.5 w-14 shrink-0"
												/>
												{t("attachments.preparing")}
											</span>
										) : it.status === "uploading" ? (
											<span className="flex items-center gap-1.5 text-2xs text-faint tabular-nums">
												<Meter
													value={percent}
													tone="accent"
													label={t("attachments.uploading", { percent })}
													className="w-16"
												/>
												{t("attachments.uploading", { percent })}
											</span>
										) : (
											<span className="flex min-w-0 items-center gap-1.5 text-2xs text-faint tabular-nums">
												{formatBytes(it.size)}
												{it.fileOnly && (
													<Badge>{t("attachments.fileOnly")}</Badge>
												)}
											</span>
										)}
									</span>
								</>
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
