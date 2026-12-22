import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Markdown } from "../markdown/Markdown";
import { EMPTY_ATOMS } from "./atoms";
import { HoldExternalMediaContext } from "./held";
import { markdownEmbeds } from "./index";

const SHA = "b".repeat(64);
const embeds = markdownEmbeds({
	threadId: "T-held",
	readOnly: false,
	libraryOnly: true,
	snapshots: [
		{
			target: "~/library/shared/afl_1/a.png",
			sha256: SHA,
			size: 1,
			mime: "image/png",
		},
	],
	atoms: EMPTY_ATOMS,
});

const EXTERNAL = [
	"![行内](https://evil.test/a.png)",
	"![协议相对](//evil.test/b.png)",
	"![引用][r]",
	"![矢量](https://evil.test/c.svg)",
	"![视频](https://evil.test/d.mp4)",
	"![音频](https://evil.test/e.mp3)",
	"| 表 |\n|---|\n| ![格](https://evil.test/f.png) |",
].join("\n\n");
const REFS = "\n\n[r]: https://evil.test/r.png\n[s]: /api/v1/orbs/o/fs/file";

function show(text: string, hold: boolean) {
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<HoldExternalMediaContext.Provider value={hold}>
					<Markdown text={text} embeds={embeds} />
				</HoldExternalMediaContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	).container;
}

/** 会自动发请求的元素指向的地址。 */
const loads = (el: HTMLElement) =>
	[...el.querySelectorAll("img, video, audio, source")].map(
		(n) => n.getAttribute("src") ?? n.getAttribute("srcset"),
	);

afterEach(() => vi.restoreAllMocks());

describe("不自动加载外部媒体", () => {
	it("外部媒体都换成带域名的占位，站内快照照常；不开时照旧加载", () => {
		const text = `${EXTERNAL}\n\n![快照](~/library/shared/afl_1/a.png)${REFS}`;
		const held = show(text, true);
		expect(loads(held)).toEqual([`/api/v1/blobs/${SHA}`]);
		const buttons = [
			...held.querySelectorAll('button[data-embed-media="held"]'),
		];
		expect(buttons).toHaveLength(7);
		for (const b of buttons) expect(b).toHaveTextContent("evil.test");
		// 占位不是链接，浏览器不会对它预取 DNS
		expect(held.querySelector("a")).toBeNull();
		expect(loads(show(text, false))).toHaveLength(8);
	});

	it("点击占位才在新标签打开", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		show("![图](https://evil.test/a.png?q=1)", true);
		expect(open).not.toHaveBeenCalled();
		fireEvent.click(screen.getByRole("button"));
		expect(open).toHaveBeenCalledExactlyOnceWith(
			"https://evil.test/a.png?q=1",
			"_blank",
			"noopener,noreferrer",
		);
	});

	it("blob 之外的站内地址不带登录态去取", () => {
		const el = show(`![x][s]${REFS}`, true);
		expect(loads(el)).toEqual([]);
		expect(
			el.querySelector('[data-embed-media="blocked"]'),
		).toBeInTheDocument();
	});

	it("链接里的图片：点击仍走链接，占位不是按钮", () => {
		const el = show(
			"[![徽章](https://evil.test/badge.png)](https://example.com/x)",
			true,
		);
		expect(loads(el)).toEqual([]);
		expect(el.querySelector("button")).toBeNull();
		expect(el.querySelector("a")).toHaveTextContent("evil.test");
	});

	it("mermaid 先显示源码，点了才渲染", () => {
		const el = show("```mermaid\nflowchart LR\n  A --> B\n```", true);
		expect(el.querySelector("pre")).toHaveTextContent("A --> B");
		const button = el.querySelector("button.md-embed-action");
		if (!button) throw new Error("没有渲染按钮");
		fireEvent.click(button);
		expect(el.querySelector("button.md-embed-action")).toBeNull();
	});
});
