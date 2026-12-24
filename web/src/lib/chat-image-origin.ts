/**
 * 聊天里的图片是哪个附件（T28）。消息里的内联图片只有字节，没有附件 id；标注、引用它时要登记来源，打码才拦得住原图。
 * 本机按消息里的附件配对，配不上的把候选与图片内容的 sha256 交给服务端认（`internal/threads/lineage_content.go`）。
 */
import i18n from "../i18n";
import type { ImageOrigin } from "../state/withheld";
import { fileIdOfSrc } from "./attachments";
import { readImageBlob } from "./image-blob";
import { sha256Hex } from "./sha256";

export interface ChatImageOrigin {
	/** 认定的附件或文件库文件 id */
	id?: string;
	/** 分不清时，同一条消息里可能是它的附件 */
	near?: readonly string[];
}

/**
 * 一条消息里第 `index` 张内联图片（共 `images` 张）是哪个附件。发送时图片既上传为线程附件、又按条目顺序附一份内联副本，所以两边
 * 个数相等时按顺序对应；不等（有的图超了内联预算、只作为文件发送）时分不清，都算候选。助手对话的图片内联后不上传，文件库文件恰是
 * 没有内联的那些，只能算候选。
 */
export function chatImageOrigin(
	attachments: readonly {
		id?: string | null;
		fileId?: string;
		mime?: string;
	}[],
	images: number,
	index: number,
): ChatImageOrigin {
	const files = attachments.filter((a) => a.mime?.startsWith("image/"));
	const id = files[index]?.id;
	if (files.length === images && id?.startsWith("att_")) return { id };
	return {
		near: files.flatMap((a) => {
			const ref = a.id ?? a.fileId;
			return ref ? [ref] : [];
		}),
	};
}

const BLOB_SRC = /\/blobs\/([0-9a-f]{64})(?:\?|$)/;

/** 图片字节的 sha256（十六进制）；转录里的图片地址本身就是它。 */
export async function imageSum(src: string | Blob): Promise<string> {
	if (typeof src === "string") {
		const known = BLOB_SRC.exec(src)?.[1];
		if (known) return known;
	}
	const blob = typeof src === "string" ? await readImageBlob(src) : src;
	return sha256Hex(await blob.arrayBuffer());
}

/** 地址或配对已经说明了是哪个附件。 */
export const knownFileId = (
	src: string,
	origin: ChatImageOrigin | undefined,
): string | undefined => fileIdOfSrc(src) ?? origin?.id;

/** 从聊天里的图片做出一份副本时要登记的来源。打码时说不出是哪个附件、又读不到内容，就没法拦住原图：抛出可读的错误，不算完成。 */
export async function originOfChatImage(
	src: string,
	origin: ChatImageOrigin | undefined,
	redacted: boolean,
): Promise<ImageOrigin> {
	const id = knownFileId(src, origin);
	const image = await imageSum(src).catch(() => undefined);
	if (redacted && !id && !image)
		throw new Error(i18n.t("imageAnnotator.sourceUnreadable"));
	return {
		refs: id ? [id] : [],
		redacted,
		...(image ? { image } : {}),
		...(id ? {} : { near: origin?.near ?? [] }),
	};
}
