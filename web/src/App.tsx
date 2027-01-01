import { lazy, type ReactNode, Suspense } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { AppShell, HostIntents } from "./components/layout/AppShell";
import { WindowControls } from "./components/layout/WindowControls";
import { ShareSheetFallback } from "./components/share-sheet/ShareSheetFallback";
import { PasteConfirmHost } from "./components/terminal/PasteConfirm";
import { AnnotatorHost } from "./components/ui/AnnotatorHost";
import { ConfirmHost } from "./components/ui/ConfirmHost";
import { ContextMenuHost } from "./components/ui/ContextMenu";
import { PictureViewerHost } from "./components/ui/PictureViewerHost";
import { botPath, PRIMARY_BOT_ID } from "./lib/bots";
import { quickHost } from "./lib/quick-host";
import { movedRowPath } from "./lib/settings-index";
import { AssistantComputerPage } from "./pages/AssistantComputerPage";
import { HomePage } from "./pages/HomePage";
import { IntakePage } from "./pages/IntakePage";
import { LEGACY_SECTIONS, SETTINGS_SECTIONS } from "./pages/settings/registry";
import {
	loadAnalysisPage,
	loadArtifactOpenPage,
	loadArtifactPage,
	loadArtifactsPage,
	loadAssistantPage,
	loadAuthPages,
	loadAutomationsPage,
	loadBoxesPage,
	loadBoxPage,
	loadBranchesPage,
	loadCommitsPage,
	loadFilesPage,
	loadInboxPage,
	loadProjectCreatePage,
	loadProjectHomePage,
	loadProjectSettingsPage,
	loadProjectsOverviewPage,
	loadProjectThreadsPage,
	loadProvidersOverviewPage,
	loadQuickPage,
	loadRoomPage,
	loadSettingsPage,
	loadSharePage,
	loadSpacePage,
	loadStatsPage,
	loadSubagentPage,
	loadTagsPage,
	loadThreadPage,
	loadWorkItemPage,
	preloadThreadPage,
} from "./routes/preload";

export { preloadThreadPage };

const ThreadPage = lazy(() =>
	loadThreadPage().then((m) => ({ default: m.ThreadPage })),
);
// 子 agent 整页（侧栏的子 agent 行打开）
const SubagentPage = lazy(() =>
	loadSubagentPage().then((m) => ({ default: m.SubagentPage })),
);

// Space 页与助手页（M9）：协调对话不常开，按需加载
const SpacePage = lazy(() =>
	loadSpacePage().then((m) => ({ default: m.SpacePage })),
);
const AssistantPage = lazy(() =>
	loadAssistantPage().then((m) => ({ default: m.AssistantPage })),
);
// 助手的电脑（M19）：状态、文件与桌面
// 群聊房间（M46）：多个 Bot 与主人当面讨论
const RoomPage = lazy(() =>
	loadRoomPage().then((m) => ({ default: m.RoomPage })),
);
// 事项（M49）：`/items/:n` 解析所属 Bot，跳到它的主线打开事项对话框
const WorkItemPage = lazy(() =>
	loadWorkItemPage().then((m) => ({ default: m.WorkItemPage })),
);

// 项目分区（M9.6 / M24）：总览、新建、项目主页、线程子页与项目设置
const ProjectsOverviewPage = lazy(() =>
	loadProjectsOverviewPage().then((m) => ({
		default: m.ProjectsOverviewPage,
	})),
);
const ProjectCreatePage = lazy(() =>
	loadProjectCreatePage().then((m) => ({ default: m.ProjectCreatePage })),
);
const ProjectHomePage = lazy(() =>
	loadProjectHomePage().then((m) => ({ default: m.ProjectHomePage })),
);
const ProjectThreadsPage = lazy(() =>
	loadProjectThreadsPage().then((m) => ({ default: m.ProjectThreadsPage })),
);
// 仓库子页（M24 阶段 ②）：提交、分支、标签、文件
const CommitsPage = lazy(() =>
	loadCommitsPage().then((m) => ({ default: m.CommitsPage })),
);
const BranchesPage = lazy(() =>
	loadBranchesPage().then((m) => ({ default: m.BranchesPage })),
);
const TagsPage = lazy(() =>
	loadTagsPage().then((m) => ({ default: m.TagsPage })),
);
const AnalysisPage = lazy(() =>
	loadAnalysisPage().then((m) => ({ default: m.AnalysisPage })),
);
const FilesPage = lazy(() =>
	loadFilesPage().then((m) => ({ default: m.FilesPage })),
);
const ProjectSettingsPage = lazy(() =>
	loadProjectSettingsPage().then((m) => ({ default: m.ProjectSettingsPage })),
);

// 统计页（M10）：全宽数据页，图表与表格都在这一个分块里
const StatsPage = lazy(() =>
	loadStatsPage().then((m) => ({ default: m.StatsPage })),
);

