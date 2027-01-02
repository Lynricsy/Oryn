/**
 * 应用壳：三档自适应——expanded（≥840）侧边栏常驻，是浮在壁纸上的悬浮玻璃（macOS Tahoe 式），
 * 中栏与右栏是纸面，8px 缝里露出壁纸，侧栏可收起（存 localStorage）；medium（600–839）侧边栏可折叠推入，
 * 同样是悬浮玻璃；compact（<600）是下沉式侧栏（SinkLayout：侧栏常驻底层，内容卡片右移露出它）；三档共用 SinkLayout 的同一棵树，
 * 跨断点（折叠屏折叠 / 展开）时页面不重挂载；
 * Viewport Segments 双段时是同材质的悬浮抽屉（四角都圆、四周留 8px 与安全区，背后整屏模糊并轻度压暗）。壁纸见 index.css 的 `.shell-wash`。
 * 收起 / 展开是连续动画：外层列宽与右侧缝一起收到 0，内层玻璃保持固定宽度、同步左移并淡出（不挤扁内容）。
 * 右侧信息面板由线程页自行处理。分区（M9.6）：侧栏底部是底栏 `SectionTabBar`，当前分区由路由决定，`useSectionTracker` 记下
 * 各分区最近的路径；快捷键 Ctrl/⌘+1…4 切分区、Ctrl/⌘+/ 进助手分区（都不展开已收起的侧栏），Ctrl/⌘+K 开关命令面板
 * （`PaletteHost`，焦点在输入框里同样生效）。
 * 通知（M5）：连接建立 / 重连后拉一次最近通知；鉴权通过后（非 mock 模式）注册 service worker 并作为应用接收器
 * 应答它的探询，它发来的 `oryn.navigate` 与系统通知的点击都走 react-router 跳转；toast 挂在这里。
 * 桌面壳（M6）：挂载时 `host.ready` 握手（壳里待开的路径随返回值交出），壳推来的 `navigate` 走路由跳转；
 * 只有明确的鉴权失效（`me` 401、WS unauthorized、请求钩子的 401 事件）才交给 `host.reauth` 由壳重新换取 App 会话
 * （壳里没有可用的 Passkey，不去 `/login`），浏览器里则去登录页；`me` 的网络错误 / 5xx 显示失败与重试，已有身份时保留当前界面；
 * 线程索引变化后 300ms 去抖把待处理 / 未读计数交给托盘（`host.setStatus`），界面语言变化同步给壳。
 * 移动壳（M7）：系统栏颜色跟随页面底色（`host.mobile.setChrome`）；系统分享进来的内容（M52）：新壳先发元数据，存入 share-intake
 * 由落点选择页（`IntakePicker`）处理，启动后与回到前台时把落点同步给壳；旧壳（bridge < 15）已上传好的分享仍交给首屏输入框、
 * 随即 `shareAck`；Viewport Segments 双段（折叠屏半开）时侧栏走悬浮抽屉。
 * 连接状态写到 `<html data-conn>`（验收观察面）。左侧玻璃侧栏贴着屏幕左缘，左两角与屏幕圆角同心（`.dc-*`）。
 * 桌面 App 无系统标题栏：没有页头的状态（整页与主区的加载中、加载失败、找不到）贴顶放一条可拖动的标题行（`ChromeBar`、`ShellChromeBar`）。
 */
import { hashKey, useQueryClient } from "@tanstack/react-query";
import {
	type CSSProperties,
	type ReactNode,
	Suspense,
	useCallback,
	useEffect,
	useLayoutEffect,
	useOptimistic,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Navigate, Outlet, useLocation, useNavigate } from "react-router";
