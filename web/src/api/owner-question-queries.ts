/**
 * 待答的提问卡：Space 协调者用 `ask_owner` 挂出、在等主人回答的问题（全部 Space 一份清单，按需筛选）。
 * 变化经 WS `owner_questions.changed` 推送，`useRealtimeOwnerQuestionsSync` 据此让清单失效，所以一处结卡，所有打开的页面
 * 都会撤掉；WS 每次重新连上时失效一次。回答与忽略都带卡片 id，每张卡只结一次，晚到的提交得到 409。
 */

import {
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { describeError } from "../components/ui/primitives";
import { commandKey, type RealtimeClient, realtime } from "../realtime/socket";
import {
	askSentOf,
	dropAskDraft,
	markAskSent,
	settleAskDraft,
} from "../state/ask-drafts";
import { showToast } from "../state/toasts";
import { ApiError, api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type OwnerQuestion = Schemas["OwnerQuestion"];

const KEY = ["owner-questions"] as const;
const NONE: readonly OwnerQuestion[] = [];

/** 清单查询本身：要显示加载中、读取失败与重试的地方用。 */
export function useOwnerQuestionsQuery() {
	return useQuery({
		queryKey: KEY,
		staleTime: 30_000,
		queryFn: () => unwrap(api.GET("/api/v1/owner-questions")),
	});
}

/** 全部待答的提问，先问的在前。 */
export function useOwnerQuestions(): readonly OwnerQuestion[] {
	return useOwnerQuestionsQuery().data?.questions ?? NONE;
}

/** 清单取到过没有；没取到时不能断定某张卡已经结掉。 */
export function useOwnerQuestionsLoaded(): boolean {
	return useOwnerQuestionsQuery().isSuccess;
}

const SETTLE = ["settle-owner-question"] as const;

/** 正在提交的卡片 id：可能先从清单里消失、应答后到。 */
export function useSettlingOwnerQuestions(): readonly unknown[] {
	return useMutationState({
		filters: { mutationKey: SETTLE, status: "pending" },
		select: (m) => m.options.mutationKey?.[1],
	});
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

/**
 * 结掉一张卡。失败（含别处已经结掉）时弹出原因；不论成败都重取清单。服务端每张卡只收一次，`key` 只在本页用来认出
 * 交上去的是草稿的哪一份。
 */
export function useSettleOwnerQuestion(q: OwnerQuestion) {
	const qc = useQueryClient();
	const { t } = useTranslation();
	return useMutation({
		mutationKey: [...SETTLE, q.id],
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
		onMutate: (reply) => {
			const again = askSentOf(q.threadId, q.id) !== undefined;
			const key = commandKey();
			if (reply !== "dismiss") markAskSent(q.threadId, q.id, { key });
			return { key, again };
		},
		// 应答可能在卡片被收起之后才到，所以写在这里而不是 `mutate` 的回调里
		onSuccess: (_, reply, { key }) =>
			reply === "dismiss"
				? dropAskDraft(q.threadId, q.id)
				: settleAskDraft(q.threadId, q.id, key),
		onError: (e, reply, sent) => {
			// 第一次提交就被拒：确定没有收下。没等到应答的、重试才被拒的，可能已经收下
			if (
				reply !== "dismiss" &&
				!sent?.again &&
				e instanceof ApiError &&
				e.status < 500
			)
				markAskSent(q.threadId, q.id, undefined);
			showToast({ text: describeError(e, t), tone: "err" });
		},
		onSettled: () => qc.invalidateQueries({ queryKey: KEY }),
	});
}
