/**
 * Space 侧栏的「现在」：没启动起来或做失败的 → 等你回答的（就地答，`RailNeeds`）→ 协调者的提问（在对话里答，这里只有一行入口）→
 * 在做 → 停下 → 近 7 天归档 → 近 30 天的走势。线程取自索引，随推送变化；点一行在侧栏里打开它，不离开对话。
 */
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import type { Thread } from "../../api/client";
import { useProjects } from "../../api/queries";
import { type Space, useSpaceProgress } from "../../api/space-queries";
import type { AttentionWaiting } from "../../lib/attention";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { useSharedClock } from "../../lib/clock";
import { startFailed } from "../../lib/env-banner";
import { formatRelative } from "../../lib/format";
import { activityOf } from "../../lib/inbox";
import { threadFailureText } from "../../lib/thread-failure";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { parseTitleCard } from "../../lib/title";
import {
	workAlert,
	workStateDetails,
	workStateSummary,
} from "../../lib/work-state";
import { patchThread, wakeThread } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { RailNeeds } from "../assistant/RailNeeds";
import { workerLive, workerTitle } from "../assistant/WorkerRow";
import {
	RAIL_BTN,
	RailEmpty,
	RailFold,
	RailLoadError,
	RailRow,
	RailSection,
	railStateOf,
} from "../rail/parts";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { useArchiveThread } from "../thread/ArchiveDialog";
import { InfoTag } from "../thread/info-parts";
import { ProjectBadge } from "../ui/data";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	describeError,
	ErrorText,
	IconButton,
	Menu,
	TextInput,
	ThreadStateIcon,
} from "../ui/primitives";
import { EmptyLine } from "../ui/QueryState";
import { SpaceProgress } from "./SpaceProgress";
import type { SpaceWaiting } from "./space-waiting";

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

/** 行尾的菜单：鼠标停在行上时盖住时间，触屏一直在。 */
function RowMenu({
	thread,
	archive,
	onError,
}: {
	thread: Thread;
	archive: Archive;
	onError: (e: unknown) => void;
}): ReactNode {
	const { t } = useTranslation();
	const act = (fn: () => Promise<unknown>) => () => {
		onError(null);
		fn().catch(onError);
	};
	return (
		<span className="pointer-fine:absolute pointer-fine:top-1 pointer-fine:right-1 shrink-0 pointer-fine:opacity-0 transition-opacity duration-150 focus-within:opacity-100 group-hover/row:opacity-100 has-[[aria-expanded=true]]:opacity-100">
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
						box="xs"
						label={t("space.threadMenu")}
						{...p}
					/>
				)}
			/>
		</span>
	);
}

interface RowContext {
	space: Space;
	now: number;
	archive: Archive;
	onOpen: (threadId: string) => void;
}