import { useRealtimeArtifactSync } from "../../api/artifact-queries";
import { useRealtimeAttentionSync } from "../../api/attention-queries";
import { useRealtimeBotsSync } from "../../api/bot-queries";
import { useRealtimeBoxSync } from "../../api/box-queries";
import { useRealtimeCharactersSync } from "../../api/character-queries";
import { ApiError, UNAUTHORIZED_EVENT } from "../../api/client";
import { useRealtimeComposerSync } from "../../api/composer-queries";
import { useRealtimeGitHubSync } from "../../api/github-queries";
import { useRealtimeAssistantIdentitySync } from "../../api/identity-queries";
import { useIntakeTargetsSync } from "../../api/intake-queries";
import { useLanguageSync } from "../../api/language-queries";
import { useRealtimeOwnerQuestionsSync } from "../../api/owner-question-queries";
import { useRealtimeProjectLinksSync } from "../../api/project-links-queries";
import { useRealtimeProjectTodosSync } from "../../api/project-todos-queries";
import { qk, useMe, useRealtimeOrbResizeSync } from "../../api/queries";
import { useRealtimeRecapSync } from "../../api/recap-queries";
import { useRealtimeRepoSync } from "../../api/repo-queries";
import { useRealtimeRoomsSync } from "../../api/room-queries";
import { useRealtimeSandboxSync } from "../../api/sandbox-queries";
import { useRealtimeScheduleSync } from "../../api/schedule-queries";
import { useRealtimeSshSync } from "../../api/ssh-queries";
import { useRealtimeTurnTitlesSync } from "../../api/turn-titles-queries";
import { useRealtimeWorkItemsSync } from "../../api/workitem-queries";
import { releaseSplash } from "../../lib/boot-splash";
import { confirmAction, confirmStore } from "../../lib/confirm";
import { handoffActivity, handoffThreadId } from "../../lib/handoff";
import { host } from "../../lib/host";
import { watchChrome } from "../../lib/host-chrome";
import { computeHostStatus } from "../../lib/host-status";
import { hostIntakeSource } from "../../lib/intake";
import {
	commitIntent,
	intentDestination,
	intentGeneration,
	onIntentStart,
	useIntentNavigation,
} from "../../lib/intent";
import { usePhone } from "../../lib/landscape";
import {
	commitFocusedField,
	confirmLeave,
	hasRegisteredUnsaved,
	leaveNow,
	needsLeaveConfirm,
	useHasRegisteredUnsaved,
} from "../../lib/leave-page";
import { useNativeSinkEngaged } from "../../lib/native-sink";
import { usePresence } from "../../lib/presence";
import { pushRegistration, registerServiceWorker } from "../../lib/push";
import { useRail } from "../../lib/rail";
import { THEME_EVENT } from "../../lib/theme-event";
import { parseTitleCard } from "../../lib/title";
import { useBreakpoint, useViewportSegments } from "../../lib/viewport";
import { realtime } from "../../realtime/socket";
import { prepareDestination } from "../../routes/intent-data";
import { onSignedInElsewhere } from "../../state/ask-session";
import { useRealtimeComposerDraftSync } from "../../state/composer-sync";
import { useRealtimeHeldAnswersSync } from "../../state/held-answers";
import {
	notificationsStore,
	setNotificationNavigator,
} from "../../state/notifications";
import { useSelectionActionsSync } from "../../state/selection-actions";
import { shareIntakeStore } from "../../state/share-intake";
import {
	connectionStore,
	indexStore,
	useConnection,
	useIndex,
} from "../../state/stores";
import { dismissToast, showToast, useToasts } from "../../state/toasts";
import { uiStore, useSidebarShown, useUi } from "../../state/ui";
import { ConsentDialog } from "../artifacts/ConsentDialog";
import { QuickAnswerHost } from "../attention/QuickAnswerOverlay";
import { AiDataConsentGate } from "../consent/AiDataConsentGate";
import { IntakePicker } from "../intake/IntakePicker";
import { NotificationToasts } from "../notify/NotificationToasts";
import { PaletteHost } from "../palette/PaletteHost";
import { ServerErrors } from "../ServerErrors";
import { ThreadRowDialogs } from "../thread/thread-row-menu";
import { ActionError } from "../ui/ActionError";
import { Button, Spinner } from "../ui/primitives";
import { ToastLayer } from "../ui/ToastLayer";
import { Toasts } from "../ui/Toasts";
import { PhoneSidebar } from "./phone/PhoneSidebar";
import { useLandColumns } from "./phone/use-land-columns";
import { Rail } from "./Rail";
import { ShellDialogs } from "./ShellDialogs";
import { Sidebar } from "./Sidebar";
import { SinkLayout } from "./SinkLayout";
import { UiOpenHost } from "./UiOpenHost";
import { useToastLift } from "./use-toast-lift";
import { useAppActions } from "./useAppActions";
import {
	SectionPreview,
	SetSectionPreview,
	useSection,
	useSectionTracker,
} from "./useSection";
import { ChromeBar, ShellChromeBar, useChromeSides } from "./WindowControls";

/** 手机抽屉进出场时长，与列侧栏的收起动画一致 */
const DRAWER_MS = 260;
/** 托盘状态的去抖间隔：流式期间索引频繁变化（activity），不逐次打扰壳。 */
const HOST_STATUS_DEBOUNCE_MS = 300;
/** 「没有打开新页面」的提示：新的替换旧的。 */
const HOST_OPEN_TOAST = "host-open";

