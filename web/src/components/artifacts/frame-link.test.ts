import { afterEach, describe, expect, it, vi } from "vitest";
import { NO_CHANNEL } from "../../../sandbox/runtime/messages";
import { FrameLink } from "./frame-link";

const STYLE = {
	color: "rgb(0, 0, 0)",
	"background-color": "rgba(0, 0, 0, 0)",
	"font-size": "16px",
	"font-weight": "400",
	"text-align": "start",
	padding: "0px",
	"border-radius": "0px",
};

function setup() {
	const frame = document.createElement("iframe");
	document.body.appendChild(frame);
	const win = frame.contentWindow as Window;
	// jsdom 改 `src` 会换掉窗口对象，真实浏览器不会
	vi.spyOn(frame, "contentWindow", "get").mockReturnValue(win);
	const post = vi.fn();
	vi.spyOn(win, "postMessage").mockImplementation(post);
	const link = new FrameLink(frame);
	const kinds = () =>
		post.mock.calls.map((c) => (c[0] as { kind: string }).kind);
	const load = () => {
		post.mockClear();
		frame.dispatchEvent(new Event("load"));
		return post.mock.calls.map((c) => c[0] as Record<string, unknown>);
	};
	const fromPage = (body: Record<string, unknown>) =>
		window.dispatchEvent(
			new MessageEvent("message", {
				data: { v: 1, channel: link.channel, ...body },
				source: win,
			}),
		);
	/** 一次加载重发的选择状态；挡帧用的 `keep-scroll` 探询另测。 */
	const resent = () => load().filter((m) => m.kind !== "keep-scroll");
	return { frame, link, post, kinds, load, resent, fromPage };
}

afterEach(() => {
	vi.restoreAllMocks();
	document.body.innerHTML = "";
});

describe("FrameLink 的选择状态重发", () => {
	it("每次 load 后在 hello 之后重发最近一次的 select-mode、select-pins、select-source", () => {
		const { link, resent } = setup();
		link.post({ kind: "select-mode", mode: "select", accent: "#000000" });
		link.post({ kind: "select-mode", mode: "comment", accent: "#2563eb" });
		link.post({
			kind: "select-pins",
			pins: [{ n: 1, src: 3, answered: false }],
		});
		link.post({ kind: "select-source", src: 42 });
		link.post({ kind: "preview-style", style: { color: "#ff0000" } });
		const first = resent();
		expect(first.map((m) => m.kind)).toEqual([
			"hello",
			"select-mode",
			"select-pins",
			"select-source",
		]);
		expect(first[1]).toMatchObject({ mode: "comment", accent: "#2563eb" });
		expect(first[3]).toMatchObject({ src: 42 });
		// 第二次加载照样重发
		expect(resent().map((m) => m.kind)).toEqual([
			"hello",
			"select-mode",
			"select-pins",
			"select-source",
		]);
	});

	it("查看器的 anchor-pins 也在每次 load 后重发", () => {
		const { link, resent } = setup();
		link.post({ kind: "select-mode", mode: "comment", accent: "" });
		const anchor = {
			page: { number: 1, name: "" },
			x: 0.5,
			y: 0.5,
			range: null,
			block: null,
			text: "",
		};
		link.post({
			kind: "anchor-pins",
			pins: [{ n: 1, answered: false, anchor }],
		});
		const msgs = resent();
		expect(msgs.map((m) => m.kind)).toEqual([
			"hello",
			"select-mode",
			"anchor-pins",
		]);
		expect(msgs[2]).toMatchObject({ pins: [{ n: 1, anchor }] });
	});

	it("页面里点选的元素成为重载后要重选的那个；没有源码偏移或清掉选中就不重发", () => {
		const { link, resent, fromPage } = setup();
		link.post({ kind: "select-mode", mode: "select", accent: "" });
		fromPage({
			kind: "select",
			selection: {
				path: "index.html",
				src: 7,
				tag: "h1",
				text: "",
				textOnly: true,
				style: STYLE,
			},
		});
		expect(resent().at(-1)).toMatchObject({ kind: "select-source", src: 7 });

		// select-locate 的回应不改记住的选中
		fromPage({
			kind: "select",
			selection: null,
			located: { src: 9, box: null },
		});
		expect(resent().at(-1)).toMatchObject({ kind: "select-source", src: 7 });

		link.post({ kind: "select-source", src: null });
		expect(resent().map((m) => m.kind)).toEqual(["hello", "select-mode"]);

		link.post({ kind: "select-source", src: 5 });
		link.post({ kind: "select-mode", mode: null, accent: "" });
		const after = resent();
		expect(after.map((m) => m.kind)).toEqual(["hello", "select-mode"]);
		expect(after[1]).toMatchObject({ mode: null });
	});

	it("没有发过选择类消息时 load 只发 hello", () => {
		const { kinds, resent } = setup();
		resent();
		expect(kinds()).toEqual(["hello"]);
	});
});

