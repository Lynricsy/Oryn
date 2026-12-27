/**
 * 提交详情：标题与说明在前，谁做的、关联线程、sha 与父提交收在一行，下面是连成一页的改动（`DiffStack`，只读），整栏一起滚。
 * 谁做的与左边列表同一套（`CommitLead`）。宽屏它在抬头里；窄屏抬头并进页头（`bar`），谁做的放到标题下面。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type RepoCommitDetail,
	repoCommitDiffQuery,
	useRepoCommit,
} from "../../../api/repo-queries";
import {
	type DiffGroup,
	DiffStack,
} from "../../../components/changes/DiffStack";
import { Markdown } from "../../../components/markdown/Markdown";
import { Icon } from "../../../components/ui/icons";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { formatDateTime } from "../../../lib/format";
import { emojify } from "../../../lib/gitmoji";
import { parseTitleCard } from "../../../lib/title";
import { CopyIconButton } from "../home/HeaderActions";
import {
	CommitLead,
	commitHeading,
	splitTrailers,
	useAuthorAvatars,
	useRoleFace,
} from "./CommitLead";
import { Delta, SizeBar } from "./CommitStat";

/** 说明不超过 `full` 就整段显示；更长的先露 `clip` 这么高。两者差一截，免得点开只多出两三行。 */
const CLAMP_PX = { full: 340, clip: 230 };

function Clamp({ children }: { children: ReactNode }): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLDivElement>(null);
	const ref = useRef<HTMLDivElement>(null);
	const [tall, setTall] = useState(false);
	const [open, setOpen] = useState(false);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el || typeof ResizeObserver === "undefined") return;
		const read = () => setTall(el.offsetHeight > CLAMP_PX.full);
		read();
		const ro = new ResizeObserver(read);
		ro.observe(el);
		return () => ro.disconnect();
	}, []);
	const cut = tall && !open;
	return (
		<div ref={box}>
			<div
				className={
					cut
						? "overflow-hidden [mask-image:linear-gradient(#000_70%,transparent)]"
						: ""
				}
				style={cut ? { maxHeight: CLAMP_PX.clip } : undefined}
			>
				<div ref={ref}>{children}</div>
			</div>
			{tall && (
				<button
					type="button"
					aria-expanded={open}
					onClick={() => {
						const el = box.current;
						const view = el?.closest("[data-diff-scroll]");
						// 收起前先回到说明开头，免得停在下面的代码中间
						if (
							open &&
							el &&
							view &&
							el.getBoundingClientRect().top < view.getBoundingClientRect().top
						)
							el.scrollIntoView({ block: "start" });
						setOpen(!open);
					}}
					className="mt-1 inline-flex h-8 items-center gap-1 text-accent-ink text-xs hover:underline"
				>
					{t(open ? "projectRepo.commit.less" : "projectRepo.commit.more")}
					<Icon
						name={open ? "chevronUp" : "chevronDown"}
						size={12}
						aria-hidden
					/>
				</button>
			)}
		</div>
	);
}

function Who({
	projectId,
	commit: c,
	time,
}: {
	projectId: string;
	commit: RepoCommitDetail;
	time: ReactNode;
}): ReactNode {
	const face = useRoleFace();
	const authorAvatar = useAuthorAvatars(projectId, [c]);
	const people = [
		`${c.authorName} <${c.authorEmail}>`,
		...splitTrailers(c.body).people,
	];
	return (
		<span
			data-testid="repo-commit-who"
			className="mr-3 flex min-w-0 items-center gap-2.5"
		>
			<CommitLead commit={c} size={24} badge authorAvatar={authorAvatar} />
			<span
				title={people.join("\n")}
				className="min-w-0 truncate font-medium text-fg text-sm"
			>
				{c.role ? face(c.role).name : c.authorName}
			</span>
			{time}
		</span>
	);
}

/** 提交时间。右栏窄时抬头里放不下，改放到标题下面那一行。 */
function When({
	at,
	className = "",
}: {
	at: RepoCommitDetail;
	className?: string;
}): ReactNode {
	return (
		<time className={`shrink-0 text-faint text-xs tabular-nums ${className}`}>
			{formatDateTime(at.committedAt)}
		</time>
	);
}

