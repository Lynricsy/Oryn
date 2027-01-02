/** 线程内的模态对话框：会话树、fork、更换 orb（`SwapOrbDialog`）、报告、子 agent、btw、goal、标签、改名、附件（含公开发布）、分享、计划提案、调试、setup 日志。模型选择器锚在输入坞模型按钮上（`ThreadModelPicker`）。 */

import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useCallback,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useShareOverview } from "../../api/share-queries";
import { jobResultOf, withJobFrame } from "../../lib/async-jobs";
import {
	attachmentContentUrl,
	deleteAttachment,
	listThreadAttachments,
} from "../../lib/attachments";
import { compactionHint } from "../../lib/compaction-boundaries";
import { confirmAction } from "../../lib/confirm";
import { categoryParts } from "../../lib/context-segments";
import { isHiddenMessage } from "../../lib/custom-messages";
import { useDialogDraft, useMounted, useSettle } from "../../lib/dialog-draft";
import {
	formatBytes,
	formatCount,
	formatDateTime,
	formatDuration,
} from "../../lib/format";
import { rasterMime } from "../../lib/image-src";
import { isImeKeyEvent } from "../../lib/ime";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import type { ReportKind } from "../../lib/slash";
import { indexSpotlight, type SpotlightRecord } from "../../lib/spotlight";
import type {
	OmpCommand,
	ResponseData,
	RpcPlanProposalFrame,
	RpcSessionTreeNode,
	SessionState,
} from "../../omp/types";
import { realtime } from "../../realtime/socket";
import {
	describePlanApproval,
	forkThread,
	patchThread,
	pushLocalNotice,
	renameThread,
} from "../../state/actions";
import type { JsonRecord } from "../../state/message-builder";
import { agentQueryable, getThreadStore, useThread } from "../../state/stores";
import {
	subagentFileOf,
	subagentFiles,
	subagentLabel,
	subagentMessages,
	subagentName,
} from "../../state/subagent-entries";
import {
	type SubagentNode,
	subagentArchiveReason,
	subagentNodeOf,
	subagentRows,
	subagentTree,
	subagentVisualState,
} from "../../state/subagent-tree";
import { toolResultIdOf } from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import { uiStore, useUi } from "../../state/ui";
import { closeOnCompact } from "../layout/pane-parts";
import { Markdown } from "../markdown/Markdown";
import { AttachmentPublishButton } from "../share/AttachmentPublish";
import { ExportDialog } from "../share/ExportDialog";
import { ShareDialog } from "../share/ShareDialog";
import { AgentAvatar, agentStateLabel } from "../transcript/AgentAvatar";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { MessageView } from "../transcript/MessageView";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import { CopyButton } from "../ui/CopyButton";
import { Badge, Callout, Meter, type Tone, thresholdTone } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import {
	Button,
	Dialog,
	describeError,
	EmptyState,
	ErrorDetail,
	ErrorText,
	explainError,
	Field,
	IconButton,
	Radio,
	Select,
	TextArea,
	TextInput,
	Toggle,
} from "../ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { StructuredView } from "../ui/StructuredView";
import { BtwDialog } from "./BtwDialog";
import { FileArt } from "./ConfirmArt";
import {
	ContextBar,
	ContextGauge,
	ContextTable,
	useContextParts,
} from "./ContextBreakdown";
import { SetupLogDialog } from "./EnvBanner";
import { JobDialog } from "./JobDialog";
import { KeptOrbFilesDialog } from "./KeptOrbs";
import { PlanTierPicker } from "./PlanTierPicker";
import { JOBS_POLL_MS, JobsReport, jobsRunning } from "./reports/JobsReport";
import {
	ConfirmStrip,
	ReportCard,
	ReportError,
	ReportLoading,
	ReportSection,
} from "./reports/parts";
import { SessionReport } from "./reports/SessionReport";
import { ToolsReport } from "./reports/ToolsReport";
import { UsageReport } from "./reports/UsageReport";
import { applyLeafSwitchDraft } from "./rewind";
import {
	type SteersContext,
	SubagentSteers,
	subagentSteersKey,
} from "./SubagentSteers";
import { SwapOrbDialog } from "./SwapOrbDialog";
import { useSubagentSnapshots } from "./subagent-snapshots";
import { useOrbOf } from "./ThreadHeader";

// 稳定的空数组，避免 zustand 选择器每次返回新引用
const NO_LABELS: readonly string[] = [];

/** 打开对话框时向 agent 拉一次数据。 */
export function useRpc<T extends OmpCommand>(
	threadId: string,
	frame: T,
	enabled = true,
	staleTime?: number,
) {
	return useQuery({
		queryKey: ["rpc", threadId, frame],
		enabled,
		retry: false,
		...(staleTime !== undefined ? { staleTime } : {}),
		queryFn: () =>
			realtime.cmd(threadId, frame) as Promise<ResponseData<T["type"]>>,
	});
}

async function refreshState(threadId: string) {
	const state = (await realtime.cmd(threadId, {
		type: "get_state",
	})) as SessionState;
	getThreadStore(threadId)
		.getState()
		.apply([{ type: "state", state }]);
}

// ---------------------------------------------------------------- 会话树

interface TreeRow {
	node: RpcSessionTreeNode;
	depth: number;
}

function flattenTree(nodes: readonly RpcSessionTreeNode[]): TreeRow[] {
	const children = new Map<string | null, RpcSessionTreeNode[]>();
	for (const n of nodes) {
		const list = children.get(n.parentId) ?? [];
		list.push(n);
		children.set(n.parentId, list);
	}
	const ids = new Set(nodes.map((n) => n.entryId));
	const roots = nodes.filter(
		(n) => n.parentId === null || !ids.has(n.parentId),
	);
	const out: TreeRow[] = [];
	const walk = (n: RpcSessionTreeNode, depth: number) => {
		out.push({ node: n, depth });
		const kids = (children.get(n.entryId) ?? []).sort(
			(a, b) => a.timestamp - b.timestamp,
		);
		// 单子节点链不增加缩进，只有分叉处才缩进
		for (const k of kids) walk(k, kids.length > 1 ? depth + 1 : depth);
	};
	for (const r of roots.sort((a, b) => a.timestamp - b.timestamp)) walk(r, 0);
	return out;
}

function SessionTreeDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const tree = useRpc(threadId, { type: "get_session_tree" });
	const [filter, setFilter] = useState<"all" | "user" | "labeled">("all");
	const [q, setQ] = useState("");
	const [selected, setSelected] = useState<string | null>(null);
	const [summarize, setSummarize] = useState(false);
	const [instructions, setInstructions] = useState("");
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const [labelDraft, setLabelDraft] = useState<string | null>(null);
	const rows = useMemo(() => flattenTree(tree.data?.tree ?? []), [tree.data]);
	const visible = rows.filter(({ node }) => {
		if (filter === "user" && node.role !== "user") return false;
		if (filter === "labeled" && !node.label) return false;
		if (
			q &&
			!`${node.textPreview} ${node.label ?? ""}`
				.toLowerCase()
				.includes(q.toLowerCase())
		)
			return false;
		return true;
	});
	const jump = async () => {
		if (!selected) return;
		setBusy(true);
		setError(null);
		try {
			const frame = {
				type: "switch_leaf" as const,
				entryId: selected,
				...(summarize
					? {
							summarize: true,
							...(instructions ? { customInstructions: instructions } : {}),
						}
					: {}),
			};
			const res = await realtime.cmd(threadId, frame, 600_000);
			await applyLeafSwitchDraft(threadId, res);
			if (res.askReanswerCommitted === true)
				await realtime.cmd(threadId, { type: "resume_after_ask_reanswer" });
			onClose();
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};
	const saveLabel = async (entryId: string, label: string) => {
		await realtime.cmd(
			threadId,
			label
				? { type: "set_entry_label", entryId, label }
				: { type: "set_entry_label", entryId },
		);
		setLabelDraft(null);
		void tree.refetch();
	};
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t("tree.title")}
			footer={
				<>
					{busy && summarize && (
						<Button
							variant="danger"
							onClick={() =>
								void realtime.cmd(threadId, { type: "abort_branch_summary" })
							}
						>
							{t("tree.abortSummary")}
						</Button>
					)}
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={busy}
						disabled={!selected}
						onClick={() => void jump()}
					>
						{t("tree.jump")}
					</Button>
				</>
			}
		>
			<div className="mb-2 flex flex-wrap items-center gap-2">
				<TextInput
					className="max-w-60"
					placeholder={t("tree.search")}
					value={q}
					onChange={(e) => setQ(e.target.value)}
				/>
				<Select
					className="w-full max-w-36"
					value={filter}
					onChange={setFilter}
					options={[
						{ value: "all", label: t("tree.filterAll") },
						{ value: "user", label: t("tree.filterUser") },
						{ value: "labeled", label: t("tree.filterLabeled") },
					]}
				/>
				<Toggle
					checked={summarize}
					onChange={setSummarize}
					label={t("tree.summarize")}
				/>
			</div>
			{summarize && (
				<TextInput
					className="mb-2"
					placeholder={t("tree.summaryInstructions")}
					value={instructions}
					onChange={(e) => setInstructions(e.target.value)}
				/>
			)}
			<ErrorText error={error} />
			<LoadError query={tree} />
			{tree.isPending && <Skeleton variant="text" count={8} />}
			<ul className="flex flex-col gap-px">
				{visible.map(({ node, depth }) => (
					<li key={node.entryId}>
						<div
							className={`flex min-h-8 items-center gap-2 rounded-sm px-2 py-1 text-sm transition-colors duration-150 ${selected === node.entryId ? "bg-hover" : "hover:bg-hover/60"}`}
							style={{ paddingLeft: `${0.5 + Math.min(depth, 8) * 1}rem` }}
						>
							<button
								type="button"
								className="flex min-w-0 flex-1 items-center gap-2 text-left"
								onClick={() => setSelected(node.entryId)}
							>
								<span
									className={`h-2 w-2 shrink-0 rounded-full ${node.onActiveBranch ? "bg-accent" : "bg-border-strong"}`}
									title={node.onActiveBranch ? t("tree.active") : undefined}
								/>
								<span className="w-8 shrink-0 text-faint text-xs">
									{t(`tree.role.${node.role}`)}
								</span>
								<span className="min-w-0 flex-1 truncate">
									{node.textPreview || "…"}
								</span>
								{node.isLeaf && <Badge>{t("tree.leaf")}</Badge>}
								{node.label && (
									<Badge tone="accent" icon="pin">
										{node.label}
									</Badge>
								)}
							</button>
							{labelDraft !== null && selected === node.entryId ? (
								<form
									className="flex gap-1"
									onSubmit={(e) => {
										e.preventDefault();
										void saveLabel(node.entryId, labelDraft);
									}}
								>
									<TextInput
										autoFocus
										className="h-7 w-32"
										value={labelDraft}
										onChange={(e) => setLabelDraft(e.target.value)}
									/>
									<Button size="sm" type="submit">
										{t("common.save")}
									</Button>
								</form>
							) : (
								<IconButton
									icon="edit"
									box="xs"
									label={t("tree.editLabel")}
									onClick={() => {
										setSelected(node.entryId);
										setLabelDraft(node.label ?? "");
									}}
								/>
							)}
						</div>
					</li>
				))}
			</ul>
		</Dialog>
	);
}

