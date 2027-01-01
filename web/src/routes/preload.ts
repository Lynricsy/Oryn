/**
 * 路由分块的集中动态加载与预取表：
 * - `App.tsx` 的 `lazy()` 复用这些加载函数；
 * - `main.tsx` 在冷启动 `boot()` 顶部按当前 `location.pathname` 提前触发，与 `squircle` / `i18n` / `/api/v1/me` 并行下载，
 *   消除直接打开 `/t/:id` 等懒加载路由时的 300–450ms 二次串行瀑布；
 * - 侧栏、底栏与首页在悬停 / 聚焦 / 开始输入时提前预热目标页面分块，点击即开。
 */
import type ComputerLayer from "../components/assistant/ComputerLayer";

const loaded = new Set<string>();
function once<T>(key: string, loader: () => Promise<T>): () => Promise<T> {
	return () => {
		loaded.add(key);
		return loader();
	};
}

export const loadThreadPage = () => import("../pages/ThreadPage");
export const loadSubagentPage = () => import("../pages/SubagentPage");
export const loadSpacePage = () => import("../pages/SpacePage");
const importComputer = () => import("../components/assistant/ComputerLayer");
let early: Promise<{ default: typeof ComputerLayer }> | undefined;
/**
 * 电脑那一层；有提前下的就接着用。脚本没下成（浏览器报 TypeError）再下一次；样式没下成不能再下：
 * Vite 把失败过的样式也当作处理过，再来一次会画出没有样式的界面，所以把错误交出去，由错误边界请主人重新加载。
 */
export const loadComputerLayer = () =>
	early?.catch((error) => {
		if (error instanceof TypeError) return importComputer();
		throw error;
	}) ?? importComputer();
/**
 * 点「去电脑上操作」进来的（`lib/bots` 的 `botAskPath`）一定要用电脑那一层：和页面一起下，不等页面画出来才开始。
 * 只在已经往那里去时才下，没下成不影响进页面。
 */
export const loadAssistantPage = () => {
	const page = import("../pages/AssistantPage");
	const to = new URLSearchParams(window.location.search);
	if (!early && to.has("computer") && to.has("ask")) {
		early = importComputer();
		early.catch(() => {});
	}
	return page;
};
export const loadRoomPage = () => import("../pages/RoomPage");
export const loadProjectsOverviewPage = () =>
	import("../pages/projects/ProjectsOverviewPage");
export const loadProjectCreatePage = () =>
	import("../pages/projects/ProjectCreatePage");
export const loadProjectHomePage = () =>
	import("../pages/projects/ProjectHomePage");
export const loadProjectThreadsPage = () =>
	import("../pages/projects/ProjectThreadsPage");
export const loadCommitsPage = () =>
	import("../pages/projects/repo/CommitsPage");
export const loadBranchesPage = () =>
	import("../pages/projects/repo/BranchesPage");
export const loadTagsPage = () => import("../pages/projects/repo/TagsPage");
export const loadAnalysisPage = () =>
	import("../pages/projects/repo/AnalysisPage");
export const loadFilesPage = () => import("../pages/projects/repo/FilesPage");
export const loadProjectSettingsPage = () =>
	import("../pages/projects/settings/ProjectSettingsPage");
export const loadStatsPage = () => import("../pages/StatsPage");
export const loadInboxPage = () => import("../pages/InboxPage");
export const loadWorkItemPage = () => import("../pages/WorkItemPage");
export const loadArtifactPage = () => import("../pages/ArtifactPage");
export const loadArtifactsPage = () => import("../pages/ArtifactsPage");
export const loadArtifactOpenPage = () => import("../pages/ArtifactOpenPage");
export const loadAutomationsPage = () => import("../pages/AutomationsPage");
export const loadBoxesPage = () => import("../pages/BoxesPage");
export const loadBoxPage = () => import("../pages/BoxPage");
export const loadProvidersOverviewPage = () =>
	import("../pages/ProvidersOverviewPage");
