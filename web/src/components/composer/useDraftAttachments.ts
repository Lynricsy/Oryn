import { useEffect, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { encodeSyncState } from "../../lib/composer-sync-state";
import { keepInlineImages } from "../../lib/inline-image-cache";
import {
	type ComposerRestoreOp,
	getComposerDraft,
	patchComposerDraft,
	takeComposerRestores,
	useComposerPendingRestores,
} from "../../state/composer-drafts";
import {
	ensureComposerSync,
	referencedElsewhere,
} from "../../state/composer-sync";
import { showToast } from "../../state/toasts";
import {
	confirmAttachment,
	type WithheldDetail,
	withdrawMarks,
	withheldDetail,
} from "../../state/withheld";
import { describeError } from "../ui/primitives";
import {
	type AddedAttachment,
	syncedAttachments,
	useAttachments,
} from "./attachments-core";

/** 主人处理不可发送的图片。 */
export interface WithheldReview {
	/** 这份图片眼下的情况；确认框打开时取一次，确认只对取到的这份生效 */
	detail: (key: string) => WithheldDetail | undefined;
	/** 确认发送；返回 false 表示之后又有打码，没有生效，要重新看 */
	confirm: (seen: WithheldDetail) => Promise<boolean>;
	/** 放弃一次没画完的打码 */
	abandon: (seen: WithheldDetail, mark: string) => Promise<void>;
}

/** draftId 是首页或线程的草稿键，上传只有在线程已存在时才带 threadId。 */
export function useDraftAttachments(
	draftId: string,
	options: {
		threadId?: string;
		library: boolean;
		onAdd: (added: AddedAttachment[]) => void;
	},
) {
	const { t } = useTranslation();
	const att = useAttachments({
		...options,
		withheldScope: draftId,
		onItemsChange: (items) => {
			const next = syncedAttachments(items);
			const cur = getComposerDraft(draftId).attachments;
			const same =
				next.length === cur.length &&
				next.every((a, i) => a.image === cur[i]?.image) &&
				encodeSyncState([], next) === encodeSyncState([], cur);
			if (same) return;
			keepInlineImages(draftId, next, (k) => referencedElsewhere(draftId, k));
			patchComposerDraft(draftId, { attachments: next });
		},
	});
	const { items } = att;
	/** 附件条上处理不可发送的图片。没存上时说明原因，附件仍不可发送。 */
	const review = useMemo((): WithheldReview => {
		const failed = (e: unknown) => {
			showToast({
				tone: "err",
				text: t("attachments.restoreFailed", { error: describeError(e, t) }),
			});
		};
		return {
			detail: (key) => {
				const item = items.find((i) => i.key === key);
				return item && withheldDetail(draftId, item);
			},
			confirm: async (seen) => {
				try {
					return await confirmAttachment(draftId, seen);
				} catch (e) {
					failed(e);
					return true;
				}
			},
			abandon: (seen, mark) =>
				withdrawMarks(draftId, seen.refs, [mark]).catch(failed),
		};
	}, [items, draftId, t]);
	return { ...att, review };
}

/** 排在 editorText 之后，保证回退带回的附件占位插进新正文。 */
export function useDraftSync(
	draftId: string,
	applyRestore: (op: ComposerRestoreOp) => void,
) {
	const pending = useComposerPendingRestores(draftId);
	useEffect(() => {
		ensureComposerSync(draftId);
		// 没挂着的时候草稿可能换过：附件条对齐到现在这份
		applyRestore({
			kind: "sync",
			items: getComposerDraft(draftId).attachments,
		});
	}, [draftId, applyRestore]);
	useEffect(() => {
		if (pending.length === 0) return;
		for (const op of takeComposerRestores(draftId)) applyRestore(op);
	}, [pending, draftId, applyRestore]);
}
