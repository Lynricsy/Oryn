// @vitest-environment node
/**
 * 系统太旧的提示（engine-check.js）。用构建实际产出的入口页与启动脚本（vite.config.ts 的 bootAssets）在独立窗口里解析，
 * 漏接、接错顺序都会在这里失败。旧引擎用「编译向后断言就抛错」的 RegExp 模拟。
 */
import { readFileSync } from "node:fs";
import { JSDOM } from "jsdom";
import type { Plugin } from "vite";
import { describe, expect, it } from "vitest";
import config from "../vite.config.ts";

const UA = {
	iphone:
		"Mozilla/5.0 (iPhone; CPU iPhone OS 15_8 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/15.6 Mobile/15E148 Safari/604.1",
	mac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/15.6 Safari/605.1.15",
	macApp:
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)",
	firefox: "Mozilla/5.0 (Windows NT 10.0; rv:70.0) Gecko/20100101 Firefox/70.0",
};

/** 构建出的入口页与它引用的启动脚本。 */
function emitted() {
	const { plugins } = config({ command: "build", mode: "production" });
	const plugin = (plugins as unknown[])
		.flat(Number.POSITIVE_INFINITY)
		.find((p) => (p as Plugin | null)?.name === "oryn-boot-assets") as {
		generateBundle: (
			this: {
				emitFile: (file: { source: string }) => string;
				getFileName: () => string;
			},
			options: unknown,
			bundle: Record<string, { type: string; source: string }>,
		) => void;
	};
	let script = "";
	const html = {
		type: "asset",
		source: readFileSync(new URL("../index.html", import.meta.url), "utf8"),
	};
	plugin.generateBundle.call(
		{
			emitFile: (file) => {
				script = file.source;
				return "ref";
			},
			getFileName: () => "assets/startup.js",
		},
		{},
		{ "index.html": html },
	);
	return { script, html: html.source };
}

interface Device {
	old?: boolean;
	ua: string;
	lang?: string;
	touch?: number;
	host?: string;
	theme?: "light" | "dark";
}

/** 用这台设备打开入口页，返回解析完的文档。 */
async function open({
	old = true,
	ua,
	lang = "zh-CN",
	touch = 0,
	host,
	theme = "light",
}: Device): Promise<Document> {
	const { script, html } = emitted();
	const inline = html.replace(
		/<script src="\/assets\/startup\.js"([^>]*)>/,
		(_, attrs: string) => `<script${attrs}>${script}`,
	);
	expect(inline).not.toBe(html);
	const { window } = new JSDOM(inline, {
		url: "https://oryn.example.com/s/0123456789abcdef0123456789abcdef",
		runScripts: "dangerously",
		// biome-ignore lint/suspicious/noExplicitAny: 独立窗口的全局对象
		beforeParse(window: any) {
			for (const [key, value] of Object.entries({
				userAgent: ua,
				language: lang,
				maxTouchPoints: touch,
			}))
				Object.defineProperty(window.navigator, key, { value });
			if (host) window.__ORYN_HOST__ = { platform: host };
			window.localStorage.setItem("oryn.theme", `{"mode":"${theme}"}`);
			if (old)
				window.RegExp = class extends window.RegExp {
					constructor(pattern: string, flags?: string) {
						if (pattern.includes("(?<!"))
							throw new window.SyntaxError("invalid group specifier name");
						super(pattern, flags);
					}
				};
		},
	});
	await new Promise((resolve) => setTimeout(resolve));
	return window.document;
}

const notice = (doc: Document) => doc.getElementById("engine-outdated");

const splashShown = (doc: Document) => {
	const splash = doc.getElementById("boot-splash") as HTMLElement;
	return doc.defaultView?.getComputedStyle(splash).display !== "none";
};

describe("系统太旧的提示", () => {
	it.each<[string, Device, string]>([
		["iPhone", { ua: UA.iphone, touch: 5 }, "请升级到 iOS 16.4 或更新的系统"],
		["iPad", { ua: UA.mac, touch: 5 }, "请升级到 iPadOS 16.4 或更新的系统"],
		["Mac 上的 Safari", { ua: UA.mac }, "请把 Safari 更新到 16.4 或更新的版本"],
		[
			"macOS 桌面 App",
			{ ua: UA.macApp, host: "macos" },
			"请升级到 macOS 13.3 或更新的系统",
		],
		["其它浏览器", { ua: UA.firefox }, "请把浏览器更新到最新版本"],
		[
			"英文系统",
			{ ua: UA.iphone, touch: 5, lang: "en-US" },
			"Please update to iOS 16.4 or later",
		],
	])("%s：只说这台设备该升级什么", async (_, device, text) => {
		const doc = await open(device);
		const box = notice(doc);
		expect(box?.textContent).toBe(text);
		expect(box?.querySelector("svg")).not.toBeNull();
		expect(splashShown(doc)).toBe(false);
	});

	it("跟随 App 里选的深浅色", async () => {
		const paper = async (theme: "light" | "dark") =>
			notice(await open({ ua: UA.iphone, theme }))?.style.backgroundColor;
		expect(await paper("dark")).toBe("rgb(16, 22, 26)");
		expect(await paper("light")).toBe("rgb(250, 253, 254)");
	});

	it("认得向后断言的引擎：页面里什么都不加", async () => {
		const doc = await open({ old: false, ua: UA.iphone });
		expect(notice(doc)).toBeNull();
		expect(splashShown(doc)).toBe(true);
		expect([...doc.body.children].map((e) => e.id || e.tagName)).toEqual([
			"root",
			"boot-splash",
			"SCRIPT",
		]);
	});

	it("启动脚本排在主模块之前，同步执行", () => {
		const { html } = emitted();
		const tag = /<script src="\/assets\/startup\.js"[^>]*>/.exec(html);
		expect(tag?.[0]).not.toMatch(/\b(async|defer|type=)/);
		expect(tag?.index).toBeLessThan(html.indexOf('<script type="module"'));
	});
});
