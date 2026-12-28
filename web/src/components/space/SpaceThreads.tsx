/**
 * Space 的线程（右列 / 窄屏「线程」标签）：本 Space 的工作线程分四段——「需要你」（等待输入、出错）、「运行中」（在跑或正在启动）、
 * 「已停下」（这一轮跑完、还没归档）、「已归档（近 7 天）」，每项是实时的 `ThreadCard`（数据取线程索引，随推送变化）。卡片菜单有「移出空间」与
 * 「归档为已交付」；底部「加入线程」搜索自己的线程并 `PATCH {spaceId}`。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Thread } from "../../api/client";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { parseTitleCard } from "../../lib/title";
import { patchThread } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { useArchiveThread } from "../thread/ArchiveDialog";
import {
	Button,
	describeError,
	IconButton,
	Menu,
	TextInput,
	ThreadStateIcon,
} from "../ui/primitives";
import { EmptyLine } from "../ui/QueryState";
import { ThreadCard } from "./ThreadCard";

const ARCHIVED_WINDOW_MS = 7 * 24 * 3600_000;

export interface SpaceThreadGroups {
	needYou: Thread[];
	running: Thread[];
	stopped: Thread[];
	archived: Thread[];
}

/** 本 Space 的工作线程按实际状态分段（纯函数）：未归档的按最近活动排序，已归档的按归档时间排序。 */
export function groupSpaceThreads(
	threads: readonly Thread[],
	spaceId: string,
	now: number,
): SpaceThreadGroups {
	const mine = threads.filter(
		(t) => t.spaceId === spaceId && !isCoordinatorThread(t),
	);
	const recent = (t: Thread) => t.lastMessageAt ?? t.updatedAt;
	const open = mine
		.filter((t) => !t.archivedAt)
		.sort((a, b) => recent(b) - recent(a));
	return {
		needYou: open.filter(
			(t) => t.state === "awaiting_input" || t.state === "error",
		),
		running: open.filter(
			(t) => t.state === "working" || t.state === "provisioning",
		),
		stopped: open.filter((t) => t.state === "idle"),
		archived: mine
			.filter((t) => t.archivedAt && now - t.archivedAt <= ARCHIVED_WINDOW_MS)
			.sort((a, b) => (b.archivedAt ?? 0) - (a.archivedAt ?? 0)),
	};
}

type Archive = ReturnType<typeof useArchiveThread>["archive"];

function CardMenu({
	thread,
	archive,
}: {
	thread: Thread;
	archive: Archive;
}): ReactNode {
	const { t } = useTranslation();
	const [error, setError] = useState<unknown>(null);
	const act = (fn: () => Promise<unknown>) => () => {
		setError(null);
		fn().catch(setError);
	};
	return (
		<span className="flex items-center gap-1">
			{error ? (
				<span className="max-w-32 truncate text-err text-xs">
					{describeError(error, t)}
				</span>
			) : null}
			<Menu
				items={[
					...(thread.archivedAt
						? []
						: [
								{
									key: "ship",
									icon: "rocket" as const,
									label: t("thread.archiveShipped"),
									onSelect: act(() => archive(thread, true)),
								},
							]),
					{
						key: "remove",
						icon: "close",
						label: t("space.removeThread"),
						onSelect: act(() => patchThread(thread.id, { spaceId: "" })),
					},
				]}
				trigger={(p) => (
					<IconButton
						icon="more"
						box="sm"
						label={t("space.threadMenu")}
						className="opacity-70 hover:opacity-100 focus-visible:opacity-100 group-hover:opacity-100"
						{...p}
					/>
				)}
			/>
		</span>
	);
}

function Section({
	title,
	threads,
	archive,
}: {
	title: string;
	threads: readonly Thread[];
	archive: Archive;
}): ReactNode {
	if (threads.length === 0) return null;
	return (
		<section className="flex flex-col gap-1.5">
			<h3 className="flex items-center gap-1.5 font-semibold text-muted text-xs">
				{title}
				<span className="text-faint tabular-nums">{threads.length}</span>
			</h3>
			{threads.map((th) => (
				<ThreadCard
					key={th.id}
					threadId={th.id}
					actions={<CardMenu thread={th} archive={archive} />}
				/>
			))}
		</section>
	);
}

