/**
 * 「接下来」的「建议」组（M49）：组在最后、先显示 3 条；链接 chip（GitHub 新窗口、站内 `/items/<n>` 站内导航、别的协议不渲染）；
 * 展开能看到将发出的 ask；开始 / 不要了后离场；409 已处理时提示并离场；跨 Bot 时写 Bot 名。走 mock 后端（`MockPatrol`）。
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
import type { AttentionUpcoming } from "../../lib/attention";
import { M44_IDS } from "../../mock/fixtures";
import { M49_PATROL_IDS } from "../../mock/patrol";
import { MockServer } from "../../mock/server";
import { toastsStore } from "../../state/toasts";
import { suggestionLink } from "./SuggestionList";
import { UpcomingList } from "./UpcomingList";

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
});

afterEach(() => {
	vi.unstubAllGlobals();
	toastsStore.setState({ toasts: [] });
});

function mount(ui: React.ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{ui}</MemoryRouter>
		</QueryClientProvider>,
	);
}

const NOW = Date.now();

function items(): AttentionUpcoming[] {
	const schedule: AttentionUpcoming = {
		kind: "schedule",
		botId: M44_IDS.researcher,
		id: "sch_x",
		name: "早报",
		nextRunAt: NOW + 3600_000 * 5,
	};
	return [
		schedule,
		...server.patrol.upcoming().filter((s) => s.botId === M44_IDS.researcher),
	];
}

const rows = () =>
	[...document.querySelectorAll<HTMLElement>("[data-suggestion]")].filter(
		(el) => el.closest("li")?.getAttribute("aria-hidden") !== "true",
	);

describe("建议组", () => {
	it("排在最后、先显示 3 条，再显示其余；链接 chip 与 ask 全文", async () => {
		mount(<UpcomingList items={items()} now={NOW} />);
		const list = document.querySelector("[data-upcoming-list]") as HTMLElement;
		expect(
			list.firstElementChild?.querySelector('[data-upcoming="schedule"]'),
		).toBeTruthy();
		expect(rows()).toHaveLength(3);
		fireEvent.click(screen.getByText("再显示 1 条"));
		await waitFor(() => expect(rows()).toHaveLength(4));

		const ci = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.ciFailed}"]`,
		) as HTMLElement;
		const gh = ci.querySelector('[data-suggestion-link="external"]');
		expect(gh).toHaveAttribute(
			"href",
			"https://github.com/oryn-demo/webapp/pull/142",
		);
		expect(gh).toHaveAttribute("target", "_blank");
		expect(gh).toHaveTextContent("oryn-demo/webapp#142");
		const item = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.itemStale}"] [data-suggestion-link="internal"]`,
		);
		expect(item).toHaveAttribute("href", "/items/12");
		expect(item).toHaveTextContent("#12");

		expect(ci.querySelector("[data-suggestion-ask]")).toBeNull();
		fireEvent.click(within(ci).getByText("看看会发出什么"));
		expect(ci.querySelector("[data-suggestion-ask]")).toHaveTextContent(
			"请查一下失败原因",
		);
	});

	it("开始：投进主线、离场并提示；不要了同样离场", async () => {
		mount(<UpcomingList items={items()} now={NOW} />);
		const ci = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.threadStuck}"]`,
		) as HTMLElement;
		fireEvent.click(within(ci).getByText("开始"));
		await waitFor(() =>
			expect(
				rows().some((r) => r.dataset.suggestion === M49_PATROL_IDS.threadStuck),
			).toBe(false),
		);
		expect(
			server.patrol.suggestions.find((s) => s.id === M49_PATROL_IDS.threadStuck)
				?.status,
		).toBe("accepted");
		expect(toastsStore.getState().toasts[0]?.text).toContain("已开始");

		const item = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.itemStale}"]`,
		) as HTMLElement;
		fireEvent.click(within(item).getByText("不要了"));
		await waitFor(() =>
			expect(
				server.patrol.suggestions.find((s) => s.id === M49_PATROL_IDS.itemStale)
					?.status,
			).toBe("dismissed"),
		);
	});

	it("已被处理（409）：提示并离场", async () => {
		const list = items();
		// 服务端那边已经处理过，列表还是旧的
		const s = server.patrol.suggestions.find(
			(x) => x.id === M49_PATROL_IDS.scheduleFailed,
		);
		if (s) s.status = "dismissed";
		mount(<UpcomingList items={list} now={NOW} />);
		const row = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.scheduleFailed}"]`,
		) as HTMLElement;
		fireEvent.click(within(row).getByText("开始"));
		await waitFor(() =>
			expect(toastsStore.getState().toasts[0]?.text).toContain(
				"已经处理过或过期",
			),
		);
		await waitFor(() =>
			expect(
				rows().some(
					(r) => r.dataset.suggestion === M49_PATROL_IDS.scheduleFailed,
				),
			).toBe(false),
		);
	});

	it("跨 Bot（收件箱）写 Bot 名，接在同一个列表末尾", async () => {
		mount(<UpcomingList items={items()} now={NOW} showBot />);
		const list = document.querySelector("[data-upcoming-list]") as HTMLElement;
		expect(list.tagName).toBe("UL");
		const first = rows()[0] as HTMLElement;
		await waitFor(() => expect(first).toHaveTextContent("研究员"));
	});

	it("Bot 自己提的：星光图标写明来源；开始 / 不要了与规则建议相同", async () => {
		const own = server.patrol
			.upcoming()
			.filter((s) => s.botId === "bot_primary" && s.kindDetail === "bot");
		mount(<UpcomingList items={own} now={NOW} />);
		const row = document.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.primaryOwn}"]`,
		) as HTMLElement;
		expect(row.dataset.suggestionKind).toBe("bot");
		expect(row.querySelector('[title="它自己提的"]')).toBeTruthy();
		fireEvent.click(within(row).getByText("开始"));
		await waitFor(() =>
			expect(
				server.patrol.suggestions.find(
					(s) => s.id === M49_PATROL_IDS.primaryOwn,
				)?.status,
			).toBe("accepted"),
		);
		expect(toastsStore.getState().toasts[0]?.text).toContain("已开始");
	});

	it("规则建议不带「它自己提的」", () => {
		mount(<UpcomingList items={items()} now={NOW} />);
		expect(rows()).not.toHaveLength(0);
		for (const r of rows())
			expect(r.querySelector('[title="它自己提的"]')).toBeNull();
	});

	it("链接：只认站内路径与 http(s)", () => {
		expect(suggestionLink("javascript:alert(1)")).toBeNull();
		expect(suggestionLink("//evil.example/x")).toBeNull();
		expect(suggestionLink("https://example.com/a")).toMatchObject({
			label: "example.com",
		});
		expect(suggestionLink("https://github.com/o/r/issues/3")).toMatchObject({
			label: "o/r#3",
		});
		// 回顾的下一步可以指向站内线程（M54）：渲染成线程 chip，不当成普通站内路径
		expect(suggestionLink("/t/T-0193a1b2-0000-7000-8000-00000000b003")).toEqual(
			{ thread: "T-0193a1b2-0000-7000-8000-00000000b003" },
		);
	});
});
