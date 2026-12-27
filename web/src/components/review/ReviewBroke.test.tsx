import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { realtime } from "../../realtime/socket";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { ReviewBroke } from "./ReviewBroke";

const TID = "T-broke";

function show(state: Thread["state"], review: Partial<Thread["review"]>) {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => new Response("{}", { status: 404 })),
	);
	getThreadStore(TID).setState({
		thread: {
			id: TID,
			title: "t",
			titleSource: "auto",
			state,
			stateChangedAt: 0,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: 0,
			updatedAt: 0,
			review: {
				enabled: true,
				state: "asking",
				backs: 1,
				items: 2,
				changedAt: 1,
				...review,
			},
		},
	});
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<ReviewBroke threadId={TID} />
		</QueryClientProvider>,
	);
}

afterEach(() => {
	cleanup();
	resetThreadStores();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

it("改到一半断了：写明还剩几处，点一下从断的地方接着做", async () => {
	const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
	show("error", { reason: "broke" });
	expect(screen.getByText("2 处还没改完")).toBeTruthy();
	await act(async () => screen.getByRole("button", { name: "继续改" }).click());
	expect(cmd).toHaveBeenCalledWith(TID, { type: "resume" });
});

it("第一轮就断了：没有意见可改，按钮写继续做", () => {
	show("error", { reason: "broke", backs: 0, items: 0 });
	expect(screen.getByRole("button", { name: "继续做" })).toBeTruthy();
	expect(screen.queryByText(/还没改完/)).toBeNull();
});

it("已经接着做，或等主人定的是别的事：不出这一条", () => {
	show("working", { reason: "broke" });
	expect(screen.queryByTestId("review-broke")).toBeNull();
	cleanup();
	show("idle", { reason: "rounds" });
	expect(screen.queryByTestId("review-broke")).toBeNull();
});
