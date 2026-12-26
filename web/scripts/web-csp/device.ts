/** 真实控制面探针（scripts/web-csp-probe.ts）的公用部分：一台「设备」、断言与图片工具。 */
import type {
	Browser,
	BrowserContext,
	BrowserContextOptions,
	Page,
} from "playwright-core";

export interface Manifest {
	url: string;
	session: string;
	orb: string;
	space: string;
	/** orb 的家目录：agent 的会话文件与投递下来的附件 */
	home: string;
	done: string;
}

export interface Scenario {
	name: string;
	run(open: Open, m: Manifest): Promise<void>;
}

declare global {
	interface Window {
		/** 页面把 CSP 违规报给探针（`exposeFunction`）。 */
		__cspViolation(violation: string): void;
	}
}

export function assert(ok: unknown, why: string): asserts ok {
	if (!ok) throw new Error(why);
}

export const DESKTOP: BrowserContextOptions = {
	viewport: { width: 1440, height: 900 },
};
/** 不模拟 2 倍像素密度：那时 Chromium 把触点送不进跨进程的 artifact 帧。 */
export const PHONE: BrowserContextOptions = {
	viewport: { width: 390, height: 844 },
	hasTouch: true,
	isMobile: true,
};

export interface DeviceOptions {
	/** 显示通知横幅。缺省不显示：别的场景留下的线程随时会弹一条，手机上盖住顶栏的按钮，6 秒后自己消失。 */
	banners?: boolean;
}

export type Open = (options?: DeviceOptions) => Promise<Device>;

/** 一台「设备」：独立存储的浏览器上下文。页面上的 CSP 违规与未捕获异常都记进 `problems`。 */
export class Device {
	readonly problems: string[] = [];
	private constructor(
		readonly m: Manifest,
		readonly context: BrowserContext,
		readonly page: Page,
		readonly touch: boolean,
	) {}

	static async open(
		browser: Browser,
		m: Manifest,
		options: BrowserContextOptions,
		{ banners = false }: DeviceOptions = {},
	): Promise<Device> {
		const context = await browser.newContext({
			locale: "zh-CN",
			acceptDownloads: true,
			...options,
		});
		// 手机上没在写时附件收成一个数：这里查的是每个附件，像主人那样点开
		if (options.hasTouch)
			await context.addInitScript(() => {
				const open = () => {
					if (!document.querySelector("[role=dialog]"))
						document
							.querySelector<HTMLElement>("[data-testid=composer-carried]")
							?.click();
				};
				new MutationObserver(open).observe(document, {
					childList: true,
					subtree: true,
				});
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
		const d = new Device(m, context, page, options.hasTouch === true);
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
		if (!banners)
			await context.addInitScript(() => {
				// 可构造样式表不经 style-src，页面的 CSP 照原样生效
				const sheet = new CSSStyleSheet();
				sheet.replaceSync("#toast-layer-notify { display: none }");
				document.adoptedStyleSheets.push(sheet);
			});
		return d;
	}

	async goto(path: string) {
		await this.page.goto(`${this.m.url}${path}`);
	}

	get #headers() {
		return { Origin: this.m.url, "X-Oryn-CSRF": "1" };
	}

	/** 以同一个会话调接口（变更类请求带 CSRF 头）。 */
	async api<T>(method: string, path: string, body: unknown): Promise<T> {
		const raw = Buffer.isBuffer(body);
		const res = await this.context.request.fetch(this.m.url + path, {
			method,
			headers: {
				...this.#headers,
				...(raw ? { "Content-Type": "application/octet-stream" } : {}),
			},
			data: body,
		});
		assert(res.ok(), `${method} ${path}：${res.status()} ${await res.text()}`);
		return (await res.json()) as T;
	}

	/** 导入一组文件成为网页 artifact。 */
	async importArtifact(
		name: string,
		files: Record<string, Buffer | string>,
	): Promise<{ id: string }> {
		const multipart = Object.fromEntries(
			Object.entries(files).map(([path, bytes]) => [
				path,
				{
					name: path,
					mimeType: "application/octet-stream",
					buffer: Buffer.from(bytes),
				},
			]),
		);
		const res = await this.context.request.post(
			`${this.m.url}/api/v1/artifacts/import?name=${name}`,
			{ headers: this.#headers, multipart },
		);
		assert(res.ok(), `导入 artifact：${res.status()} ${await res.text()}`);
		return res.json();
	}

	/** 在探针的 orb 上开一个新线程，各项之间的草稿与对话互不影响。 */
	async newThread(prompt = "probe"): Promise<string> {
		const res = await this.api<{ thread: { id: string } }>(
			"POST",
			"/api/v1/threads",
			{ prompt, executor: { kind: "orb", orbId: this.m.orb } },
		);
		return res.thread.id;
	}

	/** 页面此刻的地址、输入框里的字与显示着的提示，失败时写进日志：消息停在哪一步要靠它分辨。 */
	async seen(): Promise<string> {
		return this.page
			.evaluate(() => {
				const notes = [
					...document.querySelectorAll("[role=alert], [role=status]"),
				]
					.filter((e) => e.checkVisibility())
					.map((e) => e.textContent.trim())
					.filter(Boolean);
				return JSON.stringify({
					path: location.pathname,
					input: document.querySelector("textarea")?.value,
					notes,
				});
			})
			.catch((e: Error) => `读不到（${e.message.split("\n")[0]}）`);
	}

	button(name: string | RegExp) {
		return this.page.getByRole("button", { name });
	}
}

/** 在页面里画一张白底、左上角有红块的 PNG。 */
export async function samplePng(
	page: Page,
	w: number,
	h: number,
): Promise<Buffer> {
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

export interface Pixels {
	width: number;
	height: number;
	at: number[][];
}

/** 在浏览器里解码图片，读几个像素（坐标是 0–1 的比例）。 */
export function pixels(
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
