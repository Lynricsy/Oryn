/**
 * 元素直接编辑与在途保存的竞态：在查看器里用一个会执行真实写回的假后端与一个会重载的假页面，断言每次请求写到哪个元素、
 * 最终源码、输入框里的字。真实浏览器里的同一流程由 PR 的手工脚本走过，这里守住逻辑。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ParentMessage } from "../../../sandbox/runtime/messages";
import type { Schemas } from "../../api/client";
import {
	MAX_EDIT_TEXT_RUNES,
	sourceTextAt,
} from "../../lib/artifacts/editable";
import { realtime } from "../../realtime/socket";
import { dismissToast, toastsStore } from "../../state/toasts";
import { ArtifactViewer } from "./ArtifactViewer";
import { EDIT_SAVE_DELAY_MS, resetElementEditsForTest } from "./element-edits";

const ID = "art_01JDNAWEB0000000000000000A";
const FRAME_URL = "https://a-abcdefghijklmnopqrstuvwxyz.example.test/";
const HTML =
	"<!doctype html>\n<h1>标题甲</h1>\n<ul>\n<li>第一条</li>\n<li>第二条</li>\n<li>第三条</li>\n</ul>\n";
const enc = new TextEncoder();
const dec = new TextDecoder();
const RELOAD_MS = 20;

type ElementBody = Schemas["ArtifactElementEdit"];

/** 源码里第 `n` 个（从 0 起）`tag` 起始标签的字节偏移。 */
function offsetOf(html: string, tag: string, n: number): number {
	let at = -1;
	for (let i = 0; i <= n; i++) at = html.indexOf(`<${tag}`, at + 1);
	return enc.encode(html.slice(0, at)).length;
}

/** 假后端：版本从 1 起；保存按真实规则写回，`rtt` 一半用在去程，一半用在回程。 */
let versions: string[];
let rtt: number;
/** 依次给每个保存请求的结果；缺省正常，`lost` = 写进去了但应答丢了。 */
let failures: ("network" | "lost" | undefined)[];
/** 断网：之后的读取都失败。 */
let offline: boolean;
let requests: { body: ElementBody; wrote: string | null }[];
let onVersion: ((msg: { type: string; version: number }) => void)[];

const head = () => versions.length;
const source = () => versions[versions.length - 1] ?? "";

function push(html: string) {
	versions.push(html);
	for (const cb of onVersion)
		cb({ type: "artifact.version", version: versions.length });
}

const wait = (ms: number) =>
	ms > 0 ? new Promise<void>((r) => setTimeout(r, ms)) : Promise.resolve();

async function editElement(body: ElementBody): Promise<Response> {
	const entry = { body, wrote: null as string | null };
	requests.push(entry);
	const failure = failures.shift();
	await wait(rtt / 2);
	if (failure === "network") {
		await wait(rtt / 2);
		throw new TypeError("Failed to fetch");
	}
	const src = source();
	const bytes = enc.encode(src);
	const old = sourceTextAt(bytes, body.offset, body.tag);
	if (versions[body.baseVersion - 1] !== src || old === null) {
		await wait(rtt / 2);
		return Response.json(
			{
				code: "conflict",
				message: "被改过",
				state: { version: head(), deleted: false, changed: [body.path] },
			},
			{ status: 409 },
		);
	}
	entry.wrote = old;
	const before = dec.decode(bytes.subarray(0, body.offset));
	const rest = src.slice(before.length);
	const gt = rest.indexOf(">") + 1;
	const next =
		before + rest.slice(0, gt) + body.text + rest.slice(gt + old.length);
	push(next);
	const version = head();
	await wait(rtt / 2);
	if (failure === "lost") throw new TypeError("Failed to fetch");
	return Response.json({
		version,
		delta: enc.encode(next).length - bytes.length,
	});
}

/** 假页面：行为同 `sandbox/runtime/select.ts`（选取、恢复选中、预览文字），新版本来了就重载。 */
class FakePage {
	private channel = "";
	private version = 1;
	private picked = false;
	selected: number | null = null;
	previews: string[] = [];

	private readonly frame: HTMLIFrameElement;
	constructor(frame: HTMLIFrameElement) {
		this.frame = frame;
	}

