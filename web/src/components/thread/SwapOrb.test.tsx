/**
 * 更换 orb（M37 热换；M39 跨 provider）：菜单在 runner / box / 搬迁中置灰（失败后可再换）；对话框列出含已归档的全部线程、
 * 按 provider 分组列类型（当前 provider 在前，离线的不列），同 provider 提交发出 `{type}`，选其它 provider 时出现「会丢的东西」
 * 清单、请求体带 `provider`；信息面板按 `stage` 显示进度与取消（仅 `cancellable`）、失败原因与「再试一次…」，跨 provider 与
 * 恢复各有进度文案，回滚入口只在 `Orb.rollback` 存在时出现，未知的种类 / 阶段不崩；搬迁期间暂存的消息在排队条标「搬迁完成后发送」。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import { makeOrb, providers } from "../../mock/fixtures";
import {
	addOptimisticQueue,
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { SwapNotice } from "./InfoPanel";
import { QueueBar } from "./QueueBar";
import { SwapOrbDialog } from "./SwapOrbDialog";
import { useThreadActions } from "./ThreadHeader";

const T = "T-0193a1b2-0000-7000-8000-0000000005a1";
const ARCHIVED = "T-0193a1b2-0000-7000-8000-0000000005a2";
const ORB = "orb-01jcz8m3w4x5y6z7a8b9c0swap";
const OTHER = "prov_01JCZ000000000000000OTHER";

function thread(id: string, extra: Partial<Thread> = {}): Thread {
	return {
		id,
		title: "🔁 WS: 重连",
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 0,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 0,
		updatedAt: 0,
		orbId: ORB,
		...extra,
	} as unknown as Thread;
}

function swap(extra: Partial<Schemas["OrbSwap"]> = {}): Schemas["OrbSwap"] {
	return {
		id: "swp_01JD37SWAP000000000000000001",
		kind: "snapshot",
		stage: "quiesce",
		fromOrbId: ORB,
		targetProvider: providers[0]?.id ?? "",
		targetType: "large",
		threadIds: [T, ARCHIVED],
		cancellable: true,
		createdAt: 0,
		updatedAt: 0,
		...extra,
	};
}

function orbOf(extra: Partial<Orb> = {}): Orb {
	return { ...makeOrb(ORB, [T, ARCHIVED]), ...extra };
}

function seed(orb: Partial<Orb> = {}) {
	getThreadStore(T)
		.getState()
		.apply([
			{ type: "thread", thread: thread(T) },
			{ type: "orb", orb: orbOf(orb) },
		]);
}

function client(): QueryClient {
	return new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
}

function wrap(qc = client()) {
	return ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={qc}>
			<MemoryRouter>{children}</MemoryRouter>
		</QueryClientProvider>
	);
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
});

afterEach(() => {
	resetThreadStores();
	indexStore.getState().setAll([], 0);
	// 提交的应答会把搬迁写进索引里的 orb；不清掉的话后面的用例看到的是「搬迁中」
	indexStore.setState({ orbs: {} });
	vi.restoreAllMocks();
});

describe("线程菜单「更换 Orb…」", () => {
	function item(orb: Partial<Orb> | null) {
		if (orb) seed(orb);
		else
			getThreadStore(T)
				.getState()
				.apply([{ type: "thread", thread: thread(T, { orbId: undefined }) }]);
		const { result } = renderHook(() => useThreadActions(T), {
			wrapper: wrap(),
		});
		const found = result.current.items.find((i) => i.key === "swapOrb");
		expect(found).toBeDefined();
		return found;
	}

	it("普通 orb：可用，紧跟在 fork 之后", () => {
		seed();
		const { result } = renderHook(() => useThreadActions(T), {
			wrapper: wrap(),
		});
		const keys = result.current.items.map((i) => i.key);
		expect(keys.indexOf("swapOrb")).toBe(keys.indexOf("fork") + 1);
		expect(
			result.current.items.find((i) => i.key === "swapOrb")?.disabled,
		).toBe(false);
	});

	it.each([
		["runner", { kind: "runner" }, "runner 不能更换规格"],
		["box", { box: true }, "box 的规格在 Boxes 页管理"],
		["搬迁中", { swap: swap({ stage: "probe" }) }, "这台 orb 正在更换规格"],
		[
			"未知阶段也算搬迁中",
			{ swap: swap({ stage: "export" as Schemas["OrbSwapStage"] }) },
			"这台 orb 正在更换规格",
		],
	] as const)("%s：置灰并给出原因", (_, orb, reason) => {
		const entry = item(orb as Partial<Orb>);
		expect(entry?.disabled).toBe(true);
		expect(entry?.title).toBe(reason);
	});

	it("线程没有 orb：置灰", () => {
		expect(item(null)?.title).toBe("这个线程没有 orb");
	});

	it("上次搬迁失败：不置灰（可以再试）", () => {
		const entry = item({ swap: swap({ stage: "failed", cancellable: false }) });
		expect(entry?.disabled).toBe(false);
	});
});

describe("SwapOrbDialog", () => {
	function mount(onClose = () => undefined) {
		indexStore.getState().setAll([thread(T)], 1);
		const qc = client();
		qc.setQueryData(qk.providers, {
			providers: [
				// 只取当前 provider：mock 夹具里的其它 provider 不进来，名称断言只看这里列的
				...providers.slice(0, 1),
				{
					id: OTHER,
					name: "other",
					orbTypes: [{ name: "huge", cpus: 32, memoryMB: 65536 }],
					online: true,
					createdAt: 0,
				},
				{
					id: "prov_01JCZ0000000000000OFFLINE",
					name: "down",
					orbTypes: [{ name: "gone", cpus: 2, memoryMB: 2048 }],
					online: false,
					createdAt: 0,
				},
			],
		});
		qc.setQueryData(qk.threads(true), {
			threads: [thread(ARCHIVED, { title: "旧方案草稿", archivedAt: 1 })],
		});
		const Wrapper = wrap(qc);
		render(
			<Wrapper>
				<SwapOrbDialog threadId={T} onClose={onClose} />
			</Wrapper>,
		);
	}

	it("列出这台 orb 上的全部线程，已归档的带标记", () => {
		seed();
		mount();
		const rows = within(screen.getByTestId("swap-threads")).getAllByRole(
			"listitem",
		);
		expect(rows.map((r) => r.getAttribute("data-thread-id"))).toEqual([
			T,
			ARCHIVED,
		]);
		expect(rows[0]).toHaveTextContent("重连");
		expect(rows[0]).not.toHaveTextContent("已归档");
		expect(rows[1]).toHaveTextContent("旧方案草稿");
		expect(rows[1]).toHaveTextContent("已归档");
	});

	it("按 provider 分组：当前 provider 在前、当前类型不可选；其它在线 provider 在后，离线的不列", () => {
		seed();
		mount();
		const names = screen
			.getAllByRole("radio")
			.map((r) => (r as HTMLInputElement).value);
		const own = providers[0]?.orbTypes.map((t) => t.name) ?? [];
		expect(names.slice(0, own.length)).toEqual(own);
		expect(names).toContain("huge");
		expect(names).not.toContain("gone");
		expect(screen.getByRole("radio", { name: /^medium/ })).toBeDisabled();
		expect(screen.getByRole("radio", { name: /^huge/ })).toBeEnabled();
		// 同 provider 的选择不出丢失清单
		fireEvent.click(screen.getByRole("radio", { name: /^large/ }));
		expect(screen.queryByTestId("swap-lost")).toBeNull();
	});

	it("选其它 provider：出现会丢的东西，提交带 provider", async () => {
		seed();
		const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(
			async () =>
				new Response(
					JSON.stringify(
						swap({
							kind: "transfer",
							targetType: "huge",
							targetProvider: OTHER,
						}),
					),
					{ status: 202, headers: { "Content-Type": "application/json" } },
				),
		);
		const onClose = vi.fn();
		mount(onClose);
		fireEvent.click(screen.getByRole("radio", { name: /^huge/ }));
		const lost = screen.getByTestId("swap-lost");
		expect(lost).toHaveTextContent("被 .gitignore 忽略的文件");
		expect(lost).toHaveTextContent("系统软件包");
		expect(lost).toHaveTextContent("运行中的服务进程");
		expect(lost).toHaveTextContent("~/workspace 之外的家目录文件");
		expect(lost).toHaveTextContent("录屏");
		expect(lost).toHaveTextContent("Profile 归档");
		fireEvent.click(screen.getByRole("button", { name: "开始更换" }));
		await waitFor(() => expect(onClose).toHaveBeenCalled());
		const req = fetch.mock.calls[0]?.[0] as Request;
		expect(await req.json()).toEqual({ type: "huge", provider: OTHER });
	});

	it("提交发出 {type} 并关闭", async () => {
		seed();
		const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(
			async () =>
				new Response(JSON.stringify(swap({ targetType: "large" })), {
					status: 202,
					headers: { "Content-Type": "application/json" },
				}),
		);
		const onClose = vi.fn();
		mount(onClose);
		const submit = screen.getByRole("button", { name: "开始更换" });
		expect(submit).toBeDisabled();
		fireEvent.click(screen.getByRole("radio", { name: /^large/ }));
		fireEvent.click(submit);
		await waitFor(() => expect(onClose).toHaveBeenCalled());
		const req = fetch.mock.calls[0]?.[0] as Request;
		expect(req.method).toBe("POST");
		expect(new URL(req.url).pathname).toBe(`/api/v1/orbs/${ORB}/swap`);
		expect(await req.json()).toEqual({ type: "large" });
		// 应答并进索引里的 orb：信息面板与菜单不必等推送
		expect(indexStore.getState().orbs[ORB]?.swap?.targetType).toBe("large");
	});
});

describe("信息面板 SwapNotice", () => {
	function mount(orb: Orb) {
		const Wrapper = wrap();
		render(
			<Wrapper>
				<SwapNotice orb={orb} />
			</Wrapper>,
		);
	}

	it("等待回合结束：显示阶段与取消", () => {
		mount(orbOf({ swap: swap() }));
		const line = screen.getByTestId("swap-progress");
		expect(line).toHaveAttribute("data-stage", "quiesce");
		expect(line).toHaveTextContent("正在换成 large · 等待回合结束");
		expect(screen.getByRole("button", { name: "取消" })).toBeInTheDocument();
	});

	it.each([
		["snapshot", "拍快照"],
		["create_orb", "准备新 orb"],
		["probe", "验证"],
		["rebind", "切换"],
	] as const)("%s：显示阶段，不能取消", (stage, label) => {
		mount(orbOf({ swap: swap({ stage, cancellable: false }) }));
		expect(screen.getByTestId("swap-progress")).toHaveTextContent(label);
		expect(screen.queryByRole("button", { name: "取消" })).toBeNull();
	});

	it("未知的种类与阶段：按通用文案显示，不崩", () => {
		mount(
			orbOf({
				swap: swap({
					kind: "teleport" as Schemas["OrbSwapKind"],
					stage: "warp" as Schemas["OrbSwapStage"],
					cancellable: false,
				}),
			}),
		);
		expect(screen.getByTestId("swap-progress")).toHaveTextContent(
			"正在换成 large · 进行中",
		);
	});

	it.each([
		["transfer", "export", "正在跨 provider 换成 large · 导出工作区"],
		["transfer", "import", "正在跨 provider 换成 large · 导入工作区"],
		["restore", "import", "正在恢复工作区 · 导入工作区"],
	] as const)("%s / %s：进度文案", (kind, stage, text) => {
		mount(orbOf({ swap: swap({ kind, stage, cancellable: false }) }));
		expect(screen.getByTestId("swap-progress")).toHaveTextContent(text);
	});

	it("恢复失败：显示原因，不给「再试一次…」（重试在线程的工作区提示里）", () => {
		mount(
			orbOf({
				swap: swap({
					kind: "restore",
					stage: "failed",
					cancellable: false,
					errorCode: "import_failed",
				}),
			}),
		);
		expect(screen.getByTestId("swap-failed")).toHaveTextContent(
			"恢复失败：导入工作区失败",
		);
		expect(screen.queryByRole("button", { name: "再试一次…" })).toBeNull();
	});

	it("失败：显示原因与「再试一次…」，没有取消", () => {
		mount(
			orbOf({
				swap: swap({
					stage: "failed",
					cancellable: false,
					errorCode: "probe_failed",
					error: "session_mismatch",
				}),
			}),
		);
		expect(screen.getByTestId("swap-failed")).toHaveTextContent(
			"更换失败：会话在新 orb 上续不上",
		);
		expect(screen.getByRole("button", { name: "再试一次…" })).toBeVisible();
		expect(screen.queryByTestId("swap-progress")).toBeNull();
		expect(screen.queryByRole("button", { name: "取消" })).toBeNull();
	});

	it("未知失败码退到通用文案", () => {
		mount(
			orbOf({
				swap: swap({ stage: "failed", cancellable: false, errorCode: "x" }),
			}),
		);
		expect(screen.getByTestId("swap-failed")).toHaveTextContent("未知原因");
	});

	it("回滚入口只在 Orb.rollback 存在时出现", () => {
		const { unmount } = render(
			<QueryClientProvider client={client()}>
				<SwapNotice orb={orbOf()} />
			</QueryClientProvider>,
		);
		expect(screen.queryByRole("button", { name: "回滚…" })).toBeNull();
		unmount();
		mount(
			orbOf({
				rollback: { fromOrbId: "orb-old", until: Date.now() + 3600_000 },
			}),
		);
		expect(screen.getByTestId("swap-rollback")).toHaveTextContent(
			"已从旧规格换来",
		);
		expect(screen.getByRole("button", { name: "回滚…" })).toBeVisible();
	});

	it("回滚进行中不再显示回滚入口", () => {
		mount(
			orbOf({
				rollback: { fromOrbId: "orb-old", until: Date.now() + 3600_000 },
				swap: swap({ kind: "rollback", stage: "probe", cancellable: false }),
			}),
		);
		expect(screen.getByTestId("swap-progress")).toHaveTextContent(
			"正在回滚 · 验证",
		);
		expect(screen.queryByRole("button", { name: "回滚…" })).toBeNull();
	});
});

it("搬迁期间暂存的消息在排队条标「搬迁完成后发送」", () => {
	seed({ swap: swap() });
	addOptimisticQueue(
		T,
		"followUp",
		"搬完再看日志",
		undefined,
		undefined,
		"swap",
	);
	render(<QueueBar threadId={T} />, { wrapper: wrap() });
	const item = screen
		.getByText("搬完再看日志")
		.closest("[data-queue-held]") as HTMLElement;
	expect(item).toHaveAttribute("data-queue-held", "swap");
	expect(item).toHaveTextContent("搬迁完成后发送");
});
