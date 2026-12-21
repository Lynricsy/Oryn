import { createStore } from "zustand/vanilla";
import type { Schemas } from "../api/client";

type UiOpen = Schemas["WsServerUiOpen"];

interface UiOpenState {
	pending: UiOpen | null;
	onUiOpen(event: UiOpen): void;
	/** 只有领取成功的消费者才能执行打开操作，旧回调不能清掉新请求。 */
	consume(id: string): UiOpen | null;
	reset(): void;
}

/** 只在内存中保留最新请求；自动重连保留去重记录，主动关闭时清空。 */
export const uiOpenStore = createStore<UiOpenState>((set, get) => {
	const seen = new Set<string>();
	return {
		pending: null,
		onUiOpen(event) {
			if (seen.has(event.id)) return;
			seen.add(event.id);
			if (seen.size > 128) {
				const oldest = seen.values().next().value;
				if (oldest !== undefined) seen.delete(oldest);
			}
			set({ pending: event });
		},
		consume(id) {
			const { pending } = get();
			if (pending?.id !== id) return null;
			set({ pending: null });
			return pending;
		},
		reset() {
			seen.clear();
			if (get().pending) set({ pending: null });
		},
	};
});