	private send(body: Record<string, unknown>) {
		setTimeout(() => {
			act(() => {
				window.dispatchEvent(
					new MessageEvent("message", {
						data: { v: 1, channel: this.channel, ...body },
						source: this.frame.contentWindow,
					}),
				);
			});
		}, 0);
	}

	load() {
		this.version = head();
		this.picked = false;
		this.selected = null;
		// jsdom 换 `src` 时会换掉 contentWindow
		vi.spyOn(
			this.frame.contentWindow as Window,
			"postMessage",
		).mockImplementation(((m: ParentMessage) =>
			this.receive(m)) as Window["postMessage"]);
		act(() => {
			this.frame.dispatchEvent(new Event("load"));
		});
	}

	private describe(offset: number) {
		const bytes = enc.encode(versions[this.version - 1] ?? "");
		const tag = /^<([a-z0-9]+)/.exec(dec.decode(bytes.subarray(offset)))?.[1];
		if (!tag) return null;
		return {
			path: "index.html",
			src: offset,
			tag,
			text: sourceTextAt(bytes, offset, tag) ?? "",
			textOnly: true,
			version: this.version,
			style: {
				color: "rgb(0, 0, 0)",
				"background-color": "rgba(0, 0, 0, 0)",
				"font-size": "16px",
				"font-weight": "400",
				"text-align": "start",
				padding: "0px",
				"border-radius": "0px",
			},
		};
	}

	/** 用户在页面里点第 `n` 个 `tag`。 */
	pick(tag: string, n = 0) {
		this.picked = true;
		this.selected = offsetOf(versions[this.version - 1] ?? "", tag, n);
		this.send({
			kind: "select",
			selection: this.describe(this.selected),
			at: { x: 1, y: 1 },
			path: "index.html",
		});
	}

	private receive(m: ParentMessage) {
		switch (m.kind) {
			case "hello":
				this.channel = m.channel;
				this.send({
					kind: "ready",
					params: {},
					path: "index.html",
					version: this.version,
				});
				break;
			case "keep-scroll":
				this.send({ kind: "scroll", x: 0, y: 0 });
				setTimeout(() => this.load(), RELOAD_MS);
				break;
			case "select-source": {
				if (
					m.restore !== undefined &&
					(this.picked || m.restore !== this.version)
				)
					break;
				const found = m.src === null ? null : this.describe(m.src);
				this.selected = found ? m.src : null;
				if (m.src !== null) this.send({ kind: "select", selection: found });
				break;
			}
			case "preview-text":
				this.previews.push(m.text);
				break;
		}
	}
}

const tick = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
	vi.useFakeTimers();
	resetElementEditsForTest();
	versions = [HTML];
	rtt = 0;
	failures = [];
	offline = false;
	requests = [];
	onVersion = [];
	vi.spyOn(realtime, "onArtifact").mockImplementation((_id, cb) => {
		const fn = cb as (msg: { type: string; version: number }) => void;
		onVersion.push(fn);
		return () => {
			onVersion = onVersion.filter((x) => x !== fn);
		};
	});
	const now = Date.now();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			const at = `/api/v1/artifacts/${ID}`;
			if (url.pathname === `${at}/element`)
				return editElement((await req.json()) as ElementBody);
			if (offline) throw new TypeError("Failed to fetch");
			if (url.pathname === `${at}/file`)
				return new Response(
					enc.encode(versions[Number(url.searchParams.get("version")) - 1]),
				);
			if (url.pathname === at)
				return Response.json({
					artifact: {
						id: ID,
						origin: "agent",
						kind: "web",
						title: "页",
						version: head(),
						size: 1,
						pages: 1,
						createdAt: now,
						updatedAt: now,
					},
					version: head(),
					head: head(),
					files: [],
					capabilities: [],
					threads: [],
				});
			if (url.pathname === `${at}/design`)
				return Response.json({ design: false, autoNotes: true });
			if (url.pathname === `${at}/comments`)
				return Response.json({ version: head(), threads: [] });
			if (url.pathname === `${at}/frames`)
				return Response.json(
					{ url: FRAME_URL, token: "a".repeat(26), mode: "domain" },
					{ status: 201 },
				);
			return new Response(null, { status: 204 });
		}),
	);
});

