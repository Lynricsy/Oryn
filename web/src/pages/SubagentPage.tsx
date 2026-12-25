/**
 * 子 agent 整页（`/t/<线程>/agent/<子 agent id>`，侧栏的子 agent 行打开）：与线程页同一种版式——对话纸面里转录铺满，
 * 玻璃页头与玻璃输入坞绝对定位盖在其上，输入坞高度驱动转录底部留白。转录用主会话同一套构建与渲染（`buildTranscript` +
 * `Transcript`），数据与对话框共用 `useSubagentSession`（已入库的存档优先，没有才向 agent 拉取）。
 * 子 agent 不支持的线程功能不出现：没有右面板、模式、模型切换、斜杠命令、回退 / 分叉 / 标注；输入坞发的是引导
 * （`steer_subagent`，可带附件：图片内联、其余文件上传到线程附件，由控制面在正文末尾追加附件块），运行中可停止
 * （`cancel_subagent`），复活与终止在页头的更多菜单里。agent 不可查询或打开的是较早
 * 主会话的同名存档时只读。
 */

import {
	type KeyboardEvent,
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { useAgentFace } from "../api/identity-queries";
import {
	AttachButton,
	AttachmentStrip,
	missingAttachments,
	useAttachments,
} from "../components/composer/attachments";
import { ModelFace } from "../components/composer/ComposerMeta";
import {
	ComposerFooter,
	ComposerToolRow,
	composerInputClass,
	SendKey,
} from "../components/composer/ComposerParts";
import { DockPillShell } from "../components/composer/DockPill";
import { ExpandedEditor } from "../components/composer/ExpandedEditor";
import { useCollapsingDock } from "../components/composer/useCollapsingDock";
import {
	useExpandedInput,
	useGrowingInput,
} from "../components/composer/useGrowingInput";
import { NotFoundPage } from "../components/layout/NotFoundPage";
import { useChromeSides } from "../components/layout/WindowControls";
import { CompactHeader } from "../components/thread/CompactHeader";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import {
	SubagentLoadFailed,
	ThreadDialogs,
	useSubagentSession,
} from "../components/thread/Dialogs";
import { BannerShell } from "../components/thread/EnvBanner";
import { SubagentSteers } from "../components/thread/SubagentSteers";
import {
	COMPACT_HEADER_VEIL,
	HEADER_VEIL,
} from "../components/thread/ThreadHeader";
import {
	AgentAvatar,
	agentStateLabel,
} from "../components/transcript/AgentAvatar";
import {
	TranscriptContext,
	type TranscriptContextValue,
	type TurnIdentities,
} from "../components/transcript/context";
import { TypingDots } from "../components/transcript/MessageView";
import { SubagentContextRing } from "../components/transcript/SubagentModelContext";
import {
	SubagentNow,
	SubagentTime,
} from "../components/transcript/SubagentReadout";
import { Transcript } from "../components/transcript/Transcript";
import type { AgentVisualState } from "../components/ui/AgentStatusAvatar";
import { Badge, Sheet, TitleGlyph } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import {
	describeError,
	EmptyState,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
} from "../components/ui/primitives";
import { attachmentSendTimeoutMs } from "../lib/attachments";
import { useWorkThreadPath } from "../lib/bots";
import { composerKeyAction } from "../lib/composer";
import { useImeComposition } from "../lib/ime";
import type { SessionFiles } from "../lib/local-url";
import { modelBrand, shortModelName } from "../lib/model-brand";
import { indexSpotlight, type SpotlightRecord } from "../lib/spotlight";
import { subagentPath } from "../lib/subagent-path";
import { parseTitleCard } from "../lib/title";
import { useBreakpoint, useSafeTop } from "../lib/viewport";
import type { ImageContent, OmpCommand } from "../omp/types";
import { realtime } from "../realtime/socket";
import { steerSubagentFrame } from "../state/actions";
import { useKeptDraft, useKeptSend } from "../state/kept-drafts";
import {
	TAIL_ENTRIES,
	useConnection,
	useIndex,
	useThread,
	useThreadGone,
} from "../state/stores";
import {
	remoteSubagentEntries,
	subagentName,
	subagentSessionEntries,
} from "../state/subagent-entries";
import {
	type SubagentActivity,
	type SubagentArchiveReason,
	type SubagentNode,
	type SubagentProgress,
	type SubagentTiming,
	subagentVisualState,
} from "../state/subagent-tree";
import { toolResultIdOf } from "../state/thread-reducer";
import {
	buildTranscript,
	buildTranscriptHistory,
	type TranscriptItem,
} from "../state/transcript";
import { uiStore, useSidebarShown } from "../state/ui";
import {
	DC_DOCK_BOTTOM,
	DC_SHEET_RIGHT,
	type ScreenHeaderLayout,
} from "./ThreadPage";

const noop = () => undefined;
const NO_TOOLS = {};
const NO_TOOL_ORDER: string[] = [];
const NO_NOTICES: [] = [];

/**
 * 子 agent 的条目属于它自己的会话，不在线程的主会话分支上：去掉条目 id，消息菜单只留「复制」，
 * 不出现回退、分叉、标注与引用（它们都作用于主会话）。
 */
function withoutEntryActions(item: TranscriptItem): TranscriptItem {
	return (item.kind === "message" || item.kind === "custom_message") &&
		item.entryId !== undefined
		? { ...item, entryId: undefined }
		: item;
}

export function SubagentPage(): ReactNode {
	const { threadId = "", subagentId = "" } = useParams();
	const [search] = useSearchParams();
	const file = search.get("file") ?? undefined;
	const gone = useThreadGone(threadId);
	if (gone) return <NotFoundPage kind="thread" />;
	return (
		<SubagentScreen
			// 换一个子 agent 就换一份虚拟列表、输入草稿与测高
			key={`${threadId}:${subagentId}:${file ?? ""}`}
			threadId={threadId}
			id={subagentId}
			file={file}
		/>
	);
}

function SubagentScreen({
	threadId,
	id,
	file,
}: {
	threadId: string;
	id: string;
	file?: string;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const expanded = bp === "expanded";
	const safeTop = useSafeTop();
	const chrome = useChromeSides();
	const sidebarShown = useSidebarShown(chrome.left !== null);
	const conn = useConnection((s) => s.status);
	const threadPath = useWorkThreadPath(threadId);
	const snapshotReceived = useThread(threadId, (s) => s.snapshotReceived);
	const awaitingReplay = useThread(threadId, (s) => s.awaitingReplay);
	const session = useSubagentSession(threadId, id, file);
	const { entries, savedFile, local, messages, act } = session;

	// 与线程页同一份订阅参数（尾窗）：在线程页与子 agent 页之间来回不重新补发
	useEffect(() => {
		if (!threadId) return;
		const unsub = realtime.subscribe(threadId, { tail: TAIL_ENTRIES });
		realtime.focus(threadId);
		return () => {
			unsub();
			realtime.focus(null);
		};
	}, [threadId]);
	// 进入时关掉线程页留下的对话框（本页也挂着线程对话框，如后台任务详情）
	useEffect(() => {
		uiStore.getState().close();
	}, []);

	const subEntries = useMemo(
		() =>
			local.length > 0 && savedFile
				? subagentSessionEntries(entries, savedFile)
				: remoteSubagentEntries(messages),
		[local.length, savedFile, entries, messages],
	);
	const model = useMemo(() => {
		const s = {
			entries: subEntries,
			leafEntryId: undefined,
			liveMessage: null,
			liveTools: NO_TOOLS,
			liveToolOrder: NO_TOOL_ORDER,
			notices: NO_NOTICES,
		};
		return buildTranscript(s, buildTranscriptHistory(s));
	}, [subEntries]);
	const items = useMemo(
		() => model.items.map(withoutEntryActions),
		[model.items],
	);
	// 工具结果里的 `local://` 按存档所在的会话文件解析（同对话框）；合成的远端条目没有文件
	const sessionFiles = useMemo((): SessionFiles | undefined => {
		if (!savedFile) return undefined;
		const byTool = new Map<string, string>();
		let spotlight: Map<string, SpotlightRecord> | undefined;
		for (const e of entries) {
			if (e.file !== savedFile) continue;
			const callId = toolResultIdOf(e);
			if (callId) byTool.set(callId, e.file);
			spotlight = indexSpotlight(spotlight, e, callId);
		}
		return { byTool, spotlight, main: savedFile };
	}, [entries, savedFile]);
	// 回合头是这个子 agent 自己（头像按 agent 定义取），不是线程的主 agent
	const agentName = session.agent ?? "";
	const face = useAgentFace(agentName, agentName !== "");
	const identities = useMemo(
		(): TurnIdentities => ({
			faces: [],
			fallback: {
				name: session.agent,
				avatar: {
					avatarIcon: face.face?.avatarIcon ?? face.glyph,
					avatarImage: face.face?.avatarImage,
				},
			},
			fallbackKind: "agent",
		}),
		[session.agent, face],
	);
	const ctx = useMemo(
		(): TranscriptContextValue => ({
			threadId,
			subSession: true,
			toolResults: model.toolResults,
			interruptedTools: model.interruptedTools,
			sessionFiles,
			openSubagent: (sid) => navigate(subagentPath(threadPath, sid)),
			forkFrom: noop,
			rewindTo: noop,
			labelEntry: noop,
			// 没有右面板：artifact 在整页查看器里打开
			openArtifact: (aid) => navigate(`/artifacts/${aid}`),
			identities,
		}),
		[
			threadId,
			model.toolResults,
			model.interruptedTools,
			sessionFiles,
			navigate,
			identities,
			threadPath,
		],
	);

	// 窄屏页面铺到状态栏下面：页头让出顶部安全区（同线程页）
	const bleed = !expanded;
	const bleedTop = bleed ? safeTop : 0;
	const compact = bp === "compact";
	const veil = compact ? COMPACT_HEADER_VEIL : HEADER_VEIL;
	const rootRef = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const main = rootRef.current?.closest("main");
		if (!main || !bleed) return;
		main.dataset.safeBleed = "";
		return () => {
			delete main.dataset.safeBleed;
		};
	}, [bleed]);

	// 与线程页同一套输入坞：高度换成转录底部留白，手机上往上翻历史时收成胶囊
	const dock = useCollapsingDock({
		resetKey: `${threadId}/${id}`,
		collapsible: compact,
	});
	const { dockH } = dock;

	const running = session.state === "running" || session.state === "pending";
	const steer = useCallback(
		(input: SteerInput) =>
			act(
				steerSubagentFrame(
					id,
					input.message,
					input.images,
					input.attachmentIds,
				),
				input.attachmentIds.length > 0
					? attachmentSendTimeoutMs(input.attachmentBytes)
					: undefined,
			),
		[act, id],
	);
	const cancel = useCallback(
		() => void act({ type: "cancel_subagent", subagentId: id }),
		[act, id],
	);
	const readonlyNote = session.controllable
		? undefined
		: agentStateLabel(t, "archived", session.archiveReason);
	const loading =
		((!snapshotReceived || awaitingReplay) && entries.length === 0) ||
		(items.length === 0 && session.msgs.isLoading);
	const activity =
		session.state === "running" ? session.progress?.activity : undefined;
	const working = useMemo(
		() =>
			session.state === "running" ? (
				<SubagentWorking activity={activity} />
			) : undefined,
		[session.state, activity],
	);

	return (
		<div ref={rootRef} className="relative flex h-full min-w-0 flex-1">
			<Sheet
				inset={expanded}
				className={`relative flex h-full min-w-0 flex-1 flex-col overflow-visible ${expanded ? DC_SHEET_RIGHT : ""}`}
			>
				<TranscriptContext.Provider value={ctx}>
					<div
						className={`flex min-h-0 flex-1 flex-col overflow-hidden ${expanded ? "dc-tr dc-br rounded-[calc(var(--sheet-r)-1px)] [--dc-r:calc(var(--sheet-r)_-_1px)] [--dc-gap:calc(0.5rem_+_1px)]" : ""}`}
					>
						{loading ? (
							<div className="flex flex-1 items-center justify-center text-muted">
								<Spinner size={18} />
							</div>
						) : items.length > 0 ? (
							<Transcript
								items={items}
								footer={working}
								insetTop={veil + bleedTop}
								insetBottom={dockH + 16}
								onReadDirection={compact ? dock.onReadDirection : undefined}
								trayTop={dock.mini && dock.miniH > 0 ? dock.miniH : undefined}
							/>
						) : (
							<div
								className="flex flex-1 flex-col items-center justify-center px-6"
								style={{ paddingBottom: dockH }}
							>
								{session.msgs.error ? (
									<SubagentLoadFailed msgs={session.msgs} />
								) : (
									<EmptyState icon="message" title={t("subagent.empty")}>
										{session.controllable ? t("subagent.emptyLive") : undefined}
									</EmptyState>
								)}
								{working}
							</div>
						)}
					</div>
				</TranscriptContext.Provider>
				<div
					className="absolute inset-x-0 top-0 z-30"
					data-safe-bleed={bleed ? "" : undefined}
				>
					<SubagentHeader
						threadId={threadId}
						id={id}
						agent={session.agent}
						description={session.description}
						state={session.state}
						archiveReason={session.archiveReason}
						parent={session.parent}
						subagents={session.children}
						controllable={session.controllable}
						act={act}
						compact={compact}
						layout={{
							sidebarToggle: !expanded,
							veil,
							safeTop: bleedTop,
							chromeLeft: !sidebarShown,
							chromeRight: true,
						}}
						onCancel={cancel}
					/>
				</div>
				{conn !== "open" && (
					<div
						className="pointer-events-none absolute inset-x-0 z-20 flex justify-center px-3"
						style={{ top: veil + bleedTop - 8 }}
					>
						<div className="glass flex items-center gap-2 rounded-full px-3 py-1 text-muted text-xs">
							<Spinner size={11} />
							{t(`connection.${conn}`)}
						</div>
					</div>
				)}
				<div
					ref={dock.dockRef}
					// 同线程页：外层透明只管定位，托盘本身是玻璃；底部取安全区与「软键盘 + 12px」的大者
					className="pointer-events-none absolute inset-x-0 bottom-0 z-20 px-3 pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.75rem))] sm:px-5"
				>
					<div className="relative mx-auto w-full max-w-[var(--conv-max-w)]">
						<div
							ref={dock.trayRef}
							data-testid="dock-tray"
							data-dock={compact ? (dock.mini ? "mini" : "open") : undefined}
							className={`glass glass-dock pointer-events-auto mx-auto rounded-xl ${compact ? DC_DOCK_BOTTOM : ""}`}
						>
							<div
								ref={dock.bodyRef}
								inert={dock.mini}
								className="dock-body divide-y divide-[var(--glass-line)]"
							>
								{readonlyNote && (
									<BannerShell
										kind="subagent-readonly"
										tone="info"
										icon={
											<Icon
												name="info"
												size={16}
												weight="fill"
												aria-hidden
												className="mt-0.5 shrink-0 text-accent"
											/>
										}
										title={t("subagent.readonly")}
										detail={readonlyNote}
									/>
								)}
								<SubagentSteers
									threadId={threadId}
									id={id}
									steers={session.steers}
								/>
								<SubagentComposer
									subagentId={id}
									threadId={threadId}
									controllable={session.controllable}
									running={running}
									model={session.model}
									modelRole={session.modelRole}
									error={session.error}
									onSteer={steer}
									onCancel={cancel}
									footer={
										<SubagentStatus
											state={session.state}
											progress={session.progress}
											timing={session.timing}
										/>
									}
								/>
							</div>
							{compact && (
								<DockPillShell
									bodyRef={dock.bodyRef}
									measureRef={dock.pillRef}
									draft={dock.draft}
									shown={dock.mini}
									onExpand={dock.onExpand}
									busy={running}
								>
									{session.model && (
										<span className="inline-flex min-w-[13px] items-center gap-1.5 font-medium text-fg">
											<SubagentModel model={session.model} />
										</span>
									)}
									{session.progress?.contextTokens &&
										session.progress.resolvedModel && (
											<SubagentContextRing
												tokens={session.progress.contextTokens}
												model={session.progress.resolvedModel}
											/>
										)}
								</DockPillShell>
							)}
						</div>
					</div>
				</div>
			</Sheet>
			<ThreadDialogs threadId={threadId} />
		</div>
	);
}

