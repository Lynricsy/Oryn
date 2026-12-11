import { describe, expect, it } from "vitest";
import {
	classifyTarget,
	mediaKindOfMime,
	parseOrynRef,
	resolveLocalPath,
	stripPendingTokenSuffix,
} from "./embed-target";

describe("classifyTarget", () => {
	it("本地路径：绝对、~/、file://（解码）与相对路径；query 与 fragment 不算路径", () => {
		expect(classifyTarget("/tmp/a.png")).toMatchObject({
			kind: "local",
			path: "/tmp/a.png",
			name: "a.png",
			media: { kind: "image", mime: "image/png" },
		});
		expect(classifyTarget("~/out/clip.MOV")).toMatchObject({
			kind: "local",
			path: "~/out/clip.MOV",
			media: { kind: "video", mime: "video/quicktime" },
		});
		expect(classifyTarget("file:///home/u/%E5%9B%BE%20x.webp")).toMatchObject({
			kind: "local",
			path: "/home/u/图 x.webp",
			media: { kind: "image" },
		});
		expect(classifyTarget("file://localhost/a.mp3")).toMatchObject({
			kind: "local",
			path: "/a.mp3",
			media: { kind: "audio", mime: "audio/mpeg" },
		});
		// 非 file: 的目标不做百分号解码
		expect(classifyTarget("docs/a%20b.md?raw=1#L42")).toMatchObject({
			kind: "local",
			path: "docs/a%20b.md",
			name: "a%20b.md",
			media: null,
		});
		expect(classifyTarget("src/a.ts")).toMatchObject({ kind: "local" });
	});

	it("其它 scheme、锚点、协议相对地址与外站 file: 都不是本地路径", () => {
		expect(classifyTarget("file://evil.example/etc/passwd").kind).toBe("other");
		expect(classifyTarget("#top").kind).toBe("other");
		expect(classifyTarget("//cdn.example/x.png").kind).toBe("other");
		expect(classifyTarget("?q=1").kind).toBe("other");
		expect(classifyTarget("mailto:a@b.c").kind).toBe("other");
		expect(classifyTarget("javascript:alert(1)").kind).toBe("other");
		expect(classifyTarget("").kind).toBe("other");
	});

	it("http(s) 按地址路径的扩展名认媒体；oryn:// 与 Core 内部地址各成一类", () => {
		expect(classifyTarget("https://x.test/v/demo.webm?t=3")).toMatchObject({
			kind: "http",
			media: { kind: "video" },
		});
		expect(classifyTarget("https://x.test/page")).toMatchObject({
			kind: "http",
			media: null,
		});
		expect(classifyTarget("oryn://thread/self")).toMatchObject({
			kind: "oryn",
			ref: { kind: "thread", id: "self" },
		});
		for (const url of [
			"agent://Explorer",
			"issue://12",
			"pr://o/r/3",
			"session://abc",
			"git://branch/main",
			"mcp://srv/tool",
			"ssh://host/path",
		])
			expect(classifyTarget(url)).toEqual({ kind: "core", url });
	});
});

describe("parseOrynRef", () => {
	it("kind 白名单、别名、artifact 版本、model id 含 /", () => {
		expect(parseOrynRef("oryn://project/current")).toMatchObject({
			kind: "project",
			id: "current",
		});
		expect(parseOrynRef("oryn://artifact/art_01ABC?v=3")).toEqual({
			kind: "artifact",
			id: "art_01ABC",
			version: 3,
			ref: "oryn://artifact/art_01ABC?v=3",
		});
		expect(
			parseOrynRef("oryn://model/openrouter/anthropic/claude-opus-5:high"),
		).toMatchObject({
			kind: "model",
			id: "openrouter/anthropic/claude-opus-5:high",
		});
		expect(parseOrynRef("oryn://item/12")).toMatchObject({ kind: "item" });
		expect(parseOrynRef("oryn://box/web-1")).toMatchObject({ kind: "box" });
	});

	it("kind 不认得、id 不合法、非 artifact 带版本时为 null", () => {
		expect(parseOrynRef("oryn://library/x")).toBeNull();
		expect(parseOrynRef("oryn://thread/../../x")).toBeNull();
		expect(parseOrynRef("oryn://item/0")).toBeNull();
		expect(parseOrynRef("oryn://model/no-slash")).toBeNull();
		expect(parseOrynRef("oryn://thread/self?v=2")).toBeNull();
		expect(parseOrynRef("https://thread/self")).toBeNull();
	});
});

describe("resolveLocalPath", () => {
	it("绝对路径规整、~/ 原样、相对路径接在工作目录之后；没有工作目录时相对路径为 null", () => {
		expect(resolveLocalPath("/a/./b/../c.png")).toBe("/a/c.png");
		expect(resolveLocalPath("~/x/../y.txt")).toBe("~/y.txt");
		expect(resolveLocalPath("out/shot.png", "/home/u/repo")).toBe(
			"/home/u/repo/out/shot.png",
		);
		expect(resolveLocalPath("../up.md", "/home/u/repo/")).toBe("/home/u/up.md");
		expect(resolveLocalPath("out/shot.png")).toBeNull();
		expect(resolveLocalPath("out/shot.png", "relative/cwd")).toBeNull();
	});
});

describe("媒体与流式尾巴", () => {
	it("快照 MIME 白名单映射到大类", () => {
		expect(mediaKindOfMime("video/webm")).toBe("video");
		expect(mediaKindOfMime("image/svg+xml")).toBe("image");
		expect(mediaKindOfMime("text/html")).toBeNull();
	});

	it("流式中藏起 $$ 令牌未闭合的尾巴", () => {
		expect(stripPendingTokenSuffix("看图 $$IM")).toBe("看图 ");
		expect(stripPendingTokenSuffix("看图 $$IMG1")).toBe("看图 ");
		expect(stripPendingTokenSuffix("看图 $")).toBe("看图 ");
		expect(stripPendingTokenSuffix("看图 $$IMG1$$")).toBe("看图 $$IMG1$$");
		expect(stripPendingTokenSuffix("没有令牌")).toBe("没有令牌");
		// 末尾的 `$$` 闭合了前面的公式：不藏
		expect(stripPendingTokenSuffix("公式 $$x^2$$")).toBe("公式 $$x^2$$");
		expect(stripPendingTokenSuffix("公式 $$x^2$$ 和 $$")).toBe(
			"公式 $$x^2$$ 和 ",
		);
	});
});
