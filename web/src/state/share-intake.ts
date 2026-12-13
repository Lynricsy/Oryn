/**
 * 分享进来、等主人选落点的内容（M52 计划 2.2）：AppShell 收到壳的新形状分享后存这里，落点选择页（`IntakePicker`）读它，
 * 预填或放弃之后清空并 `discard()`。旧壳（bridge < 15）的分享不进这里，直接交给首屏输入框（见 AppShell）。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { IntakeSource } from "../lib/intake";

export interface ShareIntakeState {
	pending: IntakeSource | null;
	/** 只保留最新一次分享（与壳一致）：被顶替的那次（id 不同）随即放弃，壳删掉它的暂存。 */
	set(s: IntakeSource): void;
	/** 清空（不 discard：调用方在预填或放弃之后自己调）。 */
	clear(): void;
}

export const shareIntakeStore = createStore<ShareIntakeState>((set, get) => ({
	pending: null,
	set: (pending) => {
		const prev = get().pending;
		if (prev && prev.id !== pending.id) prev.discard();
		set({ pending });
	},
	clear: () => set({ pending: null }),
}));

export function useShareIntake<T>(selector: (s: ShareIntakeState) => T): T {
	return useStore(shareIntakeStore, selector);
}