// ---------------------------------------------------------------- fork

export function ForkDialog({
	threadId,
	entryId,
	onClose,
}: {
	threadId: string;
	entryId?: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const navigate = useNavigate();
	const [env, setEnv] = useState<"share" | "copy">("share");
	const orb = useOrbOf(threadId);
	const shareOnly = orb?.kind === "runner" || orb?.box === true;
	const open = useMounted();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("fork.title")}
			footer={
				<>
					<Button onClick={onClose}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={busy}
						onClick={async () => {
							setBusy(true);
							try {
								const from = location.pathname;
								const thread = await forkThread(threadId, env, entryId);
								// 附件列表里标着哪些被分叉用着，刚多了一条
								void qc.invalidateQueries({
									queryKey: ["attachments", threadId],
								});
								// 等的时候关掉了对话框或去了别的页面：人已经在做别的，不带走，给个入口
								if (!open.current || location.pathname !== from) {
									if (open.current) onClose();
									showToast({
										text: t("fork.done"),
										action: {
											label: t("fork.open"),
											run: () => navigate(`/t/${thread.id}`),
											leaves: true,
										},
									});
									return;
								}
								onClose();
								closeOnCompact();
								navigate(`/t/${thread.id}`);
							} catch (e) {
								setError(e);
							} finally {
								setBusy(false);
							}
						}}
					>
						{t("fork.submit")}
					</Button>
				</>
			}
		>
			<p className="mb-3 text-muted text-sm">
				{entryId ? t("fork.fromEntry") : t("fork.fromLeaf")}
			</p>
			<div className="flex flex-col gap-2">
				{/* runner（M11b）与 box（M23）不能连环境 fork（409 runner_unsupported / box_unsupported）：只有共用 */}
				{(shareOnly ? (["share"] as const) : (["share", "copy"] as const)).map(
					(v) => (
						// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
						<label
							key={v}
							className={`flex cursor-pointer gap-3 rounded-lg border p-3 transition-colors duration-150 ${env === v ? "border-accent bg-accent-soft" : "border-border bg-panel/60 hover:bg-hover"}`}
						>
							<Radio
								name="env"
								checked={env === v}
								onChange={() => setEnv(v)}
								className="mt-0.5"
							/>
							<span>
								<span className="block font-medium text-sm">
									{t(`fork.${v}`)}
								</span>
								<span className="block text-muted text-xs">
									{t(`fork.${v}Hint`)}
								</span>
							</span>
						</label>
					),
				)}
			</div>
			<ErrorText error={error} />
		</Dialog>
	);
}

// ---------------------------------------------------------------- 报告

type ContextReportData =
	| ResponseData<"get_context_report">
	| ResponseData<"get_context_breakdown">;

function ContextReport({
	threadId,
	data,
}: {
	threadId: string;
	data: ContextReportData;
}) {
	const { t } = useTranslation();
	const bounds = useThread(threadId, (s) => s.state?.compactionBoundaries);
	const activeModel = useThread(threadId, (s) => s.state?.model?.id);
	const detailed = "categories" in data ? data : undefined;
	const legacy = "breakdown" in data ? data.breakdown : undefined;
	const model = "model" in data ? data.model : activeModel;
	const b = detailed ?? legacy;
	const legacyParts = useContextParts(threadId, legacy);
	const parts = detailed ? categoryParts(detailed) : legacyParts;
	if (!b || !parts) return <StructuredView value={data} />;
	const percent = (b.usedTokens / Math.max(1, b.contextWindow)) * 100;
	const tone = thresholdTone(percent);
	return (
		<div className="flex flex-col gap-3 text-sm">
			{/* 总览：模型 + 已用 / 窗口 + 彩色分段量表 */}
			<div className="rounded-md border border-border bg-raised p-3">
				<div className="flex flex-wrap items-center gap-2">
					{model && (
						<Badge icon="sparkle" title={model}>
							{model}
						</Badge>
					)}
					<span className="flex-1" />
					<span
						className={`font-semibold text-lg tabular-nums leading-none ${tone === "err" ? "text-err" : tone === "warn" ? "text-warn" : ""}`}
					>
						{Math.round(percent)}%
					</span>
					<span className="text-faint text-xs tabular-nums">
						{formatCount(b.usedTokens)} / {formatCount(b.contextWindow)}
					</span>
				</div>
				<div className="mt-2.5">
					<ContextGauge bounds={bounds}>
						<ContextBar
							parts={parts}
							contextWindow={b.contextWindow}
							tone={tone}
							label={t("panel.context")}
						/>
					</ContextGauge>
				</div>
				{bounds && (
					<div className="mt-2 text-right text-faint text-xs tabular-nums">
						{compactionHint(t, bounds)}
					</div>
				)}
			</div>
			<ContextTable
				parts={parts}
				contextWindow={b.contextWindow}
				reserve={detailed?.autoCompactBufferTokens}
				free={detailed?.freeTokens}
			/>
			{detailed && (
				<div className="text-faint text-xs">{t("report.ctx.allocation")}</div>
			)}
		</div>
	);
}

/**
 * 报告对话框：各报告有专属渲染（上下文、用量、后台任务、工具、会话统计）；加载态带文案，读取失败可重试，
 * 底部「刷新」重读。后台任务有运行中的任务时每 2 秒自动刷新。
 */
