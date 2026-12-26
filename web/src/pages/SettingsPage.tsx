/**
 * 设置页：大标题页头 + 当前分区（注册表见 `./settings/registry.ts`，目录见 `./settings/SettingsNav.tsx`）。
 * - 宽屏（medium / expanded）：目录在常驻侧栏里（`MorePane`），侧栏收起时在内容左边；`/settings` 落到第一个分区。
 * - 手机（compact）：`/settings` 是分组首页，点进分区后左上角是返回。
 * - 地址带的锚点指着别的分区或标签里的行时（旧链接），转到那一行现在的位置。
 * 「桌面应用」分区（M6）只在桌面壳内出现，浏览器与移动壳访问时回到设置首页。项目设置在项目分区（`/projects/<id>`）。
 */
import {
	type ComponentType,
	lazy,
	type ReactNode,
	Suspense,
	useEffect,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { Navigate, useLocation, useNavigate } from "react-router";
import { useSettingsNavInSidebar } from "../components/layout/MorePane";
import {
	NativePageHeader,
	PageTop,
	useNativePage,
	usePageTopInset,
} from "../components/layout/PageHeader";
import { revealCurrentRow } from "../components/layout/pane-parts";
import { ChromeLead, ChromeTail } from "../components/layout/WindowControls";
import { Sheet } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import { IconButton } from "../components/ui/primitives";
import { Skeleton } from "../components/ui/QueryState";
import { host } from "../lib/host";
import { SF_ICON } from "../lib/native-header";
import { movedRowPath } from "../lib/settings-index";
import { useBreakpoint } from "../lib/viewport";
import { uiStore, useSidebarToggleShown } from "../state/ui";
import AboutSettings from "./settings/AboutSettings";
import AccountSettings from "./settings/AccountSettings";
import AppearanceSettings from "./settings/AppearanceSettings";
import DesktopSettings from "./settings/DesktopSettings";
import NotificationsSettings from "./settings/NotificationsSettings";
import {
	SETTINGS_GROUPS,
	SETTINGS_SECTIONS,
	type SettingsSection,
	settingsEntry,
	settingsTabAt,
	visibleEntries,
} from "./settings/registry";
import { SettingsHead } from "./settings/SettingsHead";
import { SettingsNav } from "./settings/SettingsNav";
import { useRowAnchor } from "./settings/useRowAnchor";
import { useScrollMemory } from "./settings/useScrollMemory";

// 首页、账户和常用外观项直接可用，其余分区不让设置首页连带下载编辑器、文件树和转录。
const VIEWS: Record<SettingsSection, ComponentType<{ tab: string }>> = {
	account: AccountSettings,
	appearance: AppearanceSettings,
	input: lazy(() => import("./settings/InputSettings")),
	notifications: NotificationsSettings,
	desktop: DesktopSettings,
	"provider-logins": lazy(() => import("./settings/ProviderLoginsSettings")),
	"agent-models": lazy(() => import("./settings/agent/RolesPage")),
	spending: lazy(() => import("./settings/BudgetSettings")),
	bots: lazy(() => import("./settings/BotsSettings")),
	"assistant-gate": lazy(() => import("./settings/GateSettings")),
	"assistant-memory": lazy(
		() => import("./settings/agent/memory/OwnerMemorySection"),
	),
	automations: lazy(() => import("./settings/AutomationsSettings")),
	"agent-instructions": lazy(() => import("./settings/agent/InstructionsPage")),
	"agent-subagents": lazy(() => import("./settings/agent/SubagentsPage")),
	mcp: lazy(() => import("./settings/McpServersSettings")),
	"agent-extensions": lazy(() => import("./settings/agent/ExtensionsPage")),
	"agent-memory": lazy(() => import("./settings/agent/MemoryPage")),
	"agent-config": lazy(() => import("./settings/AgentConfigSettings")),
	git: lazy(() => import("./settings/GitSettings")),
	"web-logins": lazy(() => import("./settings/WebLoginsSettings")),
	secrets: lazy(() => import("./settings/SecretsSettings")),
	ssh: lazy(() => import("./settings/agent/SshPage")),
	"access-tokens": lazy(() => import("./settings/AccessTokensSettings")),
	payments: lazy(() => import("./settings/PaymentsSettings")),
	compute: lazy(() => import("./settings/ComputeSettings")),
	server: lazy(() => import("./settings/ServerSettings")),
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
	const location = useLocation();
	const navInSidebar = useSettingsNavInSidebar();
	const bp = useBreakpoint();
	const compact = bp === "compact";
	const nativePage = useNativePage();
	const topInset = usePageTopInset();
	const visible = visibleEntries(host.desktop !== null);
	const sidebarToggle = useSidebarToggleShown();
	const contentRef = useRef<HTMLDivElement>(null);
	useRowAnchor(contentRef);
	const tab = section ? settingsTabAt(section, location) : "";
	const place = location.pathname + tab;
	const scrollRef = useRef<HTMLDivElement>(null);
	useScrollMemory(scrollRef, contentRef, place);
	const railRef = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (location.pathname) revealCurrentRow(railRef.current);
	}, [location.pathname]);
	const heading = t("nav.settings");
	const page = section && t(`settings.${section}`);
	useEffect(() => {
		// 前面的「(N) 」是等你处理的条数，另有人管
		const set = (title: string) => {
			const count = /^\(\d+\) /.exec(document.title)?.[0] ?? "";
			document.title = count + title;
		};
		set([page, heading, "Oryn"].filter(Boolean).join(" · "));
		return () => set("Oryn");
	}, [page, heading]);
	// 桌面 App 无系统标题栏：页头可拖动，两端按需放窗口控件
	// 「桌面应用」分区只在桌面壳里有：浏览器与移动壳都没有
	if (section === "desktop" && host.desktop === null)
		return <Navigate to="/settings" replace />;
	// 宽屏没有单独的首页：落到第一个分区
	if (!section && !compact)
		return <Navigate to={`/settings/${SETTINGS_SECTIONS[0]}`} replace />;
	const moved = movedRowPath(location);
	if (moved) return <Navigate to={moved} replace />;
	const View = section ? VIEWS[section] : null;
	// 单个 Bot 的详情与导入页有自己的标题和返回
	const ownHead =
		section === "bots" && location.pathname !== `/settings/bots${tab}`;
	const icon = section ? settingsEntry(section).icon : "settings";
	return (
		<Sheet
			inset={bp === "expanded"}
			className="settings-body relative flex h-full min-h-0 flex-col"
		>
			{nativePage ? (
				<NativePageHeader
					nav={{
						id: `settings:${section ?? "index"}`,
						title:
							section && !ownHead
								? t(`settings.${section}`)
								: t("nav.settings"),
						glyph: (
							<Icon name={icon} aria-hidden className="shrink-0 text-muted" />
						),
						nativeIcon: { symbol: SF_ICON[icon] ?? "gearshape" },
						back: ownHead ? "/settings/bots" : section && "/settings",
						// 分组目录：不回设置首页也能换到别的分区
						menu: [
							SETTINGS_GROUPS.map((g) => ({
								key: g,
								icon: visible.find((e) => e.group === g)?.icon,
								label: t(`settings.groups.${g}`),
								children: visible
									.filter((e) => e.group === g)
									.map((e) => ({
										key: e.id,
										icon: e.icon,
										label: t(`settings.${e.id}`),
										checked: e.id === section,
										onSelect: () => navigate(`/settings/${e.id}`),
									})),
							})),
						],
					}}
				/>
			) : (
				<header
					data-window-drag=""
					className="flex h-12 shrink-0 items-center gap-2 px-3"
				>
					<ChromeLead />
					{compact && section ? (
						<>
							<IconButton
								icon="back"
								label={t(ownHead ? "bots.backToList" : "settings.back")}
								onClick={() =>
									navigate(ownHead ? "/settings/bots" : "/settings")
								}
							/>
							<span aria-hidden className="truncate font-semibold text-sm">
								{t("nav.settings")}
							</span>
						</>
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
					<span className="min-w-0 flex-1" />
					<ChromeTail />
				</header>
			)}
			<div className="flex min-h-0 flex-1">
				{!compact && !navInSidebar && (
					<div
						ref={railRef}
						className="w-56 shrink-0 overflow-y-auto px-3 pb-safe"
					>
						<SettingsNav variant="rail" />
					</div>
				)}
				{/* 换页、换标签从头看起：key 换了滚动位置跟着归零；返回时由 useScrollMemory 放回原处 */}
				<div
					key={place}
					ref={scrollRef}
					className="min-h-0 flex-1 overflow-y-auto px-4 pt-1 pb-safe sm:px-6"
					style={{ scrollPaddingTop: topInset || undefined }}
				>
					<PageTop />
					<div
						ref={contentRef}
						className="mx-auto flex max-w-3xl flex-col gap-7 pb-10"
					>
						{/* 每屏恰好一个 h1：平时都在内容里，iOS 悬浮页头里已有标题时内容不再重复 */}
						{!section && !nativePage && (
							<h1 className="px-1.5 font-semibold text-2xl">
								{t("nav.settings")}
							</h1>
						)}
						{section && !ownHead && (
							<SettingsHead section={section} tab={tab} titled={!nativePage} />
						)}
						<Suspense fallback={<Skeleton count={4} />}>
							{View ? <View tab={tab} /> : <SettingsNav variant="index" />}
						</Suspense>
					</div>
				</div>
			</div>
		</Sheet>
	);
}