/** 转录末尾的工作状态，与线程页同一处同一种：跃动的三点 + 正在用的工具与意图。 */
function SubagentWorking({
	activity,
}: {
	activity?: SubagentActivity;
}): ReactNode {
	return (
		<div
			data-testid="subagent-working"
			className="flex min-w-0 max-w-[min(100%,var(--conv-max-w))] items-center gap-2.5 py-3"
		>
			<TypingDots />
			{activity && (
				<span className="min-w-0 truncate text-faint text-xs">
					<SubagentNow activity={activity} />
				</span>
			)}
		</div>
	);
}

/** 只读的模型：logo + 短名，与线程输入框的模型胶囊同一种写法。 */
function SubagentModel({ model }: { model: string }): ReactNode {
	const name = model.split("/").pop() ?? model;
	return (
		<ModelFace
			model={model}
			name={name}
			short={shortModelName(name, modelBrand(model))}
		/>
	);
}

/** 输入框下面状态行的读数，位置同线程页：左边上下文圆环，右边状态与用时（运行中状态在页头，这里只走时间）。 */
function SubagentStatus({
	state,
	progress,
	timing,
}: {
	state: AgentVisualState;
	progress?: SubagentProgress;
	timing?: SubagentTiming;
}): ReactNode {
	const { t } = useTranslation();
	const live = state === "running";
	const timed = live
		? timing?.startedAt !== undefined
		: Boolean(timing?.durationMs);
	return (
		<>
			<span className="inline-flex shrink-0 items-center gap-3 font-medium text-muted">
				{progress?.contextTokens && progress.resolvedModel && (
					<SubagentContextRing
						tokens={progress.contextTokens}
						model={progress.resolvedModel}
					/>
				)}
			</span>
			<span className="flex-1" />
			<span
				data-testid="subagent-status"
				className="inline-flex shrink-0 items-center gap-3 font-medium text-muted"
			>
				{/* 存档的原因已经在提示条里 */}
				{state !== "archived" && <span>{agentStateLabel(t, state)}</span>}
				{timed && (
					<span className="inline-flex items-center gap-1">
						<Icon name="clock" size={12} aria-hidden />
						<SubagentTime running={live} timing={timing} />
					</span>
				)}
			</span>
		</>
	);
}