function ReportDialog({
	threadId,
	report,
	onClose,
}: {
	threadId: string;
	report: ReportKind;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	// 与 useRpc 同一个 key（信息面板的上下文卡共用缓存）；多了后台任务的轮询
	// 19.9 即使关闭自动压缩也返回 null；旧 Core 不带字段。只在打开报告时计算分词归因。
	const hasCategories = useThread(
		threadId,
		(s) => s.state?.compactionBoundaries !== undefined && !!s.state.model,
	);
	const command =
		report === "get_context_report" && hasCategories
			? "get_context_breakdown"
			: report;
	const q = useQuery({
		queryKey: ["rpc", threadId, { type: command }],
		retry: false,
		refetchInterval: (query) =>
			report === "get_jobs" &&
			jobsRunning(query.state.data as ResponseData<"get_jobs"> | undefined)
				? JOBS_POLL_MS
				: false,
		queryFn: () => realtime.cmd(threadId, { type: command }),
	});
	const refetch = () => void q.refetch();
	const data = q.data;
	// 自动刷新时不再给手动刷新按钮（它会每 2 秒闪一次禁用态）
	const polling =
		report === "get_jobs" && jobsRunning(data as ResponseData<"get_jobs">);
	let body: ReactNode = null;
	if (q.isPending)
		body = <ReportLoading label={t(`report.loading.${report}`)} />;
	else if (q.isError)
		body = (
			<ReportError
				title={t(`report.failed.${report}`)}
				error={q.error}
				retrying={q.isFetching}
				onRetry={refetch}
			/>
		);
	else if (report === "get_context_report")
		body = (
			<ContextReport threadId={threadId} data={data as ContextReportData} />
		);
	else if (report === "get_usage")
		body = (
			<UsageReport
				threadId={threadId}
				data={data as ResponseData<"get_usage">}
			/>
		);
	else if (report === "get_jobs")
		body = (
			<JobsReport
				threadId={threadId}
				data={data as ResponseData<"get_jobs">}
				onChanged={refetch}
			/>
		);
	else if (report === "get_active_tools")
		body = <ToolsReport data={data as ResponseData<"get_active_tools">} />;
	else
		body = <SessionReport data={data as ResponseData<"get_session_stats">} />;
	return (
		<Dialog
			open
			wide
			onClose={onClose}
			title={t(`report.${report}`)}
			footer={
				q.isSuccess &&
				!polling && (
					<Button
						size="sm"
						variant="ghost"
						busy={q.isFetching}
						onClick={refetch}
					>
						<Icon name="refresh" size={13} />
						{t("report.refresh")}
					</Button>
				)
			}
		>
			{body}
		</Dialog>
	);
}

// ---------------------------------------------------------------- 子 agent

/**
 * 子 agent 派发树：实时帧、`get_subagents` 快照（`useSubagentSnapshots`）与已入库存档合并（`state/subagent-tree.ts`），
 * 信息面板与对话框共用，两处得到同一棵树。
 */
export function useSubagentTree(threadId: string) {
	const subs = useThread(threadId, (s) => s.subagents);
	const entries = useThread(threadId, (s) => s.entries);
	const snapshots = useSubagentSnapshots(threadId);
	const files = useMemo(() => subagentFiles(entries), [entries]);
	const nodes = useMemo(
		() =>
			subagentTree(
				subagentRows(
					Object.values(subs).flatMap((s) =>
						s.id ? [{ ...s, id: s.id }] : [],
					),
					snapshots ?? [],
					files,
				),
			),
		[subs, snapshots, files],
	);
	return { nodes, files };
}

/** 打开一行的对话框：只有存档的行指定其存档文件（较早主会话可能有同名存档）。 */
export function openSubagent(row: SubagentNode["row"]) {
	uiStore
		.getState()
		.open(
			row.file
				? { kind: "subagent", id: row.id, file: row.file }
				: { kind: "subagent", id: row.id },
		);
}

/** 对话框页头的上级 / 下级入口：状态头像 + 名字 + 标签，点开即换成它的对话框。 */
function SubagentLink({ node }: { node: SubagentNode }) {
	const { t } = useTranslation();
	const { row } = node;
	const state = subagentVisualState(row);
	const name = subagentName(row.id);
	return (
		<button
			type="button"
			onClick={() => openSubagent(row)}
			className="inline-flex h-6 min-w-0 max-w-64 shrink-0 items-center gap-1.5 rounded-full bg-inset pr-2.5 pl-0.5 text-muted text-xs ring-1 ring-border/60 transition-colors duration-150 hover:bg-hover hover:text-fg"
		>
			<AgentAvatar
				agent={row.agent}
				state={state}
				size={18}
				title={agentStateLabel(t, state, row.archiveReason) ?? name}
			/>
			<span className="shrink-0 font-medium text-fg">{name}</span>
			{row.description && (
				<span className="min-w-0 truncate text-faint">{row.description}</span>
			)}
		</button>
	);
}

// goal 的状态色调（未列出的状态用中性）；进行中不用强调色（强调色只给「需要你」的东西）
const GOAL_TONE: Record<string, Tone> = {
	active: "neutral",
	paused: "warn",
	"budget-limited": "warn",
	complete: "ok",
};

/** 从 agent 拉到的子 agent 转录，与下次续取的位置。 */
interface SubagentTranscript {
	sessionFile: string;
	nextByte: number;
	messages: ResponseData<"get_subagent_messages">["messages"];
}

/** 拉取子 agent 转录：有上次的结果时只取其后新增的部分；会话文件换了或变短（`reset`）时整份重来。 */
async function fetchSubagentTranscript(
	threadId: string,
	id: string,
	prev: SubagentTranscript | undefined,
): Promise<SubagentTranscript> {
	const res = await realtime.cmd(threadId, {
		type: "get_subagent_messages",
		subagentId: id,
		...(prev ? { fromByte: prev.nextByte } : {}),
	});
	const { sessionFile, nextByte, messages } = res;
	if (!prev || res.reset) return { sessionFile, nextByte, messages };
	if (sessionFile !== prev.sessionFile)
		return fetchSubagentTranscript(threadId, id, undefined);
	if (nextByte === prev.nextByte) return prev;
	return {
		sessionFile,
		nextByte,
		messages: messages.length ? [...prev.messages, ...messages] : prev.messages,
	};
}

/**
 * 一个子 agent 的会话，对话框与整页（`pages/SubagentPage.tsx`）共用。控制面已入库的子 agent 会话
 * （`<产物目录>/<id>.jsonl` 的条目）优先：有就直接展示、不再向 agent 拉取，orb 挂起时也能看；没有才用
 * `get_subagent_messages`（运行中每 2 秒取新增的部分）。历史补发追上快照之前不算「没有」：大会话的转录一份几十 MB，
 * 不能因为条目还在路上就去拉。`file` 指定存档（列表里的离线行）；只给 id 时取该 id 当前主会话的存档。
 * 指定的是较早主会话的同名存档时，它与在线的同 id 子 agent 不是同一个：不取实时状态、不发控制命令（`controllable` 为假）。
 */
export function useSubagentSession(
	threadId: string,
	id: string,
	file?: string,
) {
	const entries = useThread(threadId, (s) => s.entries);
	const { nodes, files } = useSubagentTree(threadId);
	// 派发层级：上级与直接下级
	const self = subagentNodeOf(nodes, files, id, file);
	const parent = self?.parent
		? nodes.find((n) => n.row.key === self.parent)
		: undefined;
	const children = self ? nodes.filter((n) => n.parent === self.row.key) : [];
	const saved = subagentFileOf(files, id, file);
	const current =
		file === undefined || subagentFileOf(files, id)?.file === file;
	const liveSub = useThread(threadId, (s) =>
		Object.values(s.subagents).find((x) => x.id === id),
	);
	const sub = current ? liveSub : undefined;
	const queryable = useThread(threadId, agentQueryable);
	const controllable = queryable && current;
	const savedFile = saved?.file;
	const local = useMemo(
		() => (savedFile ? subagentMessages(entries, savedFile) : []),
		[entries, savedFile],
	);
	const caughtUp = useThread(
		threadId,
		(s) => s.snapshotReceived && s.lastSeq >= s.snapshotLastSeq,
	);
	const client = useQueryClient();
	const queryKey = ["rpc", threadId, "subagent-messages", id];
	const msgs = useQuery({
		queryKey,
		enabled: local.length === 0 && controllable && caughtUp,
		refetchInterval: sub && sub.status === "started" ? 2000 : false,
		retry: false,
		queryFn: () =>
			fetchSubagentTranscript(
				threadId,
				id,
				client.getQueryData<SubagentTranscript>(queryKey),
			),
	});
	/** 同名的别的存档（较早的一次运行）里的消息：发给这个 id 的插话读没读到要一起看。 */
	const earlier = useMemo(
		() =>
			files
				.filter((f) => f.id === id && f.file !== savedFile)
				.flatMap((f) => subagentMessages(entries, f.file)),
		[entries, files, id, savedFile],
	);
	const [error, setError] = useState<unknown>(null);
	const remote = msgs.data?.messages;
	const messages = useMemo(
		() =>
			local.length > 0 ? local : ((remote ?? []) as unknown as JsonRecord[]),
		[local, remote],
	);
	/**
	 * 发一条控制命令；失败时错误交给调用方显示，返回是否成功（引导成功才清空输入）。`timeoutMs` 给带附件的引导
	 * 放宽应答时限（见 `attachmentSendTimeoutMs`）。
	 */
	const act = useCallback(
		async (frame: OmpCommand, timeoutMs?: number): Promise<boolean> => {
			setError(null);
			try {
				await realtime.cmd(threadId, frame, timeoutMs);
				if (frame.type === "steer_subagent")
					void client.invalidateQueries({
						queryKey: subagentSteersKey(threadId, id),
					});
				return true;
			} catch (e) {
				setError(e);
				return false;
			}
		},
		[threadId, id, client],
	);
	// 只剩保存的转录（agent 不可查询 / 较早会话的同名存档）由头像的存档态与 tooltip 说明，控制照旧禁用
	const archiveReason =
		self?.row.archiveReason ?? subagentArchiveReason(queryable, current);
	const state: AgentVisualState = archiveReason
		? "archived"
		: self
			? subagentVisualState(self.row)
			: "unknown";
	const steers = useMemo((): SteersContext | null => {
		// 转录还没取到、打开的是较早的存档：说不出读没读到
		if (!current || (local.length === 0 && !msgs.isSuccess)) return null;
		const running = state === "running" || state === "pending";
		return {
			phase: running ? "running" : queryable ? "ended" : "offline",
			messages: [...earlier, ...messages],
		};
	}, [current, local, msgs.isSuccess, state, queryable, earlier, messages]);
	return {
		entries,
		self,
		parent,
		children,
		savedFile,
		steers,
		sub,
		controllable,
		/** 已入库的消息（有就不向 agent 拉取）。 */
		local,
		msgs,
		messages,
		error,
		act,
		agent: sub?.agent ?? saved?.agent,
		description: subagentLabel(sub?.description, saved),
		archiveReason,
		state,
		modelRole: self?.row.progress?.modelRole,
		model: self?.row.progress?.resolvedModel,
		progress: self?.row.progress,
		timing: self?.row.timing,
	};
}

/** 子 agent 的记录没能读取：说明原因，由主人点重试（不自动重发）。对话框与整页共用。 */
export function SubagentLoadFailed({
	msgs,
}: {
	msgs: { error: unknown; isFetching: boolean; refetch: () => unknown };
}): ReactNode {
	const { t } = useTranslation();
	return (
		<EmptyState icon="alert" title={t("subagent.loadFailed")}>
			<p role="alert" className="mb-3 [overflow-wrap:anywhere]">
				{describeError(msgs.error, t)}
			</p>
			<Button
				icon="refresh"
				busy={msgs.isFetching}
				onClick={() => void msgs.refetch()}
			>
				{t("subagent.retry")}
			</Button>
		</EmptyState>
	);
}

/**
 * 子 agent 对话框（转录里的 task 卡片、信息面板的子 agent 分组打开；侧栏打开的是整页 `SubagentPage`）。
 * agent 不可查询时控制按钮与引导输入禁用。
 */
export function SubagentDialog({
	threadId,
	id,
	file,
	onClose,
}: {
	threadId: string;
	id: string;
	file?: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const {
		entries,
		parent,
		children,
		savedFile,
		controllable,
		msgs,
		messages,
		error,
		act,
		agent,
		description,
		archiveReason,
		state,
		modelRole,
		model,
		steers,
	} = useSubagentSession(threadId, id, file);
	const [steer, setSteer] = useState("");
	const ctx: TranscriptContextValue = useMemo(() => {
		const results = new Map<string, JsonRecord>();
		const byTool = new Map<string, string>();
		let spotlight: Map<string, SpotlightRecord> | undefined;
		if (savedFile) {
			for (const e of entries) {
				if (e.file !== savedFile) continue;
				const callId = toolResultIdOf(e);
				if (callId) byTool.set(callId, e.file);
				spotlight = indexSpotlight(spotlight, e, callId);
			}
		}
		for (const m of messages)
			if (m.role === "toolResult" && typeof m.toolCallId === "string")
				results.set(m.toolCallId, m);
		// 子会话里调用返回后才结束的后台任务：卡片用存档里的最后一帧收尾
		if (savedFile)
			for (const e of entries) {
				if (e.file !== savedFile) continue;
				const job = jobResultOf(e);
				const base = job && results.get(job.toolCallId);
				if (job && base)
					results.set(
						job.toolCallId,
						withJobFrame(job.toolName, base, job.result),
					);
			}
		return {
			threadId,
			subSession: true,
			toolResults: results,
			sessionFiles: { byTool, spotlight, main: savedFile },
			liveTools: {},
			subagents: {},
			openSubagent: (sid) =>
				uiStore.getState().open({ kind: "subagent", id: sid }),
			forkFrom: () => undefined,
			rewindTo: () => undefined,
			labelEntry: () => undefined,
		};
	}, [messages, threadId, entries, savedFile]);
	const visible = useMemo(
		() =>
			messages.filter((m) => m.role !== "toolResult" && !isHiddenMessage(m)),
		[messages],
	);
	const sendSteer = () => {
		const message = steer.trim();
		if (!controllable || !message) return;
		void act({ type: "steer_subagent", subagentId: id, message }).then(
			(ok) => ok && setSteer(""),
		);
	};
	const dot = (
		<span aria-hidden className="text-ghost">
			·
		</span>
	);
	return (
		<Dialog
			open
			wide
			divided
			onClose={onClose}
			title={description ?? subagentName(id)}
			header={
				<header className="flex min-w-0 flex-col gap-3">
					<div className="flex min-w-0 items-start gap-3">
						<AgentAvatar
							agent={agent ?? ""}
							state={state}
							size={36}
							title={
								agentStateLabel(t, state, archiveReason) ??
								agent ??
								t("subagent.title")
							}
						/>
						<div className="min-w-0 flex-1">
							<h2
								className="line-clamp-2 text-pretty break-words font-semibold text-[17px] text-fg leading-6 tracking-tight"
								title={description ? undefined : id}
							>
								{description ?? subagentName(id)}
							</h2>
							<div
								data-testid="subagent-meta"
								className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-faint text-xs"
							>
								{agent && <Badge>{agent}</Badge>}
								{/* 没有描述时标题已经是编号 */}
								{description && (
									<span
										className="min-w-0 truncate font-mono text-muted"
										title={id}
									>
										{subagentName(id)}
									</span>
								)}
								{modelRole && (
									<>
										{dot}
										<span title={t("subagent.modelRole")}>{modelRole}</span>
									</>
								)}
								{model && (
									<>
										{dot}
										<span
											className="inline-flex min-w-0 items-center gap-1"
											title={t("subagent.model", { model })}
										>
											<ModelLogo model={model} size={12} />
											<span className="truncate">
												{shortModelName(
													model.split("/").pop() ?? model,
													modelBrand(model),
												)}
											</span>
										</span>
									</>
								)}
							</div>
						</div>
					</div>
					{/* 派发层级：宽屏与标题左缘对齐（头像 36px + 间距 12px） */}
					{(parent || children.length > 0) && (
						<nav
							aria-label={t("subagent.hierarchy")}
							className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-1.5 sm:pl-12"
						>
							{parent && (
								<>
									<span className="text-faint text-xs">
										{t("subagent.parent")}
									</span>
									<div className="flex min-w-0">
										<SubagentLink node={parent} />
									</div>
								</>
							)}
							{children.length > 0 && (
								<>
									<span className="self-start text-faint text-xs leading-6">
										{t("subagent.children", { n: children.length })}
									</span>
									<div className="flex min-w-0 flex-wrap gap-1.5">
										{children.map((c) => (
											<SubagentLink key={c.row.key} node={c} />
										))}
									</div>
								</>
							)}
						</nav>
					)}
				</header>
			}
			footer={
				<div className="flex w-full flex-col gap-2">
					<SubagentSteers threadId={threadId} id={id} steers={steers} />
					<ErrorText error={error} />
					<div className="flex w-full flex-wrap items-center gap-2">
						<form
							className="flex min-w-0 flex-1 basis-64 items-center gap-2"
							onSubmit={(e) => {
								e.preventDefault();
								sendSteer();
							}}
						>
							<TextInput
								className="min-w-0 flex-1"
								placeholder={t("subagent.steer")}
								value={steer}
								disabled={!controllable}
								onChange={(e) => setSteer(e.target.value)}
							/>
							<Button
								type="submit"
								variant="accent"
								icon="send"
								aria-label={t("common.send")}
								title={t("common.send")}
								className="w-8 shrink-0 px-0!"
								disabled={!controllable || !steer.trim()}
							/>
						</form>
						<span aria-hidden className="h-5 w-px bg-border max-sm:hidden" />
						<div className="flex shrink-0 items-center gap-1 max-sm:w-full max-sm:justify-end">
							<Button
								variant="ghost"
								icon="xCircle"
								disabled={!controllable}
								onClick={() =>
									void act({ type: "cancel_subagent", subagentId: id })
								}
							>
								{t("subagent.cancel")}
							</Button>
							<Button
								variant="ghost"
								icon="restart"
								disabled={!controllable}
								onClick={() =>
									void act({ type: "revive_subagent", agentId: id })
								}
							>
								{t("subagent.revive")}
							</Button>
							<Button
								variant="danger"
								icon="stop"
								disabled={!controllable}
								onClick={() =>
									void act({ type: "abort_subagent", agentId: id })
								}
							>
								{t("subagent.abort")}
							</Button>
						</div>
					</div>
				</div>
			}
		>
			{visible.length > 0 && <LoadError query={msgs} />}
			<TranscriptContext.Provider value={ctx}>
				{visible.length > 0 ? (
					// inline-size 容器：助手正文表格的伸出宽度（.md-wide 的 100cqw）以这里为界，不按视口算
					<div className="@container flex flex-col gap-2">
						{visible.map((m, i) => (
							// biome-ignore lint/suspicious/noArrayIndexKey: 子 agent 消息无稳定 id
							<MessageView key={i} message={m} live={false} />
						))}
					</div>
				) : msgs.isLoading ? (
					<Skeleton variant="text" count={6} />
				) : msgs.error ? (
					<SubagentLoadFailed msgs={msgs} />
				) : (
					<EmptyState icon="message" title={t("subagent.empty")}>
						{controllable ? t("subagent.emptyLive") : undefined}
					</EmptyState>
				)}
			</TranscriptContext.Provider>
		</Dialog>
	);
}

// ---------------------------------------------------------------- goal

type GoalStep =
	| "pause"
	| "resume"
	| "drop"
	| "budget"
	| "clearBudget"
	| "set"
	| "guided";

/** Core（rpc-modes / goals/runtime）对过时操作给的英文原文 → 中文说明的键；多半是目标已在对话框外变了。 */
const GOAL_CORE_REASONS: Record<
	string,
	| "noActiveToPause"
	| "noPausedToResume"
	| "noGoalToDrop"
	| "noActive"
	| "alreadyComplete"
> = {
	"No active goal to pause.": "noActiveToPause",
	"No paused goal to resume.": "noPausedToResume",
	"No paused goal.": "noPausedToResume",
	"No goal to drop.": "noGoalToDrop",
	"No active goal.": "noActive",
	"Goal is already complete.": "alreadyComplete",
};

/**
 * 目标对话框里一步操作失败：哪一步（标题）+ 为什么（错误原文），就近显示在那一步所在的分区里。
 * Core 因目标已变（完成 / 暂停 / 放弃）拒绝时，先给中文说明并告知状态已重读，原文另起一行保留。
 */
function GoalFailure({
	step,
	error,
}: {
	step: GoalStep;
	error: unknown;
}): ReactNode {
	const { t } = useTranslation();
	const { text, detail } = explainError(error, t);
	const reason =
		error instanceof Error
			? GOAL_CORE_REASONS[error.message.trim()]
			: undefined;
	return (
		<Callout tone="err" role="alert" title={t(`goal.failed.${step}`)}>
			{reason ? (
				<>
					<span className="block break-words">
						{t(`goal.coreReason.${reason}`)} {t("goal.refreshed")}
					</span>
					<ErrorDetail>{(error as Error).message}</ErrorDetail>
				</>
			) : (
				<>
					<span className="block break-words">{text}</span>
					{detail && <ErrorDetail>{detail}</ErrorDetail>}
				</>
			)}
		</Callout>
	);
}

/** 目标在对话框外变化的信号：goal_updated 帧（reducer 写进 `state.goal`）里会影响对话框显示的字段。 */
function goalSignature(g: SessionState["goal"] | undefined): string {
	if (!g) return "";
	const { goal } = g;
	return [
		g.enabled,
		g.mode,
		goal.id,
		goal.status,
		goal.objective,
		goal.tokenBudget ?? "",
		goal.tokensUsed,
	].join("|");
}

/**
 * 目标对话框：当前目标（状态、用量、暂停 / 继续 / 丢弃）、预算（只调预算，`set_goal` 只带 `tokenBudget`）、
 * 设定新目标（已有进行中的目标时提示会替换；目标暂停时须先继续或丢弃）。丢弃前确认；失败就近显示在对应分区。
 * 写了新目标没设定就关对话框先确认（`lib/dialog-draft.ts`）。
 */
function GoalDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const goal = useRpc(threadId, { type: "get_goal" });
	const [objective, setObjective] = useState("");
	const [budget, setBudget] = useState("");
	const [nextBudget, setNextBudget] = useState("");
	const settle = useSettle(objective, onClose);
	const { dirty, leave } = useDialogDraft(
		objective.trim() !== "",
		false,
		onClose,
	);
	const [confirmDrop, setConfirmDrop] = useState(false);
	const [busy, setBusy] = useState<GoalStep | null>(null);
	const [failure, setFailure] = useState<{
		step: GoalStep;
		error: unknown;
	} | null>(null);
	const qc = useQueryClient();
	// 打开时 get_goal 照常重读（数据过期即重拉）；开着的时候目标也可能在对话框外变化（agent 完成、预算耗尽、
	// 别的端暂停）：Core 的 goal_updated 帧进了线程 store 的 state.goal，另外每个 agent 回合结束时都重读一次
	const goalSig = useThread(threadId, (s) => goalSignature(s.state?.goal));
	const precise = useThread(threadId, (s) => s.state?.preciseModeEnabled);
	const settled = useThread(threadId, (s) => !s.running);
	const seen = useRef({ goalSig, settled });
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只由目标信号与回合结束触发
	useEffect(() => {
		const prev = seen.current;
		seen.current = { goalSig, settled };
		const turnEnded = settled && !prev.settled;
		if (prev.goalSig !== goalSig || turnEnded) void goal.refetch();
	}, [goalSig, settled]);
	const act = async (step: GoalStep, frame: OmpCommand): Promise<boolean> => {
		setFailure(null);
		setBusy(step);
		try {
			await realtime.cmd(threadId, frame);
			await qc.invalidateQueries({ queryKey: ["rpc", threadId] });
			await refreshState(threadId);
			return true;
		} catch (error) {
			setFailure({ step, error });
			// 失败多半因为显示的状态已过时（如目标已完成时点暂停）：重读目标与会话状态，界面随之更正
			void qc.invalidateQueries({ queryKey: ["rpc", threadId] });
			void refreshState(threadId).catch(() => undefined);
			return false;
		} finally {
			setBusy(null);
		}
	};
	const failed = (...steps: GoalStep[]) =>
		failure && steps.includes(failure.step) ? (
			<GoalFailure step={failure.step} error={failure.error} />
		) : null;
	const g = goal.data;
	// 暂停的目标 `enabled` 为 false 但仍有目标；已放弃的不算
	const hasGoal = !!g?.objective && g.status !== "dropped";
	const paused = hasGoal && g?.status === "paused";
	const replacing = hasGoal && !!g?.enabled && g.status !== "complete";
	/** 已有暂停目标或开启精确模式时，Core 不接受新目标 */
	const blocked = paused || !!precise;
	const used = g?.tokensUsed ?? 0;
	const parsedBudget = Number(nextBudget);
	return (
		<Dialog
			open
			unsaved={dirty}
			onClose={leave}
			title={t("goal.title")}
			footer={
				goal.data !== undefined &&
				!blocked && (
					<>
						{/* 引导式设定只在没有目标时可用（Core 对进行中的目标会拒绝） */}
						{!replacing && (
							<Button
								pending={busy !== null}
								onClick={() =>
									void act(
										"guided",
										objective.trim()
											? { type: "guided_goal", initial: objective.trim() }
											: { type: "guided_goal" },
									).then((ok) => ok && settle(objective))
								}
							>
								{t("goal.guided")}
							</Button>
						)}
						<Button
							variant="primary"
							pending={busy !== null}
							disabled={!objective.trim()}
							onClick={() =>
								void act("set", {
									type: "set_goal",
									objective: objective.trim(),
									...(budget ? { tokenBudget: Number(budget) } : {}),
								}).then((ok) => {
									if (!ok) return;
									// 途中又改过的留着
									settle(objective, () => {
										setObjective("");
										setBudget("");
									});
								})
							}
						>
							{replacing ? t("goal.replace") : t("goal.set")}
						</Button>
					</>
				)
			}
		>
			{goal.isPending ? (
				<ReportLoading label={t("goal.loading")} />
			) : goal.isLoadingError ? (
				<ReportError
					title={t("goal.loadFailed")}
					error={goal.error}
					retrying={goal.isFetching}
					onRetry={() => void goal.refetch()}
				/>
			) : (
				<div className="flex flex-col gap-5">
					<LoadError query={goal} />
					{/* 没有目标时不单列「当前目标 / 当前没有目标」：下面的设定表单本身就说明了空态 */}
					{hasGoal && g ? (
						<ReportSection title={t("goal.current")}>
							<ReportCard className="flex flex-col gap-3">
								<div className="flex items-start gap-2">
									<Icon
										name="target"
										size={15}
										aria-hidden
										className="mt-0.5 shrink-0 text-faint"
									/>
									<p
										data-goal-objective
										className="min-w-0 flex-1 whitespace-pre-wrap break-words font-medium text-sm"
									>
										{g.objective}
									</p>
									<Badge tone={GOAL_TONE[g.status ?? "active"] ?? "neutral"}>
										{t(`goal.status.${g.status ?? "active"}`)}
									</Badge>
								</div>
								<div className="flex flex-col gap-1.5">
									<div className="flex flex-wrap items-baseline gap-x-3 text-faint text-xs tabular-nums">
										<span>
											{g.tokenBudget
												? t("goal.usedOf", {
														used: formatCount(used),
														budget: formatCount(g.tokenBudget),
													})
												: t("goal.usedNoBudget", { used: formatCount(used) })}
										</span>
										<span className="flex-1" />
										{(g.timeUsedSeconds ?? 0) > 0 && (
											<span>
												{t("goal.timeUsed", {
													d: formatDuration((g.timeUsedSeconds ?? 0) * 1000),
												})}
											</span>
										)}
									</div>
									{g.tokenBudget ? (
										<Meter
											value={used}
											max={g.tokenBudget}
											tone={thresholdTone((used / g.tokenBudget) * 100)}
											label={t("goal.usedOf", {
												used: formatCount(used),
												budget: formatCount(g.tokenBudget),
											})}
										/>
									) : null}
								</div>
								{confirmDrop ? (
									<ConfirmStrip
										label={t("goal.dropConfirmTitle")}
										body={t("goal.dropConfirmBody")}
										cancelLabel={t("goal.keep")}
										confirmLabel={t("goal.dropConfirm")}
										danger
										busy={busy === "drop"}
										onCancel={() => setConfirmDrop(false)}
										onConfirm={() =>
											void act("drop", {
												type: "set_goal",
												action: "drop",
											}).then((ok) => ok && setConfirmDrop(false))
										}
									/>
								) : (
									<div className="flex flex-wrap gap-2">
										{paused ? (
											<Button
												size="sm"
												icon="play"
												pending={busy !== null}
												onClick={() =>
													void act("resume", {
														type: "set_goal",
														action: "resume",
													})
												}
											>
												{t("goal.resume")}
											</Button>
										) : g.enabled ? (
											<Button
												size="sm"
												icon="pause"
												pending={busy !== null}
												onClick={() =>
													void act("pause", {
														type: "set_goal",
														action: "pause",
													})
												}
											>
												{t("goal.pause")}
											</Button>
										) : null}
										<Button
											size="sm"
											variant="danger"
											pending={busy !== null}
											onClick={() => {
												setFailure(null);
												setConfirmDrop(true);
											}}
										>
											{t("goal.drop")}
										</Button>
									</div>
								)}
								{failed("pause", "resume", "drop")}
							</ReportCard>
						</ReportSection>
					) : (
						// 重读后目标已不在（完成后被清掉、已放弃）：失败说明仍要留在原处
						failed("pause", "resume", "drop")
					)}

					{replacing && g && (
						<ReportSection title={t("goal.budgetTitle")}>
							<form
								className="flex flex-col gap-2"
								onSubmit={(e) => {
									e.preventDefault();
									if (!(parsedBudget > 0)) return;
									void act("budget", {
										type: "set_goal",
										tokenBudget: parsedBudget,
									}).then((ok) => ok && setNextBudget(""));
								}}
							>
								<div className="flex flex-wrap items-center gap-2">
									<span className="relative min-w-0 flex-1 basis-40">
										<TextInput
											inputMode="numeric"
											aria-label={t("goal.newBudget")}
											placeholder={
												g.tokenBudget
													? formatCount(g.tokenBudget)
													: t("goal.budgetPlaceholder")
											}
											value={nextBudget}
											onChange={(e) =>
												setNextBudget(e.target.value.replace(/\D/g, ""))
											}
											className="pr-16"
										/>
										<span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-faint text-xs">
											{t("goal.tokensUnit")}
										</span>
									</span>
									<Button
										type="submit"
										size="sm"
										pending={busy !== null}
										disabled={!(parsedBudget > 0)}
									>
										{t("goal.updateBudget")}
									</Button>
									{g.tokenBudget ? (
										<Button
											size="sm"
											variant="ghost"
											pending={busy !== null}
											onClick={() =>
												void act("clearBudget", {
													type: "set_goal",
													tokenBudget: null,
												})
											}
										>
											{t("goal.clearBudget")}
										</Button>
									) : null}
								</div>
								<p className="px-0.5 text-faint text-xs">
									{parsedBudget > 0
										? t("goal.budgetPreview", { n: formatCount(parsedBudget) })
										: t("goal.budgetHint")}
								</p>
								{failed("budget", "clearBudget")}
							</form>
						</ReportSection>
					)}

					<ReportSection
						title={replacing ? t("goal.replaceTitle") : t("goal.newTitle")}
					>
						{blocked ? (
							<Callout tone="neutral" role="status">
								{precise ? t("mode.exitPrecise") : t("goal.pausedBlocks")}
							</Callout>
						) : (
							<div className="flex flex-col gap-3">
								<Field label={t("goal.objective")}>
									<TextArea
										rows={3}
										value={objective}
										onChange={(e) => setObjective(e.target.value)}
									/>
								</Field>
								<Field label={t("goal.budget")} hint={t("goal.budgetHintNew")}>
									<TextInput
										inputMode="numeric"
										value={budget}
										onChange={(e) =>
											setBudget(e.target.value.replace(/\D/g, ""))
										}
									/>
								</Field>
								{/* 开始输入新目标时才提醒会替换，平时只靠分区标题「替换目标」 */}
								{replacing && objective.trim() && (
									<Callout tone="warn" role="status">
										{t("goal.replaceWarning")}
									</Callout>
								)}
								{failed("set", "guided")}
							</div>
						)}
					</ReportSection>
				</div>
			)}
		</Dialog>
	);
}

// ---------------------------------------------------------------- 标签 / 改名 / 线程标签

function EntryLabelDialog({
	threadId,
	entryId,
	onClose,
}: {
	threadId: string;
	entryId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const formId = useId();
	const [label, setLabel] = useState("");
	const [error, setError] = useState<unknown>(null);
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("label.title")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button type="submit" form={formId} variant="primary">
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				onSubmit={async (e) => {
					e.preventDefault();
					try {
						await realtime.cmd(
							threadId,
							label
								? { type: "set_label", entryId, label }
								: { type: "set_label", entryId },
						);
						onClose();
					} catch (err) {
						setError(err);
					}
				}}
			>
				<TextInput
					autoFocus
					value={label}
					placeholder={t("label.placeholder")}
					onChange={(e) => setLabel(e.target.value)}
				/>
			</form>
			<ErrorText error={error} />
		</Dialog>
	);
}

export function RenameDialog({
	threadId,
	onClose,
	submit = (title) => renameThread(threadId, title),
}: {
	threadId: string;
	onClose: () => void;
	/** 保存动作；缺省改名并同步给 agent（`renameThread`） */
	submit?: (title: string) => Promise<unknown>;
}) {
	const { t } = useTranslation();
	const formId = useId();
	const current = useThread(threadId, (s) => s.thread?.title ?? "");
	const [title, setTitle] = useState(current);
	const [error, setError] = useState<unknown>(null);
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("thread.rename")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button
						type="submit"
						form={formId}
						variant="primary"
						disabled={!title.trim()}
					>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				onSubmit={async (e) => {
					e.preventDefault();
					try {
						await submit(title.trim());
						onClose();
					} catch (err) {
						setError(err);
					}
				}}
			>
				<TextInput
					autoFocus
					value={title}
					// 全选，从头露出来（光标在末尾时长标题的开头会被卷走）
					onFocus={(e) => {
						const el = e.currentTarget;
						el.setSelectionRange(0, el.value.length, "backward");
					}}
					onChange={(e) => setTitle(e.target.value)}
				/>
			</form>
			<ErrorText error={error} />
		</Dialog>
	);
}