afterEach(() => {
	for (const t of toastsStore.getState().toasts) dismissToast(t.id);
	vi.useRealTimers();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

async function open() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const view = render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<ArtifactViewer artifactId={ID} variant="page" />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	await tick(50);
	const page = new FakePage(
		screen.getByTestId("artifact-frame") as HTMLIFrameElement,
	);
	page.load();
	await tick(10);
	fireEvent.click(screen.getByTestId("artifact-mode-select"));
	await tick(10);
	return { page, view };
}

const box = () => screen.getByTestId("edit-text") as HTMLTextAreaElement;
const type = (value: string) => fireEvent.change(box(), { target: { value } });
/** 每条请求写的是哪个元素（按改之前的文字认）、写进去什么。 */
const wrote = () => requests.map((r) => [r.wrote, r.body.text]);

describe("保存在途时换到别的元素", () => {
	it.each([0, 150, 400, 1500])(
		"往返 %i 毫秒：改完第 1 条马上改第 3 条，各写各的，输入框不被打断",
		async (ms) => {
			rtt = ms;
			const { page } = await open();
			page.pick("li", 0);
			await tick(10);
			type("第一条，改长了很多");
			await tick(200);
			page.pick("li", 2);
			await tick(20);
			const field = box();
			field.focus();
			type("第三条改");
			await tick(200);
			expect(box()).toBe(field);
			type("第三条改好");
			// 走过第一次保存返回、页面重载、恢复选中的全过程
			for (let i = 0; i < 10; i++) {
				await tick(60);
				expect(box()).toBe(field);
				expect(field.value).toBe("第三条改好");
				expect(document.activeElement).toBe(field);
			}
			await tick(EDIT_SAVE_DELAY_MS + ms * 2 + 500);
			expect(wrote()).toEqual([
				["第一条", "第一条，改长了很多"],
				["第三条", "第三条改好"],
			]);
			expect(source()).toBe(
				HTML.replace("第一条", "第一条，改长了很多").replace(
					"第三条",
					"第三条改好",
				),
			);
			expect(box()).toBe(field);
			expect(field.value).toBe("第三条改好");
			// 页面里选中的仍是第 3 条
			expect(page.selected).toBe(offsetOf(source(), "li", 2));
		},
	);

	it.each([
		["变长", "很长很长的一段新文字"],
		["变短", "短"],
	])(
		"连续切换三个元素，前面的%s：排队的保存按新源码换算",
		async (_n, first) => {
			rtt = 400;
			const { page } = await open();
			page.pick("li", 0);
			await tick(10);
			type(first);
			page.pick("li", 1);
			await tick(10);
			type(`${first}二`);
			page.pick("li", 2);
			await tick(10);
			type("三");
			page.pick("h1");
			await tick(10);
			type("新标题");
			await tick(4000);
			expect(wrote()).toEqual([
				["第一条", first],
				["第二条", `${first}二`],
				["第三条", "三"],
				["标题甲", "新标题"],
			]);
			expect(source()).toBe(
				HTML.replace("第一条", first)
					.replace("第二条", `${first}二`)
					.replace("第三条", "三")
					.replace("标题甲", "新标题"),
			);
			expect(box().value).toBe("新标题");
		},
	);

	it("回到还在保存的元素：接着没落成的内容改，不退回旧文字", async () => {
		rtt = 1500;
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条新");
		page.pick("li", 1);
		await tick(10);
		page.pick("li", 0);
		await tick(10);
		expect(box().value).toBe("第一条新");
		type("第一条新二");
		await tick(5000);
		expect(source()).toBe(HTML.replace("第一条", "第一条新二"));
	});

	it.each([
		["已经排队", 900],
		["还没到保存时机", 0],
	])(
		"页面已到新版本、应答还没回来时换走再回来，后写的%s：接着最后写的内容改，都存上",
		async (_n, settle) => {
			rtt = 3000;
			const { page } = await open();
			page.pick("li", 0);
			await tick(10);
			type("甲一");
			await tick(EDIT_SAVE_DELAY_MS + 100);
			if (settle === 0) await tick(1600);
			type("甲一二");
			await tick(settle);
			if (settle > 0) await tick(800);
			// 第一次保存已落成 v2、页面也重载了，应答还要一会儿
			expect(head()).toBe(2);
			expect(requests).toHaveLength(1);
			page.pick("li", 1);
			await tick(20);
			page.pick("li", 0);
			await tick(20);
			await tick(2000);
			expect(box().value).toBe("甲一二");
			type("甲一二三");
			await tick(15_000);
			expect(box().value).toBe("甲一二三");
			expect(source()).toBe(HTML.replace("第一条", "甲一二三"));
			expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		},
	);

	it("应答还没回来时在新版本的页面上选别的元素：不用等，马上能改", async () => {
		rtt = 3000;
		const { page } = await open();
		page.pick("li", 1);
		await tick(10);
		type("第二条，改长了");
		await tick(EDIT_SAVE_DELAY_MS + 1700);
		expect(head()).toBe(2);
		page.pick("li", 0);
		await tick(20);
		expect(box().value).toBe("第一条");
		page.pick("li", 2);
		await tick(20);
		expect(box().value).toBe("第三条");
		type("第三条新");
		await tick(10_000);
		expect(box().value).toBe("第三条新");
		expect(source()).toBe(
			HTML.replace("第二条", "第二条，改长了").replace("第三条", "第三条新"),
		);
	});

	it("组字期间不保存拼音，保存返回也不动输入框", async () => {
		rtt = 1500;
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("甲");
		page.pick("li", 1);
		await tick(10);
		const field = box();
		fireEvent.compositionStart(field);
		type("第二条ni'hao");
		await tick(3000);
		expect(box()).toBe(field);
		expect(field.value).toBe("第二条ni'hao");
		expect(requests).toHaveLength(1);
		type("第二条你好");
		fireEvent.compositionEnd(field);
		await tick(4000);
		expect(wrote()).toEqual([
			["第一条", "甲"],
			["第二条", "第二条你好"],
		]);
	});
});

describe("没存上的改动", () => {
	it("前一条失败、后一条成功：失败的留着，重试写回原来的元素", async () => {
		rtt = 150;
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 1);
		await tick(10);
		type("第二条新");
		page.pick("li", 0);
		await tick(10);
		type("第一条变长了");
		await tick(2000);
		expect(source()).toBe(HTML.replace("第一条", "第一条变长了"));
		expect(box().value).toBe("第一条变长了");
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(
			"第二条新",
		);
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await tick(1000);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		expect(source()).toBe(
			HTML.replace("第一条", "第一条变长了").replace("第二条", "第二条新"),
		);
	});

	it("前一次保存失败时后写的已在排队：没存上的并进后一次，不留下会盖掉新字的「重试」", async () => {
		rtt = 1500;
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		fireEvent.change(screen.getByTestId("edit-color"), {
			target: { value: "#ff0000" },
		});
		type("旧字");
		await tick(EDIT_SAVE_DELAY_MS + 100);
		type("旧字，新写的");
		await tick(8000);
		for (const b of screen.queryAllByRole("button", { name: "重试" }))
			fireEvent.click(b);
		await tick(5000);
		expect(source()).toBe(HTML.replace("第一条", "旧字，新写的"));
		expect(requests.at(-1)?.body).toMatchObject({
			text: "旧字，新写的",
			style: { color: "#ff0000" },
		});
		expect(box().value).toBe("旧字，新写的");
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("写进去了、只是应答丢了：显示已保存，接着改、改别的元素都写对地方", async () => {
		rtt = 400;
		failures = ["lost"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，改长了");
		await tick(EDIT_SAVE_DELAY_MS + 100);
		type("第一条，改长了，再写");
		page.pick("li", 1);
		await tick(20);
		type("第二条新");
		await tick(5000);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		expect(source()).toBe(
			HTML.replace("第一条", "第一条，改长了，再写").replace(
				"第二条",
				"第二条新",
			),
		);
		expect(screen.getByTestId("edit-status").textContent).toBe("已保存为 v4");
	});

	it("应答丢了、当时也查不了：先列着，重试时认出已经写进去，不报冲突", async () => {
		rtt = 400;
		failures = ["lost"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条新");
		await tick(EDIT_SAVE_DELAY_MS + 100);
		offline = true;
		await tick(1000);
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(
			"第一条新",
		);
		offline = false;
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await tick(2000);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		expect(versions).toHaveLength(2);
		expect(source()).toBe(HTML.replace("第一条", "第一条新"));
	});

	it("前后两次都失败：列表里只有一条，重试存上最后写的", async () => {
		rtt = 1500;
		failures = ["network", "network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("旧字");
		await tick(EDIT_SAVE_DELAY_MS + 100);
		type("旧字，新写的");
		await tick(8000);
		const retry = screen.getByRole("button", { name: "重试" });
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(
			"旧字，新写的",
		);
		// 重试前又写了一点，还没到保存时机
		type("旧字，新写的，再写");
		fireEvent.click(retry);
		await tick(8000);
		expect(source()).toBe(HTML.replace("第一条", "旧字，新写的，再写"));
		expect(box().value).toBe("旧字，新写的，再写");
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("失败后继续改同一个元素：没存上的样式一并带上", async () => {
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		fireEvent.change(screen.getByTestId("edit-color"), {
			target: { value: "#ff0000" },
		});
		await tick(1000);
		expect(box().value).toBe("第一条");
		type("第一条新");
		await tick(1000);
		expect(requests.at(-1)?.body).toMatchObject({
			text: "第一条新",
			style: { color: "#ff0000" },
		});
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("别人改了文件：不写，改动留着，重新选中后填进去", async () => {
		rtt = 150;
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("我的字");
		const theirs = HTML.replace("<ul>", "<ul>\n<li>别人加的</li>");
		act(() => push(theirs));
		await tick(2000);
		expect(source()).toBe(theirs);
		expect(requests.every((r) => r.wrote === null)).toBe(true);
		expect(box().value).toBe("我的字");
		expect(screen.getByTestId("edit-unsaved").textContent).toContain("我的字");

		page.pick("li", 1);
		await tick(20);
		expect(box().value).toBe("第一条");
		fireEvent.click(screen.getByRole("button", { name: "填到当前元素" }));
		await tick(20);
		expect(box().value).toBe("我的字");
		await tick(1000);
		expect(source()).toBe(theirs.replace("第一条", "我的字"));
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("两处都没存上、没有重新选中就点「填到当前元素」：不盖掉另一处的字，两份各自填回原处", async () => {
		rtt = 400;
		const { page } = await open();
		const theirs = HTML.replace("<ul>", "<ul>\n<li>别人加的</li>");
		page.pick("li", 0);
		await tick(10);
		type("甲的字");
		page.pick("li", 1);
		await tick(10);
		type("乙的字");
		act(() => push(theirs));
		await tick(4000);
		const list = () => screen.getByTestId("edit-unsaved").textContent;
		expect(list()).toContain("甲的字");
		expect(list()).toContain("乙的字");
		// 当前元素仍是旧版本里的第二条
		for (const b of screen.getAllByRole("button", { name: "填到当前元素" })) {
			fireEvent.click(b);
			await tick(2000);
			expect(list()).toContain("甲的字");
			expect(list()).toContain("乙的字");
			expect((b as HTMLButtonElement).disabled).toBe(true);
		}
		expect(screen.getByTestId("edit-fill-blocked").textContent).toBe(
			"选中的元素是旧版本里的。先在页面上重新选中它，再填进去。",
		);
		expect(box().value).toBe("乙的字");
		expect(source()).toBe(theirs);

		page.pick("li", 1);
		await tick(20);
		fireEvent.click(
			screen.getAllByRole("button", { name: "填到当前元素" })[0] as HTMLElement,
		);
		await tick(2000);
		page.pick("li", 2);
		await tick(20);
		fireEvent.click(screen.getByRole("button", { name: "填到当前元素" }));
		await tick(2000);
		expect(source()).toBe(
			theirs.replace("第一条", "甲的字").replace("第二条", "乙的字"),
		);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("当前元素有刚打的、在途的或没存上的字时不能填；存好之后才能填", async () => {
		rtt = 400;
		const { page } = await open();
		const theirs = HTML.replace("<ul>", "<ul>\n<li>别人加的</li>");
		page.pick("li", 0);
		await tick(10);
		type("甲的字");
		act(() => push(theirs));
		await tick(2000);
		page.pick("li", 2);
		await tick(20);
		const fill = () =>
			screen.getByRole("button", { name: "填到当前元素" }) as HTMLButtonElement;
		expect(fill().disabled).toBe(false);

		failures = ["network"];
		type("乙的字");
		fireEvent.click(fill());
		expect(box().value).toBe("乙的字");
		expect(fill().disabled).toBe(true);
		await tick(EDIT_SAVE_DELAY_MS + 100);
		expect(requests.at(-1)?.body.text).toBe("乙的字");
		fireEvent.click(fill());
		expect(box().value).toBe("乙的字");
		await tick(1000);
		fireEvent.click(fill());
		expect(box().value).toBe("乙的字");
		expect(screen.getByTestId("edit-unsaved").textContent).toContain("乙的字");
		expect(screen.getByTestId("edit-fill-blocked").textContent).toContain(
			"当前元素还有没保存的改动",
		);

		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await tick(1000);
		expect(source()).toBe(theirs.replace("第二条", "乙的字"));
		expect(fill().disabled).toBe(false);
		expect(screen.queryByTestId("edit-fill-blocked")).toBeNull();
	});

	it("当前元素的字超长、存不了：不能填，字还在", async () => {
		rtt = 150;
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("甲的字");
		act(() => push(HTML.replace("<ul>", "<ul>\n<li>别人加的</li>")));
		await tick(2000);
		page.pick("li", 2);
		await tick(20);
		const long = "长".repeat(MAX_EDIT_TEXT_RUNES + 1);
		type(long);
		fireEvent.click(screen.getByRole("button", { name: "填到当前元素" }));
		await tick(2000);
		expect(box().value).toBe(long);
		expect(screen.getByTestId("edit-unsaved").textContent).toContain("甲的字");
	});

	it("放弃没存上的改动时，之后又打的字照样保存、留在框里", async () => {
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条新");
		await tick(1000);
		type("第一条新，又写一段");
		fireEvent.click(screen.getByRole("button", { name: "放弃" }));
		expect(box().value).toBe("第一条新，又写一段");
		await tick(2000);
		expect(box().value).toBe("第一条新，又写一段");
		expect(source()).toBe(HTML.replace("第一条", "第一条新，又写一段"));
	});

	it("关掉面板后才失败：提示，再进选择模式还能重试", async () => {
		rtt = 400;
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条新");
		fireEvent.click(screen.getByRole("button", { name: "关闭编辑" }));
		fireEvent.click(screen.getByTestId("artifact-mode-select"));
		await tick(1000);
		expect(
			toastsStore
				.getState()
				.toasts.map((x) => x.text)
				.join(),
		).toContain("对页面元素的改动没有保存");
		fireEvent.click(screen.getByTestId("artifact-mode-select"));
		await tick(10);
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await tick(1000);
		expect(source()).toBe(HTML.replace("第一条", "第一条新"));
	});
});

describe("没存上之后回到原来的元素续写", () => {
	it.each([
		["还在途", 400],
		["刚落成新版本、页面也重载了", 1600],
	])(
		"元素甲没存上，乙的保存%s时点回甲：接着没存上的内容写，前一段不丢",
		async (_n, ms) => {
			rtt = 3000;
			failures = ["network"];
			const { page } = await open();
			page.pick("li", 0);
			await tick(10);
			type("第一条，前一段");
			await tick(EDIT_SAVE_DELAY_MS + rtt + 100);
			expect(screen.getByTestId("edit-unsaved").textContent).toContain(
				"第一条，前一段",
			);
			page.pick("li", 1);
			await tick(20);
			type("第二条新");
			await tick(EDIT_SAVE_DELAY_MS + ms);
			page.pick("li", 0);
			await tick(20);
			await tick(rtt);
			expect(box().value).toBe("第一条，前一段");
			type(`${box().value}，后一段`);
			await tick(10_000);
			expect(source()).toBe(
				HTML.replace("第一条", "第一条，前一段，后一段").replace(
					"第二条",
					"第二条新",
				),
			);
			expect(screen.queryByTestId("edit-unsaved")).toBeNull();
		},
	);

	it("甲没存上，乙写进去了但应答丢了、当时也查不了：查清之前不让接着旧内容写，查清后接着没存上的内容写", async () => {
		rtt = 400;
		failures = ["network", "lost"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，前一段");
		await tick(EDIT_SAVE_DELAY_MS + rtt + 100);
		page.pick("li", 1);
		await tick(20);
		type("第二条新");
		await tick(EDIT_SAVE_DELAY_MS + 250);
		offline = true;
		await tick(1000);
		page.pick("li", 0);
		await tick(20);
		expect(screen.queryByTestId("edit-text")).toBeNull();
		offline = false;
		await tick(5000);
		expect(box().value).toBe("第一条，前一段");
		type("第一条，前一段，后一段");
		await tick(5000);
		expect(source()).toBe(
			HTML.replace("第一条", "第一条，前一段，后一段").replace(
				"第二条",
				"第二条新",
			),
		);
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("自己那次写进去了但应答丢了、当时也查不了：接着写照样存上，不报冲突", async () => {
		rtt = 400;
		failures = ["lost"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，前一段");
		await tick(EDIT_SAVE_DELAY_MS + 250);
		offline = true;
		await tick(1000);
		offline = false;
		type("第一条，前一段，后一段");
		await tick(5000);
		expect(source()).toBe(HTML.replace("第一条", "第一条，前一段，后一段"));
		expect(box().value).toBe("第一条，前一段，后一段");
		expect(screen.queryByTestId("edit-unsaved")).toBeNull();
	});

	it("甲没存上之后别人改了文件：甲的字仍列着，能填回去", async () => {
		rtt = 150;
		failures = ["network"];
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，前一段");
		await tick(EDIT_SAVE_DELAY_MS + rtt + 100);
		const theirs = HTML.replace("<ul>", "<ul>\n<li>别人加的</li>");
		act(() => push(theirs));
		await tick(500);
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await tick(1000);
		page.pick("li", 1);
		await tick(20);
		expect(box().value).toBe("第一条");
		expect(screen.getByTestId("edit-unsaved").textContent).toContain(
			"第一条，前一段",
		);
		fireEvent.click(screen.getByRole("button", { name: "填到当前元素" }));
		await tick(2000);
		expect(source()).toBe(theirs.replace("第一条", "第一条，前一段"));
	});
});

describe("打字后马上旋转屏幕", () => {
	const width = window.innerWidth;
	const rotate = (w: number) =>
		act(() => {
			window.innerWidth = w;
			window.dispatchEvent(new Event("resize"));
		});
	afterEach(() => {
		window.innerWidth = width;
	});

	it.each([
		[1440, 390, 0],
		[1440, 390, 400],
		[390, 844, 0],
		[390, 844, 790],
	])("%i → %i，打字后 %i 毫秒：字还在，续写后都存上", async (from, to, ms) => {
		rotate(from);
		rtt = 400;
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，刚写的");
		await tick(ms);
		rotate(to);
		expect(box().value).toBe("第一条，刚写的");
		await tick(100);
		expect(box().value).toBe("第一条，刚写的");
		type(`${box().value}，再写`);
		await tick(4000);
		expect(box().value).toBe("第一条，刚写的，再写");
		expect(source()).toBe(HTML.replace("第一条", "第一条，刚写的，再写"));
	});

	it("组字途中旋转：输入框不重建，已上屏的字与组字都在，拼音不落盘", async () => {
		rotate(1440);
		const { page } = await open();
		page.pick("li", 0);
		await tick(10);
		type("第一条，上屏了");
		const field = box();
		field.focus();
		fireEvent.compositionStart(field);
		type("第一条，上屏了ni hao");
		rotate(390);
		await tick(3000);
		expect(box()).toBe(field);
		expect(document.activeElement).toBe(field);
		expect(source()).not.toContain("ni hao");
		type("第一条，上屏了你好");
		fireEvent.compositionEnd(field);
		await tick(2000);
		expect(source()).toBe(HTML.replace("第一条", "第一条，上屏了你好"));
	});
});

describe("页面重载后的选中", () => {
	it("没有输入时别人改了前面的内容：跟着原来的元素走", async () => {
		const { page } = await open();
		page.pick("li", 2);
		await tick(20);
		const theirs = HTML.replace("标题甲", "别人改过的长标题");
		act(() => push(theirs));
		await tick(500);
		expect(page.selected).toBe(offsetOf(theirs, "li", 2));
		type("第三条新");
		await tick(1500);
		expect(source()).toBe(theirs.replace("第三条", "第三条新"));
	});

	it.each([
		["删了选中的元素", HTML.replace("<li>第二条</li>\n", "")],
		[
			"在旁边加了一模一样的元素",
			HTML.replace("<li>第二条</li>", "<li>第二条</li>\n<li>第二条</li>"),
		],
	])("别人%s：分不清是哪个就清掉选中", async (_name, theirs) => {
		const { page } = await open();
		page.pick("li", 1);
		await tick(20);
		act(() => push(theirs));
		await tick(500);
		expect(page.selected).toBeNull();
		expect(screen.queryByTestId("edit-panel")).toBeNull();
	});
});
