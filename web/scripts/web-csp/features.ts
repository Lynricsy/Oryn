/**
 * 其余功能在真实控制面上的通查：文件预览（解码器、worker、wasm、字体）、工具卡片与视图、导出下载、改动、终端、
 * 快速打开、内容搜索、命令面板、进程排行、快答、artifact 预览与元素编辑、看图器、设置等页面。
 * 每项断言功能真的出了结果；全程的 CSP 违规由 `Device` 记下，出现即失败。
 */
import { Database } from "bun:sqlite";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "playwright-core";
import { buildToolZooTranscript } from "../../src/mock/fixtures.ts";
import { assert, type Device, type Scenario, samplePng } from "./device.ts";

const web = join(import.meta.dir, "../..");
const office = join(web, "sandbox/viewers/testdata/office");
const testdata = join(import.meta.dir, "testdata");

/** 0.2 秒静音 WAV。 */
function wav(): Buffer {
	const data = 1600;
	const b = Buffer.alloc(44 + data, 128);
	b.write("RIFF", 0);
	b.writeUInt32LE(36 + data, 4);
	b.write("WAVEfmt ", 8);
	b.writeUInt32LE(16, 16);
	b.writeUInt16LE(1, 20);
	b.writeUInt16LE(1, 22);
	b.writeUInt32LE(8000, 24);
	b.writeUInt32LE(8000, 28);
	b.writeUInt16LE(1, 32);
	b.writeUInt16LE(8, 34);
	b.write("data", 36);
	b.writeUInt32LE(data, 40);
	return b;
}

function sqlite(): Buffer {
	const db = new Database(":memory:");
	db.run("CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT)");
	db.run("INSERT INTO people (name) VALUES ('sqlite-row')");
	return Buffer.from(db.serialize());
}

interface Sample {
	name: string;
	bytes: Buffer | string;
	/** 预览里应出现的文字（图片是解码后的尺寸）。 */
	text?: string | RegExp;
	/** 预览里应出现的元素。 */
	css?: string;
}

async function samples(page: Page): Promise<Sample[]> {
	const png = await samplePng(page, 120, 90);
	const file = (dir: string, name: string) => readFileSync(join(dir, name));
	const notebook = {
		cells: [
			{ cell_type: "markdown", metadata: {}, source: ["# 笔记本标题"] },
			{
				cell_type: "code",
				execution_count: 1,
				metadata: {},
				outputs: [
					{
						output_type: "display_data",
						data: { "image/png": png.toString("base64") },
						metadata: {},
					},
				],
				source: ["plot()"],
			},
		],
		metadata: { language_info: { name: "python" } },
		nbformat: 4,
		nbformat_minor: 5,
	};
	return [
		{ name: "p.png", bytes: png, text: "120 × 90" },
		{ name: "p.heic", bytes: file(testdata, "x.heic"), text: "24 × 18" },
		{ name: "p.tiff", bytes: file(testdata, "x.tiff"), text: "24 × 18" },
		{ name: "p.psd", bytes: file(testdata, "x.psd"), text: "24 × 18" },
		{
			name: "p.svg",
			bytes:
				'<svg xmlns="http://www.w3.org/2000/svg" width="80" height="50"><rect width="80" height="50"/></svg>',
			text: "80 × 50",
		},
		{ name: "p.docx", bytes: file(office, "sample.docx"), text: /已渲染/ },
		{ name: "p.xlsx", bytes: file(office, "sample.xlsx"), text: /已渲染/ },
		{ name: "p.pptx", bytes: file(office, "sample.pptx"), text: /已渲染/ },
		{ name: "p.pdf", bytes: file(office, "sample.pdf"), text: /已渲染/ },
		{ name: "p.csv", bytes: "a,b\n1,csv-cell\n", text: "csv-cell" },
		{ name: "p.jsonl", bytes: '{"msg":"jsonl-row"}\n', text: /jsonl-row/ },
		{
			name: "p.ipynb",
			bytes: JSON.stringify(notebook),
			text: "笔记本标题",
			css: "img",
		},
		{ name: "p.sqlite", bytes: sqlite(), text: "sqlite-row" },
		{
			name: "p.md",
			bytes: "$$x^2$$\n\n```mermaid\nflowchart LR\n md-a-->md-b\n```\n",
			text: "md-b",
			css: ".katex",
		},
		{
			name: "p.mmd",
			bytes: "sequenceDiagram\n A->>B: mmd-msg\n",
			text: "mmd-msg",
		},
		{
			name: "p.html",
			bytes: "<!doctype html><style>b{color:red}</style><b>静态页</b>",
			css: "iframe",
		},
		{
			name: "p.woff2",
			bytes: file(
				join(web, "node_modules/katex/dist/fonts"),
				"KaTeX_Main-Regular.woff2",
			),
			text: "WOFF2",
		},
		// docx 就是 zip 容器
		{
			name: "p.zip",
			bytes: file(office, "sample.docx"),
			text: /\d+ 个文件/,
		},
		{
			name: "p.obj",
			bytes: "v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n",
			text: /3 个顶点/,
			css: "canvas",
		},
		{ name: "p.wav", bytes: wav(), css: "audio" },
		// 编辑器里按语法上色的词有自己的 span
		{ name: "p.go", bytes: "package main\n", css: ".cm-line span" },
	];
}

