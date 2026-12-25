/**
 * 设置 → Bots → 某个 Bot：「工作日志」（M49，`GET / DELETE bots/{id}/journal*`）。
 * - 专职 Bot 用 `remember scope=self` 写进自己私有记忆的工作日志：分页列出（日期、全文、写它的对话），总数写在标题旁；
 *   逐条删除前确认，写明删了不可恢复。刚写的日志入库有几秒延迟。
 * - 记忆未启用（409 `bot_memory_unavailable`）时一行说明。
 * - 主 Bot 没有私有日志，它的记忆就是主人记忆：一行说明并链到「设置 → 助手记忆」。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type BotJournalEntry,
	JOURNAL_PAGE,
	useBotJournal,
	useDeleteBotJournal,
} from "../../api/bot-memory-queries";
import { ApiError } from "../../api/client";
import {
	EmptyPanel,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { ErrorText, IconButton, Spinner } from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList } from "../../components/ui/workbench";
import { confirmAction } from "../../lib/confirm";
import { ItemMeta, ItemRow, Pager } from "./agent/memory/rows";

/** 「[2026-12-01] 内容」开头的日期前缀（日期另有一列，不重复显示）。 */
const DATE_PREFIX = /^\[\d{4}-\d{2}-\d{2}\]\s*/;

export function BotJournalCard({
	botId,
	isPrimary,
}: {
	botId: string;
	isPrimary: boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (isPrimary)
		return (
			<Group title={t("proactive.journal.title")}>
				<EmptyPanel>
					<span data-testid="bot-journal-primary">
						{t("proactive.journal.primary")}{" "}
						<Link
							to="/settings/assistant-memory"
							className="text-accent-ink underline-offset-2 hover:underline"
						>
							{t("proactive.journal.primaryLink")}
						</Link>
					</span>
				</EmptyPanel>
			</Group>
		);
	return <JournalList botId={botId} />;
}

function JournalList({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const [offset, setOffset] = useState(0);
	const q = useBotJournal(botId, offset);
	const del = useDeleteBotJournal(botId);
	const items = q.data?.items ?? [];
	const unavailable =
		q.error instanceof ApiError && q.error.code === "bot_memory_unavailable";
	const remove = async (e: BotJournalEntry) => {
		if (
			!(await confirmAction({
				title: t("proactive.journal.deleteConfirm", { date: e.date }),
				body: t("proactive.journal.deleteConfirmBody"),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		del.mutate(e.id, {
			// 删掉本页最后一条时退回上一页
			onSuccess: () => {
				if (items.length === 1 && offset > 0)
					setOffset(Math.max(0, offset - JOURNAL_PAGE));
			},
		});
	};
	return (
		<Group
			title={t("proactive.journal.title")}
			meta={
				q.data && (
					<span data-testid="bot-journal-total">
						{t("proactive.journal.total", { count: q.data.total })}
					</span>
				)
			}
			action={(q.isFetching || del.isPending) && <Spinner />}
		>
			<div data-testid="bot-journal" className="contents">
				{!unavailable && <LoadError query={q} />}
				{q.isPending ? (
					<Skeleton />
				) : unavailable ? (
					<EmptyPanel>{t("proactive.journal.unavailable")}</EmptyPanel>
				) : !q.data ? null : items.length === 0 ? (
					<EmptyPanel>{t("proactive.journal.empty")}</EmptyPanel>
				) : (
					<>
						<GroupList>
							{items.map((e) => (
								<ItemRow key={e.id} data-journal={e.id}>
									<p className="m-0 whitespace-pre-wrap break-words text-fg text-sm">
										{e.text.replace(DATE_PREFIX, "")}
									</p>
									<ItemMeta
										actions={
											<IconButton
												icon="trash"
												box="sm"
												size={14}
												label={t("proactive.journal.deleteNamed", {
													date: e.date,
												})}
												pending={del.isPending}
												onClick={() => void remove(e)}
											/>
										}
									>
										<span className="tabular-nums">{e.date}</span>
										{e.threadId && (
											<Link
												to={`/t/${encodeURIComponent(e.threadId)}`}
												className="text-accent-ink underline-offset-2 hover:underline"
											>
												{t("proactive.journal.source")}
											</Link>
										)}
									</ItemMeta>
								</ItemRow>
							))}
						</GroupList>
						<Pager
							offset={offset}
							page={JOURNAL_PAGE}
							hasMore={q.data?.hasMore}
							shown={items.length}
							onOffset={setOffset}
						/>
					</>
				)}
				<ErrorText error={del.error} />
			</div>
			<GroupNote>{t("proactive.journal.hint")}</GroupNote>
		</Group>
	);
}