/**
 * 页面之外请求打开站内路径（快速提问小窗里的链接、托盘、壳与浏览器的系统通知、网页推送、深链接）时用的导航函数。
 * 有未保存的内容或开着模态对话框时先确认；没去成就留在原页，给一条可再次打开的提示。
 * 壳只给路径、不说来源，新旧壳都经这里，不需要改协议。
 */
function useHostOpen(open: (path: string) => void): (path: string) => void {
	const { t } = useTranslation();
	const live = useRef({ t, open });
	live.current = { t, open };
	/** 正在问的那一次；后来的请求取代它 */
	const asking = useRef<symbol | null>(null);
	return useCallback(function run(path: string) {
		const go = () => {
			// 上一次没去成的提示到这里就过时了
			dismissToast(HOST_OPEN_TOAST);
			leaveNow(() => live.current.open(path));
		};
		const stay = () =>
			showToast({
				id: HOST_OPEN_TOAST,
				text: live.current.t("hostOpen.stayed"),
				action: {
					label: live.current.t("uiOpen.open"),
					run: () => run(path),
				},
			});
		commitFocusedField();
		if (!needsLeaveConfirm()) {
			go();
			return;
		}
		// 主人正在答另一个确认：同时只能有一个，再问会把它按取消结算
		if (confirmStore.getState().pending && !asking.current) {
			stay();
			return;
		}
		const turn = Symbol();
		asking.current = turn;
		void confirmLeave(live.current.t).then((ok) => {
			if (asking.current !== turn) return;
			asking.current = null;
			if (ok) go();
			else stay();
		});
	}, []);
}

/** 挂在懒加载边界之外，公开页也能接收后续导航，但不连接私有实时通道。 */
export function HostIntents({ children }: { children?: ReactNode }): ReactNode {
	const { t, i18n } = useTranslation();
	const navigate = useIntentNavigation();
	const location = useLocation();
	const navRef = useRef(navigate);
	navRef.current = navigate;
	const openFromHost = useHostOpen(navigate);
	const tRef = useRef(t);
	tRef.current = t;
	const start = useRef(location);
	const key = useRef(location.key);
	useLayoutEffect(() => {
		key.current = location.key;
		commitIntent(location.key);
	}, [location.key]);
	const handshake = useRef<Promise<string | null> | null>(null);
	const initialIntent = useRef(intentGeneration());
	const [waiting, setWaiting] = useState(host.kind === "tauri");

	// 分享进来（移动壳；桌面壳 bridge ≥ 16）：新形状交给落点选择页；旧移动壳（legacy）的分享交给首屏输入框并立即确认
	useEffect(
		() =>
			host.onShare((s) => {
				if (s.legacy) {
					uiStore.getState().seedHome({
						text: s.text ?? "",
						attachments: s.legacy.attachments,
					});
					if (s.legacy.failed.length > 0)
						showToast({
							tone: "err",
							text: tRef.current("mobile.shareFailed", {
								count: s.legacy.failed.length,
							}),
						});
					navRef.current("/");
					host.mobile?.shareAck(s.id);
					return;
				}
				// 新形状只会来自有分享进来的壳（移动 bridge ≥ 15、桌面 bridge ≥ 16），此时 host.intake 一定在
				if (host.intake) {
					shareIntakeStore.getState().set(hostIntakeSource(s, host.intake));
					if (
						/^\/(?:login|pair|setup|s)(?:\/|$)/i.test(window.location.pathname)
					)
						navRef.current("/");
				}
			}),
		[],
	);
	// 先接收导航和分享，再让宿主交出待开路径。StrictMode 重放只重新订阅，不重复取走路径。
	useEffect(() => {
		if (host.kind !== "tauri") return;
		let live = true;
		const off = host.onNavigate(openFromHost);
		const from = start.current;
		const initialPath = from.pathname + from.search + from.hash;
		// IPC 失联不能锁住首屏；热点击已提交时不等回包，旧 WebView 仍可用原路径启动。
		const timer = window.setTimeout(() => setWaiting(false), 150);
		handshake.current ??= host.ready(i18n.language, initialPath);
		void handshake.current.then((path) => {
			if (!live) return;
			window.clearTimeout(timer);
			if (
				key.current !== from.key ||
				intentGeneration() !== initialIntent.current
			)
				return;
			if (path && path !== initialPath) navRef.current(path, true);
			else setWaiting(false);
		});
		return () => {
			live = false;
			window.clearTimeout(timer);
			off();
		};
	}, [i18n, openFromHost]);
	// 在宿主交接完成前不挂载首页或旧对话，以免误标已读。换页后即便返回原记录也不再等待。
	useEffect(() => {
		if (location.key !== start.current.key) setWaiting(false);
	}, [location.key]);
	if (waiting && location.key === start.current.key) return null;
	return (
		<Suspense
			fallback={
				<div
					data-page-loading=""
					className="relative flex h-dvh items-center justify-center text-muted"
				>
					<ChromeBar />
					<Spinner size={20} />
				</div>
			}
		>
			{children}
		</Suspense>
	);
}

