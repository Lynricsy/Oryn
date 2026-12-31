/** orb 启动失败、或换走时留下旧环境时，信息栏里仍找得到该有的入口。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import { realtime } from "../../realtime/socket";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { EnvBanner } from "./EnvBanner";
import { InfoPanel } from "./InfoPanel";

const T = "T-orb-failed";
const orb = (over: Record<string, unknown> = {}) =>
	({
		id: "orb-now",
		providerId: "p",
		providerName: "local",
		type: "medium",
		cpus: 4,
		memoryMB: 8192,
		image: "i",
		state: "failed",
		failureReason: "pull access denied",
		stateChangedAt: 1,
		createdAt: 1,
		threadIds: [T],
		...over,
	}) as unknown as Orb;
const kept = orb({
	id: "orb-old",
	threadIds: [],
	kept: { threadIds: [T], since: 1, diskUsedMB: 2048 },
	missing: { kind: "lost", since: 1, reason: "store_mismatch", detail: "" },
});

let desired: "running" | "stopped";
/** box 列表：读得到、读失败、读到了但这台已经不在 */
let boxes: "ok" | "error" | "gone";
let posted: string[];
beforeEach(() => {
	resetThreadStores();
	boxes = "ok";
	posted = [];
	desired = "running";
	vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
		const path = new URL((input as Request).url).pathname;
		if ((input as Request).method === "POST") posted.push(path);
		if (path === "/api/v1/boxes" && boxes === "gone")
			return Response.json({ boxes: [] });
		if (path === "/api/v1/boxes" && boxes === "ok")
			return Response.json({
				boxes: [
					{
						id: "box_1",
						name: "site",
						orbId: "orb-now",
						state: "failed",
						desired,
						type: "medium",
						cpus: 4,
						memoryMB: 8192,
						createdAt: 1,
						apps: [],
					},
				],
			});
		return Response.json({ code: "not_found" }, { status: 404 });
	});
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

async function show(
	now: Orb | undefined,
	old?: Orb,
	view = <InfoPanel threadId={T} />,
) {
	if (old) indexStore.getState().upsertOrb(old);
	if (now)
		getThreadStore(T)
			.getState()
			.patchLocal({ orb: now as ThreadViewState["orb"] });
	render(
		<MemoryRouter>
			<QueryClientProvider
				client={
					new QueryClient({ defaultOptions: { queries: { retry: false } } })
				}
			>
				{view}
			</QueryClientProvider>
		</MemoryRouter>,
	);
	await act(async () => {});
}

describe("orb 启动失败", () => {
	it("红卡照旧能重试、看日志，也能进「机器」更换大小", async () => {
		await show(orb());
		const card = within(screen.getByTestId("info-start-failed"));
		expect(card.getByRole("button", { name: "重试" })).toBeEnabled();
		expect(card.getByRole("button", { name: "日志" })).toBeEnabled();
		fireEvent.click(card.getByRole("button", { name: "机器" }));
		const layer = within(screen.getByTestId("machine-layer"));
		expect(layer.getByTestId("orb-size")).toHaveTextContent("medium");
		expect(layer.getByRole("button", { name: "更换" })).toBeEnabled();
	});

	it("热换失败的原因和「再试一次」、只恢复了工作区，都写在红卡里", async () => {
		await show(
			orb({
				swap: {
					id: "s",
					kind: "swap",
					stage: "failed",
					targetType: "large",
					errorCode: "host_disk_full",
					error: "x",
				},
				restoredWorkspaceOnly: true,
			}),
		);
		const card = within(screen.getByTestId("info-start-failed"));
		expect(card.getByTestId("swap-failed")).not.toHaveTextContent("未知原因");
		expect(card.getByRole("button", { name: /再试一次/ })).toBeEnabled();
		expect(card.getByTestId("restored-workspace-only")).toBeVisible();
	});

	it("box 不给「重试」，去它自己的页面；主人停下的写明去那里启动", async () => {
		await show(orb({ box: true }));
		const link = await screen.findByTestId("box-start-link");
		expect(link).toHaveAttribute("href", "/boxes/box_1");
		expect(link).toHaveTextContent("打开这台 Box");
		expect(screen.queryByRole("button", { name: "重试" })).toBeNull();
		cleanup();
		desired = "stopped";
		await show(orb({ box: true }));
		expect(await screen.findByTestId("box-start-link")).toHaveTextContent(
			"去 Boxes 页启动",
		);
	});
});

