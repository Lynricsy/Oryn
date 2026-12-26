/**
 * 项目待办清单：顺序与已完成段折叠、添加、勾选（乐观进已完成段）、下移、只读，以及派发（预填首屏、直接开线程）。
 * fetch 桩见 projects-test-kit。
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProjectTodo } from "../../api/project-todos-queries";
import {
	kit,
	ORYN,
	resetKit,
	Where,
} from "../../pages/projects/projects-test-kit";
import { indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { ProjectTodoList } from "./ProjectTodoList";

function todo(
	id: string,
	text: string,
	p: Partial<ProjectTodo> = {},
): ProjectTodo {
	return {
		id,
		text,
		origin: "owner",
		revision: 0,
		createdAt: 1,
		updatedAt: 1,
		...p,
	};
}

const A = todo("ptd_A", "第一条");
const B = todo("ptd_B", "第二条\n细节");
const C = todo("ptd_C", "做完了", { doneAt: 5 });

function show(readOnly = false) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={["/projects/x"]}>
				<ProjectTodoList
					projectId={ORYN.id}
					readOnly={readOnly}
					variant="card"
				/>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const rows = () =>
	screen
		.queryAllByTestId("project-todo-row")
		.map((r) => r.getAttribute("data-todo"));
const row = (id: string) =>
	screen
		.getAllByTestId("project-todo-row")
		.find((r) => r.getAttribute("data-todo") === id) as HTMLElement;
const writes = () =>
	kit.writes
		.filter((w) => w.path.includes("/todos"))
		.map((w) => [w.method, w.path, w.body]);

beforeEach(() => {
	resetKit();
	kit.todos[ORYN.id] = [A, B, C];
});

afterEach(() => {
	vi.unstubAllGlobals();
	uiStore.setState({ homeSeed: null });
	indexStore.getState().setAll([], 0);
	toastsStore.setState({ toasts: [] });
});

describe("ProjectTodoList", () => {
	it("未完成按序显示，已完成收起；点「已完成 1 条」后可见", async () => {
		show();
		await waitFor(() => expect(rows()).toEqual([A.id, B.id]));
		// 多行文本只显示首行，可展开
		const body = within(row(B.id)).getByRole("button", { name: "第二条" });
		expect(body).toHaveAttribute("aria-expanded", "false");
		fireEvent.click(body);
		expect(row(B.id)).toHaveTextContent("细节");
		fireEvent.click(screen.getByRole("button", { name: "已完成 1 条" }));
		expect(rows()).toEqual([A.id, B.id, C.id]);
		expect(
			within(row(C.id)).getByRole("checkbox", { name: "重新打开：做完了" }),
		).toBeChecked();
	});

	it("agent 勾选的已完成项显示勾选线程与提交前 7 位", async () => {
		const hash = "0123456789abcdef0123456789abcdef01234567";
		kit.todos[ORYN.id] = [
			A,
			todo("ptd_D", "早修好了", {
				doneAt: 6,
				doneThreadId: "T-checker",
				doneCommit: hash,
			}),
		];
		show();
		await waitFor(() => expect(rows()).toEqual([A.id]));
		fireEvent.click(screen.getByRole("button", { name: "已完成 1 条" }));
		const meta = within(row("ptd_D")).getByTestId("project-todo-done-by");
		expect(
			within(meta).getByRole("link", { name: "由线程勾选" }),
		).toHaveAttribute("href", "/t/T-checker");
		expect(within(meta).getByText("0123456")).toHaveAttribute(
			"title",
			`提交 ${hash}`,
		);
		expect(within(row(A.id)).queryByTestId("project-todo-done-by")).toBeNull();
	});

	it("添加：输入回车发 POST，输入框清空", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(screen.getByRole("button", { name: "添加待办…" }));
		const box = screen.getByRole("textbox", { name: "添加待办…" });
		fireEvent.change(box, { target: { value: "  补测试 " } });
		fireEvent.keyDown(box, { key: "Enter" });
		await waitFor(() =>
			expect(writes()).toEqual([
				["POST", `/api/v1/projects/${ORYN.id}/todos`, { text: "补测试" }],
			]),
		);
		await waitFor(() => expect(box).toHaveValue(""));
		await waitFor(() => expect(rows()).toHaveLength(3));
		// Shift+Enter 不提交
		fireEvent.change(box, { target: { value: "一行" } });
		fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
		expect(writes()).toHaveLength(1);
	});

	it("勾选：立刻进已完成段，发 PATCH done", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(A.id)).getByRole("checkbox", { name: "标记完成：第一条" }),
		);
		await waitFor(() => expect(rows()).toEqual([B.id]));
		expect(
			screen.getByRole("button", { name: "已完成 2 条" }),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(writes()).toEqual([
				["PATCH", `/api/v1/projects/${ORYN.id}/todos/${A.id}`, { done: true }],
			]),
		);
	});

	it("菜单「下移」发 PUT 新顺序", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(A.id)).getByRole("button", { name: "更多操作" }),
		);
		fireEvent.click(screen.getByRole("menuitem", { name: "下移" }));
		await waitFor(() => expect(rows()).toEqual([B.id, A.id]));
		await waitFor(() =>
			expect(writes()).toEqual([
				["PUT", `/api/v1/projects/${ORYN.id}/todos`, { ids: [B.id, A.id] }],
			]),
		);
	});

	it("只读：没有添加行，复选框不可用，没有行尾操作", async () => {
		show(true);
		await waitFor(() => expect(rows()).toHaveLength(2));
		expect(screen.queryByRole("button", { name: "添加待办…" })).toBeNull();
		expect(
			within(row(A.id)).getByRole("checkbox", { name: "标记完成：第一条" }),
		).toBeDisabled();
		expect(screen.queryByRole("button", { name: "更多操作" })).toBeNull();
		expect(screen.queryByRole("button", { name: "交给 Agent" })).toBeNull();
		expect(screen.queryByRole("button", { name: "清除已完成" })).toBeNull();
	});

	it("Space 协调者登记、完成、改过的都写明，点开能看到修改前的文字与依据", async () => {
		const chat = "T-chat";
		kit.todos[ORYN.id] = [
			{ ...A, spaceEditedAt: 4, lastEdit: { by: "owner", at: 5 } },
			{ ...B, origin: "agent", sourceThreadId: chat, sourceSpace: true },
			{ ...C, doneThreadId: chat, doneSpace: true },
		];
		kit.todoSpaceEdits[A.id] = [
			{
				threadId: chat,
				at: 4,
				action: "text",
				beforeText: "主人原来的字",
				afterText: "第一条",
				basis: "主人要求",
			},
		];
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		expect(
			within(row(B.id)).getByRole("link", { name: "由 Space 协调者添加" }),
		).toHaveAttribute("href", `/t/${chat}`);
		expect(within(row(B.id)).queryByText(/改过文字/)).toBeNull();
		// 主人之后又改过，协调者写的字仍可能在里面，标记保留
		fireEvent.click(
			within(row(A.id)).getByRole("button", { name: "Space 协调者改过文字" }),
		);
		expect(await screen.findByText("主人原来的字")).toBeInTheDocument();
		expect(screen.getByText("依据：主人要求")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: /已完成 1 条/ }));
		expect(screen.getByText("由 Space 协调者完成")).toBeInTheDocument();
	});

	it("「交给 Agent」把原文、项目与待办 id 交给首屏并跳过去", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(B.id)).getByRole("button", { name: "交给 Agent" }),
		);
		expect(uiStore.getState().homeSeed).toEqual({
			text: B.text,
			projectId: ORYN.id,
			todoId: B.id,
		});
		expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
	});

	it("菜单「直接开线程」用项目默认配置建线程并提示", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(A.id)).getByRole("button", { name: "更多操作" }),
		);
		fireEvent.click(screen.getByRole("menuitem", { name: "直接开线程" }));
		await waitFor(() =>
			expect(kit.writes.filter((w) => w.path === "/api/v1/threads")).toEqual([
				{
					method: "POST",
					path: "/api/v1/threads",
					body: {
						projectId: ORYN.id,
						prompt: A.text,
						executor: { kind: "new_orb" },
						todoId: A.id,
					},
				},
			]),
		);
		await waitFor(() =>
			expect(toastsStore.getState().toasts.map((x) => x.text)).toContain(
				"已为这条待办开了新线程",
			),
		);
	});

	it.each([
		["主人登记的", {}, true],
		["协调者只重新打开过的", { lastEdit: { by: "space", at: 3 } }, true],
		["agent 登记的", { origin: "agent" }, false],
		["助手登记的", { origin: "assistant" }, false],
		["协调者改过的", { spaceEditedAt: 3 }, false],
		["助手最后动过的", { lastEdit: { by: "assistant", at: 3 } }, false],
	] as const)(
		"%s待办交给 agent：里面的密钥引用是否算主人授权",
		async (_, patch, own) => {
			kit.todos[ORYN.id] = [todo("ptd_S", "部署，用 @s:prod", patch)];
			show();
			await waitFor(() => expect(rows()).toHaveLength(1));
			const text = own ? "部署，用 @s:prod" : "部署，用 @ s:prod";
			fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
			fireEvent.click(screen.getByRole("menuitem", { name: "直接开线程" }));
			await waitFor(() =>
				expect(
					kit.writes.find((w) => w.path === "/api/v1/threads")?.body,
				).toMatchObject({ prompt: text }),
			);
			fireEvent.click(screen.getByRole("button", { name: "交给 Agent" }));
			expect(uiStore.getState().homeSeed?.text).toBe(text);
		},
	);

	it("编辑没存成：编辑框不关、字还在，再按回车存成才关", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(A.id)).getByRole("button", { name: "更多操作" }),
		);
		fireEvent.click(screen.getByRole("menuitem", { name: "编辑" }));
		const box = () => within(row(A.id)).queryByRole("textbox");
		fireEvent.change(box() as HTMLElement, { target: { value: "改了很久" } });
		const online = globalThis.fetch;
		vi.stubGlobal("fetch", async (input: RequestInfo | URL, i?: RequestInit) =>
			new Request(input, i).method === "PATCH"
				? new Response(null, { status: 502 })
				: online(input, i),
		);
		const before = toastsStore.getState().toasts.length;
		fireEvent.blur(box() as HTMLElement);
		await waitFor(() =>
			expect(toastsStore.getState().toasts.length).toBeGreaterThan(before),
		);
		expect(box()).toHaveValue("改了很久");
		vi.stubGlobal("fetch", online);
		fireEvent.keyDown(box() as HTMLElement, { key: "Enter" });
		await waitFor(() => expect(box()).toBeNull());
		expect(kit.todos[ORYN.id]?.[0]?.text).toBe("改了很久");
	});

	it("保存途中接着改又按回车：先后两次都存，存完才关", async () => {
		show();
		await waitFor(() => expect(rows()).toHaveLength(2));
		fireEvent.click(
			within(row(A.id)).getByRole("button", { name: "更多操作" }),
		);
		fireEvent.click(screen.getByRole("menuitem", { name: "编辑" }));
		const box = () => within(row(A.id)).queryByRole("textbox");
		const enter = (value: string) => {
			fireEvent.change(box() as HTMLElement, { target: { value } });
			fireEvent.keyDown(box() as HTMLElement, { key: "Enter" });
		};
		enter("第一版");
		enter("第二版");
		await waitFor(() => expect(box()).toBeNull());
		expect(writes().map((w) => w[2])).toEqual([
			{ text: "第一版" },
			{ text: "第二版" },
		]);
	});
});
