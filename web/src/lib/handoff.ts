/**
 * 跨设备接力（Handoff，M52 计划 5.3）：AppShell 在路由变化时把当前页面交给壳（`host.setActivity`），
 * iOS 与 macOS 的壳发布 `NSUserActivity`，`webpageURL` = 已配对服务器的 origin + 这里给的路径。
 * 只跟本机有关的页面不接力：分享进来的中转页 `/intake`（内容在本机的 Cache Storage 里）、设置（桌面、通知、设备等多是本机的）。
 */
import type { HostActivity } from "./host";

const LOCAL_ONLY = /^\/(?:intake|settings)(?:\/|$)/;

/** 线程页 `/t/<id>`（含 Bot 线程的 `/assistant/b/<botId>/t/<id>`）的线程 id（取标题用）；其它页面为 null。 */
export function handoffThreadId(pathname: string): string | null {
	const m = /^(?:\/assistant\/b\/[^/]+)?\/t\/([^/]+)\/?$/.exec(pathname);
	if (!m?.[1]) return null;
	try {
		return decodeURIComponent(m[1]);
	} catch {
		return null;
	}
}

/** `path` 是站内路径加查询串；不接力的页面为 null。 */
export function handoffActivity(
	pathname: string,
	search: string,
	title: string,
): HostActivity | null {
	if (LOCAL_ONLY.test(pathname)) return null;
	return { path: pathname + search, title };
}
