/** 答完后的提问：说明、表格、图片与引用都要在，图片取提问当时的存档。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it } from "vitest";
import { getThreadStore } from "../../state/stores";
import { TranscriptContext } from "../transcript/context";
import { ToolCard } from "../transcript/MessageView";
import { AskRecord } from "./AskRecord";

afterEach(cleanup);

const HTML = `<form><p>先看 <a href="https://e.com/doc">说明</a></p><table><tr><th>方案</th><th>耗时</th></tr><tr><td>甲</td><td>3 天</td></tr></table><p><img src="docs/a.png" alt="对比图"></p><fieldset><legend>选哪个？</legend><label><input type="radio" name="p" value="a" checked> 甲：先做</label><label><input type="radio" name="p" value="b"> 见 pr://o/r/12 <img src="docs/a.png" alt="乙图"></label></fieldset></form>`;

it("完整显示说明、表格、图片存档、题干与全部选项", () => {
	const threadId = "T-ask-record";
	const sha = "a".repeat(64);
	getThreadStore(threadId).setState({
		entries: [
			{
				seq: 1,
				entryId: "e1",
				type: "message",
				payload: {
					type: "message",
					message: {
						role: "assistant",
						content: [{ type: "toolCall", id: "c1", name: "ask" }],
					},
				},
				embeds: [
					{ target: "docs/a.png", sha256: sha, size: 1, mime: "image/png" },
				],
			},
		] as never,
	});
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<AskRecord threadId={threadId} toolCallId="c1" html={HTML} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const record = within(screen.getByTestId("ask-record"));
	expect(record.getByRole("link", { name: "说明" })).toBeTruthy();
	expect(record.getByRole("cell", { name: "3 天" })).toBeTruthy();
	expect(
		record.getByRole("img", { name: "对比图" }).getAttribute("src"),
	).toContain(sha);
	expect(record.getAllByText("选哪个？")).toHaveLength(1);
	const options = record.getAllByRole("listitem").map((li) => li.textContent);
	expect(options).toHaveLength(2);
	expect(options[0]).toContain("先做");
	expect(record.getByRole("img", { name: "乙图" })).toBeTruthy();
	// 只读：没有能点的选项
	expect(record.queryByRole("radio")).toBeNull();
});

it("分享页展开提问只列题目与选项，不加载里面的图片", () => {
	const html = `<form><p><img src="https://e.com/a.png" alt="外链图"></p><fieldset><legend>选哪个？</legend><label><input type="radio" name="p" value="a"> 看 [甲](https://e.com/a)</label></fieldset></form>`;
	const { container } = render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<TranscriptContext.Provider
					value={{
						threadId: "",
						readOnly: true,
						toolResults: new Map([
							[
								"c1",
								{
									role: "toolResult",
									toolCallId: "c1",
									toolName: "ask",
									content: [{ type: "text", text: "{}" }],
									details: {
										answers: [{ name: "p", question: "选哪个？", answer: "a" }],
									},
								},
							],
						]),
						openSubagent: () => {},
						forkFrom: () => {},
						rewindTo: () => {},
						labelEntry: () => {},
					}}
				>
					<ToolCard toolCallId="c1" name="ask" args={{ html }} />
				</TranscriptContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	for (const b of screen.queryAllByRole("button", { expanded: false }))
		fireEvent.click(b);
	expect(screen.getAllByText("看 甲").length).toBeGreaterThan(0);
	expect(container.querySelector('img[src^="https://e.com"]')).toBeNull();
});
