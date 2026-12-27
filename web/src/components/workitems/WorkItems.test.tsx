/**
 * 右栏「事项」与事项对话框（M49）。数据走 mock 后端（`mock/workitems.ts` 的夹具）。
 * - 右栏「进行中」：在做的先 5 件、「再显示 N 个」；计划中、已关闭各折成一行入口；每件两行以内，第二行是一句最新状态
 *   （在等什么 / 没动静 / 链接摘要），完成标准只在对话框里；「在等你」。
 * - 「在等你」：对得上右栏里的等你卡就聚焦它，派出的线程退成线程页深链。
 * - 一件都没有时整段不显示；「…」菜单里「新建事项」，建好后打开它。
 * - 对话框：链接视图（线程站内、PR 外链、未读取如实写）、时间线、评论；关闭被守卫拦下时列出未完成的工作并可「仍要关闭」；
 *   版本冲突提示刷新；等待必须写等什么。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	threads as fixtureThreads,
	M9_IDS,
	M46_IDS,
} from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { M49_ITEM_IDS } from "../../mock/workitems";
import { indexStore } from "../../state/stores";
import { BotRail } from "../assistant/BotRail";
import { useItemParam, WorkItemHost } from "./item-link";
import { DEFAULT_ITEM_ICON } from "./WorkItemCreateDialog";
import { WorkItemDialog } from "./WorkItemDialog";

let server: MockServer;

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
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

function Where() {
	const l = useLocation();
	return <span data-testid="where">{`${l.pathname}${l.search}`}</span>;
}

/** 主线页的事项对话框开合（同 AssistantPage 的 `MainlineItems`）。 */
function Items({ children }: { children?: React.ReactNode }) {
	const { item, close } = useItemParam();
	return (
		<WorkItemHost>
			{children}
			{item && <WorkItemDialog key={item} itemRef={item} onClose={close} />}
		</WorkItemHost>
	);
}

function mount(node: React.ReactNode, path = "/assistant/b/bot_primary") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Items>{node}</Items>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const rowOf = (n: number) =>
	document.querySelector(`[data-work-item="${n}"]`) as HTMLElement;

async function patch(n: number, body: Record<string, unknown>) {
	await server.handleFetch(
		new Request(`http://x/api/v1/work-items/${n}`, {
			method: "PATCH",
			body: JSON.stringify(body),
		}),
	);
}

describe("WorkItemsSection（右栏）", () => {
	it("进行中：先 6 件、「再显示 N 个」；计划中 / 已完成收着；每件一句最新状态、不写完成标准；站内打开的关闭即后退", async () => {
		mount(
			<BotRail
				botId="bot_primary"
				threadId={M9_IDS.main}
				main
				available
				compact={false}
				beside
				shown
				computer={null}
				onComputer={() => {}}
				onChat={() => {}}
				onMessage={() => {}}
			/>,
		);
		const section = await screen.findByTestId("bot-side-items");
		expect(
			within(section).getByRole("heading", { level: 3 }),
		).toHaveTextContent("进行中");
		const list = section.querySelector("ul") as HTMLElement;
		const active = () => list.querySelectorAll(":scope > [data-work-item]");
		await waitFor(() => expect(active()).toHaveLength(6));
		// 在等你的在前
		expect((active()[0] as HTMLElement).dataset.workItem).toBe(
			String(M49_ITEM_IDS.release),
		);
		fireEvent.click(
			within(section).getByRole("button", { name: "再显示 2 个" }),
		);
		expect(active()).toHaveLength(8);
		// 计划中、已完成默认收着；点开就地列出
		expect(
			within(screen.getByTestId("bot-side-done")).getByRole("button", {
				name: /已完成/,
			}),
		).toHaveAttribute("aria-expanded", "false");
		fireEvent.click(screen.getByRole("button", { name: /计划中/ }));
		expect(rowOf(19)).toBeTruthy();
		const release = rowOf(M49_ITEM_IDS.release);
		expect(release).not.toHaveTextContent("完成标准");
		expect(release).toHaveTextContent("1 个线程在跑 · PR #141 CI 失败");
		expect(rowOf(M49_ITEM_IDS.nightly)).toHaveTextContent("4 天没动静");
		expect(rowOf(17)).toHaveTextContent("在等：等上游合并");
		// 不列 worker：行里没有线程标题
		expect(release).not.toHaveTextContent("定时对话框两种模式");
		// 点行打开事项对话框（主线页里只改 ?item=）
		fireEvent.click(within(release).getAllByRole("link")[0] as HTMLElement);
		expect(screen.getByTestId("where")).toHaveTextContent(
			`/assistant/b/bot_primary?item=${M49_ITEM_IDS.release}`,
		);
		expect(await screen.findByTestId("work-item-dialog")).toBeInTheDocument();
		// 站内打开的：关闭即后退
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				/^\/assistant\/b\/bot_primary$/,
			),
		);
	});

	it("「在等你」：卡在右侧栏里就展开并聚焦它；派出的线程在侧栏里打开", async () => {
		mount(
			<BotRail
				botId="bot_primary"
				threadId={M9_IDS.main}
				main
				available
				compact={false}
				beside
				shown
				computer={null}
				onComputer={() => {}}
				onChat={() => {}}
				onMessage={() => {}}
			/>,
		);
		await waitFor(() => expect(rowOf(M49_ITEM_IDS.release)).toBeTruthy());
		fireEvent.click(
			within(rowOf(M49_ITEM_IDS.release)).getByRole("button", {
				name: "在等你",
			}),
		);
		expect(
			(document.activeElement as HTMLElement).dataset.attentionCard,
		).toMatch(/:cfm_01JDM48CONFIRM0000000001$/);
		fireEvent.click(
			within(rowOf(M49_ITEM_IDS.docker)).getByRole("button", {
				name: "在等你",
			}),
		);
		expect(await screen.findByTestId("worker-layer")).toBeVisible();
	});

	it("一件都没有：整段不显示；「…」菜单里新建事项，建好后打开它", async () => {
		mount(
			<BotRail
				botId={M46_IDS.writer}
				threadId="T-writer-main"
				main
				available
				compact={false}
				beside
				shown
				computer={null}
				onComputer={() => {}}
				onChat={() => {}}
				onMessage={() => {}}
			/>,
		);
		expect(await screen.findByTestId("bot-side-empty")).toBeVisible();
		expect(screen.queryByTestId("bot-side-items")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "新建事项" }));
		const title = await screen.findByPlaceholderText(/要交付的一件事/);
		// 图标必填：先预选一个 Nerd 字形（可换不可清空），不选也能直接建
		expect(screen.getByRole("button", { name: "图标" })).toHaveTextContent(
			DEFAULT_ITEM_ICON,
		);
		fireEvent.change(title, { target: { value: "写周报" } });
		fireEvent.click(screen.getByTestId("work-item-create-submit"));
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(/\?item=\d+$/),
		);
		expect(
			await screen.findByRole("dialog", { name: /写周报/ }),
		).toBeInTheDocument();
	});
});

