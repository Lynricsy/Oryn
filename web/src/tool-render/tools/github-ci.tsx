/**
 * `github_ci_wait` / `github_ci_ack`（orb 扩展，经控制面 `github_ci_status` / `github_ci_ack`）的卡片。
 * 等待：运行中每次 onUpdate 的部分结果带 `CIWaitDetails`（phase=waiting），结束后结果带最终的同一形状。
 * 卡片据此给出 `repo#number` 与 PR 标题链接、头提交短 sha、总体状态与已等待时长、分项计数与进度格、
 * 逐项检查（失败置顶高亮；检查多时折叠通过的），结束且失败时附 failures 的日志尾。
 * 头部读数是进度格与结局。等待中来了新消息时等待转入后台任务（结果带 `details.async`），结果是转入那一刻的快照：
 * 结局写「已转入后台」，最终结论看任务（卡片头部的任务标记与展开体的任务输出）。
 * 确认：列出记下的与被忽略的检查 id。details 残缺时退回文本。
 */

import { type ReactNode, useContext, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon, type IconName } from "../../components/ui/icons";
import { asyncFrameOf } from "../../lib/async-jobs";
import { formatClock, formatDuration } from "../../lib/format";
import { ClipContext } from "../Clip";
import { SmartText } from "../generic";
import {
	Badge,
	type CellTone,
	ErrorBlock,
	ExpandToggle,
	Kv,
	KvGrid,
	Note,
	ProgressCells,
	type Tone,
} from "../parts";
import type { ToolRenderer, ToolRenderProps, ToolResultLike } from "../types";
import {
	detailsRecord,
	isRecord,
	num,
	replaceTabs,
	resultTextOf,
	str,
	stripAnsi,
	truncate,
} from "../util";
import { ExtLink, shortSha } from "./github";
import { RawReport } from "./job";

export const GITHUB_CI_WAIT_TOOL = "github_ci_wait";
export const GITHUB_CI_ACK_TOOL = "github_ci_ack";

// ---- details 解析（Contract：CIWaitDetails / CICheck / CIFailure；字段残缺或类型不对时当作没有） ----

type Phase = "waiting" | "done" | "timeout" | "aborted" | "closed";
const PHASES: readonly Phase[] = [
	"waiting",
	"done",
	"timeout",
	"aborted",
	"closed",
];

interface CheckRow {
	id: string;
	name: string;
	workflow: string | null;
	status: string;
	conclusion: string | null;
	url: string | null;
	startedAt: number | null;
	completedAt: number | null;
}

interface FailureRow {
	id: string;
	name: string;
	conclusion: string | null;
	url: string | null;
	logTail: string | null;
	logTruncated: boolean;
}

interface Counts {
	total: number;
	queued: number;
	inProgress: number;
	success: number;
	failure: number;
	skipped: number;
	neutral: number;
}

interface WaitView {
	repo: string | null;
	number: number | null;
	title: string | null;
	url: string | null;
	headSha: string | null;
	prState: string | null;
	state: string | null;
	phase: Phase;
	headChanged: boolean;
	/** 等待转入了后台任务：这是转入时的快照。 */
	background: boolean;
	startedAt: number | null;
	elapsedMs: number | null;
	/** 正在等 GitHub 额度恢复：恢复的时刻（毫秒）；检查现状是额度用尽前的。 */
	rateLimitedUntil: number | null;
	checks: CheckRow[];
	counts: Counts;
	failures: FailureRow[];
}

const FAILURE_CONCLUSIONS: Record<string, true> = {
	failure: true,
	timed_out: true,
	cancelled: true,
	action_required: true,
	startup_failure: true,
	error: true,
};
const PASS_CONCLUSIONS: Record<string, true> = { success: true };
const SKIP_CONCLUSIONS: Record<string, true> = { skipped: true, neutral: true };

/** 检查一项的归类：失败 / 进行中 / 排队 / 通过 / 跳过（含中性）/ 其他（已完成但结论不明，如 stale）。 */
type Kind = "err" | "run" | "queue" | "ok" | "skip" | "other";

