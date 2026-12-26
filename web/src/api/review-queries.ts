/** 「做完换人查」的 REST。线程摘要里的 `review` 随线程索引推送；每一步的明细按它变没变重读。 */
import { useQuery } from "@tanstack/react-query";
import type { Review, ReviewDetail } from "../lib/review";
import { useThread } from "../state/stores";
import { api, type Schemas, unwrap } from "./client";

export type ReviewAction = Schemas["ThreadReviewActionRequest"];

const NONE: ReviewDetail = { steps: [] };

/** 线程的审查与每一步。明细没到时先用上一份，`detail.review` 与 `detail.steps` 总是同一时刻的。 */
export function useReview(threadId: string): {
	review: Review | undefined;
	detail: ReviewDetail;
} {
	const review = useThread(threadId, (s) => s.thread?.review);
	const query = useQuery({
		queryKey: [
			"thread-review",
			threadId,
			review?.state,
			review?.changedAt,
			review?.enabled,
			review?.role ?? review?.model,
		],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/review", {
					params: { path: { id: threadId } },
				}),
			),
		enabled: review !== undefined && review.state !== "idle",
		staleTime: Number.POSITIVE_INFINITY,
		placeholderData: (old, last) =>
			last?.queryKey[1] === threadId ? old : undefined,
	});
	return { review, detail: (review && query.data) ?? NONE };
}

/** 线程做过的全部检查，新的在前：退回去的话只带检查 id，意见从这里取。 */
export function useThreadChecks(threadId: string, enabled: boolean) {
	const changedAt = useThread(threadId, (s) => s.thread?.review?.changedAt);
	const query = useQuery({
		queryKey: ["thread-checks", threadId, changedAt],
		queryFn: async () =>
			(
				await unwrap(
					api.GET("/api/v1/threads/{id}/checks", {
						params: { path: { id: threadId } },
					}),
				)
			).checks,
		enabled,
		staleTime: Number.POSITIVE_INFINITY,
		placeholderData: (old, last) =>
			last?.queryKey[1] === threadId ? old : undefined,
	});
	// 取不到时给空列表：退回去的话照原文显示
	return query.data ?? (query.isError ? NO_CHECKS : undefined);
}

const NO_CHECKS: readonly Schemas["ThreadCheck"][] = [];

export const actOnReview = (threadId: string, body: ReviewAction) =>
	unwrap(
		api.POST("/api/v1/threads/{id}/review/action", {
			params: { path: { id: threadId } },
			body,
		}),
	);

export const putReview = (
	threadId: string,
	body: Schemas["ThreadReviewSettings"],
) =>
	unwrap(
		api.PUT("/api/v1/threads/{id}/review", {
			params: { path: { id: threadId } },
			body,
		}),
	);