describe("WorkItemDialog", () => {
	it("链接视图、时间线与评论", async () => {
		mount(null, `/assistant/b/bot_primary?item=${M49_ITEM_IDS.release}`);
		const dialog = await screen.findByTestId("work-item-dialog");
		const links = within(dialog).getByTestId("work-item-links");
		expect(
			within(links).getByRole("link", { name: /定时对话框两种模式/ }),
		).toHaveAttribute("href", `/t/${M9_IDS.spaceWorking}`);
		expect(
			within(links).getByRole("link", { name: /oryn-demo\/webapp #141/ }),
		).toHaveAttribute("href", "https://github.com/oryn-demo/webapp/pull/141");
		expect(links).toHaveTextContent("开着 · CI 失败");
		expect(links).toHaveTextContent("等你确认");
		const events = await within(dialog).findByTestId("work-item-events");
		expect(events).toHaveTextContent(
			"发布说明我看过了，changelog 再补一节迁移指南。",
		);
		const box = within(dialog).getByRole("textbox", { name: "评论" });
		fireEvent.change(box, { target: { value: "周五前发" } });
		fireEvent.click(within(dialog).getByRole("button", { name: "评论" }));
		await waitFor(() => expect(events).toHaveTextContent("周五前发"));
		expect(box).toHaveValue("");
	});

	it("没读到的 PR 如实写「未读取」", async () => {
		mount(null, "/assistant/b/bot_primary?item=17");
		const links = await screen.findByTestId("work-item-links");
		expect(links).toHaveTextContent("未读取：Oryn 没读到这个 PR，状态不明");
	});

	it("关闭被守卫拦下：列出未完成的工作，「仍要关闭（写理由）」以 force 关闭", async () => {
		mount(null, `/assistant/b/bot_primary?item=${M49_ITEM_IDS.release}`);
		const dialog = await screen.findByTestId("work-item-dialog");
		fireEvent.click(within(dialog).getByRole("button", { name: "完成" }));
		const open = await within(dialog).findByTestId("work-item-open-work");
		expect(open).toHaveTextContent("PRoryn-demo/webapp#141");
		expect(open).toHaveTextContent("线程定时对话框两种模式在跑");
		fireEvent.click(within(dialog).getByTestId("work-item-force"));
		const form = within(dialog).getByTestId("work-item-status-form");
		const submit = within(form).getByRole("button", { name: "仍要关闭" });
		expect(submit).toBeDisabled();
		fireEvent.change(within(form).getByRole("textbox"), {
			target: { value: "PR 由别人接手" },
		});
		fireEvent.click(submit);
		await waitFor(() =>
			expect(within(dialog).getByTestId("work-item-status")).toHaveAttribute(
				"data-status",
				"done",
			),
		);
		expect(dialog).toHaveTextContent("关闭说明：PR 由别人接手");
		expect(within(dialog).queryByTestId("work-item-open-work")).toBeNull();
	});

	it("版本冲突提示刷新；刷新后按最新的再改。等待必须写等什么", async () => {
		mount(null, `/assistant/b/bot_primary?item=${M49_ITEM_IDS.nightly}`);
		const dialog = await screen.findByTestId("work-item-dialog");
		// 打开之后 Bot 改了它
		await patch(M49_ITEM_IDS.nightly, {
			expectedVersion: 1,
			title: "nightly 全绿",
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "放回计划" }));
		fireEvent.click(await within(dialog).findByTestId("work-item-refresh"));
		await waitFor(() =>
			expect(screen.getByRole("dialog", { name: /nightly 全绿/ })).toBeTruthy(),
		);
		fireEvent.click(within(dialog).getByRole("button", { name: "等待…" }));
		const form = within(dialog).getByTestId("work-item-status-form");
		const submit = within(form).getByRole("button", { name: "等待…" });
		expect(submit).toBeDisabled();
		fireEvent.change(within(form).getByRole("textbox"), {
			target: { value: "等 CI 机器扩容" },
		});
		fireEvent.click(submit);
		await waitFor(() =>
			expect(dialog).toHaveTextContent("在等：等 CI 机器扩容"),
		);
	});

	it("直达的关闭时原地去掉参数", async () => {
		mount(null, `/assistant/b/bot_primary?item=${M49_ITEM_IDS.release}`);
		await screen.findByTestId("work-item-dialog");
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				/^\/assistant\/b\/bot_primary$/,
			),
		);
		expect(screen.queryByTestId("work-item-dialog")).toBeNull();
	});
});
