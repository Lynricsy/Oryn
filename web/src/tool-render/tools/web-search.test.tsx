/**
 * web_search：只给结果列表的提供方排成结果页式列表（路径面包屑、查询词加粗、超出先收起），
 * 给综合答案的提供方仍是答案 + 来源卡片。
 */
import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ToolView } from "../ToolView";
import type { ToolResultLike } from "../types";

function searchResult(response: Record<string, unknown>): ToolResultLike {
	return { content: [{ type: "text", text: "" }], details: { response } };
}

const SOURCES = Array.from({ length: 8 }, (_, i) => ({
	url: `https://site${i}.example.com/docs/guide/deep/page-${i}`,
	title: `Result ${i}`,
	snippet: "Clients resumed the stream; presumably nothing was lost.",
}));

function open(result: ToolResultLike, query = "resume stream") {
	const view = render(
		<ToolView name="web_search" args={{ query }} result={result} defaultOpen />,
	);
	return view.container;
}

describe("web_search 结果列表（无综合答案）", () => {
	it("每条是指向来源的结果行，路径写成面包屑，超过三段以省略收尾", () => {
		const c = open(searchResult({ provider: "brave", sources: SOURCES }));
		expect(c.querySelector(".tv-ws-sources")).toBeNull();
		const first = c.querySelector<HTMLAnchorElement>("a.tv-ws-row");
		expect(first?.getAttribute("href")).toBe(SOURCES[0]?.url);
		expect(first?.querySelector(".tv-ws-row-url")?.textContent).toBe(
			"site0.example.com › docs › guide › deep › …",
		);
	});

	it("查询词从词首加粗到词尾，词中间出现的不算", () => {
		const c = open(searchResult({ provider: "brave", sources: SOURCES }));
		const hits = [
			...(c.querySelector(".tv-ws-row-snippet")?.querySelectorAll("b") ?? []),
		].map((b) => b.textContent);
		expect(hits).toEqual(["resumed", "stream"]);
	});

	it("超过上限先显示前五条，点「还有」展开全部，再点收起", () => {
		const c = open(searchResult({ provider: "brave", sources: SOURCES }));
		expect(c.querySelectorAll(".tv-ws-row")).toHaveLength(5);
		const more = c.querySelector<HTMLButtonElement>(".tv-ws-more");
		expect(more?.textContent).toContain("3");
		fireEvent.click(more as HTMLButtonElement);
		expect(c.querySelectorAll(".tv-ws-row")).toHaveLength(8);
		fireEvent.click(more as HTMLButtonElement);
		expect(c.querySelectorAll(".tv-ws-row")).toHaveLength(5);
	});

	it("只多出一条时不收起", () => {
		const c = open(
			searchResult({ provider: "brave", sources: SOURCES.slice(0, 6) }),
		);
		expect(c.querySelectorAll(".tv-ws-row")).toHaveLength(6);
		expect(c.querySelector(".tv-ws-more")).toBeNull();
	});
});

describe("web_search 搜索中", () => {
	it("运行中展开体是三行骨架、头部写搜索中；结果到达后骨架消失、换成结果列表", () => {
		const { container: c, rerender } = render(
			<ToolView
				name="web_search"
				args={{ query: "resume stream" }}
				running
				defaultOpen
			/>,
		);
		expect(c.querySelector(".tv-ws-pending")?.getAttribute("role")).toBe(
			"status",
		);
		expect(c.querySelectorAll(".tv-ws-skel")).toHaveLength(3);
		expect(c.querySelector(".tv-ws-live")).not.toBeNull();
		expect(c.querySelector(".tv-ws-row")).toBeNull();

		rerender(
			<ToolView
				name="web_search"
				args={{ query: "resume stream" }}
				running={false}
				result={searchResult({
					provider: "brave",
					sources: SOURCES.slice(0, 3),
				})}
				defaultOpen
			/>,
		);
		expect(c.querySelector(".tv-ws-pending")).toBeNull();
		expect(c.querySelector(".tv-ws-live")).toBeNull();
		expect(c.querySelectorAll(".tv-ws-row")).toHaveLength(3);
	});
});

describe("web_search 综合答案", () => {
	it("答案下的来源是带序号的卡片，不出结果行；与输入相同的查询不再列进「搜索过」", () => {
		const c = open(
			searchResult({
				provider: "exa",
				answer: "Use backoff.",
				sources: SOURCES.slice(0, 2),
				searchQueries: ["resume stream", "full jitter"],
			}),
		);
		expect(c.querySelectorAll(".tv-ws-src")).toHaveLength(2);
		expect(c.querySelector(".tv-ws-row")).toBeNull();
		expect(
			[...c.querySelectorAll(".tv-ws-foot-query")].map((q) => q.textContent),
		).toEqual(["full jitter"]);
	});
});