export function LabelsDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const formId = useId();
	const current = useThread(threadId, (s) => s.thread?.labels) ?? NO_LABELS;
	const [text, setText] = useState(current.join(", "));
	const [error, setError] = useState<unknown>(null);
	return (
		<Dialog
			open
			onClose={onClose}
			title={t("thread.labels")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.cancel")}
					</Button>
					<Button type="submit" form={formId} variant="primary">
						{t("common.save")}
					</Button>
				</>
			}
		>
			<form
				id={formId}
				onSubmit={async (e) => {
					e.preventDefault();
					const labels = text
						.split(",")
						.map((l) => l.trim())
						.filter(Boolean);
					try {
						await patchThread(threadId, { labels });
						onClose();
					} catch (err) {
						setError(err);
					}
				}}
			>
				<div className="min-w-0 flex-1">
					<Field label={t("thread.labelsHint")}>
						<TextInput
							autoFocus
							value={text}
							onChange={(e) => setText(e.target.value)}
						/>
					</Field>
				</div>
			</form>
			<ErrorText error={error} />
		</Dialog>
	);
}

// ---------------------------------------------------------------- 附件

function AttachmentsDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t, i18n } = useTranslation();
	// 行内只写到分钟的短日期（「11月21日 00:56」），完整日期时间放在悬停提示里
	const shortDate = new Intl.DateTimeFormat(i18n.language, {
		month: "short",
		day: "numeric",
		hour: "2-digit",
		minute: "2-digit",
	});
	const qc = useQueryClient();
	const key = ["attachments", threadId];
	const q = useQuery({
		queryKey: key,
		queryFn: () => listThreadAttachments(threadId),
	});
	const [error, setError] = useState<unknown>(null);
	const [deleting, setDeleting] = useState<string | null>(null);
	const [previewIndex, setPreviewIndex] = useState<number | null>(null);
	// 已发布附件的撤回要用发布记录的 id（附件列表只带 publicUrl）
	const overview = useShareOverview();
	const list = q.data ?? [];
	const gallery: LightboxImage[] = [];
	const galleryIndexById = new Map<string, number>();
	for (const a of list) {
		if (rasterMime(a.mime)) {
			galleryIndexById.set(a.id, gallery.length);
			gallery.push({
				src: attachmentContentUrl(a.id, true),
				alt: a.name,
				caption: a.name,
				filename: a.name,
			});
		}
	}
	return (
		<>
			<Dialog open wide onClose={onClose} title={t("attachments.title")}>
				{q.isPending && <Skeleton variant="rows" />}
				<LoadError query={q} />
				{/* 撤回公开链接要用发布记录：只在有已公开的附件时说明没读到 */}
				{list.some((a) => a.publicUrl) && <LoadError query={overview} />}
				<ErrorText error={error} />
				{q.isSuccess && list.length === 0 && (
					<EmptyState icon="attach" title={t("attachments.empty")}>
						{t("attachments.hint")}
					</EmptyState>
				)}
				<ul className="flex flex-col divide-y divide-border">
					{list.map((a) => {
						const gIdx = galleryIndexById.get(a.id);
						const previewImg = gIdx !== undefined ? gallery[gIdx] : undefined;
						return (
							// 第一行文件名、第二行元信息（大小 · 时间 · 已公开）；操作在宽屏靠右，窄屏另起一行与文字左缘对齐
							<li
								key={a.id}
								className="grid grid-cols-[2rem_minmax(0,1fr)] items-center gap-x-3 gap-y-1.5 py-2 text-sm sm:grid-cols-[2rem_minmax(0,1fr)_auto]"
							>
								{previewImg && gIdx !== undefined ? (
									<button
										type="button"
										onClick={() => setPreviewIndex(gIdx)}
										aria-label={`${a.name} — ${t("image.lightbox.fullscreen")}`}
										title={t("image.lightbox.fullscreen")}
										className="h-8 w-8 shrink-0 cursor-zoom-in overflow-hidden rounded-md border border-border bg-inset focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2"
									>
										<img
											src={previewImg.src}
											alt={a.name}
											loading="lazy"
											className="h-full w-full object-cover"
										/>
									</button>
								) : (
									<span className="grid h-8 w-8 place-items-center rounded-md border border-border bg-inset text-faint">
										<FileTypeIcon name={a.name} mime={a.mime} size={18} />
									</span>
								)}
								<span className="min-w-0">
									{previewImg && gIdx !== undefined ? (
										<button
											type="button"
											onClick={() => setPreviewIndex(gIdx)}
											className="block max-w-full cursor-zoom-in truncate text-left font-medium hover:underline"
											title={a.name}
										>
											{a.name}
										</button>
									) : (
										<span className="block truncate font-medium" title={a.name}>
											{a.name}
										</span>
									)}
									<span className="mt-0.5 flex min-w-0 items-center gap-1.5 whitespace-nowrap text-faint text-xs tabular-nums">
										<span>{formatBytes(a.size)}</span>
										<span aria-hidden>·</span>
										<time
											dateTime={new Date(a.createdAt).toISOString()}
											title={formatDateTime(a.createdAt)}
											className="truncate"
										>
											{shortDate.format(a.createdAt)}
										</time>
										{a.publicUrl && (
											<>
												<span aria-hidden>·</span>
												<span className="inline-flex shrink-0 items-center gap-1 text-muted">
													<Icon name="globe" size={12} aria-hidden />
													{t("publish.published")}
												</span>
												<CopyButton
													text={a.publicUrl}
													ariaLabel={t("publish.copyUrl")}
												/>
											</>
										)}
									</span>
								</span>
								<span className="col-start-2 -ml-2 flex flex-wrap items-center gap-1 sm:col-start-3 sm:ml-0">
									<AttachmentPublishButton
										attachment={a}
										published={overview.data?.files.find(
											(f) => f.attachmentId === a.id,
										)}
										onError={setError}
									/>
									<a
										href={attachmentContentUrl(a.id)}
										download={a.name}
										className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
									>
										<Icon name="download" size={13} aria-hidden />
										{t("attachments.download")}
									</a>
									<Button
										size="sm"
										variant="danger"
										icon="trash"
										busy={deleting === a.id}
										onClick={async () => {
											if (
												!(await confirmAction({
													title: t("attachments.deleteConfirm", {
														name: a.name,
													}),
													art: {
														title: t("attachments.deleteThis"),
														picture: <FileArt file={a} />,
													},
													body: (
														<>
															{t(
																overview.data?.files.some(
																	(f) => f.attachmentId === a.id,
																)
																	? "attachments.deleteConfirmBodyPublic"
																	: "attachments.deleteConfirmBody",
															)}
															{a.inForks && (
																<span className="mt-2 block">
																	{t("attachments.deleteForksLose")}
																</span>
															)}
														</>
													),
													action: t("common.delete"),
													danger: true,
												}))
											)
												return;
											setError(null);
											setDeleting(a.id);
											try {
												await deleteAttachment(a.id);
												await qc.invalidateQueries({ queryKey: key });
											} catch (e) {
												setError(e);
											} finally {
												setDeleting(null);
											}
										}}
									>
										{t("attachments.delete")}
									</Button>
								</span>
							</li>
						);
					})}
				</ul>
				{list.length > 0 && (
					<p className="mt-3 text-faint text-xs">
						{t("attachments.hint")} {t("publish.hint")}
					</p>
				)}
			</Dialog>
			{previewIndex !== null && gallery.length > 0 && (
				<ImageViewer
					images={gallery}
					initialIndex={previewIndex}
					onClose={() => setPreviewIndex(null)}
				/>
			)}
		</>
	);
}

