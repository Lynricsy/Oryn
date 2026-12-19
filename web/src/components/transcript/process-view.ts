/**
 * 主线的「查看过程」：原始转录（回合头、草稿、工具卡）代替消息气泡显示。右栏时间线、消息菜单与定位到聊天里没有的
 * 条目时切过去，再在原始转录里定位。
 */
import { uiStore } from "../../state/ui";
import { type RevealTarget, revealWhenReady } from "./reveal";

/** 切到 `threadId` 的过程视图并定位 `target`；等这次切换提交（下一帧）后再找，不在旧的气泡行上定位。 */
export function revealInProcess(
	threadId: string,
	target: RevealTarget,
): Promise<boolean> {
	uiStore.getState().setProcess(threadId);
	return new Promise((resolve) => {
		requestAnimationFrame(() => {
			void revealWhenReady(threadId, target).then(resolve);
		});
	});
}