function Intro({
	projectId,
	commit: c,
	parentHref,
	who,
}: {
	projectId: string;
	commit: RepoCommitDetail;
	parentHref: (sha: string) => string;
	/** 抬头里没有写谁做的 */
	who: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { title, pull, body } = commitHeading(
		c.subject,
		splitTrailers(c.body).text,
	);
	const thread = c.thread && parseTitleCard(c.thread.title).text;
	return (
		<div className="flex flex-col gap-3 px-4 py-4">
			<h2
				title={c.subject}
				className="break-words font-semibold text-fg text-lg leading-snug"
			>
				{title}
				{pull && (
					<span className="ml-2 whitespace-nowrap font-normal text-[var(--violet)] text-sm">
						#{pull}
					</span>
				)}
			</h2>
			{who && <Who projectId={projectId} commit={c} time={<When at={c} />} />}
			{body && (
				<Clamp>
					<div className="text-sm">
						<Markdown text={emojify(body)} />
					</div>
				</Clamp>
			)}
			{c.thread && (
				<Link
					data-testid="repo-commit-thread"
					to={`/t/${c.thread.id}`}
					title={t(`projectRepo.commit.source.${c.thread.source}`)}
					className="inline-flex min-w-0 max-w-full items-center gap-1 self-start text-accent-ink text-xs hover:underline"
				>
					<Icon name="message" size={12} aria-hidden className="shrink-0" />
					<span className="min-w-0 truncate">
						{thread === title
							? t("projectRepo.commit.thread")
							: thread || t("thread.untitled")}
					</span>
				</Link>
			)}
			<div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-faint text-xs">
				{!who && <When at={c} className="@md:hidden" />}
				<span className="inline-flex items-center gap-0.5 font-mono">
					<span title={c.sha}>{c.shortSha}</span>
					<CopyIconButton
						icon="copy"
						label={t("projectRepo.commit.copySha")}
						text={c.sha}
						failText={t("projectRepo.copyFailed")}
					/>
				</span>
				{c.parents.length > 0 && (
					<span className="inline-flex items-center gap-1.5">
						{t("projectRepo.commit.parents")}
						{c.parents.map((p) => (
							<Link
								key={p}
								to={parentHref(p)}
								className="font-mono hover:text-accent-ink hover:underline"
							>
								{p.slice(0, 7)}
							</Link>
						))}
					</span>
				)}
				{c.additions + c.deletions > 0 && (
					<span className="inline-flex items-center gap-2 sm:ml-auto">
						<Delta additions={c.additions} deletions={c.deletions} />
						<SizeBar additions={c.additions} deletions={c.deletions} />
					</span>
				)}
			</div>
			{c.truncated && (
				<p className="text-muted text-xs">
					{t("projectRepo.commit.truncated")}
				</p>
			)}
		</div>
	);
}

export function CommitDetail({
	projectId,
	sha,
	parentHref,
	side,
	bar,
}: {
	projectId: string;
	sha: string;
	/** 父提交的站内地址（保留列表的 `?ref=`） */
	parentHref: (sha: string) => string;
	/** 宽屏右栏；否则占满整页 */
	side: boolean;
	/** 窄屏页头里留给抬头的位置 */
	bar?: HTMLElement | null;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const q = useRepoCommit(projectId, sha);
	const c = q.data;
	const files = c?.files;
	const groups = useMemo(
		(): DiffGroup[] =>
			files?.length
				? [
						{
							source: {
								key: `commit:${sha}`,
								repo: "",
								load: (file, _signal, context) =>
									qc.fetchQuery(
										repoCommitDiffQuery(projectId, sha, file, context),
									),
							},
							files,
						},
					]
				: [],
		[qc, projectId, sha, files],
	);
	return (
		<section
			data-testid="repo-commit-detail"
			aria-label={t("projectRepo.commit.label")}
			className={
				side
					? "@container flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-panel"
					: "-mx-3 -mt-4 sm:-mx-6 sm:-mt-6 flex min-h-0 flex-1 flex-col"
			}
		>
			{c ? (
				<DiffStack
					groups={groups}
					bar={bar}
					lead={
						side && (
							<Who
								projectId={projectId}
								commit={c}
								time={<When at={c} className="hidden @md:inline" />}
							/>
						)
					}
					notice={q.isError && <LoadError query={q} />}
					intro={
						<Intro
							projectId={projectId}
							commit={c}
							parentHref={parentHref}
							who={!side}
						/>
					}
					empty={
						<p className="border-border border-t px-4 py-3 text-muted text-xs">
							{t("projectRepo.commit.noFiles")}
						</p>
					}
				/>
			) : (
				<div className="flex flex-col gap-3 p-4">
					{q.isError ? (
						<LoadError query={q} />
					) : (
						<>
							<Skeleton variant="block" height={96} />
							<Skeleton variant="rows" count={6} />
						</>
					)}
				</div>
			)}
		</section>
	);
}
