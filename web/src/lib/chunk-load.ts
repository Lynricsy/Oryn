/**
 * 识别按需加载的分块（动态 import）加载失败。
 *
 * 最常见的原因是页面版本落后于服务端：orynd 升级后内嵌的构建产物整体替换，旧哈希的分块不再存在，长时间不刷新的页面
 * （尤其是 macOS 客户端的常驻窗口）之后再打开某个标签或路由就会失败；也可能是网络中断。浏览器给的原文各不相同且难懂
 * （Safari「Importing a module script failed.」、Chromium「Failed to fetch dynamically imported module」），
 * 不按文字匹配：Vite 的预加载包装在每次动态 import 失败时先在 window 上派发 `vite:preloadError`（payload 即随后
 * 抛出的错误），这里记下这些错误对象，错误边界据此说明原因、请主人重新加载。不自动刷新：输入框里尚未发送的文字
 * 不持久化，刷新会丢。
 */

const chunkErrors = new WeakSet<object>();

/** 在 boot 最前面调用（早于路由分块预取），之后的动态 import 失败都会被记下。 */
export function installChunkLoadTracking() {
	window.addEventListener("vite:preloadError", (e) => {
		const { payload } = e as Event & { payload?: unknown };
		if (typeof payload === "object" && payload !== null)
			chunkErrors.add(payload);
	});
}

/** 该错误来自分块加载失败：重新加载页面即可恢复。 */
export function isChunkLoadError(error: unknown): boolean {
	return typeof error === "object" && error !== null && chunkErrors.has(error);
}
