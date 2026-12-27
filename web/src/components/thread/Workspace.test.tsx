/**
 * 工作区回收与恢复（M39）的线程页：信息面板在线程没有 orb 时显示工作区备份（保存时间、大小、到期、立即恢复 / 重试），
 * 有 orb 时显示预计释放时刻；输入区上方的提示条（已保存不可关闭、恢复失败带原因与重试、即将释放可关闭）；
 * 保存态发出的消息在排队条标「恢复后发送」。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { realtime } from "../../realtime/socket";
import {
	addOptimisticQueue,
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { EnvBanner } from "./EnvBanner";
import { InfoPanel } from "./InfoPanel";
import { QueueBar } from "./QueueBar";

const T = "T-0193a1b2-0000-7000-8000-0000000039f1";
const ORB = "orb-01jd39test0000000000000001";
const DAY = 86_400_000;

const SAVED: Schemas["ThreadWorkspace"] = {
	state: "saved",
	archiveId: "wsa_01JD39WSA00000000000000001",
	savedAt: Date.now() - 2 * DAY,
	sizeBytes: 1_288_490_189,
};

function thread(extra: Partial<Thread> = {}): Thread {
	return {
		id: T,
		title: "📦 DEPS",
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 0,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 0,
		updatedAt: 0,
		...extra,
	};
}

function orb(extra: Partial<Orb> = {}): Orb {
	return {
		id: ORB,
		providerId: "prov_1",
		providerName: "local",
		type: "medium",
		cpus: 4,
		memoryMB: 8192,
		image: "oryn-orb:dev",
		state: "ready",
		stateChangedAt: Date.now(),
		createdAt: 0,
		threadIds: [T],
		...extra,
	};
}

function seed(t: Thread, o?: Orb) {
	indexStore.getState().setAll([t], 1);
	if (o) indexStore.getState().upsertOrb(o);
	getThreadStore(T)
		.getState()
		.patchLocal({ thread: t, ...(o ? { orb: o } : {}) });
}

function mount(node: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** fetch 的请求：只记方法与路径，按路径给最小应答。 */
let requests: { method: string; path: string }[] = [];

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	requests = [];
	vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
		const req = input as Request;
		const path = new URL(req.url).pathname;
		requests.push({ method: req.method, path });
		if (path.endsWith("/workspace/restore"))
			return Response.json(
				{
					id: "swp_01JD37SWAP000000000000001",
					kind: "restore",
					stage: "create_orb",
					fromOrbId: "orb-gone",
					targetProvider: "prov_1",
					targetType: "medium",
					threadIds: [T],
					cancellable: false,
					archiveId: SAVED.archiveId,
					createdAt: 0,
					updatedAt: 0,
				},
				{ status: 202 },
			);
		if (path === "/api/v1/projects") return Response.json({ projects: [] });
		return Response.json({ code: "not_found", message: "" }, { status: 404 });
	});
});

afterEach(() => {
	resetThreadStores();
	indexStore.getState().setAll([], 0);
	indexStore.setState({ orbs: {} });
	localStorage.clear();
	vi.restoreAllMocks();
});

const restoreCalls = () =>
	requests.filter(
		(r) =>
			r.method === "POST" &&
			r.path === `/api/v1/threads/${T}/workspace/restore`,
	);

