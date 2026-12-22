/**
 * 待答的提问卡：Space 协调者用 `ask_owner` 挂出、在等主人回答的问题（全部 Space 一份清单，按需筛选）。
 * 变化经 WS `owner_questions.changed` 推送，`useRealtimeOwnerQuestionsSync` 据此让清单失效，所以一处结卡，所有打开的页面
 * 都会撤掉；WS 每次重新连上时失效一次。回答与忽略都带卡片 id，每张卡只结一次，晚到的提交得到 409。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { describeError } from "../components/ui/primitives";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { showToast } from "../state/toasts";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type OwnerQuestion = Schemas["OwnerQuestion"];

const KEY = ["owner-questions"] as const;
const NONE: readonly OwnerQuestion[] = [];

/** 全部待答的提问，先问的在前。 */
export function useOwnerQuestions(): readonly OwnerQuestion[] {
	const q = useQuery({
		queryKey: KEY,
		staleTime: 30_000,
		queryFn: () => unwrap(api.GET("/api/v1/owner-questions")),
	});
	return q.data?.questions ?? NONE;
}

/** 在调 `realtime.connect()` 的应用壳里调用一次。 */
export function useRealtimeOwnerQuestionsSync(
	client: Pick<RealtimeClient, "onOwnerQuestionsChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onOwnerQuestionsChanged(() =>
				invalidateRealtime(qc, client, { queryKey: KEY }),
			),
		[client, qc],
	);
}

/** 主人的处理：回答（选中项的下标与文字，至少一个）或忽略。 */
export type OwnerQuestionReply =
	| { selected: number[]; text: string }
	| "dismiss";

/** 结掉一张卡。失败（含别处已经结掉）时弹出原因；不论成败都重取清单。 */
export function useSettleOwnerQuestion(q: OwnerQuestion) {
	const qc = useQueryClient();
	const { t } = useTranslation();
	return useMutation({
		mutationFn: async (reply: OwnerQuestionReply) => {
			const params = { path: { id: q.id } };
			await unwrap(
				reply === "dismiss"
					? api.POST("/api/v1/owner-questions/{id}/dismiss", {
							params,
							body: { threadId: q.threadId },
						})
					: api.POST("/api/v1/owner-questions/{id}/answer", {
							params,
							body: { threadId: q.threadId, ...reply },
						}),
			);
		},
		onError: (e) => showToast({ text: describeError(e, t), tone: "err" }),
		onSettled: () => qc.invalidateQueries({ queryKey: KEY }),
	});
}
