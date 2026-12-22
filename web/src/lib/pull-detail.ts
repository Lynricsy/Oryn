/**
 * PR 详情（T24）的纯逻辑：CI 结果按「仓库 + 提交」去重与过时判定，以及「让当前线程分析」放进输入框的文本。
 * 检查名、步骤名、日志与评审意见都来自 GitHub，是外部不可信内容：名字放进行内代码，日志放进代码块，意见放进引用块，
 * 并写明来源。
 */
import type { Schemas } from "../api/client";
import i18n from "../i18n";
import { quoteFence } from "../state/review-drafts";
import { stripAnsi } from "../tool-render/util";
import { normalizeQuote, quoteBlock } from "./quote";

export type PullDetail = Schemas["GitHubPullDetail"];
export type CommitChecks = Schemas["GitHubCommitChecks"];
export type FailedCheck = Schemas["GitHubFailedCheck"];
export type JobLog = Schemas["GitHubJobLog"];

/** 除头提交外至多保留几个过时提交的结果。 */
const MAX_STALE = 3;
/** 一次分析附日志的 job 数、列出的检查数与意见数上限：输入框里的文本要让人看得过来。 */
export const PROMPT_LOGS = 3;
const PROMPT_CHECKS = 10;
const PROMPT_REVIEWS = 10;

export function shortSha(sha: string): string {
	return sha.slice(0, 7);
}

/** CI 结果是否已经过时：不属于 PR 现在的头提交。 */
export function isStaleCommit(detail: PullDetail, commit: CommitChecks) {
	return commit.sha.toLowerCase() !== detail.headSha.toLowerCase();
}

/**
 * 新查到的详情并上之前看到的：同一仓库的同一提交只留最新的一份，头提交排在最前。
 * 头提交换了（包括强推，旧提交已不在 PR 里）之后，旧提交的失败仍保留，供界面标为过时。
 */
export function mergePullDetail(
	prev: PullDetail | undefined,
	next: PullDetail,
): PullDetail {
	const seen = new Set<string>();
	const commits: CommitChecks[] = [];
	const add = (commit: CommitChecks) => {
		const key = commit.sha.toLowerCase();
		if (seen.has(key)) return;
		seen.add(key);
		if (!isStaleCommit(next, commit)) commits.unshift(commit);
		else if (commit.failureCount > 0 && commits.length <= MAX_STALE)
			commits.push(commit);
	};
	next.commits.forEach(add);
	if (prev?.repo.toLowerCase() === next.repo.toLowerCase())
		prev.commits.forEach(add);
	return { ...next, commits };
}

/** 行内代码：不可信的名字里去掉换行与反引号，免得跳出代码。 */
function inline(text: string): string {
	return text.replace(/\s+/g, " ").replaceAll("`", "'").trim();
}

function code(text: string): string {
	return `\`${inline(text)}\``;
}

export function checkName(check: FailedCheck): string {
	return check.workflow ? `${check.workflow} / ${check.name}` : check.name;
}

/** 结论的文案；没有译名的原样显示。 */
export function conclusionText(conclusion: string): string {
	return i18n.t(`toolRender.github.status.${conclusion}`, {
		defaultValue: conclusion,
	});
}

function header(intro: string, detail: PullDetail): string {
	return [
		intro,
		i18n.t("thread.pr.prompt.pull", { url: detail.url }),
		i18n.t("thread.pr.prompt.head", {
			commit: `${detail.repo}@${detail.headSha}`,
		}),
		"",
		i18n.t("thread.pr.prompt.external"),
	].join("\n");
}

/** 头提交的 CI 失败：PR 链接、头提交、每项检查的失败步骤与日志末尾。`logs` 按 job id 给日志，或读取失败的原因。 */
export function formatCiPrompt(
	detail: PullDetail,
	head: CommitChecks,
	logs: ReadonlyMap<number, JobLog | { error: string }>,
): string {
	const blocks = [header(i18n.t("thread.pr.prompt.ci"), detail)];
	const listed = head.failures.slice(0, PROMPT_CHECKS);
	for (const f of listed) {
		const lines = [
			i18n.t("thread.pr.prompt.check", {
				name: inline(checkName(f)),
				conclusion: inline(conclusionText(f.conclusion)),
			}),
		];
		if (f.steps.length > 0)
			lines.push(
				i18n.t("thread.pr.prompt.steps", {
					steps: f.steps.map(code).join(", "),
				}),
			);
		if (f.url)
			lines.push(i18n.t("thread.pr.prompt.source", { url: inline(f.url) }));
		const log = f.jobId === undefined ? undefined : logs.get(f.jobId);
		if (!log) lines.push(i18n.t("thread.pr.prompt.noLog"));
		else if ("error" in log)
			lines.push(i18n.t("thread.pr.prompt.logFailed", { error: log.error }));
		else {
			const tail = stripAnsi(log.tail);
			const fence = quoteFence(tail);
			lines.push(
				i18n.t(
					log.truncated
						? "thread.pr.prompt.logTruncated"
						: "thread.pr.prompt.log",
				),
				`${fence}text`,
				tail,
				fence,
			);
		}
		blocks.push(lines.join("\n"));
	}
	const more = head.failureCount - listed.length;
	if (more > 0)
		blocks.push(i18n.t("thread.pr.prompt.moreChecks", { count: more }));
	return blocks.join("\n\n");
}

export function reviewPlace(
	thread: Pick<Schemas["GitHubReviewThread"], "path" | "line">,
): string {
	return thread.line ? `${thread.path}:${thread.line}` : thread.path;
}

/** 未解决的评审意见：PR 链接、头提交，每条意见写明作者、位置与链接，正文放进引用块。 */
export function formatReviewPrompt(detail: PullDetail): string {
	const blocks = [header(i18n.t("thread.pr.prompt.reviews"), detail)];
	const listed = detail.reviews.threads.slice(0, PROMPT_REVIEWS);
	for (const r of listed)
		blocks.push(
			[
				i18n.t("thread.pr.prompt.review", {
					author: inline(r.author),
					place: inline(reviewPlace(r)),
				}),
				i18n.t("thread.pr.prompt.source", { url: r.url }),
				"",
				quoteBlock(normalizeQuote(r.body)),
			].join("\n"),
		);
	const more = detail.reviews.total - listed.length;
	if (more > 0)
		blocks.push(i18n.t("thread.pr.prompt.moreReviews", { count: more }));
	return blocks.join("\n\n");
}
