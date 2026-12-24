/**
 * 标注聊天里的一张图（T28）：副本先登记来源、再放进打开时那条对话的草稿，和「当前正在看哪条」无关。登记在这里就做完，
 * 不等那条对话的输入区挂上：人可能已经切走，而原图要立刻拦住。放不回去时（对话已归档或删除、断网）标注留着，可以另存、复制。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import { ApiError } from "../../api/client";
import { knownFileId, originOfChatImage } from "../../lib/chat-image-origin";
import type { AnnotateSession } from "../../state/annotating";
import { enqueueComposerFiles } from "../../state/composer-drafts";
import { useQueuedFate } from "../../state/queued-image";
import { indexStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { setRegisteredKey } from "../../state/withheld";
import { newAttachmentKey, registerCopy } from "./attachments-core";
import { ImageAnnotator } from "./ImageAnnotator";

export function AnnotateChatImage({
	session,
}: {
	session: AnnotateSession;
}): ReactNode {
	const { t } = useTranslation();
	const { threadId, image, queued, settle } = session;
	const { pathname } = useLocation();
	const here = pathname.includes(threadId);
	const live = useRef({ here });
	live.current = { here };
	// 离开这条对话：画过的已经由 `LeaveGuard` 问过、主人选了放弃；正在存的照常存进原来那条
	useEffect(() => {
		if (!here) settle(false);
	}, [here, settle]);

	const fate = useQueuedFate(threadId, queued);
	/** 点了完成：登记之后那条会被控制面撤回、去图重排，它的结局由输入框上方的撤回结果说明 */
	const [finished, setFinished] = useState(false);

	const finish = async (file: File, redacted: boolean): Promise<undefined> => {
		const origin = await originOfChatImage(image.src, image.origin, redacted);
		const key = newAttachmentKey();
		const child = { key, name: file.name };
		let wanted: boolean;
		try {
			wanted = await registerCopy(threadId, child, origin);
		} catch (e) {
			if (e instanceof Error && e.cause instanceof ApiError)
				if (e.cause.status === 404)
					throw new Error(t("imageAnnotator.threadGone"));
			throw e;
		}
		if (!wanted) return settle(false) as undefined;
		if (indexStore.getState().threads[threadId]?.archivedAt)
			throw new Error(t("imageAnnotator.threadArchived"));
		setRegisteredKey(file, key);
		enqueueComposerFiles(threadId, [file]);
		if (live.current.here) uiStore.getState().setThreadTab("agent");
		const added = live.current.here
			? t("imageAnnotator.added")
			: t("imageAnnotator.addedElsewhere", {
					title: indexStore.getState().threads[threadId]?.title ?? "",
				});
		const after =
			redacted && (fate === "delivered" || fate === "unknown")
				? t(`imageAnnotator.fateDone.${fate}`)
				: "";
		showToast({
			text: after ? `${added}${after}` : added,
			tone: after ? "err" : undefined,
		});
		settle(true);
		return undefined;
	};

	const onDone = async (file: File, redacted: boolean): Promise<undefined> => {
		setFinished(true);
		try {
			return await finish(file, redacted);
		} catch (e) {
			setFinished(false);
			throw e;
		}
	};

	return (
		<ImageAnnotator
			src={image.src}
			name={image.filename || image.caption || image.alt || "image"}
			origin={knownFileId(image.src, image.origin) ? "chat" : "chatUnknown"}
			notice={
				fate && fate !== "queued" && !finished
					? t(`imageAnnotator.fate.${fate}`)
					: undefined
			}
			exportable
			onCancel={() => settle(false)}
			onDone={onDone}
		/>
	);
}