export const loadAuthPages = () => import("../pages/AuthPages");
export const loadSettingsPage = () => import("../pages/SettingsPage");
export const loadSharePage = () => import("../pages/SharePage");
export const loadQuickPage = () => import("../pages/QuickPage");

function fire(key: string, loader: () => Promise<unknown>): void {
	if (loaded.has(key)) return;
	void once(key, loader)().catch(() => {
		loaded.delete(key);
	});
}

export function preloadThreadPage(): void {
	fire("thread", loadThreadPage);
}

export function preloadSubagentPage(): void {
	fire("subagent", loadSubagentPage);
}

/** 按路径前缀预取对应的懒加载页面分块（幂等，已加载则无操作）。 */
export function preloadRouteForPath(pathname: string): void {
	if (pathname === "/" || pathname === "") return;
	if (pathname === "/quick") fire("quick", loadQuickPage);
	else if (/^(?:\/assistant\/b\/[^/]+)?\/t\/[^/]+\/agent\//.test(pathname))
		fire("subagent", loadSubagentPage);
	else if (
		pathname.startsWith("/t/") ||
		/^\/assistant\/b\/[^/]+\/t\//.test(pathname)
	)
		fire("thread", loadThreadPage);
	else if (pathname.startsWith("/space/")) fire("space", loadSpacePage);
	else if (pathname.startsWith("/assistant/rooms/")) fire("room", loadRoomPage);
	else if (pathname.startsWith("/assistant"))
		fire("assistant", loadAssistantPage);
	else if (pathname === "/projects" || pathname === "/projects/")
		fire("projects-overview", loadProjectsOverviewPage);
	else if (pathname === "/projects/new")
		fire("project-create", loadProjectCreatePage);
	else if (/^\/projects\/[^/]+\/threads(?:\/|$)/.test(pathname))
		fire("project-threads", loadProjectThreadsPage);
	else if (/^\/projects\/[^/]+\/commits(?:\/|$)/.test(pathname))
		fire("project-commits", loadCommitsPage);
	else if (/^\/projects\/[^/]+\/branches(?:\/|$)/.test(pathname))
		fire("project-branches", loadBranchesPage);
	else if (/^\/projects\/[^/]+\/tags(?:\/|$)/.test(pathname))
		fire("project-tags", loadTagsPage);
	else if (/^\/projects\/[^/]+\/analysis(?:\/|$)/.test(pathname))
		fire("project-analysis", loadAnalysisPage);
	else if (/^\/projects\/[^/]+\/files(?:\/|$)/.test(pathname))
		fire("project-files", loadFilesPage);
	else if (/^\/projects\/[^/]+\/settings(?:\/|$)/.test(pathname))
		fire("project-settings", loadProjectSettingsPage);
	else if (pathname.startsWith("/projects/"))
		fire("project-home", loadProjectHomePage);
	else if (pathname.startsWith("/stats")) fire("stats", loadStatsPage);
	else if (pathname.startsWith("/inbox")) fire("inbox", loadInboxPage);
	else if (pathname.startsWith("/items/")) fire("work-item", loadWorkItemPage);
	else if (pathname.startsWith("/artifacts/open/"))
		fire("artifact-open", loadArtifactOpenPage);
	else if (pathname === "/artifacts" || pathname === "/artifacts/trash")
		fire("artifacts", loadArtifactsPage);
	else if (pathname.startsWith("/artifacts/"))
		fire("artifact", loadArtifactPage);
	else if (pathname.startsWith("/automations"))
		fire("automations", loadAutomationsPage);
	else if (pathname === "/boxes" || pathname === "/boxes/")
		fire("boxes", loadBoxesPage);
	else if (pathname.startsWith("/boxes/")) fire("box", loadBoxPage);
	else if (pathname.startsWith("/providers"))
		fire("providers", loadProvidersOverviewPage);
	else if (pathname.startsWith("/settings")) fire("settings", loadSettingsPage);
	else if (pathname.startsWith("/s/")) fire("share", loadSharePage);
	else if (
		pathname === "/login" ||
		pathname === "/setup" ||
		pathname === "/pair"
	)
		fire("auth", loadAuthPages);
}
