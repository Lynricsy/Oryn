/**
 * 线程页头（渐进模糊纱）：宽页头 `ThreadHeader` 是面包屑 Space / 项目 / 标题卡（图标 + 可编辑标题 + 代码）、定时胶囊、orb 胶囊、会话树 / 面板 / More Actions；
 * 手机是 `CompactThreadHeader`（另一个文件），两者共用这里的 `useThreadActions`（全部线程操作与对话框）。
 * 桌面 App 无系统标题栏：整条页头是拖动区（按钮、标题等可交互元素除外）；两端给窗口控件让位。
 * 定时（M9）：线程内定时显示 `ScheduleChip`，「每次新建线程」定时建出的线程显示 `ScheduleRunChip`，More Actions 有「定时…」；
 * GitHub（M14）：线程关联的 PR 显示 `PrChip`（最多两枚），在定时胶囊之后、orb 胶囊之前；
 * M15：触发规则建立的 issue 任务或发布哨兵的状态显示 `GitHubTaskChip`（`thread.githubTask`），紧跟在 PR 胶囊之后；
 * 归档旁有「归档为已交付」（Space 进度图的 Shipped）。
 */

import type { TFunction } from "i18next";
import { memo, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useBoxOfOrb } from "../../api/box-queries";
import type { Orb, Schemas } from "../../api/client";
import { useForgetMemoryThread } from "../../api/memory-queries";
import { useProjects } from "../../api/queries";
import { useSpaces } from "../../api/space-queries";
import { replaceGonePage } from "../../lib/back-guard";
import { threadHomePath } from "../../lib/bots";
import { confirmAction } from "../../lib/confirm";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { host } from "../../lib/host";
import { isDark, markHex } from "../../lib/native-header";
import { openInAppUrl } from "../../lib/open-in-app";
import { useShownOrb } from "../../lib/orb-status";
import { swapBlock, threadOrbNow } from "../../lib/orb-swap";
import { useRail, useRailActions } from "../../lib/rail";
import { openShareSheet } from "../../lib/share-sheet";
import { snoozeAt } from "../../lib/snooze";
import {
	hueVar,
	THREAD_COLORS,
	THREAD_HUE,
	threadHue,
} from "../../lib/thread-color";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { parseTitleCard, withTitleCard } from "../../lib/title";
import { useBreakpoint, useViewportSegments } from "../../lib/viewport";
import { deleteThread, patchThread, renameThread } from "../../state/actions";
import { openShellDialog } from "../../state/shell-dialog";
import { useIndex, useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { uiStore, useUi } from "../../state/ui";
import { BrowserRelayChip } from "../BrowserRelayControl";
import { boxThreadLabel } from "../boxes/box-model";
import { PrChip, prRepoLabel } from "../github/PrChip";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import { RailToggle, TOGGLE_FLAT } from "../rail/RailToggle";
import { ScheduleChip, ScheduleRunChip } from "../schedule/ScheduleChip";
import { Badge, ProjectBadge, StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import { OrbBead } from "../ui/OrbBead";
import { IconButton, Menu, type MenuItem } from "../ui/primitives";
import { useArchiveThread } from "./ArchiveDialog";
import { ThreadArt } from "./ConfirmArt";
import { headerStatus, useRunStatus } from "./run-status";

/** 页头背后渐进模糊纱的高度（px）：48px 页头 + 16px 渐隐，模糊在页头下沿之后 16px 内减到 0；转录顶部留白取同一个值。 */
export const HEADER_VEIL = 64;
/** 手机悬浮页头的纱高（px）：8px 上边距 + 46px 标题胶囊 + 8px，再 16px 渐隐；转录顶部留白取同一个值。 */
export const COMPACT_HEADER_VEIL = 78;

export { hueVar, snoozeAt, THREAD_COLORS, THREAD_HUE, threadHue };

export function useOrbOf(threadId: string): Orb | undefined {
	const fromThread = useThread(threadId, (s) => s.orb);
	const orbId = useThread(threadId, (s) => s.thread?.orbId);
	const fromIndex = useIndex((s) => (orbId ? s.orbs[orbId] : undefined));
	if (fromIndex && fromThread)
		return fromIndex.stateChangedAt >= fromThread.stateChangedAt
			? fromIndex
			: fromThread;
	return fromIndex ?? fromThread;
}

/** orb 状态胶囊：状态珠 + 状态文字（页头窄时只留状态珠）；点击打开信息面板。环境失败时是错误色圆点 + 文案。 */
function OrbChip(props: {
	threadId: string;
	orb: Orb;
	working: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useShownOrb(props.orb) ?? props.orb;
	const { working } = props;
	const run = useRunStatus(props.threadId);
	const { failed: failedRun, label: state } = headerStatus(orb, run, t);
	return (
		<button
			type="button"
			aria-label={t("thread.orbState", { state })}
			title={t("thread.orbState", { state })}
			className={`ml-1.5 inline-flex h-[26px] shrink-0 items-center gap-[7px] rounded-full border px-2 font-medium text-xs transition-colors duration-150 @lg/header:pr-2.5 @lg/header:pl-[9px] ${failedRun ? "border-err/30 bg-err/5 text-err hover:bg-err/10" : "border-border bg-panel/60 text-fg hover:bg-hover"}`}
			onClick={() => uiStore.getState().openPanel("info")}
		>
			{failedRun ? (
				<span aria-hidden className="inline-grid h-3 w-3 place-items-center">
					<StatusDot tone="err" />
				</span>
			) : (
				<OrbBead state={orb.state} active={working} size={12} label={state} />
			)}
			<span aria-hidden className="hidden @lg/header:inline">
				{state}
			</span>
		</button>
	);
}

/**
 * box 线程（M23）的页头胶囊：`<box> · <app 或 机器>`，整体是到 box 页的链接。box 列表还没到时保持 orb 胶囊。
 */
function BoxChip({
	threadId,
	orb,
	cwd,
	working,
}: {
	threadId: string;
	orb: Orb;
	cwd?: string;
	working: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const box = useBoxOfOrb(orb.id);
	const label = boxThreadLabel(orb, { cwd }, box ? [box] : undefined, t);
	if (!box || !label)
		return <OrbChip threadId={threadId} orb={orb} working={working} />;
	return (
		<Link
			to={`/boxes/${box.id}`}
			data-testid="box-chip"
			title={t("boxes.openBox")}
			className="ml-1.5 inline-flex h-[26px] min-w-0 shrink items-center gap-[7px] rounded-full border border-border bg-panel/60 px-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover @lg/header:pr-2.5 @lg/header:pl-[9px]"
		>
			<Icon name="hardDrives" size={13} className="shrink-0 text-muted" />
			<span className="min-w-0 truncate">{label}</span>
		</Link>
	);
}

/** 长路径只留最后两段（`…/code/oryn`），完整路径放悬停提示。 */
export function shortPath(p: string): string {
	const parts = p.split("/").filter(Boolean);
	return parts.length > 2 ? `…/${parts.slice(-2).join("/")}` : p;
}

type GitHubThreadTask = Schemas["GitHubThreadTask"];

const ISSUE_STATES = [
	"new",
	"reproducing",
	"fixing",
	"reviewing",
	"opened",
	"needs_info",
	"merged",
	"closed",
	"abandoned",
] as const satisfies readonly Schemas["GitHubTaskState"][];

const RELEASE_STATES = [
	"awaiting_ci",
	"fixing",
	"green",
	"failed",
	"superseded",
] as const satisfies readonly Schemas["GitHubReleaseState"][];

/** 任务状态的语义色：只有成功、等待处理与失败上色，其余中性（不显示状态点）。 */
const TASK_TONE: Record<string, "ok" | "warn" | "err"> = {
	merged: "ok",
	green: "ok",
	needs_info: "warn",
	awaiting_ci: "warn",
	failed: "err",
};

/** GitHub 任务的对象（`#12` 或 `v1.2.0`）与状态文案；服务端出现新状态值时原样显示。 */
export function githubTaskText(
	task: GitHubThreadTask,
	t: TFunction,
): { subject: string; state: string } {
	if (task.kind === "release") {
		const s = RELEASE_STATES.find((x) => x === task.state);
		return {
			subject: `v${task.version ?? ""}`,
			state: s ? t(`github.task.release.${s}`) : task.state,
		};
	}
	const s = ISSUE_STATES.find((x) => x === task.state);
	return {
		subject: `#${task.number ?? ""}`,
		state: s ? t(`github.task.issue.${s}`) : task.state,
	};
}

/** 任务在 GitHub 上的页面：issue 页或 `v<版本>` 的 Release 页。 */
export function githubTaskUrl(task: GitHubThreadTask): string {
	return task.kind === "release"
		? `https://github.com/${task.repo}/releases/tag/v${task.version ?? ""}`
		: `https://github.com/${task.repo}/issues/${task.number ?? ""}`;
}

export function githubTaskIcon(task: GitHubThreadTask): "rocket" | "github" {
	return task.kind === "release" ? "rocket" : "github";
}

/** 线程页头的 GitHub 任务胶囊（M15）：图标 +（页头够宽时）`#12 · 修复中`，有语义色时带状态点；点开 GitHub 页面。 */
export function GitHubTaskChip({
	task,
}: {
	task: GitHubThreadTask;
}): ReactNode {
	const { t } = useTranslation();
	const { subject, state } = githubTaskText(task, t);
	const tone = TASK_TONE[task.state];
	const label = t(
		task.kind === "release"
			? "github.task.releaseLabel"
			: "github.task.issueLabel",
		{ repo: task.repo, subject, state },
	);
	return (
		<a
			href={githubTaskUrl(task)}
			target="_blank"
			rel="noopener noreferrer"
			data-testid="github-task-chip"
			data-state={task.state}
			aria-label={label}
			title={label}
			className="inline-flex h-[26px] shrink-0 items-center gap-1.5 rounded-full border border-border bg-panel/60 px-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover"
		>
			<Icon name={githubTaskIcon(task)} size={12} aria-hidden />
			<span aria-hidden className="hidden tabular-nums @md/header:inline">
				{`${subject} · ${state}`}
			</span>
			{tone && (
				<span className="inline-flex">
					<StatusDot tone={tone} />
				</span>
			)}
		</a>
	);
}

/**
 * runner 线程（M11b）的位置胶囊：状态珠 + `runner 名 · cwd`（页头窄时只留状态珠与名字）；点击打开信息面板。
 * runner 不在线时状态珠是 `stopped` 的静止灰点，与离线提示条一致。
 */
function RunnerChip({
	orb,
	cwd,
	working,
}: {
	orb: Orb;
	cwd?: string;
	working: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const name = orb.providerName ?? t("runner.label");
	const state =
		orb.state === "ready" ? t("runner.online") : t("runner.offline");
	return (
		<button
			type="button"
			data-testid="runner-chip"
			aria-label={t("runner.chip", { name, cwd: cwd ?? "", state })}
			title={cwd ? `${name} · ${cwd}` : name}
			className="ml-1.5 inline-flex h-[26px] min-w-0 shrink items-center gap-[7px] rounded-full border border-border bg-panel/60 px-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover @lg/header:pr-2.5 @lg/header:pl-[9px]"
			onClick={() => uiStore.getState().openPanel("info")}
		>
			<OrbBead state={orb.state} active={working} size={12} label={state} />
			<span aria-hidden className="max-w-28 shrink-0 truncate">
				{name}
			</span>
			{cwd && (
				<span
					aria-hidden
					className="hidden min-w-0 truncate font-mono font-normal text-muted @lg/header:inline"
				>
					<span className="text-ghost">· </span>
					{shortPath(cwd)}
				</span>
			)}
		</button>
	);
}

/** 线程自己的项目：只认线程的 `projectId`，和侧栏分组一致；「无项目」线程没有项目段（即使 orb 属于某个项目）。 */
export function useThreadProject(projectId: string | null | undefined) {
	const projects = useProjects();
	return projectId
		? projects.data?.projects.find((p) => p.id === projectId)
		: undefined;
}

/**
 * 宽页头面包屑里的项目段（线程页与 Space 页共用）：整段显示或整段隐藏，页头够宽时带项目名，中等宽度只留徽标，
 * 再窄连徽标一起隐藏。
 */
export function ProjectSegment({
	project,
}: {
	project: { name: string; icon?: string };
}): ReactNode {
	return (
		<span
			className="hidden shrink-0 items-center gap-2 text-sm @md/header:inline-flex"
			title={project.name}
		>
			<ProjectBadge name={project.name} icon={project.icon} />
			<span className="hidden max-w-40 truncate text-muted @lg/header:inline">
				{project.name}
			</span>
			<span aria-hidden className="text-ghost">
				/
			</span>
		</span>
	);
}

/** 线程所属的 Space（Space 聊天里派出的线程）。 */
export function useThreadSpace(spaceId: string | null | undefined) {
	const spaces = useSpaces();
	return spaceId
		? spaces.data?.spaces?.find((s) => s.id === spaceId)
		: undefined;
}

/** 定时对话框的目标：线程内定时，或建出本线程的「每次新建线程」定时。 */
export type ScheduleTarget =
	| { mode: "thread" }
	| { mode: "new_thread"; id: string };

/**
 * 线程的全部操作（宽页头的 More Actions 与手机标题菜单共用）：菜单项按宽页头菜单的顺序排，`key` 稳定（手机菜单按 key 取用、重排）。
 * `act` 包一层错误收集（失败文案进 `error`）；`archiveDialog` 由调用方渲染。
 */
export function useThreadActions(threadId: string): {
	items: MenuItem[];
	act: (fn: () => Promise<unknown>) => () => void;
	error: string | null;
	openSchedule: (target: ScheduleTarget) => void;
	archiveDialog: ReactNode;
} {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const thread = useThread(threadId, (s) => s.thread);
	const swapBlocked = swapBlock(useOrbOf(threadId));
	const [error, setError] = useState<string | null>(null);
	// 宽、窄两种页头随断点互换，定时对话框不能放在页头里
	const openSchedule = (target: ScheduleTarget) =>
		openShellDialog(
			target.mode === "thread"
				? { kind: "schedule", target: { mode: "thread", threadId } }
				: {
						kind: "schedule",
						scheduleId: target.id,
						target: { mode: "new_thread" },
					},
		);
	const act = (fn: () => Promise<unknown>) => () => {
		setError(null);
		fn().catch((e: unknown) =>
			setError(e instanceof Error ? e.message : String(e)),
		);
	};
	const { archive, dialog: archiveDialog } = useArchiveThread();
	const forgetMemory = useForgetMemoryThread();
	const title =
		parseTitleCard(thread?.title ?? "").text || t("thread.untitled");
	const items: MenuItem[] = [
		{
			key: "pin",
			icon: "pin",
			label: thread?.pinned ? t("thread.unpin") : t("thread.pin"),
			onSelect: act(() => patchThread(threadId, { pinned: !thread?.pinned })),
		},
		...(thread && !isCoordinatorThread(thread)
			? [
					{
						key: "mute",
						icon: "bell" as const,
						label: thread.muted ? t("thread.unmute") : t("thread.mute"),
						onSelect: act(() =>
							patchThread(threadId, { muted: !thread.muted }),
						),
					},
				]
			: []),
		{
			key: "snooze",
			icon: "clock",
			label: t("thread.snooze"),
			children: [
				...(["1h", "3h", "tomorrow", "week"] as const).map((k) => ({
					key: k,
					label: t(`thread.snoozeFor.${k}`),
					onSelect: act(() =>
						patchThread(threadId, { snoozedUntil: snoozeAt(k) }),
					),
				})),
				{
					key: "clear",
					label: t("thread.snoozeClear"),
					onSelect: act(() => patchThread(threadId, { snoozedUntil: 0 })),
				},
			],
		},
		{
			key: "schedule",
			icon: "clock",
			label: t("thread.schedule"),
			disabled: Boolean(thread?.archivedAt),
			onSelect: () => openSchedule({ mode: "thread" }),
		},
		{
			key: "archive",
			icon: "archive",
			label: thread?.archivedAt ? t("thread.unarchive") : t("thread.archive"),
			onSelect: act(() =>
				thread?.archivedAt
					? patchThread(threadId, { archived: false })
					: archive(thread ?? { id: threadId }),
			),
		},
		...(thread?.archivedAt
			? []
			: [
					{
						key: "archiveShipped",
						icon: "rocket" as const,
						label: t("thread.archiveShipped"),
						hint: t("thread.archiveShippedHint"),
						title: t("thread.archiveShippedTitle"),
						onSelect: act(() => archive(thread ?? { id: threadId }, true)),
					},
				]),
		{
			key: "rename",
			icon: "edit",
			label: t("thread.rename"),
			onSelect: () => uiStore.getState().open({ kind: "rename" }),
		},
		{
			key: "labels",
			icon: "list",
			label: t("thread.labels"),
			onSelect: () => uiStore.getState().open({ kind: "labels" }),
		},
		{
			key: "color",
			icon: "palette",
			label: t("thread.color"),
			children: [
				...THREAD_COLORS.map((c) => ({
					key: c,
					label: (
						<span className="inline-flex items-center gap-2">
							<span
								className="thread-mark h-2.5 w-2.5 rounded-full"
								style={hueVar(THREAD_HUE[c] ?? 0)}
							/>
							{t(`color.${c}`)}
						</span>
					),
					onSelect: act(() => patchThread(threadId, { color: c })),
					native: {
						label: t(`color.${c}`),
						icon: { dot: markHex(THREAD_HUE[c] ?? 0, isDark()) },
					},
				})),
				{
					key: "none",
					label: t("color.none"),
					onSelect: act(() => patchThread(threadId, { color: "" })),
				},
			],
		},
		{
			key: "link",
			icon: "copy",
			label: t("thread.copyLink"),
			onSelect: () => void copyWithToast(`${location.origin}/t/${threadId}`),
			// 原生菜单选中时由原生直接写剪贴板（经事件回到网页时已没有用户手势）
			native: { copy: `${location.origin}/t/${threadId}` },
		},
		{
			key: "systemShare",
			icon: "systemShare",
			label: t("shareSheet.shareLinkAction"),
			onSelect: () =>
				void openShareSheet({
					title: parseTitleCard(thread?.title ?? "").text || undefined,
					url: `${location.origin}/t/${threadId}`,
				}),
		},
		// 浏览器里打开的线程页（M52）：装了 Oryn App 的设备在 App 里打开同一个线程；壳里不给
		...(host.kind === "web"
			? [
					{
						key: "openInApp",
						icon: "device" as const,
						label: t("openInApp.action"),
						onSelect: () =>
							window.location.assign(
								openInAppUrl(`/t/${encodeURIComponent(threadId)}`),
							),
					},
				]
			: []),
		{
			key: "costUsage",
			icon: "chart",
			label: t("thread.costUsage"),
			onSelect: () =>
				navigate(
					`/stats/usage?thread=${encodeURIComponent(threadId)}&range=all`,
				),
		},
		{
			key: "find",
			icon: "search",
			label: t("actions.findInThread"),
			onSelect: () => uiStore.getState().setFind(threadId),
		},
		{
			key: "questions",
			icon: "listBullets",
			label: t("transcript.questions.title"),
			onSelect: () => uiStore.getState().setQuestions(threadId),
		},
		{
			key: "share",
			icon: "share",
			label: t("share.header.action"),
			onSelect: () => uiStore.getState().open({ kind: "share" }),
		},
		{
			key: "export",
			icon: "download",
			label: t("threadExport.action"),
			onSelect: () => uiStore.getState().open({ kind: "export" }),
		},
		{
			key: "fork",
			icon: "fork",
			label: t("thread.fork"),
			onSelect: () => uiStore.getState().open({ kind: "fork" }),
		},
		{
			key: "swapOrb",
			icon: "swap",
			label: t("orbSwap.menu"),
			disabled: swapBlocked !== null,
			...(swapBlocked && { title: t(`orbSwap.blocked.${swapBlocked}`) }),
			onSelect: () => uiStore.getState().open({ kind: "swapOrb" }),
		},
		{
			key: "attachments",
			icon: "file",
			label: t("attachments.title"),
			onSelect: () => uiStore.getState().open({ kind: "attachments" }),
		},
		{
			key: "debug",
			icon: "bug",
			label: t("thread.debug"),
			onSelect: () => uiStore.getState().open({ kind: "debug" }),
		},
		{
			key: "forgetMemory",
			icon: "brain",
			label: t("memoryPage.browse.forget"),
			onSelect: async () => {
				if (
					!(await confirmAction({
						title: t("memoryPage.browse.forgetTitle", { title }),
						body: t("memoryPage.browse.forgetBody"),
						action: t("memoryPage.browse.forget"),
						danger: true,
					}))
				)
					return;
				act(async () => {
					const { deleted, pending } = await forgetMemory.mutateAsync(threadId);
					const done = t("memoryPage.browse.forgotten", { n: deleted });
					showToast({
						text: pending
							? `${done} ${t("memoryPage.browse.forgetPending", { n: pending })}`
							: done,
					});
				})();
			},
		},
		{
			key: "delete",
			icon: "trash",
			danger: true,
			label: t("thread.delete"),
			onSelect: async () => {
				if (
					!(await confirmAction({
						title: t("thread.deleteConfirm", { title }),
						art: {
							title: t("thread.deleteThis"),
							picture: <ThreadArt id={threadId} />,
						},
						body: t(
							threadOrbNow(threadId)?.missing
								? "thread.deleteConfirmBodyMissing"
								: "thread.deleteConfirmBody",
						),
						action: t("common.delete"),
						danger: true,
					}))
				)
					return;
				act(async () => {
					const from = location.pathname;
					await deleteThread(threadId);
					// 等的时候去了别处：不带走，只说一声
					if (location.pathname === from)
						replaceGonePage(navigate, threadHomePath(thread));
					else showToast({ text: t("thread.deleted", { title }) });
				})();
			},
		},
	];
	return { items, act, error, openSchedule, archiveDialog };
}

/**
 * 宽页头的菜单：常用的在前，相近的收进一级子菜单，组间画分隔线，一屏放得下。每个线程操作都要出现在某一组里。
 * 手机标题菜单自己分组（`CompactThreadHeader`）。
 */
export function groupThreadMenu(
	items: readonly MenuItem[],
	t: TFunction,
): MenuItem[] {
	const pick = (...keys: string[]) =>
		keys.flatMap((k) => items.find((i) => i.key === k) ?? []);
	return [
		pick("rename", "pin", "snooze", "schedule"),
		pick("find", "questions", "fork", "swapOrb", "attachments", "export"),
		[
			{
				key: "sharing",
				icon: "share" as const,
				label: t("thread.menuShare"),
				children: pick("link", "share", "systemShare", "openInApp"),
			},
			...pick("color"),
			{
				key: "other",
				icon: "list" as const,
				label: t("thread.menuOther"),
				children: pick("labels", "mute", "costUsage", "debug", "forgetMemory"),
			},
		],
		pick("archive", "archiveShipped", "delete"),
	].flatMap((group, g) =>
		group.map((item, i) =>
			g > 0 && i === 0 ? { ...item, divider: true } : item,
		),
	);
}

/**
 * 宽页头（medium / expanded；手机是 `CompactThreadHeader`）：Space / 项目 / 标题卡 / 标题（点击就地改名）、
 * 公开、定时与 orb 胶囊、会话树 / 面板开关 / More Actions。
 */
export const ThreadHeader = memo(function ThreadHeader({
	threadId,
	sidebarToggle,
	veil = HEADER_VEIL,
	safeTop = 0,
	infoBeside = false,
}: {
	threadId: string;
	/** 非 expanded 宽度时在标题栏左侧显示侧边栏开关；expanded 下侧栏收起时也显示 */
	sidebarToggle: boolean;
	/** 渐进模糊纱的高度（px）；页头下方还叠着一行（medium 的同级标签条）时加上那一行，纱一起盖住 */
	veil?: number;
	/** 页面铺到状态栏下面时的顶部安全区（px）：页头往下推这么多、纱从屏幕顶部盖起（轻模糊）；缺省 0 */
	safeTop?: number;
	/** 旁边正显示着信息面板：orb / runner 的状态、规格都在那里，页头不再重复这枚胶囊 */
	infoBeside?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useThread(threadId, (s) => s.thread);
	// 右边开着旁边打开的线程时也算开着：收起按钮在那一层上
	const panelOpen = useUi((s) => s.panelOpen || s.beside?.host === threadId);
	const sidebarCollapsed = useUi((s) => s.sidebarCollapsed);
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	// 面板开关只属于 expanded 三栏：窄屏面板是同级标签，双段视口右段常驻
	const panelToggle = bp === "expanded" && !segments;
	const orb = useOrbOf(threadId);
	const project = useThreadProject(thread?.projectId);
	const card = parseTitleCard(thread?.title ?? "");
	const hue = threadHue(thread?.color);
	const [editing, setEditing] = useState<string | null>(null);
	const space = useThreadSpace(thread?.spaceId);
	const { items, act, error, openSchedule, archiveDialog } =
		useThreadActions(threadId);
	const menu = groupThreadMenu(items, t);
	const isRunner = orb?.kind === "runner";
	// iPhone Duo 竖栏在时树、信息面板、更多这三个进竖栏（Rail.tsx），页头只留标题与状态
	const rail = useRail() !== null;
	useRailActions(
		rail
			? [
					{
						id: "tree",
						icon: "tree",
						label: t("thread.tree"),
						onClick: () => uiStore.getState().open({ kind: "tree" }),
					},
					...(panelToggle
						? [
								{
									id: "panel",
									icon: "panel" as const,
									label: t("nav.infoPanel"),
									active: panelOpen,
									onClick: () => {
										uiStore.getState().closeBeside();
										uiStore.getState().setPanel(!panelOpen);
									},
								},
							]
						: []),
					{
						id: "more",
						icon: "more",
						label: t("thread.moreActions"),
						menu,
					},
				]
			: null,
	);

	return (
		<header
			data-window-drag=""
			className="veil-host relative isolate @container/header flex h-12 shrink-0 items-center gap-1.5 px-2 sm:pl-3"
			style={
				safeTop > 0 ? { height: 48 + safeTop, paddingTop: safeTop } : undefined
			}
		>
			<div
				aria-hidden
				className="veil"
				data-band={safeTop > 0 ? "" : undefined}
				style={{ height: veil + safeTop }}
			>
				<i />
				<i />
				<i />
			</div>
			<ChromeLead />
			{(sidebarToggle || sidebarCollapsed) && (
				<IconButton
					icon={sidebarToggle ? "menu" : "sidebar"}
					label={t("nav.sidebar")}
					data-sidebar-toggle=""
					onClick={() => uiStore.getState().toggleSidebar()}
				/>
			)}
			{space && (
				// Space 段只在宽页头出现：Space / 项目 / 标题
				<Link
					to={`/space/${space.id}`}
					data-testid="header-space"
					className="hidden shrink-0 items-center gap-2 text-sm @xl/header:inline-flex"
					title={space.name}
				>
					<ProjectBadge name={space.name} icon={space.icon} />
					<span className="max-w-32 truncate text-muted hover:text-fg">
						{space.name}
					</span>
					<span aria-hidden className="text-ghost">
						/
					</span>
				</Link>
			)}
			{project && <ProjectSegment project={project} />}
			{/* 面包屑只有 项目 / 标题卡 / 标题；没有标题图标时线程色是一根短竖条 */}
			{!card.icon && hue !== undefined && editing === null && (
				<span
					aria-hidden
					className="thread-mark h-3.5 w-[3px] shrink-0 rounded-full"
					style={hueVar(hue)}
				/>
			)}
			{editing !== null ? (
				<form
					className="min-w-0 flex-1"
					onSubmit={(e) => {
						e.preventDefault();
						const text = editing.trim();
						setEditing(null);
						if (!text || !thread) return;
						// 原标题带 omp 标题卡时保留 `<图标> <代码>: ` 前缀
						const title = withTitleCard(thread.title, text);
						if (title !== thread.title)
							act(() => renameThread(threadId, title))();
					}}
				>
					<input
						ref={(el) => el?.focus()}
						aria-label={t("thread.rename")}
						className="w-full rounded-md bg-inset px-2 py-1 font-medium text-sm"
						value={editing}
						onChange={(e) => setEditing(e.target.value)}
						onBlur={(e) => e.currentTarget.form?.requestSubmit()}
					/>
				</form>
			) : (
				<button
					type="button"
					className="flex shrink-[99] items-center gap-1.5 rounded-md px-1 py-1 text-left font-semibold text-sm tracking-tight transition-colors duration-150 hover:bg-hover"
					// 标题是点击改名的入口，再挤也留着：先把标题缩到这么宽，还不够才收起后面放不下的胶囊；短标题不撑宽
					style={{
						minWidth: `min(9rem, ${(card.text.length || 6) * 0.5 + 2.5}em)`,
					}}
					title={t("thread.clickToRename")}
					onClick={() => setEditing(card.text)}
				>
					{/* 标题前的图标：有标题卡图标用它；没有时窄页头（项目段已隐藏）退到项目徽标，都没有就留空 */}
					{card.icon ? (
						<span
							aria-hidden
							data-title-glyph="card"
							className="title-glyph inline-flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-xs text-xs leading-none"
						>
							{card.icon}
						</span>
					) : (
						project && (
							<span
								aria-hidden
								data-title-glyph="project"
								className="inline-flex shrink-0 @md/header:hidden"
							>
								<ProjectBadge name={project.name} icon={project.icon} />
							</span>
						)
					)}
					<span className="min-w-0 truncate">
						{card.text || t("thread.untitled")}
					</span>
					{card.code && (
						<span
							aria-hidden
							className="hidden shrink-0 font-normal @2xl/header:inline-flex"
						>
							<Badge>{card.code}</Badge>
						</span>
					)}
				</button>
			)}
			{/* 状态胶囊：放不下时横向滚动，不挤标题 */}
			<div className="focus-inset flex h-[26px] min-w-0 shrink items-center gap-x-1.5 overflow-x-auto overflow-y-hidden [scrollbar-width:none] empty:hidden [&::-webkit-scrollbar]:hidden">
				{editing === null && (thread?.publicShares ?? 0) > 0 && (
					// 有未撤销的公开链接：中性徽标，点开分享对话框管理；窄页头只留地球图标，把宽度让给标题。
					// 读屏名固定为「已公开」（与宽页头上看得见的字一致），链接数量在悬停提示里
					<button
						type="button"
						className="inline-flex shrink-0 rounded-sm"
						aria-label={t("share.header.badge")}
						title={t("share.header.badgeTitle", {
							n: thread?.publicShares ?? 0,
						})}
						onClick={() => uiStore.getState().open({ kind: "share" })}
					>
						<span className="hidden @md/header:inline-flex">
							<Badge icon="globe">{t("share.header.badge")}</Badge>
						</span>
						<span className="inline-flex h-6 w-6 items-center justify-center rounded-sm text-muted @md/header:hidden">
							<Icon name="globe" size={14} />
						</span>
					</button>
				)}
				{editing === null && thread?.schedule && (
					<ScheduleChip
						schedule={thread.schedule}
						onOpen={() => openSchedule({ mode: "thread" })}
					/>
				)}
				{editing === null && thread?.scheduleRun && (
					<ScheduleRunChip
						run={thread.scheduleRun}
						onOpen={() =>
							openSchedule({
								mode: "new_thread",
								id: thread.scheduleRun?.scheduleId ?? "",
							})
						}
					/>
				)}
				{editing === null &&
					thread?.pulls
						?.slice(0, 2)
						.map((p) => (
							<PrChip
								key={`${p.repo}#${p.number}`}
								threadId={threadId}
								pull={p}
								repoLabel={prRepoLabel(
									p,
									project?.github?.fullName,
									thread.linkedRepos,
								)}
							/>
						))}
				{editing === null && thread?.githubTask && (
					<GitHubTaskChip task={thread.githubTask} />
				)}
				{editing === null &&
					orb &&
					!infoBeside &&
					(isRunner ? (
						<RunnerChip
							orb={orb}
							cwd={thread?.cwd}
							working={thread?.state === "working"}
						/>
					) : orb.box ? (
						<BoxChip
							threadId={threadId}
							orb={orb}
							cwd={thread?.cwd}
							working={thread?.state === "working"}
						/>
					) : (
						<OrbChip
							threadId={threadId}
							orb={orb}
							working={thread?.state === "working"}
						/>
					))}
				{editing === null && thread?.kind === "work" && (
					<BrowserRelayChip threadId={threadId} />
				)}
			</div>
			<span className="min-w-0 flex-1" />
			{error && (
				<span className="max-w-40 truncate text-err text-xs" title={error}>
					{error}
				</span>
			)}
			{!rail && (
				<>
					<IconButton
						icon="tree"
						label={t("thread.tree")}
						onClick={() => uiStore.getState().open({ kind: "tree" })}
					/>
					<Menu
						items={menu}
						trigger={(p) => (
							<IconButton icon="more" label={t("thread.moreActions")} {...p} />
						)}
					/>
					{/* 开着时收起按钮在栏的右上角，这里不放第二个 */}
					{panelToggle && !panelOpen && (
						<RailToggle
							open={false}
							waiting={0}
							onToggle={() => uiStore.getState().setPanel(true)}
							className={TOGGLE_FLAT}
							size={16}
						/>
					)}
				</>
			)}
			<ChromeTail />
			{archiveDialog}
		</header>
	);
});
