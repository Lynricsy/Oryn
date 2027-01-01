/** 提问卡图片的灯箱，挂在 App 根上（见 `state/viewing-pictures.ts`）；同时只有一个。 */
import { lazy, type ReactNode, Suspense, useEffect } from "react";
import { useLocation } from "react-router";
import { useStore } from "zustand";
import { ConversationThreadContext } from "../../lib/conversation-thread";
import { closePictures, picturesStore } from "../../state/viewing-pictures";

const ImageViewer = lazy(() =>
	import("./ImageViewer").then((m) => ({ default: m.ImageViewer })),
);

export function PictureViewerHost(): ReactNode {
	const session = useStore(picturesStore, (s) => s.session);
	const { pathname } = useLocation();
	// 换了页面：图属于刚离开的那一页
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在离开这个地址时收掉
	useEffect(() => closePictures, [pathname]);
	return session ? (
		<Suspense fallback={null}>
			<ConversationThreadContext value={session.threadId}>
				<ImageViewer
					images={session.images}
					initialIndex={session.index}
					onClose={closePictures}
				/>
			</ConversationThreadContext>
		</Suspense>
	) : null;
}
