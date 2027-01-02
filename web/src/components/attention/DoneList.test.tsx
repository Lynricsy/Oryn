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
import type { Thread } from "../../api/client";
import { MockServer } from "../../mock/server";
import { InboxPage } from "../../pages/InboxPage";
import { realtime } from "../../realtime/socket";
import { clearKeptDrafts } from "../../state/kept-drafts";
import { notificationsStore } from "../../state/notifications";
import { dropThreadStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";

// 钉在当天下午：刚过零点时演示数据里还没有「今天」做完的活。
// `mock/fixtures` 的 `NOW` 在载入时就定下，所以要赶在 import 之前；放进 `beforeEach`，夜里跑两边会对不上
vi.hoisted(() => {
	vi.setSystemTime(new Date().setHours(14, 37, 0, 0));
});

const ITER = "space:spc_01JD0000000000000000ITER01";

let server: MockServer;
let missing: RegExp | null = null;
/** 清单里一条记录都没有：上线前就做完、对话也取不出话的 */
let unrecorded = false;
/** 通知清单读到了没有 */
let notesLoaded = true;
/** 结论清单先压住不回 */
let hold: Promise<void> | null = null;
let release: () => void = () => {};

async function mount(scene = "many"): Promise<void> {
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
			if (req.url.endsWith("/thread-results")) {
				if (hold) await hold;
				if (unrecorded) return Response.json({ results: [] });
			}
			if (req.url.includes("/api/v1/assistant/attention"))
				return Response.json({ waiting: [], running: {}, upcoming: [] });
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll([...server.threads.values()], 1);
	// 通知清单平时由外壳读
	notificationsStore.setState({ loaded: notesLoaded });
	await page();
}

async function page(): Promise<void> {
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
	// 结论取到之前不画
	await waitFor(
		() =>
			expect(
				document.querySelector('[data-inbox-state="ready"]'),
			).not.toBeNull(),
		{ timeout: 3000 },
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
	unrecorded = false;
	notesLoaded = true;
	hold = null;
	clearKeptDrafts();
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
	it("按谁派的分块，自己开的在最前；每块前三件写完整，其余一行，一件都不藏", async () => {
		await mount();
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
		await page();
		expect(
			[...document.querySelectorAll<HTMLElement>("[data-done-group]")]
				.map((g) => g.dataset.doneGroup)
				.slice(0, 2),
		).toEqual(["own", ITER]);
	});

	it("要留意的超过三件也都写完整，排在块内最前", async () => {
		await mount();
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
		await mount("long");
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
		await mount();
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
		await mount();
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
		await mount();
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
		await mount();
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

	it("写了一半的话，收起、换一条、离开这一页再回来都还在", async () => {
		await mount();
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
		await page();
		openRow(a);
		expect(field(a).value).toBe("写了一半");
	});

	it("键盘和读屏：念得出是哪一条；展开后焦点还在标题上，标完落到下一条", async () => {
		await mount();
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

	/** 点开第一件并写上半句 */
	async function reading(text = "写了一半") {
		await mount();
		const id = idOf(rows(group(ITER))[0]);
		openRow(id);
		await within(row(id)).findByPlaceholderText("让它接着改");
		const field = () =>
			within(row(id)).getByPlaceholderText<HTMLTextAreaElement>("让它接着改");
		fireEvent.change(field(), { target: { value: text } });
		return { id, field };
	}
	const elsewhere = (id: string, p: Partial<Thread>) =>
		act(() => {
			const t = indexStore.getState().threads[id];
			if (t) indexStore.getState().upsertThread({ ...t, ...p });
		});

	it.each<[string, boolean, Partial<Thread>]>([
		// 归档不会停下正在跑的活，这几种不在这里给
		[
			"又开始跑了",
			false,
			{ state: "working", lastMessageAt: Date.now() + 1000 },
		],
		["已标为看过", true, { unread: false }],
		["在等你回答", false, { state: "awaiting_input" }],
		["已归档", false, { archivedAt: 1 }],
	])("正读着的那条不被收走：%s", async (why, archivable, change) => {
		const { id, field } = await reading();
		const before = rows(group(ITER)).map(idOf);
		const el = field();
		el.focus();
		elsewhere(id, change);
		// 位置、输入框和写了一半的话都没动，也不在别的分节里重复列出来
		expect(rows(group(ITER)).map(idOf)).toEqual(before);
		expect(field()).toBe(el);
		expect(el).toHaveFocus();
		expect(el.value).toBe("写了一半");
		expect(within(row(id)).getByRole("status")).toHaveTextContent(why);
		expect(
			within(row(id)).queryByRole("button", { name: "归档" }) !== null,
		).toBe(archivable);
		expect(document.querySelectorAll(`[data-inbox-row="${id}"]`)).toHaveLength(
			1,
		);
		// 主人自己收起，才离开
		fireEvent.click(within(row(id)).getByRole("button", { name: "收起" }));
		await waitFor(() =>
			expect(document.querySelector(`[data-done-row="${id}"]`)).toBeNull(),
		);
	});

	it("别处的变动来过又做完了：还是同一条，标记撤掉", async () => {
		const { id, field } = await reading();
		elsewhere(id, { state: "working" });
		elsewhere(id, { state: "idle", lastMessageAt: Date.now() + 5000 });
		expect(within(row(id)).queryByText("又开始跑了")).toBeNull();
		expect(field().value).toBe("写了一半");
		expect(idOf(rows(group(ITER))[0])).toBe(id);
	});

	it("主人自己点看完、发出回复的，照样当场收走", async () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
		const { id, field } = await reading("接着改");
		fireEvent.keyDown(field(), { key: "Enter" });
		elsewhere(id, { state: "working" });
		await waitFor(() =>
			expect(document.querySelector(`[data-done-row="${id}"]`)).toBeNull(),
		);
		expect(cmd).toHaveBeenCalled();
		const next = idOf(rows(group(ITER))[0]);
		openRow(next);
		fireEvent.click(within(row(next)).getByRole("button", { name: "看完了" }));
		await waitFor(() =>
			expect(document.querySelector(`[data-done-row="${next}"]`)).toBeNull(),
		);
	});

	it("回复没发出去：这条留着，话也在", async () => {
		vi.spyOn(realtime, "cmd").mockRejectedValue(new Error("断了"));
		const { id, field } = await reading("接着改");
		fireEvent.keyDown(field(), { key: "Enter" });
		expect(await within(row(id)).findByText("断了")).toBeVisible();
		elsewhere(id, { state: "working" });
		expect(field().value).toBe("接着改");
		expect(within(row(id)).getByRole("status")).toHaveTextContent("又开始跑了");
	});

	it("点一个文件，就在它下面看这次的改动", async () => {
		await mount();
		const id = idOf(rows(group("own"))[0]);
		openRow(id);
		const file = await waitFor(() => {
			const el = row(id).querySelector<HTMLElement>("[data-done-file]");
			if (!el) throw new Error("文件还没列出来");
			return el;
		});
		fireEvent.click(file);
		expect(file).toHaveAttribute("aria-expanded", "true");
		const diff = await waitFor(() => {
			const el = file.parentElement?.querySelector("[data-card-preview]");
			if (!el?.textContent?.includes("regroup")) throw new Error("还没取到");
			return el;
		});
		expect(diff).toBeVisible();
		fireEvent.click(file);
		expect(row(id).querySelector("[data-card-preview]")).toBeNull();
	});

	it("结论取到之前先不画做完的那节，也不画它下面的", async () => {
		hold = new Promise<void>((r) => {
			release = r;
		});
		const mounted = mount();
		await waitFor(() =>
			expect(
				document.querySelector('[data-inbox-section="stopped"]'),
			).not.toBeNull(),
		);
		expect(document.querySelector('[data-inbox-section="ready"]')).toBeNull();
		expect(document.querySelector('[data-inbox-section="running"]')).toBeNull();
		release();
		await mounted;
		expect(
			document.querySelector('[data-inbox-section="running"]'),
		).not.toBeNull();
		for (const r of rows(group(ITER)).slice(0, 3))
			expect(r.querySelector("[data-inbox-preview]")).not.toBeNull();
	});

	it("什么都没留下的线程：写完成通知的正文，不报错", async () => {
		missing = /\/threads\/[^/]+\/result$/;
		unrecorded = true;
		await mount();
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

	it("没有结论的等一下通知的正文；通知一直读不到也照样画出来", async () => {
		unrecorded = true;
		notesLoaded = false;
		const shown = mount();
		await act(() => new Promise((ok) => setTimeout(ok, 500)));
		expect(document.querySelector("[data-done-row]")).toBeNull();
		await shown;
	});

	it("停下时没说话的：不拿上一轮的完成通知顶上", async () => {
		await mount("edge");
		const id = idOf(
			rows(document.body).find((r) =>
				r.textContent?.includes("重拍发版说明的配图"),
			),
		);
		act(() => {
			notificationsStore.setState({
				items: [
					{
						id: "ntf_1",
						threadId: id,
						kind: "done",
						title: "",
						body: "上一轮说的话",
						createdAt: Date.now(),
					} as never,
				],
			});
		});
		expect(await within(row(id)).findByText("中途停下")).toBeVisible();
		expect(within(row(id)).queryByText("上一轮说的话")).toBeNull();
	});

	it("控制面还没有这个接口：照旧版的样子，一行一条，点了进对话，仍能标已读和归档", async () => {
		missing = /\/thread-results$/;
		await mount();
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
