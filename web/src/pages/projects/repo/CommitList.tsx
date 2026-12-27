/**
 * 按天分组的提交列表。主线视图一次合入一行：role 或类型的图、标题、谁做的、scope、PR 编号、带进来几个提交（可展开）
 * 和改动大小；`graph` 时是「全部提交」，左侧画分叉图、每行紧凑一些。文件历史与提交页共用。
 * 滚到底自动加载更早的一页（底部按钮被看见即触发，也可手点；失败时停下等手点重试）。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../../api/client";
import { type RepoCommit, useRepoCommits } from "../../../api/repo-queries";
import { Icon } from "../../../components/ui/icons";
import {
	Button,
	EmptyState,
	ErrorText,
} from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { dayKey, formatDateTime } from "../../../lib/format";
import { parseTitleCard } from "../../../lib/title";
import {
	CommitLead,
	commitTitle,
	useAuthorAvatars,
	useRoleFace,
} from "./CommitLead";
import { Delta, SizeBar } from "./CommitStat";
import {
	type CommitGraph,
	GraphCell,
	graphWidth,
	layoutGraph,
} from "./commit-graph";
import { useDayTitle } from "./day-title";
import { useReachVisible } from "./use-reach-visible";

/** 分叉图每行与日期行的高度 */
const GRAPH_ROW = 48;
const GRAPH_DAY = 38;

/** 一个合并提交带进来的提交：点开才读。 */
function MergedCommits({
	projectId,
	sha,
	selected,
	href,
}: {
	projectId: string;
	sha: string;
	selected?: string;
	href: (sha: string) => string;
}): ReactNode {
	const { t } = useTranslation();
	const q = useRepoCommits(projectId, { merge: sha });
	if (!q.data)
		return (
			<div className="col-start-2 mt-1.5">
				{q.isError ? (
					<LoadError query={q} />
				) : (
					<Skeleton variant="text" count={2} />
				)}
			</div>
		);
	return (
		<div className="relative z-[1] col-start-2 mt-1.5">
			<ul data-testid="repo-merged-commits">
				{q.data.pages
					.flatMap((p) => p.commits)
					.map((c) => {
						const { glyph, title } = commitTitle(c);
						return (
							<li key={c.sha}>
								<Link
									to={href(c.sha)}
									title={c.subject}
									aria-current={c.sha === selected || undefined}
									className="flex h-7 items-center gap-2 rounded-sm px-2 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg aria-[current]:bg-accent/10 aria-[current]:font-medium aria-[current]:text-fg"
								>
									<span aria-hidden className="w-4 shrink-0 text-center">
										{glyph ?? (
											<Icon name="commit" size={12} className="text-faint" />
										)}
									</span>
									<span className="min-w-0 truncate">{title}</span>
								</Link>
							</li>
						);
					})}
			</ul>
			{q.hasNextPage && (
				<Button
					size="sm"
					variant="ghost"
					busy={q.isFetchingNextPage}
					onClick={() => void q.fetchNextPage()}
				>
					{t("projectRepo.commits.loadMore")}
				</Button>
			)}
			<ErrorText error={q.isFetchNextPageError ? q.error : null} />
		</div>
	);
}

