/**
 * 主线头像页头：名字胶囊跟着线程状态写一段状态文字（工作中取当前活动），工作中 / 启动中头像外圈转一道光弧，空闲时都没有。
 */
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { indexStore } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { BotHeroHeader } from "./BotHeroHeader";

const TID = "T-hero";

function thread(over: Partial<Thread>): Thread {
	return {
		id: TID,
		kind: "assistant",
		title: "",
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		main: true,
		...over,
	} as Thread;
}

function mount(over: Partial<Thread>) {
	indexStore.getState().setAll([thread(over)], 1);
	return render(
		<MemoryRouter>
			<BotHeroHeader
				layout={{
					sidebarToggle: false,
					veil: 104,
					chromeLeft: false,
					chromeRight: false,
				}}
				threadId={TID}
				botId={PRIMARY_BOT_ID}
				available
			/>
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);
}

beforeEach(() => {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => new Response(null, { status: 404 })),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

describe("BotHeroHeader", () => {
	it("工作中：胶囊写出当前活动，头像外圈有光弧", () => {
		mount({ state: "working", activity: "看 CI 日志" });
		expect(screen.getByTestId("bot-hero-name")).toHaveTextContent("看 CI 日志");
		expect(screen.getByTestId("bot-hero-arc")).toBeTruthy();
	});

	it("等你回复：有状态文字，没有光弧", () => {
		mount({ state: "awaiting_input" });
		expect(screen.getByTestId("bot-hero-name")).toHaveTextContent("等你回复");
		expect(screen.queryByTestId("bot-hero-arc")).toBeNull();
	});

	it("空闲：只有名字", () => {
		mount({ state: "idle" });
		// 没有状态文字：名字胶囊里没有读屏播报的状态段
		expect(
			screen.getByTestId("bot-hero-name").querySelector("[aria-live]"),
		).toBeNull();
		expect(screen.queryByTestId("bot-hero-arc")).toBeNull();
	});
});