// 收件箱：跨线程的「需要你」总览（数据取实时索引）
const InboxPage = lazy(() =>
	loadInboxPage().then((m) => ({ default: m.InboxPage })),
);

// Artifacts（M14）：整页查看器
const ArtifactPage = lazy(() =>
	loadArtifactPage().then((m) => ({ default: m.ArtifactPage })),
);
// Artifacts（M14）：总览页与最近删除
const ArtifactsPage = lazy(() =>
	loadArtifactsPage().then((m) => ({ default: m.ArtifactsPage })),
);
// Artifacts（M14）：私有发布页的登录中转（换授权后跳回发布页）
const ArtifactOpenPage = lazy(() =>
	loadArtifactOpenPage().then((m) => ({ default: m.ArtifactOpenPage })),
);
const AutomationsPage = lazy(() =>
	loadAutomationsPage().then((m) => ({ default: m.AutomationsPage })),
);
// Boxes（M23）：总览页与单台 box
const BoxesPage = lazy(() =>
	loadBoxesPage().then((m) => ({ default: m.BoxesPage })),
);
const BoxPage = lazy(() => loadBoxPage().then((m) => ({ default: m.BoxPage })));
// Provider 总览：节点状态、Orb 计数、内存/存储/CPU 监控面板
const ProvidersOverviewPage = lazy(() =>
	loadProvidersOverviewPage().then((m) => ({
		default: m.ProvidersOverviewPage,
	})),
);

// 不常用的页面（认证、设置、匿名分享页）按需加载
const SetupPage = lazy(() =>
	loadAuthPages().then((m) => ({ default: m.SetupPage })),
);
const LoginPage = lazy(() =>
	loadAuthPages().then((m) => ({ default: m.LoginPage })),
);
const PairPage = lazy(() =>
	loadAuthPages().then((m) => ({ default: m.PairPage })),
);
const SettingsPage = lazy(() =>
	loadSettingsPage().then((m) => ({ default: m.SettingsPage })),
);
const SharePage = lazy(() =>
	loadSharePage().then((m) => ({ default: m.SharePage })),
);

// 桌面快速提问小窗（bridge 19）：只在小窗里加载，主路由表里没有 /quick（浏览器里访问照旧落到首页）
const QuickApp = lazy(() =>
	loadQuickPage().then((m) => ({ default: m.QuickApp })),
);

/**
 * 旧设置地址 → 新位置，保留查询串（GitHub OAuth 回调带 `?connected=` / `?error=`）。带锚点时直接到那一行现在的地方：
 * 原来同一页的行可能分到了不同分区。
 */
function LegacySettings({ to }: { to: string }): ReactNode {
	const { pathname, search, hash } = useLocation();
	const target = new URL(`/settings/${to}`, "http://x");
	for (const [key, value] of new URLSearchParams(search))
		target.searchParams.append(key, value);
	return (
		<Navigate
			to={
				movedRowPath({ pathname, search, hash }) ??
				`${target.pathname}${target.search}${hash || target.hash}`
			}
			replace
		/>
	);
}

function MovedAutomations(): ReactNode {
	const { search, hash } = useLocation();
	return <Navigate to={{ pathname: "/automations", search, hash }} replace />;
}