function useHostBridge() {
	const { t, i18n } = useTranslation();
	const qc = useQueryClient();
	const tRef = useRef(t);
	tRef.current = t;
	// 移动壳：系统栏跟随页面底色
	useEffect(() => {
		const mobile = host.mobile;
		if (!mobile) return;
		return watchChrome(window, (c) => mobile.setChrome(c));
	}, []);

	useEffect(() => {
		if (host.kind !== "tauri") return;
		let timer: ReturnType<typeof setTimeout> | undefined;
		let last = "";
		// 托盘面板的分组只交给 bridge ≥ 19 的桌面壳（旧壳不认识 panel，照旧只读计数与 items）
		const panel =
			host.desktop !== null && (window.__ORYN_HOST__?.bridge ?? 0) >= 19;
		const projectsHash = hashKey(qk.projects);
		const push = () => {
			clearTimeout(timer);
			timer = setTimeout(() => {
				const root = document.documentElement;
				// 项目名取已在缓存里的列表（侧栏会加载它），这里不单独发请求
				const projects =
					qc.getQueryData<{ projects: { id: string; name: string }[] }>(
						qk.projects,
					)?.projects ?? [];
				const status = computeHostStatus(
					Object.values(indexStore.getState().threads),
					tRef.current("thread.untitled"),
					panel
						? {
								projects: new Map(projects.map((p) => [p.id, p.name])),
								theme: root.dataset.theme === "dark" ? "dark" : "light",
								accent: root.dataset.accent ?? "teal",
							}
						: undefined,
				);
				const key = JSON.stringify(status);
				if (key === last) return;
				last = key;
				host.setStatus(status);
			}, HOST_STATUS_DEBOUNCE_MS);
		};
		const onLanguage = (lang: string) => {
			host.setLanguage(lang);
			push();
		};
		const offIndex = indexStore.subscribe(push);
		const offProjects = panel
			? qc.getQueryCache().subscribe((e) => {
					if (e.type === "updated" && e.query.queryHash === projectsHash)
						push();
				})
			: () => {};
		if (panel) window.addEventListener(THEME_EVENT, push);
		i18n.on("languageChanged", onLanguage);
		push();
		return () => {
			clearTimeout(timer);
			offIndex();
			offProjects();
			window.removeEventListener(THEME_EVENT, push);
			i18n.off("languageChanged", onLanguage);
		};
	}, [i18n, qc]);
}

/**
 * 跨设备接力（Handoff，M52 计划 5.3）：路由变化时把当前页面交给壳，线程页带线程标题、其余页面用「Oryn」；
 * 不接力的页面（`/intake`、设置）与壳卸载时交 null。浏览器与 bridge < 16 的壳由 `host.setActivity` 自己跳过。
 */
function useHandoff() {
	const { t } = useTranslation();
	const { pathname, search } = useLocation();
	const threadId = handoffThreadId(pathname);
	const rawTitle = useIndex((s) =>
		threadId ? s.threads[threadId]?.title : undefined,
	);
	const title = threadId
		? parseTitleCard(rawTitle ?? "").text || t("thread.untitled")
		: "Oryn";
	useEffect(() => {
		host.setActivity(handoffActivity(pathname, search, title));
	}, [pathname, search, title]);
	useEffect(() => () => host.setActivity(null), []);
}

/**
 * 底部提示栏：服务端错误（靠右）与操作提示（居中）共用一个 fixed 列、上下排列。
 * 两组以前各自 fixed 在同一条底边上，窄屏（手机、窄窗口）时宽度都接近整屏，互相压住。
 * 手机上弹窗是贴底的抽屉、按钮在最下面：开着弹窗时提示栏改到屏幕顶端，不压住「保存」；桌面 App 的窄窗口里排在标题行下面，
 * 不盖住窗口按钮。平时停在输入框上面（`useToastLift`），不挡着打字。图片编辑器上下都有按钮：提示栏排在它的顶栏下面。
 */
