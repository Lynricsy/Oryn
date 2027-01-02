/**
 * `task` — spawn subagents. 头部读数是进度格与「完成数 / 总数」，有失败时写明几个完成、几个失败；展开体的输出段是
 * 子 agent 名册，一个子 agent 一行（状态、名字、当前动作或任务、用时），点开看任务说明、统计与结果。名册出来之前
 * （参数在流式、刚启动），输入段先列派工单；之后输入段只留共享上下文，不把每个子 agent 列两遍。
 * 形状见 oryn-core `tui/src/tools/task.ts`（`TaskToolDetails`、`AgentProgress`、`SingleResult`）。
 */
import { type CSSProperties, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { agentStateLabel } from "../../components/transcript/AgentAvatar";
import {
	AgentStatusAvatar,
	type AgentVisualState,
} from "../../components/ui/AgentStatusAvatar";
import { Icon } from "../../components/ui/icons";
import { agentDefaultGlyph } from "../../lib/avatar-defaults";
import { compactionBounds } from "../../lib/compaction-boundaries";
import { formatDuration, formatTokens } from "../../lib/format";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import { subagentActivity } from "../../state/subagent-tree";
import {
	AgentLink,
	Badge,
	type CellTone,
	jsonText,
	MarkdownBlock,
	Note,
	Output,
	ProgressCells,
	ResultText,
} from "../parts";
import type { ToolRenderer, ToolRenderHost, ToolRenderProps } from "../types";
import {
	detailsRecord,
	isAbortedResult,
	isRecord,
	normalizeWs,
	num,
	str,
	truncate,
} from "../util";

const MISSING_YIELD_PREFIX =
	"SYSTEM WARNING: Subagent exited without calling yield tool";

/** One spawned unit of work, normalized across the batch (`tasks[]`) and flat arg shapes. */
export interface TaskItemView {
	name: string | null;
	agent: string | null;
	/** Single-prompt instructions; null for a stepped spawn. */
	task: string | null;
	/** Ordered stages sent one prompt at a time (older `task.steps`); empty for a `task` spawn. */
	steps: string[];
	solutionSpace: string | null;
	isolated: boolean;
}

/** Read one item; args stream in token by token, so non-string steps (still partial) are skipped. */
function taskItem(entry: Record<string, unknown>): TaskItemView {
	return {
		name: str(entry.name),
		agent: str(entry.agent),
		task: str(entry.task),
		steps: Array.isArray(entry.steps)
			? entry.steps.filter((step) => typeof step === "string")
			: [],
		solutionSpace: str(entry.solutionSpace),
		isolated: entry.isolated === true,
	};
}

export function taskItems(args: Record<string, unknown>): TaskItemView[] {
	if (Array.isArray(args.tasks))
		return args.tasks.filter(isRecord).map(taskItem);
	const flat = taskItem(args);
	return flat.name || flat.task || flat.steps.length > 0 ? [flat] : [];
}

/** First non-blank line of the work: the `task`, else the first step. */
function taskBrief(item: TaskItemView): string | null {
	const text = item.task ?? item.steps[0] ?? "";
	const line = text.split("\n").find((l) => l.trim() !== "");
	return line ? normalizeWs(line) : null;
}

/** "Anna.Bob" nesting → "Anna>Bob" breadcrumb (mirrors the TUI's formatTaskId). */
function taskIdLabel(id: string): string {
	return id.includes(".") ? id.split(".").join(">") : id;
}

/** 一个子 agent 的结局：中止 / 合并失败 / 完成 / 失败，同 TUI 的划分。 */
export type Outcome = "done" | "mergeFailed" | "aborted" | "failed";

function outcomeOf(res: Record<string, unknown>): Outcome {
	if (res.aborted === true) return "aborted";
	if (num(res.exitCode) === 0) return str(res.error) ? "mergeFailed" : "done";
	return "failed";
}

/** 结果的头像状态：没合进来也算没成，和读数一个说法。 */
const OUTCOME_VISUAL: Record<Outcome, AgentVisualState> = {
	done: "done",
	mergeFailed: "failed",
	aborted: "aborted",
	failed: "failed",
};

const OUTCOME_CELL: Record<Outcome, CellTone> = {
	done: "ok",
	mergeFailed: "warn",
	aborted: "warn",
	failed: "err",
};

/** 进度帧的 `status`（Core 的 SubagentStatus）→ 头像状态；未知的写法按运行中。 */
const PROGRESS_VISUAL: Record<string, AgentVisualState> = {
	pending: "pending",
	running: "running",
	completed: "done",
	failed: "failed",
	aborted: "aborted",
};

const VISUAL_CELL: Partial<Record<AgentVisualState, CellTone>> = {
	pending: "idle",
	running: "accent",
	done: "ok",
	failed: "err",
	aborted: "warn",
};

/** 头像尺寸：名册行里比徽标略大，头部与派工单里与徽标同高。 */
const AVATAR_ROW = 18;
const AVATAR_INLINE = 14;

/**
 * agent 头像（M13 R12）+ 其后的内容（agent 名徽标或子 agent id）。头像由宿主渲染（站内读 agent 头像设置，
 * 分享页读公开身份）；宿主不提供时只用该 agent 的默认字形。参数卡没有运行状态，用 `unknown`。
 */
export function AgentTag({
	agent,
	state,
	host,
	size = AVATAR_INLINE,
	children,
}: {
	agent: string;
	state: AgentVisualState;
	host?: ToolRenderHost;
	size?: number;
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const label = agentStateLabel(t, state);
	const title = label ? `${agent} · ${label}` : agent;
	const Avatar = host?.AgentAvatar;
	return (
		<span className="tv-agent">
			{Avatar ? (
				<Avatar agent={agent} state={state} title={title} size={size} />
			) : (
				<AgentStatusAvatar
					face={undefined}
					fallbackGlyph={agentDefaultGlyph(agent)}
					state={state}
					size={size}
					title={title}
				/>
			)}
			{children}
		</span>
	);
}

/** 模型短名（完整 id 进悬停提示），与转录、输入坞一致。 */
function ModelName({ model }: { model: string }): ReactNode {
	return (
		<span className="tv-subagent-model" title={model}>
			{shortModelName(model.split("/").pop() ?? model, modelBrand(model))}
		</span>
	);
}

/** 当前这次调用的结构化结果：结束后是 result，运行中是 partial。 */
export function taskDetails(props: ToolRenderProps): {
	results: Record<string, unknown>[];
	progress: Record<string, unknown>[];
	totalMs: number | null;
} {
	const details = detailsRecord(props.result ?? props.partial);
	const list = (v: unknown) => (Array.isArray(v) ? v.filter(isRecord) : []);
	return {
		results: list(details?.results),
		progress: list(details?.progress),
		totalMs: num(details?.totalDurationMs),
	};
}

function Summary({ args, host }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const tasks = taskItems(args);
	// One badge when every spawn runs the same agent; mixed batches show each agent in the body.
	const agents = new Set(tasks.map((task) => task.agent));
	const agent = agents.size === 1 ? (tasks[0]?.agent ?? null) : null;
	const first = tasks.length > 0 ? tasks[0] : null;
	const label = first ? (first.name ?? taskBrief(first)) : null;
	return (
		<>
			{agent && (
				<AgentTag agent={agent} state="unknown" host={host}>
					<Badge tone="accent">{agent}</Badge>
				</AgentTag>
			)}
			{label && <span className="tv-muted">{truncate(label, 72)}</span>}
			{tasks.length > 1 && (
				<Badge>{t("toolRender.task.more", { count: tasks.length - 1 })}</Badge>
			)}
		</>
	);
}

/** 名册的一行：该子 agent 有最终结果时画结果，否则画它的最新进度。 */
export type RosterRow =
	| { kind: "result"; res: Record<string, unknown> }
	| { kind: "progress"; p: Record<string, unknown> };

/**
 * 名册按派工顺序（index）。混合批次（阻塞项与后台项同一次调用）里 `results` 只有阻塞项，`progress` 覆盖整批
 * （后台项只在这里），所以以 `progress` 为主干、按 id 换上已有的结果；对不上进度行的结果也各占一行。
 */
export function rosterOf(
	results: Record<string, unknown>[],
	progress: Record<string, unknown>[],
): RosterRow[] {
	const byId = new Map<string, Record<string, unknown>>();
	for (const res of results) {
		const id = str(res.id);
		if (id) byId.set(id, res);
	}
	const placed = new Set<Record<string, unknown>>();
	const rows: { row: RosterRow; index: number }[] = [];
	for (const p of progress) {
		const id = str(p.id);
		const res = id ? byId.get(id) : undefined;
		if (res) placed.add(res);
		rows.push({
			row: res ? { kind: "result", res } : { kind: "progress", p },
			index: num((res ?? p).index) ?? 0,
		});
	}
	for (const res of results)
		if (!placed.has(res))
			rows.push({ row: { kind: "result", res }, index: num(res.index) ?? 0 });
	return rows.sort((a, b) => a.index - b.index).map(({ row }) => row);
}

/** 名册里一行的头像状态 */
export function rowVisual(row: RosterRow): AgentVisualState {
	return row.kind === "result"
		? OUTCOME_VISUAL[outcomeOf(row.res)]
		: (PROGRESS_VISUAL[str(row.p.status) ?? ""] ?? "running");
}

function rowTone(row: RosterRow): CellTone {
	if (row.kind === "result") return OUTCOME_CELL[outcomeOf(row.res)];
	return VISUAL_CELL[rowVisual(row)] ?? "accent";
}

/** 名册里完成、未成功（失败 / 中止 / 合并失败）与还没结束的子 agent 各几个。 */
export function rosterCounts(rows: readonly RosterRow[]): {
	done: number;
	failed: number;
	active: number;
} {
	const counts = { done: 0, failed: 0, active: 0 };
	for (const row of rows) {
		const tone = rowTone(row);
		if (tone === "ok") counts.done++;
		else if (tone === "idle" || tone === "accent") counts.active++;
		else counts.failed++;
	}
	return counts;
}

/** 整次派工的结局：有成有败是 `part`，一个都没成是 `failed`；全部成功、还没结束或没有名册时不判断。 */
function outcome(props: ToolRenderProps): "part" | "failed" | null {
	const { results, progress } = taskDetails(props);
	const { done, failed, active } = rosterCounts(rosterOf(results, progress));
	if (active > 0 || failed === 0) return null;
	return done > 0 ? "part" : "failed";
}

/**
 * 右侧读数：每个子 agent 一格（完成绿、运行中强调色、排队空格、失败红）+ 完成数 / 总数；有失败时改写成
 * 「几个完成 · 几个失败」。全部结束后再给总用时。运行中还没有进度帧时按参数里的任务数全记排队。
 */
function Meta(props: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const { results, progress, totalMs } = taskDetails(props);
	const rows = rosterOf(results, progress);
	let tones: CellTone[];
	if (rows.length > 0) {
		tones = rows.map(rowTone);
	} else if (props.running) {
		tones = taskItems(props.args).map(() => "idle");
	} else {
		return null;
	}
	const total = tones.length;
	if (total === 0) return null;
	const { done, active, ...counts } = rosterCounts(rows);
	// 主人按了中断：卡头写「已中断」，没跑完的不再说成失败
	const failed = isAbortedResult(props.result) ? 0 : counts.failed;
	// 还有排队或运行中的子 agent（后台项）就不算结束
	const finished = rows.length > 0 && active === 0;
	return (
		<>
			<ProgressCells
				tones={tones}
				label={t("toolRender.task.progress", { done, total })}
			/>
			{failed > 0 ? (
				<>
					{done > 0 && (
						<span>{t("toolRender.task.sum.done", { count: done })}</span>
					)}
					<span className="tv-meta-err">
						{t("toolRender.task.sum.failed", { count: failed })}
					</span>
				</>
			) : (
				<span className={finished && done === total ? "tv-meta-ok" : undefined}>
					{done}/{total}
				</span>
			)}
			{finished && totalMs != null && totalMs > 0 && (
				<span>{formatDuration(totalMs)}</span>
			)}
		</>
	);
}

/** 名册行的统计读数（用时 · token · 请求 · 工具数 · 模型），间隔点分隔。 */
function Stats({ items }: { items: ReactNode[] }): ReactNode {
	const shown = items.filter(
		(item) => item != null && item !== "" && item !== false,
	);
	if (shown.length === 0) return null;
	return (
		<span className="tv-subagent-stats">
			{shown.map((item, i) => (
				<span key={i}>{item}</span>
			))}
		</span>
	);
}

/** 至多这么多个子 agent 时名册各行默认展开；再多就先只列状态，免得要滚好几屏才看得全。 */
const OPEN_ROWS = 3;

/** 名册行共用的部分：派工时给它的任务，以及默认是否展开。 */
interface RowBase {
	task?: TaskItemView;
	defaultOpen: boolean;
	host?: ToolRenderHost;
}

/**
 * 名册的一行：头像 + id（可钻入子会话）+ 描述 + 状态标 + 用时，点描述展开任务说明、统计与详情。
 * `now` 是运行中的当前动作：收起时代替描述，一眼看到它在做什么。
 */
function SubagentRow({
	id,
	agent,
	state,
	description,
	now,
	status,
	time,
	stats,
	task,
	defaultOpen,
	host,
	children,
}: RowBase & {
	id: string;
	agent: string | null;
	state: AgentVisualState;
	description: string | null;
	now?: string | null;
	status: ReactNode;
	/** 用时：收起时在行尾，展开后并进统计。 */
	time: ReactNode;
	stats: ReactNode[];
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(defaultOpen);
	const label = description ?? (task ? taskBrief(task) : null);
	const text = open ? label : (now ?? label);
	const link = (
		<AgentLink id={id} host={host}>
			{taskIdLabel(id)}
		</AgentLink>
	);
	return (
		<div className={`tv-subagent tv-subagent--${state}`} data-agent-id={id}>
			<div className="tv-subagent-head">
				<span className="tv-subagent-who">
					{agent ? (
						<AgentTag agent={agent} state={state} host={host} size={AVATAR_ROW}>
							{link}
						</AgentTag>
					) : (
						link
					)}
				</span>
				<button
					type="button"
					className="tv-subagent-toggle"
					aria-expanded={open}
					aria-label={
						text
							? undefined
							: t("toolRender.task.details", { id: taskIdLabel(id) })
					}
					title={label ? normalizeWs(label) : undefined}
					onClick={() => setOpen(!open)}
				>
					<span className="tv-subagent-desc">
						{text ? normalizeWs(text) : null}
					</span>
					{status}
					{!open && time && <span className="tv-subagent-time">{time}</span>}
					<span className="tv-subagent-chev" aria-hidden="true">
						<Icon name="chevronRight" size={11} />
					</span>
				</button>
			</div>
			{open && (
				<>
					<Stats
						items={[
							time,
							...stats,
							task?.isolated && t("toolRender.task.isolated"),
						]}
					/>
					{task && <TaskBody task={task} title={label} />}
					{children}
				</>
			)}
		</div>
	);
}

/** 子 agent 的最终输出：JSON（yield 的结构化数据）按 JSON 高亮，其余按 Markdown，超高时折叠。 */
function AgentOutput({
	text,
	error,
}: {
	text: string;
	error: boolean;
}): ReactNode {
	if (error) return <Output text={text} maxLines={6} error />;
	const json = jsonText(text);
	if (json !== null)
		return <Output text={json} lang="json" variant="code" maxLines={8} />;
	return (
		<div className="tv-subagent-out">
			<MarkdownBlock text={text} maxHeight={150} />
		</div>
	);
}

/** Final snapshot for one agent: status row, output preview, error/abort notes, isolation artifacts. */
function AgentResult({
	res,
	...row
}: RowBase & {
	res: Record<string, unknown>;
}): ReactNode {
	const { t } = useTranslation();
	const outcome = outcomeOf(res);
	const id = str(res.id) ?? "agent";
	const tokens = num(res.tokens);
	const requests = num(res.requests);
	const durationMs = num(res.durationMs);
	const model = str(res.resolvedModel);

	// The runtime prepends a one-line warning when a subagent never called
	// yield; lift it out of the output preview like the TUI does.
	let output = str(res.output) ?? "";
	let warning: string | null = null;
	const nl = output.indexOf("\n");
	const firstLine = (nl === -1 ? output : output.slice(0, nl)).trim();
	if (firstLine.startsWith(MISSING_YIELD_PREFIX)) {
		warning = firstLine;
		output = nl === -1 ? "" : output.slice(nl + 1).replace(/^\s*\n+/, "");
	}
	const error = str(res.error);
	const aborted = res.aborted === true;
	const abortReason = str(res.abortReason);
	const retryFailure = isRecord(res.retryFailure)
		? str(res.retryFailure.errorMessage)
		: null;
	const patchPath = str(res.patchPath);
	const branchName = str(res.branchName);
	const status =
		outcome === "done" ? null : (
			<Badge tone={outcome === "mergeFailed" ? "warn" : "err"}>
				{t(`toolRender.task.outcome.${outcome}`)}
			</Badge>
		);
	return (
		<SubagentRow
			id={id}
			agent={str(res.agent)}
			state={OUTCOME_VISUAL[outcome]}
			description={str(res.description)}
			status={
				<>
					{status}
					{res.truncated === true && (
						<Badge tone="warn">{t("toolRender.task.truncated")}</Badge>
					)}
				</>
			}
			time={durationMs != null ? formatDuration(durationMs) : null}
			stats={[
				tokens
					? t("toolRender.task.tokens", { n: formatTokens(tokens) })
					: null,
				requests ? t("toolRender.task.requests", { count: requests }) : null,
				model && <ModelName model={model} />,
			]}
			{...row}
		>
			{warning && <Note tone="warn">{warning}</Note>}
			{aborted && abortReason && <Note tone="err">{abortReason}</Note>}
			{retryFailure && retryFailure !== error && (
				<Note tone="err">{retryFailure}</Note>
			)}
			{output.trim() !== "" ? (
				<AgentOutput
					text={output}
					error={outcome === "failed" || outcome === "aborted"}
				/>
			) : (
				!error &&
				!abortReason && (
					<div className="tv-subagent-empty">
						{t("toolRender.task.noOutput")}
					</div>
				)
			)}
			{error && !aborted && error !== abortReason && (
				<Note tone={outcome === "mergeFailed" ? "warn" : "err"}>{error}</Note>
			)}
			{(patchPath || branchName) && (
				<div className="tv-subagent-artifact">
					<span className="tv-subagent-artifact-key">
						{patchPath
							? t("toolRender.task.patch")
							: t("toolRender.task.branch")}
					</span>
					<span className="tv-path">{patchPath ?? branchName}</span>
				</div>
			)}
		</SubagentRow>
	);
}

/** Live (still-running) snapshot for one agent: 已用时长与上下文占用、阶段 + 完成百分比、当前动作、限流重试。 */
function AgentProgressRow({
	p,
	toolCallId,
	...row
}: RowBase & {
	p: Record<string, unknown>;
	toolCallId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const { host } = row;
	const status = str(p.status) ?? "running";
	const state = PROGRESS_VISUAL[status] ?? "running";
	const agentId = str(p.id);
	const id = agentId ?? "agent";
	const live = state === "running";
	const percentRaw = num(p.completionPercent);
	const percent =
		percentRaw === null
			? null
			: Math.max(0, Math.min(100, Math.round(percentRaw)));
	const stage = str(p.stage);
	const activity = subagentActivity(p);
	const retry = isRecord(p.retryState) ? p.retryState : null;
	const toolCount = num(p.toolCount);
	const tokens = num(p.tokens);
	const durationMs = num(p.durationMs);
	const model = str(p.resolvedModel);
	const label = agentStateLabel(t, state);
	const contextTokens = num(p.contextTokens);
	const Elapsed = host?.AgentElapsed;
	const Context = host?.AgentContext;
	return (
		<SubagentRow
			id={id}
			agent={str(p.agent)}
			state={state}
			description={str(p.description)}
			now={live ? (activity?.intent ?? stage ?? activity?.tool) : null}
			status={
				state === "pending" || state === "failed" || state === "aborted" ? (
					<Badge tone={state === "pending" ? undefined : "err"}>{label}</Badge>
				) : null
			}
			time={
				live
					? Elapsed && <Elapsed id={id} toolCallId={toolCallId} />
					: durationMs
						? formatDuration(durationMs)
						: null
			}
			stats={[
				live && Context && contextTokens && model && (
					<Context
						id={agentId ?? undefined}
						toolCallId={toolCallId}
						tokens={contextTokens}
						model={model}
						compactionBoundaries={compactionBounds(p.compactionBoundaries)}
					/>
				),
				toolCount ? t("toolRender.task.tools", { count: toolCount }) : null,
				tokens
					? t("toolRender.task.tokens", { n: formatTokens(tokens) })
					: null,
				model && <ModelName model={model} />,
			]}
			{...row}
		>
			{live && (stage || percent !== null) && (
				<div className="tv-subagent-stage">
					<span className="tv-subagent-stage-text">{stage ?? label}</span>
					{percent !== null && (
						<>
							<span
								className="tv-subagent-meter"
								role="progressbar"
								aria-valuenow={percent}
								aria-valuemin={0}
								aria-valuemax={100}
								aria-label={t("toolRender.task.percent", { n: percent })}
								style={{ "--tv-frac": percent / 100 } as CSSProperties}
							/>
							<span className="tv-subagent-pct">{percent}%</span>
						</>
					)}
				</div>
			)}
			{live && activity && (
				<div className="tv-subagent-now">
					{activity.tool && (
						<span className="tv-subagent-tool" title={activity.tool}>
							{activity.tool}
						</span>
					)}
					{activity.intent && (
						<span className="tv-subagent-now-what" title={activity.intent}>
							{activity.intent}
						</span>
					)}
				</div>
			)}
			{retry && (
				<Note tone="warn">
					{t("toolRender.task.retry", {
						attempt: num(retry.attempt) ?? 1,
						max: num(retry.maxAttempts) ?? "?",
					})}
					{str(retry.errorMessage) &&
						` · ${truncate(normalizeWs(str(retry.errorMessage) ?? ""), 120)}`}
				</Note>
			)}
		</SubagentRow>
	);
}

/** 一段 Markdown 加一个小标签（派工单里的共享上下文、任务正文、分步）。 */
function Labeled({
	label,
	children,
}: {
	label: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="tv-dispatch-part">
			<div className="tv-dispatch-label">{label}</div>
			{children}
		</div>
	);
}

/** 一个子 agent 的任务正文（或分步）与解空间；正文和标题 `title` 是同一句时不再写。 */
function TaskBody({
	task,
	title,
}: {
	task: TaskItemView;
	title?: string | null;
}): ReactNode {
	const { t } = useTranslation();
	const text =
		title && task.task && normalizeWs(task.task) === normalizeWs(title)
			? null
			: task.task;
	if (!text && task.steps.length === 0 && !task.solutionSpace) return null;
	return (
		<div className="tv-dispatch-body">
			{text && <MarkdownBlock text={text} maxHeight={110} />}
			{task.steps.map((step, n) => (
				<Labeled
					key={n}
					label={t("toolRender.task.step", {
						n: n + 1,
						total: task.steps.length,
					})}
				>
					<MarkdownBlock text={step} maxHeight={90} />
				</Labeled>
			))}
			{task.solutionSpace && (
				<div className="tv-dispatch-space">
					<span className="tv-dispatch-label">
						{t("toolRender.task.solutionSpace")}
					</span>
					<span>{task.solutionSpace}</span>
				</div>
			)}
		</div>
	);
}

/**
 * 输入：共享上下文在最上；下面给还不在名册里的子 agent 各一张派工单（序号、头像与名字、agent 类型、隔离、任务）：
 * 名册出来之前是全部，之后只剩因并发上限还没开始的。已在名册里的，任务说明在名册那一行，这里不重复。
 */
function Input(props: ToolRenderProps): ReactNode {
	const { args, host } = props;
	const { t } = useTranslation();
	const context = str(args.context)?.trim();
	const { results, progress } = taskDetails(props);
	const listed = new Set(
		rosterOf(results, progress).map(
			(row, i) => num((row.kind === "result" ? row.res : row.p).index) ?? i,
		),
	);
	const tasks = taskItems(args)
		.map((task, index) => ({ task, index }))
		.filter(({ index }) => !listed.has(index));
	if (!context && tasks.length === 0) return null;
	return (
		<div className="tv-dispatch">
			{context && (
				<Labeled label={t("toolRender.task.context")}>
					<MarkdownBlock text={context} maxHeight={120} />
				</Labeled>
			)}
			{tasks.map(({ task, index: i }) => (
				<div key={task.name ?? i} className="tv-dispatch-item">
					<div className="tv-dispatch-head">
						<span className="tv-dispatch-num">{i + 1}</span>
						{task.name &&
							(task.agent ? (
								<AgentTag agent={task.agent} state="unknown" host={host}>
									<AgentLink id={task.name} host={host}>
										{taskIdLabel(task.name)}
									</AgentLink>
								</AgentTag>
							) : (
								<AgentLink id={task.name} host={host}>
									{taskIdLabel(task.name)}
								</AgentLink>
							))}
						{task.agent && (
							<span className="tv-dispatch-agent">
								{!task.name && (
									<AgentTag agent={task.agent} state="unknown" host={host}>
										{null}
									</AgentTag>
								)}
								{task.agent}
							</span>
						)}
						{task.isolated && <Badge>{t("toolRender.task.isolated")}</Badge>}
						{task.steps.length > 0 && (
							<Badge>
								{t("toolRender.task.steps", { count: task.steps.length })}
							</Badge>
						)}
					</div>
					<TaskBody task={task} />
				</div>
			))}
		</div>
	);
}

/** 名册底部的汇总：各结局计数、总 token、总用时。 */
function Footer({
	results,
	totalMs,
}: {
	results: Record<string, unknown>[];
	totalMs: number | null;
}): ReactNode {
	const { t } = useTranslation();
	const counts: Record<Outcome, number> = {
		done: 0,
		mergeFailed: 0,
		aborted: 0,
		failed: 0,
	};
	let tokens = 0;
	for (const res of results) {
		counts[outcomeOf(res)]++;
		tokens += num(res.tokens) ?? 0;
	}
	const parts: ReactNode[] = [];
	if (counts.done > 0)
		parts.push(
			<span className="tv-ok-text">
				{t("toolRender.task.sum.done", { count: counts.done })}
			</span>,
		);
	if (counts.mergeFailed > 0)
		parts.push(
			<span className="tv-warn-text">
				{t("toolRender.task.sum.mergeFailed", { count: counts.mergeFailed })}
			</span>,
		);
	if (counts.failed > 0)
		parts.push(
			<span className="tv-err-text">
				{t("toolRender.task.sum.failed", { count: counts.failed })}
			</span>,
		);
	if (counts.aborted > 0)
		parts.push(
			<span className="tv-err-text">
				{t("toolRender.task.sum.aborted", { count: counts.aborted })}
			</span>,
		);
	if (tokens > 0)
		parts.push(t("toolRender.task.tokens", { n: formatTokens(tokens) }));
	if (totalMs != null && totalMs > 0)
		parts.push(t("toolRender.task.wall", { d: formatDuration(totalMs) }));
	if (results.length < 2 || parts.length === 0) return null;
	return (
		<div className="tv-subagent-foot">
			{parts.map((part, i) => (
				<span key={i}>{part}</span>
			))}
		</div>
	);
}

/** 输出：各子 agent 的最终结果与汇总，运行中则是结构化进度；都没有时回落到结果文本。 */
function Result(props: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const { result, partial, running, host } = props;
	const { results, progress, totalMs } = taskDetails(props);
	// 按派工顺序（index）排：与输入段的派工单一一对应，子 agent 结束时行不跳位
	const rows = rosterOf(results, progress);
	if (rows.length > 0) {
		const tasks = taskItems(props.args);
		const defaultOpen = rows.length <= OPEN_ROWS;
		return (
			<>
				{results.length > 0 && result?.isError && (
					<ResultText result={result} maxLines={4} />
				)}
				<div className="tv-subagents">
					{rows.map((row, i) => {
						const rec = row.kind === "result" ? row.res : row.p;
						const base = {
							task: tasks[num(rec.index) ?? i],
							defaultOpen,
							host,
						};
						return row.kind === "result" ? (
							<AgentResult key={str(rec.id) ?? i} res={rec} {...base} />
						) : (
							<AgentProgressRow
								key={str(rec.id) ?? i}
								p={rec}
								toolCallId={props.toolCallId}
								{...base}
							/>
						);
					})}
				</div>
				<Footer results={results} totalMs={totalMs} />
			</>
		);
	}
	if (running && !result) {
		return (
			<div className="tv-subagent-empty">{t("toolRender.task.starting")}</div>
		);
	}
	return <ResultText result={result ?? partial} maxLines={12} />;
}

export const taskRenderer: ToolRenderer = {
	Summary,
	Meta,
	Input,
	Result,
	outcome,
	livePartial: true,
};
