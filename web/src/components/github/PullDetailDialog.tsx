/**
 * PR 详情（T24，徽标菜单的「详情」；手机在标题菜单的 PR 行里）：当前头提交、失败的检查（job、失败步骤、日志末尾 60 行）、
 * 未解决的评审意见。「让当前线程分析」把 PR 链接和这些内容放进输入框，不自动发送。
 * CI 结果按提交分组：不属于头提交的标「已过时」，只列名字，不给日志、链接或任何操作；没有重跑与合并。
 * 分析前重新查一次，头提交变了就停下来让用户看新内容，旧提交的失败不会被拿去指挥新提交。
 * 检查名、日志、评审意见是外部不可信内容：日志按纯文本显示，意见用清洗过的 Markdown（含 GitHub 的内嵌 HTML）。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Schemas } from "../../api/client";
import { pullJobLogQuery, usePullDetail } from "../../api/github-queries";
import { formatRelative } from "../../lib/format";
import {
	type CommitChecks,
	checkName,
	conclusionText,
	type FailedCheck,
	formatCiPrompt,
	formatReviewPrompt,
	isStaleCommit,
	type JobLog,
	PROMPT_LOGS,
	type PullDetail,
	reviewPlace,
	shortSha,
} from "../../lib/pull-detail";
import {
	getComposerDraft,
	insertIntoComposer,
} from "../../state/composer-drafts";
import { stripAnsi } from "../../tool-render/util";
import { Markdown } from "../markdown/Markdown";
import { MD_SIZE } from "../transcript/NoticeLine";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import {
	Button,
	buttonClass,
	Dialog,
	describeError,
	ErrorText,
	IconButton,
	Spinner,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";

type ThreadPull = Schemas["ThreadPull"];

/** 只认 http(s)：检查的链接由外部集成填写。 */
function LinkOut({ href, label }: { href: string; label: string }): ReactNode {
	if (!/^https?:\/\//i.test(href)) return null;
	return (
		<a
			href={href}
			target="_blank"
			rel="noreferrer noopener"
			aria-label={label}
			title={label}
			className="inline-flex size-7 shrink-0 items-center justify-center rounded-[9px] text-muted hover:bg-hover hover:text-fg"
		>
			<Icon name="external" size={13} aria-hidden />
		</a>
	);
}

export function PullDetailDialog({
	threadId,
	pull,
	repoLabel,
	status,
	onClose,
}: {
	threadId: string;
	pull: ThreadPull;
	repoLabel?: string;
	/** 状态与 CI 汇总的一行文案（`prStatusText`） */
	status: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const detail = usePullDetail(threadId, pull);
	const { data, error, isFetching, refetch } = detail;
	const [busy, setBusy] = useState<"ci" | "reviews" | null>(null);
	const [notice, setNotice] = useState<string | null>(null);
	const [failure, setFailure] = useState<unknown>(null);
	// 查询途中关掉对话框：不再往输入框里放东西
	const alive = useRef(true);
	useEffect(() => {
		alive.current = true;
		return () => {
			alive.current = false;
		};
	}, []);
	// 线程索引里的状态或 CI 汇总变了：详情跟着重新查
	const seen = useRef(`${pull.state} ${pull.checks}`);
	useEffect(() => {
		const now = `${pull.state} ${pull.checks}`;
		if (seen.current === now) return;
		seen.current = now;
		void refetch();
	}, [pull.state, pull.checks, refetch]);

	const readLogs = async (failures: readonly FailedCheck[]) => {
		const jobs = failures.flatMap((f) => f.jobId ?? []).slice(0, PROMPT_LOGS);
		const logs = new Map<number, JobLog | { error: string }>();
		await Promise.all(
			jobs.map(async (jobId) => {
				try {
					logs.set(
						jobId,
						await qc.fetchQuery(pullJobLogQuery(threadId, pull, jobId)),
					);
				} catch (e) {
					// 头提交刚变：整次分析作废；其余原因写进文本，不挡住别的检查
					if (e instanceof ApiError && e.code === "check_outdated") throw e;
					logs.set(jobId, { error: describeError(e, t) });
				}
			}),
		);
		return logs;
	};

	const analyze = async (kind: "ci" | "reviews", shown: PullDetail) => {
		setBusy(kind);
		setNotice(null);
		setFailure(null);
		try {
			const fresh = (await refetch({ throwOnError: true })).data;
			if (!fresh) return;
			if (fresh.headSha !== shown.headSha) {
				setNotice(t("thread.pr.detail.headChanged"));
				return;
			}
			const head = fresh.commits.find((c) => !isStaleCommit(fresh, c));
			let text: string | null = null;
			if (kind === "reviews") {
				if (fresh.reviews.total > 0) text = formatReviewPrompt(fresh);
			} else if (head && head.failureCount > 0)
				text = formatCiPrompt(fresh, head, await readLogs(head.failures));
			if (text === null) {
				setNotice(t("thread.pr.detail.changed"));
				return;
			}
			if (!alive.current) return;
			onClose();
			// 同一份内容已经在输入框里就不再重复放
			if (!getComposerDraft(threadId).text.includes(text))
				insertIntoComposer(threadId, text);
		} catch (e) {
			if (e instanceof ApiError && e.code === "check_outdated") {
				setNotice(t("thread.pr.detail.headChanged"));
				void refetch();
			} else setFailure(e);
		} finally {
			setBusy(null);
		}
	};

	const analyzeButton = (kind: "ci" | "reviews") =>
		data && (
			<Button
				size="sm"
				icon="sparkle"
				busy={busy === kind}
				disabled={busy !== null}
				onClick={() => void analyze(kind, data)}
			>
				{t("thread.pr.detail.analyze")}
			</Button>
		);

	const head = data?.commits.find((c) => !isStaleCommit(data, c));
	const stale = data?.commits.filter((c) => isStaleCommit(data, c)) ?? [];
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={`${repoLabel ?? ""}#${pull.number} ${pull.title}`}
			bodyTestId="pull-detail"
		>
			<div className="flex flex-col gap-5">
				<div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-muted text-xs">
					<span>{status}</span>
					{data && (
						<span
							data-testid="pull-head"
							title={data.headSha}
							className="inline-flex items-center gap-1 font-mono"
						>
							<Icon name="commit" size={13} aria-hidden />
							{t("thread.pr.detail.head", { sha: shortSha(data.headSha) })}
						</span>
					)}
					<span className="ml-auto inline-flex items-center gap-1">
						<IconButton
							icon="refresh"
							size={14}
							box="sm"
							label={t("thread.pr.detail.refresh")}
							busy={isFetching}
							onClick={() => void refetch()}
						/>
						<a
							href={pull.url}
							target="_blank"
							rel="noreferrer noopener"
							className={buttonClass("secondary", "sm")}
						>
							<Icon name="external" size={13} aria-hidden />
							{t("thread.pr.open")}
						</a>
					</span>
				</div>
				<LoadError query={detail} />
				{/* 分析前的重新查询失败时两者是同一个错误，只显示一次 */}
				{failure !== error && <ErrorText error={failure} />}
				{notice && (
					<p role="status" className="text-sm text-warn">
						{notice}
					</p>
				)}
				{!data && !error && (
					<p className="flex items-center gap-2 text-muted text-sm">
						<Spinner size={13} />
						{t("thread.pr.detail.loading")}
					</p>
				)}
				{data && head && (
					<Section
						title="CI"
						action={head.failureCount > 0 && analyzeButton("ci")}
					>
						<HeadChecks threadId={threadId} pull={pull} commit={head} />
					</Section>
				)}
				{stale.map((c) => (
					<StaleChecks key={c.sha} commit={c} />
				))}
				{data && (
					<Section
						title={t("thread.pr.detail.reviews")}
						count={data.reviews.total}
						action={data.reviews.total > 0 && analyzeButton("reviews")}
					>
						<Reviews reviews={data.reviews} />
					</Section>
				)}
			</div>
		</Dialog>
	);
}

function Section({
	title,
	count,
	action,
	children,
}: {
	title: string;
	count?: number;
	action?: ReactNode;
	children: ReactNode;
}): ReactNode {
	const id = useId();
	return (
		<section aria-labelledby={id} className="flex flex-col gap-2">
			<div className="flex min-h-7 flex-wrap items-center gap-2">
				<h3 id={id} className="font-semibold text-fg text-sm">
					{title}
					{count ? (
						<span className="ml-1.5 font-normal text-muted tabular-nums">
							{count}
						</span>
					) : null}
				</h3>
				{action && <span className="ml-auto">{action}</span>}
			</div>
			{children}
		</section>
	);
}

function HeadChecks({
	threadId,
	pull,
	commit,
}: {
	threadId: string;
	pull: ThreadPull;
	commit: CommitChecks;
}): ReactNode {
	const { t } = useTranslation();
	if (commit.state !== "failure")
		return (
			<p className="text-muted text-sm">
				{t(`thread.pr.detail.ci.${commit.state}`)}
			</p>
		);
	const first = commit.failures.find((f) => f.jobId !== undefined)?.id;
	const more = commit.failureCount - commit.failures.length;
	return (
		<>
			<p className="text-err text-sm">
				{t("thread.pr.detail.ci.failed", { count: commit.failureCount })}
			</p>
			<ul className="flex flex-col gap-2">
				{commit.failures.map((f) => (
					<CheckCard
						key={f.id}
						threadId={threadId}
						pull={pull}
						check={f}
						initialOpen={f.id === first}
					/>
				))}
			</ul>
			{more > 0 && (
				<p className="text-muted text-xs">
					{t("thread.pr.detail.ci.more", { count: more })}
				</p>
			)}
		</>
	);
}

function CheckCard({
	threadId,
	pull,
	check,
	initialOpen,
}: {
	threadId: string;
	pull: ThreadPull;
	check: FailedCheck;
	initialOpen: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(initialOpen);
	const name = checkName(check);
	return (
		<li
			data-testid="pull-check"
			className="flex flex-col gap-1.5 rounded-md border border-border p-3"
		>
			<div className="flex items-start gap-2">
				<span className="min-w-0 flex-1 break-words pt-1 font-medium text-fg text-sm">
					{name}
				</span>
				<span className="inline-flex shrink-0 items-center gap-1">
					<Badge tone="err">{conclusionText(check.conclusion)}</Badge>
					<LinkOut
						href={check.url}
						label={t("thread.pr.detail.openCheck", { name })}
					/>
				</span>
			</div>
			{check.steps.length > 0 && (
				<p className="break-words text-muted text-xs">
					{t("thread.pr.detail.steps", { steps: check.steps.join(", ") })}
				</p>
			)}
			{check.jobId === undefined ? (
				<p className="text-faint text-xs">{t("thread.pr.detail.noLog")}</p>
			) : (
				<>
					<button
						type="button"
						aria-expanded={open}
						onClick={() => setOpen(!open)}
						className="inline-flex min-h-7 items-center gap-1 self-start text-muted text-xs hover:text-fg"
					>
						<Icon
							name={open ? "chevronDown" : "chevronRight"}
							size={12}
							aria-hidden
						/>
						{t("thread.pr.detail.log")}
					</button>
					{open && (
						<CheckLog threadId={threadId} pull={pull} jobId={check.jobId} />
					)}
				</>
			)}
		</li>
	);
}

function CheckLog({
	threadId,
	pull,
	jobId,
}: {
	threadId: string;
	pull: ThreadPull;
	jobId: number;
}): ReactNode {
	const { t } = useTranslation();
	const log = useQuery(pullJobLogQuery(threadId, pull, jobId));
	const { data } = log;
	const ref = useRef<HTMLElement>(null);
	// 失败原因通常在最后几行：打开时停在末尾
	useEffect(() => {
		if (data && ref.current) ref.current.scrollTop = ref.current.scrollHeight;
	}, [data]);
	if (!data)
		return log.error ? (
			<LoadError query={log} />
		) : (
			<Skeleton variant="text" count={6} />
		);
	if (data.tail === "")
		return (
			<p className="text-faint text-xs">{t("thread.pr.detail.logEmpty")}</p>
		);
	return (
		<>
			<section
				ref={ref}
				// biome-ignore lint/a11y/noNoninteractiveTabindex: 日志超高时要能用键盘滚动
				tabIndex={0}
				aria-label={t("thread.pr.detail.logTail")}
				data-testid="pull-log"
				className="max-h-72 overflow-auto rounded-md bg-inset px-3 py-2"
			>
				<pre className="whitespace-pre-wrap break-words font-mono text-2xs text-fg leading-relaxed">
					{stripAnsi(data.tail)}
				</pre>
			</section>
			{data.truncated && (
				<p className="text-faint text-xs">
					{t("thread.pr.detail.logTruncated")}
				</p>
			)}
		</>
	);
}

/** 过时提交的失败：只列名字，没有日志、链接与任何操作。 */
function StaleChecks({ commit }: { commit: CommitChecks }): ReactNode {
	const { t } = useTranslation();
	const id = useId();
	return (
		<section
			aria-labelledby={id}
			data-testid="pull-stale"
			data-sha={commit.sha}
			className="flex flex-col gap-1.5 rounded-md bg-inset/60 p-3 text-muted text-xs"
		>
			<h3 id={id} className="flex flex-wrap items-center gap-2 font-medium">
				<span className="font-mono" title={commit.sha}>
					{t("thread.pr.detail.commit", { sha: shortSha(commit.sha) })}
				</span>
				<Badge>{t("thread.pr.detail.stale")}</Badge>
				<span className="font-normal">
					{t("thread.pr.detail.ci.failed", { count: commit.failureCount })}
				</span>
			</h3>
			<p className="break-words">
				{commit.failures.map((f) => checkName(f)).join(", ")}
			</p>
			<p className="text-faint">
				{t("thread.pr.detail.staleHint", { sha: shortSha(commit.sha) })}
			</p>
		</section>
	);
}

function Reviews({
	reviews,
}: {
	reviews: Schemas["GitHubOpenReviews"];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{reviews.total === 0 && (
				<p className="text-muted text-sm">
					{t("thread.pr.detail.reviewsNone")}
				</p>
			)}
			<ul className="flex flex-col gap-2">
				{reviews.threads.map((r) => (
					<li
						key={r.id}
						data-testid="pull-review"
						className="flex flex-col gap-1.5 rounded-md border border-border p-3"
					>
						<div className="flex items-start gap-2">
							<div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 pt-1 text-muted text-xs">
								<span className="font-medium text-fg">{r.author}</span>
								<span className="min-w-0 break-all font-mono">
									{reviewPlace(r)}
								</span>
								<span>{formatRelative(r.createdAt)}</span>
								{r.replies > 0 && (
									<span>
										{t("thread.pr.detail.replies", { count: r.replies })}
									</span>
								)}
								{r.outdated && <Badge>{t("thread.pr.detail.outdated")}</Badge>}
							</div>
							<LinkOut href={r.url} label={t("thread.pr.detail.openReview")} />
						</div>
						<div className={`min-w-0 text-fg ${MD_SIZE}`}>
							<Markdown text={r.body} html />
						</div>
					</li>
				))}
			</ul>
			{reviews.total > reviews.threads.length && (
				<p className="text-muted text-xs">
					{t("thread.pr.detail.reviewsMore", {
						total: reviews.total,
						shown: reviews.threads.length,
					})}
				</p>
			)}
			{reviews.incomplete && (
				<p className="text-muted text-xs">
					{t("thread.pr.detail.reviewsIncomplete")}
				</p>
			)}
		</>
	);
}
