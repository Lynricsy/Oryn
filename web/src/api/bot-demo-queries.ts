/**
 * 演示模式（M47）的 REST：`POST bots/{id}/computer/demo/start` 代主人接管这个 Bot 的屏并开始录制；
 * `POST bots/{id}/computer/demo/stop {discard?}` 结束录制、交还控制，视频存进该 Bot 主线的文件库（`discard` 时丢弃）。
 * 录制中的状态不在这里：随 orb 推送的 `control.demo` 走（见 `lib/demo-recording.ts`）。
 */
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { libraryQk } from "./library-queries";
import { qk } from "./queries";

export function useStartBotDemo(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/bots/{id}/computer/demo/start", {
					params: { path: { id: botId } },
				}),
			),
		// 电脑可能刚被唤醒、屏刚被拉起，控制与录制状态都变了：orb 列表兜底刷新（推送之外）
		onSettled: () => void qc.invalidateQueries({ queryKey: qk.orbs }),
	});
}

export function useStopBotDemo(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (discard: boolean) =>
			unwrap(
				api.POST("/api/v1/bots/{id}/computer/demo/stop", {
					params: { path: { id: botId } },
					body: { discard },
				}),
			),
		onSuccess: (res) => {
			if (res.fileId) void qc.invalidateQueries({ queryKey: libraryQk.all });
		},
		// 录制状态与控制都变了（推送之外的兜底）
		onSettled: () => void qc.invalidateQueries({ queryKey: qk.orbs }),
	});
}
