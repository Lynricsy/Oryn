/**
 * 项目主页的线程卡，页面的主角。上面是等你回答的、出错的、在跑的（大行：头像、标题、在等什么 / 为什么停 / 正在做什么），
 * 下面「最近」是其余的（小行，同线程子页）。排法见 `home-threads`。等你的全列，其余太多时先收起。
 */
import { type ReactNode, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useNow } from "../../../components/layout/pane-parts";
import { railStateOf } from "../../../components/rail/parts";
import { ThreadFace } from "../../../components/rail/thread-face";
import { Card } from "../../../components/ui/data";
import { threadStateLabel } from "../../../components/ui/primitives";
import {
	EmptyLine,
	LoadError,
	Skeleton,
} from "../../../components/ui/QueryState";
import { askLine, askViewOf } from "../../../lib/ask-view";
import { formatRelative, formatUptime } from "../../../lib/format";
import { activityOf, waitingQueue } from "../../../lib/inbox";
import { plainSnippet } from "../../../lib/plain-snippet";
import { shownState } from "../../../lib/review";
import { threadFailure } from "../../../lib/thread-failure";
import { parseTitleCard } from "../../../lib/title";
import { useNotifications } from "../../../state/notifications";
import { useIndex } from "../../../state/stores";
import { useProjectThreads } from "../project-threads";
import { NewThreadButton } from "./HeaderActions";
import { type HomeThread, homeThreads } from "./home-threads";
import { MoreRow } from "./MoreRow";
import { ProjectThreadRow, ScheduleTag, StateTag } from "./ProjectThreadRow";
import { useSettle } from "./use-settle";

/** 上面这块先列几行；等你的不受限制，出错与在跑的至少留 4 行。 */
const FOCUS_ROWS = 8;
const FOCUS_MIN = 4;
/** 「最近」列几行；上面没有东西时多列几行，卡不会空着一大截。 */
const RECENT_ROWS = 5;
const RECENT_ALONE = 8;

function useLine({ thread, kind, entry }: HomeThread, now: number): string {
	const { t } = useTranslation();
	if (entry) {
		// 通知还没到、或已滚出最近 50 条时不知道问了什么；右边已经写着「等你」，不再重复一遍
		if (!entry.input) return "";
		return plainSnippet(askLine(askViewOf(entry, t, now)).text).text;
	}
	const state = threadStateLabel(t, thread.state, thread.error, thread.review);
	if (kind === "err") return threadFailure(t, thread) || state;
	if (kind === "wait") return state;
	return (
		thread.activity ||
		(thread.state === "awaiting_input" ? t("threadState.working") : state)
	);
}

