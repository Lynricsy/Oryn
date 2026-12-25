/**
 * Bot 与 Space 对话里只随消息内联、不上传的图片：刷新页面后还要能发，图片数据按草稿存在本标签页的 sessionStorage。
 * 存不下（超出浏览器限额）就不存，刷新后提示重新添加。
 */
import type { SyncedAttachment } from "./composer-sync-state";
import type { PreparedImage } from "./images";

const PREFIX = "oryn.inlineImages:";

type Kept = [key: string, image: PreparedImage][];

const kept = (draftId: string) =>
	JSON.parse(sessionStorage.getItem(PREFIX + draftId) ?? "[]") as Kept;

/** `referenced`：不在输入框里、仍可能放回来的（正在发送、冲突副本），数据留着。 */
export function keepInlineImages(
	draftId: string,
	attachments: readonly SyncedAttachment[],
	referenced: (key: string) => boolean,
): void {
	const current: Kept = attachments.flatMap((a) =>
		a.local && a.image ? [[a.key, a.image]] : [],
	);
	const key = PREFIX + draftId;
	try {
		const images = [
			...current,
			...kept(draftId).filter(
				([k]) => referenced(k) && !current.some(([c]) => c === k),
			),
		];
		sessionStorage.removeItem(key);
		if (images.length > 0) sessionStorage.setItem(key, JSON.stringify(images));
	} catch {
		// 存储不可用或存满
	}
}

export function keptInlineImage(
	draftId: string,
	itemKey: string,
): PreparedImage | undefined {
	try {
		return kept(draftId).find(([key]) => key === itemKey)?.[1];
	} catch {
		return undefined;
	}
}

/** 会话结束时调用。 */
export function clearInlineImages(): void {
	try {
		for (const k of Object.keys(sessionStorage))
			if (k.startsWith(PREFIX)) sessionStorage.removeItem(k);
	} catch {
		// 存储不可用：本来也没存进去
	}
}