function kindOf(check: Pick<CheckRow, "status" | "conclusion">): Kind {
	if (check.status === "in_progress") return "run";
	if (check.status === "queued") return "queue";
	const c = check.conclusion;
	if (c && FAILURE_CONCLUSIONS[c]) return "err";
	if (c && PASS_CONCLUSIONS[c]) return "ok";
	if (c && SKIP_CONCLUSIONS[c]) return "skip";
	return "other";
}

const KIND_RANK: Record<Kind, number> = {
	err: 0,
	run: 1,
	queue: 2,
	ok: 3,
	skip: 3,
	other: 3,
};

const KIND_ICON: Record<Kind, IconName> = {
	err: "xCircle",
	run: "circleHalf",
	queue: "circle",
	ok: "checkCircle",
	skip: "minusCircle",
	other: "circle",
};

/** 行样式沿用 run_watch 的作业行（`tv-gh-job--*`：图标着色、运行中呼吸）。 */
const KIND_ROW: Record<Kind, string> = {
	err: "err",
	run: "accent",
	queue: "idle",
	ok: "ok",
	skip: "skipped",
	other: "idle",
};

const KIND_CELL: Record<Kind, CellTone> = {
	err: "err",
	run: "accent",
	queue: "idle",
	ok: "ok",
	skip: "ok",
	other: "idle",
};

function checkOf(v: unknown): CheckRow | null {
	if (!isRecord(v)) return null;
	const id = str(v.id);
	const status = str(v.status);
	if (!id || !status) return null;
	return {
		id,
		name: str(v.name) ?? id,
		workflow: str(v.workflow),
		status,
		conclusion: str(v.conclusion),
		url: str(v.url),
		startedAt: num(v.startedAt),
		completedAt: num(v.completedAt),
	};
}

function failureOf(v: unknown): FailureRow | null {
	if (!isRecord(v)) return null;
	const id = str(v.id);
	if (!id) return null;
	return {
		id,
		name: str(v.name) ?? id,
		conclusion: str(v.conclusion),
		url: str(v.url),
		logTail: str(v.logTail),
		logTruncated: v.logTruncated === true,
	};
}

function countsOf(v: unknown, checks: readonly CheckRow[]): Counts {
	if (isRecord(v)) {
		const total = num(v.total);
		if (total !== null)
			return {
				total,
				queued: num(v.queued) ?? 0,
				inProgress: num(v.inProgress) ?? 0,
				success: num(v.success) ?? 0,
				failure: num(v.failure) ?? 0,
				skipped: num(v.skipped) ?? 0,
				neutral: num(v.neutral) ?? 0,
			};
	}
	const c: Counts = {
		total: checks.length,
		queued: 0,
		inProgress: 0,
		success: 0,
		failure: 0,
		skipped: 0,
		neutral: 0,
	};
	for (const check of checks) {
		const kind = kindOf(check);
		if (kind === "err") c.failure++;
		else if (kind === "run") c.inProgress++;
		else if (kind === "queue") c.queued++;
		else if (kind === "ok") c.success++;
		else if (check.conclusion === "skipped") c.skipped++;
		else if (check.conclusion === "neutral") c.neutral++;
	}
	return c;
}

/** CIWaitDetails → 视图；连 repo、number、checks 都没有时不是这个形状，返回 null。 */
function waitViewOf(result: ToolResultLike | undefined): WaitView | null {
	const d = detailsRecord(result);
	if (!d) return null;
	const rawChecks = Array.isArray(d.checks) ? d.checks : null;
	const repo = str(d.repo);
	const number = num(d.number);
	if (!rawChecks && !repo && number === null) return null;
	const checks: CheckRow[] = [];
	for (const item of rawChecks ?? []) {
		const check = checkOf(item);
		if (check) checks.push(check);
	}
	// Contract 已按失败 → 进行中 → 排队 → 其余排好；稳定排序再保证一次，失败项总在最前
	checks.sort((a, b) => KIND_RANK[kindOf(a)] - KIND_RANK[kindOf(b)]);
	const failures: FailureRow[] = [];
	if (Array.isArray(d.failures))
		for (const item of d.failures) {
			const failure = failureOf(item);
			if (failure) failures.push(failure);
		}
	const phase = str(d.phase);
	// 没有合法 phase 的不是 github_ci_wait 的结果形状（残缺或旧格式）：不当作「已结束」渲染，退回文本
	if (!phase || !(PHASES as readonly string[]).includes(phase)) return null;
	return {
		repo,
		number,
		title: str(d.title),
		url: str(d.url),
		headSha: str(d.headSha),
		prState: str(d.prState),
		state: str(d.state),
		phase: phase as Phase,
		headChanged: d.headChanged === true,
		background: asyncFrameOf(d) !== null,
		startedAt: num(d.startedAt),
		elapsedMs: num(d.elapsedMs),
		rateLimitedUntil: num(d.rateLimitedUntil),
		checks,
		counts: countsOf(d.counts, checks),
		failures,
	};
}

