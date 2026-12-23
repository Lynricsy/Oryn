/**
 * 快速提问小窗的会话状态（`pages/QuickPage.tsx`）：当前对话、最近一次活动时间、窗口是否显示、输入条草稿。
 * 放在模块级：小窗页面里的组件可以卸载重挂（形态切换、错误边界重试），这些状态要留着。
 */

import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { holdsOnUnload } from "../lib/leave-page";

export interface QuickState {
	/** 当前对话；null = 停在输入条。 */
	threadId: string | null;
	/** 最近一次唤起、收起或发送的时间（毫秒），空闲重置按它算。 */
	lastActiveAt: number;
	/** 壳报告的窗口是否显示。 */
	shown: boolean;
	/** 输入条里还没发出去的草稿（收起不清空）。 */
	draft: string;
	start(threadId: string): void;
	reset(): void;
	touch(): void;
	setShown(shown: boolean): void;
	setDraft(draft: string): void;
}

export const quickStore = createStore<QuickState>((set) => ({
	threadId: null,
	lastActiveAt: Date.now(),
	shown: false,
	draft: "",
	start: (threadId) => set({ threadId, lastActiveAt: Date.now() }),
	reset: () => set({ threadId: null, lastActiveAt: Date.now() }),
	touch: () => set({ lastActiveAt: Date.now() }),
	setShown: (shown) => set({ shown }),
	setDraft: (draft) => set({ draft }),
}));

// 草稿只在内存里
holdsOnUnload(() => quickStore.getState().draft.trim() !== "");

export function useQuick<T>(selector: (s: QuickState) => T): T {
	return useStore(quickStore, selector);
}
