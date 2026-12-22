/** Core 的 `@` 提及候选（`get_mention_candidates`）：输入框的提及菜单与快速打开共用同一份查询与缓存。 */
import { queryOptions } from "@tanstack/react-query";
import type { CoreMentionCategory } from "../lib/mentions";
import { realtime } from "../realtime/socket";

/**
 * `token` 是 `@` 到光标的原文；`lock` 请 Core 锁定到一个类别。
 * 旧版 Core 忽略 `lock`，调用方仍要按候选的 `group` 兜底过滤。
 */
export function mentionCandidatesQuery(
	threadId: string,
	token: string,
	lock?: CoreMentionCategory,
) {
	return queryOptions({
		queryKey: ["rpc", threadId, "mention-candidates", token, lock],
		retry: false,
		staleTime: 10_000,
		queryFn: () =>
			realtime.cmd(threadId, {
				type: "get_mention_candidates",
				token,
				...(lock ? { lock } : {}),
			}),
	});
}
