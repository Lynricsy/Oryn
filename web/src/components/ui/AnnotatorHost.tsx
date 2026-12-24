/** 聊天图片标注器的宿主，挂在 App 根上（见 `state/annotating.ts`）；同时只有一个。 */
import { lazy, type ReactNode, Suspense } from "react";
import { useStore } from "zustand";
import { annotatingStore } from "../../state/annotating";

// 标注器只在点「标注副本」时才需要：按需加载，不进首包
const AnnotateChatImage = lazy(() =>
	import("../composer/AnnotateChatImage").then((m) => ({
		default: m.AnnotateChatImage,
	})),
);

export function AnnotatorHost(): ReactNode {
	const session = useStore(annotatingStore, (s) => s.session);
	return session ? (
		<Suspense fallback={null}>
			<AnnotateChatImage session={session} />
		</Suspense>
	) : null;
}
