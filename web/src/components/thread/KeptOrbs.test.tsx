import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import * as confirm from "../../lib/confirm";
import { indexStore, resetThreadStores } from "../../state/stores";
import { KeptOrbs } from "./KeptOrbs";

const old = (over: Partial<Orb> = {}) =>
	({
		id: "orb-old",
		providerId: "p",
		type: "small",
		cpus: 1,
		memoryMB: 1024,
		image: "i",
		state: "failed",
		stateChangedAt: 1,
		createdAt: 1,
		kept: { threadIds: ["T-1"], since: 1, diskUsedMB: 2048 },
		missing: {
			kind: "lost",
			since: 1,
			reason: "store_mismatch",
			detail: "",
		},
		...over,
	}) as Orb;

const requests: string[] = [];
beforeEach(() => {
	resetThreadStores();
	requests.length = 0;
	vi.stubGlobal(
		"fetch",
		vi.fn(async (r: Request) => {
			requests.push(`${r.method} ${new URL(r.url, "http://x").pathname}`);
			return new Response(null, { status: 204 });
		}),
	);
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

it("只在原来的线程里列出，写明原因与占用；还找不到时删除只确认一次，并说明无法确认里面还有什么", async () => {
	const ask = vi.spyOn(confirm, "confirmAction").mockResolvedValue(true);
	indexStore.getState().upsertOrb(old());
	const { unmount } = render(<KeptOrbs threadId="T-2" />);
	expect(screen.queryByTestId("kept-orb")).toBeNull();
	unmount();
	render(<KeptOrbs threadId="T-1" />);
	const row = screen.getByTestId("kept-orb");
	expect(row).toHaveTextContent("数据目录不是这个环境原来所在的那个");
	expect(row).toHaveTextContent("2 GB");
	expect(screen.queryByRole("button", { name: "查看文件" })).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: "删除" }));
	await waitFor(() =>
		expect(requests).toEqual(["DELETE /api/v1/orbs/orb-old"]),
	);
	expect(ask).toHaveBeenCalledTimes(1);
	expect(ask.mock.calls[0]?.[0].body).toContain("无法确认里面还有什么");
});

it("找到之后能查看文件，删除说明里面的文件会一起删掉", () => {
	const ask = vi.spyOn(confirm, "confirmAction").mockResolvedValue(false);
	indexStore
		.getState()
		.upsertOrb(old({ state: "stopped", missing: undefined }));
	render(<KeptOrbs threadId="T-1" />);
	expect(screen.getByRole("button", { name: "查看文件" })).toBeEnabled();
	fireEvent.click(screen.getByRole("button", { name: "删除" }));
	expect(ask.mock.calls[0]?.[0].body).toBe("里面的文件会一起删除，无法恢复。");
	expect(requests).toEqual([]);
});