/** 探针 orb 上仓库的绝对路径。 */
async function repoDir(d: Device): Promise<string> {
	const { workdir } = await d.api<{ workdir: string }>(
		"GET",
		`/api/v1/orbs/${d.m.orb}/fs/roots`,
		undefined,
	);
	return workdir;
}

async function putFile(d: Device, path: string, bytes: Buffer | string) {
	await d.api(
		"PUT",
		`/api/v1/orbs/${d.m.orb}/fs/file?overwrite=true&path=${encodeURIComponent(path)}`,
		Buffer.from(bytes),
	);
}

/** 切到线程的一个面板：桌面是右栏的标签，手机从对话右上角的「视图」或面板页头的面板名里选。 */
async function openTab(d: Device, name: string) {
	const tab = d.page.getByRole("tab", { name, exact: true });
	// 看着面板时对话那份还挂着，只是 inert
	const views = d.page.locator("[data-testid=thread-view-menu]:not([inert] *)");
	await tab.or(views).first().waitFor();
	if (await tab.isVisible()) {
		await tab.click();
		return;
	}
	await views.click();
	await d.page.getByRole("menuitemradio", { name, exact: true }).click();
}

/** 命令面板里搜一个动作并执行。手机没有键盘，走侧边栏的搜索入口。 */
async function runCommand(d: Device, name: string) {
	if (d.touch) {
		const search = d.button("搜索与命令");
		// 侧边栏是抽屉：上一条命令打开过的可能还开着
		if (await search.evaluate((e) => e.closest("[inert]") !== null))
			await d.button(/^侧边栏$/).click();
		await search.click();
	} else {
		await d.page.locator("textarea").first().click();
		await d.page.keyboard.press("Control+KeyK");
	}
	const dialog = d.page.getByRole("dialog");
	await dialog.locator("input").fill(name);
	await dialog.getByRole("option", { name }).first().click();
}

/** 一段只有「写了一个文件」的回合：中途停 4 秒，让探针真的去改这个文件。 */
function writeTurn(path: string): string {
	const steps = [
		{ entry: { role: "user", content: "改一个文件" } },
		{
			entry: {
				role: "assistant",
				content: [
					{
						type: "toolCall",
						id: "call_probe",
						name: "write",
						arguments: { path, content: "probe-after\n" },
					},
				],
				stopReason: "toolUse",
			},
		},
		{ sleep: 4000 },
		{
			entry: {
				role: "toolResult",
				toolCallId: "call_probe",
				toolName: "write",
				content: [{ type: "text", text: `Wrote 1 line to ${path}` }],
				isError: false,
			},
		},
		{
			entry: {
				role: "assistant",
				content: [{ type: "text", text: "写好了" }],
				stopReason: "stop",
			},
		},
	];
	return steps.map((s) => JSON.stringify(s)).join("\n");
}

const PAGES = [
	"/settings",
	"/settings/bots",
	"/stats",
	"/inbox",
	"/artifacts",
	"/projects",
	"/boxes",
	"/providers",
	"/assistant",
];