// ---------------------------------------------------------------- 调试

function DebugDialog({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const debug = useThread(threadId, (s) => s.debug);
	return (
		<Dialog open wide onClose={onClose} title={t("debug.title")}>
			<p className="mb-2 text-muted text-xs">{t("debug.hint")}</p>
			{debug.length === 0 && <EmptyLine>{t("debug.empty")}</EmptyLine>}
			<div className="flex flex-col gap-2">
				{[...debug].reverse().map((d) => (
					<section
						key={d.key}
						className="overflow-hidden rounded-lg border border-border bg-inset"
					>
						<header className="flex items-center gap-2 border-border border-b px-2.5 py-1.5 text-faint text-xs">
							<Icon name="clock" size={12} aria-hidden />
							<span className="tabular-nums">{formatDateTime(d.ts)}</span>
							<Badge>{d.source}</Badge>
						</header>
						<pre className="overflow-auto px-2.5 py-2 font-mono text-2xs leading-relaxed">
							{JSON.stringify(d.frame, null, 2)}
						</pre>
					</section>
				))}
			</div>
		</Dialog>
	);
}

// ---------------------------------------------------------------- 计划提案

type PlanChoice = "execute" | "compact" | "keep_context" | "save" | "refine";
/** 三种执行方式（批准即派发）；仅保存与提修改意见是另外两条路，不在这组单选里。 */
type PlanMode = "execute" | "compact" | "keep_context";
const PLAN_MODES: readonly PlanMode[] = ["execute", "compact", "keep_context"];
/** 页脚的三种状态：选执行方式（默认）、写修改意见、填保存路径。 */
type PlanStep = "decide" | "refine" | "save";

/**
 * 计划提案：页头是计划标题与计划文件路径，正文是计划本身，页脚是审批台——先选执行方式（新会话 / 压缩 / 保留上下文，
 * 各带一句区别说明）与执行档位，再一键执行；「提修改意见」「仅保存」切换到各自的输入步骤，可返回。
 */
export function PlanProposalDialog({
	threadId,
	proposal,
}: {
	threadId: string;
	proposal: RpcPlanProposalFrame;
}) {
	const { t } = useTranslation();
	const modeName = useId();
	const [step, setStep] = useState<PlanStep>("decide");
	// 从修改意见 / 保存步骤返回时，焦点回到选中的执行方式（触发的「返回」钮随步骤卸载，不接住焦点就掉到 body）
	const [returned, setReturned] = useState(false);
	const [mode, setMode] = useState<PlanMode>("execute");
	const [feedback, setFeedback] = useState("");
	// 相对路径由 Core 按会话工作目录解析（同 omp TUI），默认文件名即可直接保存
	const [savePath, setSavePath] = useState(proposal.suggestedFileName);
	// 执行档位（omp TUI 的「continue with」滑条）：Core 给出两个以上才可选，初始为 defaultTier
	const tiers = (proposal.tiers?.length ?? 0) > 1 ? proposal.tiers : undefined;
	const [tier, setTier] = useState(
		proposal.defaultTier ?? proposal.tiers?.[0]?.role ?? "",
	);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	// 收起时记下当时的 `planReviewNonce`：`/plan-review`（uiStore.reviewPlan）递增它，胶囊即回到对话框
	const reviewNonce = useUi((s) => s.planReviewNonce);
	const [hiddenAt, setHiddenAt] = useState<number | null>(null);
	const hidden = hiddenAt === reviewNonce;
	const submit = async (c: PlanChoice) => {
		setBusy(true);
		setError(null);
		try {
			let frame: OmpCommand;
			if (c === "refine")
				frame = { type: "plan_approval", approved: false, feedback };
			else if (c === "save")
				frame = {
					type: "plan_approval",
					approved: true,
					option: "save",
					savePath,
				};
			else
				frame = {
					type: "plan_approval",
					approved: true,
					option: c,
					...(tiers && tier ? { role: tier } : {}),
				};
			const data = await realtime.cmd(threadId, frame, 600_000);
			getThreadStore(threadId).getState().patchLocal({ planProposal: null });
			// 对话框随即卸载：保存路径、未派发的原因落成转录里的本地提示
			const r = describePlanApproval(data);
			if (r) pushLocalNotice(threadId, r.level, t(r.key, { ...r.params }));
		} catch (e) {
			setError(e);
		} finally {
			setBusy(false);
		}
	};
	const goto = (s: PlanStep) => {
		setError(null);
		setReturned(s === "decide");
		setStep(s);
	};
	if (hidden) {
		// 输入坞玻璃托盘里的一节：透明、无边框、无外边距
		return (
			<div className="flex items-center gap-2.5 px-3.5 py-2 text-sm">
				<Icon
					name="list"
					size={15}
					weight="bold"
					aria-hidden
					className="shrink-0 text-accent"
				/>
				<span className="min-w-0 flex-1 truncate">
					{t("plan.pending", { title: proposal.title })}
				</span>
				<Button size="sm" variant="accent" onClick={() => setHiddenAt(null)}>
					{t("plan.review")}
				</Button>
			</div>
		);
	}
	const back = (
		<Button
			variant="ghost"
			icon="back"
			className="-ml-2.5"
			disabled={busy}
			onClick={() => goto("decide")}
		>
			{t("common.back")}
		</Button>
	);
	let footer: ReactNode;
	if (step === "refine")
		footer = (
			<form
				className="flex w-full flex-col gap-3"
				onSubmit={(e) => {
					e.preventDefault();
					if (!busy && feedback.trim()) void submit("refine");
				}}
			>
				<Field label={t("plan.feedbackLabel")}>
					<TextArea
						rows={4}
						mono={false}
						autoFocus
						placeholder={t("plan.feedback")}
						value={feedback}
						onChange={(e) => setFeedback(e.target.value)}
						onKeyDown={(e) => {
							// ⌘/Ctrl + Enter 发送；单独 Enter 照常换行
							if (isImeKeyEvent(e.nativeEvent)) return;
							if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
								e.preventDefault();
								e.currentTarget.form?.requestSubmit();
							}
						}}
					/>
				</Field>
				<ErrorText error={error} />
				<div className="flex items-center gap-2">
					{back}
					<Button
						type="submit"
						variant="accent"
						icon="paperPlane"
						className="ml-auto"
						busy={busy}
						disabled={!feedback.trim()}
					>
						{t("plan.sendFeedback")}
					</Button>
				</div>
			</form>
		);
	else if (step === "save")
		footer = (
			<form
				className="flex w-full flex-col gap-3"
				onSubmit={(e) => {
					e.preventDefault();
					if (!busy && savePath.trim()) void submit("save");
				}}
			>
				<Field label={t("plan.savePath")} hint={t("plan.saveHint")}>
					<TextInput
						autoFocus
						className="font-mono"
						spellCheck={false}
						value={savePath}
						onChange={(e) => setSavePath(e.target.value)}
					/>
				</Field>
				<ErrorText error={error} />
				<div className="flex items-center gap-2">
					{back}
					<Button
						type="submit"
						variant="accent"
						icon="download"
						className="ml-auto"
						busy={busy}
						disabled={!savePath.trim()}
					>
						{t("plan.option.save")}
					</Button>
				</div>
			</form>
		);
	else
		footer = (
			<div className="flex w-full flex-col gap-3">
				<fieldset className="m-0 min-w-0 border-0 p-0">
					<legend className="mb-2 p-0 text-faint text-xs">
						{t("plan.mode.label")}
					</legend>
					<div className="grid gap-2 sm:grid-cols-3">
						{PLAN_MODES.map((m) => (
							// biome-ignore lint/a11y/noLabelWithoutControl: 控件为 Radio 组件（内含原生 input）
							<label
								key={m}
								className="flex min-w-0 cursor-pointer items-start gap-2.5 rounded-lg border border-border px-3 py-2 transition-[background-color,border-color] duration-150 hover:bg-raised has-checked:border-border-strong has-checked:bg-raised has-disabled:cursor-default sm:py-2.5"
							>
								<Radio
									name={modeName}
									value={m}
									className="mt-0.5"
									checked={mode === m}
									autoFocus={returned && mode === m}
									disabled={busy}
									onChange={() => setMode(m)}
								/>
								{/* 窄屏一行：名称 + 截断的说明；宽屏名称与说明上下两行 */}
								<span className="flex min-w-0 flex-1 items-baseline gap-2 sm:flex-col sm:items-start sm:gap-0.5">
									<span className="shrink-0 font-medium text-fg text-sm">
										{t(`plan.mode.${m}.title`)}
									</span>
									<span className="min-w-0 truncate text-muted text-xs sm:whitespace-normal sm:leading-snug">
										{t(`plan.mode.${m}.hint`)}
									</span>
								</span>
							</label>
						))}
					</div>
				</fieldset>
				<ErrorText error={error} />
				<div className="flex flex-wrap items-center gap-2">
					<Button
						variant="ghost"
						icon="edit"
						className="-ml-2.5"
						pending={busy}
						onClick={() => goto("refine")}
					>
						{t("plan.option.refine")}
					</Button>
					<Button
						variant="ghost"
						icon="download"
						pending={busy}
						onClick={() => goto("save")}
					>
						{t("plan.option.save")}
					</Button>
					{/* 执行档位与执行钮成一组：「交给谁」紧挨「执行」；窄屏这组独占一行，胶囊在左、执行钮撑满余下 */}
					<div className="ml-auto flex min-w-0 items-center gap-2 max-sm:w-full">
						{tiers && (
							<PlanTierPicker
								threadId={threadId}
								tiers={tiers}
								value={tier}
								onChange={setTier}
								disabled={busy}
							/>
						)}
						<Button
							variant="accent"
							className="shrink-0 max-sm:flex-1"
							busy={busy}
							onClick={() => void submit(mode)}
						>
							<Icon name="play" size={14} weight="fill" aria-hidden />
							{t(`plan.option.${mode}`)}
						</Button>
					</div>
				</div>
			</div>
		);
	return (
		<Dialog
			open
			wide
			divided
			onClose={() => setHiddenAt(uiStore.getState().planReviewNonce)}
			title={t("plan.title", { title: proposal.title })}
			header={
				<div className="flex min-w-0 items-start gap-3">
					<span className="grid h-9 w-9 shrink-0 place-items-center rounded-[10px] bg-accent-soft text-accent-ink">
						<Icon name="list" size={18} weight="bold" aria-hidden />
					</span>
					<div className="min-w-0 flex-1">
						<h2
							className="line-clamp-2 text-pretty break-words font-semibold text-[17px] text-fg leading-6 tracking-tight"
							title={proposal.title}
						>
							{proposal.title}
						</h2>
						<div className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
							<span className="shrink-0">{t("plan.kind")}</span>
							<span aria-hidden className="text-ghost">
								·
							</span>
							<span
								className="min-w-0 truncate font-mono"
								title={proposal.planFilePath}
							>
								{proposal.planFilePath}
							</span>
							<CopyButton
								text={proposal.planFilePath}
								ariaLabel={t("plan.copyPath")}
							/>
						</div>
					</div>
				</div>
			}
			footer={footer}
		>
			{/* 打开时 Dialog 把焦点给正文第一个可聚焦元素：给可滚动的计划正文本身，方向键即可滚动。
			    计划是 agent 推来的、焦点是程序移入的，此处不画焦点环（否则关闭钮 / 代码块复制钮会顶着粗环出现）；
			    Tab 之后的按钮仍有全局 :focus-visible 环 */}
			{/* biome-ignore lint/a11y/noNoninteractiveTabindex: 可滚动区域需要能用键盘聚焦以便方向键滚动 */}
			<div tabIndex={0} className="outline-none">
				<Markdown text={proposal.planContent} />
			</div>
		</Dialog>
	);
}

