/**
 * 发给子 agent、它还没读到的插话。它在下一次请求模型时才读，在那之前转录里没有这条消息；读到之后由转录显示，这里不再列。
 * 没读到就结束了的留在这里，由主人放回主对话的输入框或丢弃。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { parseAttachmentBlock } from "../../lib/attachments";
import type { JsonRecord } from "../../state/message-builder";
import { showToast } from "../../state/toasts";
import { textOfContent } from "../transcript/MessageView";
import { Icon } from "../ui/icons";
import { describeError } from "../ui/primitives";

export type SubagentSteer = Schemas["SubagentSteer"];

export interface SteersContext {
	/** 正在运行、已经结束，或 agent 不在线（冻结的 orb 恢复后子 agent 可能接着跑）。 */
	phase: "running" | "ended" | "offline";
	/** 这个 id 的子 agent 读到过的全部消息，含较早的同名运行。 */
	messages: readonly JsonRecord[];
}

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

const ACTION =
	"inline-flex min-h-6 items-center rounded-md px-1.5 font-medium text-muted text-xs hover:bg-hover hover:text-fg disabled:opacity-50 max-md:min-h-9 max-md:px-2.5";

export function SubagentSteers({
	threadId,
	id,
	steers: ctx,
}: {
	threadId: string;
	id: string;
	steers: SteersContext | null;
}): ReactNode {
	const { t } = useTranslation();
	const client = useQueryClient();
	const [closing, setClosing] = useState<string | null>(null);
	const queryKey = subagentSteersKey(threadId, id);
	const steers = useQuery({
		queryKey,
		enabled: ctx !== null,
		refetchInterval: ctx?.phase === "running" ? 3000 : false,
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
		() => (ctx ? unreadSteers(steers.data ?? [], ctx.messages) : []),
		[ctx, steers.data],
	);
	const close = async (key: string, restore: boolean) => {
		setClosing(key);
		try {
			await unwrap(
				api.DELETE("/api/v1/threads/{id}/subagents/{subagentId}/steers/{key}", {
					params: {
						path: { id: threadId, subagentId: id, key },
						query: { restore },
					},
				}),
			);
			if (restore) showToast({ text: t("subagent.steerRestored") });
		} catch (e) {
			showToast({ tone: "err", text: describeError(e, t) });
		} finally {
			setClosing(null);
			void client.invalidateQueries({ queryKey });
		}
	};
	if (!ctx || unread.length === 0) return null;
	const ended = ctx.phase === "ended";
	return (
		<ul
			data-testid="subagent-steers"
			aria-label={t(ended ? "subagent.notRead" : "subagent.unread")}
			className="flex max-h-40 flex-col gap-1.5 overflow-y-auto px-5 py-2 text-xs"
		>
			{unread.map((s) => {
				const { text, attachments } = parseAttachmentBlock(s.message);
				const files = Math.max(attachments.length, s.images);
				// 命令与模板展开之后才进转录，对不上原文：只能说没有找到
				const label = !ended
					? t("subagent.unread")
					: text.startsWith("/")
						? t("subagent.notFound")
						: t("subagent.notRead");
				return (
					<li key={s.key} className="min-w-0">
						<div className="flex min-w-0 items-center gap-2">
							<span className="shrink-0 text-muted">{label}</span>
							<span className="min-w-0 flex-1 truncate text-fg" title={text}>
								{text}
							</span>
							{files > 0 && (
								<span className="inline-flex shrink-0 items-center gap-1 text-muted tabular-nums">
									<Icon name="attach" size={12} aria-hidden />
									{t("subagent.unreadFiles", { count: files })}
								</span>
							)}
							{ended && (
								<span className="flex shrink-0 items-center gap-0.5">
									<button
										type="button"
										className={ACTION}
										disabled={closing !== null}
										onClick={() => void close(s.key, true)}
									>
										{t("subagent.steerRestore")}
									</button>
									<button
										type="button"
										className={ACTION}
										disabled={closing !== null}
										onClick={() => void close(s.key, false)}
									>
										{t("subagent.steerDiscard")}
									</button>
								</span>
							)}
						</div>
						{s.redacted && (
							<p className="mt-0.5 text-warn">
								{t(
									ended
										? "subagent.notReadRedacted"
										: "subagent.unreadRedacted",
								)}
							</p>
						)}
					</li>
				);
			})}
		</ul>
	);
}
