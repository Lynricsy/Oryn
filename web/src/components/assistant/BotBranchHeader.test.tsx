/**
 * 手机上的 Bot 旁支对话页头：标题胶囊第二行是所属 Bot 与它此刻的状态；右边头像钮与标题菜单里的「回到主线」都回到
 * 这个 Bot 的主线，主线有等你的事时头像钮带点、菜单行写出件数。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { indexStore } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { BotBranchHeader } from "./BotBranchHeader";

const TID = "T-branch";
const BOT = "bot-fox";

function thread(over: Partial<Thread>): Thread {
	return {
		id: TID,
		kind: "assistant",
		title: "回滚预案",
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		botId: BOT,
		...over,
	} as Thread;
}

function mount(over: Partial<Thread>) {
	indexStore.getState().setAll([thread(over)], 1);
	return render(
		<MemoryRouter initialEntries={[`/assistant/${TID}`]}>
			<Routes>
				<Route
					path="/assistant/:threadId"
					element={
						<BotBranchHeader
							layout={{
								sidebarToggle: true,
								veil: 78,
								chromeLeft: false,
								chromeRight: false,
							}}
							threadId={TID}
							botId={BOT}
							available
						/>
					}
				/>
				<Route path="/assistant/b/:botId" element={<p>主线页</p>} />
			</Routes>
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);
}

function stubAttention(waiting: number) {
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const url = input instanceof Request ? input.url : String(input);
			if (url.includes("/assistant/attention"))
				return Response.json({
					waiting: Array.from({ length: waiting }, (_, i) => ({ id: i })),
					running: [],
					upcoming: [],
				});
			return new Response(null, { status: 404 });
		}),
	);
}

beforeEach(() => stubAttention(0));

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

describe("BotBranchHeader", () => {
	it("第二行是所属 Bot 与当前活动；出错时换成出错", () => {
		const { unmount } = mount({ state: "working", activity: "读备份目录" });
		expect(screen.getByTestId("branch-meta")).toHaveTextContent("读备份目录");
		unmount();
		mount({ state: "error" });
		expect(screen.getByTestId("branch-meta")).toHaveTextContent("出错了");
	});

	it("主线有等你的事：头像钮带点；点头像钮回到这个 Bot 的主线", async () => {
		stubAttention(2);
		mount({});
		await waitFor(() =>
			expect(screen.getByTestId("branch-main-dot")).toBeTruthy(),
		);
		fireEvent.click(screen.getByTestId("branch-main"));
		expect(screen.getByText("主线页")).toBeTruthy();
	});

	it("标题菜单的「回到主线」写出等你的件数，选中后回到主线", async () => {
		stubAttention(2);
		mount({});
		await waitFor(() => screen.getByTestId("branch-main-dot"));
		fireEvent.click(screen.getByTestId("branch-title"));
		const row = await screen.findByRole("menuitem", { name: /的主线/ });
		expect(row).toHaveTextContent("2 件等你");
		fireEvent.click(row);
		expect(screen.getByText("主线页")).toBeTruthy();
	});
});
