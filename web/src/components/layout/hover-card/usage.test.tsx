import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { UsageStat } from "../../../api/stats-queries";
import { queryWrapper } from "../../../test/query";
import { ThreadUsage, WeekUsage } from "./usage";

afterEach(() => vi.unstubAllGlobals());

const stat = (patch: Partial<UsageStat> = {}): UsageStat => ({
	key: "k",
	requests: 0,
	requestErrors: 0,
	inputTokens: 0,
	outputTokens: 0,
	cacheReadTokens: 0,
	cacheWriteTokens: 0,
	costUsd: 0,
	toolCalls: 0,
	toolErrors: 0,
	turns: 0,
	...patch,
});

function serve(total: UsageStat, groups: UsageStat[]) {
	const queries: URLSearchParams[] = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			queries.push(new URL(req.url).searchParams);
			return Response.json({
				groupBy: "day",
				from: 0,
				to: 1,
				tz: "UTC",
				total,
				groups,
			});
		}),
	);
	return queries;
}

it("线程用量：四类 token 相加，为 0 的项略去；没有记录写「暂无」", async () => {
	const used = stat({
		inputTokens: 1000,
		outputTokens: 2000,
		cacheReadTokens: 40_000,
		cacheWriteTokens: 5000,
		turns: 3,
	});
	serve(used, [used]);
	const { unmount } = render(<ThreadUsage id="a" since={1} />, {
		wrapper: queryWrapper(),
	});
	expect(screen.getByText("—")).toBeInTheDocument();
	expect(await screen.findByText("48k tokens · 3 个回合")).toBeInTheDocument();
	unmount();

	serve(stat(), []);
	render(<ThreadUsage id="a" since={1} />, { wrapper: queryWrapper() });
	expect(await screen.findByText("暂无")).toBeInTheDocument();
});

const heights = () =>
	[
		...screen
			.getByTestId("week-usage")
			.querySelectorAll<HTMLElement>("[style]"),
	].map((el) => el.style.height);

it("近 7 天：只统计该范围；有成本按成本画柱，没有定价时按 token 画", async () => {
	const day = (costUsd: number, inputTokens: number) =>
		stat({ costUsd, inputTokens });
	const queries = serve(day(6, 300), [day(4, 100), day(2, 200)]);
	const { unmount } = render(<WeekUsage title="近 7 天" space="s1" />, {
		wrapper: queryWrapper(),
	});
	// 取数期间已占好 7 天的位置
	expect(heights()).toHaveLength(7);
	expect(await screen.findByText("$6.00 · 300 tokens")).toBeInTheDocument();
	expect(heights()).toEqual(["100%", "50%"]);
	const [q] = queries;
	expect(q?.get("space")).toBe("s1");
	expect(q?.get("groupBy")).toBe("day");
	const from = new Date(Number(q?.get("from")));
	const to = new Date(Number(q?.get("to")));
	from.setDate(from.getDate() + 7);
	expect(from.getTime()).toBe(to.getTime());
	unmount();

	serve(day(0, 300), [day(0, 100), day(0, 200)]);
	render(<WeekUsage title="近 7 天" space="s1" />, { wrapper: queryWrapper() });
	await waitFor(() => expect(heights()).toEqual(["50%", "100%"]));
});