// ---- 结局 ----

type Outcome =
	| "waiting"
	| "background"
	| "success"
	| "failure"
	| "none"
	| "timeout"
	| "aborted"
	| "merged"
	| "closed"
	| "headChanged";

function outcomeOf(view: WaitView): Outcome {
	const phase = view.phase;
	if (phase === "closed") {
		if (view.headChanged) return "headChanged";
		return view.prState === "merged" ? "merged" : "closed";
	}
	if (phase === "waiting" && view.background) return "background";
	if (phase === "done") {
		if (view.state === "failure" || view.counts.failure > 0) return "failure";
		if (view.state === "none" || view.counts.total === 0) return "none";
		return "success";
	}
	return phase;
}

const OUTCOME_TONE: Record<Outcome, Tone | undefined> = {
	waiting: "accent",
	background: "accent",
	success: "ok",
	failure: "err",
	none: undefined,
	timeout: "warn",
	aborted: "warn",
	merged: undefined,
	closed: "warn",
	headChanged: "warn",
};

const OUTCOME_ICON: Record<Outcome, IconName> = {
	waiting: "hourglass",
	background: "stack",
	success: "checkCircle",
	failure: "xCircle",
	none: "minusCircle",
	timeout: "clock",
	aborted: "stop",
	merged: "merge",
	closed: "pullRequest",
	headChanged: "commit",
};

/** 检查状态 / 结论的文字（读屏与悬停用；图标形状本身也区分状态）。 */
function useCheckLabel(): (check: CheckRow) => string {
	const { t } = useTranslation();
	return (check) => {
		const key =
			check.status === "completed"
				? (check.conclusion ?? "completed")
				: check.status;
		switch (key) {
			case "success":
			case "failure":
			case "cancelled":
			case "skipped":
			case "timed_out":
			case "neutral":
			case "action_required":
			case "startup_failure":
			case "in_progress":
			case "queued":
			case "completed":
			case "error":
			case "stale":
				return t(`toolRender.github.status.${key}`);
			default:
				return key;
		}
	};
}

function prRef(view: WaitView | null, args: Record<string, unknown>): string {
	const repo = view?.repo ?? str(args.repo);
	const number = view?.number ?? num(args.number);
	if (number === null) return repo ?? "";
	return `${repo ?? ""}#${number}`;
}

// ---- github_ci_wait ----

function WaitSummary({ args, result, partial }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const view = waitViewOf(result ?? partial);
	const ref = prRef(view, args);
	return (
		<>
			{ref ? (
				<span>{ref}</span>
			) : (
				<span className="tv-faint">{t("toolRender.github.ci.currentPr")}</span>
			)}
			{view?.title && (
				<span className="tv-faint tv-sans">{truncate(view.title, 60)}</span>
			)}
		</>
	);
}

function WaitMeta({ result, partial }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const view = waitViewOf(result ?? partial);
	if (!view) return null;
	const outcome = outcomeOf(view);
	const { counts } = view;
	const done = counts.total - counts.queued - counts.inProgress;
	const tones = view.checks.map((c) => KIND_CELL[kindOf(c)]);
	const outcomeClass =
		outcome === "success"
			? "tv-meta-ok"
			: outcome === "failure"
				? "tv-meta-err"
				: OUTCOME_TONE[outcome] === "warn"
					? "tv-meta-warn"
					: undefined;
	return (
		<>
			<ProgressCells
				tones={tones}
				label={t("toolRender.github.ci.progress", {
					done,
					total: counts.total,
				})}
			/>
			{counts.total > 0 && (
				<span>
					{done}/{counts.total}
				</span>
			)}
			{counts.failure > 0 && outcome !== "failure" && (
				<span className="tv-meta-err">
					{t("toolRender.github.jobsFailed", { count: counts.failure })}
				</span>
			)}
			{/* 转入后台时头部已有任务标记，不再重复写结局 */}
			{outcome !== "waiting" && outcome !== "background" && (
				<span className={outcomeClass}>
					{outcome === "failure"
						? t("toolRender.github.jobsFailed", { count: counts.failure })
						: t(`toolRender.github.ci.outcome.${outcome}`)}
				</span>
			)}
		</>
	);
}