/** 上面这块的一行。 */
function FocusRow({
	item,
	projectId,
	now,
}: {
	item: HomeThread;
	projectId: string;
	now: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { thread, kind, entry } = item;
	const title = parseTitleCard(thread.title).text || t("thread.untitled");
	const line = useLine(item, now);
	return (
		<li data-move={thread.id} className="ph-item ph-item-lg">
			<Link
				to={`/t/${thread.id}`}
				data-testid="project-focus-row"
				data-thread={thread.id}
				data-kind={kind}
				className="flex min-h-[3.75rem] items-center gap-3 rounded-md px-2 py-2 transition-colors duration-150 hover:bg-hover active:bg-active"
			>
				<ThreadFace
					thread={thread}
					size={36}
					state={
						kind === "run"
							? "run"
							: railStateOf(shownState(thread.state, thread.review))
					}
				/>
				<span className="flex min-w-0 flex-1 flex-col gap-0.5">
					<span
						title={title}
						className="truncate font-semibold text-[15px] leading-5"
					>
						{title}
					</span>
					{(line || thread.scheduleRun || thread.projectId !== projectId) && (
						<span className="flex min-w-0 items-center gap-1.5">
							<ScheduleTag item={item} />
							<span
								title={line}
								className={`min-w-0 truncate text-sm ${kind === "run" ? "text-muted" : "text-fg"}`}
							>
								{line}
							</span>
						</span>
					)}
				</span>
				<span className="ph-end">
					<StateTag kind={kind} />
					{kind === "run" && (
						<span className="sr-only">
							{threadStateLabel(
								t,
								thread.state === "awaiting_input" ? "working" : thread.state,
								undefined,
								thread.review,
							)}
						</span>
					)}
					<span className="ph-time">
						{kind === "wait"
							? t("projectHome.waited", {
									d: formatUptime(
										Math.max(0, now - (entry?.since ?? thread.stateChangedAt)),
										i18n.language,
									),
								})
							: formatRelative(activityOf(thread), now)}
					</span>
				</span>
			</Link>
		</li>
	);
}

/** 「2 个等你，1 个出错，3 个在跑」；都没有时只写「线程」。 */
function Counts({ focus }: { focus: readonly HomeThread[] }): ReactNode {
	const { t } = useTranslation();
	const parts = (["wait", "err", "run"] as const)
		.map((kind) => ({
			kind,
			count: focus.filter((h) => h.kind === kind).length,
		}))
		.filter((p) => p.count > 0);
	return parts.length > 0
		? parts
				.map(({ kind, count }) => t(`projectHome.count.${kind}`, { count }))
				.join(t("projectHome.count.sep"))
		: t("projectThreads.title");
}

export function ThreadsCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const loaded = useIndex((s) => s.loaded);
	const notes = useNotifications((s) => s.items);
	const { threads, archivedQueries } = useProjectThreads(project.id);
	const live = useMemo(
		() => threads.filter((th) => th.archivedAt === undefined),
		[threads],
	);
	const { focus, recent } = useMemo(
		() =>
			homeThreads(
				live,
				waitingQueue(
					{ threads: Object.fromEntries(live.map((th) => [th.id, th])) },
					notes,
					now,
				),
				now,
			),
		[live, notes, now],
	);
	const [all, setAll] = useState(false);
	const waits = focus.filter((h) => h.kind === "wait").length;
	const room = waits + Math.max(FOCUS_MIN, FOCUS_ROWS - waits);
	// 只多出一行时直接列出来，不换成一行「还有 1 个」
	const shown = all || focus.length <= room + 1 ? focus : focus.slice(0, room);
	const hidden = focus.slice(shown.length);
	const rest = recent.slice(0, focus.length > 0 ? RECENT_ROWS : RECENT_ALONE);
	const box = useRef<HTMLDivElement>(null);
	useSettle(
		box,
		[...shown, ...rest].map((h) => `${h.thread.id}:${h.kind}`).join(" "),
	);
	const archivedUnknown = archivedQueries.some((q) => q.data === undefined);
	return (
		<div data-testid="project-recent" ref={box} className="ph-threads">
			<Card
				className="ph-main"
				title={<Counts focus={focus} />}
				icon="chats"
				action={
					<Link
						to={`/projects/${project.id}/threads`}
						className="tap font-normal text-muted text-xs transition-colors duration-150 hover:text-fg"
					>
						{t("projectHome.viewAll")}
					</Link>
				}
			>
				{shown.length > 0 && (
					<ul className="-mx-2">
						{shown.map((h) => (
							<FocusRow
								key={h.thread.id}
								item={h}
								projectId={project.id}
								now={now}
							/>
						))}
					</ul>
				)}
				{hidden.length > 0 && (
					<div className="-mx-2">
						<MoreRow move="more" onClick={() => setAll(true)}>
							{t(
								hidden.every((h) => h.kind === "run")
									? "projectHome.moreRunning"
									: "projectHome.more",
								{ count: hidden.length },
							)}
						</MoreRow>
					</div>
				)}
				{rest.length > 0 && (
					<>
						{focus.length > 0 && (
							<h4
								data-move="recent"
								className="mt-2 mb-0.5 border-border border-t pt-3 font-medium text-faint text-xs"
							>
								{t("projectHome.recent")}
							</h4>
						)}
						<ul className="-mx-2">
							{rest.map((h) => (
								<ProjectThreadRow
									key={h.thread.id}
									thread={h.thread}
									projectId={project.id}
									now={now}
									item={h}
								/>
							))}
						</ul>
					</>
				)}
				{live.length === 0 &&
					(!loaded ? (
						<Skeleton variant="rows" count={4} />
					) : threads.length > 0 ? (
						<EmptyLine>{t("projectHome.allArchived")}</EmptyLine>
					) : archivedUnknown ? (
						archivedQueries.map((q, i) =>
							q.error ? (
								// biome-ignore lint/suspicious/noArrayIndexKey: 固定的两个查询，顺序不变
								<LoadError key={i} query={q} />
							) : q.data === undefined ? (
								// biome-ignore lint/suspicious/noArrayIndexKey: 同上
								<Skeleton key={i} variant="rows" count={2} />
							) : null,
						)
					) : (
						<div className="flex flex-col items-start gap-2 py-1">
							<EmptyLine>{t("projectHome.noThreads")}</EmptyLine>
							<NewThreadButton project={project} labeled />
						</div>
					))}
			</Card>
		</div>
	);
}
