/**
 * 信息面板上下文卡：分项来自 `get_context_report`。报告要跟当前上下文对上——
 * 关掉面板期间上下文变了，重新打开时即便缓存的报告还在保鲜期内，也要按节流语义补取一次。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type { ResponseData } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { getThreadStore } from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { InfoPanel } from "./InfoPanel";

const WINDOW = 200_000;

/** 报告分项：只有系统提示词与消息两段，合计 = `used`。 */
function report(used: number): ResponseData<"get_context_report"> {
	return {
		contextWindow: WINDOW,
		model: "m",
		breakdown: {
			contextWindow: WINDOW,
			usedTokens: used,
			systemPromptTokens: 8_000,
			systemContextTokens: 0,
			instructionFilesTokens: 0,
			skillsTokens: 0,
			systemToolsTokens: 0,
			messagesTokens: used - 8_000,
		},
	} as unknown as ResponseData<"get_context_report">;
}

function setContext(id: string, tokens: number) {
	getThreadStore(id)
		.getState()
		.patchLocal({
			agentStatus: "ready",
			state: {
				contextUsage: {
					tokens,
					contextWindow: WINDOW,
					percent: (tokens / WINDOW) * 100,
				},
			},
		} as unknown as Partial<ThreadViewState>);
}

/** 上下文卡里所有量表（展开的分段条与卡头摘要的迷你条）的读数。 */
function meterValues(): string[] {
	return screen
		.getAllByRole("meter", { name: "上下文" })
		.map((m) => m.getAttribute("aria-valuenow") ?? "");
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe("InfoPanel 上下文分项", () => {
	it("关面板期间上下文变了，重开后在节流到期时补取，量表跟上当前上下文", async () => {
		const id = "T-ctx-reopen";
		let tokens = 48_000;
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockImplementation(
				async (_id, frame) =>
					(frame.type === "get_context_report"
						? report(tokens)
						: { subagents: [] }) as never,
			);
		const reports = () =>
			cmd.mock.calls.filter(([, f]) => f.type === "get_context_report").length;
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const mount = () =>
			render(
				<QueryClientProvider client={client}>
					<InfoPanel threadId={id} />
				</QueryClientProvider>,
			);

		setContext(id, tokens);
		const first = mount();
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(reports()).toBe(1);
		expect(meterValues().every((v) => v === "24")).toBe(true);

		// 关右栏；上下文涨到 100k（50%），随即重开——缓存报告仍在 15 秒保鲜期内
		first.unmount();
		tokens = 100_000;
		setContext(id, tokens);
		mount();
		await act(() => vi.advanceTimersByTimeAsync(0));
		// 节流：距上次取到不足 15 秒，不立刻补取
		expect(reports()).toBe(1);

		await act(() => vi.advanceTimersByTimeAsync(16_000));
		expect(reports()).toBe(2);
		expect(meterValues().every((v) => v === "50")).toBe(true);

		// 报告已对上当前上下文：之后不再重复请求
		await act(() => vi.advanceTimersByTimeAsync(60_000));
		expect(reports()).toBe(2);
	});

	it("Core 能报分类时，点开才取，列出压缩预留；上下文变了按节流补取，取不到退回行上那份", async () => {
		const id = "T-ctx-categories";
		let failing = false;
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockImplementation(async (_id, frame) => {
				if (frame.type === "get_context_report") return report(48_000) as never;
				if (frame.type !== "get_context_breakdown")
					return { subagents: [] } as never;
				if (failing) throw new Error("没有这个命令");
				return {
					contextWindow: WINDOW,
					usedTokens: 48_000,
					autoCompactBufferTokens: 20_000,
					freeTokens: 132_000,
					categories: [{ id: "built-in-tools", tokens: 48_000 }],
				} as never;
			});
		const asked = () =>
			cmd.mock.calls.filter(([, f]) => f.type === "get_context_breakdown")
				.length;
		const mount = () =>
			render(
				<QueryClientProvider
					client={
						new QueryClient({ defaultOptions: { queries: { retry: false } } })
					}
				>
					<InfoPanel threadId={id} />
				</QueryClientProvider>,
			);
		const use = (tokens: number) => {
			setContext(id, tokens);
			getThreadStore(id).setState((s) => ({
				state: {
					...s.state,
					model: { id: "m", provider: "p" },
					compactionBoundaries: {
						thresholdPercent: 90,
						speculationPercent: 80,
					},
				} as never,
			}));
		};
		use(48_000);
		const first = mount();
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(asked()).toBe(0);

		fireEvent.click(screen.getByTestId("info-context"));
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(asked()).toBe(1);
		expect(screen.getByText("内置工具")).toBeInTheDocument();
		expect(screen.getByText("压缩预留").closest("tr")).toHaveTextContent(
			"20,000",
		);

		act(() => use(60_000));
		await act(() => vi.advanceTimersByTimeAsync(16_000));
		expect(asked()).toBe(2);
		first.unmount();

		failing = true;
		mount();
		fireEvent.click(screen.getByTestId("info-context"));
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(screen.queryByText("压缩预留")).toBeNull();
		expect(screen.getByText("系统提示词")).toBeInTheDocument();
	});

	it("回合进行中 store 写入的报告立即生效：读数与分段同一份，不等节流、不再重取", async () => {
		const id = "T-ctx-live";
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockImplementation(
				async (_id, frame) =>
					(frame.type === "get_context_report"
						? report(48_000)
						: { subagents: [] }) as never,
			);
		const reports = () =>
			cmd.mock.calls.filter(([, f]) => f.type === "get_context_report").length;
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		setContext(id, 48_000);
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(reports()).toBe(1);
		expect(meterValues().every((v) => v === "24")).toBe(true);

		// 助手消息落地后按帧拉到的报告（工具还在执行，没有 turn_end）：面板缓存的旧报告仍在保鲜期内
		const live = report(160_000).breakdown;
		if (!live) throw new Error("report() 必须带 breakdown");
		act(() =>
			getThreadStore(id)
				.getState()
				.apply([{ type: "context", breakdown: live }]),
		);
		expect(getThreadStore(id).getState().state?.contextUsage?.tokens).toBe(
			160_000,
		);
		expect(meterValues().every((v) => v === "80")).toBe(true);

		await act(() => vi.advanceTimersByTimeAsync(60_000));
		expect(reports()).toBe(1);
	});

	it("state 里的读数已过时（回合中途重新订阅）：面板取到的报告写回 store，标题读数与分段一致", async () => {
		const id = "T-ctx-stale";
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockImplementation(
				async (_id, frame) =>
					(frame.type === "get_context_report"
						? report(138_000)
						: { subagents: [] }) as never,
			);
		const reports = () =>
			cmd.mock.calls.filter(([, f]) => f.type === "get_context_report").length;
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		setContext(id, 33_000);
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(reports()).toBe(1);
		expect(getThreadStore(id).getState().state?.contextUsage?.tokens).toBe(
			138_000,
		);
		expect(meterValues().every((v) => v === "69")).toBe(true);

		await act(() => vi.advanceTimersByTimeAsync(60_000));
		expect(reports()).toBe(1);
	});

	it("报告在途期间 state 有了新读数：不拿旧报告覆盖它", async () => {
		const id = "T-ctx-race";
		// tsconfig 的 lib 早于 es2024，没有 Promise.withResolvers
		let resolve: (v: never) => void = () => {};
		const pending = new Promise<never>((r) => {
			resolve = r;
		});
		vi.spyOn(realtime, "cmd").mockImplementation(async (_id, frame) =>
			frame.type === "get_context_report"
				? pending
				: ({ subagents: [] } as never),
		);
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		setContext(id, 33_000);
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
		await act(() => vi.advanceTimersByTimeAsync(0));
		setContext(id, 150_000);
		await act(async () => {
			resolve(report(138_000) as never);
			await vi.advanceTimersByTimeAsync(0);
		});
		expect(getThreadStore(id).getState().state?.contextUsage?.tokens).toBe(
			150_000,
		);
	});
});

describe("InfoPanel orb 规格（M14）", () => {
	it("orb 带 githubLogin 时显示 GitHub 账号", async () => {
		const id = "T-orb-github";
		vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
		getThreadStore(id)
			.getState()
			.patchLocal({
				orb: {
					id: "orb-github-1",
					providerId: "prov",
					providerName: "local",
					type: "medium",
					cpus: 4,
					memoryMB: 8192,
					image: "oryn-orb:dev",
					state: "ready",
					stateChangedAt: 1,
					createdAt: 1,
					threadIds: [id],
					githubLogin: "oryn-owner",
				} as unknown as ThreadViewState["orb"],
			});
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
		await act(() => vi.advanceTimersByTimeAsync(0));
		fireEvent.click(screen.getByTestId("info-machine-open"));
		expect(screen.getByText("@oryn-owner")).toBeInTheDocument();
		// 还没采到样时也能看进程排行
		expect(screen.getByRole("button", { name: "CPU 占用排行" })).toBeVisible();
	});
});

describe("InfoPanel orb 唤醒", () => {
	function renderStopped(id: string, extra: Record<string, unknown> = {}) {
		vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
		getThreadStore(id)
			.getState()
			.patchLocal({
				orb: {
					id: `orb-${id}`,
					providerId: "prov",
					providerName: "local",
					type: "medium",
					cpus: 4,
					memoryMB: 8192,
					image: "oryn-orb:dev",
					state: "stopped",
					stateChangedAt: 1,
					createdAt: 1,
					threadIds: [id],
					...extra,
				} as unknown as ThreadViewState["orb"],
			});
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
	}

	it("普通 orb 停机：点「唤醒」向本线程发 POST threads/{id}/wake", async () => {
		const id = "T-orb-stopped";
		const fetch = vi
			.spyOn(globalThis, "fetch")
			.mockImplementation(async () => new Response(null, { status: 202 }));
		renderStopped(id);
		await act(() => vi.advanceTimersByTimeAsync(0));
		fetch.mockClear();
		await act(async () => {
			screen.getByRole("button", { name: "唤醒" }).click();
			await vi.advanceTimersByTimeAsync(0);
		});
		const calls = fetch.mock.calls.map(([req]) => req as Request);
		expect(
			calls.some(
				(r) =>
					r.method === "POST" &&
					new URL(r.url).pathname === `/api/v1/threads/${id}/wake`,
			),
		).toBe(true);
	});

	it("runner 停机（离线）不给唤醒按钮", async () => {
		vi.spyOn(globalThis, "fetch").mockImplementation(
			async () =>
				new Response('{"runners":[],"copies":[],"unsaved":[]}', {
					status: 200,
					headers: { "Content-Type": "application/json" },
				}),
		);
		renderStopped("T-runner-stopped", { kind: "runner", type: "runner" });
		await act(() => vi.advanceTimersByTimeAsync(0));
		expect(screen.queryByRole("button", { name: "唤醒" })).toBeNull();
	});
});

describe("InfoPanel 待办连续修改（WH1-01）", () => {
	type Phase = { name: string; tasks: { content: string; status: string }[] };
	const XY: Phase[] = [
		{
			name: "",
			tasks: [
				{ content: "X", status: "pending" },
				{ content: "Y", status: "pending" },
			],
		},
	];

	/** 挂上只有待办 X、Y 的线程面板；返回各行的状态钮取法。 */
	function mountTodos(id: string) {
		getThreadStore(id)
			.getState()
			.patchLocal({
				agentStatus: "ready",
				state: { todoPhases: XY },
			} as unknown as Partial<ThreadViewState>);
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>,
		);
		// 卡头折叠钮也叫「待办」：按列表行取各自的状态钮
		return (content: string) =>
			within(
				screen.getByText(content).closest("li") as HTMLElement,
			).getAllByRole("button")[0] as HTMLElement;
	}

	const statuses = (id: string) =>
		getThreadStore(id)
			.getState()
			.state?.todoPhases?.[0]?.tasks.map((t) => t.status);

	it("第一个 set_todos 未应答时再点第二条：两次修改都送到 Core 并留在面板上", async () => {
		const id = "T-wh1-01-both";
		let core: Phase[] = XY;
		const sent: Phase[][] = [];
		const releases: (() => void)[] = [];
		vi.spyOn(realtime, "cmd").mockImplementation(async (_id, frame) => {
			if (frame.type !== "set_todos") return { subagents: [] } as never;
			const phases = frame.phases;
			sent.push(phases);
			// Core 按到达顺序整表替换，应答由测试放行
			core = phases;
			await new Promise<void>((r) => releases.push(r));
			return { todoPhases: phases } as never;
		});
		const statusBtn = mountTodos(id);
		await act(async () => {
			fireEvent.click(statusBtn("X")); // X → 进行中，应答悬挂
		});
		await act(async () => {
			fireEvent.click(statusBtn("Y")); // Y → 进行中
		});
		// 应答逐个放行（串行发送时第二个请求在第一个应答后才发出）
		while (releases.length > 0 || sent.length < 2) {
			await act(async () => {
				releases.shift()?.();
			});
		}
		expect(sent).toHaveLength(2);
		expect(core[0]?.tasks.map((t) => t.status)).toEqual([
			"in_progress",
			"in_progress",
		]);
		expect(statuses(id)).toEqual(["in_progress", "in_progress"]);
	});

	it("set_todos 失败：面板回到修改前的清单并显示错误", async () => {
		const id = "T-wh1-01-fail";
		vi.spyOn(realtime, "cmd").mockImplementation(async (_id, frame) => {
			if (frame.type !== "set_todos") return { subagents: [] } as never;
			throw new Error("写入失败");
		});
		const statusBtn = mountTodos(id);
		await act(async () => {
			fireEvent.click(statusBtn("X"));
		});
		expect(statuses(id)).toEqual(["pending", "pending"]);
		expect(screen.getByText("写入失败")).toBeInTheDocument();
	});

	it("换线程：没提交的待办不带过去；原线程在途的保存失败只影响原线程", async () => {
		const from = "T-todo-from";
		const to = "T-todo-to";
		const OTHER: Phase[] = [
			{ name: "", tasks: [{ content: "Z", status: "pending" }] },
		];
		const sent: [string, Phase[]][] = [];
		let fail!: (e: Error) => void;
		vi.spyOn(realtime, "cmd").mockImplementation(async (id, frame) => {
			if (frame.type !== "set_todos") return { subagents: [] } as never;
			sent.push([id, frame.phases]);
			if (id === from)
				await new Promise<void>((_, reject) => {
					fail = reject;
				});
			return { todoPhases: frame.phases } as never;
		});
		for (const [id, todoPhases] of [
			[from, XY],
			[to, OTHER],
		] as const)
			getThreadStore(id)
				.getState()
				.patchLocal({
					agentStatus: "ready",
					state: { todoPhases },
				} as unknown as Partial<ThreadViewState>);
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const panel = (id: string) => (
			<QueryClientProvider client={client}>
				<InfoPanel threadId={id} />
			</QueryClientProvider>
		);
		const { rerender } = render(panel(from));
		const add = (text: string) => {
			fireEvent.click(screen.getByText("添加待办…"));
			const field = screen.getByPlaceholderText("添加待办…");
			fireEvent.change(field, { target: { value: text } });
			return field.closest("form") as HTMLElement;
		};
		const first = add("原线程在途的");
		await act(async () => {
			fireEvent.submit(first);
		});
		rerender(panel(to));
		expect(screen.queryByPlaceholderText("添加待办…")).toBeNull();
		const second = add("新线程的");
		await act(async () => {
			fireEvent.submit(second);
		});
		await act(async () => fail(new Error("写入失败")));

		expect(
			sent.map(([id, p]) => [id, p[0]?.tasks.map((x) => x.content)]),
		).toEqual([
			[from, ["X", "Y", "原线程在途的"]],
			[to, ["Z", "新线程的"]],
		]);
		const contents = (id: string) =>
			getThreadStore(id)
				.getState()
				.state?.todoPhases?.[0]?.tasks.map((x) => x.content);
		expect(contents(from)).toEqual(["X", "Y"]);
		expect(contents(to)).toEqual(["Z", "新线程的"]);
		expect(screen.queryByText("写入失败")).toBeNull();
	});
});