function WaitInput({ args }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const rows: ReactNode[] = [];
	const number = num(args.number);
	if (number !== null)
		rows.push(
			<Kv k="number" key="number">
				#{number}
			</Kv>,
		);
	const repo = str(args.repo);
	if (repo)
		rows.push(
			<Kv k="repo" key="repo">
				{repo}
			</Kv>,
		);
	const minutes = num(args.timeout_minutes);
	if (minutes !== null)
		rows.push(
			<Kv k="timeout_minutes" key="timeout">
				{t("toolRender.github.ci.minutes", { count: minutes })}
			</Kv>,
		);
	return rows.length > 0 ? <KvGrid>{rows}</KvGrid> : null;
}

/** 标题行：PR 编号与标题（外链）、头提交短 sha、总体状态与已等待时长。 */
function WaitHead({
	view,
	outcome,
}: {
	view: WaitView;
	outcome: Outcome;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="tv-ci-head">
			<span className="tv-gh-state" aria-hidden="true">
				<Icon name="pullRequest" size={13} />
			</span>
			<ExtLink href={view.url} className="tv-ci-pr">
				{view.number !== null && (
					<span className="tv-gh-num">
						{view.repo ?? ""}#{view.number}
					</span>
				)}
				{view.title && <span className="tv-gh-title">{view.title}</span>}
			</ExtLink>
			{view.headSha && (
				<span className="tv-gh-branch" title={view.headSha}>
					<Icon name="commit" size={11} />
					{shortSha(view.headSha)}
				</span>
			)}
			<Badge tone={OUTCOME_TONE[outcome]}>
				<span className="tv-ci-outcome">
					<Icon name={OUTCOME_ICON[outcome]} size={11} />
					{t(`toolRender.github.ci.outcome.${outcome}`)}
				</span>
			</Badge>
			{view.elapsedMs !== null && view.elapsedMs > 0 && (
				<span className="tv-ci-waited">
					{t("toolRender.github.ci.waited", {
						duration: formatDuration(view.elapsedMs),
					})}
				</span>
			)}
		</div>
	);
}

const COUNT_ITEMS: readonly {
	key: Exclude<keyof Counts, "total">;
	kind: Kind;
}[] = [
	{ key: "success", kind: "ok" },
	{ key: "failure", kind: "err" },
	{ key: "inProgress", kind: "run" },
	{ key: "queued", kind: "queue" },
	{ key: "skipped", kind: "skip" },
	{ key: "neutral", kind: "skip" },
];

/** 分项计数：图标 + 文字（不只靠颜色），零项不写。 */
function CountsLine({ counts }: { counts: Counts }): ReactNode {
	const { t } = useTranslation();
	const items = COUNT_ITEMS.filter((item) => counts[item.key] > 0);
	if (items.length === 0) return null;
	return (
		<ul className="tv-ci-counts">
			{items.map((item) => (
				<li
					key={item.key}
					className={`tv-ci-count tv-gh-job--${KIND_ROW[item.kind]}`}
				>
					<span className="tv-gh-job-icon" aria-hidden="true">
						<Icon name={KIND_ICON[item.kind]} size={11} />
					</span>
					{t(`toolRender.github.ci.count.${item.key}`, {
						count: counts[item.key],
					})}
				</li>
			))}
		</ul>
	);
}

/** 一项检查的耗时（毫秒）：已结束的是起止之差；进行中的是到这次快照为止已运行多久（`ran`）。 */
function checkTime(
	check: CheckRow,
	snapshotAt: number | null,
): { ms: number; ran: boolean } | null {
	if (check.startedAt === null) return null;
	if (check.completedAt !== null && check.completedAt >= check.startedAt)
		return { ms: check.completedAt - check.startedAt, ran: false };
	if (
		check.status === "in_progress" &&
		snapshotAt !== null &&
		snapshotAt > check.startedAt
	)
		return { ms: snapshotAt - check.startedAt, ran: true };
	return null;
}

