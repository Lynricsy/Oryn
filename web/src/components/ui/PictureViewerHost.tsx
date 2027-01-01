/** 提问卡图片的灯箱，挂在 App 根上（见 `state/viewing-pictures.ts`）；同时只有一个。 */
import { type ReactNode, useEffect } from "react";
import { useLocation } from "react-router";
import { useStore } from "zustand";
import { ConversationThreadContext } from "../../lib/conversation-thread";
import { closePictures, picturesStore } from "../../state/viewing-pictures";
import { ImageViewer } from "./ImageViewer";

export function PictureViewerHost(): ReactNode {
	const session = useStore(picturesStore, (s) => s.session);
	const { pathname } = useLocation();
	// 换了页面：图属于刚离开的那一页
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在离开这个地址时收掉
	useEffect(() => closePictures, [pathname]);
	return session ? (
		<ConversationThreadContext value={session.threadId}>
			<ImageViewer
				images={session.images}
				initialIndex={session.index}
				onClose={closePictures}
			/>
		</ConversationThreadContext>
	) : null;
}
