#!/usr/bin/env bun
/**
 * 网页在真实控制面上的浏览器回归探针：页面、内容安全策略（CSP）与接口都由 Go 测试起的真实 orynd 提供（process 驱动的
 * orbd + fakeomp），用 Chromium 走完各功能，断言功能可用且全程没有 `securitypolicyviolation`、CSP 控制台报错与未捕获异常。
 *
 * 为什么不用 dev:mock：那里的页面由 Vite 提供，接口在页面里被 mock 接住，`connect-src 'self'` 挡掉 `fetch(blob:)`
 * 这类问题完全看不出来（T28 标注就这样漏过）。
 *
 * 用法（web/ 目录）：bun run probe:web-csp [-- <只跑名字含这个词的项>]
 * 前提：`make web`（orynd 嵌入 Web 产物）；协调宿主沙箱可用（同 `internal/server` 的协调对话用例）。
 * Chromium 取 $CHROMIUM，缺省 /usr/bin/chromium，没有时用 Playwright 自带的。
 * 本地反复调试：先 `ORYN_WEB_CSP_PROBE=<文件> ORYN_WEB_CSP_PROBE_HOLD=2h go test ./internal/server -run
 * '^TestWebCSPProbeServer$' -count=1 -timeout 3h` 留住控制面，再设 WEB_CSP_PROBE_ATTACH=<文件> 跑本脚本。
 */
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import {
	type Browser,
	type BrowserContext,
	type BrowserContextOptions,
	chromium,
	type Page,
} from "playwright-core";
import { redactionScenarios } from "./redaction-scenarios";

