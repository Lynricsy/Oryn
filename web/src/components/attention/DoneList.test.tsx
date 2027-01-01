/**
 * 收件箱「做完了」：按谁派的分块、前三件写完整其余一行、要留意的永远完整、按天隔开；就地标看完、整块标完、放回去、归档、
 * 回一句（拼音组字不误发、草稿还在）；没有记录、旧控制面时怎么退回。数据走 mock 后端的几十条。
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
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import { InboxPage } from "../../pages/InboxPage";
import { realtime } from "../../realtime/socket";
import { notificationsStore } from "../../state/notifications";
import { dropThreadStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";

const ITER = "space:spc_01JD0000000000000000ITER01";

let server: MockServer;
let missing: RegExp | null = null;

function mount(scene = "many"): void {
	localStorage.setItem("oryn.mock.done", scene);
	server = new MockServer();
	server.ownerQuestions.open.length = 0;
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (missing?.test(new URL(req.url).pathname))
				return Response.json(
					{ code: "not_found", message: "no such endpoint" },
					{ status: 404 },
				);
			if (req.url.includes("/api/v1/assistant/attention"))
				return Response.json({ waiting: [], running: {}, upcoming: [] });
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll([...server.threads.values()], 1);
	page();
}

function page(): void {
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<InboxPage />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	for (const id of Object.keys(indexStore.getState().threads))
		dropThreadStore(id);
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [] });
	toastsStore.setState({ toasts: [] });
	localStorage.clear();
	missing = null;
});

const group = (key: string) => {
	const el = document.querySelector<HTMLElement>(`[data-done-group="${key}"]`);
	if (!el) throw new Error(`没有这一块：${key}`);
	return el;
};
const rows = (el: ParentNode) => [
	...el.querySelectorAll<HTMLElement>("[data-done-row]:not([inert])"),
];
const idOf = (el: HTMLElement | undefined) => el?.dataset.doneRow ?? "";
const row = (id: string) => {
	const el = document.querySelector<HTMLElement>(`[data-done-row="${id}"]`);
	if (!el) throw new Error(`没有这一行：${id}`);
	return el;
};
const openRow = (id: string) => {
	const b = row(id).querySelector("button[aria-expanded]");
	if (b) fireEvent.click(b);
};
const seenKey = (id: string) =>
	within(row(id)).getByRole("button", { name: /^看完了：/ });
const unread = (id: string) => indexStore.getState().threads[id]?.unread;

describe("收件箱：做完的活", () => {
	it("按谁派的分块，自己开的在最前；每块前三件写完整，其余一行，一件都不藏", () => {
		mount();
		const groups = [
			...document.querySelectorAll<HTMLElement>("[data-done-group]"),
		];
		expect(groups[0]?.dataset.doneGroup).toBe("own");
		expect(groups.length).toBeGreaterThan(3);
		for (const g of groups) {
			const brief = rows(g).map((r) => r.dataset.brief === "true");
			expect(brief).toEqual(brief.map((_, i) => i >= 3));
		}
		expect(rows(group(ITER))).toHaveLength(14);
		// 别人派的比自己开的都新时，自己开的还是最前
		const t = indexStore.getState().threads[idOf(rows(group(ITER))[13])];
		cleanup();
		act(() => {
			if (t)
				indexStore
					.getState()
					.upsertThread({ ...t, lastMessageAt: Date.now() + 60_000 });
		});
		page();
		expect(
			[...document.querySelectorAll<HTMLElement>("[data-done-group]")]
				.map((g) => g.dataset.doneGroup)
				.slice(0, 2),
		).toEqual(["own", ITER]);
	});

	it("要留意的超过三件也都写完整，排在块内最前", () => {
		mount();
		const ids = rows(group(ITER)).slice(8, 13).map(idOf);
		act(() => {
			for (const id of ids) {
				const t = indexStore.getState().threads[id];
				if (!t) continue;
				indexStore.getState().upsertThread({
					...t,
					review: {
						enabled: true,
						state: "accepted",
						backs: 2,
						items: 1,
						changedAt: 0,
					},
				});
			}
		});
		const now = rows(group(ITER));
		expect(now.slice(0, 5).map(idOf)).toEqual(ids);
		expect(now.map((r) => r.dataset.brief === "true")).toEqual(
			now.map((_, i) => i >= 5),
		);
	});

	it("一块超过三十件按天隔开，仍然全都列出来；能一次看完一天的", async () => {
		mount("long");
		const g = group(ITER);
		const before = rows(g).length;
		expect(before).toBeGreaterThan(30);
		const day = g.querySelector<HTMLElement>('[data-done-day="yesterday"]');
		if (!day) throw new Error("没有昨天");
		const mine: string[] = [];
		for (
			let el = day.nextElementSibling as HTMLElement | null;
			el?.dataset.doneRow;
			el = el.nextElementSibling as HTMLElement | null
		)
			mine.push(el.dataset.doneRow);
		expect(mine.length).toBeGreaterThan(1);
		fireEvent.click(within(day).getByRole("button", { name: "都看完了" }));
		await waitFor(() => expect(rows(g)).toHaveLength(before - mine.length));
		expect(mine.every((id) => unread(id) === false)).toBe(true);
		// 只剩不到三十件也不中途换排法
		expect(g.querySelector('[data-done-day="today"]')).not.toBeNull();
	});

	it("标看完：撤掉这一条，后一件补成完整的；能放回原处", async () => {
		mount();
		const before = rows(group(ITER)).map(idOf);
		const [a = "", , , d = ""] = before;
		expect(row(d).dataset.brief).toBe("true");
		fireEvent.click(seenKey(a));
		await waitFor(() => expect(unread(a)).toBe(false));
		await waitFor(() =>
			expect(document.querySelector(`[data-done-row="${a}"]`)).toBeNull(),
		);
		expect(row(d).dataset.brief).toBeUndefined();
		expect(server.threads.get(a)?.unread).toBe(false);
		const undo = toastsStore.getState().toasts.at(-1)?.action;
		act(() => undo?.run());
		await waitFor(() => expect(rows(group(ITER)).map(idOf)).toEqual(before));
	});

	it("整块看完只动这一块，一次放得回去", async () => {
		mount();
		const own = rows(group("own")).map(idOf);
		const ids = rows(group(ITER)).map(idOf);
		const head = group(ITER).firstElementChild as HTMLElement;
		fireEvent.click(within(head).getByRole("button", { name: "都看完了" }));
		await waitFor(() =>
			expect(document.querySelector(`[data-done-group="${ITER}"]`)).toBeNull(),
		);
		expect(ids.every((id) => unread(id) === false)).toBe(true);
		expect(own.every((id) => unread(id) === true)).toBe(true);
		act(() => toastsStore.getState().toasts.at(-1)?.action?.run());
		await waitFor(() => expect(rows(group(ITER)).map(idOf)).toEqual(ids));
	});

	it("点开后能归档，归档的离开收件箱", async () => {
		mount();
		const id = idOf(rows(group(ITER))[0]);
		openRow(id);
		fireEvent.click(within(row(id)).getByRole("button", { name: "归档" }));
		await waitFor(() =>
			expect(server.threads.get(id)?.archivedAt).toBeTruthy(),
		);
		await waitFor(() =>
			expect(document.querySelector(`[data-done-row="${id}"]`)).toBeNull(),
		);
	});

	it("回一句：拼音组字时的回车不发，组完再按才发一次", async () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
		mount();
		const id = idOf(rows(group(ITER))[0]);
		openRow(id);
		const input = within(row(id)).getByPlaceholderText("让它接着改");
		const sent = () =>
			cmd.mock.calls.filter(([, c]) => c.type === "prompt").length;
		fireEvent.compositionStart(input);
		fireEvent.change(input, { target: { value: "jie zhe" } });
		fireEvent.keyDown(input, {
			key: "Enter",
			keyCode: 229,
			isComposing: true,
		});
		expect(sent()).toBe(0);
		fireEvent.compositionEnd(input);
		fireEvent.change(input, { target: { value: "接着把英文也改了" } });
		await act(() => new Promise((r) => setTimeout(r, 20)));
		fireEvent.keyDown(input, { key: "Enter" });
		await waitFor(() => expect(sent()).toBe(1));
	});

	it("写了一半的话，收起、换一条、离开这一页再回来都还在", () => {
		mount();
		const [a = "", b = ""] = rows(group(ITER)).map(idOf);
		const field = (id: string) =>
			within(row(id)).getByPlaceholderText<HTMLTextAreaElement>("让它接着改");
		openRow(a);
		fireEvent.change(field(a), { target: { value: "写了一半" } });
		openRow(a);
		expect(within(row(a)).queryByPlaceholderText("让它接着改")).toBeNull();
		openRow(b);
		expect(field(b).value).toBe("");
		openRow(a);
		expect(field(a).value).toBe("写了一半");
		cleanup();
		page();
		openRow(a);
		expect(field(a).value).toBe("写了一半");
	});

	it("键盘和读屏：念得出是哪一条；展开后焦点还在标题上，标完落到下一条", async () => {
		mount();
		const before = rows(group(ITER)).map(idOf);
		const [a = "", b = "", , , brief = ""] = before;
		expect(await screen.findByRole("region", { name: "Oryn借鉴、迭代" })).toBe(
			group(ITER),
		);
		const key = seenKey(a);
		const title = row(a).querySelector("button[aria-expanded]")?.textContent;
		expect(key).toHaveAccessibleName(`看完了：${title}`);

		const head = (id: string) =>
			row(id).querySelector<HTMLElement>("button[aria-expanded]");
		head(brief)?.focus();
		openRow(brief);
		expect(head(brief)).toHaveAttribute("aria-expanded", "true");
		expect(head(brief)).toHaveFocus();
		openRow(brief);
		expect(head(brief)).toHaveAttribute("aria-expanded", "false");
		expect(head(brief)).toHaveFocus();

		key.focus();
		fireEvent.click(key);
		expect(seenKey(b)).toHaveFocus();
		await waitFor(() => expect(unread(a)).toBe(false));
		expect(seenKey(b)).toHaveFocus();
	});

	it("什么都没留下的线程：写完成通知的正文，不报错", async () => {
		missing = /\/threads\/[^/]+\/result$/;
		mount();
		const id = idOf(rows(group(ITER))[0]);
		act(() =>
			notificationsStore.setState({
				items: [
					{
						id: "ntf_1",
						threadId: id,
						kind: "done",
						title: "",
						body: "只留下了这句通知",
						createdAt: Date.now(),
					} as never,
				],
			}),
		);
		openRow(id);
		expect(await within(row(id)).findByText("只留下了这句通知")).toBeVisible();
		expect(within(row(id)).queryByRole("alert")).toBeNull();
	});

	it("控制面还没有这个接口：照旧版的样子，一行一条，点了进对话，仍能标已读和归档", async () => {
		missing = /\/thread-results$/;
		mount();
		await waitFor(() =>
			expect(document.querySelector("[data-done-group]")).toBeNull(),
		);
		const line = document.querySelector<HTMLElement>(
			'[data-inbox-section="ready"] [data-inbox-row]',
		);
		const id = line?.dataset.inboxRow ?? "";
		expect(line).toHaveAttribute("href", `/t/${id}`);
		const li = line?.closest("li") as HTMLElement;
		expect(
			within(li).getByRole("button", { name: /归档/ }),
		).toBeInTheDocument();
		fireEvent.click(within(li).getByRole("button", { name: "标为已读" }));
		await waitFor(() => expect(unread(id)).toBe(false));
	});
});
