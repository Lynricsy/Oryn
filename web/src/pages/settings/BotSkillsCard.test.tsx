/**
 * 设置 → Bot 详情 › Bot 技能（M41 D4）：列出现行技能（已删除的不列）、查看正文并切换历史版本（墓碑版标「已删除」）、
 * 删除先确认、成功后列表重拉；没有技能时的空状态。走 mock 后端（`MockAssistant` 的三个技能端点）。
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
import { MockServer } from "../../mock/server";
import { BotSkillsCard } from "./BotSkillsCard";

let server: MockServer;
let calls: string[];

beforeEach(() => {
	server = new MockServer();
	calls = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			calls.push(`${req.method} ${u.pathname}${u.search}`);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<BotSkillsCard botId="bot_primary" />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 技能所在的行（定位钩子挂在行标题上）。 */
const row = (name: string) =>
	document.querySelector(`[data-bot-skill="${name}"]`)?.closest("li") ?? null;

describe("Bot 技能", () => {
	it("列出现行技能：名字、描述、作者、版本号；已删除的不列", async () => {
		mount();
		await waitFor(() => expect(row("weekly-report")).not.toBeNull());
		const weekly = row("weekly-report") as HTMLElement;
		expect(weekly).toHaveTextContent("按主人习惯的格式起草周报");
		expect(weekly).toHaveTextContent("主人");
		expect(weekly).toHaveTextContent("v3");
		expect(weekly).toHaveTextContent("更新");
		const travel = row("travel-booking") as HTMLElement;
		expect(travel).toHaveTextContent("Bot 写的");
		expect(travel).toHaveTextContent("v1");
		expect(row("standup-notes")).toBeNull();
	});

	it("查看：缺省现行版本，可切到历史版本", async () => {
		mount();
		await waitFor(() => expect(row("weekly-report")).not.toBeNull());
		fireEvent.click(
			screen.getByRole("button", { name: "查看技能 weekly-report" }),
		);
		const dialog = await screen.findByRole("dialog", { name: "weekly-report" });
		expect(
			await within(dialog).findByText(/周五 17 点前发给主人过目/),
		).toBeInTheDocument();
		const pick = within(dialog).getByRole("combobox", { name: "版本" });
		fireEvent.click(pick);
		const options = screen.getAllByRole("option");
		expect(options.map((o) => o.textContent?.slice(0, 2))).toEqual([
			"v3",
			"v2",
			"v1",
		]);
		fireEvent.click(screen.getByRole("option", { name: /^v1/ }));
		expect(
			await within(dialog).findByText("列出本周完成的事"),
		).toBeInTheDocument();
		expect(within(dialog).queryByText(/周五 17 点前/)).toBeNull();
		expect(calls).toContain(
			"GET /api/v1/bots/bot_primary/skills/weekly-report?version=1",
		);
		fireEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("墓碑版在版本列表里标「已删除」，选中时没有正文", async () => {
		// standup-notes 删除后 Bot 又写了一版
		server.assistant.skills.push({
			summary: {
				name: "standup-notes",
				version: 3,
				description: "整理每日站会纪要",
				createdBy: "bot",
				createdAt: Date.now(),
				deleted: false,
			},
			content: "# 站会纪要\n\n只记阻塞项。",
		});
		mount();
		await waitFor(() => expect(row("standup-notes")).not.toBeNull());
		fireEvent.click(
			screen.getByRole("button", { name: "查看技能 standup-notes" }),
		);
		const dialog = await screen.findByRole("dialog", { name: "standup-notes" });
		expect(await within(dialog).findByText("只记阻塞项。")).toBeInTheDocument();
		fireEvent.click(within(dialog).getByRole("combobox", { name: "版本" }));
		fireEvent.click(screen.getByRole("option", { name: /v2 · 已删除/ }));
		expect(
			await within(dialog).findByText(/这一版是删除记录/),
		).toBeInTheDocument();
		expect(within(dialog).getByText("已删除")).toBeInTheDocument();
	});

	it("删除：先确认，DELETE 成功后列表重拉、该行消失", async () => {
		mount();
		await waitFor(() => expect(row("travel-booking")).not.toBeNull());
		const LIST = "GET /api/v1/bots/bot_primary/skills";
		expect(calls.filter((c) => c === LIST)).toHaveLength(1);
		fireEvent.click(
			screen.getByRole("button", { name: "删除技能 travel-booking" }),
		);
		const confirm = await screen.findByRole("dialog", {
			name: "删除技能 travel-booking？",
		});
		expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
		fireEvent.click(within(confirm).getByRole("button", { name: "删除" }));
		await waitFor(() => expect(row("travel-booking")).toBeNull());
		expect(calls).toContain(
			"DELETE /api/v1/bots/bot_primary/skills/travel-booking",
		);
		expect(calls.filter((c) => c === LIST)).toHaveLength(2);
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(row("weekly-report")).not.toBeNull();
		// 历史仍保留：最新一版是主人写的墓碑版
		const last = server.assistant.skills.at(-1)?.summary;
		expect(last).toMatchObject({
			name: "travel-booking",
			version: 2,
			createdBy: "owner",
			deleted: true,
		});
	});

	it("取消删除：不发 DELETE", async () => {
		mount();
		await waitFor(() => expect(row("travel-booking")).not.toBeNull());
		fireEvent.click(
			screen.getByRole("button", { name: "删除技能 travel-booking" }),
		);
		const confirm = await screen.findByRole("dialog");
		fireEvent.click(within(confirm).getByRole("button", { name: "取消" }));
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
		expect(row("travel-booking")).not.toBeNull();
	});

	it("没有技能时说明 Bot 会自己写", async () => {
		server.assistant.skills = [];
		mount();
		expect(
			await screen.findByText(/还没有技能。Bot 会在对话中自己写技能/),
		).toBeInTheDocument();
	});
});