export interface Manifest {
	url: string;
	session: string;
	orb: string;
	space: string;
	/** orb 的家目录：agent 的会话文件与投递下来的附件 */
	home: string;
	done: string;
}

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
				"-v",
			],
			{
				cwd: repo,
				env: {
					...process.env,
					ORYN_WEB_CSP_PROBE: manifestPath,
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

declare global {
	interface Window {
		/** 页面把 CSP 违规报给探针（`exposeFunction`）。 */
		__cspViolation(violation: string): void;
	}
}

function assert(ok: unknown, why: string): asserts ok {
	if (!ok) throw new Error(why);
}

const DESKTOP: BrowserContextOptions = {
	viewport: { width: 1440, height: 900 },
};
const PHONE: BrowserContextOptions = {
	viewport: { width: 390, height: 844 },
	hasTouch: true,
	isMobile: true,
	deviceScaleFactor: 2,
};

/** 一台「设备」：独立存储的浏览器上下文。页面上的 CSP 违规与未捕获异常都记进 `problems`。 */
export class Device {
	readonly problems: string[] = [];
	private constructor(
		readonly m: Manifest,
		readonly context: BrowserContext,
		readonly page: Page,
	) {}

	static async open(
		browser: Browser,
		m: Manifest,
		options: BrowserContextOptions,
	): Promise<Device> {
		const context = await browser.newContext({
			locale: "zh-CN",
			acceptDownloads: true,
			...options,
		});
		await context.addCookies([
			{
				name: "__Host-oryn_session",
				value: m.session,
				url: m.url.replace("http:", "https:"),
				secure: true,
				httpOnly: true,
				sameSite: "Lax",
			},
		]);
		const page = await context.newPage();
		const d = new Device(m, context, page);
		await context.exposeFunction("__cspViolation", (v: string) =>
			d.problems.push(`CSP 违规 ${v}`),
		);
		await context.addInitScript(() => {
			addEventListener("securitypolicyviolation", (e) => {
				window.__cspViolation(
					`${e.effectiveDirective} ← ${e.blockedURI}（${e.sourceFile}）`,
				);
			});
		});
		context.on("console", (msg) => {
			if (msg.type() === "error" && /Content Security Policy/i.test(msg.text()))
				d.problems.push(`CSP 控制台报错：${msg.text().slice(0, 200)}`);
		});
		context.on("weberror", (e) =>
			d.problems.push(`未捕获异常：${e.error().message.slice(0, 200)}`),
		);
		return d;
	}

	async goto(path: string) {
		await this.page.goto(`${this.m.url}${path}`);
	}

	/** 以同一个会话调接口（变更类请求带 CSRF 头）。 */
	async api<T>(method: string, path: string, body: unknown): Promise<T> {
		const raw = Buffer.isBuffer(body);
		const res = await this.context.request.fetch(this.m.url + path, {
			method,
			headers: {
				Origin: this.m.url,
				"X-Oryn-CSRF": "1",
				...(raw ? { "Content-Type": "application/octet-stream" } : {}),
			},
			data: body,
		});
		assert(res.ok(), `${method} ${path}：${res.status()} ${await res.text()}`);
		return (await res.json()) as T;
	}

	/** 在探针的 orb 上开一个新线程，各项之间的草稿与对话互不影响。 */
	async newThread(): Promise<string> {
		const res = await this.api<{ thread: { id: string } }>(
			"POST",
			"/api/v1/threads",
			{ prompt: "probe", executor: { kind: "orb", orbId: this.m.orb } },
		);
		return res.thread.id;
	}

	button(name: string | RegExp) {
		return this.page.getByRole("button", { name });
	}
}

/** 在页面里画一张白底、左上角有红块的 PNG。 */
async function samplePng(page: Page, w: number, h: number): Promise<Buffer> {
	const b64 = await page.evaluate(
		([w, h]) => {
			const c = document.createElement("canvas");
			c.width = w;
			c.height = h;
			const x = c.getContext("2d");
			if (!x) throw new Error("no 2d canvas");
			x.fillStyle = "#fff";
			x.fillRect(0, 0, w, h);
			x.fillStyle = "#f00";
			x.fillRect(0, 0, 60, 60);
			return c.toDataURL("image/png").split(",")[1] ?? "";
		},
		[w, h] as const,
	);
	return Buffer.from(b64, "base64");
}

interface Pixels {
	width: number;
	height: number;
	at: number[][];
}

/** 在浏览器里解码图片，读几个像素（坐标是 0–1 的比例）。 */
function pixels(
	page: Page,
	bytes: Buffer,
	points: readonly (readonly [number, number])[],
): Promise<Pixels> {
	return page.evaluate(
		async ([b64, points]) => {
			const bin = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
			const bmp = await createImageBitmap(new Blob([bin]));
			const c = document.createElement("canvas");
			c.width = bmp.width;
			c.height = bmp.height;
			const x = c.getContext("2d");
			if (!x) throw new Error("no 2d canvas");
			x.drawImage(bmp, 0, 0);
			return {
				width: bmp.width,
				height: bmp.height,
				at: points.map(([px, py]) => [
					...x.getImageData(
						Math.floor(px * bmp.width),
						Math.floor(py * bmp.height),
						1,
						1,
					).data,
				]),
			};
		},
		[bytes.toString("base64"), points] as const,
	);
}

/** 在标注画布上按比例坐标拖一下。 */
async function dragOn(
	page: Page,
	from: readonly [number, number],
	to: readonly [number, number],
) {
	const canvas = page.getByTestId("annotator-canvas");
	await canvas.scrollIntoViewIfNeeded();
	const box = await canvas.boundingBox();
	assert(box, "标注画布没有显示");
	const at = (p: readonly [number, number]) =>
		[box.x + p[0] * box.width, box.y + p[1] * box.height] as const;
	await page.mouse.move(...at(from));
	await page.mouse.down();
	await page.mouse.move(...at(to), { steps: 4 });
	await page.mouse.up();
}

const NAME = "shot.png";
const COPY = "shot-annotated.png";

async function attachImage(d: Device) {
	const input = d.page.getByTestId("attach-file-input").first();
	await input.waitFor({ state: "attached" });
	await input.setInputFiles({
		name: NAME,
		mimeType: "image/png",
		buffer: await samplePng(d.page, 400, 300),
	});
	await d.button(`标注 ${NAME}`).waitFor();
}

/** 等上传好的附件随草稿同步到服务端：刷新的页面与另一台设备从那里取。 */
async function draftSynced(d: Device, thread: string) {
	const url = `${d.m.url}/api/v1/threads/${thread}/composer-draft`;
	for (let i = 0; i < 75; i++) {
		const text = await (await d.context.request.get(url)).text();
		if (/"attachment\\?":/.test(text)) return;
		await Bun.sleep(200);
	}
	throw new Error("附件没有随草稿同步到服务端");
}

/** 裁掉四周一成、画箭头、把左上四分之一打码，点「完成」。 */
async function annotate(d: Device) {
	const canvas = d.page.getByTestId("annotator-canvas");
	const alert = d.page.getByRole("dialog").getByRole("alert");
	await canvas.or(alert).first().waitFor();
	if (await alert.isVisible())
		throw new Error(`标注没有打开：${await alert.textContent()}`);
	const tool = (name: string) =>
		d.page
			.getByRole("toolbar", { name: "标注工具" })
			.getByRole("button", { name })
			.click();
	await tool("裁剪");
	await dragOn(d.page, [0.1, 0.1], [0.9, 0.9]);
	await tool("箭头");
	await dragOn(d.page, [0.6, 0.9], [0.9, 0.6]);
	await tool("打码");
	await dragOn(d.page, [0, 0], [0.5, 0.5]);
	await d.page
		.getByRole("dialog")
		.getByRole("button", { name: "完成" })
		.click();
	await canvas.waitFor({ state: "detached" });
}

async function closeAnnotator(d: Device) {
	await d.page
		.getByRole("dialog")
		.getByRole("button", { name: "取消" })
		.click();
}

/** 发送，返回浏览器真正发给服务端的那一帧。 */
async function send(d: Device, text: string): Promise<string> {
	const sent = Promise.withResolvers<string>();
	const cdp = await d.context.newCDPSession(d.page);
	await cdp.send("Network.enable");
	cdp.on("Network.webSocketFrameSent", (e) => {
		if (e.response.payloadData.includes(text))
			sent.resolve(e.response.payloadData);
	});
	const box = d.page.locator("textarea").first();
	await box.click();
	await box.press("End");
	await box.pressSequentially(text);
	await d.button(/^发送/).last().click();
	const timeout = Bun.sleep(15_000).then(() => {
		throw new Error("没有发出消息");
	});
	const frame = await Promise.race([sent.promise, timeout]);
	await cdp.detach();
	// 线程附件的说明里有「unless asked」，fakeomp 见到 ask 就弹选择框：选一项，让回合结束
	if (frame.includes('"orynAttachments"')) await d.button("alpha").click();
	await d.button(/^发送/).last().waitFor();
	return frame;
}

/** 服务端收下的图：内联副本与附件都必须是打过码的那份，且没有原图。 */
async function checkSent(d: Device, frame: string) {
	const images = [...frame.matchAll(/"data":"([A-Za-z0-9+/=]{40,})"/g)].map(
		(m) => Buffer.from(m[1] ?? "", "base64"),
	);
	const ids =
		/"(?:orynAttachments|orynFiles)":(\[[^\]]*\])/.exec(frame)?.[1] ?? "[]";
	const library = frame.includes('"orynFiles"');
	for (const id of JSON.parse(ids) as string[]) {
		const url = library
			? `/api/v1/assistant/files/${id}/content`
			: `/api/v1/attachments/${id}/content`;
		const res = await d.context.request.get(d.m.url + url);
		assert(res.ok(), `读不到发出的附件 ${id}：HTTP ${res.status()}`);
		images.push(await res.body());
	}
	assert(images.length > 0, "发出的消息里没有图片");
	for (const bytes of images) {
		const p = await pixels(d.page, bytes, [
			[0.02, 0.02],
			[0.25, 0.25],
			[0.25, 0.75],
		]);
		const [corner, block, plain] = p.at;
		assert(
			Math.abs(p.width - 320) <= 4 && Math.abs(p.height - 240) <= 4,
			`发出的图没有裁剪：${p.width}×${p.height}`,
		);
		for (const c of [corner, block])
			assert(
				c && Math.max(...c.slice(0, 3)) < 40 && c[3] === 255,
				`打码处不是不透明的实色：${c}`,
			);
		assert(plain && Math.min(...plain.slice(0, 3)) > 200, `画面不对：${plain}`);
	}
}

export interface Scenario {
	name: string;
	run(open: () => Promise<Device>, m: Manifest): Promise<void>;
}

const scenarios: Scenario[] = [
	{
		name: "标注：刚上传、没刷新过的图片，再标注聊天里的那张",
		async run(open) {
			const d = await open();
			await d.goto(`/t/${await d.newThread()}`);
			await attachImage(d);
			await d.button(`标注 ${NAME}`).click();
			await annotate(d);
			await d.button(`标注 ${COPY}`).waitFor();
			await checkSent(d, await send(d, "fresh"));

			await d.page.locator("main img").last().click();
			await d.button("标注副本").click();
			await annotate(d);
			await d
				.button(`标注 ${NAME.replace(".png", "-annotated-annotated.png")}`)
				.waitFor();
		},
	},
	{
		name: "标注：刷新后、另一台设备传来的图片",
		async run(open) {
			const a = await open();
			const thread = await a.newThread();
			await a.goto(`/t/${thread}`);
			await attachImage(a);
			await draftSynced(a, thread);
			await a.page.reload();
			await a.button(`标注 ${NAME}`).click();
			await a.page.getByTestId("annotator-canvas").waitFor();
			await closeAnnotator(a);

			const b = await open();
			// 读不到图：说明原因，「完成」点不动，原图还在草稿里、没有被换掉
			const content = "**/api/v1/attachments/*/content*";
			await b.context.route(content, (r) => r.fulfill({ status: 502 }));
			await b.goto(`/t/${thread}`);
			await b.button(`标注 ${NAME}`).click();
			const dialog = b.page.getByRole("dialog");
			await dialog.getByRole("alert").waitFor();
			const why = await dialog.getByRole("alert").textContent();
			assert(why?.includes("502"), `没有说明读取失败的原因：${why}`);
			assert(
				await dialog.getByRole("button", { name: "完成" }).isDisabled(),
				"图没读到时仍可以点「完成」",
			);
			await closeAnnotator(b);
			await b.context.unroute(content);

			await b.button(`标注 ${NAME}`).click();
			await annotate(b);
			await checkSent(b, await send(b, "other"));
		},
	},
	{
		name: "标注：文件库里的图片（Space 对话）",
		async run(open, m) {
			const d = await open();
			// 协调对话里能内联的图片不进文件库；库里的图片经草稿放进输入区（分享到助手、内联预算用完时就是这样）
			const file = await d.api<{ id: string }>(
				"POST",
				`/api/v1/assistant/files?name=${NAME}&threadId=${m.space}`,
				await samplePng(d.page, 400, 300),
			);
			const { rev } = await d.api<{ rev: number }>(
				"GET",
				`/api/v1/threads/${m.space}/composer-draft`,
				undefined,
			);
			const item = {
				key: `lib-${rev}`,
				name: NAME,
				size: 1,
				libraryFile: file,
			};
			await d.api("PUT", `/api/v1/threads/${m.space}/composer-draft`, {
				baseRev: rev,
				device: "csp-probe",
				text: "",
				state: JSON.stringify({ attachments: [item], tokens: [] }),
			});
			await d.goto(`/t/${m.space}`);
			await d.button(`标注 ${NAME}`).click();
			await annotate(d);
			await checkSent(d, await send(d, "library"));
		},
	},
	...redactionScenarios({ dragOn }),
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
			const open = async () => {
				const d = await Device.open(browser, m, options);
				d.page.setDefaultTimeout(15_000);
				devices.push(d);
				return d;
			};
			const errors: string[] = [];
			const started = Date.now();
			await s.run(open, m).catch((e: Error) => errors.push(e.message));
			for (const d of devices) {
				errors.push(...new Set(d.problems));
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
