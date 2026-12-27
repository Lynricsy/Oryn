import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { useUsageStats } from "./stats-queries";

afterEach(() => vi.unstubAllGlobals());

it("比较段的终点随时钟走时不算新查询；重取时带上当时的终点", async () => {
	const sent: string[] = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			sent.push(new URL(req.url).searchParams.get("compareTo") ?? "");
			return Response.json({ groups: [] });
		}),
	);
	const client = new QueryClient();
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={client}>{children}</QueryClientProvider>
	);
	const view = renderHook(
		({ compareTo }: { compareTo: number }) =>
			useUsageStats({
				from: 1000,
				to: 2000,
				tz: "UTC",
				groupBy: "total",
				compareFrom: 0,
				compareTo,
			}),
		{ wrapper, initialProps: { compareTo: 500 } },
	);
	await waitFor(() => expect(view.result.current.isSuccess).toBe(true));
	view.rerender({ compareTo: 560 });
	expect(view.result.current.isPlaceholderData).toBe(false);
	expect(view.result.current.isFetching).toBe(false);
	await view.result.current.refetch();
	expect(sent).toEqual(["500", "560"]);
});
