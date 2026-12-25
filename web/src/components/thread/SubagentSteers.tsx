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
import { describeError, IconButton } from "../ui/primitives";
import { QueueCard, QueueSection } from "./QueueCard";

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
	const [open, setOpen] = useState(true);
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
	// 命令与模板展开之后才进转录，对不上原文：只能说没有找到
	const unsure = (s: SubagentSteer) =>
		parseAttachmentBlock(s.message).text.startsWith("/");
	const heading = t(
		!ended
			? "queue.heading"
			: unread.some(unsure)
				? "subagent.notFound"
				: "subagent.notRead",
	);
	return (
		<QueueSection
			testId="subagent-steers"
			heading={heading}
			count={unread.length}
			accent={!ended}
			open={open}
			onToggle={() => setOpen((v) => !v)}
		>
			<ul
				aria-label={heading}
				className="flex max-h-40 flex-col gap-1 overflow-y-auto"
			>
				{unread.map((s) => {
					const { text, attachments } = parseAttachmentBlock(s.message);
					const files = Math.max(attachments.length, s.images);
					const label = !ended
						? t("subagent.unread")
						: unsure(s)
							? t("subagent.notFound")
							: t("subagent.notRead");
					return (
						<QueueCard key={s.key} steer={!ended}>
							<div className="flex min-w-0 flex-1 flex-col gap-1">
								{text && (
									<span
										className="min-w-0 truncate text-fg leading-4"
										title={text}
									>
										{text}
									</span>
								)}
								{files > 0 && (
									<span className="inline-flex w-fit items-center gap-1 rounded-md border border-border/80 bg-panel/85 px-1.5 py-0.5 text-2xs text-fg tabular-nums">
										<Icon name="attach" size={11} aria-hidden />
										{t("subagent.unreadFiles", { count: files })}
									</span>
								)}
								{s.redacted && (
									<p className="text-2xs text-warn-ink">
										{t(
											ended
												? "subagent.notReadRedacted"
												: "subagent.unreadRedacted",
										)}
									</p>
								)}
							</div>
							<span className="mt-0.5 shrink-0 pr-1 text-2xs text-faint">
								{label}
							</span>
							{ended && (
								<div className="flex shrink-0 items-center gap-0.5 pointer-coarse:gap-2">
									<IconButton
										icon="reply"
										size={13}
										box="xs"
										label={t("subagent.steerRestore")}
										disabled={closing !== null}
										onClick={() => void close(s.key, true)}
									/>
									<IconButton
										icon="close"
										size={13}
										box="xs"
										label={t("subagent.steerDiscard")}
										disabled={closing !== null}
										onClick={() => void close(s.key, false)}
									/>
								</div>
							)}
						</QueueCard>
					);
				})}
			</ul>
		</QueueSection>
	);
}
