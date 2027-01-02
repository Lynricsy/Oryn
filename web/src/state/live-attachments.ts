/**
 * 输入框的附件条。有草稿的输入框（线程、首页）按草稿放在组件外：切走时上传接着走，回来还是同一批，没传上的也还能重试。
 * 刷新页面后文件就不在了，草稿里只留下名字（`syncedAttachments` 的 `local`），由主人重新添加；还在传时先由浏览器询问。
 */
import { createStore, type StoreApi } from "zustand/vanilla";
import type { AttachmentItem } from "../components/composer/attachments-core";
import { holdsOnUnload } from "../lib/leave-page";

export interface LiveAttachments {
	/** 同步可读的当前列表 */
	readonly items: StoreApi<AttachmentItem[]>;
	readonly aborts: Map<string, AbortController>;
	/** 条目传去了助手文件库还是线程附件；换去向时据此重传 */
	library: boolean;
	/** 没有草稿的输入框卸载了：不再上传，也不写回 */
	disposed: boolean;
}

const byDraft = new Map<string, LiveAttachments>();

/** 有附件还没传完。 */
const uploading = (): boolean =>
	[...byDraft.values()].some((l) =>
		l.items
			.getState()
			.some((i) => i.status === "preparing" || i.status === "uploading"),
	);

holdsOnUnload(uploading, "upload");

export function newLiveAttachments(library: boolean): LiveAttachments {
	return {
		items: createStore<AttachmentItem[]>(() => []),
		aborts: new Map(),
		library,
		disposed: false,
	};
}

/** 这份草稿的附件条，没有就新建。 */
export function liveAttachments(
	draftId: string,
	library: boolean,
): LiveAttachments {
	let live = byDraft.get(draftId);
	if (!live) {
		live = newLiveAttachments(library);
		byDraft.set(draftId, live);
	}
	return live;
}

/** 这份草稿此刻的附件。 */
export function draftItems(draftId: string): readonly AttachmentItem[] {
	return byDraft.get(draftId)?.items.getState() ?? [];
}

/** 仅测试用。原地清空：还挂着的输入框继续用同一份。 */
export function resetLiveAttachments(): void {
	for (const l of byDraft.values()) {
		for (const c of l.aborts.values()) c.abort();
		l.aborts.clear();
		l.items.setState([], true);
	}
}
