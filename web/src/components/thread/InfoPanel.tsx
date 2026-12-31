/**
 * 线程信息栏，从上到下按「现在要看什么」排：
 * - 机器：一行（徽记、状态、CPU 和内存），失败的服务和要主人决定的事写在它上下；点开是规格、曲线、服务、环境；
 * - 待办（可编辑，`set_todos`）、这一轮改过的文件、子 agent（点开看进展、追加、停止）、后台任务、沙箱；
 * - 没推送的代码、上下文、项目待办各一行，点开看；最下面两列小字是查资料用的入口。
 * 点开的都是盖住整栏的一层（`info-parts.tsx` 的 `InfoLayers`），左上角返回。
 */

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
	memo,
	type ReactNode,
	useDeferredValue,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useBoxOfOrb } from "../../api/box-queries";
import type { Orb, Schemas } from "../../api/client";
import { isTodoDone, useProjectTodos } from "../../api/project-todos-queries";
import {
	useArchivedProjects,
	useCancelOrbSwap,
	useOrbMetrics,
	useProjects,
	useRollbackOrbSwap,
	useRunnerOfOrb,
	useServiceAction,
} from "../../api/queries";
import { copyToClipboard } from "../../lib/clipboard";
import { compactionHint } from "../../lib/compaction-boundaries";
import { confirmAction } from "../../lib/confirm";
import { type ContextPart, categoryParts } from "../../lib/context-segments";
import { clearSent } from "../../lib/dialog-draft";
import { lostReasonKey } from "../../lib/env-banner";
import {
	cpuShare,
	formatBytes,
	formatDateTime,
	formatMemoryMB,
	formatOrbCpus,
	formatOrbMemory,
	formatPercent,
	formatRelative,
	formatShortDateTime,
	formatTokens,
	formatUptime,
} from "../../lib/format";
import { keyed } from "../../lib/keys";
import { contentTabs } from "../../lib/orb-features";
import { useShownOrb } from "../../lib/orb-status";
import {
	renewFailKey,
	swapActive,
	swapBlock,
	swapFailed,
	swapFailKey,
	swapStageKey,
} from "../../lib/orb-swap";
import { threadFailureText } from "../../lib/thread-failure";
import { isCoordinatorThread } from "../../lib/thread-kind";
import {
	archiveFailLabel,
	archiveIssueLabel,
	restoreFailLabel,
} from "../../lib/workspace-archive";
import type { ResponseData, TodoItem, TodoPhase } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import {
	LONG_COMMAND_TIMEOUT_MS,
	restoreThreadWorkspace,
	wakeThread,
} from "../../state/actions";
import {
	agentQueryable,
	getThreadStore,
	useIndex,
	useThread,
} from "../../state/stores";
import { subagentName } from "../../state/subagent-entries";
import {
	type SubagentNode,
	subagentVisualState,
} from "../../state/subagent-tree";
import { uiStore, useUi } from "../../state/ui";
import { BoxStartLink } from "../boxes/BoxStartLink";
import { boxThreadLabel } from "../boxes/box-model";
import { LatestTurnRow } from "../changes/LatestTurnRow";
import { DesktopProfileRow } from "../desktop/profile-status";
import { ProjectTodoList } from "../project-todos/ProjectTodoList";
import { RailRow } from "../rail/parts";
import { agentStateLabel } from "../transcript/AgentAvatar";
import { SubagentNow, SubagentTime } from "../transcript/SubagentReadout";
import { Meter, type Tone, thresholdTone } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { DockerBadge } from "../ui/OrbBadges";
import { OrbEmblem } from "../ui/OrbEmblem";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	Menu,
	Sparkline,
	Spinner,
} from "../ui/primitives";
import { EmptyLine, Skeleton } from "../ui/QueryState";
import { CapabilitiesRow } from "./CapabilitiesSection";
import { ConfigCopiesRow } from "./ConfigCopies";
import {
	ContextBar,
	ContextGauge,
	ContextTable,
	useContextParts,
} from "./ContextBreakdown";
import { useSubagentTree } from "./Dialogs";
import { EnvRow } from "./EnvBanner";
import {
	BigValue,
	InfoBlock,
	InfoCells,
	InfoGroup,
	InfoLayer,
	InfoLayers,
	InfoLink,
	InfoRow,
	InfoSections,
	InfoTag,
	OrbMetricTiles,
	Spec,
	useInfoLayer,
} from "./info-parts";
import { JobsSection } from "./JobsSection";
import { KeptCodeRow } from "./KeptCode";
import { KeptOrbsRow } from "./KeptOrbs";
import { LinkedReposSection } from "./LinkedReposSection";
import { PressureNotice, ResizeNotice, TerminalAwakeNotice } from "./OrbResize";
import { SandboxSection } from "./SandboxSection";
import {
	faultyServices,
	ServiceLogDialog,
	ServicesRow,
} from "./ServicesSection";
import { SessionFilesRow } from "./SessionFiles";
import { SshSection } from "./SshSection";
import { SubagentFace } from "./SubagentFace";
import { SubagentLayer } from "./SubagentLayer";
import { SettledFold, useSettled } from "./settle";
import { useOrbOf } from "./ThreadHeader";

// 稳定的空数组，避免没有数据时分组和曲线因新引用而重算。
const NO_PHASES: readonly TodoPhase[] = [];
const NO_SAMPLES: readonly Schemas["OrbMetricSample"][] = [];

type OrbService = Schemas["OrbService"];
type SetupRun = NonNullable<Orb["lastSetup"]>;

/** 分组收起状态（`uiStore.collapsedCards`，所有线程共用并存 localStorage）。 */
function useCardFold(key: string) {
	const collapsed = useUi((s) => !!s.collapsedCards[key]);
	return {
		collapsed,
		onToggle: () => uiStore.getState().toggleCard(key),
	};
}

/** orb 停机时状态行右侧的唤醒按钮（打开线程页不会自动唤醒：冷启动代价高）。 */
function WakeButton({ threadId }: { threadId: string }) {
	const { t } = useTranslation();
	const [pending, setPending] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const wake = async () => {
		setPending(true);
		setError(null);
		try {
			await wakeThread(threadId);
		} catch (e) {
			setError(e);
		} finally {
			setPending(false);
		}
	};
	return (
		<div className="ml-auto flex min-w-0 flex-col items-end gap-1 text-right">
			<Button size="sm" busy={pending} onClick={() => void wake()}>
				{t("thread.orbWake")}
			</Button>
			{error !== null && <ErrorText error={error} />}
		</div>
	);
}

const FAULT_ACTION =
	"inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-full px-2 font-semibold transition-colors duration-150 disabled:opacity-40";

/** orb 块里的提示行：状态点 + 一句话，右侧是轻量的动作（不加底色，悬停才出浅底）。重启过程中点换成转圈，恢复后变绿。 */
function FaultLine({
	mark = "err",
	message,
	title,
	children,
}: {
	mark?: "err" | "ok" | "info" | "pending";
	message: ReactNode;
	title?: string;
	children?: ReactNode;
}) {
	return (
		<div className="flex min-h-9 flex-wrap items-center gap-x-2 gap-y-0.5 py-1.5 text-[0.8125rem] leading-[1.125rem]">
			{/* 点对着第一行；放不下时动作另起一行，原因不截 */}
			<div className="flex min-w-0 flex-[1_1_9rem] gap-2">
				{mark === "pending" ? (
					<span className="mt-[calc((1.125rem-12px)/2)] inline-flex h-3 w-3 shrink-0 text-faint">
						<Spinner size={12} />
					</span>
				) : (
					<span
						aria-hidden
						className={`mx-0.5 mt-[calc((1.125rem-8px)/2)] h-2 w-2 shrink-0 rounded-full ${mark === "ok" ? "bg-ok" : mark === "info" ? "bg-accent" : "bg-err"}`}
					/>
				)}
				{/* 重启的进度与结果由读屏播报 */}
				<span
					role="status"
					title={title}
					className="min-w-0 flex-1 [overflow-wrap:anywhere]"
				>
					{message}
				</span>
			</div>
			{children && (
				<span className="-mr-1.5 ml-auto flex shrink-0 items-center">
					{children}
				</span>
			)}
		</div>
	);
}

/** 重启后状态保持 `running` 这么久才算恢复：没有就绪探测的服务一拉起就是 running，短命的会在这段时间里退出、进退避。 */
export const RESTART_STABLE_MS = 5_000;
/** 「已恢复」显示多久后收起。 */
export const RESTART_RECOVERED_MS = 3_000;
/** 重启中最多等多久：orbd 60s 未就绪会标 unhealthy，再等不到结局（多半是实时连接断了）就按未恢复处理。 */
export const RESTART_GIVE_UP_MS = 90_000;

/**
 * 一次从提示行发起的重启，`step`：
 * - `sending` 请求在途；`waiting` 已被接受，但 orb 里还是重启前的旧状态（失败的旧状态不能当成结果）；
 * - `armed` 已看到重启后的非失败状态，从此再失败才算重启失败；
 * - `recovered` 稳定 running；`failed` 重启请求失败、重启后又失败、或等不到结局。
 * orbd 的结局：稳定 running、failed（连续短命）、unhealthy（60s 未就绪）；launch 失败直接回 stopped。
 */
interface RestartWatch {
	name: string;
	step: "sending" | "waiting" | "armed" | "recovered" | "failed";
}

