/**
 * 发给子 agent、它还没读到的插话。它在下一次请求模型时才读，在那之前转录里没有这条消息；读到之后由转录显示，这里不再列。
 */
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { parseAttachmentBlock } from "../../lib/attachments";
import type { JsonRecord } from "../../state/message-builder";
import { textOfContent } from "../transcript/MessageView";
import { Icon } from "../ui/icons";

export type SubagentSteer = Schemas["SubagentSteer"];

export const subagentSteersKey = (threadId: string, id: string) =>
	["thread", threadId, "subagent-steers", id] as const;

/** 从发出的插话里去掉转录中已有的；正文相同的几条按条数抵消，剩下的是后发的。 */
export function unreadSteers(
	steers: readonly SubagentSteer[],
	messages: readonly JsonRecord[],
): SubagentSteer[] {
	const read = new Map<string, number>();
	for (const m of messages) {
		if (m.role !== "user") continue;
		const text = textOfContent(m.content).trim();
		read.set(text, (read.get(text) ?? 0) + 1);
	}
	return steers.filter((s) => {
		const text = s.message.trim();
		const n = read.get(text) ?? 0;
		if (n === 0) return true;
		read.set(text, n - 1);
		return false;
	});
}

export function SubagentSteers({
	threadId,
	id,
	running,
	messages,
}: {
	threadId: string;
	id: string;
	running: boolean;
	messages: readonly JsonRecord[];
}): ReactNode {
	const { t } = useTranslation();
	const steers = useQuery({
		queryKey: subagentSteersKey(threadId, id),
		enabled: running,
		refetchInterval: 3000,
		queryFn: async () =>
			(
				await unwrap(
					api.GET("/api/v1/threads/{id}/subagents/{subagentId}/steers", {
						params: { path: { id: threadId, subagentId: id } },
					}),
				)
			).steers,
	});
	const unread = useMemo(
		() => (running ? unreadSteers(steers.data ?? [], messages) : []),
		[running, steers.data, messages],
	);
	if (unread.length === 0) return null;
	return (
		<ul
			data-testid="subagent-steers"
			aria-label={t("subagent.unread")}
			className="flex max-h-40 flex-col gap-1.5 overflow-y-auto px-5 py-2 text-xs"
		>
			{unread.map((s) => {
				const { text, attachments } = parseAttachmentBlock(s.message);
				const files = Math.max(attachments.length, s.images);
				return (
					<li key={s.key} className="min-w-0">
						<div className="flex min-w-0 items-center gap-2">
							<span className="shrink-0 text-muted">
								{t("subagent.unread")}
							</span>
							<span className="min-w-0 flex-1 truncate text-fg" title={text}>
								{text}
							</span>
							{files > 0 && (
								<span className="inline-flex shrink-0 items-center gap-1 text-muted tabular-nums">
									<Icon name="attach" size={12} aria-hidden />
									{t("subagent.unreadFiles", { count: files })}
								</span>
							)}
						</div>
						{s.redacted && (
							<p className="mt-0.5 text-warn">{t("subagent.unreadRedacted")}</p>
						)}
					</li>
				);
			})}
		</ul>
	);
}