describe("InfoPanel 项目待办", () => {
	const TODO = {
		id: "ptd_A",
		text: "补一条回归测试\n细节",
		origin: "owner",
		createdAt: 1,
		updatedAt: 1,
	};
	let patches: { path: string; body: unknown }[];

	function mountWith(id: string, projectId?: string) {
		vi.useRealTimers();
		patches = [];
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
			const req = input as Request;
			const path = new URL(req.url).pathname;
			if (req.method === "PATCH") {
				const body = await req.json();
				patches.push({ path, body });
				return Response.json({ ...TODO, ...body });
			}
			if (path === "/api/v1/projects/prj_a/todos")
				return Response.json({ todos: [TODO] });
			if (path === "/api/v1/projects")
				return Response.json({
					projects: [
						{
							id: "prj_a",
							name: "oryn",
							shallowClone: false,
							keepUnpushed: true,
							snapshots: true,
							warmOrbs: 0,
							createdAt: 1,
							updatedAt: 1,
						},
					],
				});
			if (path === "/api/v1/threads") return Response.json({ threads: [] });
			return Response.json({ code: "not_found" }, { status: 404 });
		});
		getThreadStore(id)
			.getState()
			.patchLocal({
				agentStatus: "ready",
				thread: {
					id,
					title: "当前线程",
					titleSource: "auto",
					state: "idle",
					stateChangedAt: 1,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 1,
					updatedAt: 1,
					...(projectId ? { projectId } : {}),
				},
			} as unknown as Partial<ThreadViewState>);
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		render(
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<InfoPanel threadId={id} />
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	it("线程属于项目：显示「项目待办」段；「发到当前线程」发 prompt 并把待办挂到本线程", async () => {
		const id = "T-ptd-send";
		const cmd = vi
			.spyOn(realtime, "cmd")
			.mockResolvedValue({ subagents: [] } as never);
		mountWith(id, "prj_a");
		fireEvent.click(screen.getByRole("button", { name: /^项目待办/ }));
		const row = await screen.findByTestId("project-todo-row");
		fireEvent.click(within(row).getByRole("button", { name: "更多操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "发到当前线程" }));
		await waitFor(() =>
			expect(patches).toEqual([
				{
					path: "/api/v1/projects/prj_a/todos/ptd_A",
					body: { threadId: id },
				},
			]),
		);
		const prompts = cmd.mock.calls.filter(([, f]) => f.type === "prompt");
		expect(prompts).toHaveLength(1);
		expect(prompts[0]?.[0]).toBe(id);
		expect(prompts[0]?.[1]).toMatchObject({ message: TODO.text });
	});

	it("线程不属于项目：不渲染该段", async () => {
		vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
		mountWith("T-ptd-none");
		await act(async () => {});
		expect(screen.queryByRole("button", { name: /^项目待办/ })).toBeNull();
		expect(screen.queryByTestId("project-todo-list")).toBeNull();
	});

	it("换到另一个项目的线程：没提交的项目待办不带过去，新建只写到当前项目", async () => {
		vi.useRealTimers();
		vi.spyOn(realtime, "cmd").mockResolvedValue({ subagents: [] } as never);
		const posts: { path: string; body: unknown }[] = [];
		vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
			const req = input as Request;
			const path = new URL(req.url).pathname;
			if (req.method === "POST") {
				const body = await req.json();
				posts.push({ path, body });
				return Response.json({ ...TODO, ...body, id: "ptd_new" });
			}
			if (path.endsWith("/todos")) return Response.json({ todos: [TODO] });
			if (path === "/api/v1/projects")
				return Response.json({ projects: [{ id: "prj_a" }, { id: "prj_b" }] });
			if (path === "/api/v1/threads") return Response.json({ threads: [] });
			return Response.json({ code: "not_found" }, { status: 404 });
		});
		for (const [id, projectId] of [
			["T-ptd-a", "prj_a"],
			["T-ptd-b", "prj_b"],
		] as const)
			getThreadStore(id)
				.getState()
				.patchLocal({
					agentStatus: "ready",
					thread: { id, projectId },
				} as unknown as Partial<ThreadViewState>);
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const panel = (id: string) => (
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<InfoPanel threadId={id} />
				</MemoryRouter>
			</QueryClientProvider>
		);
		const open = () =>
			fireEvent.click(screen.getByRole("button", { name: /^项目待办/ }));
		// 线程待办也有一行同名的「添加待办…」：只在项目待办清单里找
		const label = i18n.t("projectTodos.add");
		const list = async () =>
			within(await screen.findByTestId("project-todo-list"));
		// 先看过 B，切过去时它的待办已在缓存里
		const { rerender } = render(panel("T-ptd-b"));
		open();
		await screen.findByTestId("project-todo-row");
		rerender(panel("T-ptd-a"));
		open();
		fireEvent.click((await list()).getByRole("button", { name: label }));
		fireEvent.change((await list()).getByRole("textbox", { name: label }), {
			target: { value: "给项目 A 的" },
		});
		rerender(panel("T-ptd-b"));
		expect(screen.queryByRole("textbox", { name: label })).toBeNull();
		open();
		fireEvent.click((await list()).getByRole("button", { name: label }));
		const field = (await list()).getByRole("textbox", { name: label });
		fireEvent.change(field, { target: { value: "给项目 B 的" } });
		fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() =>
			expect(posts).toMatchObject([
				{
					path: "/api/v1/projects/prj_b/todos",
					body: { text: "给项目 B 的" },
				},
			]),
		);
	});
});