/** `setWatch` 的更新函数：换到下一步；已收起（null）时不动。 */
const stepTo =
	(next: RestartWatch["step"]) =>
	(w: RestartWatch | null): RestartWatch | null =>
		w && { ...w, step: next };

const RESTART_FAILED: Partial<Record<OrbService["status"], true>> = {
	failed: true,
	unhealthy: true,
	stopped: true,
};

/**
 * orb 块的故障提示：失败的服务给出重启与日志（详情在「服务」入口行），重启过程中显示「重启中…」，
 * 结束后短暂显示「已恢复」或停在「仍然失败」；没有服务故障时退到 setup / resume 失败。
 * 自己持有重启状态，服务恢复后（已不在故障列表里）也要留在原位把结果说完。
 */
function FaultNotice({
	orb,
	faulty,
	failedRun,
}: {
	orb: Orb;
	faulty: readonly OrbService[];
	failedRun: SetupRun | undefined;
}) {
	const { t } = useTranslation();
	const action = useServiceAction(orb.id);
	const [watch, setWatch] = useState<RestartWatch | null>(null);
	const [log, setLog] = useState<string | null>(null);
	const name = watch?.name ?? faulty[0]?.name;
	const s = orb.services?.find((x) => x.name === name);
	const status = s?.status;
	const step = watch?.step;
	const pending = step === "sending" || step === "waiting" || step === "armed";
	useEffect(() => {
		if (step === "waiting" && status && !RESTART_FAILED[status])
			setWatch(stepTo("armed"));
		if (step !== "armed") return;
		if (status && RESTART_FAILED[status]) {
			setWatch(stepTo("failed"));
			return;
		}
		if (status !== "running") return;
		const timer = window.setTimeout(
			() => setWatch(stepTo("recovered")),
			RESTART_STABLE_MS,
		);
		return () => window.clearTimeout(timer);
	}, [step, status]);
	useEffect(() => {
		if (!pending) return;
		const timer = window.setTimeout(
			() => setWatch(stepTo("failed")),
			RESTART_GIVE_UP_MS,
		);
		return () => window.clearTimeout(timer);
	}, [pending]);
	useEffect(() => {
		// 「已恢复」说完就收起；停在「仍然失败」时服务自己好了也收起
		if (!(step === "recovered" || (step === "failed" && status === "running")))
			return;
		const timer = window.setTimeout(
			() => setWatch(null),
			step === "recovered" ? RESTART_RECOVERED_MS : 0,
		);
		return () => window.clearTimeout(timer);
	}, [step, status]);
	// 日志对话框跟着服务走，不跟提示行：重启中打开的日志在「已恢复」收起后仍开着；服务被移除才关
	const logOpen = log !== null && orb.services?.some((x) => x.name === log);
	useEffect(() => {
		if (log !== null && !logOpen) setLog(null);
	}, [log, logOpen]);
	const dialog = logOpen && (
		<ServiceLogDialog orbId={orb.id} name={log} onClose={() => setLog(null)} />
	);
	// 两种返回都把对话框放在第一格，位置不变，提示行收起时它不会重挂（日志不重新加载）
	if (!s || !name) {
		return (
			<>
				{dialog}
				{failedRun ? <EnvFault orbId={orb.id} run={failedRun} /> : null}
			</>
		);
	}
	const restart = () => {
		setWatch({ name, step: "sending" });
		action.mutate(
			{ name, action: "restart" },
			{
				onSuccess: (svc) =>
					setWatch(stepTo(RESTART_FAILED[svc.status] ? "failed" : "waiting")),
				onError: () => setWatch(stepTo("failed")),
			},
		);
	};
	// 重启中两个按钮都留在原处，重启钮变灰，不让日志钮跳位
	const logButton = (
		<button
			key="log"
			type="button"
			onClick={() => setLog(name)}
			className={`${FAULT_ACTION} text-muted text-sm hover:bg-hover hover:text-fg`}
		>
			{t("env.log")}
		</button>
	);
	const restartButton = (
		<button
			key="restart"
			type="button"
			disabled={Boolean(pending)}
			onClick={restart}
			className={`${FAULT_ACTION} text-accent-ink text-sm hover:bg-accent-soft`}
		>
			<Icon name="restart" size={15} weight="bold" aria-hidden />
			{t("panel.restart")}
		</button>
	);
	const who = <b className="font-semibold">{name}</b>;
	return (
		<>
			{dialog}
			{pending ? (
				<FaultLine
					mark="pending"
					message={
						<>
							{who} {t("panel.restarting")}
						</>
					}
				>
					{logButton}
					{restartButton}
				</FaultLine>
			) : step === "recovered" ? (
				<FaultLine
					mark="ok"
					message={
						<>
							{who} <span className="text-ok-ink">{t("panel.recovered")}</span>
						</>
					}
				/>
			) : step === "failed" ? (
				<FaultLine
					title={s.error}
					message={
						<>
							{who}{" "}
							<span className="font-medium text-err">
								{t("panel.stillFailing")}
							</span>
							{/* 结局是 failed 时「仍然失败」已经说了；未就绪、已停止要补一句 */}
							{s.status !== "failed" &&
								` · ${t(`services.status.${s.status}`)}`}
						</>
					}
				>
					{logButton}
					{restartButton}
				</FaultLine>
			) : (
				<FaultLine
					title={s.error}
					message={
						<>
							{who} {t(`services.status.${s.status}`)}
							{s.restarts > 0 &&
								t("panel.restartedTimes", { count: s.restarts })}
						</>
					}
				>
					{logButton}
					{restartButton}
				</FaultLine>
			)}
			<div className="empty:hidden">
				<ErrorText error={action.error} />
			</div>
		</>
	);
}

/** setup / resume 失败：日志就在提示行里。 */
function EnvFault({ orbId, run }: { orbId: string; run: SetupRun }) {
	const { t } = useTranslation();
	return (
		<FaultLine
			message={
				<>
					<b className="font-semibold">{t(`env.phase.${run.phase}`)}</b>{" "}
					{t("env.failed")}
				</>
			}
		>
			<button
				type="button"
				onClick={() =>
					uiStore.getState().open({ kind: "setupLog", orbId, run })
				}
				className={`${FAULT_ACTION} text-muted text-sm hover:bg-hover hover:text-fg`}
			>
				{t("env.log")}
			</button>
		</FaultLine>
	);
}

/** 「机器」里的一行规格：左边名字，右边值，值后面可以带一个动作。 */
function SpecRow({
	name,
	children,
	action,
	testId,
	title,
}: {
	name: string;
	children: ReactNode;
	action?: ReactNode;
	testId?: string;
	title?: string;
}): ReactNode {
	return (
		<div
			className="flex min-h-9 items-center gap-3 px-2 text-[0.84375rem]"
			data-testid={testId}
			title={title}
		>
			<dt className="w-[72px] shrink-0 text-muted">{name}</dt>
			<dd className="m-0 min-w-0 flex-1 text-fg [overflow-wrap:anywhere]">
				{children}
			</dd>
			{action}
		</div>
	);
}

