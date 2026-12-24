#!/usr/bin/env bun
/**
 * 网页在真实控制面上的浏览器回归探针：页面、内容安全策略（CSP）与接口都由 Go 测试起的真实 orynd 提供（process 驱动的
 * orbd + fakeomp），用 Chromium 走完各功能，断言功能可用且全程没有 `securitypolicyviolation`、CSP 控制台报错与未捕获异常。
 *
 * 为什么不用 dev:mock：接口在页面里被 mock 接住，CSP 也只报告、不拦截（见 vite.csp.ts），以前更是没有 CSP，
 * `connect-src 'self'` 挡掉 `fetch(blob:)` 这类问题看不出来（T28 标注就这样漏过）。
 *
 * 用法（web/ 目录）：bun run probe:web-csp [-- <只跑名字含这个词的项>]
 * 前提：`make web`（orynd 嵌入 Web 产物）；协调宿主沙箱可用（同 `internal/server` 的协调对话用例）；装有 rg（内容搜索用）。
 * Chromium 取 $CHROMIUM，缺省 /usr/bin/chromium，没有时用 Playwright 自带的。
 * 本地反复调试：先 `ORYN_WEB_CSP_PROBE=<文件> ORYN_WEB_CSP_PROBE_HOLD=2h go test ./internal/server -run
 * '^TestWebCSPProbeServer$' -count=1 -timeout 3h` 留住控制面，再设 WEB_CSP_PROBE_ATTACH=<文件> 跑本脚本。
 */
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";
import { annotateScenarios } from "./web-csp/annotate.ts";
import {
	DESKTOP,
	Device,
	type Manifest,
	type Open,
	PHONE,
} from "./web-csp/device.ts";
import { draftScenarios } from "./web-csp/drafts.ts";
import { featureScenarios } from "./web-csp/features.ts";
import { redactionScenarios } from "./web-csp/redaction.ts";

const attach = process.env.WEB_CSP_PROBE_ATTACH;
const only = process.argv[2];
const repo = resolve(import.meta.dir, "../..");
const dir = mkdtempSync(join(tmpdir(), "oryn-web-csp-"));
const manifestPath = attach ?? join(dir, "manifest.json");

const server = attach
	? null
	: Bun.spawn(
			[
				"go",
				"test",
				"./internal/server/",
				"-run",
				"^TestWebCSPProbeServer$",
				"-count=1",
				"-timeout=35m",
				"-v",
			],
			{
				cwd: repo,
				env: {
					...process.env,
					ORYN_WEB_CSP_PROBE: manifestPath,
					// 要盖过全部场景的总时长（2026-12 约 10 分钟）；跑完时由 `m.done` 立即结束
					ORYN_WEB_CSP_PROBE_HOLD: "30m",
					// 沙箱不可用时报错，不许悄悄跳过
					ORYN_REQUIRE_SANDBOX: "1",
				},
				stdout: Bun.file(join(dir, "server.log")),
				stderr: "inherit",
			},
		);

async function waitManifest(): Promise<Manifest> {
	const deadline = Date.now() + 300_000;
	while (Date.now() < deadline) {
		if (existsSync(manifestPath))
			return JSON.parse(readFileSync(manifestPath, "utf8"));
		if (server && server.exitCode !== null) break;
		await Bun.sleep(200);
	}
	const log = server ? readFileSync(join(dir, "server.log"), "utf8") : "";
	throw new Error(`Go 探针服务没有就绪：\n${log.slice(-4000)}`);
}

const scenarios = [
	...annotateScenarios,
	...draftScenarios,
	...redactionScenarios(),
	...featureScenarios,
];
let failed = 0;
try {
	const m = await waitManifest();
	const sys = process.env.CHROMIUM ?? "/usr/bin/chromium";
	const browser = await chromium.launch({
		executablePath: existsSync(sys) ? sys : undefined,
	});
	for (const [label, options] of [
		["桌面", DESKTOP],
		["触屏", PHONE],
	] as const)
		for (const s of scenarios) {
			if (only && !`${label} ${s.name}`.includes(only)) continue;
			const devices: Device[] = [];
			const open: Open = async (deviceOptions) => {
				const d = await Device.open(browser, m, options, deviceOptions);
				d.page.setDefaultTimeout(15_000);
				devices.push(d);
				return d;
			};
			const errors: string[] = [];
			const started = Date.now();
			await s.run(open, m).catch((e: Error) =>
				// 调用日志里有请求头，不打印会话 Cookie
				errors.push(e.message.replace(/^.*cookie:.*$/gim, "")),
			);
			for (const d of devices) {
				errors.push(...new Set(d.problems));
				if (errors.length > 0)
					errors.push(`第 ${devices.indexOf(d) + 1} 台页面：${await d.seen()}`);
				if (errors.length > 0 && process.env.WEB_CSP_PROBE_SHOTS)
					await d.page
						.screenshot({
							path: join(
								process.env.WEB_CSP_PROBE_SHOTS,
								`${label}-${scenarios.indexOf(s)}-${devices.indexOf(d)}.png`,
							),
						})
						.catch(() => {});
				await d.context.close();
			}
			if (errors.length > 0) failed++;
			console.log(
				`${errors.length ? "FAIL" : "PASS"} ${label} ${s.name}（${((Date.now() - started) / 1000).toFixed(1)} 秒）${errors.map((e) => `\n     ${e}`).join("")}`,
			);
		}
	await browser.close();
	if (!attach) await fetch(m.done).catch(() => {});
} finally {
	if (server) {
		const code = await Promise.race([
			server.exited,
			Bun.sleep(20_000).then(() => null),
		]);
		if (code === null) server.kill();
	}
	rmSync(dir, { recursive: true, force: true });
}
console.log(failed ? `\n${failed} 项失败` : "\n全部通过");
process.exit(failed ? 1 : 0);