function CheckItem({
	check,
	snapshotAt,
}: {
	check: CheckRow;
	snapshotAt: number | null;
}): ReactNode {
	const { t } = useTranslation();
	const label = useCheckLabel()(check);
	const kind = kindOf(check);
	const time = checkTime(check, snapshotAt);
	return (
		<li className={`tv-gh-job tv-gh-job--${KIND_ROW[kind]} tv-ci-check`}>
			<span
				className="tv-gh-job-icon"
				role="img"
				aria-label={label}
				title={label}
			>
				<Icon name={KIND_ICON[kind]} size={12} />
			</span>
			<ExtLink href={check.url} className="tv-gh-job-name">
				{check.name}
			</ExtLink>
			{check.workflow && (
				<span className="tv-ci-workflow">{check.workflow}</span>
			)}
			{kind === "err" && (
				<span className="tv-ci-conclusion" aria-hidden="true">
					{label}
				</span>
			)}
			{time && (
				<span className="tv-gh-job-time">
					{time.ran
						? t("toolRender.github.ci.ranFor", {
								duration: formatDuration(time.ms),
							})
						: formatDuration(time.ms)}
				</span>
			)}
		</li>
	);
}

/** 检查多于这个数时，通过 / 跳过的项默认收起（失败、进行中、排队的总是列出）。 */
const FOLD_OVER = 8;

/** 日志尾默认显示的行数：原因通常在末尾，收起的是前面的行。 */
const LOG_LINES = 14;

/** 等宽的日志尾：只露出末尾 `LOG_LINES` 行，前面的可展开。 */
function LogTail({ text }: { text: string }): ReactNode {
	const [expanded, setExpanded] = useState(false);
	const lines = useMemo(
		() => replaceTabs(stripAnsi(text)).replace(/\n+$/, "").split("\n"),
		[text],
	);
	// 整段铺开时才给全：原因在末尾，先露末尾
	const all = useContext(ClipContext).all;
	const collapsible = !all && lines.length > LOG_LINES + 1;
	const hidden = collapsible && !expanded ? lines.length - LOG_LINES : 0;
	return (
		<div className="tv-out">
			{collapsible && (
				<ExpandToggle
					expanded={expanded}
					hidden={lines.length - LOG_LINES}
					onToggle={() => setExpanded((v) => !v)}
				/>
			)}
			<pre className="tv-pre tv-scroll-x">{lines.slice(hidden).join("\n")}</pre>
		</div>
	);
}

function CheckList({
	checks,
	snapshotAt,
}: {
	checks: readonly CheckRow[];
	snapshotAt: number | null;
}): ReactNode {
	const { t } = useTranslation();
	const [showAll, setShowAll] = useState(false);
	const settled = (c: CheckRow) => {
		const kind = kindOf(c);
		return kind === "ok" || kind === "skip";
	};
	const foldable = checks.length > FOLD_OVER && checks.some(settled);
	const hidden = foldable ? checks.filter(settled).length : 0;
	const shown =
		foldable && !showAll ? checks.filter((c) => !settled(c)) : checks;
	return (
		<>
			{shown.length > 0 && (
				<ul className="tv-gh-jobs">
					{shown.map((check) => (
						<CheckItem key={check.id} check={check} snapshotAt={snapshotAt} />
					))}
				</ul>
			)}
			{foldable && (
				<button
					type="button"
					className="tv-expand"
					aria-expanded={showAll}
					onClick={() => setShowAll((v) => !v)}
				>
					{showAll
						? t("toolRender.github.ci.hidePassed")
						: t("toolRender.github.ci.showPassed", { count: hidden })}
				</button>
			)}
		</>
	);
}

