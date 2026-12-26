/**
 * 标注输入框以外的一张图（T28）：已经发出、或不在待发内容里，只能裁剪、画箭头和编号，不能打码。副本先登记来源、再放进打开时那条对话的草稿，和「当前正在看哪条」无关。登记在这里就做完，
 * 不等那条对话的输入区挂上：人可能已经切走。放不回去时（对话已归档或删除、断网）标注留着，可以另存、复制。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import { ApiError } from "../../api/client";
import { originOfChatImage } from "../../lib/chat-image-origin";
import type { AnnotateSession } from "../../state/annotating";
import { enqueueComposerFiles } from "../../state/composer-drafts";
import { useQueuedFate } from "../../state/queued-image";
import { indexStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { recordDerivation, setRegisteredKey } from "../../state/withheld";
import { newAttachmentKey } from "./attachments-core";
import { ImageAnnotator } from "./ImageAnnotator";

export function AnnotateChatImage({
	session,
}: {
	session: AnnotateSession;
}): ReactNode {
	const { t } = useTranslation();
	const { threadId, image, queued, settle } = session;
	const { pathname } = useLocation();
	// Bot 主线与 Space 对话的地址里没有线程 id：还停在打开标注器的那一页就算在这条对话里
	const [page] = useState(pathname);
	const here = pathname === page || pathname.includes(threadId);
	const live = useRef({ here });
	live.current = { here };
	// 离开这条对话：画过的已经由 `LeaveGuard` 问过、主人选了放弃；正在存的照常存进原来那条
	useEffect(() => {
		if (!here) settle(false);
	}, [here, settle]);

	const fate = useQueuedFate(threadId, queued);

	const finish = async (file: File): Promise<undefined> => {
		const origin = await originOfChatImage(image.src, image.origin);
		const key = newAttachmentKey();
		const child = { key, name: file.name };
		try {
			await recordDerivation(threadId, child, origin);
		} catch (e) {
			if (e instanceof Error && e.cause instanceof ApiError)
				if (e.cause.status === 404)
					throw new Error(t("imageAnnotator.threadGone"));
			throw e;
		}
		if (indexStore.getState().threads[threadId]?.archivedAt)
			throw new Error(t("imageAnnotator.threadArchived"));
		setRegisteredKey(file, key);
		enqueueComposerFiles(threadId, [file]);
		if (live.current.here) uiStore.getState().setThreadTab("agent");
		showToast({
			text: live.current.here
				? t("imageAnnotator.added")
				: t("imageAnnotator.addedElsewhere", {
						title: indexStore.getState().threads[threadId]?.title ?? "",
					}),
		});
		settle(true);
		return undefined;
	};

	return (
		<ImageAnnotator
			src={image.src}
			name={image.filename || image.caption || image.alt || "image"}
			origin="chat"
			notice={
				fate && fate !== "queued" ? t(`imageAnnotator.fate.${fate}`) : undefined
			}
			exportable
			onCancel={() => settle(false)}
			onDone={finish}
		/>
	);
}