/**
 * 页头：宽屏是同线程页的面包屑（所属线程 / 上级子 agent / 本子 agent 的状态头像与标题），更多菜单里是停止 / 复活 / 终止与
 * 下级子 agent；手机是同线程页的三件玻璃，右边圆钮回到所属线程，操作与上下级都在标题菜单里。
 */
function SubagentHeader({
	threadId,
	id,
	agent,
	description,
	state,
	archiveReason,
	parent,
	subagents,
	controllable,
	act,
	compact,
	layout,
	onCancel,
}: {
	threadId: string;
	id: string;
	agent?: string;
	description?: string;
	state: AgentVisualState;
	archiveReason?: SubagentArchiveReason;
	parent?: SubagentNode;
	/** 直接下级 */
	subagents: readonly SubagentNode[];
	controllable: boolean;
	act: (frame: OmpCommand) => Promise<boolean>;
	compact: boolean;
	layout: ScreenHeaderLayout;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const threadCard = parseTitleCard(
		useIndex((s) => s.threads[threadId]?.title) ?? "",
	);
	const threadTitle = threadCard.text || t("thread.untitled");
	const threadPath = useWorkThreadPath(threadId);
	const parentPath =
		parent && subagentPath(threadPath, parent.row.id, parent.row.file);
	const title = description ?? subagentName(id);
	const controls: MenuItem[] = [
		{
			key: "cancel",
			icon: "xCircle",
			label: t("subagent.cancel"),
			disabled: !controllable,
			onSelect: onCancel,
		},
		{
			key: "revive",
			icon: "restart",
			label: t("subagent.revive"),
			disabled: !controllable,
			onSelect: () => void act({ type: "revive_subagent", agentId: id }),
		},
		{
			key: "abort",
			icon: "stop",
			label: t("subagent.abort"),
			danger: true,
			disabled: !controllable,
			onSelect: () => void act({ type: "abort_subagent", agentId: id }),
		},
	];
	const childItems: MenuItem[] = [];
	if (subagents.length > 0)
		childItems.push({
			key: "children",
			icon: "tree",
			label: t("subagent.children", { n: subagents.length }),
			children: subagents.map(({ row }, i) => {
				const rowState = subagentVisualState(row);
				const name = subagentName(row.id);
				return {
					// 原生菜单的 id 有长度限制，存档路径放不下
					key: String(i),
					leading: (
						<AgentAvatar
							agent={row.agent ?? ""}
							state={rowState}
							size={16}
							title={agentStateLabel(t, rowState, row.archiveReason) ?? name}
						/>
					),
					label: row.description ? `${name} · ${row.description}` : name,
					onSelect: () => navigate(subagentPath(threadPath, row.id, row.file)),
				};
			}),
		});
	const stateLabel = agentStateLabel(t, state, archiveReason);
	const avatar = (size: number) => (
		<AgentAvatar
			agent={agent ?? ""}
			state={state}
			size={size}
			title={stateLabel ?? agent ?? t("subagent.title")}
		/>
	);
	if (compact)
		return (
			<CompactHeader
				id={threadId}
				testId="subagent-header"
				titleTestId="subagent-title"
				veil={layout.veil}
				safeTop={layout.safeTop}
				chromeLeft={layout.chromeLeft}
				chromeRight={layout.chromeRight}
				title={title}
				glyph={avatar(18)}
				meta={[
					<span key="thread" className="inline-flex min-w-0 items-center gap-1">
						<Icon name="branch" size={11} className="shrink-0 opacity-80" />
						<span className="truncate">{threadTitle}</span>
					</span>,
					...(agent
						? [
								<span
									key="agent"
									className="inline-flex shrink-0 items-center gap-1"
								>
									<span className="max-w-24 truncate">{agent}</span>
								</span>,
							]
						: []),
				]}
				quick={controls}
				status={[
					{
						key: "thread",
						icon: "reply",
						label: t("subagent.backToThread"),
						sub: threadTitle,
						native: { sub: { text: threadTitle } },
						onSelect: () => navigate(threadPath),
					},
					...(parent && parentPath
						? [
								{
									key: "parent",
									icon: "tree" as const,
									label: t("subagent.parent"),
									sub: subagentName(parent.row.id),
									native: { sub: { text: subagentName(parent.row.id) } },
									onSelect: () => navigate(parentPath),
								},
							]
						: []),
				]}
				groups={[childItems]}
				native={() => ({
					meta: [
						{ text: threadTitle, icon: { symbol: "arrow.triangle.branch" } },
						...(agent ? [{ text: agent }] : []),
						// 原生胶囊画不了头像外圈的状态，写成文字；存档的说明在输入坞里
						...(stateLabel && state !== "archived"
							? [{ text: stateLabel }]
							: []),
					],
				})}
				tools={[
					{
						id: "thread",
						icon: "reply",
						label: t("subagent.backToThread"),
						title: threadTitle,
						to: threadPath,
						attrs: { "data-testid": "subagent-thread" },
					},
				]}
			/>
		);
	return (
		<CoordinatorHeader
			layout={layout}
			title={
				<nav
					aria-label={t("subagent.hierarchy")}
					className="flex min-w-0 flex-1 items-center gap-1.5 text-sm"
				>
					{/* 面包屑与线程页同一种写法：所属线程 / 上级 / 本子 agent */}
					<Link
						to={threadPath}
						data-testid="subagent-thread"
						title={threadTitle}
						className="inline-flex h-8 min-w-0 shrink items-center gap-2 text-muted hover:text-fg"
					>
						{threadCard.icon && <TitleGlyph icon={threadCard.icon} size={18} />}
						<span className="max-w-48 truncate">{threadTitle}</span>
					</Link>
					<span aria-hidden className="text-ghost">
						/
					</span>
					{parent && parentPath && (
						<>
							<Link
								to={parentPath}
								title={t("subagent.parent")}
								className="hidden min-w-0 max-w-40 shrink truncate text-muted hover:text-fg @xl/header:inline"
							>
								{subagentName(parent.row.id)}
							</Link>
							<span aria-hidden className="hidden text-ghost @xl/header:inline">
								/
							</span>
						</>
					)}
					{avatar(20)}
					<h1
						className="min-w-0 truncate font-semibold text-fg text-sm tracking-tight"
						title={`${agent ?? t("subagent.title")} · ${id}`}
					>
						{title}
					</h1>
					{agent && (
						<span className="hidden shrink-0 @md/header:inline-flex">
							<Badge>{agent}</Badge>
						</span>
					)}
				</nav>
			}
			actions={
				<Menu
					items={[...controls, ...childItems]}
					trigger={(p) => (
						<IconButton icon="more" label={t("thread.moreActions")} {...p} />
					)}
				/>
			}
		/>
	);
}

/** 引导的内容：正文、内联图片与已上传附件的 id（附件块由控制面追加在正文末尾）。 */
interface SteerInput {
	message: string;
	images: ImageContent[];
	attachmentIds: readonly string[];
	/** 随引导发出的附件总字节（决定应答时限） */
	attachmentBytes: number;
}

/**
 * 输入坞的输入区：由线程输入区的同一批部件拼成（`ComposerParts`、`ModelFace`、`ExpandedEditor`），只保留子 agent 支持的部分——
 * 文字引导（发送键偏好同线程输入区）、附件（选文件 / 粘贴；图片内联、其余文件上传到线程附件）、运行中的停止、
 * 所用模型与 role 的只读显示。不可控制（agent 不可查询 / 较早会话的存档）时禁用。
 */
function SubagentComposer({
	threadId,
	subagentId,
	controllable,
	running,
	model,
	modelRole,
	error,
	onSteer,
	onCancel,
	footer,
}: {
	/** 状态行的内容 */
	footer: ReactNode;
	threadId: string;
	subagentId: string;
	controllable: boolean;
	running: boolean;
	model?: string;
	modelRole?: string;
	error: unknown;
	onSteer: (input: SteerInput) => Promise<boolean>;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const draftKey = `steer:${threadId}:${subagentId}`;
	const [text, setText] = useKeptDraft(draftKey, "");
	const att = useAttachments({ threadId });
	const ref = useRef<HTMLTextAreaElement>(null);
	const escAt = useRef<number | null>(null);
	const ime = useImeComposition();
	const [sending, sendDraft] = useKeptSend(draftKey, ref, ime.isComposing);
	const [expanded, toggleExpanded] = useExpandedInput(ref, noop);
	useGrowingInput(ref, text, expanded);
	const message = text.trim();
	const missing = missingAttachments(att.items, "", []).names;
	// 上传未完成时不能发送（否则附件会被悄悄漏掉）；只有附件、没有文字时也能发送
	const canSend =
		controllable &&
		!sending &&
		!att.uploading &&
		missing.length === 0 &&
		(message !== "" || att.hasFiles);
	const send = () => {
		if (!canSend) return;
		// 从放大编辑层发出：发出后回到输入坞
		if (expanded) toggleExpanded(false);
		const sentKeys = att.items.map((i) => i.key);
		void sendDraft(async () => {
			const ok = await onSteer({
				message,
				images: att.contents,
				attachmentIds: att.attachmentIds,
				attachmentBytes: att.attachmentBytes,
			});
			// 发出的附件已绑定到消息，不删除上传；等回执期间新加的留着
			if (ok) att.detach(sentKeys);
			return ok;
		});
	};
	const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
		if (ime.shouldIgnoreKeyDown(e)) return;
		if (expanded && e.key === "Escape") {
			e.preventDefault();
			toggleExpanded(false);
			return;
		}
		// 子 agent 在跑或停着都只能引导：按「忙」的键位，发送类动作一律是引导，双击 Esc 停止
		const decision = composerKeyAction(
			e.nativeEvent,
			true,
			escAt.current,
			Date.now(),
		);
		escAt.current = decision.escAt;
		switch (decision.action) {
			case "none":
			case "newline":
			case "rewind":
				return;
			case "abort":
				if (!running || !controllable) return;
				e.preventDefault();
				onCancel();
				return;
			default:
				e.preventDefault();
				send();
		}
	};
	const input = (
		<textarea
			ref={ref}
			rows={1}
			data-draft-kept=""
			value={text}
			disabled={!controllable}
			aria-label={t("subagent.steer")}
			placeholder={t("subagent.steer")}
			className={`${composerInputClass(expanded)} disabled:cursor-not-allowed`}
			onChange={(e) => setText(e.target.value)}
			onKeyDown={onKeyDown}
			onPaste={(e) => {
				const files = [...e.clipboardData.files];
				if (files.length === 0) return;
				e.preventDefault();
				void att.addFiles(files);
			}}
			onCompositionStart={ime.onCompositionStart}
			onCompositionEnd={ime.onCompositionEnd}
			onBlur={ime.onBlur}
		/>
	);
	const keys = (
		<>
			{running && controllable && (
				<IconButton
					icon="stop"
					label={t("subagent.cancel")}
					onClick={onCancel}
				/>
			)}
			<SendKey label={t("common.send")} disabled={!canSend} onClick={send} />
		</>
	);
	const strip = (
		<AttachmentStrip
			items={att.items}
			onRemove={att.remove}
			onRetry={att.retry}
		/>
	);
	const problem = (error != null || missing.length > 0) && (
		<p role="alert" className="px-5 pb-2 text-err text-xs">
			{error != null
				? describeError(error, t)
				: t("attachments.missing", {
						names: missing.join(t("attachments.nameSep")),
					})}
		</p>
	);
	return (
		<div className="relative">
			{expanded ? (
				// 放大时输入坞被盖住：附件条与错误一起搬进编辑层
				<ExpandedEditor onCollapse={() => toggleExpanded(false)} footer={keys}>
					{strip}
					{input}
					{problem}
				</ExpandedEditor>
			) : (
				<>
					{strip}
					{input}
				</>
			)}
			<ComposerToolRow
				attach={
					controllable && (
						<AttachButton onFiles={(files) => void att.addFiles(files)} />
					)
				}
				expand={
					<IconButton
						icon="maximize"
						label={t("composerExpand.open")}
						disabled={!controllable}
						onClick={() => toggleExpanded(true)}
					/>
				}
				keys={keys}
			>
				{model && (
					<span
						data-testid="subagent-model"
						className="inline-flex h-[30px] min-w-0 max-w-36 shrink items-center gap-1.5 rounded-md px-2 text-fg text-xs sm:max-w-56"
						title={t("subagent.model", { model })}
					>
						<SubagentModel model={model} />
					</span>
				)}
				{modelRole && (
					<span
						className="min-w-0 truncate px-1 text-faint text-xs"
						title={t("subagent.modelRole")}
					>
						{modelRole}
					</span>
				)}
			</ComposerToolRow>
			{!expanded && problem}
			<ComposerFooter>{footer}</ComposerFooter>
		</div>
	);
}
