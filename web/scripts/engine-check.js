// biome-ignore-all lint: ES5 经典脚本（旧内核也要能解析），不能用箭头函数、let/const
/*
 * 系统太旧的提示，仅 Web 生产入口（含匿名分享页 /s/）：由 vite.config.ts 的 bootAssets 接在 theme-init.js 后面，
 * 与它同一个文件、不多一次请求。最低支持 iOS / Safari 16.4（vite.target.ts），更早的引擎不认正则的向后断言，
 * 主模块整个解析失败，页面会一直停在启动画面。
 * 认得的引擎只多编译一条正则，不碰 DOM。样式只用旧引擎也认的写法，不取 index.css 里的变量（oklch、color-mix 太新）。
 */
(function () {
	try {
		new RegExp("(?<!a)b");
		return;
	} catch (e) {}

	var root = document.documentElement;
	var ua = navigator.userAgent || "";
	var host = window.__ORYN_HOST__;
	// 桌面 App 用的是系统自带的 WebKit，升级 Safari 没有用：macOS 13.3 起才是 16.4 的引擎
	var hint;
	if (/iPhone|iPod/.test(ua))
		hint = [
			"请升级到 iOS 16.4 或更新的系统",
			"Please update to iOS 16.4 or later",
		];
	// iPad 缺省报成 Mac，靠多点触控认出来
	else if (
		/iPad/.test(ua) ||
		(/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)
	)
		hint = [
			"请升级到 iPadOS 16.4 或更新的系统",
			"Please update to iPadOS 16.4 or later",
		];
	else if (host && host.platform === "macos")
		hint = [
			"请升级到 macOS 13.3 或更新的系统",
			"Please update to macOS 13.3 or later",
		];
	else if (host)
		hint = ["请升级系统后再打开 Oryn", "Please update your system to use Oryn"];
	else if (/Macintosh.*Version\/\S+ Safari\//.test(ua))
		hint = [
			"请把 Safari 更新到 16.4 或更新的版本",
			"Please update to Safari 16.4 or later",
		];
	else
		hint = [
			"请把浏览器更新到最新版本",
			"Please update your browser to the latest version",
		];

	var zh = /^zh/i.test(navigator.language || "");
	// 明暗已由 theme-init.js 定好；色值同 tokens.css 的 --panel 与 --text
	var dark = root.getAttribute("data-theme") === "dark";
	var paper = dark ? "#10161a" : "#fafdfe";
	var ink = dark ? "#e7ecef" : "#121a1e";

	// 脚本在 <head> 里，先藏掉启动画面、铺好底色：提示要等 body 才能插，晚一帧也不会闪一下启动画面
	var hide = document.createElement("style");
	hide.textContent = "#boot-splash{display:none!important}";
	document.head.appendChild(hide);
	root.style.background = paper;

	function show() {
		var box = document.createElement("div");
		box.id = "engine-outdated";
		box.setAttribute("role", "alert");
		box.lang = zh ? "zh-CN" : "en";
		// 整页居中
		box.style.cssText =
			"position:fixed;top:0;right:0;bottom:0;left:0;z-index:2147483647;" +
			"display:flex;flex-direction:column;align-items:center;justify-content:center;" +
			"box-sizing:border-box;padding:24px;text-align:center;" +
			"font:600 18px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;" +
			"background:" +
			paper +
			";color:" +
			ink;
		// 品牌标路径与 index.html 的启动画面相同
		box.innerHTML =
			'<svg viewBox="0 0 32 32" width="72" height="72" fill="currentColor" aria-hidden="true">' +
			'<path d="M20.1 4.52A12 12 0 1 0 20.1 27.48Z"/>' +
			'<path d="M24.5 4H25.9A1.1 1.1 0 0 1 27 5.1V26.9A1.1 1.1 0 0 1 25.9 28H24.5A1.1 1.1 0 0 1 23.4 26.9V5.1A1.1 1.1 0 0 1 24.5 4Z"/>' +
			"</svg>";
		var text = document.createElement("p");
		text.style.cssText = "margin:28px 0 0;max-width:22em";
		text.appendChild(document.createTextNode(hint[zh ? 0 : 1]));
		box.appendChild(text);
		document.body.appendChild(box);
		var bar = document.querySelector('meta[name="theme-color"]');
		if (bar) bar.setAttribute("content", paper);
	}

	// body 一插入就放上，不等主模块下载完
	if (document.body) return show();
	var watch = new MutationObserver(function () {
		if (!document.body) return;
		watch.disconnect();
		show();
	});
	watch.observe(root, { childList: true });
})();
