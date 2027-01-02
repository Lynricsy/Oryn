/**
 * 真实浏览器回归用例（e2e/regress）：焦点、输入法、滚动、沙箱帧重载这些 jsdom 测不出来的行为。
 * dev:mock 的 vite + Chromium，桌面与 390×844 触屏各跑一遍；布局用例（`WEBKIT`）另在 WebKit 里跑（桌面 App、Safari 的内核）。
 * CI 在 `browser-regress` 按项目分组跑。
 *
 *   bun run test:browser                          # 全部
 *   bun run test:browser editor-jump --repeat-each=5
 *   REGRESS_WEB=<别的 worktree>/web bun run test:browser   # 拿现在的用例跑另一份代码
 */
import { existsSync } from "node:fs";
import { defineConfig, devices } from "@playwright/test";

const PORT = 5296;
const chromium = process.env.CHROMIUM ?? "/usr/bin/chromium";

/** 两种内核布局不同、都要跑的用例 */
const WEBKIT = [
	"artifact-pick.e2e.ts",
	"artifact-swap.e2e.ts",
	"artifact-tap.e2e.ts",
	"ask-footer.e2e.ts",
	"ask-undo.e2e.ts",
	"ask-pictures.e2e.ts",
	"brand-row.e2e.ts",
	"computer-entry.e2e.ts",
	"float-dialog.e2e.ts",
	"fold-motion.e2e.ts",
	"follow-end.e2e.ts",
	"home-send.e2e.ts",
	"inbox-keys.e2e.ts",
	"lightbox-fit.e2e.ts",
	"long-io.e2e.ts",
	"project-settings.e2e.ts",
	"public-confirm.e2e.ts",
	"rail-ask.e2e.ts",
	"scroll-up.e2e.ts",
	"step-head.e2e.ts",
	"touch-stall.e2e.ts",
	"title-menu.e2e.ts",
	"toast-dialog.e2e.ts",
];
const touch = {
	viewport: { width: 390, height: 844 },
	isMobile: true,
	hasTouch: true,
	// Chromium 模拟 2 倍屏时，进程外的沙箱帧收不到指针事件
	deviceScaleFactor: 1,
};

export default defineConfig({
	testDir: "e2e/regress",
	testMatch: "*.e2e.ts",
	fullyParallel: true,
	forbidOnly: true,
	// 不重试：偶发失败要当场暴露
	retries: 0,
	workers: 2,
	timeout: 60_000,
	expect: { timeout: 10_000 },
	outputDir: "test-results/regress",
	reporter: "list",
	use: {
		...devices["Desktop Chrome"],
		baseURL: `http://127.0.0.1:${PORT}`,
		locale: "zh-CN",
		timezoneId: "Asia/Shanghai",
		trace: "retain-on-failure",
		screenshot: process.env.CI ? "only-on-failure" : "off",
		// 没有系统 Chromium 时用 Playwright 自带的
		launchOptions: existsSync(chromium) ? { executablePath: chromium } : {},
	},
	projects: [
		{ name: "desktop", use: { viewport: { width: 1366, height: 768 } } },
		{ name: "touch", use: touch },
		{
			name: "webkit-desktop",
			testMatch: WEBKIT,
			use: { ...devices["Desktop Safari"], launchOptions: {} },
		},
		{
			name: "webkit-touch",
			testMatch: WEBKIT,
			use: { ...devices["Desktop Safari"], ...touch, launchOptions: {} },
		},
	],
	webServer: {
		command: `bunx vite --port ${PORT} --strictPort --host 127.0.0.1`,
		cwd: process.env.REGRESS_WEB ?? ".",
		env: { VITE_MOCK: "1" },
		url: `http://127.0.0.1:${PORT}/`,
		timeout: 60_000,
	},
});