/** 渲染当前打开的线程对话框。 */
export function ThreadDialogs({ threadId }: { threadId: string }): ReactNode {
	const dialog = useUi((s) => s.dialog);
	const close = useCallback(() => {
		if (dialog) uiStore.getState().closeOnly(dialog);
	}, [dialog]);
	if (!dialog) return null;
	switch (dialog.kind) {
		case "rewind":
			// 原位回退由 ThreadScreen 直接在转录流与输入坞托盘里渲染，不弹模态对话框
			return null;
		case "tree":
			return <SessionTreeDialog threadId={threadId} onClose={close} />;
		case "fork":
			return (
				<ForkDialog
					threadId={threadId}
					entryId={dialog.entryId}
					onClose={close}
				/>
			);
		case "swapOrb":
			return <SwapOrbDialog threadId={threadId} onClose={close} />;
		case "report":
			return (
				<ReportDialog
					threadId={threadId}
					report={dialog.report}
					onClose={close}
				/>
			);
		case "model":
			// 模型选择器锚在输入坞的模型按钮上（ComposerMeta 的 ModelChip → ThreadModelPicker），不是居中对话框
			return null;
		case "subagent":
			return (
				<SubagentDialog
					threadId={threadId}
					id={dialog.id}
					file={dialog.file}
					onClose={close}
				/>
			);
		case "job":
			return (
				<JobDialog
					threadId={threadId}
					id={dialog.id}
					jobKey={dialog.key}
					onClose={close}
				/>
			);
		case "btw":
			return (
				<BtwDialog
					threadId={threadId}
					initialRecordId={dialog.recordId}
					onClose={close}
				/>
			);
		case "goal":
			return <GoalDialog threadId={threadId} onClose={close} />;
		case "label":
			return (
				<EntryLabelDialog
					threadId={threadId}
					entryId={dialog.entryId}
					onClose={close}
				/>
			);
		case "labels":
			return <LabelsDialog threadId={threadId} onClose={close} />;
		case "rename":
			return <RenameDialog threadId={threadId} onClose={close} />;
		case "debug":
			return <DebugDialog threadId={threadId} onClose={close} />;
		case "attachments":
			return <AttachmentsDialog threadId={threadId} onClose={close} />;
		case "share":
			return <ShareDialog threadId={threadId} onClose={close} />;
		case "export":
			// 换线程时整个重建：扫描结果与确认指纹只对原线程有效
			return (
				<ExportDialog key={threadId} threadId={threadId} onClose={close} />
			);
		case "keptOrbFiles":
			return <KeptOrbFilesDialog orbId={dialog.orbId} onClose={close} />;
		case "setupLog":
			return (
				<SetupLogDialog
					threadId={threadId}
					orbId={dialog.orbId}
					run={dialog.run}
					onClose={close}
				/>
			);
	}
}