describe("信息面板：工作区备份", () => {
	it("没有 orb、工作区已保存：显示保存时间、大小、跟随线程；「立即恢复」发恢复请求并转为恢复中", async () => {
		seed(thread({ workspace: SAVED }));
		mount(<InfoPanel threadId={T} />);
		const block = screen.getByTestId("workspace-saved");
		expect(block).toHaveAttribute("data-state", "saved");
		expect(block).toHaveTextContent("已保存");
		expect(block).toHaveTextContent("工作区备份");
		expect(screen.getByText("1.2 GB")).toBeInTheDocument();
		expect(screen.getByText("跟随线程保留")).toBeInTheDocument();
		expect(screen.queryByText("线程没有 orb（只读）。")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "立即恢复" }));
		await waitFor(() => expect(restoreCalls()).toHaveLength(1));
		await waitFor(() =>
			expect(screen.getByTestId("workspace-saved")).toHaveAttribute(
				"data-state",
				"restoring",
			),
		);
		expect(screen.queryByRole("button", { name: "立即恢复" })).toBeNull();
	});

	it("恢复失败：显示原因、到期时刻与「重试」", async () => {
		seed(
			thread({
				state: "error",
				workspace: {
					...SAVED,
					state: "restore_failed",
					errorCode: "import_failed",
					error: "no space left on device",
					expiresAt: Date.now() + 20 * DAY,
				},
			}),
		);
		mount(<InfoPanel threadId={T} />);
		expect(screen.getByTestId("workspace-failed")).toHaveTextContent(
			"原因：导入工作区失败",
		);
		expect(screen.getByText(/^保留到/)).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await waitFor(() => expect(restoreCalls()).toHaveLength(1));
	});

	it("恢复失败（threads_changed）：显示恢复专用的原因，不是「未知原因」", () => {
		seed(
			thread({
				state: "error",
				workspace: {
					...SAVED,
					state: "restore_failed",
					errorCode: "threads_changed",
				},
			}),
		);
		mount(<InfoPanel threadId={T} />);
		const failed = screen.getByTestId("workspace-failed");
		expect(failed).toHaveTextContent("原因：恢复期间备份关联的线程有了变化");
		expect(failed).not.toHaveTextContent("未知原因");
	});

	it("恢复失败（只有热换文案的码）：退到热换的原因文案", () => {
		seed(
			thread({
				state: "error",
				workspace: {
					...SAVED,
					state: "restore_failed",
					errorCode: "quota_exceeded",
				},
			}),
		);
		mount(<InfoPanel threadId={T} />);
		expect(screen.getByTestId("workspace-failed")).toHaveTextContent(
			"原因：工作区备份总量已达上限",
		);
	});

	it("没有 orb 也没有备份：仍是只读说明", () => {
		seed(thread());
		mount(<InfoPanel threadId={T} />);
		expect(screen.getByText("线程没有 orb（只读）。")).toBeInTheDocument();
		expect(screen.queryByTestId("workspace-saved")).toBeNull();
	});

	it("闲置后没能释放：说明原因、涉及的路径、占用大小与怎么处理", () => {
		seed(
			thread({ orbId: ORB }),
			orb({
				state: "stopped",
				reclaimAt: Date.now() - DAY,
				reclaimBlocked: {
					errorCode: "incomplete",
					at: Date.now() - DAY,
					issues: Array.from({ length: 20 }, (_, i) => ({
						path: `/home/user/workspace/data/${i}.bin`,
						reason: i === 0 ? "unreadable" : "some_future_reason",
					})),
					issueCount: 42,
					bytes: 3 * 1024 ** 3,
				},
			}),
		);
		mount(<InfoPanel threadId={T} />);
		const box = screen.getByTestId("reclaim-blocked");
		expect(box).toHaveTextContent("环境原样保留（3.0 GB）");
		expect(box).toHaveTextContent("有内容保存不了");
		expect(box).toHaveTextContent("/home/user/workspace/data/0.bin 读不了");
		expect(box).toHaveTextContent("/home/user/workspace/data/1.bin 不能保存");
		expect(box).toHaveTextContent("还有 37 处");
		expect(screen.queryByTestId("orb-reclaim")).toBeNull();
		expect(box).toHaveTextContent("下次检查时能完整保存就自动释放");
	});

	it("旧版本保存的备份：写明当时没有保存什么；完整的备份不写", () => {
		seed(thread({ workspace: { ...SAVED, workspaceOnly: true } }));
		const { unmount } = mount(<InfoPanel threadId={T} />);
		expect(screen.getByText(/由旧版本保存/)).toHaveTextContent(".env");
		unmount();
		resetThreadStores();
		seed(thread({ workspace: SAVED }));
		mount(<InfoPanel threadId={T} />);
		expect(screen.queryByText(/由旧版本保存/)).toBeNull();
	});

	it("有 orb 且带 reclaimAt：「机器」里写预计释放时刻", () => {
		seed(thread({ orbId: ORB }), orb({ reclaimAt: Date.now() + 3 * DAY }));
		mount(<InfoPanel threadId={T} />);
		fireEvent.click(screen.getByTestId("info-machine-open"));
		const reclaim = screen.getByTestId("orb-reclaim");
		expect(reclaim).toHaveTextContent("预计释放");
		expect(reclaim.title).toContain("将保存并释放");
	});
});

