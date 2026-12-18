import { useEffect } from "react";
import { encodeSyncState } from "../../lib/composer-sync-state";
import {
	type ComposerRestoreOp,
	getComposerDraft,
	patchComposerDraft,
	takeComposerRestores,
	useComposerPendingRestores,
} from "../../state/composer-drafts";
import { ensureComposerSync } from "../../state/composer-sync";
import {
	type AddedAttachment,
	syncedAttachments,
	useAttachments,
} from "./attachments-core";

/** draftId 是首页或线程的草稿键，上传只有在线程已存在时才带 threadId。 */
export function useDraftAttachments(
	draftId: string,
	options: {
		threadId?: string;
		library: boolean;
		onAdd: (added: AddedAttachment[]) => void;
	},
) {
	return useAttachments({
		...options,
		onItemsChange: (items) => {
			const next = syncedAttachments(items);
			const cur = getComposerDraft(draftId).attachments;
			const same =
				next.length === cur.length &&
				next.every((a, i) => a.image === cur[i]?.image) &&
				encodeSyncState([], next) === encodeSyncState([], cur);
			if (!same) patchComposerDraft(draftId, { attachments: next });
		},
	});
}

/** 排在 editorText 之后，保证回退带回的附件占位插进新正文。 */
export function useDraftSync(
	draftId: string,
	applyRestore: (op: ComposerRestoreOp) => void,
) {
	const pending = useComposerPendingRestores(draftId);
	useEffect(() => {
		ensureComposerSync(draftId);
		const items = getComposerDraft(draftId).attachments;
		if (items.length > 0) applyRestore({ kind: "sync", items });
	}, [draftId, applyRestore]);
	useEffect(() => {
		if (pending.length === 0) return;
		for (const op of takeComposerRestores(draftId)) applyRestore(op);
	}, [pending, draftId, applyRestore]);
}
