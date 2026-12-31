/**
 * Space 页（M9）：Space = 名称 + 目标 + 默认项目 + 一个协调聊天。
 * expanded：聊天列（`ThreadScreen variant="coordinator"`）+ 右列（进度图 → 笔记 → 定时 → 线程），与线程页右栏同一套开关、关闭钮与拖宽，
 *   开合和列宽记在 `uiStore.spaceSide*`，与线程页分开。
 * medium：页头下一条两项标签「聊天 | 线程」，「线程」标签里是进度图、笔记、定时与线程列表；聊天切走时保持挂载。
 * compact：同两个视图，页头右边的圆钮打开「线程」，那一页左上角返回对话。
 * 页头：项目、Space 名、可点开编辑的目标、菜单（编辑 / 归档 / 删除）；手机是同线程页的三件玻璃（`CompactHeader`），
 * 项目与目标在标题胶囊第二行，操作在标题菜单里。
 * 进度图在本 Space 线程的归档 / 交付 / 新建变化时重取（Space 没有实时推送，线程索引有）。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type CSSProperties,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useParams } from "react-router";
import { useProjects } from "../api/queries";
import {
	type Space,
	useDeleteSpace,
	useSpace,
	useSpaceProgress,
	useUpdateSpace,
} from "../api/space-queries";
import { isMissing, NotFoundPage } from "../components/layout/NotFoundPage";
import {
	NativePageHeader,
	useNativePage,
} from "../components/layout/PageHeader";
import {
	ChromeTail,
	useChromeSides,
} from "../components/layout/WindowControls";
import { RailPageHead } from "../components/rail/RailPageHead";
import {
	RailCollapse,
	RailToggle,
	TOGGLE_FLAT,
} from "../components/rail/RailToggle";
import "../components/rail/rail.css";
import { useReturnMotion } from "../components/rail/rail-motion";
import { useRailFocus } from "../components/rail/use-rail-focus";
import { SpaceDialog } from "../components/space/SpaceDialog";
import { SpaceNotes } from "../components/space/SpaceNotes";
import { SpaceProgress } from "../components/space/SpaceProgress";
import { SpaceSchedules } from "../components/space/SpaceSchedules";
import { SpaceThreads } from "../components/space/SpaceThreads";
import { badgeSeg, CompactHeader } from "../components/thread/CompactHeader";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import {
	COMPACT_HEADER_VEIL,
	HEADER_VEIL,
	ProjectSegment,
} from "../components/thread/ThreadHeader";
import { Badge, ProjectBadge, Sheet } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import {
	describeError,
	IconButton,
	Menu,
	type MenuItem,
	tabClass,
} from "../components/ui/primitives";
import { LoadError, QueryState, Skeleton } from "../components/ui/QueryState";
import { useBackGuard } from "../lib/back-guard";
import { confirmAction } from "../lib/confirm";
import { ConversationThreadContext } from "../lib/conversation-thread";
import { intentGeneration, useChatKey } from "../lib/intent";
import {
	NativeHeaderContext,
	useNativeHeaderAvailable,
} from "../lib/native-header";
import { useNerdMask } from "../lib/nerd-mask";
import { usePresence } from "../lib/presence";
import { focusKeys } from "../lib/roving";
import { useBreakpoint } from "../lib/viewport";
import { useIndex } from "../state/stores";
import { SIDE_MIN_WIDTH, uiStore, useUi } from "../state/ui";
import {
	DC_SHEET_RIGHT,
	PANEL_ANIM_MS,
	PANEL_W,
	PanelResizer,
	type ScreenHeaderLayout,
	TAB_ROW,
	ThreadScreen,
} from "./ThreadPage";

type SpaceTab = "chat" | "threads";

/** 本 Space 线程的「进度签名」：归档、交付、增减时变化，用来让进度图重取。 */
function useProgressRefresh(spaceId: string) {
	const qc = useQueryClient();
	const sig = useIndex((s) => {
		let parts: string[] | null = null;
		for (const t of Object.values(s.threads)) {
			if (t.spaceId !== spaceId) continue;
			if (!parts) parts = [];
			parts.push(`${t.id}:${t.archivedAt ?? 0}:${t.shippedAt ?? 0}`);
		}
		return parts ? parts.sort().join(",") : "";
	});
	const seen = useRef<string | null>(null);
	useEffect(() => {
		// 首次只记下签名（查询自己会拉）；之后签名变化才重取
		if (seen.current !== null && seen.current !== sig)
			void qc.invalidateQueries({ queryKey: ["spaces", "progress", spaceId] });
		seen.current = sig;
	}, [sig, spaceId, qc]);
}