function ThreadLine({
	thread,
	ctx,
}: {
	thread: Thread;
	ctx: RowContext;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { name } = useThreadFace(thread);
	const projects = useProjects().data?.projects;
	const [error, setError] = useState<unknown>(null);
	const { archivedAt, shippedAt, state } = thread;
	const alert = workAlert(state, thread);
	// 和空间不是同一个项目时才标出来
	const project =
		thread.projectId && thread.projectId !== ctx.space.projectId
			? projects?.find((p) => p.id === thread.projectId)
			: undefined;
	const push = () => {
		uiStore.getState().setEnterPanel(thread.id, "changes");
		void navigate(`/t/${thread.id}`);
	};
	return (
		<li data-thread-card={thread.id} data-state={state}>
			<div className="group/row flex items-center gap-1">
				<div className="relative flex min-w-0 flex-1 items-center pointer-fine:[&:hover_[data-row-when]]:opacity-0 pointer-fine:[&:has([aria-haspopup][aria-expanded=true])_[data-row-when]]:opacity-0">
					<div className="min-w-0 flex-1">
						<RailRow
							pic={
								<ThreadFace
									thread={thread}
									size={32}
									state={archivedAt ? "done" : railStateOf(state)}
								/>
							}
							title={
								<span className={thread.unread ? "font-semibold" : undefined}>
									{workerTitle(thread, t)}
								</span>
							}
							sub={
								<>
									{project && (
										<ProjectBadge
											name={project.name}
											icon={project.icon}
											size={14}
										/>
									)}
									<span className="max-w-[45%] shrink-0 truncate">{name}</span>
									{alert ? (
										<InfoTag
											tone={alert === "push" ? "warn" : "neutral"}
											title={workStateDetails(t, thread)}
										>
											<span className="truncate">
												{workStateSummary(t, thread, alert)}
											</span>
										</InfoTag>
									) : archivedAt && shippedAt ? (
										<InfoTag tone="ok">{t("space.shipped")}</InfoTag>
									) : (
										<span className="truncate text-faint">
											{archivedAt
												? t("space.archived")
												: state === "idle"
													? t("space.done")
													: workerLive(thread, t)}
										</span>
									)}
								</>
							}
							when={formatRelative(archivedAt ?? activityOf(thread), ctx.now)}
							onClick={() => ctx.onOpen(thread.id)}
						/>
					</div>
					<RowMenu thread={thread} archive={ctx.archive} onError={setError} />
				</div>
				{alert === "push" && !archivedAt && (
					<button type="button" className={RAIL_BTN} onClick={push}>
						{t("space.goPush")}
					</button>
				)}
			</div>
			<div className="px-2 empty:hidden">
				<ErrorText error={error} />
			</div>
		</li>
	);
}

/** 失败的线程：没启动起来的能重试、看日志；做到一半失败的点开看，发一句就能继续。 */
function FailedCard({
	thread,
	ctx,
}: {
	thread: Thread;
	ctx: RowContext;
}): ReactNode {
	const { t } = useTranslation();
	const { name } = useThreadFace(thread);
	const [log, setLog] = useState(false);
	const retry = useMutation({ mutationFn: () => wakeThread(thread.id) });
	const raw = thread.error?.reason ?? "";
	return (
		<li
			data-thread-card={thread.id}
			data-state={thread.state}
			className="rounded-lg border border-err/30 p-1"
		>
			<RailRow
				pic={<ThreadFace thread={thread} size={32} state="err" />}
				title={workerTitle(thread, t)}
				sub={
					<>
						<span className="max-w-[45%] shrink-0 truncate">{name}</span>
						<InfoTag tone="err">{t("space.failed")}</InfoTag>
						<span className="truncate" title={raw || undefined}>
							{threadFailureText(t, thread.error)}
						</span>
					</>
				}
				when={formatRelative(thread.stateChangedAt, ctx.now)}
				onClick={() => ctx.onOpen(thread.id)}
			/>
			{startFailed(thread) && (
				<div className="flex items-center gap-1.5 px-2 pt-1 pb-2">
					<Button
						size="sm"
						icon="refresh"
						busy={retry.isPending}
						onClick={() => retry.mutate()}
					>
						{t("env.retry")}
					</Button>
					{raw && (
						<Button size="sm" variant="ghost" onClick={() => setLog(true)}>
							{t("env.log")}
						</Button>
					)}
				</div>
			)}
			<div className="px-2 empty:hidden">
				<ErrorText error={retry.error} />
			</div>
			{log && (
				<Dialog
					open
					title={t("panel.startFailed")}
					onClose={() => setLog(false)}
				>
					<pre className="m-0 whitespace-pre-wrap font-mono text-xs leading-5 [overflow-wrap:anywhere]">
						{raw}
					</pre>
				</Dialog>
			)}
		</li>
	);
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
		<div className="flex flex-col gap-1.5 rounded-lg bg-raised p-2">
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

export function SpaceNow({
	space,
	waiting,
	onOpen,
	onAnswer,
}: {
	space: Space;
	waiting: SpaceWaiting;
	/** 在侧栏里打开一条线程 */
	onOpen: (threadId: string) => void;
	/** 去对话里答协调者的提问 */
	onAnswer: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(30_000);
	const threads = useIndex((s) => s.threads);
	const groups = useMemo(
		() => groupSpaceThreads(Object.values(threads), space.id, now),
		[threads, space.id, now],
	);
	const progress = useSpaceProgress(space.id);
	const [adding, setAdding] = useState(false);
	const [all, setAll] = useState(false);
	// 有 worktree 的 runner 线程先问是否一并移除；确认框不放在行里：线程状态一变，行就换到别的分段
	const { archive, dialog } = useArchiveThread();
	const needs = useMemo(
		() =>
			waiting.threads.map(
				(th): AttentionWaiting => ({
					kind: "worker",
					botId: PRIMARY_BOT_ID,
					threadId: th.id,
					title: th.title,
					summary: "",
					state: th.state,
					createdAt: th.stateChangedAt,
				}),
			),
		[waiting.threads],
	);
	const ctx: RowContext = { space, now, archive, onOpen };
	const failed = groups.needYou.filter((th) => th.state === "error");
	const asked = waiting.questionIds.length;
	const empty = Object.values(groups).every((g) => g.length === 0);
	const picker = adding && (
		<AddThreadPicker spaceId={space.id} onClose={() => setAdding(false)} />
	);
	const add = !adding && (
		<button
			type="button"
			className="tap inline-flex h-7 items-center gap-1 rounded-sm px-1.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
			onClick={() => setAdding(true)}
		>
			<Icon name="plus" size={12} aria-hidden />
			{t("space.addThread")}
		</button>
	);
	const lines = (list: readonly Thread[]) => (
		<ul className="m-0 list-none p-0">
			{list.map((th) => (
				<ThreadLine key={th.id} thread={th} ctx={ctx} />
			))}
		</ul>
	);
	const days = progress.data?.days;
	const quiet = days?.every((d) => !d.shipped && !d.archived && !d.open);
	return (
		<div
			data-testid="space-threads"
			className="flex flex-col gap-4 [&>section]:mt-0"
		>
			{failed.length > 0 && (
				<ul
					data-testid="space-failed"
					aria-label={t("space.failed")}
					className="m-0 flex list-none flex-col gap-2 px-2"
				>
					{failed.map((th) => (
						<FailedCard key={th.id} thread={th} ctx={ctx} />
					))}
				</ul>
			)}
			{(needs.length > 0 || asked > 0) && (
				<div data-testid="space-waiting" className="flex flex-col gap-2">
					<RailNeeds
						now={now}
						waiting={needs}
						all={all}
						onAll={() => setAll(true)}
						onOpenThread={onOpen}
						onChat={onAnswer}
					/>
					{asked > 0 && (
						<button
							type="button"
							data-testid="space-asked"
							className="mx-2 flex min-h-10 items-center gap-2.5 rounded-lg bg-accent-soft px-3 text-left text-sm transition-[filter] duration-150 hover:brightness-[.98] active:brightness-95"
							onClick={onAnswer}
						>
							<Icon
								name="message"
								size={16}
								weight="fill"
								aria-hidden
								className="shrink-0 text-accent-ink"
							/>
							<span className="min-w-0 truncate">
								{t("space.questions.title")}
							</span>
							<span className="shrink-0 text-muted text-xs tabular-nums">
								{t("space.askedCount", { count: asked })}
							</span>
							<span className="ml-auto shrink-0 font-semibold text-accent-ink">
								{t("space.goAnswer")}
							</span>
						</button>
					)}
				</div>
			)}
			{empty ? (
				picker ? (
					<div className="px-2">{picker}</div>
				) : (
					<RailEmpty
						action={t("space.addThread")}
						onAction={() => setAdding(true)}
					>
						{t("space.noThreads")}
					</RailEmpty>
				)
			) : (
				<RailSection
					testId="space-running"
					title={t("space.running")}
					count={groups.running.length}
					right={add || undefined}
				>
					{picker && <div className="px-2 pb-2">{picker}</div>}
					{groups.running.length > 0 ? (
						lines(groups.running)
					) : (
						<p className="m-0 px-2 text-faint text-sm">
							{t("space.noneRunning")}
						</p>
					)}
				</RailSection>
			)}
			{groups.stopped.length > 0 && (
				<RailSection
					testId="space-stopped"
					title={t("space.stopped")}
					count={groups.stopped.length}
				>
					{lines(groups.stopped)}
				</RailSection>
			)}
			{groups.archived.length > 0 && (
				<RailFold
					testId="space-archived"
					title={t("space.archivedRecent")}
					count={groups.archived.length}
				>
					{lines(groups.archived)}
				</RailFold>
			)}
			{progress.error && (
				<RailSection title={t("space.progress.days", { count: 30 })}>
					<div className="-mx-2">
						<RailLoadError queries={[progress]} />
					</div>
				</RailSection>
			)}
			{days && !quiet && (
				<div className="px-2">
					<SpaceProgress days={days} />
				</div>
			)}
			{dialog}
		</div>
	);
}