export const featureScenarios: Scenario[] = [
	{
		name: "文件预览：图片解码、Office、PDF、表格、Notebook、SQLite、字体、模型等",
		async run(open) {
			const d = await open();
			const dir = await repoDir(d);
			const all = await samples(d.page);
			for (const s of all) await putFile(d, `${dir}/${s.name}`, s.bytes);
			await d.goto(`/t/${await d.newThread()}`);
			await openTab(d, "文件");
			const bad: string[] = [];
			for (const s of all) {
				await d.page.getByText(s.name, { exact: true }).first().click();
				const back = d.button("返回列表");
				await back.waitFor();
				const panel = d.page
					.locator("aside, main")
					.filter({ has: back })
					.last();
				await Promise.all([
					s.text &&
						panel.getByText(s.text).last().waitFor({ state: "attached" }),
					s.css && panel.locator(s.css).first().waitFor({ state: "attached" }),
				]).catch(() => bad.push(s.name));
				await back.click();
			}
			assert(bad.length === 0, `预览没有出结果：${bad.join("、")}`);
		},
	},
	{
		name: "工具卡片与 render_ui / render_html 视图",
		async run(open) {
			const d = await open();
			const script = `${await repoDir(d)}/../zoo.jsonl`;
			const entries = buildToolZooTranscript().flatMap((e) => {
				const p = e.payload as { message?: unknown };
				return e.type === "message" && p.message
					? [JSON.stringify({ entry: p.message })]
					: [];
			});
			await putFile(d, script, entries.join("\n"));
			await d.goto(`/t/${await d.newThread(`fakeomp:script ${script}`)}`);
			await d.page.getByText("最后跑一遍端到端测试").first().waitFor();
			// 列表是虚拟的：一屏一屏往上滚到头，经过的卡片都会渲染；折叠的工具卡片展开看详情
			const seen = new Set<string>();
			for (let i = 0; i < 80; i++) {
				const at = await d.page.evaluate(() => {
					const list = [...document.querySelectorAll("main *")].find(
						(e) =>
							e.clientHeight > 300 &&
							e.scrollHeight > e.clientHeight + 100 &&
							/auto|scroll/.test(getComputedStyle(e).overflowY),
					);
					if (!list) return null;
					for (const b of list.querySelectorAll<HTMLElement>(
						'button[aria-expanded="false"]:not([aria-haspopup])',
					))
						b.click();
					const views = [...list.querySelectorAll("canvas, iframe, svg")].map(
						(e) => e.tagName.toLowerCase(),
					);
					// 还在跑的对话会跟着底：先像人一样拨一下滚轮，不然滚上去又被带回来
					const up = -list.clientHeight * 0.8;
					list.dispatchEvent(
						new WheelEvent("wheel", { deltaY: up, bubbles: true }),
					);
					list.scrollTop += up;
					const html = list.querySelector(
						'[data-tool-call-id="toolu_zoo_view_html"]',
					);
					return { top: list.scrollTop, views, html: html !== null };
				});
				assert(at, "没有找到对话列表");
				for (const v of at.views) seen.add(v);
				// 视图的框要先取一次地址：等它出来再接着滚，滚走了就卸载了
				if (at.html && !seen.has("iframe"))
					await d.page
						.locator('[data-tool-call-id="toolu_zoo_view_html"] iframe')
						.waitFor({ state: "attached" })
						.then(
							() => seen.add("iframe"),
							() => {},
						);
				await d.page.waitForTimeout(120);
				if (at.top <= 0) break;
			}
			assert(seen.has("iframe"), "render_html 视图没有出现");
		},
	},
	{
		name: "导出对话：Markdown、JSON、HTML",
		async run(open) {
			const d = await open();
			await d.goto(`/t/${await d.newThread("export-me")}`);
			await d.page.getByText("You said: export-me").first().waitFor();
			const dialog = d.page.getByRole("dialog");
			for (const [label, ext] of [
				["Markdown", "md"],
				["JSON", "json"],
				["HTML", "html"],
			] as const) {
				await runCommand(d, "导出当前对话");
				await dialog.getByText(label, { exact: true }).click();
				const started = d.page.waitForEvent("download");
				await dialog.getByRole("button", { name: /导出/ }).last().click();
				const file = await started;
				assert(
					file.suggestedFilename().endsWith(`.${ext}`),
					`文件名不对：${file.suggestedFilename()}`,
				);
				const text = readFileSync(await file.path(), "utf8");
				assert(text.includes("export-me"), `${label} 里没有对话内容`);
			}
		},
	},
	{
		name: "本轮改动与改动面板",
		async run(open) {
			const d = await open();
			const dir = await repoDir(d);
			const name = `turn-${Date.now()}.txt`;
			const script = `${dir}/../turn.jsonl`;
			await putFile(d, script, writeTurn(name));
			const id = await d.newThread(`fakeomp:script ${script}`);
			await d.goto(`/t/${id}`);
			await d.page.getByText(name).first().waitFor();
			await putFile(d, `${dir}/${name}`, "probe-after\n");
			await d.page.getByText("写好了").first().waitFor();
			await d.button("看改动").click();
			// 完整对比的快照由 Core 的扩展拍，fakeomp 没有：这里只到「不可用」的说明
			await d.page.getByText(/^完整对比不可用/).waitFor();
			await d.goto(`/t/${id}`);
			await openTab(d, "改动");
			await d.page
				.getByRole("complementary", { name: "右侧面板" })
				.getByText(name)
				.first()
				.click();
			await d.page.getByText("+probe-after").first().waitFor();
		},
	},
	{
		name: "终端、快速打开、内容搜索、进程排行",
		async run(open) {
			const d = await open();
			await putFile(d, `${await repoDir(d)}/needle.txt`, "needle-in-file\n");
			await putFile(d, `${await repoDir(d)}/other.txt`, "other\n");
			await d.goto(`/t/${await d.newThread()}`);
			await openTab(d, "终端");
			const term = d.page.locator(".xterm-helper-textarea").first();
			await term.waitFor({ state: "attached" });
			await term.focus();
			await d.page.keyboard.type("hello\n");
			await d.page.locator(".xterm canvas, .xterm-rows").first().waitFor();

			await openTab(d, "信息");
			await d.page.getByTestId("info-machine-open").click();
			await d.button("CPU 占用排行").click();
			await d.page
				.getByText(/^PID \d+/)
				.first()
				.waitFor();
			await d.page.keyboard.press("Escape");
			await d.page
				.getByTestId("machine-layer")
				.getByRole("button", { name: "返回", exact: true })
				.click();

			if (d.touch) await openTab(d, "对话");
			await runCommand(d, "打开文件");
			const dialog = d.page.getByRole("dialog");
			// 结果没回来时点击不生效：先等到至少两条，输入后再等列表换成这次查询的结果（只剩一条）才点
			const options = dialog.getByRole("option");
			await options.nth(1).waitFor();
			await dialog.locator("input").fill("needle");
			await options.nth(1).waitFor({ state: "detached" });
			await options.first().click();
			await d.page.getByText("needle-in-file").first().waitFor();

			if (d.touch) await openTab(d, "对话");
			await runCommand(d, "搜索项目内容");
			await dialog.locator("input").first().fill("needle-in");
			await dialog.getByText("needle.txt").first().waitFor();
		},
	},
	{
		name: "通知横幅：别的线程完成时弹出，可关掉，也会自己消失",
		async run(open) {
			const d = await open({ banners: true });
			await d.goto(`/t/${await d.newThread("banner-host")}`);
			await d.page.locator("main").first().waitFor();
			await d.page.waitForLoadState("networkidle");
			// 已有标题的线程不等自动命名，完成几秒后就通知
			const finished = async (title: string) => {
				const id = await d.newThread("banner");
				await d.api("PATCH", `/api/v1/threads/${id}`, { title });
				return d.page
					.locator("#toast-layer-notify")
					.getByRole("status")
					.filter({ hasText: title });
			};

			const closed = await finished("banner-close");
			await closed.getByRole("button", { name: "关闭" }).click();
			await closed.waitFor({ state: "detached" });

			const expiring = await finished("banner-expire");
			await expiring.waitFor();
			await expiring.waitFor({ state: "detached" });
		},
	},
	{
		name: "快答浮层",
		async run(open) {
			const d = await open();
			await d.newThread("please ask");
			await d.goto(`/t/${await d.newThread()}`);
			await runCommand(d, "快答等你的问题");
			const answered = d.page.waitForResponse((r) =>
				/\/notifications\/[^/]+\/answer$/.test(r.url()),
			);
			await d.button(/alpha/).last().click();
			const res = await answered;
			assert(res.ok(), `回答没有送到：HTTP ${res.status()}`);
		},
	},
	{
		name: "Artifact 预览与元素编辑",
		async run(open) {
			const d = await open();
			const { id } = await d.importArtifact("probe", {
				"index.html":
					'<!doctype html><html><head><style>h1{color:red}</style></head><body><h1>成品标题</h1><img src="a.png" alt="a"></body></html>',
				"a.png": await samplePng(d.page, 40, 30),
			});
			await d.goto(`/artifacts/${id}`);
			const frame = d.page.frameLocator("iframe").first();
			await frame.getByText("成品标题").waitFor();
			const width = await frame
				.locator("img")
				.evaluate(async (i: HTMLImageElement) => {
					await i.decode();
					return i.naturalWidth;
				});
			assert(width === 40, "页面里的图片没有加载");
			await d.button(/^选择/).click();
			const title = frame.getByText("成品标题");
			const panel = d.page.getByTestId("edit-panel");
			// 桌面点中元素就打开编辑栏，手机要再点一下「编辑元素」
			const edit = d.button("编辑元素");
			const picked = panel.or(edit).first();
			// 选择模式经 postMessage 送进帧，脚本可能点在它生效之前：没选中就再点
			for (let i = 0; i < 5 && !(await picked.isVisible()); i++) {
				await (d.touch ? title.tap() : title.click());
				await picked.waitFor({ timeout: 2000 }).catch(() => {});
			}
			if (!(await panel.isVisible())) await edit.click();
			await panel.getByRole("textbox").first().waitFor();
		},
	},
	{
		name: "文档：正在改时另一台存了新版本，字还在",
		async run(open) {
			const [a, b] = [await open(), await open()];
			const { id } = await a.importArtifact("note.md", {
				"note.md": "# 标题\n\n第一段\n",
			});
			const edit = async (d: Device, text: string) => {
				await d.goto(`/artifacts/${id}`);
				const f = d.page.frameLocator("[data-testid=artifact-frame]");
				await f.getByRole("button", { name: "编辑", exact: true }).click();
				await f
					.locator(".oryn-block", { hasText: "第一段" })
					.getByRole("button")
					.click();
				await f.locator("textarea").press("End");
				await d.page.keyboard.type(text);
				return f;
			};
			const mine = await edit(a, "，我写的");
			const theirs = await edit(b, "，别人写的");
			await theirs.locator("textarea").press("Escape");
			await theirs.getByRole("button", { name: "保存为 v2" }).click();
			// 还没失焦的字也在，焦点没断
			const held = a.page.getByTestId("artifact-version-held");
			await held.waitFor();
			await a.page.keyboard.type("，接着写");
			await mine.locator("textarea").press("Escape");
			await mine.getByRole("button", { name: "保存为 v2" }).click();
			await mine.getByText(/已经有了更新的 v2/).waitFor();
			await mine.getByRole("button", { name: "以我的为准，存为 v3" }).click();
			for (const f of [mine, theirs])
				await f.getByText("第一段，我写的，接着写").waitFor();
			await held.waitFor({ state: "detached" });
			await mine.getByRole("button", { name: "编辑", exact: true }).waitFor();
		},
	},
	{
		name: "看图器：复制与标注本机图片",
		async run(open) {
			const d = await open();
			await d.context.grantPermissions(["clipboard-read", "clipboard-write"], {
				origin: d.m.url,
			});
			const dir = await repoDir(d);
			await putFile(d, `${dir}/menu.png`, await samplePng(d.page, 50, 40));
			await d.goto(`/t/${await d.newThread()}`);
			await openTab(d, "文件");
			await d.page.getByText("menu.png", { exact: true }).first().click();
			await d.page.getByText("50 × 40").first().waitFor();
			await d.button("在灯箱中查看").click();
			await d.button("复制图片").click();
			await d.page.getByText("已复制图片").first().waitFor();
			const type = await d.page.evaluate(async () => {
				const [item] = await navigator.clipboard.read();
				return item?.types.join();
			});
			assert(type?.includes("image/png"), `剪贴板里不是图片：${type}`);
			// 看图器里的本机图片也能标注
			await d.button("编辑副本").click();
			await d.page.getByTestId("annotator-canvas").waitFor();
		},
	},
	{
		name: "设置、统计、收件箱等页面",
		async run(open) {
			const d = await open();
			for (const path of PAGES) {
				await d.goto(path);
				await d.page.locator("main").first().waitFor();
				await d.page.waitForLoadState("networkidle");
			}
		},
	},
];
