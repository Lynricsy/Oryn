import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import type { Editor } from "@tiptap/react";
import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, type Schemas } from "../../api/client";
import { flushDraftSaves } from "../../state/draft-saves";
import { HoldExternalMediaContext } from "../embeds/held";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { WritingBlock } from "./WritingBlock";

// jsdom 没有布局：ProseMirror 的 scrollIntoView 需要这些
const rect = {
	x: 0,
	y: 0,
	top: 0,
	left: 0,
	right: 0,
	bottom: 0,
	width: 0,
	height: 0,
	toJSON() {},
};
for (const proto of [
	Range.prototype,
	Element.prototype,
	Text.prototype as unknown as Element,
]) {
	Object.assign(proto, {
		getClientRects: () => ({
			length: 0,
			item: () => null,
			[Symbol.iterator]: [][Symbol.iterator],
		}),
		getBoundingClientRect: () => rect,
	});
}
document.elementFromPoint = () => null;

type ThreadDraft = Schemas["ThreadDraft"];

const ok = (data: unknown) =>
	({ data, response: new Response(null, { status: 200 }) }) as never;

const ctx = (threadId: string): TranscriptContextValue => ({
	threadId,
	toolResults: new Map(),
	liveTools: {},
	subagents: {},
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
});

/** Tiptap 把编辑器实例挂在 ProseMirror 根节点上 */
function editorOf(el: Element): Editor {
	return (el as unknown as { editor: Editor }).editor;
}

