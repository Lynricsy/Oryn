/** 仅 Web 生产入口。与主题脚本一起执行，抢在主模块下载、解析之前发起首屏请求。 */
(() => {
	const script = document.currentScript;
	const path = location.pathname;
	if (
		script.hasAttribute("data-auth") &&
		!/^\/(?:login|setup|pair|s)(?:\/|$)/i.test(path)
	) {
		const controller = new AbortController();
		const timeout = setTimeout(() => controller.abort(), 15000);
		const request = fetch("/api/v1/me", { signal: controller.signal }).finally(
			() => clearTimeout(timeout),
		);
		// 主模块加载失败或较慢时也不产生未处理的拒绝；错误仍交给原查询逻辑。
		request.catch(() => {});
		window.__ORYN_BOOT_ME__ = request;
	}
	const route = /^\/t\//.test(path)
		? "thread"
		: /^\/space\//.test(path)
			? "space"
			: /^\/assistant\/rooms\//.test(path)
				? "room"
				: /^\/assistant(?:\/|$)/.test(path) && !/\/computer\/?$/.test(path)
					? "assistant"
					: /^\/settings(?:\/|$)/.test(path)
						? "settings"
						: /^\/stats(?:\/|$)/.test(path)
							? "stats"
							: null;
	if (!route) return;
	const assets = script.dataset[route];
	if (!assets) return;
	for (const asset of assets.split(" ")) {
		const link = document.createElement("link");
		link.rel = asset.endsWith(".css") ? "preload" : "modulepreload";
		if (link.rel === "preload") link.as = "style";
		link.crossOrigin = "anonymous";
		link.href = `/${asset}`;
		document.head.append(link);
	}
})();
