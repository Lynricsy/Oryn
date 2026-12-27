/**
 * 分支子页（M24 阶段 ②，`/projects/<id>/branches`）：默认分支一张长卡排最前；开着 PR 的分支每条一张卡（标题、谁、领先落后、
 * 检查、线程、PR、文件），检查没过的在前；没开 PR 与已结束的各一张紧凑的表。`?show=` 只看其中一类。没有 PR 的仓库不分类；
 * 分支很少时默认分支的卡里直接列最近的提交。
 */
import { type ReactNode, useDeferredValue, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router";
import type { Project } from "../../../api/client";
import {
	type RepoBranch,
	type RepoBranchList,
	type RepoPull,
	useRepoBranches,
	useRepoCleanup,
	useRepoCommits,
	useRetryRepoBranches,
} from "../../../api/repo-queries";
import { useNow } from "../../../components/layout/pane-parts";
import { Badge } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { Button } from "../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import { formatDateTime, formatRelative } from "../../../lib/format";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import {
	branchCommit,
	CommitLead,
	commitTitle,
	useAuthorAvatars,
	useRoleFace,
} from "./CommitLead";
import { Delta } from "./CommitStat";
import { CleanPage } from "./clean/CleanPage";
import { Fork } from "./Fork";
import { PullBadges, pullRank } from "./PullBadges";
import { RepoFind } from "./RepoFind";
import { RepoGate } from "./RepoGate";
import { RepoNav } from "./RepoNav";

const SHOW = ["all", "open", "loose", "done"] as const;
type Show = (typeof SHOW)[number];

/** 分支不超过这么多时，默认分支的卡里列出最近的提交 */
const FEW = 3;
/** 上一项里列几个 */
const RECENT = 8;
/** 分支多过这么多才给搜索框 */
const FIND_FROM = 8;
/** 没有 PR 可分类时，不超过这么多就用卡片 */
const CARDS_MAX = 12;
/** 紧凑的表先列这么多 */
const ROWS_FIRST = 6;

type AuthorAvatar = ReturnType<typeof useAuthorAvatars>;

function kindOf(b: RepoBranch): Exclude<Show, "all"> {
	if (b.pull?.state === "open") return "open";
	return b.pull || b.ahead === 0 ? "done" : "loose";
}

const enc = encodeURIComponent;
const LINK =
	"relative z-10 inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted transition-colors duration-150 hover:bg-hover hover:text-fg pointer-coarse:size-9";

function FilesLink({ projectId, name }: { projectId: string; name: string }) {
	const { t } = useTranslation();
	return (
		<Link
			to={`/projects/${projectId}/files?ref=${enc(name)}`}
			className={LINK}
			title={t("projectRepo.refs.files")}
			aria-label={t("projectRepo.refs.filesOf", { ref: name })}
		>
			<Icon name="folderOpen" size={15} aria-hidden />
		</Link>
	);
}

/** 默认分支：名字、最新提交；`recent` 时列出最近几个提交。 */
function MainCard({
	project,
	branch: b,
	recent,
	now,
	avatar,
}: {
	project: Project;
	branch: RepoBranch;
	recent: boolean;
	now: number;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t } = useTranslation();
	const base = `/projects/${project.id}`;
	const { title } = commitTitle(b.commit);
	return (
		<section
			data-testid="repo-branch"
			data-ref={b.name}
			className="flex flex-col gap-2 rounded-lg border border-border bg-panel py-3 pr-3 pl-4"
		>
			<div className="flex items-center gap-3">
				<div className="flex min-w-0 flex-1 flex-col gap-1.5">
					<div className="flex min-w-0 items-center gap-2">
						<Icon
							name="branch"
							size={16}
							aria-hidden
							className="shrink-0 text-accent"
						/>
						<Link
							to={`${base}/commits`}
							className="min-w-0 truncate font-mono font-semibold text-base hover:underline"
						>
							{b.name}
						</Link>
						<Badge>{t("projectRepo.refs.default")}</Badge>
					</div>
					{!recent && (
						<div className="flex min-w-0 items-center gap-2 text-muted text-sm">
							<CommitLead commit={b.commit} size={22} authorAvatar={avatar} />
							<Link
								to={`${base}/commits/${b.commit.sha}`}
								title={title}
								className="min-w-0 truncate hover:text-fg"
							>
								{title}
							</Link>
							<time className="shrink-0 text-faint text-xs tabular-nums">
								{formatRelative(b.commit.committedAt, now)}
							</time>
						</div>
					)}
				</div>
				<FilesLink projectId={project.id} name={b.name} />
			</div>
			{recent && <Recent project={project} refName={b.name} now={now} />}
		</section>
	);
}

