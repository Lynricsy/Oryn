/**
 * 消息附件核心（`useAttachments`、`AttachButton`）：不含 `FileTypeIcon`（~370KB）与 `ImageViewer`，
 * 供首屏 `HomePage` 轻量化导入；完整入口 `attachments.tsx` 再聚合导出 `AttachmentStrip`。
 * 粘贴 / 拖放 / 选择任意文件：加入即开始上传到控制面，发送时以 `orynAttachments` 携带 id。
 * 图片另按整条消息内联预算压缩出一份内联副本（模型可直接看到）；预算用完的图片只作为文件附件（「仅文件」）。
 * `library`（全局助手对话，M13）：文件传进助手文件库，发送时以 `orynFiles` 携带库文件 id；有内联副本的图片
 * 只随 `images` 发送、不上传。首屏切换对象时去向随之改变，已加入的文件按新去向重传（旧上传尽力删除）。
 * 跨设备同步（`lib/composer-sync-state.ts`）：`syncedAttachments` 取出可同步的条目，`applyRestore({kind:"sync"})`
 * 按 key 对齐；条目 key 带本页随机前缀，跨设备不撞。别的设备上随消息内联的图片按已上传的内容重新压缩内联副本。
 */

import {
	type ChangeEvent,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { assistantFileContentUrl } from "../../api/library-queries";
import i18n from "../../i18n";
import {
	type AssistantFile,
	type Attachment,
	attachmentContentUrl,
	attachmentMaxBytes,
	deleteAssistantFile,
	deleteAttachment,
	loadAttachmentLimits,
	MAX_ATTACHMENTS_PER_MESSAGE,
	MAX_LIBRARY_FILE_BYTES,
	uploadAssistantFile,
	uploadAttachment,
} from "../../lib/attachments";
import { imageSum } from "../../lib/chat-image-origin";
import type { SyncedAttachment } from "../../lib/composer-sync-state";
import { confirmAction } from "../../lib/confirm";
import { formatBytes } from "../../lib/format";
import { createImageUrl, revokeImageUrl } from "../../lib/image-blob";
import { rasterMime } from "../../lib/image-src";
import {
	checkBudget,
	type PreparedImage,
	prepareImage,
} from "../../lib/images";
import { LEARN_DEMO_ACCEPT } from "../../lib/learn-from-demo";
import { useCoarsePointer } from "../../lib/viewport";
import type { ImageContent } from "../../omp/types";
import type {
	ComposerRestoreOp,
	RestoredAttachment,
} from "../../state/composer-drafts";
import { showToast } from "../../state/toasts";
import {
	fileOrigin,
	type ImageOrigin,
	recordDerivation,
	registeredKey,
	useWithheld,
	type WithheldKind,
	withheldDetail,
	withheldKind,
	withheldMarks,
} from "../../state/withheld";
import { Icon } from "../ui/icons";
import { describeError, Menu } from "../ui/primitives";

export interface AttachmentItem {
	key: string;
	name: string;
	size: number;
	status: "preparing" | "uploading" | "done" | "error";
	/** 已上传字节 / 总字节（0–1）。 */
	progress: number;
	/** 单个文件的错误（超限、上传失败）；该文件不会随消息发送。 */
	error?: string;
	attachment?: Attachment;
	/** 已传进助手文件库的文件（`library` 模式）。 */
	libraryFile?: AssistantFile;
	/** 内联副本（仅图片且预算允许时）。 */
	image?: PreparedImage;
	/** 预处理期间的本机临时缩略图 URL（完成后或移除时 revoke，避免泄漏）。 */
	previewUrl?: string;
	/** 图片未能放进内联预算：只作为文件附件。 */
	fileOnly?: boolean;
	/** 本机选的原始文件：上传去向改变时据此重传；系统分享进来的已上传条目没有。 */
	source?: File;
	/** 回退带回的条目（`ComposerRestoreOp` 的批次标记）：附件属于旧消息，移除时不删除上传。 */
	restoredTag?: string;
	/** 同步来的条目在来源设备上是否随消息内联（与本机压缩成败无关，同步时原样传回，不来回翻转）。 */
	syncInline?: boolean;
	/** 只在另一台设备上的条目（那边只内联、没上传）：显示为错误条目，不随消息发送。 */
	remoteOnly?: boolean;
	/**
	 * 从草稿同步来的条目（重新挂载放回、别的设备、冲突副本）：上传不是本页做的，可能属于已发出的消息或另一份草稿，
	 * 移除时只摘出、不删除（没发出去的上传服务端 24 小时后清理）。不同步出去。
	 */
	borrowed?: boolean;
	/**
	 * 同一张图打过的码它没有全部包含（T28）：不随消息发送，直到主人明确确认。由 `state/withheld.ts` 的记录算出，不存在条目上、
	 * 不随草稿同步。
	 */
	withheld?: WithheldKind;
}

/** 条目会随消息发出：已就绪，且没有被记为不可发送。 */
export function isSendable(it: AttachmentItem): boolean {
	return it.status === "done" && !it.withheld;
}

/**
 * 附件条里可跨设备同步的条目：已上传的（线程附件、助手文件库文件）与只在本机内联的图片（标 `local`）。
 * 上传中、出错的本机条目不同步；`image` 只留在本机内存（`encodeSyncState` 不编码它）。
 */
export function syncedAttachments(
	items: readonly AttachmentItem[],
): SyncedAttachment[] {
	const out: SyncedAttachment[] = [];
	for (const it of items) {
		const inline = it.syncInline ?? (it.image ? true : undefined);
		const base = {
			key: it.key,
			name: it.name,
			size: it.size,
			...(it.restoredTag !== undefined ? { restoredTag: it.restoredTag } : {}),
		};
		if (it.remoteOnly) {
			out.push({ ...base, inline, local: true });
			continue;
		}
		if (it.attachment || it.libraryFile) {
			out.push({
				...base,
				...(it.attachment ? { attachment: it.attachment } : {}),
				...(it.libraryFile ? { libraryFile: it.libraryFile } : {}),
				inline,
				image: it.image,
			});
			continue;
		}
		if (it.status === "done" && it.image)
			out.push({ ...base, inline: true, local: true, image: it.image });
	}
	return out;
}

const RASTER_IMAGE_EXT = /\.(png|jpe?g|gif|webp|avif)$/i;

/** 本地文件是否可视为安全栅格图（用于无 MIME 的拖拽/选图场景生成本地缩略图）。 */
function isLocalRasterImage(file: File): boolean {
	if (file.type) return rasterMime(file.type) !== null;
	return RASTER_IMAGE_EXT.test(file.name);
}

/** 解析附件条目的小预览图地址：内联副本 → 本地临时 URL → 已上传的栅格图附件内联地址。 */
export function attachmentThumbSrc(it: AttachmentItem): string | undefined {
	if (it.image) return `data:${it.image.mimeType};base64,${it.image.data}`;
	if (it.previewUrl) return it.previewUrl;
	if (it.attachment && rasterMime(it.attachment.mime)) {
		return attachmentContentUrl(it.attachment.id, true);
	}
	if (it.libraryFile && rasterMime(it.libraryFile.mime)) {
		return assistantFileContentUrl(it.libraryFile.id, true);
	}
	return undefined;
}

/**
 * 标注副本（T28）用的原图：本机选的原始文件优先（不经网络、尺寸最全），其次已上传的栅格图、库文件，最后是内联副本。
 * 出错、还在压缩的条目与非栅格文件不可标注。`uploaded`：原图已经（或正在）传到 Oryn。
 */
/** 附件或文件库文件的图片地址。 */
export const fileContentUrl = (id: string): string =>
	id.startsWith("afl_")
		? assistantFileContentUrl(id, true)
		: attachmentContentUrl(id, true);

export function annotateSource(
	it: AttachmentItem,
): { file?: File; src?: string; uploaded: boolean } | undefined {
	if (it.status === "error" || it.status === "preparing") return undefined;
	const uploaded =
		it.status === "uploading" || !!it.attachment || !!it.libraryFile;
	if (it.source && isLocalRasterImage(it.source))
		return { file: it.source, uploaded };
	if (it.attachment && rasterMime(it.attachment.mime))
		return { src: attachmentContentUrl(it.attachment.id, true), uploaded };
	if (it.libraryFile && rasterMime(it.libraryFile.mime))
		return { src: assistantFileContentUrl(it.libraryFile.id, true), uploaded };
	if (it.image)
		return {
			src: `data:${it.image.mimeType};base64,${it.image.data}`,
			uploaded,
		};
	return undefined;
}

let seq = 0;
/** 本页的条目 key 前缀：附件 key 随草稿跨设备同步，占位按 key 指向附件，不同设备、不同页面不能撞号。 */
const KEY_PREFIX = Math.random().toString(36).slice(2, 8);
const nextKey = () => `att-${KEY_PREFIX}-${++seq}`;
/** 标注副本的条目 key：副本进附件条之前就要登记它（见输入区的 `finishAnnotation`）。 */
export const newAttachmentKey = nextKey;

/**
 * 登记一份聊天图片的副本由哪张图而来，存好才完成（存不上时抛出）。返回 false：哪儿都没有内容相同的图，主人看过后果后不要这份副本。
 */
export async function registerCopy(
	threadId: string,
	child: { key: string; name: string },
	origin: ImageOrigin,
): Promise<boolean> {
	const source = await recordDerivation(threadId, child, origin);
	if (!origin.redacted) return true;
	if (source === "source_ambiguous")
		showToast({ tone: "err", text: i18n.t("imageAnnotator.sourceAmbiguous") });
	// 换过格式、尺寸的同一张图还可能发出去，由主人决定副本要不要
	return (
		source !== "source_unmatched" ||
		confirmAction({
			title: i18n.t("imageAnnotator.sourceUnmatched"),
			body: i18n.t("imageAnnotator.sourceUnmatchedHint"),
			action: i18n.t("imageAnnotator.addAnyway"),
		})
	);
}

/** 创建本机临时缩略图地址（兼容不含 createObjectURL 的测试环境）。 */
function makePreviewUrl(file: File): string | undefined {
	return typeof URL.createObjectURL === "function"
		? createImageUrl(file)
		: undefined;
}

/** 释放本机临时缩略图地址。 */
function revokePreview(item: Pick<AttachmentItem, "previewUrl"> | undefined) {
	if (item?.previewUrl && typeof URL.revokeObjectURL === "function")
		revokeImageUrl(item.previewUrl);
}

/**
 * 已上传但不再发送：尽力删除（未随消息发出的上传服务端 24h 后也会清理）。回退带回的旧消息附件、从草稿同步来的
 * 条目（上传不是本页做的）不删。
 */
function discard(item: AttachmentItem) {
	if (item.restoredTag !== undefined || item.borrowed) return;
	if (item.attachment)
		void deleteAttachment(item.attachment.id).catch(() => undefined);
	if (item.libraryFile)
		void deleteAssistantFile(item.libraryFile.id).catch(() => undefined);
}

/** 新加入的条目（输入区据此插入附件占位）。 */
export interface AddedAttachment {
	key: string;
	name: string;
	image: boolean;
}

/**
 * 附件占位的发送展开（`lib/composer-tokens.ts` 的 `expandTokens` 用）：按发出的那批条目编号——有内联副本的图片是
 * `[Image #n]`（n = 在 `images` 里的序号），其余是 `[Attachment #n: 名字]`（n = 在 `orynAttachments` / `orynFiles`
 * 里的序号，与控制面附件块的列表顺序一致）。条目不在或不随消息发送时展开成空串。
 */
export function attachmentRefs(
	items: readonly AttachmentItem[],
): (token: { key: string }) => string {
	const sendable = items.filter(isSendable);
	const images = sendable.filter((i) => i.image);
	const files = sendable.filter((i) => i.attachment || i.libraryFile);
	return ({ key }) => {
		const it = sendable.find((i) => i.key === key);
		if (!it) return "";
		if (it.image) return `[Image #${images.indexOf(it) + 1}]`;
		const n = files.indexOf(it);
		return n < 0 ? "" : `[Attachment #${n + 1}: ${it.name}]`;
	};
}

export function useAttachments({
	threadId,
	withheldScope,
	library = false,
	onAdd,
	onItemsChange,
}: {
	threadId?: string;
	/** 不可发送记录（T28）属于哪个输入框；没有草稿的输入框不给，只由服务端把关 */
	withheldScope?: string;
	/** 传进全局助手文件库（`orynFiles`）而不是线程附件（`orynAttachments`） */
	library?: boolean;
	/**
	 * 新加入了条目（选文件、粘贴、拖放、回退带回；不含系统分享、发送失败放回的那批与超限的错误条目）：
	 * 输入区据此在光标处插入附件占位。
	 */
	onAdd?: (added: AddedAttachment[]) => void;
	/** 附件列表变了（同步调用，跟每次修改同一拍）：输入区据此把可同步的条目写进草稿。 */
	onItemsChange?: (items: readonly AttachmentItem[]) => void;
} = {}) {
	const { t } = useTranslation();
	const [items, setItems] = useState<AttachmentItem[]>([]);
	const [error, setError] = useState<string | null>(null);
	// 同步可读的当前列表：所有修改都经 commit 基于它计算并同时写回 state，连续加入与并发上传回调不会互相覆盖
	const itemsRef = useRef<AttachmentItem[]>([]);
	const aborts = useRef(new Map<string, AbortController>());
	const disposed = useRef(false);
	// 最新的回调（不进各个 useCallback 的依赖）
	const onAddRef = useRef(onAdd);
	onAddRef.current = onAdd;
	const onItemsChangeRef = useRef(onItemsChange);
	onItemsChangeRef.current = onItemsChange;

	useEffect(() => {
		disposed.current = false;
		const map = aborts.current;
		return () => {
			disposed.current = true;
			for (const c of map.values()) c.abort();
			map.clear();
			for (const it of itemsRef.current) revokePreview(it);
		};
	}, []);

	const commit = useCallback(
		(fn: (prev: AttachmentItem[]) => AttachmentItem[]) => {
			const next = fn(itemsRef.current);
			itemsRef.current = next;
			setItems(next);
			onItemsChangeRef.current?.(next);
		},
		[],
	);

	const update = useCallback(
		(key: string, patch: Partial<AttachmentItem>) =>
			commit((prev) =>
				prev.map((i) => (i.key === key ? { ...i, ...patch } : i)),
			),
		[commit],
	);

	const push = useCallback(
		(item: AttachmentItem) => commit((prev) => [...prev, item]),
		[commit],
	);

	// 当前的上传去向：上传开始时读取；换去向（下面的 effect）后按新去向重传
	const libraryRef = useRef(library);

	// 预取附件上限：加入文件时同步读取，不让条目等一次请求才显现
	useEffect(() => {
		loadAttachmentLimits();
	}, []);

	/** 按当前去向上传一个条目；助手文件库模式下有内联副本的图片只随 `images` 发送，不上传。 */
	const upload = useCallback(
		(key: string, file: File, inline: boolean) => {
			const lib = libraryRef.current;
			if (lib && inline) {
				update(key, { status: "done", progress: 1, error: undefined });
				return;
			}
			const ctl = new AbortController();
			aborts.current.set(key, ctl);
			update(key, { status: "uploading", progress: 0, error: undefined });
			const opts = {
				threadId,
				// 有草稿的输入框：服务端把条目与上传结果记成同一份内容，不可发送的条目传上去也不可发送
				itemKey: withheldScope ? key : undefined,
				signal: ctl.signal,
				onProgress: (sent: number, total: number) =>
					update(key, { progress: total > 0 ? sent / total : 0 }),
			};
			const done: Promise<Partial<AttachmentItem>> = lib
				? uploadAssistantFile(file, opts).then((libraryFile) => ({
						libraryFile,
					}))
				: uploadAttachment(file, opts).then((attachment) => ({ attachment }));
			done
				.then((patch) => {
					if (ctl.signal.aborted) return;
					const cur = itemsRef.current.find((i) => i.key === key);
					const uploadedImg =
						(patch.attachment && rasterMime(patch.attachment.mime) !== null) ||
						(patch.libraryFile && rasterMime(patch.libraryFile.mime) !== null);
					if (cur?.previewUrl && uploadedImg) {
						revokePreview(cur);
						update(key, {
							status: "done",
							progress: 1,
							previewUrl: undefined,
							...patch,
						});
						return;
					}
					update(key, { status: "done", progress: 1, ...patch });
				})
				.catch((e: unknown) => {
					if (ctl.signal.aborted) return;
					update(key, { status: "error", error: describeError(e, t) });
				})
				.finally(() => {
					if (aborts.current.get(key) === ctl) aborts.current.delete(key);
				});
		},
		[threadId, withheldScope, t, update],
	);

	/**
	 * 已推入列表的本机文件：聊天里标注、引用来的先登记来源（存不上就不上传、不发送）。图片先按剩余内联预算压缩内联副本（失败只作为文件附件），再按当前去向上传。
	 * 期间条目被移除（`ctl` 中止）或输入区卸载时不再上传。
	 */
	const prepareAndUpload = useCallback(
		async (key: string, file: File, isImage: boolean, ctl: AbortController) => {
			if (ctl.signal.aborted) {
				if (aborts.current.get(key) === ctl) aborts.current.delete(key);
				return;
			}
			const origin = registeredKey(file) ? undefined : fileOrigin(file);
			if (origin && threadId) {
				try {
					if (
						!(await registerCopy(threadId, { key, name: file.name }, origin))
					) {
						if (aborts.current.get(key) === ctl) aborts.current.delete(key);
						revokePreview(itemsRef.current.find((i) => i.key === key));
						commit((prev) => prev.filter((i) => i.key !== key));
						return;
					}
					if (ctl.signal.aborted) return;
				} catch (e) {
					if (ctl.signal.aborted) return;
					aborts.current.delete(key);
					update(key, { status: "error", error: describeError(e, t) });
					return;
				}
			}
			let hasInline = false;
			if (isImage) {
				const { remaining } = checkBudget(
					itemsRef.current
						.filter((i) => i.key !== key)
						.map((i) => i.image?.inlineBytes ?? 0),
					0,
				);
				let prepared: PreparedImage | undefined;
				try {
					prepared = await prepareImage(file, file.name, remaining);
				} catch {
					// 预算用完或解码失败：只作为文件附件
				}
				// 预处理期间 composer 已卸载或条目被移除：不再上传
				if (ctl.signal.aborted || disposed.current) {
					if (aborts.current.get(key) === ctl) aborts.current.delete(key);
					return;
				}
				const current = itemsRef.current.find((i) => i.key === key);
				if (prepared) {
					revokePreview(current);
					hasInline = true;
					update(key, { image: prepared, previewUrl: undefined });
				} else {
					// 预算用完或解码失败：若本机已有缩略图则保留至上传完成，避免闪退回图标
					update(key, { fileOnly: true });
				}
			}
			upload(key, file, hasInline);
		},
		[threadId, t, update, upload, commit],
	);

	// 去向改变（首屏换对象）：本机选的文件取消在途上传、删掉旧上传、按新去向重传；
	// 别处已上传好的条目（系统分享、回退带回）去不了新去向：线程附件切到助手、库文件切到普通线程时标为错误，切回来恢复
	useEffect(() => {
		if (libraryRef.current === library) return;
		libraryRef.current = library;
		for (const it of itemsRef.current) {
			if (it.status === "preparing") continue;
			if (!it.source) {
				const blocked = library ? !!it.attachment : !!it.libraryFile;
				const movable = !!it.attachment || !!it.libraryFile;
				if (movable && blocked && it.status === "done")
					update(it.key, {
						status: "error",
						error: t(
							library
								? "attachments.notForAssistant"
								: "attachments.notForThread",
						),
					});
				else if (movable && !blocked && it.status === "error")
					update(it.key, { status: "done", error: undefined });
				continue;
			}
			aborts.current.get(it.key)?.abort();
			aborts.current.delete(it.key);
			discard(it);
			update(it.key, { attachment: undefined, libraryFile: undefined });
			upload(it.key, it.source, !!it.image);
		}
	}, [library, t, update, upload]);

	const addFiles = useCallback(
		async (files: Iterable<File>) => {
			setError(null);
			// 当前去向的单文件上限；附件上限尚未取到（null）时不预检，交给服务端校验
			const maxBytes = libraryRef.current
				? MAX_LIBRARY_FILE_BYTES
				: attachmentMaxBytes();
			const queued: Array<{
				key: string;
				file: File;
				isImage: boolean;
				ctl: AbortController;
			}> = [];
			// 先同步把本批合规条目全部推入列表：拖入/选图后 0ms 立即显现卡片与处理/上传动画
			for (const file of files) {
				if (disposed.current) return;
				const key = registeredKey(file) ?? nextKey();
				const live = itemsRef.current.filter((i) => i.status !== "error");
				if (live.length >= MAX_ATTACHMENTS_PER_MESSAGE) {
					setError(
						t("attachments.tooMany", { max: MAX_ATTACHMENTS_PER_MESSAGE }),
					);
					break;
				}
				if (maxBytes !== null && file.size > maxBytes) {
					push({
						key,
						name: file.name,
						size: file.size,
						status: "error",
						progress: 0,
						error: t("attachments.tooLarge", {
							max: formatBytes(maxBytes),
						}),
					});
					continue;
				}
				const isImage =
					file.type.startsWith("image/") || RASTER_IMAGE_EXT.test(file.name);
				const canLocalThumb = isLocalRasterImage(file);
				const ctl = new AbortController();
				aborts.current.set(key, ctl);
				push({
					key,
					name: file.name,
					size: file.size,
					status: isImage ? "preparing" : "uploading",
					progress: 0,
					previewUrl: canLocalThumb ? makePreviewUrl(file) : undefined,
					source: file,
				});
				queued.push({ key, file, isImage, ctl });
			}
			onAddRef.current?.(
				queued.map((q) => ({
					key: q.key,
					name: q.file.name,
					image: q.isImage,
				})),
			);
			for (const q of queued) {
				if (disposed.current) return;
				await prepareAndUpload(q.key, q.file, q.isImage, q.ctl);
			}
		},
		[push, t, prepareAndUpload],
	);

	/**
	 * 用标注副本（T28）替换一个条目：副本占原位置、换成 `newKey`（调用方把输入框里的占位改指它），不插新占位。
	 * 原条目同移除一样中止在途上传、删除已上传的原图（`keepUpload`：原图属于在途命令时只摘出）；原图不再随消息发送。
	 * 副本超限时也要移除原图，只保留不含文件数据的错误条目，供裁剪后在原位置重试；取消时调用方移除占位。
	 * 副本的来源由调用方先登记好（见输入区的 `finishAnnotation`）。
	 * 原条目已不在（草稿换成了别的设备的版本）时，副本作为新条目加在末尾并插占位，返回 `appended`；别的条目不动。
	 */
	const replace = useCallback(
		(
			oldKey: string,
			newKey: string,
			file: File,
			{ keepUpload }: { keepUpload: boolean },
		): { refused?: string; appended?: true } => {
			// 导出途中输入区已卸载：副本没有地方上传，原条目留在草稿里
			if (disposed.current) return { refused: t("imageAnnotator.gone") };
			const old = itemsRef.current.find((i) => i.key === oldKey);
			const maxBytes = libraryRef.current
				? MAX_LIBRARY_FILE_BYTES
				: attachmentMaxBytes();
			setError(null);
			aborts.current.get(oldKey)?.abort();
			aborts.current.delete(oldKey);
			revokePreview(old);
			if (old && !keepUpload) discard(old);
			if (maxBytes !== null && file.size > maxBytes) {
				const error = t("attachments.tooLarge", { max: formatBytes(maxBytes) });
				const failed: AttachmentItem = {
					key: oldKey,
					name: file.name,
					size: file.size,
					status: "error",
					progress: 0,
					error,
				};
				commit((prev) => prev.map((i) => (i === old ? failed : i)));
				return { refused: error };
			}
			const ctl = new AbortController();
			aborts.current.set(newKey, ctl);
			const copy: AttachmentItem = {
				key: newKey,
				name: file.name,
				size: file.size,
				status: "preparing",
				progress: 0,
				previewUrl: makePreviewUrl(file),
				source: file,
			};
			commit((prev) =>
				old ? prev.map((i) => (i === old ? copy : i)) : [...prev, copy],
			);
			if (!old)
				onAddRef.current?.([{ key: newKey, name: file.name, image: true }]);
			void prepareAndUpload(newKey, file, true, ctl);
			return old ? {} : { appended: true };
		},
		[commit, t, prepareAndUpload],
	);

	/**
	 * 加入一批别处已上传好的条目（复用 id，不重传；有内联副本的图片照旧随 `images` 发送），返回不被去向挡住的那些。
	 * 线程附件只能随普通线程发送、库文件只能随助手文件库模式发送：去向不符的标为错误（切回去向时恢复）。
	 */
	/** 放回输入框的、没有附件的图片（T28）：登记它就是聊天里的那张图，存好之前不能发送；打过码的图因此照样不发送。 */
	const traceInline = useCallback(
		async (key: string, r: RestoredAttachment & { image: ImageContent }) => {
			const ctl = new AbortController();
			aborts.current.set(key, ctl);
			let patch: Partial<AttachmentItem> = { status: "done" };
			try {
				const image = await imageSum(
					`data:${r.image.mimeType};base64,${r.image.data}`,
				);
				await recordDerivation(
					threadId ?? "",
					{ key, name: r.name },
					{ refs: [], redacted: false, image, near: r.near },
				);
			} catch (e) {
				patch = { status: "error", error: describeError(e, t) };
			}
			if (aborts.current.get(key) === ctl) aborts.current.delete(key);
			if (!ctl.signal.aborted && !disposed.current) update(key, patch);
		},
		[threadId, t, update],
	);

	const pushReady = useCallback(
		(list: readonly RestoredAttachment[], tag: string | undefined) => {
			setError(null);
			const added: AddedAttachment[] = [];
			for (const r of list) {
				const live = itemsRef.current.filter((i) => i.status !== "error");
				if (live.length >= MAX_ATTACHMENTS_PER_MESSAGE) {
					setError(
						t("attachments.tooMany", { max: MAX_ATTACHMENTS_PER_MESSAGE }),
					);
					break;
				}
				const lib = libraryRef.current;
				const blocked = lib
					? r.attachment !== undefined
					: r.libraryFile !== undefined;
				const fileImage =
					(r.attachment ?? r.libraryFile)?.mime.startsWith("image/") === true;
				const key = nextKey();
				if (!blocked)
					added.push({
						key,
						name: r.name,
						image: r.image !== undefined || fileImage,
					});
				const { image } = r;
				const trace = !!threadId && !!image && !r.attachment && !r.libraryFile;
				push({
					key,
					name: r.name,
					size: r.size,
					status: blocked ? "error" : trace ? "preparing" : "done",
					progress: 1,
					...(tag !== undefined ? { restoredTag: tag } : {}),
					...(r.attachment ? { attachment: r.attachment } : {}),
					...(r.libraryFile ? { libraryFile: r.libraryFile } : {}),
					...(r.image
						? {
								image: {
									type: "image",
									data: r.image.data,
									mimeType: r.image.mimeType,
									// 尺寸只在本机压缩时得知；恢复的副本不用它
									width: 0,
									height: 0,
									inlineBytes: r.image.data.length,
									name: r.name,
								},
							}
						: {}),
					fileOnly: !r.image && fileImage,
					...(blocked
						? {
								error: t(
									lib
										? "attachments.notForAssistant"
										: "attachments.notForThread",
								),
							}
						: {}),
				});
				if (trace) void traceInline(key, { ...r, image });
			}
			return added;
		},
		[push, t, threadId, traceInline],
	);

	/**
	 * 已在别处上传好的文件（系统分享）：线程附件或助手文件库的文件，直接作为完成条目加入；图片不做内联副本，只作为文件附件。
	 * 分享进来的不插附件占位（分享的文字原样进输入框，附件只在附件条上），移除时同本机上传一样删掉。
	 */
	const addUploaded = useCallback(
		(uploaded: { attachments?: Attachment[]; files?: AssistantFile[] }) => {
			pushReady(
				[
					...(uploaded.attachments ?? []).map((attachment) => ({
						name: attachment.name,
						size: attachment.size,
						attachment,
					})),
					...(uploaded.files ?? []).map((libraryFile) => ({
						name: libraryFile.name,
						size: libraryFile.size,
						libraryFile,
					})),
				],
				undefined,
			);
		},
		[pushReady],
	);

	/**
	 * 同步来的条目在本机重新压缩内联副本：取已上传的内容（预算按当前条目算），失败或预算用完时只作为文件附件。
	 * `syncInline` 不变（与来源设备一致），条目从 preparing 变为 done。
	 */
	const prepareSynced = useCallback(
		(key: string, s: SyncedAttachment) => {
			const ctl = new AbortController();
			aborts.current.set(key, ctl);
			const url = s.attachment
				? attachmentContentUrl(s.attachment.id, true)
				: s.libraryFile
					? assistantFileContentUrl(s.libraryFile.id, true)
					: undefined;
			const done = (patch: Partial<AttachmentItem>) => {
				if (aborts.current.get(key) === ctl) aborts.current.delete(key);
				if (ctl.signal.aborted || disposed.current) return;
				update(key, { status: "done", progress: 1, ...patch });
			};
			if (!url) {
				done({ fileOnly: true });
				return;
			}
			fetch(url, { signal: ctl.signal, credentials: "same-origin" })
				.then((r) => {
					if (!r.ok) throw new Error(`HTTP ${r.status}`);
					return r.blob();
				})
				.then((blob) => {
					const { remaining } = checkBudget(
						itemsRef.current
							.filter((i) => i.key !== key)
							.map((i) => i.image?.inlineBytes ?? 0),
						0,
					);
					return prepareImage(blob, s.name, remaining);
				})
				.then((image) => done({ image }))
				.catch(() => done({ fileOnly: true }));
		},
		[update],
	);

	/** 一项同步来的附件 → 附件条目（同一设备重新挂载时直接带回内联副本）。返回条目与是否要在本机重做内联副本。 */
	const fromSynced = useCallback(
		(s: SyncedAttachment): { item: AttachmentItem; prepare: boolean } => {
			const base = {
				key: s.key,
				name: s.name,
				size: s.size,
				progress: 1,
				borrowed: true,
				...(s.inline !== undefined ? { syncInline: s.inline } : {}),
				...(s.restoredTag !== undefined ? { restoredTag: s.restoredTag } : {}),
			};
			if (s.local) {
				return s.image
					? {
							item: { ...base, status: "done", image: s.image },
							prepare: false,
						}
					: {
							item: {
								...base,
								status: "error",
								remoteOnly: true,
								error: t("attachments.onOtherDevice"),
							},
							prepare: false,
						};
			}
			const lib = libraryRef.current;
			const blocked = lib ? !!s.attachment : !!s.libraryFile;
			const file = s.attachment ?? s.libraryFile;
			const raster = file ? rasterMime(file.mime) !== null : false;
			const item: AttachmentItem = {
				...base,
				status: blocked ? "error" : "done",
				...(s.attachment ? { attachment: s.attachment } : {}),
				...(s.libraryFile ? { libraryFile: s.libraryFile } : {}),
				...(s.image ? { image: s.image } : {}),
				fileOnly: !s.inline && raster,
				...(blocked
					? {
							error: t(
								lib
									? "attachments.notForAssistant"
									: "attachments.notForThread",
							),
						}
					: {}),
			};
			if (!blocked && s.inline && !s.image && raster) {
				item.status = "preparing";
				item.progress = 0;
				return { item, prepare: true };
			}
			return { item, prepare: false };
		},
		[t],
	);

	/**
	 * 回退带回的附件：`add` 以完成条目加入并插附件占位；去向不符的同 `addUploaded` 标为错误。
	 * `add` 带 `shared`（系统分享进来的上传）时同 `addUploaded`：不插占位、不记批次。
	 * `drop`（撤销那次回退）去掉这一批，不删除上传。
	 * `unsent`：发送失败时放回先前清掉的条目（清空时没有删除上传），同 key 的不重复加入。
	 */
	const applyRestore = useCallback(
		(op: ComposerRestoreOp) => {
			if (op.kind === "sync") {
				// 目标顺序在前（发送时附件编号按条目顺序），本机上传中、出错的条目接在后面；已同步过但不在目标里的摘出
				const prev = itemsRef.current;
				const byKey = new Map(prev.map((i) => [i.key, i]));
				const want = new Set(op.items.map((s) => s.key));
				const synced = new Set(syncedAttachments(prev).map((s) => s.key));
				const next: AttachmentItem[] = [];
				const prepare: [string, SyncedAttachment][] = [];
				for (const s of op.items) {
					const cur = byKey.get(s.key);
					if (cur) {
						next.push(cur);
						continue;
					}
					const r = fromSynced(s);
					next.push(r.item);
					if (r.prepare) prepare.push([s.key, s]);
				}
				for (const i of prev) {
					if (want.has(i.key)) continue;
					if (synced.has(i.key)) {
						aborts.current.get(i.key)?.abort();
						aborts.current.delete(i.key);
						revokePreview(i);
					} else next.push(i);
				}
				const same =
					next.length === prev.length && next.every((i, n) => i === prev[n]);
				if (!same) commit(() => next);
				for (const [key, s] of prepare) prepareSynced(key, s);
				return;
			}
			if (op.kind === "drop") {
				commit((prev) => prev.filter((i) => i.restoredTag !== op.tag));
				return;
			}
			if (op.kind === "unsent") {
				commit((prev) => [
					...op.items
						.filter((i) => !prev.some((p) => p.key === i.key))
						// 发送那一刻算出的标记不带回来，以现在的记录为准
						.map(({ withheld: _, ...i }) => i),
					...prev,
				]);
				return;
			}
			if (op.shared) {
				pushReady(op.items, undefined);
				return;
			}
			onAddRef.current?.(pushReady(op.items, op.tag));
		},
		[commit, pushReady, fromSynced, prepareSynced],
	);

	const remove = useCallback(
		(key: string) => {
			const item = itemsRef.current.find((i) => i.key === key);
			aborts.current.get(key)?.abort();
			aborts.current.delete(key);
			commit((prev) => prev.filter((i) => i.key !== key));
			revokePreview(item);
			if (item) discard(item);
		},
		[commit],
	);

	/** 只把条目摘出草稿、不删除上传：它们已随（或正随）消息发出，历史消息仍引用；中止对应在途句柄（WC1-08）。 */
	const detach = useCallback(
		(keys: readonly string[]) => {
			if (keys.length === 0) return;
			for (const k of keys) {
				aborts.current.get(k)?.abort();
				aborts.current.delete(k);
			}
			for (const it of itemsRef.current)
				if (keys.includes(it.key)) revokePreview(it);
			commit((prev) => prev.filter((i) => !keys.includes(i.key)));
		},
		[commit],
	);

	/** 发送成功后清空（附件已随消息绑定，不删除；中止尚未完成的在途上传，WC1-08）。 */
	const clear = useCallback(() => {
		for (const ctl of aborts.current.values()) ctl.abort();
		aborts.current.clear();
		for (const it of itemsRef.current) revokePreview(it);
		commit(() => []);
		setError(null);
	}, [commit]);

	// 记录里有标记的条目标为不可发送；都没有时是同一个数组
	const record = useWithheld(withheldScope);
	const scope = withheldScope;
	const shown = useMemo(() => {
		let any = false;
		const out = items.map((i): AttachmentItem => {
			if (!scope || withheldMarks(record, i).length === 0) return i;
			any = true;
			return { ...i, withheld: withheldKind(withheldDetail(scope, i)) };
		});
		return any ? out : items;
	}, [items, record, scope]);
	const sendable = shown.filter(isSendable);
	const contents: ImageContent[] = sendable.flatMap((i) =>
		i.image
			? [
					{
						type: "image",
						data: i.image.data,
						mimeType: i.image.mimeType,
						// 服务端据此判断这一张能不能发送，交给 agent 之前删除
						orynRef: i.attachment?.id ?? i.libraryFile?.id ?? i.key,
					},
				]
			: [],
	);
	const attachmentIds = sendable.flatMap((i) =>
		i.attachment ? [i.attachment.id] : [],
	);
	/** 随消息发出的线程附件总字节（决定发送命令的应答时限，见 attachmentSendTimeoutMs） */
	const attachmentBytes = sendable.reduce(
		(n, i) => n + (i.attachment?.size ?? 0),
		0,
	);
	const fileIds = sendable.flatMap((i) =>
		i.libraryFile ? [i.libraryFile.id] : [],
	);
	const uploading = items.some(
		(i) => i.status === "preparing" || i.status === "uploading",
	);
	return {
		items: shown,
		contents,
		attachmentIds,
		attachmentBytes,
		fileIds,
		/** 至少有一个能随消息发出的条目（只有附件、没有文字时也能发送） */
		hasFiles: sendable.length > 0,
		uploading,
		error,
		addFiles,
		addUploaded,
		applyRestore,
		remove,
		replace,
		detach,
		clear,
	};
}

/**
 * 32px 底色键：半径取边长一半，按全局角形画成超椭圆，与托盘同心（托盘在单行时也收成超椭圆胶囊）。
 * 快速小窗在 Linux / Windows 上把它改成正圆（index.css 的 `.quick-attach`）。
 */
const ATTACH_BTN =
	"inline-flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-[16px] bg-hover text-muted shadow-[inset_0_0_0_1px_var(--glass-line)] transition-colors duration-150 hover:bg-active hover:text-fg";

/**
 * 输入坞的附件入口：加号键。只有「添加附件」一项时直接选文件；否则展开附件菜单：
 * 「添加附件」、触屏上的「拍照」（直接调后置相机，M7 计划 4.5）、「插入密钥…」（`onInsertSecret`）
 * 与「当作演示学成技能」（`onLearnDemo`，Bot 对话，M47，只选一段 mp4 / webm / mov）。
 */
export function AttachButton({
	onFiles,
	onLearnDemo,
	onInsertSecret,
}: {
	onFiles(files: File[]): void;
	onLearnDemo?: (file: File) => void;
	onInsertSecret?: () => void;
}) {
	const { t } = useTranslation();
	const coarse = useCoarsePointer();
	const fileInput = useRef<HTMLInputElement>(null);
	const demoInput = useRef<HTMLInputElement>(null);
	const cameraInput = useRef<HTMLInputElement>(null);
	const pick = (e: ChangeEvent<HTMLInputElement>) => {
		// 先拷出文件再清空 value（清空后同一文件可再次选择）
		const files = e.target.files ? [...e.target.files] : [];
		e.target.value = "";
		if (files.length > 0) onFiles(files);
	};
	const pickDemo = (e: ChangeEvent<HTMLInputElement>) => {
		const file = e.target.files?.[0];
		e.target.value = "";
		if (file) onLearnDemo?.(file);
	};
	const filesInputProps = {
		ref: fileInput,
		type: "file",
		multiple: true,
		"data-testid": "attach-file-input",
		className: "hidden",
		onChange: pick,
	} as const;
	if (!coarse && !onLearnDemo && !onInsertSecret)
		return (
			<label className={ATTACH_BTN}>
				<Icon name="plus" size={16} weight="bold" />
				<span className="sr-only">{t("attachments.attach")}</span>
				<input {...filesInputProps} />
			</label>
		);
	return (
		<>
			<Menu
				side="top"
				align="left"
				className="flex"
				trigger={(p) => (
					<button
						type="button"
						{...p}
						data-testid="attach-menu"
						className={ATTACH_BTN}
					>
						<Icon name="plus" size={16} weight="bold" />
						<span className="sr-only">{t("attachments.menu")}</span>
					</button>
				)}
				items={[
					{
						key: "files",
						label: t("attachments.attach"),
						icon: "attach",
						attrs: { "data-testid": "attach-files" } as const,
						onSelect: () => fileInput.current?.click(),
					},
					...(coarse
						? [
								{
									key: "camera",
									label: t("attachments.camera"),
									icon: "camera" as const,
									attrs: { "data-testid": "attach-camera" } as const,
									onSelect: () => cameraInput.current?.click(),
								},
							]
						: []),
					...(onInsertSecret
						? [
								{
									key: "insertSecret",
									label: t("composerPaste.insertSecret"),
									icon: "key" as const,
									attrs: { "data-testid": "attach-insert-secret" } as const,
									onSelect: onInsertSecret,
								},
							]
						: []),
					...(onLearnDemo
						? [
								{
									key: "learnDemo",
									label: t("attachments.learnDemo.item"),
									icon: "videoCamera" as const,
									title: t("attachments.learnDemo.hint"),
									attrs: { "data-testid": "attach-learn-demo" } as const,
									onSelect: () => demoInput.current?.click(),
								},
							]
						: []),
				]}
			/>
			<input {...filesInputProps} />
			{coarse && (
				<input
					ref={cameraInput}
					type="file"
					accept="image/*"
					capture="environment"
					data-testid="attach-camera-input"
					className="hidden"
					onChange={pick}
				/>
			)}
			{onLearnDemo && (
				<input
					ref={demoInput}
					type="file"
					accept={LEARN_DEMO_ACCEPT}
					data-testid="learn-demo-input"
					className="hidden"
					onChange={pickDemo}
				/>
			)}
		</>
	);
}