describe("机器已经不见了", () => {
	it("红卡给「重新查找」：这时唤醒一定被拒绝，不给「重试」", async () => {
		await show(
			orb({
				missing: {
					kind: "lost",
					since: 1,
					reason: "store_mismatch",
					detail: "",
				},
			}),
		);
		const card = within(screen.getByTestId("info-start-failed"));
		expect(card.queryByRole("button", { name: "重试" })).toBeNull();
		fireEvent.click(card.getByRole("button", { name: "重新查找" }));
		await waitFor(() =>
			expect(posted).toEqual(["/api/v1/orbs/orb-now/resume"]),
		);
	});
});

describe("输入框上方的启动失败横幅", () => {
	const banner = async (now: Orb, kind = "orb_failed") => {
		getThreadStore(T)
			.getState()
			.patchLocal({
				thread: {
					id: T,
					state: "error",
					error: { kind, reason: "x" },
				} as unknown as ThreadViewState["thread"],
			});
		await show(now, undefined, <EnvBanner key={T} threadId={T} />);
	};
	const retry = () => screen.queryByRole("button", { name: "重试" });

	it("box 不给「重试」，和红卡一样去它自己的页面；普通环境照旧重试", async () => {
		await banner(orb({ box: true }));
		expect(await screen.findByTestId("box-start-link")).toHaveTextContent(
			"打开这台 Box",
		);
		expect(retry()).toBeNull();
		cleanup();
		desired = "stopped";
		await banner(orb({ box: true }));
		expect(await screen.findByTestId("box-start-link")).toHaveTextContent(
			"去 Boxes 页启动",
		);
		expect(retry()).toBeNull();
		cleanup();
		await banner(orb());
		expect(retry()).toBeEnabled();
	});

	it.each(["error", "gone"] as const)(
		"box 列表%s时，横幅和红卡都有去 Boxes 页的入口",
		async (list) => {
			boxes = list;
			await banner(orb({ box: true }));
			const link = await screen.findByRole("link", { name: "去 Boxes 页" });
			expect(link).toHaveAttribute("href", "/boxes");
			cleanup();
			await show(orb({ box: true }));
			expect(
				within(screen.getByTestId("info-start-failed")).getByRole("link", {
					name: "去 Boxes 页",
				}),
			).toHaveAttribute("href", "/boxes");
		},
	);

	it("box 好好的、只是 agent 没起来：仍能重试", async () => {
		await banner(orb({ box: true, state: "ready" }), "agent_failed");
		expect(retry()).toBeEnabled();
		expect(screen.queryByTestId("box-start-link")).toBeNull();
	});
});

describe("保留的旧环境", () => {
	it.each([
		["启动失败", orb()],
		["就绪", orb({ state: "ready", failureReason: undefined })],
		["没有机器", undefined],
	])("%s时外面都有一行，点开能重新查找、删除", async (_, now) => {
		await show(now, kept);
		const row = screen.getByTestId("info-kept-orbs");
		expect(row).toHaveTextContent("找不到");
		fireEvent.click(row);
		const layer = within(screen.getByTestId("info-kept-orbs-layer"));
		expect(layer.getByRole("button", { name: "重新查找" })).toBeEnabled();
		expect(layer.getByRole("button", { name: "删除" })).toBeEnabled();
	});

	it("没有旧环境时不占位；删掉最后一个后自己退回信息栏", async () => {
		await show(orb(), kept);
		fireEvent.click(screen.getByTestId("info-kept-orbs"));
		act(() =>
			indexStore.getState().upsertOrb({ ...kept, state: "deleted" } as Orb),
		);
		expect(screen.queryByTestId("info-kept-orbs-layer")).toBeNull();
		expect(screen.queryByTestId("info-kept-orbs")).toBeNull();
	});
});
