import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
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
import { InfoLayers } from "./info-parts";
import { KeptOrbFilesDialog, KeptOrbsRow } from "./KeptOrbs";

function mount(threadId: string) {
	const view = render(
		<InfoLayers resetKey={threadId} label="信息" compact={false}>
			<KeptOrbsRow threadId={threadId} />
		</InfoLayers>,
	);
	const row = screen.queryByTestId("info-kept-orbs");
	if (row) fireEvent.click(row);
	return view;
}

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
			const u = new URL(r.url, "http://x");
			requests.push(`${r.method} ${u.pathname}`);
			if (u.pathname.includes("/fs/")) {
				// 服务端只认此刻在这台 orb 上的线程，旧环境上已经没有线程
				if (u.searchParams.has("thread"))
					return Response.json({ code: "invalid_request" }, { status: 400 });
				return Response.json(
					u.pathname.endsWith("/roots")
						? { workdir: "/home/user/workspace", home: "/home/user" }
						: {
								path: "/home/user/workspace",
								entries: [
									{ name: "mark.txt", type: "file", size: 1, mtimeMs: 1 },
								],
							},
				);
			}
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
	const { unmount } = mount("T-2");
	expect(screen.queryByTestId("info-kept-orbs")).toBeNull();
	unmount();
	mount("T-1");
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
	mount("T-1");
	expect(screen.getByRole("button", { name: "查看文件" })).toBeEnabled();
	fireEvent.click(screen.getByRole("button", { name: "删除" }));
	expect(ask.mock.calls[0]?.[0].body).toBe("里面的文件会一起删除，无法恢复。");
	expect(requests).toEqual([]);
});

it("旧环境的文件在线程里直接能列出来", async () => {
	indexStore.getState().upsertOrb(old({ state: "ready", missing: undefined }));
	render(
		<QueryClientProvider client={new QueryClient()}>
			<KeptOrbFilesDialog orbId="orb-old" onClose={() => {}} />
		</QueryClientProvider>,
	);
	expect(await screen.findByText("mark.txt")).toBeInTheDocument();
});