/** 失败项的日志尾：每项一个标题行（名称外链、结论），等宽日志可展开；截断与没有日志都写明。 */
function FailureLogs({
	failures,
	label,
}: {
	failures: readonly FailureRow[];
	label: (check: CheckRow) => string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<section className="tv-ci-logs" aria-label={t("toolRender.github.ci.logs")}>
			{failures.map((f) => {
				const conclusion = label({
					id: f.id,
					name: f.name,
					workflow: null,
					status: "completed",
					conclusion: f.conclusion ?? "failure",
					url: f.url,
					startedAt: null,
					completedAt: null,
				});
				return (
					<div className="tv-ci-log" key={f.id}>
						<div className="tv-ci-log-head">
							<span className="tv-ci-log-icon" aria-hidden="true">
								<Icon name="xCircle" size={12} />
							</span>
							<ExtLink href={f.url} className="tv-ci-log-name">
								{f.name}
							</ExtLink>
							<span className="tv-ci-conclusion">{conclusion}</span>
						</div>
						{f.logTail ? (
							<>
								<LogTail text={f.logTail} />
								{f.logTruncated && (
									<div className="tv-gh-wait">
										{t("toolRender.github.ci.logTruncated")}
										{f.url && (
											<>
												{" · "}
												<ExtLink href={f.url}>
													{t("toolRender.github.ci.fullLog")}
												</ExtLink>
											</>
										)}
									</div>
								)}
							</>
						) : (
							<div className="tv-gh-wait">
								{t("toolRender.github.ci.noLog")}
							</div>
						)}
					</div>
				);
			})}
		</section>
	);
}

/** 结束得不寻常的几种结局：在标题行下写一句说明。 */
type NoteOutcome =
	| "background"
	| "timeout"
	| "aborted"
	| "merged"
	| "closed"
	| "headChanged";
const OUTCOME_NOTE: Record<NoteOutcome, "warn" | undefined> = {
	background: undefined,
	timeout: "warn",
	aborted: "warn",
	merged: undefined,
	closed: "warn",
	headChanged: "warn",
};

function WaitResult({ result, partial }: ToolRenderProps): ReactNode {
	const { t, i18n } = useTranslation();
	const label = useCheckLabel();
	const current = result ?? partial;
	const view = waitViewOf(current);
	const text = resultTextOf(current).trim();
	if (!view) {
		// details 缺失：错误照错误显示，其余退回文本（运行中是一行进度）
		if (result?.isError)
			return <ErrorBlock text={text || t("toolRender.generic.failed")} />;
		if (!text) return null;
		return result ? (
			<SmartText text={text} />
		) : (
			<div className="tv-gh-wait">{text}</div>
		);
	}
	const outcome = outcomeOf(view);
	const snapshotAt =
		view.startedAt !== null && view.elapsedMs !== null
			? view.startedAt + view.elapsedMs
			: null;
	const note = Object.hasOwn(OUTCOME_NOTE, outcome)
		? (outcome as NoteOutcome)
		: null;
	return (
		<>
			{result?.isError && (
				<ErrorBlock text={text || t("toolRender.generic.failed")} />
			)}
			<WaitHead view={view} outcome={outcome} />
			{note && (
				<Note tone={OUTCOME_NOTE[note]}>
					{t(`toolRender.github.ci.note.${note}`)}
				</Note>
			)}
			{view.rateLimitedUntil !== null && (
				<Note tone="warn">
					{t("toolRender.github.ci.note.rateLimited", {
						time: formatClock(view.rateLimitedUntil, i18n.language),
					})}
				</Note>
			)}
			<CountsLine counts={view.counts} />
			{view.checks.length > 0 ? (
				<CheckList checks={view.checks} snapshotAt={snapshotAt} />
			) : (
				<div className="tv-gh-wait">
					{outcome === "waiting" || outcome === "background"
						? t("toolRender.github.ci.noChecksYet")
						: t("toolRender.github.ci.noChecks")}
				</div>
			)}
			{view.failures.length > 0 && (
				<FailureLogs failures={view.failures} label={label} />
			)}
			{result && !result.isError && <RawReport text={text} />}
		</>
	);
}

export const githubCiWaitRenderer: ToolRenderer = {
	Summary: WaitSummary,
	Meta: WaitMeta,
	Input: WaitInput,
	Result: WaitResult,
	livePartial: true,
	// 等到了结果、结果是没过：和别的没成一样标出来
	outcome: ({ result }) => (ciFailed(result) ? "failed" : null),
};

/** 没过的检查叫什么；过了、还没跑完、认不出结果时为空。 */
export function ciFailed(result: ToolRenderProps["result"]): string[] | null {
	const view = result && waitViewOf(result);
	if (!view || outcomeOf(view) !== "failure") return null;
	return view.failures.map((f) => f.name);
}

