/**
 * 主线实况卡：派出的线程每个一行实时状态（点进线程），全部不再活跃时收起；定时只在启用且有下次运行时出现，
 * 停用、查不到或由更新的实况卡负责时不显示。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import { scheduleKeys } from "../../api/schedule-queries";
import { formatUpcoming } from "../../lib/attention";
import { indexStore } from "../../state/stores";
import type { BubbleLive } from "./bubble-rows";
import { LiveCard, LiveLatestContext } from "./LiveCard";

const thread = (id: string, title: string, state: Thread["state"]): Thread => ({
	id,
	title,
	titleSource: "auto",
	state,
	stateChangedAt: 1,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: 1,
	updatedAt: 1,
	kind: "work",
});

const live = (over: Partial<BubbleLive> = {}): BubbleLive => ({
	kind: "live",
	key: "e2:live:c1",
	seq: 2,
	src: "e2",
	threads: [],
	spawning: 0,
	schedules: [],
	scheduling: 0,
	...over,
});

function mount(
	row: BubbleLive,
	{
		schedules = {},
		latest,
	}: {
		schedules?: Record<string, Partial<Schemas["Schedule"]>>;
		latest?: ReadonlyMap<string, string>;
	} = {},
) {
	const qc = new QueryClient({
		defaultOptions: {
			queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
		},
	});
	for (const [id, s] of Object.entries(schedules))
		qc.setQueryData(scheduleKeys.one(id), { id, ...s });
	const map =
		latest ?? new Map(row.schedules.map((s) => [s.id, row.key] as const));
	const wrap = (node: ReactNode) => (
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<LiveLatestContext.Provider value={map}>
					{node}
				</LiveLatestContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>
	);
	return render(wrap(<LiveCard row={row} />));
}

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.setState({ threads: {} });
});

describe("LiveCard", () => {
	it("在跑的线程一行一个：链到线程、带状态文字", () => {
		indexStore.setState({
			threads: {
				"T-a": thread("T-a", "查 A 日志", "working"),
				"T-b": thread("T-b", "查 B 日志", "idle"),
			},
		});
		mount(live({ threads: ["T-a", "T-b"] }));
		const row = screen
			.getByText("查 A 日志")
			.closest("[data-live-thread]") as HTMLElement;
		expect(row).toHaveAttribute("href", "/t/T-a");
		expect(row).toHaveTextContent("工作中");
		expect(screen.getByText("1 个线程在跑")).toBeTruthy();
	});

	it("全部线程空闲且没有定时：不渲染", () => {
		indexStore.setState({
			threads: { "T-a": thread("T-a", "查 A 日志", "idle") },
		});
		mount(live({ threads: ["T-a"] }));
		expect(screen.queryByTestId("live-card")).toBeNull();
	});

	it("启用且有下次运行的定时：显示名字与时间；停用的不显示", () => {
		const next = Date.now() + 3_600_000;
		mount(live({ schedules: [{ id: "sch_1", name: "参数里的名字" }] }), {
			schedules: {
				sch_1: { name: "早间简报", enabled: true, nextRunAt: next },
			},
		});
		const row = screen
			.getByText("早间简报")
			.closest("[data-live-schedule]") as HTMLElement;
		expect(row.dataset.liveSchedule).toBe("sch_1");
		expect(row).toHaveTextContent(formatUpcoming(next));

		mount(live({ key: "k2", schedules: [{ id: "sch_2", name: "停了" }] }), {
			schedules: { sch_2: { name: "停了", enabled: false, nextRunAt: next } },
		});
		expect(screen.queryByText("停了")).toBeNull();
	});

	it("定时查不到（404）：不渲染", async () => {
		const fetch = vi.fn(async () =>
			Response.json({ error: { code: "schedule_not_found" } }, { status: 404 }),
		);
		vi.stubGlobal("fetch", fetch);
		mount(live({ schedules: [{ id: "sch_gone", name: "没了" }] }));
		await waitFor(() => expect(fetch).toHaveBeenCalled());
		expect(screen.queryByTestId("live-card")).toBeNull();
	});

	it("同一个定时由更新的实况卡负责时这里不显示", () => {
		mount(live({ schedules: [{ id: "sch_1", name: "早间简报" }] }), {
			schedules: {
				sch_1: {
					name: "早间简报",
					enabled: true,
					nextRunAt: Date.now() + 1000,
				},
			},
			latest: new Map([["sch_1", "later-row"]]),
		});
		expect(screen.queryByTestId("live-card")).toBeNull();
	});
});