describe("提示条：工作区", () => {
	it("已保存：信息条，不可关闭，「立即恢复」发恢复请求", async () => {
		seed(thread({ workspace: SAVED }));
		mount(<EnvBanner threadId={T} />);
		const banner = screen.getByTestId("env-banner");
		expect(banner).toHaveAttribute("data-kind", "workspace_saved");
		expect(banner).toHaveTextContent("已保存环境，发消息即恢复");
		expect(screen.queryByRole("button", { name: "忽略" })).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "立即恢复" }));
		await waitFor(() => expect(restoreCalls()).toHaveLength(1));
	});

	it("恢复中：转圈与说明，没有按钮", () => {
		seed(thread({ workspace: { ...SAVED, state: "restoring" } }));
		mount(<EnvBanner threadId={T} />);
		expect(screen.getByTestId("env-banner")).toHaveTextContent(
			"正在恢复工作区…",
		);
		expect(screen.queryByRole("button")).toBeNull();
	});

	it("恢复失败：压过线程的 agent_failed，带原因，「重试」走恢复接口而不是唤醒", async () => {
		seed(
			thread({
				state: "error",
				error: {
					kind: "agent_failed",
					reason: "restore_failed: import_failed",
				},
				workspace: {
					...SAVED,
					state: "restore_failed",
					errorCode: "probe_failed",
				},
			}),
		);
		mount(<EnvBanner threadId={T} />);
		const banner = screen.getByTestId("env-banner");
		expect(banner).toHaveAttribute("data-kind", "restore_failed");
		expect(banner).toHaveTextContent("工作区恢复失败");
		expect(banner).toHaveTextContent("原因：会话在新 orb 上续不上");
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await waitFor(() => expect(restoreCalls()).toHaveLength(1));
		expect(requests.some((r) => r.path.endsWith("/wake"))).toBe(false);
	});

	it("即将释放：可关闭，关闭后不再出现", () => {
		seed(
			thread({ orbId: ORB }),
			orb({
				state: "stopped",
				reclaimAt: Date.now() + 2 * DAY,
				reclaimNoticeAt: Date.now() - DAY,
			}),
		);
		mount(<EnvBanner threadId={T} />);
		const banner = screen.getByTestId("env-banner");
		expect(banner).toHaveAttribute("data-kind", "reclaim_soon");
		expect(banner).toHaveTextContent("将被保存并释放");
		fireEvent.click(screen.getByRole("button", { name: "忽略" }));
		expect(screen.queryByTestId("env-banner")).toBeNull();
	});
});

it("工作区恢复期间暂存的消息在排队条标「恢复后发送」", () => {
	seed(thread({ workspace: SAVED }));
	addOptimisticQueue(
		T,
		"followUp",
		"升级完跑一遍测试",
		undefined,
		undefined,
		"restore",
	);
	mount(<QueueBar threadId={T} />);
	const item = screen
		.getByText("升级完跑一遍测试")
		.closest("[data-queue-held]") as HTMLElement;
	expect(item).toHaveAttribute("data-queue-held", "restore");
	expect(item).toHaveTextContent("恢复后发送");
});
