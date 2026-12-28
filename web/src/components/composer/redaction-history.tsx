/**
 * 发送前打码的边界（T28）：只保证没遮的图不随这一次发送出去。这张图以前发过的话，对话历史里仍有原图，之后的请求和换模型时
 * 还会带上；文件库、环境里的原文件也还在。画之前（标注器里）和完成之后（附件条下面）都写明，查不清的按可能发过说。
 * 助手会给图转码，再选同一张时认不出来：所以这条边界本身固定显示（`imageAnnotator.scope`），查到依据时才另加一句。
 */
import { useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { imageSum } from "../../lib/chat-image-origin";
import { readImageBlob } from "../../lib/image-blob";
import { HOME_COMPOSER } from "../../state/composer-drafts";
import {
	isRedactedCopy,
	useWithheld,
	withheldRefs,
} from "../../state/withheld";
import { type AttachmentItem, fileContentUrl } from "./attachments-core";

type ImageHistory = Schemas["ComposerImageHistory"];

const UNCLEAR: ImageHistory = { history: "maybe", fileKept: false };

async function imageHistory(
	threadId: string,
	refs: readonly string[],
	src: string | Blob | undefined,
): Promise<ImageHistory> {
	const image =
		src === undefined ? undefined : await imageSum(src).catch(() => undefined);
	const query = { ref: [...refs], image, masked: src === undefined };
	const got = await unwrap(
		threadId === HOME_COMPOSER
			? api.GET("/api/v1/composer/home-draft/image-history", {
					params: { query },
				})
			: api.GET("/api/v1/threads/{id}/composer-draft/image-history", {
					params: { path: { id: threadId }, query },
				}),
	);
	// 算不出内容的摘要，字节相同的图发没发过就没查到
	return src !== undefined && !image && got.history === "none"
		? { ...got, history: "maybe" }
		: got;
}

/** 只有内联内容、不知道从哪来的图（放回输入框的、上次没发出去的），没有查到依据时按可能发过说。 */
export const untraceable = (it: AttachmentItem): boolean =>
	!it.attachment &&
	!it.libraryFile &&
	(!it.source || !!it.tried || !!it.untraced);

/**
 * 查这张图以前有没有交给过 agent。`src` 是正要打码的那份的内容；不给时查的是打好码的副本，只看没遮全的版本。
 * 还没查到时为空，查不到（断网）时按可能发过说。
 */
function useImageHistory(
	threadId: string,
	refs: readonly string[],
	src: string | Blob | undefined,
	unclear: boolean,
): ImageHistory | undefined {
	const q = useQuery({
		queryKey: ["image-history", threadId, refs, src === undefined, unclear],
		queryFn: () => imageHistory(threadId, refs, src),
		staleTime: 0,
		gcTime: 0,
	});
	const got = q.isError ? UNCLEAR : q.data;
	return unclear && got?.history === "none"
		? { ...got, history: "maybe" }
		: got;
}

function historyText(t: TFunction, h: ImageHistory): string {
	return [
		h.history === "none" ? "" : t(`imageAnnotator.history.${h.history}`),
		h.fileKept ? t("imageAnnotator.history.fileKept") : "",
	]
		.filter(Boolean)
		.join(t("imageAnnotator.history.sep"));
}

/** 标注器里：要打码的这张图以前发过没有。 */
export function ImageHistoryNote({
	threadId,
	refs,
	src,
	item,
}: {
	threadId: string;
	refs: readonly string[];
	src: string | Blob;
	item: AttachmentItem | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const h = useImageHistory(threadId, refs, src, !!item && untraceable(item));
	const text = h && historyText(t, h);
	if (!text) return null;
	return (
		<p
			role="status"
			data-testid="annotator-history"
			className="rounded-lg bg-warn/10 px-3 py-2 text-fg text-xs"
		>
			{text}
		</p>
	);
}

/** 附件条下面：有打好码的副本时固定写明打码的边界，再逐张说它没遮的原图还在哪里。刷新、换设备后仍然显示。 */
export function RedactedHistoryNotes({
	threadId,
	items,
}: {
	threadId: string;
	items: readonly AttachmentItem[];
}): ReactNode {
	const { t } = useTranslation();
	const record = useWithheld(threadId);
	const copies =
		record.size === 0 ? [] : items.filter((it) => isRedactedCopy(threadId, it));
	if (copies.length === 0) return null;
	return (
		<>
			<p
				data-testid="redacted-scope"
				className="px-5 pt-2 text-warn-ink text-xs"
			>
				{t("imageAnnotator.scope")}
			</p>
			{copies.map((it) => (
				<RedactedNote key={it.key} threadId={threadId} it={it} />
			))}
		</>
	);
}

function RedactedNote({
	threadId,
	it,
}: {
	threadId: string;
	it: AttachmentItem;
}): ReactNode {
	const { t } = useTranslation();
	const h = useImageHistory(
		threadId,
		withheldRefs(it),
		undefined,
		!!it.untraced,
	);
	const text = h && historyText(t, h);
	if (!text) return null;
	return (
		<p
			role="status"
			data-testid="redacted-history"
			className="px-5 pt-2 text-warn-ink text-xs"
		>
			{t("imageAnnotator.history.of", { name: it.name, text })}
		</p>
	);
}

/** 图片条目的内容；不是图片时为空。 */
function contentOf(it: AttachmentItem): string | File | undefined {
	if (it.source) return it.source;
	const file = it.attachment ?? it.libraryFile;
	if (file?.mime.startsWith("image/")) return fileContentUrl(file.id);
	return it.image && `data:${it.image.mimeType};base64,${it.image.data}`;
}

const blobOf = async (src: string | Blob): Promise<Blob> =>
	typeof src === "string" ? readImageBlob(src) : src;

/**
 * 输入框里与 `src` 内容完全相同的别的图：只遮一张时另一张也不能带着原图发出去。大小相同、内容却读不到的无法排除，也算。
 */
export async function sameImages(
	items: readonly AttachmentItem[],
	key: string,
	src: string | Blob,
): Promise<AttachmentItem[]> {
	const others = items.filter((it) => it.key !== key && contentOf(it));
	if (others.length === 0) return [];
	const want = await blobOf(src);
	const bytes = new Uint8Array(await want.arrayBuffer());
	const same = await Promise.all(
		others.map(async (it) => {
			const size =
				it.source?.size ?? it.attachment?.size ?? it.libraryFile?.size;
			if (size !== undefined && size !== want.size) return false;
			try {
				const b = new Uint8Array(
					await (await blobOf(contentOf(it) ?? "")).arrayBuffer(),
				);
				return b.length === bytes.length && b.every((x, i) => x === bytes[i]);
			} catch {
				return true;
			}
		}),
	);
	return others.filter((_, i) => same[i]);
}
