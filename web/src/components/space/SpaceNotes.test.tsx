/**
 * Space 笔记小节：两份分开显示、协调者那份按 Markdown、HTML 只当文字；主人编辑期间在别处改过时保留草稿并可覆盖；协调者刚改写过时清空被拒绝。
 * 数据走 mock 后端（修订号规则同 orynd）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { spaceKeys } from "../../api/space-queries";
import { M9_IDS, spaceNotes } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { answerConfirm } from "../../test/confirm";
import { SpaceNotes } from "./SpaceNotes";

let server: MockServer;
let qc: QueryClient;
const fixture = spaceNotes[M9_IDS.space];
if (!fixture) throw new Error("缺少笔记样例");

beforeEach(() => {
	server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<SpaceNotes space={{ id: M9_IDS.space, threadId: M9_IDS.spaceChat }} />
		</QueryClientProvider>,
	);
});

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

const stored = () => server.automation.spaceNotes.get(M9_IDS.space);
const elsewhere = (patch: Partial<typeof fixture>) =>
	server.automation.spaceNotes.set(M9_IDS.space, { ...fixture, ...patch });

const editor = async () => {
	const card = await screen.findByTestId("space-owner-notes");
	fireEvent.click(within(card).getByRole("button", { name: /编辑/ }));
	return within(screen.getByTestId("space-owner-editor"));
};

it("协调者的笔记里 HTML 只当文字，只能清空，不动主人的那份", async () => {
	const card = await screen.findByTestId("space-agent-notes");
	expect(card).toHaveTextContent("<b>截断</b>");
	expect(card.querySelector("b")).toBeNull();
	expect(within(card).queryByRole("textbox")).toBeNull();
	fireEvent.click(within(card).getByRole("button", { name: /清空/ }));
	await answerConfirm(true);
	await waitFor(() => expect(stored()?.notes).toBe(""));
	expect(stored()?.ownerNotes).toBe(fixture.ownerNotes);
});

it("协调者的笔记按 Markdown 排，网页图片只留链接", async () => {
	const card = await screen.findByTestId("space-agent-notes");
	elsewhere({
		notes:
			"## 计划\n\n- 先收 **Space 页**\n\n![进度](https://example.com/a.png)",
		notesRevision: 6,
	});
	await act(() => qc.invalidateQueries());
	const image = await within(card).findByRole("link", { name: "进度" });
	expect(image).toHaveAttribute("href", "https://example.com/a.png");
	expect(card.querySelector("img")).toBeNull();
	expect(within(card).getByRole("heading", { name: "计划" })).toBeVisible();
	expect(within(card).getByRole("listitem")).toHaveTextContent("先收 Space 页");
});

it("协调者刚改写过时清空被拒绝，并显示新内容", async () => {
	const card = await screen.findByTestId("space-agent-notes");
	elsewhere({ notes: "刚改写的计划", notesRevision: 6 });
	fireEvent.click(within(card).getByRole("button", { name: /清空/ }));
	await answerConfirm(true);
	expect(await within(card).findByRole("alert")).toHaveTextContent("没有清空");
	await waitFor(() =>
		expect(
			within(card).getByTestId("space-agent-notes-text"),
		).toHaveTextContent("刚改写的计划"),
	);
	expect(stored()?.notes).toBe("刚改写的计划");
});

it("主人编辑期间在别处改过：草稿保留，不能直接保存，可以选择覆盖", async () => {
	const form = await editor();
	const box = form.getByRole("textbox");
	fireEvent.change(box, { target: { value: "我的新要求" } });
	elsewhere({ ownerNotes: "另一台设备写的", ownerRevision: 3 });
	await act(() =>
		qc.invalidateQueries({ queryKey: spaceKeys.notes(M9_IDS.space) }),
	);
	expect(await form.findByRole("alert")).toHaveTextContent("另一台设备写的");
	expect(box).toHaveValue("我的新要求");
	expect(form.getByRole("button", { name: "保存" })).toBeDisabled();
	fireEvent.click(form.getByRole("button", { name: "用我的覆盖" }));
	await waitFor(() => expect(stored()?.ownerNotes).toBe("我的新要求"));
	await waitFor(() =>
		expect(screen.queryByTestId("space-owner-editor")).toBeNull(),
	);
});

it("保存时才发现冲突（没收到推送）：不丢草稿，不覆盖", async () => {
	const form = await editor();
	const box = form.getByRole("textbox");
	fireEvent.change(box, { target: { value: "我的新要求" } });
	elsewhere({ ownerNotes: "另一台设备写的", ownerRevision: 3 });
	fireEvent.click(form.getByRole("button", { name: "保存" }));
	expect(await form.findByRole("alert")).toHaveTextContent("另一台设备写的");
	expect(box).toHaveValue("我的新要求");
	expect(stored()?.ownerNotes).toBe("另一台设备写的");
	fireEvent.click(form.getByRole("button", { name: "放弃我的改动" }));
	expect(box).toHaveValue("另一台设备写的");
});

it("取消时有没保存的字先问：不放弃就接着编辑", async () => {
	const form = await editor();
	const box = form.getByRole("textbox");
	fireEvent.change(box, { target: { value: "写了一半" } });
	fireEvent.click(form.getByRole("button", { name: "取消" }));
	await answerConfirm(false);
	expect(box).toHaveValue("写了一半");
	fireEvent.click(form.getByRole("button", { name: "取消" }));
	await answerConfirm(true);
	await waitFor(() =>
		expect(screen.queryByTestId("space-owner-editor")).toBeNull(),
	);
	expect(stored()?.ownerNotes).toBe(fixture.ownerNotes);
});
