import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import {
	useRealtimeThreadResultsSync,
	useThreadResults,
} from "./thread-result-queries";

afterEach(() => {
	cleanup();
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

it("又做完一轮：上一轮的结论当时就拿掉，不等重取；别的照旧", async () => {
	let listed = { a: "上一轮", b: "别的" };
	const fetched = vi.fn(async () =>
		Response.json({
			results: Object.entries(listed).map(([threadId, excerpt]) => ({
				threadId,
				excerpt,
				outcome: "completed",
				finishedAt: 1,
				changesPending: false,
			})),
		}),
	);
	vi.stubGlobal("fetch", fetched);
	let changed: (threadId: string | null) => void = () => {};
	const client = {
		onThreadResultChanged: (cb: typeof changed) => {
			changed = cb;
			return () => {};
		},
	};
	const qc = new QueryClient();
	const view = renderHook(
		() => {
			useRealtimeThreadResultsSync(client);
			const { results } = useThreadResults();
			return Object.fromEntries([...results].map(([k, r]) => [k, r.excerpt]));
		},
		{
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={qc}>{children}</QueryClientProvider>
			),
		},
	);
	await waitFor(() =>
		expect(view.result.current).toEqual({ a: "上一轮", b: "别的" }),
	);
	listed = { a: "这一轮", b: "别的" };
	await act(async () => changed("a"));
	await waitFor(() => expect(view.result.current).toEqual({ b: "别的" }));
	expect(fetched).toHaveBeenCalledTimes(1);
	await waitFor(
		() => expect(view.result.current).toEqual({ a: "这一轮", b: "别的" }),
		{ timeout: 3000 },
	);
});