describe("FrameLink：选择模式就绪之前挡住帧", () => {
	const SELECT = { kind: "select-mode", mode: "select", accent: "" } as const;
	const scroll = { kind: "scroll", x: 0, y: 0 };

	it("换页面起挡住，加载完并处理过选择模式才放开；旧页面的回复不算", async () => {
		const { frame, link, load, fromPage } = setup();
		load();
		link.post(SELECT);
		expect(frame.inert).toBe(true);
		fromPage(scroll);
		expect(frame.inert).toBe(false);
		frame.src = "about:blank#2";
		await Promise.resolve();
		expect(frame.inert).toBe(true);
		fromPage(scroll);
		expect(frame.inert).toBe(true);
		expect(load().map((m) => m.kind)).toEqual([
			"hello",
			"select-mode",
			"keep-scroll",
		]);
		expect(frame.inert).toBe(true);
		fromPage(scroll);
		expect(frame.inert).toBe(false);
	});

	it("换页面期间转交的点选：没有应答的那次加载完补发，前一次的应答不算它的", async () => {
		const { frame, link, post, load, fromPage } = setup();
		load();
		link.post(SELECT);
		fromPage(scroll);
		frame.setAttribute("src", "about:blank#next");
		await Promise.resolve();
		link.pick(1, 2);
		link.pick(3, 4);
		fromPage({ kind: "select", selection: null, at: { x: 1, y: 2 } });
		const picks = (msgs: Record<string, unknown>[]) =>
			msgs.filter((m) => m.kind === "select-pick");
		expect(picks(load())).toMatchObject([{ x: 3, y: 4 }]);
		fromPage({ kind: "select", selection: null, at: { x: 3, y: 4 } });
		expect(picks(load())).toEqual([]);
		link.post({ ...SELECT, mode: null });
		post.mockClear();
		link.pick(5, 6);
		expect(post).not.toHaveBeenCalled();
	});

	it("让画布帧整页刷新时同样挡住，直到刷新后的页面就绪", () => {
		const { frame, link, load, fromPage } = setup();
		load();
		link.post(SELECT);
		fromPage(scroll);
		link.post({ kind: "design-reload" });
		expect(frame.inert).toBe(true);
		load();
		fromPage(scroll);
		expect(frame.inert).toBe(false);
	});

	it("一直没就绪时退出选择模式或拆掉通道就放开；没开选择模式时不挡", async () => {
		const { frame, link } = setup();
		frame.src = "about:blank#1";
		await Promise.resolve();
		expect(frame.inert).toBeFalsy();
		link.post(SELECT);
		expect(frame.inert).toBe(true);
		link.post({ kind: "select-mode", mode: null, accent: "" });
		expect(frame.inert).toBe(false);
		link.post(SELECT);
		link.dispose();
		expect(frame.inert).toBe(false);
	});
});

describe("新页面问是不是换掉了看得见的旧页面", () => {
	const ask = ({ post, fromPage }: ReturnType<typeof setup>) => {
		post.mockClear();
		// 新页面还不知道通道号
		fromPage({ kind: "arrived", channel: NO_CHANNEL });
		return post.mock.calls.map((c) => c[0] as Record<string, unknown>);
	};

	it("第一次打开、页面自己跳转都答否；换版本的那一次答是", () => {
		const t = setup();
		expect(ask(t)).toMatchObject([{ kind: "replaced", on: false }]);
		t.load();
		t.link.replace();
		// 问话可能晚于 `load` 才到
		t.load();
		expect(ask(t)).toMatchObject([{ kind: "replaced", on: true }]);
		expect(ask(t)).toMatchObject([{ kind: "replaced", on: false }]);
	});

	it("选择与评论模式照旧由 `inert` 挡、由 `pick` 转交：答否", () => {
		const t = setup();
		t.link.post({ kind: "select-mode", mode: "comment", accent: "#000000" });
		t.link.replace();
		expect(ask(t)).toMatchObject([{ kind: "replaced", on: false }]);
		t.link.post({ kind: "select-mode", mode: null, accent: "#000000" });
		t.link.replace();
		expect(ask(t)).toMatchObject([{ kind: "replaced", on: true }]);
	});
});