function Recent({
	project,
	refName,
	now,
}: {
	project: Project;
	refName: string;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const q = useRepoCommits(project.id, {
		ref: refName,
		firstParent: true,
		stats: true,
	});
	const commits = q.data?.pages[0]?.commits.slice(0, RECENT) ?? [];
	const avatar = useAuthorAvatars(project.id, commits);
	const total = q.data?.pages[0]?.total ?? 0;
	const base = `/projects/${project.id}/commits`;
	if (!q.data)
		return q.isError ? (
			<LoadError query={q} />
		) : (
			<Skeleton variant="rows" count={3} />
		);
	return (
		<div className="border-border border-t pt-1.5">
			<ul>
				{commits.map((c) => {
					const { title, scope } = commitTitle(c);
					return (
						<li
							key={c.sha}
							className="relative -mx-2 flex min-h-9 items-center gap-2.5 rounded-md px-2 text-sm hover:bg-hover pointer-coarse:min-h-11"
						>
							<CommitLead commit={c} size={22} authorAvatar={avatar} />
							<Link
								to={`${base}/${c.sha}`}
								title={title}
								className="min-w-0 flex-1 truncate after:absolute after:inset-0"
							>
								{title}
							</Link>
							{scope && (
								<span className="hidden shrink-0 text-faint text-xs sm:inline">
									{scope}
								</span>
							)}
							{c.stat && (
								<Delta
									additions={c.stat.additions}
									deletions={c.stat.deletions}
								/>
							)}
							<time className="hidden w-20 shrink-0 text-right text-faint text-xs tabular-nums sm:block">
								{formatRelative(c.committedAt, now)}
							</time>
						</li>
					);
				})}
			</ul>
			{total > commits.length && (
				<Link
					to={base}
					className="inline-flex h-8 items-center font-medium text-accent-ink text-xs hover:underline pointer-coarse:h-11"
				>
					{t("projectRepo.branches.allCommits", { count: total })}
				</Link>
			)}
		</div>
	);
}

/** 一条分支的卡：整张进它的提交，右下的小图标各自可点。 */
function BranchCard({
	project,
	branch: b,
	base,
	now,
	avatar,
}: {
	project: Project;
	branch: RepoBranch;
	base: string;
	now: number;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t } = useTranslation();
	const face = useRoleFace();
	const c = branchCommit(b);
	const { title } = commitTitle(c);
	return (
		<li
			data-testid="repo-branch"
			data-ref={b.name}
			className="relative flex flex-col gap-2.5 rounded-lg border border-border bg-panel p-3.5 pb-3 transition-[border-color,box-shadow] duration-150 hover:border-border-strong hover:shadow-sm"
		>
			<div className="flex min-h-[3.75rem] items-start gap-3">
				<CommitLead commit={c} size={32} badge authorAvatar={avatar} />
				<div className="min-w-0 flex-1">
					<Link
						to={`/projects/${project.id}/commits?ref=${enc(b.name)}`}
						title={title}
						className="line-clamp-2 font-semibold text-sm leading-snug after:absolute after:inset-0 after:rounded-lg"
					>
						{title}
					</Link>
					<div className="mt-0.5 flex items-baseline gap-2 text-faint text-xs">
						<span className="max-w-24 shrink-0 truncate font-medium text-muted">
							{c.role ? face(c.role).name : c.authorName}
						</span>
						<code className="min-w-0 flex-1 truncate" title={b.name}>
							{b.name}
						</code>
						<time className="shrink-0 tabular-nums">
							{formatRelative(b.commit.committedAt, now)}
						</time>
					</div>
				</div>
			</div>
			{b.ahead !== undefined && b.behind !== undefined && (
				<Fork ahead={b.ahead} behind={b.behind} base={base} />
			)}
			<div className="mt-auto flex min-h-7 items-center gap-1.5">
				{b.pull ? (
					<PullBadges pull={b.pull} />
				) : (
					<Badge>
						{t(
							b.ahead === 0
								? "projectRepo.branches.merged"
								: "projectRepo.branches.unmerged",
							{ base },
						)}
					</Badge>
				)}
				<span className="flex-1" />
				{b.commit.thread && (
					<Link
						to={`/t/${b.commit.thread.id}`}
						className={LINK}
						title={b.commit.thread.title}
						aria-label={t("projectRepo.branches.thread", {
							title: b.commit.thread.title,
						})}
					>
						<Icon name="message" size={15} aria-hidden />
					</Link>
				)}
				{b.pull && <PullLink pull={b.pull} />}
				<FilesLink projectId={project.id} name={b.name} />
			</div>
		</li>
	);
}

function PullLink({ pull }: { pull: RepoPull }): ReactNode {
	const { t } = useTranslation();
	return (
		<a
			href={pull.url}
			target="_blank"
			rel="noreferrer"
			title={t("projectRepo.branches.openPull")}
			className="relative z-10 inline-flex h-7 items-center rounded-md px-1.5 text-muted text-xs tabular-nums transition-colors duration-150 hover:bg-hover hover:text-fg pointer-coarse:h-9"
		>
			#{pull.number}
		</a>
	);
}

/** 紧凑的一行：分支名、在做什么、PR 或领先落后、多久前。 */
function BranchRow({
	project,
	branch: b,
	base,
	now,
	avatar,
}: {
	project: Project;
	branch: RepoBranch;
	base: string;
	now: number;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t } = useTranslation();
	const c = branchCommit(b);
	const { title } = commitTitle(c);
	return (
		<li
			data-testid="repo-branch"
			data-ref={b.name}
			className="flex min-h-10 items-center gap-2.5 rounded-md px-2 hover:bg-hover max-sm:py-1.5"
		>
			<CommitLead commit={c} size={24} authorAvatar={avatar} />
			<div className="flex min-w-0 flex-1 items-center gap-x-3 max-sm:flex-col max-sm:items-stretch">
				<Link
					to={`/projects/${project.id}/commits?ref=${enc(b.name)}`}
					title={b.name}
					className="min-w-0 truncate font-medium font-mono text-xs hover:underline sm:w-64 sm:shrink-0"
				>
					{b.name}
				</Link>
				<Link
					to={`/projects/${project.id}/commits/${b.commit.sha}?ref=${enc(b.name)}`}
					title={title}
					className="min-w-0 truncate text-muted text-sm hover:underline max-sm:text-xs sm:flex-1"
				>
					{title}
				</Link>
			</div>
			<span className="flex shrink-0 items-center text-faint text-xs tabular-nums">
				{b.pull ? (
					<>
						<PullLink pull={b.pull} />
						<PullBadges pull={b.pull} />
					</>
				) : b.ahead === 0 ? (
					t("projectRepo.branches.merged", { base })
				) : (
					b.ahead !== undefined &&
					b.behind !== undefined && (
						<span
							title={t("projectRepo.branches.diverged", {
								base,
								ahead: b.ahead,
								behind: b.behind,
							})}
						>
							↑{b.ahead} ↓{b.behind}
						</span>
					)
				)}
			</span>
			<time className="hidden w-20 shrink-0 text-right text-faint text-xs tabular-nums sm:block">
				{formatRelative(b.commit.committedAt, now)}
			</time>
			<FilesLink projectId={project.id} name={b.name} />
		</li>
	);
}

function Group({
	title,
	branches,
	cards = false,
	open = false,
	...rest
}: {
	title: string;
	branches: RepoBranch[];
	cards?: boolean;
	/** 一次列全 */
	open?: boolean;
	project: Project;
	base: string;
	now: number;
	avatar: AuthorAvatar;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	if (branches.length === 0) return null;
	const list = cards || open || all ? branches : branches.slice(0, ROWS_FIRST);
	const Item = cards ? BranchCard : BranchRow;
	return (
		<section className="flex flex-col gap-2">
			<h2 className="flex items-baseline gap-1.5 font-semibold text-sm">
				{title}
				<small className="font-normal text-faint text-xs tabular-nums">
					{branches.length}
				</small>
			</h2>
			<ul
				className={
					cards
						? "grid grid-cols-[repeat(auto-fill,minmax(min(20rem,100%),1fr))] gap-3"
						: "rounded-lg border border-border bg-panel p-1"
				}
			>
				{list.map((b) => (
					<Item key={b.name} branch={b} {...rest} />
				))}
				{list.length < branches.length && (
					<li>
						<button
							type="button"
							onClick={() => setAll(true)}
							className="flex h-9 w-full items-center rounded-md px-2.5 font-medium text-accent-ink text-xs hover:bg-hover pointer-coarse:h-11"
						>
							{t("projectRepo.branches.more", {
								count: branches.length - list.length,
							})}
						</button>
					</li>
				)}
			</ul>
		</section>
	);
}

function matches(b: RepoBranch, terms: string[], role: string): boolean {
	const text = [
		b.name,
		b.pull ? `#${b.pull.number} ${b.pull.title}` : b.commit.subject,
		b.commit.thread?.title ?? "",
		role,
	]
		.join(" ")
		.toLowerCase();
	return terms.every((x) => text.includes(x));
}

function Overview({
	project,
	data,
	show,
	find,
}: {
	project: Project;
	data: RepoBranchList;
	show: Show;
	find: string;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const face = useRoleFace();
	const avatar = useAuthorAvatars(
		project.id,
		data.branches.map((b) => b.commit),
	);
	const terms = find.toLowerCase().split(/\s+/).filter(Boolean);
	const [main, ...others] = data.branches;
	const hits = others.filter((b) =>
		matches(
			b,
			terms,
			b.commit.role ? face(b.commit.role).name : b.commit.authorName,
		),
	);
	const of = (k: Show) => hits.filter((b) => kindOf(b) === k);
	const open = of("open").sort((a, b) => rank(a) - rank(b));
	const shared = { project, base: data.base, now, avatar };
	const only = show !== "all" || terms.length > 0;
	const on = (k: Show) => show === "all" || show === k;
	return (
		<div data-testid="repo-branches" className="flex flex-col gap-5 pb-6">
			{main && !only && (
				<MainCard
					project={project}
					branch={main}
					recent={data.branches.length <= FEW}
					now={now}
					avatar={avatar}
				/>
			)}
			{others.some((b) => b.pull) ? (
				<>
					{on("open") && (
						<>
							<Group
								title={t("projectRepo.branches.open")}
								branches={open.filter((b) => !b.pull?.draft)}
								cards
								{...shared}
							/>
							<Group
								title={t("projectRepo.branches.draft")}
								branches={open.filter((b) => b.pull?.draft)}
								cards
								{...shared}
							/>
						</>
					)}
					{on("loose") && (
						<Group
							title={t("projectRepo.branches.loose")}
							branches={of("loose")}
							open={only}
							{...shared}
						/>
					)}
					{on("done") && (
						<Group
							title={t("projectRepo.branches.done")}
							branches={of("done")}
							open={only}
							{...shared}
						/>
					)}
				</>
			) : (
				<Group
					title={t("projectRepo.branches.others")}
					branches={hits}
					cards={hits.length <= CARDS_MAX}
					open
					{...shared}
				/>
			)}
			{only && !hits.some((b) => on(kindOf(b))) && (
				<p className="py-10 text-center text-muted text-sm">
					{t("projectRepo.branches.noMatch")}
				</p>
			)}
			{data.truncated && (
				<p className="text-center text-faint text-xs">
					{t("projectRepo.branches.truncated", {
						count: data.branches.length,
					})}
				</p>
			)}
		</div>
	);
}

const rank = (b: RepoBranch): number => (b.pull ? pullRank(b.pull) : 0);

/** PR 与检查不是最新的：悬停写原因与是什么时候收到的，点一下重试；没连 GitHub 账号时去设置里连。 */
function StaleBadge({
	projectId,
	issue,
}: {
	projectId: string;
	issue: NonNullable<RepoBranchList["pullsIssue"]>;
}): ReactNode {
	const { t } = useTranslation();
	const retry = useRetryRepoBranches(projectId);
	const connect = issue.reason === "not_connected";
	const hint = [
		t(`projectRepo.pull.issue.${issue.reason}`),
		issue.at !== undefined &&
			t("projectRepo.pull.receivedAt", { time: formatDateTime(issue.at) }),
		t(connect ? "projectRepo.pull.connect" : "projectRepo.pull.retry"),
	]
		.filter(Boolean)
		.join("\n");
	const badge = (
		<Badge tone="warn" icon={retry.isPending ? "circleHalf" : "alert"}>
			{t(
				retry.isPending
					? "projectRepo.pull.fetching"
					: "projectRepo.pull.stale",
			)}
		</Badge>
	);
	const cls =
		"inline-flex min-h-8 items-center rounded-md pointer-coarse:min-h-10 hover:opacity-80";
	return connect ? (
		<Link to="/settings/git" title={hint} className={cls}>
			{badge}
		</Link>
	) : (
		<button
			type="button"
			title={hint}
			aria-label={hint}
			disabled={retry.isPending}
			onClick={() => retry.mutate()}
			className={cls}
		>
			{badge}
		</button>
	);
}

function Branches({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const q = useRepoBranches(project.id);
	const [sp, setSp] = useSearchParams();
	const [find, setFind] = useState("");
	const term = useDeferredValue(find);
	const list = q.data?.branches ?? [];
	const classed = list.some((b) => b.pull);
	const cleaning = sp.get("clean") === "1";
	const show = (classed && SHOW.find((x) => x === sp.get("show"))) || "all";
	const clean = useRepoCleanup(
		project.id,
		cleaning || q.data?.pulls !== undefined,
	);
	if (cleaning)
		return (
			<>
				<div className="flex shrink-0 items-center">
					<RepoNav projectId={project.id} />
				</div>
				<CleanPage
					projectId={project.id}
					focus={sp.get("branch") ?? undefined}
					onClose={() => setSp({}, { replace: true })}
				/>
			</>
		);
	return (
		<>
			<div className="flex flex-wrap items-center gap-2">
				<RepoNav projectId={project.id} />
				{classed && (
					<Segmented
						label={t("projectRepo.nav.branches")}
						value={show}
						options={SHOW}
						attr="data-show"
						text={(v) => t(`projectRepo.branches.show.${v}`)}
						onChange={(v) =>
							setSp(v === "all" ? {} : { show: v }, { replace: true })
						}
					/>
				)}
				{q.data?.pulls === "pending" && (
					<Badge icon="circleHalf">{t("projectRepo.pull.fetching")}</Badge>
				)}
				{q.data?.pullsIssue && (
					<StaleBadge projectId={project.id} issue={q.data.pullsIssue} />
				)}
				<div className="flex items-center gap-2 max-sm:contents sm:ml-auto">
					{(list.length > 1
						? (clean.data?.supported ?? classed)
						: clean.data?.history) && (
						<Button
							size="sm"
							variant="ghost"
							icon="trash"
							data-testid="clean-open"
							onClick={() => setSp({ clean: "1" })}
						>
							{t(
								`projectRepo.clean.${clean.data?.running ? "running" : "title"}`,
							)}
							{!!clean.data?.branches.length && !clean.data.running && (
								<span className="text-faint tabular-nums">
									{clean.data.branches.length}
								</span>
							)}
						</Button>
					)}
					{list.length > FIND_FROM && (
						<RepoFind
							label={t("projectRepo.branches.find")}
							value={find}
							onChange={setFind}
						/>
					)}
				</div>
			</div>
			<LoadError query={q} />
			{q.data ? (
				<Overview project={project} data={q.data} show={show} find={term} />
			) : (
				q.isPending && (
					<div className="flex flex-col gap-5">
						<Skeleton variant="block" height={76} />
						<div className="grid grid-cols-[repeat(auto-fill,minmax(min(20rem,100%),1fr))] gap-3">
							{["a", "b", "c"].map((k) => (
								<Skeleton key={k} variant="block" height={184} />
							))}
						</div>
					</div>
				)
			)}
		</>
	);
}

export function BranchesPage(): ReactNode {
	const { t } = useTranslation();
	const [sp] = useSearchParams();
	return (
		<ProjectGate>
			{(p: Project) => (
				<ProjectShell
					project={p}
					wide
					fill={sp.get("clean") === "1"}
					crumbs={[{ label: t("projectRepo.nav.branches") }]}
				>
					<RepoGate project={p}>{() => <Branches project={p} />}</RepoGate>
				</ProjectShell>
			)}
		</ProjectGate>
	);
}
