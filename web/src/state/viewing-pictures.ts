/**
 * 提问卡里点开的图。灯箱挂在 App 根上（`components/ui/PictureViewerHost.tsx`），不放在卡片里：React 事件会沿组件树冒泡，
 * 放在里面时 Esc、数字键、滑动都会先被卡片和快速作答弹窗当成自己的；卡片在别处答掉后，正看着的图也不会跟着消失。
 */
import { createStore } from "zustand/vanilla";
import type { LightboxImage } from "../components/ui/ImageLightbox";

export interface PictureSession {
	images: readonly LightboxImage[];
	index: number;
	/** 图在哪条对话里：「标注副本」放进它的草稿；不在对话页时没有 */
	threadId: string | undefined;
}

export const picturesStore = createStore<{ session: PictureSession | null }>(
	() => ({ session: null }),
);

export function viewPictures(session: PictureSession): void {
	if (session.images.length > 0) picturesStore.setState({ session });
}

export function closePictures(): void {
	picturesStore.setState({ session: null });
}