describe("WritingBlock", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("Space 的对话：编辑器里的外部图片显示占位，生成 DOM 的过程中也不带地址，正文不变", async () => {
		vi.spyOn(api, "GET").mockImplementation(async () => ok({ drafts: [] }));
		const set = vi.spyOn(Element.prototype, "setAttribute");
		const imgSrcs = () =>
			set.mock.calls.flatMap(([name, value], i) =>
				name === "src" && set.mock.contexts[i] instanceof HTMLImageElement
					? [value]
					: [],
			);
		const show = (hold: boolean) =>
			render(
				<StrictMode>
					<QueryClientProvider client={new QueryClient()}>
						<HoldExternalMediaContext.Provider value={hold}>
							<TranscriptContext.Provider value={ctx("TR3")}>
								<WritingBlock
									entryId="e1"
									blockKey="0.0"
									kind="doc"
									attrs={{}}
									body="![稿](https://evil.test/a.png)"
									composing={false}
								/>
							</TranscriptContext.Provider>
						</HoldExternalMediaContext.Provider>
					</QueryClientProvider>
				</StrictMode>,
			);
		const ready = () =>
			waitFor(() => {
				const el = document.querySelector("[data-writing-editor]");
				if (!el) throw new Error("not ready");
				return el;
			});
		const view = show(true);
		const el = await ready();
		await waitFor(() =>
			expect(
				el.querySelector('button[data-embed-media="held"]'),
			).toHaveTextContent("evil.test"),
		);
		expect(imgSrcs()).toEqual([]);
		expect(editorOf(el).getMarkdown().trim()).toBe(
			"![稿](https://evil.test/a.png)",
		);
		view.unmount();
		show(false);
		await ready();
		expect(imgSrcs()).toContain("https://evil.test/a.png");
	});

	it("恢复原稿：改稿已随消息送达（只在服务端标记）时把原稿 PUT 回去，而不是按过期缓存删除", async () => {
		// 服务端：第一次 PUT 已完成，改稿尚未送达
		const server: Schemas["ThreadDraft"] = {
			entryId: "E1",
			block: "0.0",
			kind: "email",
			title: "周五会议改期",
			text: "改过的稿",
			updatedAt: 1000,
		};
		const calls: { method: string; body?: unknown }[] = [];
		vi.stubGlobal(
			"fetch",
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const req =
					input instanceof Request ? input : new Request(String(input), init);
				const path = new URL(req.url, "http://x").pathname;
				const method = req.method;
				const body = method === "PUT" ? await req.json() : undefined;
				calls.push({ method, body });
				if (path === "/api/v1/threads/TR1/drafts" && method === "GET")
					return Response.json({ drafts: [{ ...server }] });
				if (path === "/api/v1/threads/TR1/drafts/E1/0.0") {
					if (method === "DELETE") return new Response(null, { status: 204 });
					if (method === "PUT")
						return Response.json({
							...server,
							...(body as object),
							deliveredAt: undefined,
							updatedAt: 2000,
						});
				}
				return Response.json({});
			}),
		);
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={qc}>
				<TranscriptContext.Provider value={ctx("TR1")}>
					<WritingBlock
						entryId="E1"
						blockKey="0.0"
						kind="email"
						attrs={{ subject: "周五会议改期" }}
						body="agent 原稿"
						composing={false}
					/>
				</TranscriptContext.Provider>
			</QueryClientProvider>,
		);
		await screen.findByText("已编辑");
		// 主人发出一条消息：orynd 附上这版改稿并标记送达；发消息走 WS 命令，客户端的改稿查询不会刷新
		server.deliveredAt = 1500;
		// 写作块仍挂载（没有重取），点「更多操作」→「恢复原稿」
		fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
		fireEvent.click(await screen.findByText("恢复原稿"));
		await waitFor(() =>
			expect(
				calls.some((c) => c.method === "PUT" || c.method === "DELETE"),
			).toBe(true),
		);
		const writes = calls.filter(
			(c) => c.method === "PUT" || c.method === "DELETE",
		);
		// 已送达：原稿作为新改稿 PUT 回去，agent 下回合才知道已恢复
		expect(writes.map((c) => c.method)).toEqual(["PUT"]);
		expect(writes[0]?.body).toMatchObject({ text: "agent 原稿" });
		await waitFor(() => expect(screen.queryByText("已编辑")).toBeNull());
	});

	it("行内改稿后立刻全屏、PUT 回包迟于全屏编辑器聚焦：全屏接着最新正文编辑，后续保存不丢这次改动", async () => {
		const draft = (text: string): ThreadDraft => ({
			entryId: "e1",
			block: "0.0",
			kind: "doc",
			title: "T",
			text,
			updatedAt: 1,
		});
		vi.spyOn(api, "GET").mockImplementation(async () =>
			ok({ drafts: [draft("AAA")] }),
		);
		// PUT 挂起，由用例决定何时回包
		const puts: { text: string; resolve: () => void }[] = [];
		vi.spyOn(api, "PUT").mockImplementation(
			(_path, init) =>
				new Promise((resolve) => {
					const { text } = (init as never as { body: { text: string } }).body;
					puts.push({ text, resolve: () => resolve(ok(draft(text))) });
				}) as never,
		);
		render(
			<QueryClientProvider client={new QueryClient()}>
				<TranscriptContext.Provider value={ctx("TR2")}>
					<WritingBlock
						entryId="e1"
						blockKey="0.0"
						kind="doc"
						attrs={{}}
						body="原稿"
						composing={false}
					/>
				</TranscriptContext.Provider>
			</QueryClientProvider>,
		);
		// 行内编辑器显示已存的 A
		const inlineEl = await waitFor(() => {
			const el = document.querySelector("[data-writing-editor]");
			if (!el?.textContent?.includes("AAA")) throw new Error("not ready");
			return el;
		});
		const inline = editorOf(inlineEl);
		// 行内改为 B
		act(() => {
			inline.commands.focus("end");
			inline.commands.insertContent(" BBB");
		});
		// 按下全屏按钮时编辑器失焦 → PUT(B) 发出（回包延迟）；松开后打开全屏
		act(() => {
			inline.commands.blur();
		});
		await waitFor(() => expect(puts.length).toBe(1));
		expect(puts[0]?.text).toContain("BBB");
		fireEvent.click(screen.getByTestId("writing-block-fullscreen"));
		const fullEl = await waitFor(() => {
			const el = screen
				.getByTestId("writing-block-full")
				.querySelector("[data-writing-editor]");
			if (!el) throw new Error("no full editor");
			return el;
		});
		const full = editorOf(fullEl);
		await waitFor(() => expect(full.isFocused).toBe(true));
		// PUT(B) 回包落地，缓存变为 B
		await act(async () => {
			puts[0]?.resolve();
			await flushDraftSaves("TR2");
		});
		expect(full.getMarkdown()).toContain("BBB");
		// 用户在全屏里接着改为 C 并保存：整块覆盖的 PUT 必须仍含 B
		act(() => {
			full.commands.focus("end");
			full.commands.insertContent(" CCC");
			full.commands.blur();
		});
		await waitFor(() => expect(puts.length).toBe(2));
		expect(puts[1]?.text).toContain("BBB");
		expect(puts[1]?.text).toContain("CCC");
		await act(async () => {
			puts[1]?.resolve();
			await flushDraftSaves("TR2");
		});
	});
});