function SpaceTabs({
	tab,
	onTab,
}: {
	tab: SpaceTab;
	onTab: (tab: SpaceTab) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="tablist"
			onKeyDown={focusKeys}
			aria-label={t("space.tabs")}
			data-testid="space-tabs"
			className="flex items-center gap-1"
		>
			{(["chat", "threads"] as const).map((k) => (
				<button
					key={k}
					type="button"
					role="tab"
					aria-selected={tab === k}
					data-space-tab={k}
					className={`${tabClass(tab === k)} ${tab === k ? "bg-hover ring-1 ring-border" : ""}`}
					onClick={() => onTab(k)}
				>
					<Icon name={k === "chat" ? "chats" : "list"} size={14} aria-hidden />
					{t(`space.tab.${k}`)}
				</button>
			))}
		</div>
	);
}

function SpaceHeader({
	space,
	layout,
	view,
	sideOpen,
	onEdit,
}: {
	space: Space;
	layout: ScreenHeaderLayout;
	/** 宽屏右列的开合；不给就没有开关（右列此时是标签） */
	sideOpen?: boolean;
	/** 手机：页头右边的圆钮打开「线程」那一页；宽屏不给 */
	view?: { onThreads: () => void };
	onEdit: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const projects = useProjects();
	const update = useUpdateSpace(space.id);
	const del = useDeleteSpace();
	const project = space.projectId
		? projects.data?.projects?.find((p) => p.id === space.projectId)
		: undefined;
	const error = update.error ?? del.error;
	const nativeOn = useNativeHeaderAvailable();
	const spaceMask = useNerdMask(space.icon, nativeOn);
	const projectMask = useNerdMask(project?.icon, nativeOn);
	const goal = space.goal || t("space.goalEmpty");
	const editItem: MenuItem = {
		key: "edit",
		icon: "edit",
		label: t("space.edit"),
		onSelect: onEdit,
	};
	// 协调对话的通知档位：立即生效，只有主人能改
	const notifyItem: MenuItem = {
		key: "notify",
		icon: "bell",
		label: t("space.notify.title"),
		hint: t(`space.notify.${space.notifyLevel}`),
		note: t("space.notify.note"),
		children: (["all", "important", "off"] as const).map((level) => ({
			key: level,
			label: t(`space.notify.${level}`),
			checked: space.notifyLevel === level,
			onSelect: () => update.mutate({ notifyLevel: level }),
		})),
	};
	// 协调者派出去的线程要不要换人查：同上，只有主人能改
	const reviewItem: MenuItem = {
		key: "review",
		icon: "checkSquare",
		label: t("space.review.title"),
		hint: t(`space.review.${space.reviewMode}`),
		children: (["auto", "all", "off"] as const).map((mode) => ({
			key: mode,
			label: t(`space.review.${mode}`),
			checked: space.reviewMode === mode,
			onSelect: () => update.mutate({ reviewMode: mode }),
		})),
	};
	const archiveItem: MenuItem = {
		key: "archive",
		icon: "archive",
		label: space.archivedAt ? t("space.unarchive") : t("space.archive"),
		onSelect: () => update.mutate({ archived: !space.archivedAt }),
	};
	const deleteItem: MenuItem = {
		key: "delete",
		icon: "trash",
		danger: true,
		label: t("space.delete"),
		onSelect: async () => {
			const generation = intentGeneration();
			if (
				!(await confirmAction({
					title: t("space.deleteConfirm", { name: space.name }),
					body: t("space.deleteConfirmBody"),
					action: t("common.delete"),
					danger: true,
				}))
			)
				return;
			void del.mutateAsync(space.id).then(
				() => {
					if (generation === intentGeneration()) navigate("/");
				},
				() => undefined,
			);
		},
	};
	if (view) {
		const threads = {
			icon: "list",
			label: t("space.tab.threads"),
			onSelect: view.onThreads,
		} as const;
		return (
			<CompactHeader
				id={space.id}
				testId="space-header"
				titleTestId="space-title"
				veil={layout.veil}
				safeTop={layout.safeTop}
				title={space.name}
				glyph={<ProjectBadge name={space.name} icon={space.icon} size={16} />}
				meta={[
					...(space.archivedAt
						? [
								<span key="archived" className="inline-flex shrink-0">
									{t("space.archived")}
								</span>,
							]
						: []),
					...(project
						? [
								<span
									key="project"
									className="inline-flex min-w-0 shrink-0 items-center gap-1"
								>
									<ProjectBadge
										name={project.name}
										icon={project.icon}
										size={13}
									/>
									<span className="max-w-24 truncate">{project.name}</span>
								</span>,
							]
						: []),
					<span key="goal" className="inline-flex min-w-0 items-center gap-1">
						<span className="truncate">{goal}</span>
					</span>,
				]}
				error={error ? describeError(error, t) : undefined}
				// 宫格一格只放得下短词，说的是哪个 Space 就在胶囊上
				quick={[
					{ ...editItem, label: t("common.edit") },
					{ key: "view", ...threads },
					{
						...archiveItem,
						label: space.archivedAt
							? t("thread.unarchive")
							: t("thread.archive"),
					},
				]}
				status={[
					{
						key: "goal",
						icon: "target",
						label: t("space.goal"),
						sub: goal,
						native: { sub: { text: goal } },
						onSelect: onEdit,
					},
				]}
				groups={[[notifyItem, reviewItem], [deleteItem]]}
				native={({ dark }) => ({
					icon: badgeSeg(space, spaceMask, dark).icon,
					meta: [
						...(space.archivedAt ? [{ text: t("space.archived") }] : []),
						...(project ? [badgeSeg(project, projectMask, dark)] : []),
						{ text: goal },
					],
				})}
				tools={[
					{
						id: "threads",
						...threads,
						attrs: { "data-space-tab": "threads" },
					},
				]}
			/>
		);
	}
	return (
		<CoordinatorHeader
			layout={layout}
			title={
				<>
					{project && <ProjectSegment project={project} />}
					<ProjectBadge name={space.name} icon={space.icon} />
					<h1 className="min-w-0 shrink truncate font-semibold text-sm tracking-tight">
						{space.name}
					</h1>
					{space.archivedAt && <Badge>{t("space.archived")}</Badge>}
					<button
						type="button"
						data-testid="space-goal"
						onClick={onEdit}
						title={goal}
						className="hidden min-w-0 shrink-[999] truncate rounded-md px-1.5 py-0.5 text-left text-muted text-xs hover:bg-hover hover:text-fg @lg/header:inline"
					>
						{goal}
					</button>
				</>
			}
			actions={
				<>
					{error ? (
						<span className="max-w-40 truncate text-err text-xs">
							{describeError(error, t)}
						</span>
					) : null}
					<Menu
						items={[editItem, notifyItem, reviewItem, archiveItem, deleteItem]}
						trigger={(p) => (
							<IconButton icon="more" label={t("space.menu")} {...p} />
						)}
					/>
					{/* 开着时收起按钮在栏的右上角，这里不放第二个 */}
					{sideOpen === false && (
						<RailToggle
							open={false}
							waiting={0}
							onToggle={() => uiStore.getState().setSpaceSide(true)}
							className={TOGGLE_FLAT}
							size={16}
						/>
					)}
				</>
			}
		/>
	);
}

/** 右列 / 「线程」标签：进度图、笔记、定时、线程。 */
function SpaceSide({ space }: { space: Space }): ReactNode {
	const { t } = useTranslation();
	const progress = useSpaceProgress(space.id);
	return (
		<div className="flex flex-col gap-5">
			<section className="flex flex-col gap-2">
				<h3 className="font-semibold text-muted text-xs">
					{t("space.progress.title")}
				</h3>
				<QueryState
					query={progress}
					skeleton={<Skeleton variant="block" height={96} />}
				>
					{(data) => <SpaceProgress days={data.days} />}
				</QueryState>
			</section>
			<SpaceNotes key={space.id} spaceId={space.id} />
			{/* 换 Space 时重建：填到一半的新定时、打开的线程选择器不带到另一个 Space */}
			<SpaceSchedules key={`schedules:${space.id}`} space={space} />
			<SpaceThreads key={`threads:${space.id}`} spaceId={space.id} />
		</div>
	);
}

export function SpacePage(): ReactNode {
	const { spaceId = "" } = useParams();
	/** 打开编辑那一刻的 Space：保存只写回它，不随地址变化 */
	const [editing, setEditing] = useState<Space | null>(null);
	return (
		<>
			<SpaceView spaceId={spaceId} onEdit={setEditing} />
			{editing && (
				<SpaceDialog
					key={editing.id}
					space={editing}
					away={editing.id !== spaceId}
					onClose={() => setEditing(null)}
				/>
			)}
		</>
	);
}

function SpaceView({
	spaceId,
	onEdit,
}: {
	spaceId: string;
	onEdit: (space: Space) => void;
}): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const expanded = bp === "expanded";
	const compact = bp === "compact";
	const chromeRight = useChromeSides().right !== null;
	const sideOpen = useUi((x) => x.spaceSideOpen);
	const sideWidth = useUi((x) => x.spaceSideWidth);
	const side = usePresence(expanded && sideOpen, PANEL_ANIM_MS);
	const space = useSpace(spaceId);
	const [tab, setTab] = useState<SpaceTab>("chat");
	const chatKey = useChatKey();
	const native = useNativePage();
	const chatRef = useRef<HTMLDivElement>(null);
	const sideRef = useRef<HTMLElement>(null);
	useRailFocus(expanded ? sideOpen : tab !== "chat", chatRef, sideRef);
	// 手机上「线程」是盖住对话的一页：返回手势先回到对话
	useBackGuard(compact && tab !== "chat", () => setTab("chat"));
	const returning = useReturnMotion(tab !== "chat", compact, spaceId);
	useProgressRefresh(spaceId);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换 Space 时回到聊天标签
	useLayoutEffect(() => setTab("chat"), [spaceId]);
	useLayoutEffect(() => {
		if (chatKey) setTab("chat");
	}, [chatKey]);
	// 「线程」一侧首次露出后保持挂载，收起只用 hidden：换布局时里面写到一半的内容不丢
	const [sideMounted, setSideMounted] = useState(false);
	if (!sideMounted && (expanded ? sideOpen : tab !== "chat"))
		setSideMounted(true);
	const s = space.data;
	const header = useMemo(
		() =>
			s
				? (layout: ScreenHeaderLayout) => (
						<SpaceHeader
							space={s}
							layout={layout}
							view={
								compact ? { onThreads: () => setTab("threads") } : undefined
							}
							sideOpen={expanded ? sideOpen : undefined}
							onEdit={() => onEdit(s)}
						/>
					)
				: undefined,
		[s, onEdit, compact, expanded, sideOpen],
	);
	if (!s || !header) {
		if (space.isPending)
			return (
				<Sheet
					inset={expanded}
					className="h-full min-w-0 flex-1 px-4 pt-[72px]"
				>
					<div className="mx-auto w-full max-w-[var(--conv-max-w)]">
						<Skeleton variant="rows" count={5} />
					</div>
				</Sheet>
			);
		if (isMissing(space.error)) return <NotFoundPage kind="space" />;
		return (
			<Sheet
				inset={expanded}
				className="flex h-full min-w-0 flex-1 items-center justify-center p-6"
			>
				<LoadError query={space} />
			</Sheet>
		);
	}
	const tabs = <SpaceTabs tab={tab} onTab={setTab} />;
	const away = !expanded && tab !== "chat";
	const sideShown = expanded ? side.mounted : away;
	// 宽屏并排与窄屏标签共用一棵树：旋转屏幕、调整窗口宽度时，输入框（光标、上传中的附件）与写到一半的回答不重建
	return (
		<div
			data-testid="space-page"
			className={`relative flex h-full min-w-0 flex-1 ${expanded ? "@container" : ""}`}
		>
			{/*
			 * 切到「线程」时聊天不用 display:none（会让 react-virtual 把在屏行测成 0、回来时阅读位置漂移，
			 * 见 ThreadPage 的转录面板）：叠在原处、仍参与布局，但透明且 inert（M9 审查 V1）。
			 */}
			<div
				ref={chatRef}
				data-testid="space-chat"
				inert={away}
				className={`flex h-full min-w-0 flex-1 ${away ? "pointer-events-none absolute inset-0 opacity-0" : `relative ${returning}`}`}
			>
				<NativeHeaderContext.Provider value={!away}>
					<ConversationThreadContext.Provider value={s.threadId}>
						<ThreadScreen
							threadId={s.threadId}
							variant="coordinator"
							space={s}
							header={header}
							headerVeil={compact ? COMPACT_HEADER_VEIL : undefined}
							subheader={bp === "medium" ? tabs : undefined}
							edgeRight={expanded ? !sideOpen : undefined}
							hidden={away}
						/>
					</ConversationThreadContext.Provider>
				</NativeHeaderContext.Provider>
			</div>
			{(sideShown || sideMounted) && (
				<aside
					ref={sideRef}
					data-testid={expanded ? "space-side" : undefined}
					aria-label={expanded ? t("nav.infoPanel") : undefined}
					hidden={!sideShown}
					inert={expanded && !sideOpen}
					// 与线程页的面板列同一套开合与列宽；收起后只是 hidden，写到一半的内容不丢
					className={`h-full min-w-0 ${
						!expanded
							? "flex-1"
							: `relative shrink-0 transition-[width,margin-left] duration-[260ms] ease-out motion-reduce:transition-none [&.is-resizing]:transition-none ${side.shown ? "ml-2 w-[var(--pw-eff)]" : "ml-0 w-0"}`
					}`}
					style={
						expanded
							? ({
									"--pw": `${sideWidth}px`,
									"--pw-eff": PANEL_W,
								} as CSSProperties)
							: undefined
					}
				>
					{expanded && side.shown && (
						<PanelResizer
							width={sideWidth}
							min={SIDE_MIN_WIDTH}
							onWidth={uiStore.getState().setSpaceSideWidth}
						/>
					)}
					<Sheet
						inset={expanded}
						className={`flex h-full min-w-0 flex-col ${
							expanded
								? `w-[var(--pw-eff)] transition-opacity duration-[260ms] ease-out ${side.shown ? "opacity-100" : "opacity-0"} ${DC_SHEET_RIGHT}`
								: compact && !native
									? "rail-page-in"
									: ""
						}`}
					>
						{expanded && (
							<div
								data-window-drag={chromeRight ? "" : undefined}
								className="flex h-12 shrink-0 items-center gap-1 pr-2 pl-4"
							>
								<h2 className="min-w-0 flex-1 truncate font-semibold text-sm">
									{t("nav.infoPanel")}
								</h2>
								<RailCollapse
									onClose={() => uiStore.getState().setSpaceSide(false)}
								/>
								<ChromeTail />
							</div>
						)}
						{/* 只在露着时挂：它在时会撤掉外壳的顶部安全区，聊天那一页自己也在管 */}
						{compact &&
							(native ? (
								away && (
									<NativePageHeader
										flow
										nav={{
											id: `${s.id}:side`,
											title: s.name,
											glyph: (
												<ProjectBadge name={s.name} icon={s.icon} size={14} />
											),
											back: () => setTab("chat"),
										}}
									/>
								)
							) : (
								<RailPageHead onBack={() => setTab("chat")}>
									<ProjectBadge name={s.name} icon={s.icon} />
									<h2 className="min-w-0 truncate font-semibold text-[15px]">
										{s.name}
									</h2>
								</RailPageHead>
							))}
						{bp === "medium" && (
							<div className="relative z-10 shrink-0">
								{header({
									sidebarToggle: true,
									veil: HEADER_VEIL + TAB_ROW,
								})}
								<div className="veil-host relative flex h-10 items-center px-2 sm:px-3">
									{tabs}
								</div>
							</div>
						)}
						<div
							data-testid={expanded ? undefined : "space-side"}
							className={`min-h-0 flex-1 overflow-y-auto ${expanded ? "px-4 pt-1 pb-4" : "px-3 pt-2 pb-safe sm:px-5"}`}
						>
							<div className={expanded ? undefined : "mx-auto max-w-2xl pb-6"}>
								<SpaceSide space={s} />
							</div>
						</div>
					</Sheet>
				</aside>
			)}
		</div>
	);
}