function BottomDock(): ReactNode {
	const { left, right } = useChromeSides();
	const phone = usePhone();
	const { pathname } = useLocation();
	const shown = useToasts().length > 0;
	const lift = useToastLift(phone && shown, pathname);
	const top =
		left || right
			? "max-sm:in-data-modal-open:top-14"
			: "max-sm:in-data-modal-open:top-3";
	return (
		<ToastLayer
			id="toast-layer-actions"
			className={`pointer-events-none fixed inset-x-0 bottom-(--toast-bottom,0.75rem) z-[60] flex flex-col gap-2 px-3 pb-safe ${top} max-sm:in-data-modal-open:bottom-auto max-sm:in-data-modal-open:pt-safe max-sm:in-data-modal-open:pb-0 in-[:root:has([data-image-editor])]:top-16! in-[:root:has([data-image-editor])]:bottom-auto!`}
			style={
				lift === undefined
					? undefined
					: ({
							"--toast-bottom": `calc(${lift}px - var(--safe-bottom))`,
						} as CSSProperties)
			}
		>
			<ServerErrors />
			<Toasts />
		</ToastLayer>
	);
}

export function AppShell(): ReactNode {
	return (
		<SectionMotion>
			<Shell />
		</SectionMotion>
	);
}

// children 引用不随乐观更新变化，慢路由挂起时不再等待整页就绪才滑动。
function SectionMotion({ children }: { children: ReactNode }) {
	const [selected, select] = useOptimistic(useSection());
	return (
		<SetSectionPreview value={select}>
			<SectionPreview value={selected}>{children}</SectionPreview>
		</SetSectionPreview>
	);
}