/** 「加入线程」：仅在展开搜索时订阅全局线程索引并排序，收起态零开销。 */
function AddThread({ spaceId }: { spaceId: string }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	if (!open)
		return (
			<Button size="sm" icon="plus" onClick={() => setOpen(true)}>
				{t("space.addThread")}
			</Button>
		);
	return <AddThreadPicker spaceId={spaceId} onClose={() => setOpen(false)} />;
}

function AddThreadPicker({
	spaceId,
	onClose,
}: {
	spaceId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const [q, setQ] = useState("");
	const [error, setError] = useState<unknown>(null);
	const setOpen = (v: boolean) => {
		if (!v) onClose();
	};
	const candidates = useMemo(() => {
		const query = q.trim().toLowerCase();
		return Object.values(threads)
			.filter(
				(th) =>
					!th.archivedAt &&
					!isCoordinatorThread(th) &&
					th.spaceId !== spaceId &&
					(!query || th.title.toLowerCase().includes(query)),
			)
			.sort(
				(a, b) =>
					(b.lastMessageAt ?? b.updatedAt) - (a.lastMessageAt ?? a.updatedAt),
			)
			.slice(0, 8);
	}, [threads, q, spaceId]);
	return (
		<div className="flex flex-col gap-1.5 rounded-lg border border-border bg-raised p-2">
			<span className="flex items-center gap-1.5">
				<TextInput
					autoFocus
					aria-label={t("space.addThreadSearch")}
					placeholder={t("space.addThreadSearch")}
					value={q}
					onChange={(e) => setQ(e.target.value)}
				/>
				<Button size="sm" variant="ghost" onClick={() => setOpen(false)}>
					{t("common.close")}
				</Button>
			</span>
			{candidates.length === 0 && (
				<div className="px-1">
					<EmptyLine>
						{t(q.trim() ? "space.addThreadNoMatch" : "space.addThreadEmpty")}
					</EmptyLine>
				</div>
			)}
			{candidates.map((th) => (
				<button
					key={th.id}
					type="button"
					className="flex min-h-8 items-center gap-2 rounded-md px-2 text-left text-sm hover:bg-hover"
					onClick={() => {
						setError(null);
						patchThread(th.id, { spaceId }).then(() => setQ(""), setError);
					}}
				>
					<ThreadStateIcon state={th.state} size={13} error={th.error} />
					<span className="min-w-0 truncate">
						{parseTitleCard(th.title).text || t("thread.untitled")}
					</span>
				</button>
			))}
			{error ? (
				<p role="alert" className="px-1 text-err text-xs">
					{describeError(error, t)}
				</p>
			) : null}
		</div>
	);
}

export function SpaceThreads({ spaceId }: { spaceId: string }): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const groups = useMemo(
		() => groupSpaceThreads(Object.values(threads), spaceId, Date.now()),
		[threads, spaceId],
	);
	// 有 worktree 的 runner 线程先问是否一并移除；确认框不放在卡片里：线程状态一变，卡片就换到别的分段
	const { archive, dialog } = useArchiveThread();
	const empty = Object.values(groups).every((g) => g.length === 0);
	return (
		<div data-testid="space-threads" className="flex flex-col gap-4">
			{empty && <EmptyLine>{t("space.noThreads")}</EmptyLine>}
			<Section
				title={t("space.needYou")}
				threads={groups.needYou}
				archive={archive}
			/>
			<Section
				title={t("space.running")}
				threads={groups.running}
				archive={archive}
			/>
			<Section
				title={t("space.stopped")}
				threads={groups.stopped}
				archive={archive}
			/>
			<Section
				title={t("space.archivedRecent")}
				threads={groups.archived}
				archive={archive}
			/>
			<div>
				<AddThread spaceId={spaceId} />
			</div>
			{dialog}
		</div>
	);
}