/** 规格：大小（能换时带「更换」）、节点或本机、GitHub 账号、预计释放的时刻。 */
function OrbSpecs({
	threadId,
	orb,
	box,
}: {
	threadId: string;
	orb: Orb;
	box: Schemas["Box"] | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const runnerInfo = useRunnerOfOrb(orb);
	const cwd = useThread(threadId, (s) => s.thread?.cwd);
	const runner = orb.kind === "runner";
	const boxText = boxThreadLabel(orb, { cwd }, box ? [box] : undefined, t);
	const swappable = !runner && !boxText && swapBlock(orb) === null;
	return (
		<section>
			<h3 className="flex min-h-7 items-center px-2 font-semibold text-muted text-xs">
				{t("panel.specs")}
			</h3>
			<dl className="m-0">
				{!runner && (
					<SpecRow
						name={t("panel.size")}
						testId="orb-size"
						action={
							swappable && (
								<Button
									size="sm"
									title={t("orbSwap.change", { type: orb.type })}
									onClick={() => uiStore.getState().open({ kind: "swapOrb" })}
								>
									{t("panel.change")}
								</Button>
							)
						}
					>
						<span className="flex flex-wrap items-center gap-x-2">
							{orb.type}
							<span className="text-muted">
								{formatOrbCpus(orb.cpus)} · {formatOrbMemory(orb.memoryMB)}
							</span>
							{orb.nestedDocker && <DockerBadge />}
						</span>
					</SpecRow>
				)}
				{(boxText || orb.providerName || runner) && (
					<SpecRow
						name={t("panel.node")}
						testId={
							boxText ? "box-specs" : runner ? "runner-specs" : "orb-node"
						}
					>
						{boxText ?? orb.providerName ?? t("runner.label")}
						{!boxText && runnerInfo?.hostname && (
							<span className="ml-2 text-muted">{runnerInfo.hostname}</span>
						)}
					</SpecRow>
				)}
				{runner && cwd && (
					<SpecRow name={t("panel.dir")}>
						<span className="font-mono text-xs">{cwd}</span>
					</SpecRow>
				)}
				{orb.githubLogin && <SpecRow name="GitHub">@{orb.githubLogin}</SpecRow>}
				{orb.reclaimAt !== undefined && !orb.reclaimBlocked && (
					<SpecRow
						name={t("panel.release")}
						testId="orb-reclaim"
						title={t("workspace.reclaimAt", {
							time: formatDateTime(orb.reclaimAt),
						})}
					>
						{formatShortDateTime(orb.reclaimAt)}
					</SpecRow>
				)}
			</dl>
		</section>
	);
}

/**
 * orb 块里的热换（M37）提示行：搬迁进行中显示阶段（等待回合结束时可取消）；失败显示原因与「再试一次…」；
 * 这台 orb 是一次热换的目标、旧 orb 仍保留时显示回滚期限与「回滚…」。未知的种类 / 阶段按通用文案显示。
 * M39：跨 provider（`transfer`）与从备份恢复（`restore`）各有进度文案；恢复失败的重试在线程的工作区提示里，这里不给入口。
 */
export function SwapNotice({ orb }: { orb: Orb }) {
	const { t } = useTranslation();
	const cancel = useCancelOrbSwap();
	const rollback = useRollbackOrbSwap();
	const oldType = useIndex((s) =>
		orb.rollback ? s.orbs[orb.rollback.fromOrbId]?.type : undefined,
	);
	const swap = orb.swap;
	const kind: string | undefined = swap?.kind;
	const isRollback = kind === "rollback";
	const isRestore = kind === "restore";
	const isRenew = kind === "renew";
	const progressKey = isRollback
		? "orbSwap.rollbackProgress"
		: isRenew
			? "orbSwap.renewProgress"
			: isRestore
				? "orbSwap.restoreProgress"
				: kind === "transfer"
					? "orbSwap.transferProgress"
					: "orbSwap.progress";
	const failedKey = isRollback
		? "orbSwap.rollbackFailed"
		: isRenew
			? "orbSwap.renewFailed"
			: isRestore
				? "orbSwap.restoreFailed"
				: "orbSwap.failed";
	const active = swapActive(swap);
	const confirmRollback = async () => {
		if (
			await confirmAction({
				title: t("orbSwap.rollbackConfirm.title"),
				body: t("orbSwap.rollbackConfirm.body"),
				action: t("orbSwap.rollbackConfirm.action"),
				danger: true,
			})
		)
			rollback.mutate(orb);
	};
	return (
		<>
			{swap && active && (
				<div data-testid="swap-progress" data-stage={swap.stage}>
					<FaultLine
						mark="pending"
						message={t(progressKey, {
							type: swap.targetType,
							stage: t(`orbSwap.stage.${swapStageKey(swap.stage)}`),
						})}
					>
						{swap.cancellable && (
							<button
								type="button"
								disabled={cancel.isPending}
								onClick={() => cancel.mutate(orb)}
								className={`${FAULT_ACTION} text-muted text-sm hover:bg-hover hover:text-fg`}
							>
								{t("orbSwap.cancel")}
							</button>
						)}
					</FaultLine>
				</div>
			)}
			{swap && swapFailed(swap) && (
				<div data-testid="swap-failed">
					<FaultLine
						title={swap.error}
						message={t(failedKey, {
							reason: t(
								`orbSwap.fail.${isRenew ? renewFailKey(swap.errorCode) : swapFailKey(swap.errorCode)}`,
							),
						})}
					>
						{!isRollback && !isRestore && !isRenew && (
							<button
								type="button"
								onClick={() => uiStore.getState().open({ kind: "swapOrb" })}
								className={`${FAULT_ACTION} text-accent-ink text-sm hover:bg-accent-soft`}
							>
								{t("orbSwap.retry")}
							</button>
						)}
					</FaultLine>
					{swap.errorCode === "incomplete" && swap.error && (
						<p className="ml-5 break-all text-faint text-xs leading-[1.125rem]">
							{swap.error}
						</p>
					)}
				</div>
			)}
			{orb.reclaimBlocked && !active && (
				<ReclaimBlocked blocked={orb.reclaimBlocked} />
			)}
			{orb.restoredWorkspaceOnly && (
				<p
					data-testid="restored-workspace-only"
					className="mt-2.5 text-faint text-xs leading-[1.125rem]"
				>
					{t("workspace.restoredWorkspaceOnly")}
				</p>
			)}
			{orb.rollback && !active && (
				<div data-testid="swap-rollback">
					<FaultLine
						mark="info"
						title={formatDateTime(orb.rollback.until)}
						message={t(
							oldType ? "orbSwap.rollbackFrom" : "orbSwap.rollbackFromOld",
							{
								type: oldType,
								time: formatShortDateTime(orb.rollback.until),
							},
						)}
					>
						<button
							type="button"
							disabled={rollback.isPending}
							onClick={() => void confirmRollback()}
							className={`${FAULT_ACTION} text-muted text-sm hover:bg-hover hover:text-fg`}
						>
							{t("orbSwap.rollback")}
						</button>
					</FaultLine>
				</div>
			)}
			<div className="empty:hidden">
				<ErrorText error={cancel.error ?? rollback.error} />
			</div>
		</>
	);
}

/** 原因里先列出的路径条数；其余只给数目。 */
const BLOCKED_PATHS = 5;

/** 这台 orb 闲置后没能释放：为什么、涉及哪些路径、占多大、怎么处理。 */
function ReclaimBlocked({
	blocked,
}: {
	blocked: Schemas["OrbReclaimBlocked"];
}) {
	const { t } = useTranslation();
	const issues = blocked.issues ?? [];
	const rest = (blocked.issueCount ?? issues.length) - BLOCKED_PATHS;
	return (
		<div data-testid="reclaim-blocked">
			<FaultLine
				mark="info"
				title={blocked.error}
				message={
					blocked.bytes === undefined
						? t("workspace.blocked.title")
						: t("workspace.blocked.titleSize", {
								size: formatBytes(blocked.bytes),
							})
				}
			/>
			<div className="ml-5 flex flex-col gap-1 text-faint text-xs leading-[1.125rem]">
				<span title={formatDateTime(blocked.at)}>
					{t("workspace.blocked.why", {
						time: formatRelative(blocked.at),
						reason: t(archiveFailLabel(blocked.errorCode)),
					})}
				</span>
				{issues.length > 0 && (
					<ul className="flex flex-col gap-0.5 text-muted">
						{issues.slice(0, BLOCKED_PATHS).map((is) => (
							<li key={is.path}>
								<code className="break-all">{is.path}</code>{" "}
								<span className="text-faint">
									{t(archiveIssueLabel(is.reason))}
								</span>
							</li>
						))}
						{rest > 0 && (
							<li className="text-faint">
								{t("workspace.blocked.more", { count: rest })}
							</li>
						)}
					</ul>
				)}
				<span>
					{t(
						issues.length > 0
							? "workspace.blocked.fix"
							: "workspace.blocked.kept",
					)}
				</span>
			</div>
		</div>
	);
}

/** orb 因闲置被保存并释放（M39）后的工作区备份：状态、保存时间、大小、到期，以及立即恢复 / 重试。 */
function WorkspaceSection({
	threadId,
	workspace,
}: {
	threadId: string;
	workspace: NonNullable<Schemas["Thread"]["workspace"]>;
}) {
	const { t } = useTranslation();
	const [pending, setPending] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const restoring = workspace.state === "restoring";
	const failed = workspace.state === "restore_failed";
	const restore = async () => {
		setPending(true);
		setError(null);
		try {
			await restoreThreadWorkspace(threadId);
		} catch (e) {
			setError(e);
		} finally {
			setPending(false);
		}
	};
	return (
		<InfoBlock className="pb-4">
			<div
				data-testid="workspace-saved"
				data-state={workspace.state}
				className="flex items-center gap-3"
				title={workspace.archiveId}
			>
				<span
					aria-hidden
					className={`grid h-10 w-10 shrink-0 place-items-center rounded-full ${failed ? "bg-err/10 text-err" : "bg-accent/10 text-accent"}`}
				>
					{restoring ? (
						<Spinner size={16} />
					) : (
						<Icon name="archive" size={20} />
					)}
				</span>
				<div className="min-w-0 flex-1">
					<div className="truncate font-semibold text-2xl leading-[1.875rem] tracking-tight">
						{t(
							restoring
								? "workspace.state.restoring"
								: failed
									? "workspace.state.restore_failed"
									: "workspace.state.saved",
						)}
					</div>
					<div className="truncate text-faint text-sm leading-[1.125rem]">
						{t("workspace.subtitle")}
					</div>
				</div>
				{!restoring && (
					<div className="ml-auto flex min-w-0 flex-col items-end gap-1 text-right">
						<Button size="sm" busy={pending} onClick={() => void restore()}>
							{t(failed ? "env.retry" : "envBanner.restoreNow")}
						</Button>
					</div>
				)}
			</div>
			{failed && (
				<div data-testid="workspace-failed">
					<FaultLine
						title={workspace.error}
						message={t("workspace.failedReason", {
							reason: t(restoreFailLabel(workspace.errorCode)),
						})}
					/>
				</div>
			)}
			<div className="mt-3.5 flex flex-wrap items-center gap-x-3.5 gap-y-1 text-muted text-xs leading-[1.125rem]">
				<Spec icon="clock">
					<span title={formatDateTime(workspace.savedAt)}>
						{t("workspace.savedAt", {
							time: formatRelative(workspace.savedAt),
						})}
					</span>
				</Spec>
				<Spec icon="hardDrives">{formatBytes(workspace.sizeBytes)}</Spec>
				<Spec icon="hourglass">
					{workspace.expiresAt !== undefined ? (
						<span title={formatDateTime(workspace.expiresAt)}>
							{t("workspace.expiresAt", {
								time: formatShortDateTime(workspace.expiresAt),
							})}
						</span>
					) : (
						t("workspace.followsThread")
					)}
				</Spec>
			</div>
			<p
				className="mt-2.5 text-faint text-xs leading-[1.125rem]"
				title={restoring ? undefined : t("workspace.hint")}
			>
				{t(restoring ? "envBanner.restoringHint" : "workspace.restart")}
				{workspace.workspaceOnly && ` ${t("envBanner.savedWorkspaceOnly")}`}
			</p>
			{error !== null && (
				<div className="mt-2">
					<ErrorText error={error} />
				</div>
			)}
		</InfoBlock>
	);
}

/**
 * orb 没能启动：大字说出了什么事、一句原因，下面重试；「日志」看服务端给的原文，「机器」点开规格与环境。
 * box 的启停只由 Boxes 页决定（主人停下的 box 唤醒会被拒绝，想运行的由它自己重试），不给「重试」。
 */
function StartFailed({
	threadId,
	orb,
	box,
	opened,
	onOpen,
	children,
}: {
	threadId: string;
	orb: Orb;
	box: Schemas["Box"] | undefined;
	opened: boolean;
	onOpen: () => void;
	/** 换 orb、内存紧张等提示行 */
	children: ReactNode;
}) {
	const { t } = useTranslation();
	const [log, setLog] = useState(false);
	const thread = useThread(threadId, (s) => s.thread?.error);
	const retry = useMutation({ mutationFn: () => wakeThread(threadId) });
	const raw = orb.failureReason ?? "";
	const lost = lostReasonKey(raw);
	const why =
		(thread?.kind === "orb_failed" && threadFailureText(t, thread)) ||
		(lost ? t(lost, { detail: "" }) : raw.split("\n")[0]);
	return (
		<section
			data-testid="info-start-failed"
			className="rounded-lg bg-err/8 p-3.5"
		>
			<div className="flex gap-3">
				<OrbEmblem
					state="failed"
					size={52}
					cpu={[]}
					label={t("orbState.failed")}
					className="-ml-1 shrink-0"
				/>
				<div className="min-w-0 flex-1">
					<h3 className="font-semibold text-xl leading-7 tracking-tight">
						{t("panel.startFailed")}
					</h3>
					<p className="m-0 mt-0.5 text-muted text-sm leading-5 [overflow-wrap:anywhere]">
						{why || t("env.noReason")}
					</p>
					<div className="mt-3 flex flex-wrap items-center gap-2">
						{!orb.box ? (
							<Button
								variant="accent"
								icon="refresh"
								busy={retry.isPending}
								onClick={() => retry.mutate()}
							>
								{t("env.retry")}
							</Button>
						) : (
							box && <BoxStartLink box={box} />
						)}
						{raw && (
							<Button variant="ghost" onClick={() => setLog(true)}>
								{t("env.log")}
							</Button>
						)}
						<Button
							variant="ghost"
							title={orb.id}
							aria-haspopup="true"
							aria-expanded={opened}
							data-testid="info-machine-open"
							className="-mr-2 ml-auto"
							onClick={onOpen}
						>
							{t("panel.machine")}
							<Icon
								name="chevronRight"
								size={12}
								aria-hidden
								className="text-faint"
							/>
						</Button>
					</div>
					<div className="empty:hidden">
						<ErrorText error={retry.error} />
					</div>
					<div className="mt-1.5 -mb-1.5">{children}</div>
				</div>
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
		</section>
	);
}

/** 机器：平时一行，点开看细节。没有 orb 时说清为什么，能恢复的给恢复。 */
function OrbSection({ threadId }: { threadId: string }) {
	const { t, i18n } = useTranslation();
	const orb = useShownOrb(useOrbOf(threadId));
	const workspace = useThread(threadId, (s) => s.thread?.workspace);
	const working = useThread(threadId, (s) => s.thread?.state === "working");
	const running = useThread(threadId, (s) => s.running);
	const pollMetrics =
		orb &&
		orb.state !== "deleted" &&
		orb.state !== "stopped" &&
		orb.state !== "frozen";
	const metrics = useOrbMetrics(pollMetrics ? orb.id : undefined);
	const box = useBoxOfOrb(orb?.box ? orb.id : undefined);
	const samples = metrics.data?.samples ?? NO_SAMPLES;
	// 排行只读在线的 orb，不唤醒；本机 runner 上不列全机进程
	const procOrb =
		orb?.state === "ready" && orb.kind !== "runner" ? orb.id : undefined;
	const proc = useMemo(
		() => (procOrb ? { orbId: procOrb, threadId } : undefined),
		[procOrb, threadId],
	);
	const cpuValues = useMemo(() => samples.map(cpuShare), [samples]);
	const memValues = useMemo(() => samples.map((x) => x.memUsedMB), [samples]);
	const layer = useInfoLayer("machine");
	if (!orb) {
		if (workspace)
			return <WorkspaceSection threadId={threadId} workspace={workspace} />;
		return (
			<InfoBlock>
				<EmptyLine>{t("panel.noOrb")}</EmptyLine>
			</InfoBlock>
		);
	}
	const runner = orb.kind === "runner";
	const uptime =
		orb.state === "ready" && orb.stateChangedAt
			? formatUptime(Date.now() - orb.stateChangedAt, i18n.language)
			: undefined;
	// 故障只在 orb 就绪时作数：失败的服务、失败的 setup / resume（与页头的 orb 状态同一判断）
	const services = faultyServices(orb);
	const failedRun =
		orb.state === "ready"
			? [orb.lastSetup, orb.lastResume].find((r) => r && !r.ok)
			: undefined;
	const faults = services.length + (failedRun ? 1 : 0);
	const stateLabel = t(`orbState.${orb.state}`);
	const faultLabel = faults > 0 ? t("panel.faults", { count: faults }) : "";
	const terminal =
		orb.state !== "deleted" && contentTabs(orb).includes("terminal");
	// runner 停机 = 离线，只能等它自己重连，唤醒必然失败（runner_offline）；box 的启停只由 Boxes 页决定
	const stopped = orb.state === "stopped" || orb.state === "stopping";
	const wake = !runner && !orb.box && !running && stopped;
	const failed = orb.state === "failed";
	const last = samples[samples.length - 1];
	const lastCpu = last ? cpuShare(last) : undefined;
	const meters = last !== undefined && !stopped;
	const notices = (
		<>
			<SwapNotice orb={orb} />
			<PressureNotice orb={orb} />
			<TerminalAwakeNotice orb={orb} />
			<ResizeNotice key={orb.resize?.id} orb={orb} />
		</>
	);
	return (
		<>
			{failed && !runner ? (
				<StartFailed
					threadId={threadId}
					orb={orb}
					box={box}
					opened={layer.expanded}
					onOpen={layer.onToggle}
				>
					{notices}
				</StartFailed>
			) : (
				<section
					data-testid="info-machine"
					className="shrink-0 overflow-hidden rounded-lg bg-raised"
				>
					{/* 按 orb 而不是按服务挂载：重启的服务恢复后离开故障列表，提示行仍要把结果说完 */}
					<div className="px-3 empty:hidden">
						<FaultNotice
							key={orb.id}
							orb={orb}
							faulty={services}
							failedRun={failedRun}
						/>
					</div>
					<div className="flex items-center">
						{/* orb 编号只留在悬停提示里供排查：它是线程的执行环境，用户不需要认它 */}
						<button
							type="button"
							title={orb.id}
							aria-haspopup="true"
							aria-expanded={layer.expanded}
							data-testid="info-machine-open"
							onClick={layer.onToggle}
							className="@container flex min-w-0 flex-1 items-center gap-2.5 py-2 pr-2.5 pl-2.5 text-left transition-colors duration-150 hover:bg-hover active:bg-active"
						>
							<OrbEmblem
								state={orb.state}
								active={working}
								cpu={cpuValues}
								fault={faults > 0}
								label={
									faultLabel ? `${stateLabel} · ${faultLabel}` : stateLabel
								}
								size={40}
								className="shrink-0"
							/>
							<span className="min-w-0 flex-1">
								<span className="block truncate font-semibold text-[1rem] leading-5">
									{stateLabel}
								</span>
								<span className="block truncate text-faint text-xs leading-[1.0625rem]">
									{runner && t("runner.label")}
									{runner && uptime && " · "}
									{uptime && t("panel.uptime", { d: uptime })}
									{/* 只有一项故障时上面的提示行已经说清楚了；多项时提示行只列第一项，计数仍有用 */}
									{faults > 1 && (
										<span className="font-medium text-err">
											{" "}
											· {faultLabel}
										</span>
									)}
								</span>
							</span>
							{meters && (
								<>
									<MiniMeter
										label={t("panel.cpu")}
										value={lastCpu !== undefined ? formatPercent(lastCpu) : "—"}
										values={cpuValues}
										max={100}
										tone={
											lastCpu !== undefined ? thresholdTone(lastCpu) : "neutral"
										}
										base="text-accent"
									/>
									<MiniMeter
										minor
										label={t("panel.memory")}
										value={`${(last.memUsedMB / 1024).toFixed(1)}/${formatMemoryMB(last.memLimitMB)}`}
										values={memValues}
										max={last.memLimitMB || undefined}
										tone={
											last.memLimitMB > 0
												? thresholdTone(
														(last.memUsedMB / last.memLimitMB) * 100,
													)
												: "neutral"
										}
										base="text-ok"
									/>
								</>
							)}
							{!wake && (
								<Icon
									name="chevronRight"
									size={12}
									aria-hidden
									className="shrink-0 text-faint"
								/>
							)}
						</button>
						{orb.box && stopped && box ? (
							<div className="pr-3">
								<BoxStartLink box={box} />
							</div>
						) : (
							wake && (
								<div className="pr-3">
									<WakeButton threadId={threadId} />
								</div>
							)
						)}
					</div>
					<div className="px-3 pb-3 empty:hidden">{notices}</div>
				</section>
			)}
			{layer.expanded && (
				<InfoLayer
					testId="machine-layer"
					onBack={layer.onToggle}
					title={
						<>
							{t("panel.machine")}
							<InfoTag tone={failed ? "err" : stopped ? "neutral" : "ok"}>
								{stateLabel}
							</InfoTag>
							{faults > 0 && <InfoTag tone="err">{faultLabel}</InfoTag>}
						</>
					}
					actions={
						<Menu
							trigger={(p) => (
								<IconButton {...p} icon="more" label={t("panel.more")} />
							)}
							items={[
								...(terminal
									? [
											{
												key: "terminal",
												icon: "terminal" as const,
												label: t("panel.openTerminal"),
												onSelect: () =>
													uiStore.getState().setPanelTab("terminal"),
											},
										]
									: []),
								{
									key: "copy",
									icon: "copy",
									label: t("assistantComputer.copyId"),
									onSelect: () => void copyToClipboard(orb.id),
								},
							]}
						/>
					}
				>
					<div className="-mx-1 flex flex-col gap-5">
						{/* 刚就绪、还没采到样也要显示：进程排行从这里点开 */}
						{orb.state !== "deleted" && (last || !(stopped || failed)) && (
							<OrbMetricTiles samples={samples} proc={proc} wide />
						)}
						<InfoSections>
							<ServicesRow threadId={threadId} orb={orb} />
						</InfoSections>
						<OrbSpecs threadId={threadId} orb={orb} box={box} />
						{!runner && (
							<InfoSections>
								<EnvRow orb={orb} />
							</InfoSections>
						)}
						<div className="flex flex-col empty:hidden">
							<DesktopProfileRow orb={orb} />
							<SshSection threadId={threadId} />
						</div>
					</div>
				</InfoLayer>
			)}
		</>
	);
}

/** 机器那一行里的小读数：名字、数、一小段曲线。栏太窄时只留 CPU。 */
function MiniMeter({
	label,
	value,
	values,
	max,
	tone,
	base,
	minor = false,
}: {
	label: string;
	value: string;
	values: readonly number[];
	max: number | undefined;
	tone: ReturnType<typeof thresholdTone>;
	base: string;
	/** 栏窄时先收起 */
	minor?: boolean;
}): ReactNode {
	const color =
		tone === "err" ? "text-err" : tone === "warn" ? "text-warn" : base;
	return (
		<span
			className={`hidden w-[5.375rem] shrink-0 ${minor ? "@[22rem]:block" : "@[18.75rem]:block"}`}
		>
			<span className="flex items-baseline justify-between gap-1 whitespace-nowrap">
				<span className="text-faint text-2xs">{label}</span>
				<span className="font-semibold text-fg text-xs tabular-nums">
					{value}
				</span>
			</span>
			<span className={`mt-1 block ${color}`}>
				<Sparkline values={values} max={max} label={label} className="h-4!" />
			</span>
		</span>
	);
}

const NEXT_STATUS: Record<TodoItem["status"], TodoItem["status"]> = {
	pending: "in_progress",
	in_progress: "completed",
	completed: "pending",
	abandoned: "pending",
};

const STATUS_ICON: Record<
	TodoItem["status"],
	{ icon: IconName; fill?: boolean; className: string }
> = {
	pending: { icon: "circle", className: "text-faint" },
	in_progress: { icon: "circleHalf", className: "text-accent" },
	completed: { icon: "checkCircle", fill: true, className: "text-ok" },
	abandoned: { icon: "minusCircle", className: "text-faint" },
};

const STATUS_TEXT: Record<TodoItem["status"], string> = {
	pending: "text-fg",
	in_progress: "font-semibold text-fg",
	completed: "text-muted",
	abandoned: "text-faint line-through",
};

function TodoSection({ threadId }: { threadId: string }) {
	const { t } = useTranslation();
	const phases = useThread(threadId, (s) => s.state?.todoPhases) ?? NO_PHASES;
	const [draft, setDraft] = useState("");
	const [error, setError] = useState<string | null>(null);
	// 末尾平时是一行「添加待办…」，点了才换成输入框并聚焦，空着离开就换回来
	const [adding, setAdding] = useState(false);
	const inputRef = useRef<HTMLInputElement>(null);
	useEffect(() => {
		if (adding) inputRef.current?.focus();
	}, [adding]);
	// set_todos 整表替换：每次编辑先乐观写进 store（下一次编辑据此派生，连点不会拿旧清单覆盖前一次），
	// 请求串行发出；只有最后一个在途请求的结果写回——应答写回权威清单，失败回到最近一次确认的清单
	const queue = useRef<Promise<void>>(Promise.resolve());
	const inFlight = useRef(0);
	const confirmed = useRef<TodoPhase[]>([]);
	const writeLocal = (todoPhases: TodoPhase[]) => {
		const store = getThreadStore(threadId);
		const st = store.getState().state;
		if (st) store.getState().patchLocal({ state: { ...st, todoPhases } });
	};
	const save = (next: TodoPhase[]) => {
		setError(null);
		if (inFlight.current === 0)
			confirmed.current =
				getThreadStore(threadId).getState().state?.todoPhases ?? [];
		inFlight.current++;
		writeLocal(next);
		const run = queue.current.then(async () => {
			try {
				const res = await realtime.cmd(threadId, {
					type: "set_todos",
					phases: next,
				});
				confirmed.current = res.todoPhases;
				if (inFlight.current === 1) writeLocal(res.todoPhases);
			} catch (e) {
				setError(e instanceof Error ? e.message : String(e));
				if (inFlight.current === 1) writeLocal(confirmed.current);
			} finally {
				inFlight.current--;
			}
		});
		queue.current = run;
		return run;
	};
	const update = (pi: number, ti: number, patch: Partial<TodoItem> | null) =>
		phases.map((p, i) =>
			i !== pi
				? p
				: {
						...p,
						tasks:
							patch === null
								? p.tasks.filter((_, j) => j !== ti)
								: p.tasks.map((task, j) =>
										j === ti ? { ...task, ...patch } : task,
									),
					},
		);
	// 进度不计已放弃的条目
	let total = 0;
	let done = 0;
	for (const phase of phases) {
		for (const task of phase.tasks) {
			if (task.status !== "abandoned") total++;
			if (task.status === "completed") done++;
		}
	}
	const leaving = useLeaving(phases);
	const [open, setOpen] = useState(false);
	const rows = keyed(phases, "p").map(({ key: pk, item: phase }, pi) => ({
		key: pk,
		name: phase.name,
		tasks: keyed(phase.tasks, "t").map(({ key, item }, ti) => {
			const id = `${pk}/${key}`;
			return {
				key,
				task: item,
				pi,
				ti,
				leaving: leaving.has(id),
				left:
					leaving.has(id) ||
					item.status === "pending" ||
					item.status === "in_progress",
			};
		}),
	}));
	const left = rows
		.map((p) => ({ ...p, tasks: p.tasks.filter((x) => x.left) }))
		.filter((p) => p.tasks.length > 0);
	const closed = rows.flatMap((p) =>
		p.tasks
			.filter((x) => !x.left)
			.map((x) => ({ ...x, key: `${p.key}/${x.key}` })),
	);
	const row = ({
		key,
		task,
		pi,
		ti,
		leaving,
	}: (typeof rows)[number]["tasks"][number]) => (
		<TodoRow
			key={key}
			task={task}
			leaving={leaving}
			onNext={() =>
				void save(update(pi, ti, { status: NEXT_STATUS[task.status] }))
			}
			onDelete={() => void save(update(pi, ti, null))}
		/>
	);
	const fold = useCardFold("todos");
	// 只有一个阶段时阶段名并进标题行，不再单独占一行
	const single = phases.length === 1 ? phases[0]?.name || undefined : undefined;
	const items = phases.flatMap((p) => p.tasks);
	const body = (
		<>
			{total > 1 && <TodoBar tasks={items} />}
			{left.map((phase) => (
				<div key={phase.key}>
					{!single && phase.name && (
						<div className="px-2 pt-1 pb-0.5 text-faint text-xs">
							{phase.name}
						</div>
					)}
					<ul className="flex flex-col gap-px">{phase.tasks.map(row)}</ul>
				</div>
			))}
			{adding ? (
				<form
					onSubmit={(e) => {
						e.preventDefault();
						if (!draft.trim()) return;
						const base = phases.length > 0 ? phases : [{ name: "", tasks: [] }];
						const last = base.length - 1;
						void save(
							base.map((p, i) =>
								i === last
									? {
											...p,
											tasks: [
												...p.tasks,
												{ content: draft.trim(), status: "pending" as const },
											],
										}
									: p,
							),
						).then(() => setDraft(clearSent(draft, "")));
					}}
				>
					{/* 纸面上的输入框只用一层浅底，不画边框；焦点环由全局 :focus-visible 给 */}
					<input
						ref={inputRef}
						className="h-9 w-full rounded-md bg-raised px-2 text-fg text-sm placeholder:text-faint"
						placeholder={t("panel.addTodo")}
						value={draft}
						onBlur={() => {
							if (!draft.trim()) setAdding(false);
						}}
						onChange={(e) => setDraft(e.target.value)}
					/>
				</form>
			) : (
				<button
					type="button"
					onClick={() => setAdding(true)}
					className="flex min-h-9 w-full items-center gap-2.5 rounded-md px-2 text-left text-faint text-sm transition-colors duration-150 hover:bg-hover hover:text-muted active:bg-active pointer-coarse:min-h-11"
				>
					<Icon name="plus" size={18} aria-hidden className="text-ghost" />
					{t("panel.addTodo")}
				</button>
			)}
			{closed.length > 0 && (
				<SettledFold
					lead={
						<Icon
							name="checkCircle"
							size={18}
							weight="fill"
							aria-hidden
							className="text-ok"
						/>
					}
					count={closed.length}
					open={open}
					onToggle={() => setOpen((v) => !v)}
				/>
			)}
			{open && <ul className="flex flex-col gap-px">{closed.map(row)}</ul>}
			{error && <p className="mt-1 px-2 text-err text-xs">{error}</p>}
		</>
	);
	if (items.length === 0)
		return <section aria-label={t("panel.todos")}>{body}</section>;
	return (
		<InfoGroup
			title={t("panel.todos")}
			testId="info-todos"
			sub={single}
			collapsed={fold.collapsed}
			onToggle={fold.onToggle}
			right={total > 0 && `${done}/${total}`}
		>
			{body}
		</InfoGroup>
	);
}

/** 做完的一条先在原处停一下，让人看见勾上了，再收进「已结束」。 */
const LEAVE_MS = 900;

/** 刚刚从没做完变成做完的条目；挂载时就已经做完的不算。 */
function useLeaving(phases: readonly TodoPhase[]): ReadonlySet<string> {
	const [leaving, setLeaving] = useState<ReadonlySet<string>>(new Set());
	const prev = useRef<ReadonlyMap<string, TodoItem["status"]> | null>(null);
	const timers = useRef(new Map<string, number>());
	useLayoutEffect(() => {
		const now = new Map<string, TodoItem["status"]>();
		for (const { key: pk, item: phase } of keyed(phases, "p"))
			for (const { key, item } of keyed(phase.tasks, "t"))
				now.set(`${pk}/${key}`, item.status);
		const drop = (id: string) => {
			window.clearTimeout(timers.current.get(id));
			timers.current.delete(id);
			setLeaving((s) => {
				if (!s.has(id)) return s;
				const next = new Set(s);
				next.delete(id);
				return next;
			});
		};
		for (const [id, status] of now) {
			const was = prev.current?.get(id);
			if (status !== "completed") {
				if (timers.current.has(id)) drop(id);
			} else if (was === "pending" || was === "in_progress") {
				setLeaving((s) => new Set(s).add(id));
				timers.current.set(
					id,
					window.setTimeout(() => drop(id), LEAVE_MS),
				);
			}
		}
		prev.current = now;
	}, [phases]);
	useEffect(() => {
		const all = timers.current;
		return () => {
			for (const timer of all.values()) window.clearTimeout(timer);
			all.clear();
		};
	}, []);
	return leaving;
}

/** 进度条：一条待办一段，做完的在左。太多时段间不留缝。 */
function TodoBar({ tasks }: { tasks: readonly TodoItem[] }): ReactNode {
	const count = (status: TodoItem["status"]) =>
		tasks.filter((x) => x.status === status).length;
	const segs = [
		...Array<string>(count("completed")).fill("bg-ok"),
		...Array<string>(count("in_progress")).fill(
			"border border-accent bg-accent/15",
		),
		...Array<string>(count("pending")).fill("bg-fg/10"),
	];
	return (
		<div
			aria-hidden
			className={`mx-2 mt-0.5 mb-2 flex h-1.5 ${segs.length > 24 ? "" : "gap-0.5"}`}
		>
			{segs.map((c, i) => (
				<i
					// biome-ignore lint/suspicious/noArrayIndexKey: 每一段只由位置决定
					key={i}
					className={`min-w-0 flex-1 rounded-full transition-colors duration-300 ${c}`}
				/>
			))}
		</div>
	);
}

/** 一条待办：点圆圈换状态；正在做的那条最大、带底色。 */
function TodoRow({
	task,
	leaving,
	onNext,
	onDelete,
}: {
	task: TodoItem;
	leaving: boolean;
	onNext: () => void;
	onDelete: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const mark = STATUS_ICON[task.status];
	const now = task.status === "in_progress";
	return (
		<li
			data-leaving={leaving || undefined}
			// 右侧给删除钮留位；触屏上删除钮常显、点击区外扩 8px，再多留 12px，免得点到「进行中」或正文时误删
			className={`info-todo group relative flex items-start gap-2.5 rounded-md pr-8 pl-2 transition-colors duration-150 pointer-coarse:pr-11 ${now ? "bg-accent-soft py-[11px] text-[0.9375rem] leading-6" : "py-2 text-sm leading-5 hover:bg-hover pointer-coarse:py-3"}`}
		>
			<button
				type="button"
				className={`tap flex h-[1lh] shrink-0 items-center rounded-full transition-[color,scale] duration-150 active:scale-90 ${mark.className}`}
				aria-label={t(`todo.status.${task.status}`)}
				title={t(`todo.status.${task.status}`)}
				onClick={onNext}
			>
				<Icon
					name={mark.icon}
					size={18}
					weight={mark.fill ? "fill" : "regular"}
				/>
			</button>
			<span
				className={`min-w-0 flex-1 break-words ${STATUS_TEXT[task.status]}`}
			>
				{task.content}
			</span>
			{now && (
				// 有悬停的设备上右缘与标题行的进度对齐、悬停时让位给删除钮；触屏上删除钮常显，标签排在它左边
				<span className="pointer-fine:-mr-6 flex h-[1lh] shrink-0 items-center transition-opacity duration-150 pointer-fine:group-hover:opacity-0 pointer-fine:group-has-[:focus-visible]:opacity-0">
					<span className="inline-flex h-5 items-center rounded-full bg-accent/12 px-2 font-semibold text-2xs text-accent-ink">
						{t("todo.status.in_progress")}
					</span>
				</span>
			)}
			{/* 隐藏时不接收点击（透明按钮叠在「进行中」上会被误点）；触屏没有悬停，常显并放大点击区 */}
			<button
				type="button"
				className={`absolute right-2.5 flex h-[1lh] items-center text-faint transition-opacity duration-150 after:absolute after:-inset-2 after:content-[''] hover:text-err pointer-fine:pointer-events-none pointer-fine:opacity-0 pointer-fine:group-hover:pointer-events-auto pointer-fine:group-hover:opacity-100 pointer-fine:focus-visible:pointer-events-auto pointer-fine:focus-visible:opacity-100 ${now ? "top-[11px]" : "top-2 pointer-coarse:top-3"}`}
				aria-label={t("common.delete")}
				onClick={onDelete}
			>
				<Icon name="close" size={12} />
			</button>
		</li>
	);
}

/** 子 agent 树每深一层的缩进（px）。 */
const SUBAGENT_INDENT = 28;
/** 行首头像的边长。 */
const AVATAR = 32;
/** 行首头像中线到行左缘的距离：行的左内边距 8px + 头像的一半。 */
const DOT_X = 8 + AVATAR / 2;
/** L 形引导线横向的终点：停在头像外框左侧 2px。 */
const GUIDE_END = DOT_X - AVATAR / 2 - 2;
/** 引导线（与左侧线程列表的 fork 引导线同款：1.5px、border-strong、L 形圆角）。 */
const GUIDE = "pointer-events-none absolute z-[1] border-border-strong";

/**
 * 子 agent 分组：实时、快照与已入库存档合并成的派发树（`useSubagentTree`）。与左侧线程列表的 fork 层级同一种画法：
 * 下级从上级头像的中线引出 L 形引导线连到自己的头像，非最后一个下级时竖线继续向下；标题行右侧的计数含所有层级。
 * 每行以 agent 头像开头，右下角标出状态；点开是盖住整栏的一层（`SubagentLayer`）。
 * 整棵子树都已结束并静置一会儿的根收进末尾的折叠行（`settle.tsx`），保持树的形状：运行中的子树整棵照常列出。
 */
function SubagentSection({ threadId }: { threadId: string }) {
	const { t } = useTranslation();
	const { nodes } = useSubagentTree(threadId);
	const fold = useCardFold("subagents");
	const [open, setOpen] = useState(false);
	const [picked, setPicked] = useState<string | null>(null);
	let running = 0;
	const settled = useSettled(
		threadId,
		"subagents",
		nodes.map((n) => {
			const state = subagentVisualState(n.row);
			if (state === "running") running++;
			return {
				key: n.row.key,
				active: state === "running" || state === "pending",
				endedAt: n.row.updatedAt,
			};
		}),
	);
	// subagentTree 已把缺失上级和环的断点挂在根上。没有子 agent 时不占位。
	if (nodes.length === 0) return null;
	const kids = new Map<string | undefined, SubagentNode[]>();
	for (const n of nodes) {
		const list = kids.get(n.parent);
		if (list) list.push(n);
		else kids.set(n.parent, [n]);
	}
	const subtreeSettled = (n: SubagentNode): boolean =>
		settled.has(n.row.key) &&
		(kids.get(n.row.key)?.every(subtreeSettled) ?? true);
	const recent: SubagentNode[] = [];
	const folded: SubagentNode[] = [];
	for (const root of kids.get(undefined) ?? []) {
		if (subtreeSettled(root)) folded.push(root);
		else recent.push(root);
	}
	const listed = open ? [...recent, ...folded] : recent;
	const shown = nodes.find((n) => n.row.key === picked);
	return (
		<InfoGroup
			title={t("panel.subagents")}
			testId="info-subagents"
			collapsed={fold.collapsed}
			onToggle={fold.onToggle}
			sub={
				running > 0
					? t("panel.subagentsRunning", { n: running })
					: t("panel.subagentsTotal", { n: nodes.length })
			}
		>
			<ul className="flex flex-col gap-px">
				{listed.map((n) => (
					<SubagentBranch
						key={n.row.key}
						node={n}
						kids={kids}
						root
						last
						onOpen={setPicked}
					/>
				))}
			</ul>
			{folded.length > 0 && (
				<SettledFold
					lead={
						// 摆在头像那一列的正中
						<span aria-hidden className="mx-[7px]">
							<SubagentFace agent={folded[0]?.row.agent ?? ""} size={18} />
						</span>
					}
					count={folded.length}
					open={open}
					onToggle={() => setOpen((v) => !v)}
				/>
			)}
			{shown && (
				<SubagentLayer
					key={shown.row.key}
					threadId={threadId}
					row={shown.row}
					onBack={() => setPicked(null)}
				/>
			)}
		</InfoGroup>
	);
}

/** 树的一个节点：本行 + 下级。`last` 为同级最后一个（竖线不再向下延续）。 */
function SubagentBranch({
	node,
	kids,
	root = false,
	last,
	onOpen,
}: {
	node: SubagentNode;
	kids: ReadonlyMap<string | undefined, SubagentNode[]>;
	root?: boolean;
	last: boolean;
	onOpen: (key: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const { row } = node;
	const children = kids.get(row.key) ?? [];
	const state = subagentVisualState(row);
	const live = state === "running";
	const now = live ? row.progress?.activity : undefined;
	// 引导线挂在上级头像的中线上：本节点坐标系里是 DOT_X - 缩进
	const parentX = DOT_X - SUBAGENT_INDENT - 0.75;
	return (
		<li
			className="relative"
			style={root ? undefined : { marginLeft: SUBAGENT_INDENT }}
		>
			<div className="relative">
				{!root &&
					(last ? (
						// 最后一个下级：└ 从上方下到本行中线，圆角拐向本行头像
						<span
							aria-hidden
							data-guide="elbow"
							className={`${GUIDE} -top-px bottom-1/2 rounded-bl-[6px] border-b-[1.5px] border-l-[1.5px]`}
							style={{ left: parentX, width: GUIDE_END - parentX }}
						/>
					) : (
						// 后面还有同级：├ 竖线贯穿本行接到下一个同级，中线处横向分出一支连到本行头像
						<>
							<span
								aria-hidden
								className={`${GUIDE} -top-px -bottom-px border-l-[1.5px]`}
								style={{ left: parentX }}
							/>
							<span
								aria-hidden
								data-guide="elbow"
								className={`${GUIDE} bottom-1/2 h-0 border-b-[1.5px]`}
								style={{ left: parentX, width: GUIDE_END - parentX }}
							/>
						</>
					))}
				{children.length > 0 && (
					// 有下级时从本行头像下方引出竖线，接到第一个下级的引导线
					<span
						aria-hidden
						className={`${GUIDE} bottom-0 border-l-[1.5px]`}
						style={{
							left: DOT_X - 0.75,
							top: `calc(50% + ${AVATAR / 2 + 1}px)`,
						}}
					/>
				)}
				<RailRow
					pic={
						<SubagentFace
							agent={row.agent}
							state={state}
							size={AVATAR}
							title={agentStateLabel(t, state, row.archiveReason) ?? row.agent}
						/>
					}
					title={
						<span title={row.id}>
							{row.description || subagentName(row.id)}
						</span>
					}
					sub={
						<>
							<span className="shrink-0 font-medium text-fg">{row.agent}</span>
							{now ? (
								<SubagentNow activity={now} brief />
							) : (
								// 做完的有角标，存档的停在头像上能看到；只有没做成的写出来
								(state === "failed" || state === "aborted") && (
									<span className="truncate">{agentStateLabel(t, state)}</span>
								)
							)}
						</>
					}
					{...(row.timing && {
						when: <SubagentTime running={live} timing={row.timing} />,
					})}
					onClick={() => onOpen(row.key)}
				/>
			</div>
			{children.length > 0 && (
				<div className="relative">
					{/* 本节点不是同级最后一个：竖线贯穿它的整棵子树，接到下一个同级 */}
					{!root && !last && (
						<span
							aria-hidden
							className={`${GUIDE} top-0 bottom-0 border-l-[1.5px]`}
							style={{ left: parentX }}
						/>
					)}
					<ul className="flex flex-col gap-px pt-px">
						{children.map((c, i) => (
							<SubagentBranch
								key={c.row.key}
								node={c}
								kids={kids}
								last={i === children.length - 1}
								onOpen={onOpen}
							/>
						))}
					</ul>
				</div>
			)}
		</li>
	);
}

const CONTEXT_FRAME = { type: "get_context_report" } as const;
/** 上下文分项随 token 变化重取的最短间隔。 */
const CONTEXT_REFRESH_MS = 15_000;
type ContextReport = ResponseData<"get_context_report">;
/**
 * 每份报告请求发出时的 `contextUsage.tokens`：随报告数据（缓存里的同一对象）一起记，面板重新挂载时也能判断
 * 缓存报告是否对得上当前上下文。报告对话框（`useRpc`）取到的报告不在表里，按「对不上」处理。
 */
const reportTokens = new WeakMap<ContextReport, number | undefined>();

/**
 * 上下文报告（`get_context_report`，omp 本地计算，不调 LLM）。回合进行中 store 按帧拉取并整份写入
 * `contextBreakdown`，同时改写 `contextUsage`：两者 tokens 相同就直接用它，标题读数与分段出自同一份报告。
 * 否则（回合外、或其后 `get_state` 改了读数）用面板自己的查询：面板打开时请求一次；之后报告对应的 token 数
 * 与当前 `contextUsage.tokens` 不一致就节流重取（距上次取到 ≥15 秒，期间的变化合并成一次）——包括关面板期间
 * 上下文变了、重开时缓存报告仍在保鲜期内的情况。与报告对话框共用同一个查询 key（`Dialogs.tsx` 的 `useRpc`）。
 *
 * 报告落地时 `contextUsage` 若仍是请求发出时那份，报告就是更新的读数，整份写回 store（同回合内的按帧拉取）：
 * `contextUsage` 可能早已过时——例如回合中途重新订阅，快照带回的是控制面在上次 `agent_end` 缓存的 `get_state`，
 * 而长时间的工具执行期间不会再有助手消息触发刷新——不写回的话标题读数停在旧值，与分段对不上。
 */
function useContextBreakdown(threadId: string) {
	const ready = useThread(threadId, agentQueryable);
	const tokens = useThread(threadId, (s) => s.state?.contextUsage?.tokens);
	const pushed = useThread(threadId, (s) => s.contextBreakdown);
	const fresh = pushed !== null && pushed.usedTokens === tokens;
	const report = useQuery({
		queryKey: ["rpc", threadId, CONTEXT_FRAME],
		enabled: ready,
		retry: false,
		staleTime: CONTEXT_REFRESH_MS,
		refetchOnWindowFocus: false,
		// 快照按数据对象记：结构共享会把内容相同的新报告换回旧对象（带着旧快照），这里关掉
		structuralSharing: false,
		queryFn: async () => {
			const sentAt =
				getThreadStore(threadId).getState().state?.contextUsage?.tokens;
			const data = (await realtime.cmd(
				threadId,
				CONTEXT_FRAME,
			)) as ContextReport;
			reportTokens.set(data, sentAt);
			const store = getThreadStore(threadId).getState();
			if (
				data.breakdown &&
				data.breakdown.usedTokens !== sentAt &&
				store.state?.contextUsage?.tokens === sentAt
			)
				store.apply([{ type: "context", breakdown: data.breakdown }]);
			return data;
		},
	});
	const { data, dataUpdatedAt, errorUpdatedAt, isFetching, refetch } = report;
	useEffect(() => {
		// 请求在途或首次请求尚未结束时等它落地；首份报告失败后允许按 15s 节流恢复重试（WH1-12）
		if (!ready || (!data && !errorUpdatedAt) || isFetching || fresh) return;
		if (data && reportTokens.has(data) && reportTokens.get(data) === tokens)
			return;
		// 节流从上次请求落地（成功或失败）算起，失败后不会立刻重发
		const wait =
			Math.max(dataUpdatedAt, errorUpdatedAt) + CONTEXT_REFRESH_MS - Date.now();
		const timer = window.setTimeout(() => void refetch(), Math.max(0, wait));
		return () => window.clearTimeout(timer);
	}, [
		ready,
		tokens,
		data,
		dataUpdatedAt,
		errorUpdatedAt,
		isFetching,
		refetch,
		fresh,
	]);
	return fresh ? pushed : data?.breakdown;
}

const CATEGORIES_FRAME = { type: "get_context_breakdown" } as const;

/**
 * 点开「上下文」时才取的分类，和报告弹窗（`Dialogs.tsx`）同一份：Core 19.9 起按它自己的归因给，含留给压缩的那一份。
 * 旧 Core 不带压缩位置、也没有这个命令，返回 null，用行上那份。开着时上下文变了就补取，至少隔 {@link CONTEXT_REFRESH_MS}。
 */
function useContextCategories(threadId: string) {
	const on = useThread(
		threadId,
		(s) =>
			agentQueryable(s) &&
			s.state?.compactionBoundaries !== undefined &&
			!!s.state.model,
	);
	const tokens = useThread(threadId, (s) => s.state?.contextUsage?.tokens);
	const report = useQuery({
		queryKey: ["rpc", threadId, CATEGORIES_FRAME, "panel"],
		enabled: on,
		retry: false,
		queryFn: async () => ({
			tokens,
			data: await realtime.cmd(threadId, CATEGORIES_FRAME),
		}),
		refetchInterval: (q) =>
			q.state.data && q.state.data.tokens !== tokens
				? CONTEXT_REFRESH_MS
				: false,
	});
	return on && !report.error ? report : null;
}

/** 点开的那层里由什么组成。 */
function ContextMakeup({
	threadId,
	fallback,
	bar,
}: {
	threadId: string;
	/** 旧 Core：行上那份 */
	fallback: { parts: ContextPart[]; contextWindow: number } | null;
	bar: (
		made: { parts: ContextPart[]; contextWindow: number } | null,
	) => ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const bounds = useThread(threadId, (s) => s.state?.compactionBoundaries);
	const report = useContextCategories(threadId);
	const own = report?.data?.data;
	const made = own
		? { parts: categoryParts(own), contextWindow: own.contextWindow }
		: fallback;
	return (
		<>
			<div className="mt-2">{bar(made)}</div>
			{bounds && (
				<div className="mt-1.5 text-right text-faint text-xs tabular-nums">
					{compactionHint(t, bounds)}
				</div>
			)}
			{report && !own ? (
				<div className="mt-4">
					<Skeleton variant="rows" count={5} />
				</div>
			) : (
				made && (
					<div
						className="mt-4"
						title={own ? t("report.ctx.allocation") : undefined}
					>
						<ContextTable
							{...made}
							reserve={own?.autoCompactBufferTokens}
							free={own?.freeTokens}
						/>
					</div>
				)
			)}
		</>
	);
}

/** 占用偏高时百分比数字用阈值色（与量表外圈描边同一信号）。 */
const PERCENT_TONE: Partial<Record<Tone, string>> = {
	warn: "text-warn",
	err: "text-err",
};

/** 上下文一行：占用条和读数；点开看由什么组成，能压缩。 */
function ContextRow({ threadId }: { threadId: string }) {
	const { t } = useTranslation();
	const ctx = useThread(threadId, (s) => s.state?.contextUsage);
	const bounds = useThread(threadId, (s) => s.state?.compactionBoundaries);
	const breakdown = useContextBreakdown(threadId);
	const parts = useContextParts(threadId, breakdown);
	const ready = useThread(threadId, agentQueryable);
	const running = useThread(threadId, (s) => s.running);
	const { expanded, onToggle } = useInfoLayer("context");
	const client = useQueryClient();
	const compact = useMutation({
		mutationFn: () =>
			realtime.cmd(threadId, { type: "compact" }, LONG_COMMAND_TIMEOUT_MS),
		onSuccess: () =>
			client.invalidateQueries({
				queryKey: ["rpc", threadId, CATEGORIES_FRAME],
			}),
	});
	if (!ctx) return null;
	const tone = thresholdTone(ctx.percent);
	const made =
		parts && breakdown
			? { parts, contextWindow: breakdown.contextWindow }
			: null;
	const bar = (className: string, of = made) => (
		<ContextGauge bounds={bounds}>
			{of ? (
				<ContextBar
					{...of}
					tone={tone}
					label={t("panel.context")}
					className={className}
				/>
			) : (
				// 报告还没取到：先用单段量表
				<Meter
					value={ctx.percent}
					tone={tone}
					label={t("panel.context")}
					className={className}
				/>
			)}
		</ContextGauge>
	);
	const window = (
		<>
			{formatTokens(ctx.tokens)} / {formatTokens(ctx.contextWindow)}
		</>
	);
	return (
		<InfoRow
			icon="database"
			title={t("panel.context")}
			testId="info-context"
			expanded={expanded}
			onToggle={onToggle}
			status={
				<>
					<span className="min-w-8 flex-1 pl-1">{bar("h-1.5!")}</span>
					<span className={`shrink-0 ${PERCENT_TONE[tone] ?? ""}`}>
						{window}
					</span>
				</>
			}
		>
			<div className="flex items-baseline gap-2.5">
				<BigValue
					value={formatPercent(ctx.percent)}
					className={`text-4xl leading-11 ${PERCENT_TONE[tone] ?? ""}`}
				/>
				<span className="text-muted text-sm tabular-nums">{window}</span>
			</div>
			<ContextMakeup
				threadId={threadId}
				fallback={made}
				bar={(of) => bar("h-3!", of)}
			/>
			<div className="mt-4 flex flex-col items-start gap-2">
				<Button
					size="sm"
					busy={compact.isPending}
					disabled={!ready || running}
					onClick={() => compact.mutate()}
				>
					{t("panel.compact")}
				</Button>
				<ErrorText error={compact.error} />
			</div>
		</InfoRow>
	);
}

/** 线程所属项目的待办（协调对话、不属于项目的线程不显示）；菜单里多一项「发到当前线程」。 */
function ProjectTodoSection({ threadId }: { threadId: string }) {
	const projectId = useThread(threadId, (s) =>
		s.thread && !isCoordinatorThread(s.thread) ? s.thread.projectId : undefined,
	);
	if (!projectId) return null;
	return (
		<ProjectTodoGroup
			key={projectId}
			threadId={threadId}
			projectId={projectId}
		/>
	);
}

function ProjectTodoGroup({
	threadId,
	projectId,
}: {
	threadId: string;
	projectId: string;
}) {
	const { t } = useTranslation();
	// `useProjects` 只含未归档的：不在其中时再查归档列表，项目已归档则只读
	const active = useProjects().data?.projects;
	const archived = useArchivedProjects(
		active !== undefined && !active.some((p) => p.id === projectId),
	).data?.projects;
	const readOnly = archived?.some((p) => p.id === projectId) ?? false;
	// 与清单同一个查询键，不多发请求
	const open =
		useProjectTodos(projectId).data?.todos.reduce(
			(count, todo) => (isTodoDone(todo) ? count : count + 1),
			0,
		) ?? 0;
	const { expanded, onToggle } = useInfoLayer("projectTodos");
	return (
		<InfoRow
			icon="checkSquare"
			title={t("projectTodos.title")}
			testId="info-project-todos"
			status={open > 0 ? open : undefined}
			expanded={expanded}
			onToggle={onToggle}
		>
			<div className="-mx-2">
				<ProjectTodoList
					projectId={projectId}
					readOnly={readOnly}
					threadId={threadId}
					variant="panel"
				/>
			</div>
		</InfoRow>
	);
}

// 标签集合或窗口控件更新不重算整列。各块保持内容高度，超出时整列滚动。
export const InfoPanel = memo(function InfoPanel({
	threadId,
	compact = false,
}: {
	threadId: string;
	compact?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<InfoLayers
			resetKey={threadId}
			label={t("nav.infoPanel")}
			compact={compact}
		>
			<div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto overscroll-contain px-3 pt-3 pb-6 *:shrink-0">
				<OrbSection threadId={threadId} />
				<KeptOrbsRow threadId={threadId} />
				<InfoDetails threadId={threadId} compact={compact} />
			</div>
		</InfoLayers>
	);
});

// 手机先提交首屏的机器一行；下方各组可中断渲染，返回时不必等整列挂载。
function InfoDetails({
	threadId,
	compact,
}: {
	threadId: string;
	compact: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const ready = useDeferredValue(true, !compact);
	const runner = useOrbOf(threadId)?.kind === "runner";
	const orb = useOrbOf(threadId) !== undefined;
	if (!ready) return null;
	return (
		<>
			{/* 换线程时重建：没提交的待办、在途保存的回退清单都只属于原线程 */}
			<TodoSection key={threadId} threadId={threadId} />
			<LatestTurnRow threadId={threadId} />
			<SubagentSection threadId={threadId} />
			<JobsSection threadId={threadId} />
			<SandboxSection threadId={threadId} />
			<div className="flex flex-col empty:hidden">
				{orb && !runner && <KeptCodeRow threadId={threadId} />}
				<ContextRow threadId={threadId} />
				<ProjectTodoSection threadId={threadId} />
			</div>
			<InfoCells>
				{orb && !runner && <SessionFilesRow threadId={threadId} />}
				<InfoLink
					icon="message"
					title={t("btw.title")}
					onClick={() => uiStore.getState().open({ kind: "btw" })}
				/>
				{(["get_usage", "get_session_stats"] as const).map((report) => (
					<InfoLink
						key={report}
						icon={report === "get_usage" ? "coin" : "chart"}
						title={t(`report.${report}`)}
						onClick={() => uiStore.getState().open({ kind: "report", report })}
					/>
				))}
				<LinkedReposSection threadId={threadId} />
				<CapabilitiesRow threadId={threadId} />
				{orb && <ConfigCopiesRow threadId={threadId} />}
			</InfoCells>
		</>
	);
}