function Row({
	projectId,
	commit: c,
	href,
	selected,
	authorAvatar,
	graph,
	index,
}: {
	projectId: string;
	commit: RepoCommit;
	href: (sha: string) => string;
	selected?: string;
	authorAvatar: (email: string, size: number) => string | undefined;
	graph?: CommitGraph;
	index: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const [open, setOpen] = useState(false);
	const face = useRoleFace();
	const on = c.sha === selected;
	const { title, scope, pull = c.pull } = commitTitle(c);
	const thread = c.thread && parseTitleCard(c.thread.title).text;
	const merged = c.stat?.merged ?? 0;
	return (
		<li
			data-testid="repo-commit-row"
			data-sha={c.sha}
			className={`relative grid rounded-md px-2 transition-colors duration-150 ${on ? "bg-active [--row:var(--active)]" : "[--row:var(--panel)] hover:bg-hover hover:[--row:var(--hover)]"} ${
				graph
					? "h-12 grid-cols-[auto_auto_minmax(0,1fr)] items-center gap-x-2.5"
					: "grid-cols-[auto_minmax(0,1fr)] gap-x-3.5 py-2 before:absolute before:inset-y-0 before:left-[23px] before:w-0.5 before:bg-border"
			}`}
		>
			{graph && <GraphCell graph={graph} row={index} height={GRAPH_ROW} />}
			<span
				className={
					graph
						? "inline-flex"
						: "z-[1] mt-px self-start rounded-md bg-[var(--row)] shadow-[0_0_0_3px_var(--row)]"
				}
			>
				<CommitLead
					commit={c}
					size={graph ? 24 : 32}
					badge={!graph}
					authorAvatar={authorAvatar}
				/>
			</span>
			<div className="min-w-0">
				<div className="flex items-baseline gap-2.5">
					<Link
						to={href(c.sha)}
						title={c.title ?? c.subject}
						aria-current={on ? "page" : undefined}
						className="min-w-0 flex-1 truncate font-medium text-fg text-sm after:absolute after:inset-0 after:rounded-md"
					>
						{title}
					</Link>
					<time
						title={`${formatDateTime(c.committedAt)}\n${c.shortSha}`}
						className="shrink-0 text-faint text-xs tabular-nums"
					>
						{new Intl.DateTimeFormat(i18n.language, {
							hour: "2-digit",
							minute: "2-digit",
							hourCycle: "h23",
						}).format(c.committedAt)}
					</time>
				</div>
				<div className="flex h-5 items-center gap-2 whitespace-nowrap text-faint text-xs">
					{c.role && c.thread ? (
						<Link
							to={`/t/${c.thread.id}`}
							title={thread || t("thread.untitled")}
							className="relative shrink-0 font-medium text-muted hover:text-accent-ink hover:underline"
						>
							{face(c.role).name}
						</Link>
					) : (
						<span className="min-w-0 max-w-32 truncate font-medium text-muted">
							{c.authorName}
						</span>
					)}
					{scope && <span className="min-w-0 truncate">{scope}</span>}
					{pull !== undefined && (
						<span className="shrink-0 text-[var(--violet)]">#{pull}</span>
					)}
					{!c.role && c.thread && (
						<Link
							to={`/t/${c.thread.id}`}
							className="relative inline-flex min-w-0 items-center gap-1 text-accent-ink hover:underline"
						>
							<Icon name="message" size={11} aria-hidden className="shrink-0" />
							<span className="min-w-0 truncate">
								{thread || t("thread.untitled")}
							</span>
						</Link>
					)}
					{!graph && merged > 1 && (
						<button
							type="button"
							aria-expanded={open}
							aria-label={t("projectRepo.commits.merged", { count: merged })}
							title={t("projectRepo.commits.merged", { count: merged })}
							onClick={() => setOpen(!open)}
							className="relative inline-flex h-5 shrink-0 items-center gap-0.5 rounded-sm px-1.5 text-muted tabular-nums before:absolute before:-inset-1 hover:bg-hover aria-expanded:bg-hover"
						>
							<Icon name="branch" size={12} aria-hidden />
							{merged}
							<Icon
								name={open ? "chevronUp" : "chevronDown"}
								size={10}
								aria-hidden
							/>
						</button>
					)}
					<span className="flex-1" />
					{c.stat && (
						<>
							<Delta
								additions={c.stat.additions}
								deletions={c.stat.deletions}
							/>
							<SizeBar
								additions={c.stat.additions}
								deletions={c.stat.deletions}
							/>
						</>
					)}
				</div>
			</div>
			{open && (
				<MergedCommits
					projectId={projectId}
					sha={c.sha}
					selected={selected}
					href={href}
				/>
			)}
		</li>
	);
}

export function CommitList({
	projectId,
	query: q,
	href,
	selected,
	graph: withGraph = false,
	days,
	empty,
}: {
	projectId: string;
	query: ReturnType<typeof useRepoCommits>;
	href: (sha: string) => string;
	selected?: string;
	/** 「全部提交」：左侧画分叉图 */
	graph?: boolean;
	/** 每天的次数与增删，写在日期行右边；缺省不写 */
	days?: readonly Schemas["ProjectRepoActivityDay"][];
	/** 一条都没有时说什么 */
	empty: string;
}): ReactNode {
	const { t } = useTranslation();
	const dayTitle = useDayTitle();
	const commits = useMemo(
		() => q.data?.pages.flatMap((p) => p.commits) ?? [],
		[q.data],
	);
	const authorAvatar = useAuthorAvatars(projectId, commits);
	const graph = useMemo(
		() => (withGraph ? layoutGraph(commits) : undefined),
		[withGraph, commits],
	);
	const totals = useMemo(() => new Map(days?.map((d) => [d.date, d])), [days]);
	// 加载更早的页失败后不再自动触发（免得反复请求），等手点按钮重试
	const more = useReachVisible(
		() => void q.fetchNextPage(),
		q.hasNextPage && !q.isFetchingNextPage && !q.isFetchNextPageError,
		q.data?.pages.length ?? 0,
	);
	// 只有第一页都没取到才整块换成错误；加载更早的页失败时列表保留，错误显示在按钮下面
	if (!q.data)
		return (
			<div className="p-2">
				{q.isError ? (
					<LoadError query={q} />
				) : (
					<Skeleton variant="rows" count={8} />
				)}
			</div>
		);
	const groups: { day: string; from: number; items: RepoCommit[] }[] = [];
	commits.forEach((c, i) => {
		const day = dayKey(c.committedAt);
		const last = groups.at(-1);
		if (last?.day === day) last.items.push(c);
		else groups.push({ day, from: i, items: [c] });
	});
	return (
		<>
			{!q.isFetchNextPageError && <LoadError query={q} />}
			{commits.length === 0 && <EmptyState icon="commit" title={empty} />}
			<div data-testid="repo-commit-list">
				{groups.map(({ day, from, items }) => {
					const title = dayTitle(day);
					const sum = totals.get(day);
					return (
						<section key={`${day}:${items[0]?.sha}`}>
							<h3
								data-day={day}
								className="flex items-center gap-2 px-2 text-sm"
								style={{ height: GRAPH_DAY }}
							>
								{graph && (
									<span
										className="shrink-0"
										style={{ width: graphWidth(graph) }}
									>
										{from > 0 && (
											<GraphCell
												graph={graph}
												row={from}
												height={GRAPH_DAY}
												pass
											/>
										)}
									</span>
								)}
								<b className="shrink-0 font-semibold text-fg">{title.short}</b>
								<span className="min-w-0 flex-1 truncate text-faint text-xs">
									{title.short === title.date
										? title.weekday
										: `${title.date} ${title.weekday}`}
								</span>
								{sum && (
									<span className="inline-flex shrink-0 items-center gap-1.5 text-faint text-xs tabular-nums">
										{t("projectRepo.commits.times", { count: sum.count })}
										{sum.additions !== undefined && (
											<Delta
												additions={sum.additions}
												deletions={sum.deletions ?? 0}
											/>
										)}
									</span>
								)}
							</h3>
							<ul>
								{items.map((c, i) => (
									<Row
										key={c.sha}
										projectId={projectId}
										commit={c}
										href={href}
										selected={selected}
										authorAvatar={authorAvatar}
										graph={graph}
										index={from + i}
									/>
								))}
							</ul>
						</section>
					);
				})}
			</div>
			{q.hasNextPage && (
				<div ref={more} className="flex justify-center py-2">
					<Button
						size="sm"
						busy={q.isFetchingNextPage}
						onClick={() => void q.fetchNextPage()}
					>
						{t("projectRepo.commits.loadMore")}
					</Button>
				</div>
			)}
			<ErrorText error={q.isFetchNextPageError ? q.error : null} />
		</>
	);
}
