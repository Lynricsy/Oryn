/**
 * 执行位置的 Runners 分组：桌面壳里的「这台电脑」（选择文件夹 → 先打开本机 Agent → 本机 runner 出现后选中）、
 * `any-dir` runner 的「其他路径…」与最近目录。runner 列表与 `me` 走假 fetch。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import type { Runner } from "../../api/queries";
import {
	type DesktopHost,
	host,
	type LocalAgentHost,
	type LocalAgentInfo,
} from "../../lib/host";
import { indexStore } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { RunnerOptions, type RunnerPick } from "./RunnerPicker";

const DEVICE = "dev_local";
let runners: Runner[];
const h = host as { desktop: DesktopHost | null };

function runner(p: Partial<Runner> & Pick<Runner, "id" | "name">): Runner {
	return {
		online: true,
		orbId: `orb_${p.id}`,
		dirs: [],
		features: ["fs"],
		createdAt: 1,
		...p,
	};
}

beforeEach(() => {
	runners = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url).pathname;
			if (path === "/api/v1/me")
				return Response.json({
					displayName: "me",
					createdAt: 1,
					auth: { kind: "web", deviceId: DEVICE },
				});
			if (path === "/api/v1/runners") return Response.json({ runners });
			return new Response(null, { status: 404 });
		},
	);
	indexStore.getState().setAll([], 1);
});

afterEach(() => {
	h.desktop = null;
	vi.unstubAllGlobals();
});

function Harness({ onPick }: { onPick: (p: RunnerPick) => void }) {
	const [pick, setPick] = useState<RunnerPick | null>(null);
	return (
		<RunnerOptions
			pick={pick}
			prompt="fix it"
			onPick={(p) => {
				setPick(p);
				onPick(p);
			}}
		/>
	);
}

function mount(onPick: Mock<(p: RunnerPick) => void>) {
	return render(<Harness onPick={onPick} />, { wrapper: queryWrapper() });
}

function desktopWith(la: LocalAgentHost) {
	h.desktop = {
		info: vi.fn(),
		setSettings: vi.fn(),
		checkUpdate: vi.fn(),
		installUpdate: vi.fn(),
		changeServer: vi.fn(),
		localAgent: la,
	};
}

describe("这台电脑", () => {
	it("选择文件夹：本机 Agent 没开就先打开，本机 runner 出现后选中所选目录", async () => {
		let info: LocalAgentInfo = { enabled: false, state: "off" };
		const la = {
			info: vi.fn(async () => info),
			setEnabled: vi.fn(async (on: boolean) => {
				info = { enabled: on, state: "running" };
				// 壳拉起 orbd 后服务器上出现绑定到本设备的 runner
				runners = [
					runner({
						id: "prov_me",
						name: "my-desktop",
						deviceId: DEVICE,
						os: "windows",
						features: ["fs", "any-dir", "terminal"],
					}),
				];
				return info;
			}),
			pickFolder: vi.fn(async () => ({ path: "D:/proj", git: true })),
		};
		desktopWith(la);
		const onPick = vi.fn<(p: RunnerPick) => void>();
		mount(onPick);
		fireEvent.click(await screen.findByText("选择文件夹…"));
		await waitFor(() => expect(la.setEnabled).toHaveBeenCalledWith(true));
		await waitFor(() => expect(onPick).toHaveBeenCalled());
		expect(onPick.mock.calls[0]?.[0]).toMatchObject({
			runnerId: "prov_me",
			runnerName: "这台电脑",
			local: true,
			dir: { path: "D:/proj", name: "proj", git: true },
			mode: "current",
		});
		// 本机 runner 不再作为普通 runner 行重复出现
		expect(screen.queryByText("my-desktop")).toBeNull();
	});

	it("取消选择框：什么都不做", async () => {
		const la = {
			info: vi.fn(async () => ({ enabled: false, state: "off" }) as const),
			setEnabled: vi.fn(),
			pickFolder: vi.fn(async () => null),
		};
		desktopWith(la);
		const onPick = vi.fn<(p: RunnerPick) => void>();
		mount(onPick);
		fireEvent.click(await screen.findByText("选择文件夹…"));
		await waitFor(() => expect(la.pickFolder).toHaveBeenCalled());
		expect(la.setEnabled).not.toHaveBeenCalled();
		expect(onPick).not.toHaveBeenCalled();
	});

	it("不支持的平台不显示「这台电脑」；本机 runner 照常作为普通 runner", async () => {
		runners = [runner({ id: "prov_me", name: "my-desktop", deviceId: DEVICE })];
		desktopWith({
			info: vi.fn(async () => ({
				enabled: false,
				state: "unsupported" as const,
				reason: "platform" as const,
			})),
			setEnabled: vi.fn(),
			pickFolder: vi.fn(),
		});
		mount(vi.fn());
		expect(await screen.findByText("my-desktop")).toBeInTheDocument();
		expect(screen.queryByText("这台电脑")).toBeNull();
	});
});

describe("any-dir runner", () => {
	beforeEach(() => {
		runners = [
			runner({
				id: "prov_win",
				name: "win-box",
				os: "windows",
				features: ["fs", "any-dir"],
			}),
		];
	});

	it("其他路径：回车选中规范化后的路径；不是绝对路径时提示", async () => {
		const onPick = vi.fn<(p: RunnerPick) => void>();
		mount(onPick);
		fireEvent.click(await screen.findByText("win-box"));
		fireEvent.click(screen.getByText("其他路径…"));
		const input = screen.getByLabelText("其他路径…");
		fireEvent.change(input, { target: { value: "proj" } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(screen.getByText("要填这台机器上的绝对路径")).toBeInTheDocument();
		expect(onPick).not.toHaveBeenCalled();
		fireEvent.change(input, { target: { value: "c:\\Users\\a\\proj\\" } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(onPick).toHaveBeenCalledWith(
			expect.objectContaining({
				runnerId: "prov_win",
				dir: { path: "c:/Users/a/proj", name: "proj", git: false },
				mode: "current",
			}),
		);
		// 选中的位置出现在列表里；当前目录模式没有就地设置
		expect(screen.getByText("proj")).toBeInTheDocument();
		expect(screen.queryByTestId("runner-dir-config")).toBeNull();
	});

	it("最近目录：列出这台 runner 上线程用过的目录，点击选中", async () => {
		indexStore.getState().setAll(
			[
				{ id: "T-1", orbId: "orb_prov_win", cwd: "C:/old", updatedAt: 1 },
				{ id: "T-2", orbId: "orb_prov_win", cwd: "C:/work/app", updatedAt: 3 },
				{ id: "T-3", orbId: "orb_prov_win", cwd: "C:/work/app", updatedAt: 2 },
				{ id: "T-4", orbId: "orb_other", cwd: "/elsewhere", updatedAt: 9 },
			] as never,
			2,
		);
		const onPick = vi.fn<(p: RunnerPick) => void>();
		mount(onPick);
		fireEvent.click(await screen.findByText("win-box"));
		expect(screen.getByText("最近")).toBeInTheDocument();
		expect(screen.getAllByText("app")).toHaveLength(1);
		expect(screen.queryByText("elsewhere")).toBeNull();
		fireEvent.click(screen.getByText("app"));
		expect(onPick).toHaveBeenCalledWith(
			expect.objectContaining({
				dir: { path: "C:/work/app", name: "app", git: false },
			}),
		);
	});
});
