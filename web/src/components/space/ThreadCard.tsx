/**
 * 线程卡片（Space 页的线程列表、协调者工具卡）：状态图标 + 标题 + 项目徽标 + 活动一行。数据取线程索引里该 id 的线程
 * （实时变化）；索引里没有的（多半已归档）在对话里按对话的可见范围查标题，查不到时显示 id 与「线程已不可见」。`awaiting_input` 的卡片用强调色描边（需要你处理）。
 * 整张卡可点（标题链接的 `::after` 铺满），`actions` 叠在其上独立可点；`note` 是只跟这条线程有关的一段话，放在卡片里。
 */
import { type ReactNode, useContext } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Thread } from "../../api/client";
import { useProjects } from "../../api/queries";
import { useThreadRef } from "../../api/refs-queries";
import { formatRelative } from "../../lib/format";
import { parseTitleCard } from "../../lib/title";
import {
	workAlert,
	workStateDetails,
	workStateSummary,
} from "../../lib/work-state";
import { useIndex } from "../../state/stores";
import { useUi } from "../../state/ui";
import { TranscriptContext } from "../transcript/context";
import { ProjectBadge } from "../ui/data";
import { Icon } from "../ui/icons";
import { ThreadStateIcon, threadStateLabel } from "../ui/primitives";

export function ThreadCard({
	threadId,
	actions,
	note,
}: {
	threadId: string;
	actions?: ReactNode;
	note?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const thread: Thread | undefined = useIndex((s) => s.threads[threadId]);
	const projects = useProjects();
	const opened = useUi((s) => s.beside?.id === threadId);
	if (!thread)
		return <MissingThread threadId={threadId} actions={actions} note={note} />;
	const card = parseTitleCard(thread.title);
	const title = card.text || t("thread.untitled");
	const project = thread.projectId
		? projects.data?.projects?.find((p) => p.id === thread.projectId)
		: undefined;
	const awaiting = thread.state === "awaiting_input";
	const alert = workAlert(thread.state, thread);
	const line =
		thread.state === "working" && thread.activity
			? thread.activity
			: thread.archivedAt
				? thread.shippedAt
					? t("space.shippedAt", {
							when: formatRelative(thread.shippedAt),
						})
					: t("space.archivedAt", {
							when: formatRelative(thread.archivedAt),
						})
				: threadStateLabel(t, thread.state, thread.error, thread.review);
	return (
		<div
			data-thread-card={threadId}
			data-state={thread.state}
			// 正在旁边打开着
			data-opened={opened ? "" : undefined}
			className={`group relative flex items-start gap-2.5 rounded-lg border px-3 py-2 transition-colors duration-150 hover:bg-hover data-opened:border-accent/55 data-opened:bg-accent-soft/60 ${awaiting ? "border-accent/45 bg-accent-soft/40" : "border-border bg-panel"}`}
		>
			<span className="mt-0.5 inline-flex">
				<ThreadStateIcon
					state={thread.state}
					size={14}
					error={thread.error}
					review={thread.review}
				/>
			</span>
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<Link
					to={`/t/${thread.id}`}
					className={`min-w-0 truncate text-sm after:absolute after:inset-0 after:rounded-lg after:content-[''] ${thread.unread ? "font-semibold" : "font-medium"}`}
				>
					{card.icon ? `${card.icon} ${title}` : title}
				</Link>
				<span className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
					{project && (
						<ProjectBadge name={project.name} icon={project.icon} size={14} />
					)}
					{thread.shippedAt && (
						<Icon
							name="rocket"
							size={11}
							aria-label={t("space.shipped")}
							className="shrink-0 text-ok"
						/>
					)}
					<span className="min-w-0 truncate">{line}</span>
					{alert && (
						// 工作还没推送（或正在核对）：一句摘要，全文在 title
						<span
							data-work={alert}
							title={workStateDetails(t, thread)}
							className={`inline-flex min-w-0 items-center gap-1 ${alert === "push" ? "text-warn" : ""}`}
						>
							<Icon name="upload" size={11} aria-hidden className="shrink-0" />
							<span className="min-w-0 truncate">
								{workStateSummary(t, thread, alert)}
							</span>
						</span>
					)}
				</span>
				{note && <CardNote>{note}</CardNote>}
			</span>
			{thread.unread && (
				<span
					role="img"
					aria-label={t("sidebar.unread")}
					className="mt-1.5 h-[7px] w-[7px] shrink-0 rounded-full bg-accent ring-[3px] ring-accent/20"
				/>
			)}
			{actions && (
				<span className="relative z-10 flex shrink-0">{actions}</span>
			)}
		</div>
	);
}

function CardNote({ children }: { children: ReactNode }): ReactNode {
	return (
		<span className="mt-1 whitespace-pre-wrap border-border border-l-2 pl-2 text-muted text-xs leading-relaxed [overflow-wrap:anywhere]">
			{children}
		</span>
	);
}

/** 索引里没有的线程。分享页不查标题。 */
function MissingThread({
	threadId,
	actions,
	note,
}: {
	threadId: string;
	actions?: ReactNode;
	note?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useContext(TranscriptContext);
	const loaded = useIndex((s) => s.loaded);
	const ref = useThreadRef(
		ctx?.threadId ?? "",
		`oryn://thread/${threadId}`,
		loaded && ctx !== null && !ctx.readOnly,
	).data;
	const card = ref?.title ? parseTitleCard(ref.title) : null;
	return (
		<div
			data-thread-card={threadId}
			className="relative flex items-start gap-2.5 rounded-lg border border-border border-dashed px-3 py-2 text-faint text-xs"
		>
			<Icon
				name={card ? "chats" : "question"}
				size={14}
				aria-hidden
				className="mt-0.5 shrink-0"
			/>
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<Link
					to={`/t/${threadId}`}
					className={`min-w-0 truncate after:absolute after:inset-0 after:rounded-lg after:content-[''] ${card ? "font-medium text-fg text-sm" : "font-mono"}`}
				>
					{card
						? [card.icon, card.text || t("thread.untitled")]
								.filter(Boolean)
								.join(" ")
						: threadId}
				</Link>
				{!card && <span>{t("space.threadGone")}</span>}
				{note && <CardNote>{note}</CardNote>}
			</span>
			{actions && (
				<span className="relative z-10 flex shrink-0">{actions}</span>
			)}
		</div>
	);
}