// ---- github_ci_ack ----

function idsOf(v: unknown): string[] {
	return Array.isArray(v)
		? v.filter((id): id is string => typeof id === "string" && id !== "")
		: [];
}

function ackOf(
	result: ToolResultLike | undefined,
): { recorded: string[]; ignored: string[] } | null {
	const d = detailsRecord(result);
	if (!d || (!Array.isArray(d.recorded) && !Array.isArray(d.ignored)))
		return null;
	return { recorded: idsOf(d.recorded), ignored: idsOf(d.ignored) };
}

function AckSummary({ args }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const ref = prRef(null, args);
	const ids = idsOf(args.ids);
	return (
		<>
			{ref ? (
				<span>{ref}</span>
			) : (
				<span className="tv-faint">{t("toolRender.github.ci.currentPr")}</span>
			)}
			{ids.length > 0 && (
				<span className="tv-faint">
					{t("toolRender.github.ci.ack.ids", { count: ids.length })}
				</span>
			)}
		</>
	);
}

function AckMeta({ result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const ack = ackOf(result);
	if (!ack || result?.isError) return null;
	return (
		<>
			<span className={ack.recorded.length > 0 ? "tv-meta-ok" : undefined}>
				{t("toolRender.github.ci.ack.recordedCount", {
					count: ack.recorded.length,
				})}
			</span>
			{ack.ignored.length > 0 && (
				<span className="tv-meta-warn">
					{t("toolRender.github.ci.ack.ignoredCount", {
						count: ack.ignored.length,
					})}
				</span>
			)}
		</>
	);
}

function AckInput({ args }: ToolRenderProps): ReactNode {
	const rows: ReactNode[] = [];
	const number = num(args.number);
	if (number !== null)
		rows.push(
			<Kv k="number" key="number">
				#{number}
			</Kv>,
		);
	const repo = str(args.repo);
	if (repo)
		rows.push(
			<Kv k="repo" key="repo">
				{repo}
			</Kv>,
		);
	const ids = idsOf(args.ids);
	if (ids.length > 0)
		rows.push(
			<Kv k="ids" key="ids">
				<span className="tv-ci-ids">{ids.join(", ")}</span>
			</Kv>,
		);
	return rows.length > 0 ? <KvGrid>{rows}</KvGrid> : null;
}

function AckGroup({
	ids,
	kind,
	title,
	hint,
}: {
	ids: readonly string[];
	kind: "ok" | "skipped";
	title: string;
	hint?: string;
}): ReactNode {
	if (ids.length === 0) return null;
	return (
		<div className="tv-ci-ack">
			<div className="tv-ci-ack-head">
				{title}
				{hint && <span className="tv-faint"> · {hint}</span>}
			</div>
			<ul className="tv-gh-jobs">
				{ids.map((id) => (
					<li key={id} className={`tv-gh-job tv-gh-job--${kind}`}>
						<span className="tv-gh-job-icon" aria-hidden="true">
							<Icon
								name={kind === "ok" ? "checkCircle" : "minusCircle"}
								size={12}
							/>
						</span>
						<span className="tv-gh-job-name tv-ci-ids">{id}</span>
					</li>
				))}
			</ul>
		</div>
	);
}

function AckResult({ result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (!result) return null;
	const text = resultTextOf(result).trim();
	if (result.isError)
		return <ErrorBlock text={text || t("toolRender.generic.failed")} />;
	const ack = ackOf(result);
	if (!ack) return text ? <SmartText text={text} /> : null;
	if (ack.recorded.length === 0 && ack.ignored.length === 0)
		return (
			<div className="tv-gh-wait">{t("toolRender.github.ci.ack.none")}</div>
		);
	return (
		<>
			<AckGroup
				ids={ack.recorded}
				kind="ok"
				title={t("toolRender.github.ci.ack.recorded")}
			/>
			<AckGroup
				ids={ack.ignored}
				kind="skipped"
				title={t("toolRender.github.ci.ack.ignored")}
				hint={t("toolRender.github.ci.ack.ignoredHint")}
			/>
		</>
	);
}

export const githubCiAckRenderer: ToolRenderer = {
	Summary: AckSummary,
	Meta: AckMeta,
	Input: AckInput,
	Result: AckResult,
};
