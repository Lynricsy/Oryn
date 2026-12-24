/**
 * 正在标注的聊天图片（T28）。标注器挂在 App 根上（`components/ui/AnnotatorHost.tsx`），不放在打开它的那一行里：
 * 排队的消息被读走、换了正式 id，转录行重建，画到一半的打码都不能跟着消失。它从头到尾只属于打开时的那条对话 `threadId`，
 * 副本、登记和提示都不看「当前正在看哪条」。
 */
import { createStore } from "zustand/vanilla";
import type { LightboxImage } from "../components/ui/ImageLightbox";
import type { QueuedRef } from "./queued-image";

export interface AnnotateSession {
	threadId: string;
	image: LightboxImage;
	/** 图来自一条排队中的消息 */
	queued?: QueuedRef;
	/** 结束：true 为副本已放进草稿 */
	settle: (done: boolean) => void;
}

export const annotatingStore = createStore<{ session: AnnotateSession | null }>(
	() => ({ session: null }),
);

/** 打开标注器；返回副本有没有放进草稿（取消、离开这条对话都为 false）。 */
export function annotateImage(
	target: Omit<AnnotateSession, "settle">,
): Promise<boolean> {
	return new Promise((resolve) => {
		annotatingStore.getState().session?.settle(false);
		const session: AnnotateSession = {
			...target,
			settle: (done) => {
				if (annotatingStore.getState().session === session)
					annotatingStore.setState({ session: null });
				resolve(done);
			},
		};
		annotatingStore.setState({ session });
	});
}