/** 全部路由；窗口按钮的用例（App.chrome.test.tsx）从这里枚举页面，新增页面自动纳入。 */
export const APP_ROUTES: ReactNode = (
	<>
		<Route path="/setup" element={<SetupPage />} />
		<Route path="/login" element={<LoginPage />} />
		<Route path="/pair" element={<PairPage />} />
		{/* 匿名只读分享页：在 AppShell（鉴权守卫、私有 realtime）之外 */}
		<Route path="/s/:slug" element={<SharePage />} />
		<Route element={<AppShell />}>
			<Route index element={<HomePage />} />
			{/* PWA 分享目标的中转页（M52）：取回 Service Worker 存下的分享，交给落点选择页 */}
			<Route path="intake" element={<IntakePage />} />
			<Route path="t/:threadId" element={<ThreadPage />} />
			<Route path="t/:threadId/agent/:subagentId" element={<SubagentPage />} />
			<Route path="space/:spaceId" element={<SpacePage />} />
			{/* 多 Bot（M44）：`/assistant` 落到主 Bot；`/assistant/b/<botId>` 是该 Bot 的主线 */}
			<Route
				path="assistant"
				element={<Navigate to={botPath(PRIMARY_BOT_ID)} replace />}
			/>
			<Route path="assistant/b/:botId" element={<AssistantPage />} />
			{/* Bot 线程（botOnly）的线程页：属于助手分区，侧栏停在派出它的 Bot 的「它派出的」 */}
			<Route path="assistant/b/:botId/t/:threadId" element={<ThreadPage />} />
			<Route
				path="assistant/b/:botId/t/:threadId/agent/:subagentId"
				element={<SubagentPage />}
			/>
			<Route
				path="assistant/b/:botId/computer"
				element={<AssistantComputerPage />}
			/>
			<Route path="assistant/computer" element={<AssistantComputerPage />} />
			{/* 群聊房间（M46）：属于助手分区，不属于任何一个 Bot */}
			<Route
				path="assistant/rooms"
				element={<Navigate to={botPath(PRIMARY_BOT_ID)} replace />}
			/>
			<Route path="assistant/rooms/:roomId" element={<RoomPage />} />
			<Route path="assistant/:threadId" element={<AssistantPage />} />
			<Route path="projects" element={<ProjectsOverviewPage />} />
			<Route path="projects/new" element={<ProjectCreatePage />} />
			<Route path="projects/:projectId" element={<ProjectHomePage />} />
			<Route
				path="projects/:projectId/threads"
				element={<ProjectThreadsPage />}
			/>
			<Route path="projects/:projectId/commits" element={<CommitsPage />} />
			<Route
				path="projects/:projectId/commits/:sha"
				element={<CommitsPage />}
			/>
			<Route path="projects/:projectId/branches" element={<BranchesPage />} />
			<Route path="projects/:projectId/tags" element={<TagsPage />} />
			<Route path="projects/:projectId/analysis" element={<AnalysisPage />} />
			<Route path="projects/:projectId/files/*" element={<FilesPage />} />
			<Route
				path="projects/:projectId/settings"
				element={<ProjectSettingsPage />}
			/>
			<Route
				path="projects/:projectId/settings/:tab"
				element={<ProjectSettingsPage />}
			/>
			<Route path="stats" element={<Navigate to="/stats/usage" replace />} />
			<Route path="stats/:tab" element={<StatsPage />} />
			<Route path="inbox" element={<InboxPage />} />
			<Route path="items/:n" element={<WorkItemPage />} />
			<Route path="artifacts" element={<ArtifactsPage />} />
			<Route path="artifacts/trash" element={<ArtifactsPage trash />} />
			<Route path="artifacts/:artifactId" element={<ArtifactPage />} />
			<Route path="artifacts/open/:slug" element={<ArtifactOpenPage />} />
			<Route path="automations" element={<AutomationsPage />} />
			<Route path="boxes" element={<BoxesPage />} />
			<Route path="boxes/:boxId" element={<BoxPage />} />
			<Route path="providers" element={<ProvidersOverviewPage />} />
			{/* 项目管理搬到了项目分区（M9.6） */}
			<Route
				path="settings/projects"
				element={<Navigate to="/projects" replace />}
			/>
			<Route path="settings" element={<SettingsPage />} />
			{SETTINGS_SECTIONS.map((s) => (
				<Route
					key={s}
					path={`settings/${s}`}
					element={<SettingsPage section={s} />}
				/>
			))}
			{/* 设置 → Bot → 导入（M47）：静态段优先于 `:botId` */}
			<Route
				path="settings/bots/import"
				element={<SettingsPage section="bots" />}
			/>
			{/* 设置 → Bot → 通用设置（对所有 Bot 生效） */}
			<Route
				path="settings/bots/defaults"
				element={<SettingsPage section="bots" />}
			/>
			{/* 设置 → Bot 里某个 Bot 的详情（M44） */}
			<Route
				path="settings/bots/:botId"
				element={<SettingsPage section="bots" />}
			/>
			{/* 通知与书签里仍是这个地址；参数（`?schedule=`）和锚点照带 */}
			<Route path="settings/automations" element={<MovedAutomations />} />
			{/* 重排前的分区地址（推送、文档、书签里的旧链接） */}
			{Object.entries(LEGACY_SECTIONS).map(([from, to]) => (
				<Route
					key={from}
					path={`settings/${from}`}
					element={<LegacySettings to={to} />}
				/>
			))}
		</Route>
		<Route path="*" element={<Navigate to="/" replace />} />
	</>
);

/** 外层由 main.tsx 提供 BrowserRouter、离开确认（LeaveGuard）与 QueryClient。渲染异常由顶层错误边界接住，不整页白屏。 */
export function App(): ReactNode {
	if (quickHost)
		return (
			<Suspense fallback={null}>
				<QuickApp />
			</Suspense>
		);
	return (
		<>
			<ErrorBoundary>
				<HostIntents>
					<Routes>{APP_ROUTES}</Routes>
				</HostIntents>
				<ContextMenuHost />
				<AnnotatorHost />
				<PictureViewerHost />
				<ConfirmHost />
				<PasteConfirmHost />
				<ShareSheetFallback />
			</ErrorBoundary>
			{/* 窗口按钮在错误边界之外：页面整个出错时仍能移动、关闭窗口 */}
			<WindowControls />
		</>
	);
}