function Shell(): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const me = useMe();
	const location = useLocation();
	const navigate = useNavigate();
	const bp = useBreakpoint();
	const conn = useConnection((s) => s.status);
	// 双段（折叠屏半开）：线程页占两段，侧栏退成悬浮抽屉；手机（compact）是下沉式侧栏
	const segments = useViewportSegments();
	const drawerMode = segments !== null;
	const sink = bp === "compact" && !drawerMode;
	// 原生跟随滑动的 iOS App 仍是露一条的侧栏：那条缝、底栏的裁切都由壳里画，要和新壳一起换
	const engaged = useNativeSinkEngaged();
	const page = sink && !engaged;
	// 手机横过来：左边一列，画法同竖屏
	const phone = usePhone();
	const land = phone && bp !== "compact" && !drawerMode;
	// 下沉模式只有 SinkLayout 负责开合，壳和 Outlet 不应随卡片一起重渲染。
	const sidebarOpen = useUi((s) => drawerMode && s.sidebarOpen);
	const shown = useSidebarShown(!sink);
	useLandColumns(land, location.pathname, shown);
	// iPhone Duo 竖栏（合上的外屏、横放的内屏）：分区底栏竖排在系统给的一侧
	const rail = useRail() !== null;
	useAppActions();
	useSectionTracker();
	useHostBridge();
	useHandoff();
	// 定时查询跟着 WS 推送与重连对账（M9 审查 W6）
	useRealtimeScheduleSync();
	// GitHub 集成状态（M14）同理
	useRealtimeGitHubSync();
	useRealtimeSshSync();
	// 项目仓库镜像（M24）同理
	useRealtimeRepoSync();
	// 项目待办同理
	useRealtimeProjectTodosSync();
	// Space 协调者的提问卡同理
	useRealtimeOwnerQuestionsSync();
	// 答完还没送出的、没送成的
	useRealtimeHeldAnswersSync();
	// agent 换 orb 配置的申请：连上与重连后补一次
	useRealtimeOrbResizeSync();
	// 项目关联（M53）同理
	useRealtimeProjectLinksSync();
	// Boxes（M23）同理
	useRealtimeBoxSync();
	// Bot 身份（M41 / M44）：设置保存或 Bot 用 update_profile 自己改时推送带 botId 的 `assistant.identity.changed`，重连时全部失效
	useRealtimeAssistantIdentitySync();
	// Bot 列表（M44）：新建、归档、取消归档时推送 `bots.changed`，重连时也失效
	useRealtimeBotsSync();
	// 制作角色的进展与角色库
	useRealtimeCharactersSync();
	// 跨 Bot「等你的 / 接下来」（M48）：`attention.changed`、定时 / GitHub / Bot 变更、索引里相关字段变化与重连时失效
	useRealtimeAttentionSync();
	// 输入框常用语与习惯（M47）：常用语、输入设置变了或习惯被清空时推送 `composer.changed`，重连时也失效
	useRealtimeComposerSync();
	// 输入框草稿跨设备同步：`composer.draft` 与重连时重取在同步的线程
	useRealtimeComposerDraftSync();
	// 群聊房间（M46）：`rooms.changed` 失效、`room.message` 按 seq 补拉，重连时全部失效
	useRealtimeRoomsSync();
	// 事项（M49）：`work_items.changed`、`attention.changed`、被链接线程的状态变化与重连时失效
	useRealtimeWorkItemsSync();
	// 每日回顾（M54）：设置或运行变化时服务端推 `attention.changed`，让回顾与巡视（回顾卡上建议的状态）失效
	useRealtimeRecapSync();
	// 主线回合标题：`main.turn_title` 就地并进该主线的缓存，重连时全部失效
	useRealtimeTurnTitlesSync();
	// Agent 沙箱（M30）：收到某线程的 `sandboxes.changed` 时让它的沙箱查询失效，重连时全部失效
	useRealtimeSandboxSync();
	// Artifacts 列表（M14）同理
	useRealtimeArtifactSync();
	// 自定义选区快捷动作（M22）：鉴权通过后拉一次，写进菜单读的同步副本
	useSelectionActionsSync(me.isSuccess);
	// 全局语言设置：鉴权通过后拉取服务端偏好并同步到 i18n
	useLanguageSync(me.isSuccess);
	// 分享进来的落点（M52）：鉴权通过后与回到前台时同步给壳（Android 的直达分享目标）
	useIntakeTargetsSync(me.isSuccess);
	const here = location.pathname + location.search + location.hash;
	const authenticated = Boolean(me.data);
	const current = useRef(location);
	current.current = location;
	// 双段抽屉的进出场（挂载与过渡状态）；钩子必须在下面的提前返回之前
	const drawer = usePresence(drawerMode && sidebarOpen, DRAWER_MS);

	useEffect(() => {
		document.documentElement.dataset.conn = conn;
	}, [conn]);

	useEffect(() => {
		if (!authenticated) return;
		realtime.connect();
		const start = current.current;
		const path =
			intentDestination(start.key, start.pathname).split(/[?#]/, 1)[0] ?? "/";
		let cancel = prepareDestination(qc, path, false);
		const offIntent = onIntentStart((next) => {
			cancel();
			cancel = prepareDestination(qc, next, true);
		});
		// 断线重连恢复时自动重试休眠 / 断网期间报错的活跃查询（如设置页），健康查询不受影响
		const offReconnected = realtime.onReconnected?.(() => {
			// 断线可能是会话在别处失效、又在另一个标签页重新登录：核对现在是哪个会话
			void qc.invalidateQueries({ queryKey: qk.me });
			void qc.refetchQueries({
				type: "active",
				predicate: (q) => q.state.status === "error",
			});
		});
		return () => {
			cancel();
			offIntent();
			offReconnected?.();
			realtime.close();
		};
	}, [authenticated, qc]);

	// 点系统通知与网页推送：有没保存的内容时先确认。函数不随路由变化，service worker 只在鉴权通过时注册一次
	const open = useIntentNavigation();
	const openFromNotification = useHostOpen(open);
	useEffect(
		() => setNotificationNavigator(openFromNotification),
		[openFromNotification],
	);

	useEffect(() => {
		if (conn === "open") void notificationsStore.getState().load();
	}, [conn]);

	useEffect(() => {
		if (!me.data || import.meta.env.VITE_MOCK === "1") return;
		const off = registerServiceWorker({
			navigate: openFromNotification,
			// 页面可见且实时连接在线时，通知会经 WS 弹成站内 toast（见 state/notifications）
			showsToasts: () =>
				host.isForeground() && connectionStore.getState().status === "open",
		});
		// 推送有效 = 本地订阅 + 服务端登记；另一台设备移除了登记时显示未开启，由用户重新开启
		void pushRegistration().then(
			(r) => notificationsStore.getState().setPushActive(r.registered),
			() => undefined,
		);
		return off;
	}, [me.data, openFromNotification]);

	// 会话在别的标签页重新登录好了：核对身份，断在「未登录」的实时连接重新连上
	useEffect(
		() =>
			onSignedInElsewhere(() => {
				void qc.invalidateQueries({ queryKey: qk.me });
				if (connectionStore.getState().status === "unauthorized")
					realtime.connect();
			}),
		[qc],
	);

	const askingRelogin = useRef(false);
	useEffect(() => {
		const onUnauthorized = () => {
			const target = intentDestination(location.key, here);
			if (host.kind === "tauri") host.reauth(target);
			else if (hasRegisteredUnsaved()) {
				// 表单的内容只在这一页里，换页就没了：留在原处，请主人在新标签页登录后回来保存
				if (askingRelogin.current) return;
				askingRelogin.current = true;
				void confirmAction({
					title: t("auth.expiredTitle"),
					body: t("auth.expiredUnsaved"),
					action: t("auth.reloginInTab"),
				}).then((ok) => {
					askingRelogin.current = false;
					if (ok) window.open("/login", "_blank", "noopener");
				});
			} else
				navigate(`/login?next=${encodeURIComponent(target)}`, {
					state: { expired: authenticated },
				});
		};
		window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
		return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
	}, [navigate, location.key, here, authenticated, t]);

	// 只有明确的鉴权失效才离开当前界面（浏览器去登录页，壳重新换取 App 会话）：网络错误 / 5xx 时凭据仍然有效，
	// 离开只会白白清掉页面状态；壳里的 reauth 还会删旧会话并计入「60 秒内 3 次」循环保护，持续出错会把用户锁在连接页
	const authLost =
		(me.error instanceof ApiError && me.error.status === 401) ||
		conn === "unauthorized";
	const tauri = host.kind === "tauri";
	// 壳里：交给壳重新换取 App 会话（成功后整页重新加载，带着当前路径回来）
	useEffect(() => {
		if (authLost && tauri) host.reauth(intentDestination(location.key, here));
	}, [authLost, tauri, location.key, here]);
	// 启动画面（lib/boot-splash.ts）：身份就绪、或确定显示失败页时交接。首页 / 认证卡片在 layout effect 里先把大品牌标
	// 接到自己的品牌标上（同一次提交里先于这里），其它页面在这里整体淡出；要跳登录页时留给登录卡片接
	const booting = me.isPending || (authLost && tauri);
	const holdsForm = useHasRegisteredUnsaved();
	const redirecting = authLost && !tauri && !holdsForm;
	useEffect(() => {
		if (!booting && !redirecting) releaseSplash();
	}, [booting, redirecting]);

	if (booting) {
		return (
			<div className="relative flex h-dvh items-center justify-center text-muted">
				<ChromeBar />
				<Spinner size={20} />
			</div>
		);
	}
	if (redirecting) {
		return (
			<Navigate
				to={`/login?next=${encodeURIComponent(intentDestination(location.key, here))}`}
				state={{ expired: authenticated }}
				replace
			/>
		);
	}
	// `me` 非鉴权失败：首次加载失败显示原因与重试；已有身份时后台重取失败不打断当前界面
	if (me.isError && !me.data) {
		return (
			<div className="relative flex h-dvh flex-col items-center justify-center gap-3 p-6">
				<ChromeBar />
				<ActionError step="meLoad" error={me.error} />
				<Button
					size="sm"
					busy={me.isFetching}
					onClick={() => void me.refetch()}
				>
					{t("actionError.retry")}
				</Button>
			</div>
		);
	}

	const expanded = bp === "expanded";
	const expandedFrame = expanded && !segments;
	// 展开态（非双段）：外层壁纸铺满整屏，统一按安全区与 8px 的大者留出四周外边距，左右卡片顶底齐平；
	// 卡片子树内通过 `.safe-consumed` 将 `--safe-*` 归零，避免重复让出安全区。
	// compact / medium / 双段：主区铺满整屏 bg-panel，自己让出顶部、右侧与（无常驻侧栏时的）左侧安全区；
	// 带 [data-safe-bleed] 的手机线程页由 index.css 清掉 pt-safe，让内容铺到状态栏下渐进模糊。
	const mainSafe = expandedFrame
		? "safe-consumed"
		: `pt-safe pr-safe ${sink || drawerMode || !shown ? "pl-safe" : ""}`;
	const main = (
		<main
			className={`flex h-full min-w-0 flex-1 flex-col ${mainSafe} ${expandedFrame ? "" : "bg-panel"}`}
		>
			<ShellChromeBar />
			<Suspense
				fallback={
					<div
						data-page-loading=""
						className="grid flex-1 place-items-center text-muted"
					>
						<Spinner size={20} />
					</div>
				}
			>
				<Outlet />
			</Suspense>
		</main>
	);
	// 侧栏玻璃离屏幕左、上、下缘 8px：左两角取同心半径（--side-r 在 macOS 26 壳里按窗口外框同心）
	const sidebarCorners = "dc-tl dc-bl [--dc-gap:0.5rem] [--dc-r:var(--side-r)]";
	const aside = (
		<>
			{!drawerMode && (
				// 外层只负责占位宽度与右侧 8px 缝；内层固定宽度，translate 与列宽同时长同缓动，
				// 右缘始终贴着列右缘，所以外层不必 overflow-hidden（那会裁掉玻璃的描边与投影）
				// 手机宽度本来就收起；样式同时按宽度隐藏：变窄的第一帧排版早于 JS，否则正文先被压窄折行，输入框的滚动位置跟着变
				<div
					inert={!shown}
					data-sidebar={shown ? "shown" : "collapsed"}
					className={`h-full shrink-0 max-[600px]:hidden transition-[width,margin-right] duration-[260ms] ease-out ${shown ? `${land ? "w-[calc(19rem+max(0.5rem,var(--safe-left)))]" : "w-64 lg:w-72"} ${expanded ? "mr-2" : ""}` : "mr-0 w-0"}`}
				>
					{/* 只动 translate、不动 opacity（opacity<1 会让玻璃的模糊在收起途中失效，见下面抽屉的注释）；多移出左侧外边距（含左安全区），完全藏住 */}
					<div
						className={`h-full transition-[translate] duration-[260ms] ease-out ${land ? "w-[calc(19rem+max(0.5rem,var(--safe-left)))]" : "w-64 lg:w-72"} ${
							expanded
								? ""
								: "pt-[max(0.5rem,var(--safe-top))] pr-2 pb-[max(0.5rem,var(--safe-bottom))] pl-[max(0.5rem,var(--safe-left))]"
						} ${shown ? "" : "-translate-x-[calc(100%+max(1rem,var(--safe-left)+0.5rem))]"}`}
					>
						<div
							data-docked=""
							className={`glass-sidebar safe-consumed h-full ${sidebarCorners}`}
						>
							<div aria-hidden className="sidebar-wash">
								<div className="sidebar-wash-bg shell-wash" />
							</div>
							{land ? <PhoneSidebar land /> : <Sidebar />}
						</div>
					</div>
				</div>
			)}
			{drawer.mounted && (
				<div className="fixed inset-0 z-40">
					{/* 背景整屏只做模糊、点击关闭；压暗在抽屉外壳的 .drawer-spot 外投影上，抽屉底下不压暗（否则玻璃透上来发灰） */}
					<button
						type="button"
						aria-label={t("common.close")}
						className={`absolute inset-0 backdrop-blur-sm transition-opacity duration-[260ms] ease-out ${drawer.shown ? "opacity-100" : "opacity-0"}`}
						onClick={() => uiStore.getState().setSidebar(false)}
					/>
					{/*
					 * 只动 translate、不动 opacity：opacity<1 的元素是 backdrop root，玻璃的 backdrop-filter 只能模糊它自己的内容，
					 * 滑入途中整块玻璃会变成「透明不模糊」、落位才突然糊上。滑出量多 1rem，阴影也完全移出屏外。
					 */}
					<div
						inert={!sidebarOpen}
						data-shown={drawer.shown ? "" : undefined}
						className={`drawer-spot ${sidebarCorners} absolute top-[max(0.5rem,var(--safe-top))] bottom-[max(0.5rem,var(--safe-bottom))] left-[max(0.5rem,var(--safe-left))] w-[min(85vw,20rem)] ${drawer.shown ? "translate-x-0" : "-translate-x-[calc(100%+max(1rem,var(--safe-left)+0.5rem))]"}`}
					>
						<div className={`glass-sidebar h-full ${sidebarCorners}`}>
							<Sidebar floating />
						</div>
					</div>
				</div>
			)}
		</>
	);
	// 各档共用同一棵树：<main> 与下面的浮层在 React 树里的位置不随断点变化，折叠屏折叠 / 展开（跨 600px）不重挂载页面
	return (
		<>
			<SinkLayout
				sink={sink}
				page={page}
				sidebar={page ? <PhoneSidebar /> : <Sidebar sink />}
				aside={aside}
				// 双段时不留外边距：线程页按段的视口坐标分窗格
				frame={`shell-wash flex h-dvh w-full overflow-hidden text-fg ${
					expandedFrame
						? "pt-[max(0.5rem,var(--safe-top))] pr-[max(0.5rem,var(--safe-right))] pb-[max(0.5rem,var(--safe-bottom))] pl-[max(0.5rem,var(--safe-left))]"
						: ""
				}`}
			>
				{main}
			</SinkLayout>
			<BottomDock />
			<NotificationToasts />
			<QuickAnswerHost />
			<UiOpenHost />
			<PaletteHost />
			<ThreadRowDialogs />
			<ShellDialogs />
			<IntakePicker />
			<ConsentDialog />
			<AiDataConsentGate />
			{/* iPhone Duo 竖栏：页头按钮与分区底栏竖排在系统给的一侧（各档同一个位置，不进 SinkLayout 的卡片与侧栏层） */}
			{rail && <Rail />}
		</>
	);
}
