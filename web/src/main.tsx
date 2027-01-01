import "./lib/old-safari";
// 字标「Oryn」专用；按 unicode-range 只会下载 latin 分片
import "@fontsource-variable/fraunces/opsz.css";
import "@fontsource-variable/jetbrains-mono/index.css";
import "@fontsource-variable/mona-sans/index.css";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { App } from "./App";
import { fetchMe, qk } from "./api/queries";
import { LeaveGuard } from "./components/layout/LeaveGuard";
import { ensureInitialLocale } from "./i18n";
import { installChunkLoadTracking } from "./lib/chunk-load";
import { installVisibilityTracking } from "./lib/clock";
import { installContextMenu } from "./lib/context-menu/dispatch";
import { installDeviceCorners } from "./lib/device-corners";
import { installDownloadNotice } from "./lib/download-notice";
import { installFloatSurface } from "./lib/float-surface";
import { host } from "./lib/host";
import { retryQuery } from "./lib/query-retry";
import { quickHost } from "./lib/quick-host";
import { installRail } from "./lib/rail";
import { installSquircle } from "./lib/squircle";
import { installNoFocusZoom, installViewportTracking } from "./lib/viewport";
import { preloadRouteForPath } from "./routes/preload";
import { installAskSessionGuard } from "./state/ask-session";
import { installTheme } from "./state/theme";

declare global {
	interface Window {
		__ORYN_BOOT_ME__?: Promise<Response>;
	}
}

const PUBLIC_PATH = /^\/(?:login|setup|pair|s)(?:\/|$)/i;

async function boot() {
	const root = document.getElementById("root");
	if (!root) throw new Error("缺少 #root 挂载点");
	// 早于下面的分块预取：动态 import 失败（多半是页面版本落后于服务端）由错误边界说明原因
	installChunkLoadTracking();
	// CJK 字体表（101KB @font-face 规则）异步加载，不阻塞 #boot-splash 首绘
	void import("@fontsource-variable/noto-sans-sc/index.css");
	// 直达懒加载路由（如 /t/:id、/stats/*）时在 boot 顶部即并行预取目标分块，避免等鉴权后再发串行瀑布
	const pathname = window.location.pathname;
	preloadRouteForPath(pathname);
	// mock 模式（VITE_MOCK=1）：浏览器内假 REST + 假 WebSocket，回放 fakeomp 风格的帧序列；生产构建会剔除此分支
	if (import.meta.env.VITE_MOCK === "1") {
		const { installMock } = await import("./mock");
		installMock();
	}
	const queryClient = new QueryClient({
		defaultOptions: {
			queries: { refetchOnWindowFocus: false, retry: retryQuery },
		},
	});
	// 与 squircle / 词典加载并行提前发起身份查询，让 AppShell 挂载时身份已就绪或已在途
	if (!PUBLIC_PATH.test(pathname)) {
		// 只把首个请求交给原 REST 客户端解析（含 401 广播）；后续重取绝不复用启动应答。
		const initial = window.__ORYN_BOOT_ME__;
		delete window.__ORYN_BOOT_ME__;
		void queryClient.prefetchQuery({
			queryKey: qk.me,
			queryFn: () => fetchMe(initial),
			retry: false,
			staleTime: 60_000,
		});
	}
	installVisibilityTracking();
	installAskSessionGuard();
	installViewportTracking();
	// iOS：聚焦小字号输入框不自动放大整页（放大后常不缩回，页面停在平移状态）
	installNoFocusZoom();
	// 统一上下文菜单：右键 / 菜单键 / 长按（lib/context-menu）
	installContextMenu();
	// 点下载立刻有提示；桌面壳另报开始 / 完成 / 失败（lib/download-notice）
	installDownloadNotice(window);
	// 移动壳：贴边浮层的圆角与屏幕圆角同心（其它宿主无操作）
	installDeviceCorners(host, document.documentElement);
	// iPhone Duo：系统竖栏的一侧与竖栏之外的安全区（其它宿主不发事件）
	installRail(host, document.documentElement);
	installTheme();
	// 快速提问小窗：透明窗口、半透明令牌与圆角（覆盖主题写下的明暗，见 lib/float-surface.ts）
	if (quickHost) installFloatSurface(quickHost.surface);
	// 不支持 corner-shape 的引擎与英文词典并行等待，避免首屏闪烁
	await Promise.all([installSquircle(), ensureInitialLocale()]);
	createRoot(root).render(
		<StrictMode>
			<QueryClientProvider client={queryClient}>
				<BrowserRouter>
					<LeaveGuard>
						<App />
					</LeaveGuard>
				</BrowserRouter>
			</QueryClientProvider>
		</StrictMode>,
	);
}

void boot();
