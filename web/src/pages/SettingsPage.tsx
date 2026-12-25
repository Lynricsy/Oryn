/**
 * 设置页：页头 + 设置自带的分组导航（注册表见 `./settings/registry.ts`，导航见 `./settings/SettingsNav.tsx`）。
 * - 宽屏（medium / expanded）：左侧导航栏（搜索 + 四组），右侧是当前分区；`/settings` 落到第一个分区。
 * - 手机（compact）：`/settings` 是分组首页，点进分区后页头左侧是返回。
 * 「桌面应用」分区（M6）只在桌面壳内出现，浏览器与移动壳访问时回到设置首页。项目设置在项目分区（`/projects/<id>`）。
 */
import {
	type ComponentType,
	lazy,
	type ReactNode,
	Suspense,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { Navigate, useNavigate } from "react-router";
import {
	ChromeLead,
	WindowControls,
} from "../components/layout/WindowControls";
import { Sheet } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import { IconButton } from "../components/ui/primitives";
import { Skeleton } from "../components/ui/QueryState";
import { host } from "../lib/host";
import { useBreakpoint } from "../lib/viewport";
import { uiStore, usePageChromeLeft, useSidebarToggleShown } from "../state/ui";
import AboutSettings from "./settings/AboutSettings";
import AccountSettings from "./settings/AccountSettings";
import AppearanceSettings from "./settings/AppearanceSettings";
import DesktopSettings from "./settings/DesktopSettings";
import NotificationsSettings from "./settings/NotificationsSettings";
import { SETTINGS_SECTIONS, type SettingsSection } from "./settings/registry";
import { SettingsNav } from "./settings/SettingsNav";
import { useRowAnchor } from "./settings/useRowAnchor";

// 首页、账户和常用外观项直接可用，其余分区不让设置首页连带下载编辑器、文件树和转录。
const VIEWS: Record<SettingsSection, ComponentType> = {
	account: AccountSettings,
	"access-tokens": lazy(() => import("./settings/AccessTokensSettings")),
	appearance: AppearanceSettings,
	input: lazy(() => import("./settings/InputSettings")),
	notifications: NotificationsSettings,
	desktop: DesktopSettings,
	assistant: lazy(() => import("./settings/AssistantSettings")),
	bots: lazy(() => import("./settings/BotsSettings")),
	"assistant-gate": lazy(() => import("./settings/GateSettings")),
	payments: lazy(() => import("./settings/PaymentsSettings")),
	passwords: lazy(() => import("./settings/OnePasswordSettings")),
	"agent-models": lazy(() => import("./settings/agent/RolesPage")),
	"provider-logins": lazy(() => import("./settings/ProviderLoginsSettings")),
	spotlight: lazy(() => import("./settings/SpotlightSettings")),
	"agent-subagents": lazy(() => import("./settings/agent/SubagentsPage")),
	"agent-instructions": lazy(() => import("./settings/agent/InstructionsPage")),
	"agent-extensions": lazy(() => import("./settings/agent/ExtensionsPage")),
	mcp: lazy(() => import("./settings/McpServersSettings")),
	"agent-memory": lazy(() => import("./settings/agent/MemoryPage")),
	"agent-config": lazy(() => import("./settings/AgentConfigSettings")),
	automations: lazy(() => import("./settings/AutomationsSettings")),
	compute: lazy(() => import("./settings/ComputeSettings")),
	server: lazy(() => import("./settings/ServerSettings")),
	secrets: lazy(() => import("./settings/SecretsSettings")),
	ssh: lazy(() => import("./settings/agent/SshPage")),
	git: lazy(() => import("./settings/GitSettings")),
	"browser-profiles": lazy(() => import("./settings/BrowserProfilesSettings")),
	sharing: lazy(() => import("./settings/SharingSettings")),
	privacy: lazy(() => import("./settings/PrivacySettings")),
	about: AboutSettings,
};

/** `section` 缺省即设置首页（`/settings`）。 */
export function SettingsPage({
	section,
}: {
	section?: SettingsSection;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const compact = bp === "compact";
	const sidebarToggle = useSidebarToggleShown();
	const contentRef = useRef<HTMLDivElement>(null);
	useRowAnchor(contentRef);
	// 桌面 App 无系统标题栏：页头可拖动，两端按需放窗口控件
	const chromeLeft = usePageChromeLeft();
	// 「桌面应用」分区只在桌面壳里有：浏览器与移动壳都没有
	if (section === "desktop" && host.desktop === null)
		return <Navigate to="/settings" replace />;
	// 宽屏没有单独的首页：落到第一个分区
	if (!section && !compact)
		return <Navigate to={`/settings/${SETTINGS_SECTIONS[0]}`} replace />;
	const View = section ? VIEWS[section] : null;
	return (
		<Sheet inset={bp === "expanded"} className="flex h-full min-h-0 flex-col">
			<header
				data-window-drag=""
				className="flex h-12 shrink-0 items-center gap-2 border-border border-b px-3"
			>
				<ChromeLead show={chromeLeft} />
				{compact && section ? (
					<IconButton
						icon="back"
						label={t("settings.back")}
						onClick={() => navigate("/settings")}
					/>
				) : (
					sidebarToggle && (
						<IconButton
							icon={bp === "expanded" ? "sidebar" : "menu"}
							label={t("nav.sidebar")}
							data-sidebar-toggle=""
							onClick={() => uiStore.getState().toggleSidebar()}
						/>
					)
				)}
				{/* 每屏恰好一个 h1：手机分区页的标题就是分区名，其余是「设置」 */}
				{compact && section ? (
					<h1 className="truncate font-semibold text-sm">
						{t(`settings.${section}`)}
					</h1>
				) : (
					<>
						<Icon name="settings" size={16} className="text-faint" />
						<h1 className="font-semibold text-sm">{t("nav.settings")}</h1>
					</>
				)}
				{section && !compact && (
					<>
						<span aria-hidden className="text-ghost text-sm">
							/
						</span>
						<span className="truncate text-muted text-sm">
							{t(`settings.${section}`)}
						</span>
					</>
				)}
				<span className="min-w-0 flex-1" />
				<WindowControls side="right" className="-mr-1" />
			</header>
			<div className="flex min-h-0 flex-1">
				{!compact && (
					<div className="w-56 shrink-0 overflow-y-auto border-border border-r p-3 pb-safe">
						<SettingsNav variant="rail" />
					</div>
				)}
				<div className="min-h-0 flex-1 overflow-y-auto p-3 pb-safe sm:p-5">
					<div
						ref={contentRef}
						className="mx-auto flex max-w-3xl flex-col gap-[30px]"
					>
						<Suspense fallback={<Skeleton count={4} />}>
							{View ? <View /> : <SettingsNav variant="index" />}
						</Suspense>
					</div>
				</div>
			</div>
		</Sheet>
	);
}
