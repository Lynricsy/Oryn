import { setFlagsFromString } from "node:v8";
import { runInNewContext } from "node:vm";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, type MockInstance, vi } from "vitest";
import type { Entry } from "../../api/client";
import { realtime } from "../../realtime/socket";
import {
	type JobsSnapshot,
	mergeJobs,
	type ThreadJobs,
} from "../../state/jobs";
import {
	getThreadStore,
	peekThreadStore,
	type ThreadMessage,
} from "../../state/stores";
import { uiStore } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { MessageView } from "../transcript/MessageView";
import { findJob, openJob, useThreadJobs } from "./jobs-hooks";

const T = "T-jobs-hooks";

let seq = 0;
function entry(
	type: string,
	payload: Record<string, unknown>,
	ts?: number,
): Entry {
	seq++;
	return {
		seq,
		file: "main.jsonl",
		entryId: `e${seq}`,
		type,
		ts,
		payload: payload as Entry["payload"],
	};
}

/** 一次转入后台的 bash 调用：助手的 toolCall + 带 `details.async` 的工具结果。 */
function backgroundCall(
	callId: string,
	jobId: string,
	command: string,
	ts: number,
): Entry[] {
	return [
		entry("message", {
			message: {
				role: "assistant",
				content: [
					{
						type: "toolCall",
						id: callId,
						name: "bash",
						arguments: { command, cwd: "/repo" },
					},
				],
			},
		}),
		entry(
			"message",
			{
				message: {
					role: "toolResult",
					toolCallId: callId,
					toolName: "bash",
					content: [{ type: "text", text: `Background job ${jobId} started` }],
					details: { async: { state: "running", jobId, type: "bash" } },
				},
			},
			ts,
		),
	];
}

function delivery(jobId: string, text: string, ts: number): Entry {
	return entry(
		"custom_message",
		{
			customType: "async-result",
			display: true,
			content: `<system-notice>\nBackground job ${jobId} has completed.\n${text}\n</system-notice>`,
			details: {
				jobs: [{ jobId, type: "bash", status: "completed", durationMs: 5000 }],
			},
		},
		ts,
	);
}

function notify(jobId: string, line: string, ts: number): Entry {
	return entry(
		"custom_message",
		{
			customType: "async-notify",
			display: true,
			content: `<system-notice>\n${line}\n</system-notice>`,
			details: {
				reports: [
					{
						id: jobId,
						type: "bash",
						pattern: "ERR",
						lines: [line],
						running: true,
					},
				],
			},
		},
		ts,
	);
}

// 第一代 bg_1 已结束；Core 重启后第二代也叫 bg_1，仍在运行且可取消
const firstNotify = notify("bg_1", "ERR first", 1500);
const firstDelivery = delivery("bg_1", "one", 2000);
const entries = [
	...backgroundCall("c1", "bg_1", "first", 1000),
	firstNotify,
	firstDelivery,
	...backgroundCall("c2", "bg_1", "second", 3000),
];
const snapshot = {
	jobs: [],
	tree: [
		{
			depth: 0,
			cancellable: true,
			job: {
				id: "bg_1",
				type: "bash",
				status: "running",
				label: "second",
				startTime: 3000,
			},
		},
	],
} as unknown as JobsSnapshot;
const jobs: ThreadJobs = mergeJobs(entries, {}, snapshot, true);

/** 对话框当前展示的任务（与 JobDialog 同样经 findJob 取）。 */
function dialogJob() {
	const d = uiStore.getState().dialog;
	if (d?.kind !== "job") throw new Error("没有打开任务对话框");
	return findJob(jobs, d.id, d.key);
}

function makeCtx(): TranscriptContextValue {
	return {
		threadId: T,
		toolResults: new Map(),
		liveTools: {},
		subagents: {},
		openSubagent: vi.fn(),
		forkFrom: vi.fn(),
		rewindTo: vi.fn(),
		labelEntry: vi.fn(),
	};
}

/** 像 Transcript 那样渲染一条 custom_message 条目，展开事件行后点「查看任务」。 */
function openFromEventCard(e: Entry) {
	getThreadStore(T).setState({ entries });
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<TranscriptContext.Provider value={makeCtx()}>
					<MessageView
						message={{ ...(e.payload as object), role: "custom" }}
						entryId={e.entryId}
						live={false}
					/>
				</TranscriptContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const card = screen.getByTestId("job-event");
	const head = card.querySelector("button[aria-expanded]");
	if (!head) throw new Error("事件行不可展开");
	fireEvent.click(head);
	fireEvent.click(within(card).getByRole("button", { name: /查看任务/ }));
}

afterEach(() => {
	uiStore.getState().close();
});

describe("Core 重启复用 bg_1 后，历史入口打开的是那一次运行", () => {
	it("夹具：两代分别为 bg_1 与 bg_1#2，第二代运行中且可取消", () => {
		expect(
			jobs.jobs.map((j) => [j.key, j.command, j.status, j.cancellable]),
		).toEqual([
			["bg_1", "first", "completed", false],
			["bg_1#2", "second", "running", true],
		]);
	});

	it("旧工具卡点「查看任务」打开第一代，不带新任务的停止入口", () => {
		const key = jobs.byToolCall.get("c1");
		const job = key ? jobs.byKey.get(key) : undefined;
		if (!job) throw new Error("找不到 c1 的任务");
		openJob(job.id, job.key); // BackgroundToolView 的调用形态
		expect(dialogJob()?.command).toBe("first");
		expect(dialogJob()?.cancellable).toBe(false);
	});

	it("对话框在第二代上点「上一个」切到第一代", () => {
		const [prev, next] = jobs.jobs;
		if (!prev || !next) throw new Error("夹具缺任务");
		openJob(next.id, next.key);
		expect(dialogJob()?.key).toBe("bg_1#2");
		openJob(prev.id, prev.key); // JobDialog「上一个」的调用形态
		expect(dialogJob()?.key).toBe("bg_1");
	});

	it("第一代的交付卡点「查看任务」打开第一代", () => {
		openFromEventCard(firstDelivery);
		expect(dialogJob()?.key).toBe("bg_1");
		expect(dialogJob()?.cancellable).toBe(false);
	});

	it("第一代的输出提醒卡点「查看任务」打开第一代", () => {
		openFromEventCard(firstNotify);
		expect(dialogJob()?.key).toBe("bg_1");
		expect(dialogJob()?.cancellable).toBe(false);
	});
});

describe("合成任务的缓存随线程 store 回收（WH2-05）", () => {
	setFlagsFromString("--expose-gc");
	const gc = runInNewContext("gc") as () => void;
	const qc = new QueryClient();
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={qc}>{children}</QueryClientProvider>
	);

	/** 逐个打开 n 个线程（各有一段转录，挂一次 `useThreadJobs` 再离开），返回各自转录的弱引用。 */
	function visit(prefix: string, n: number): WeakRef<object>[] {
		const refs: WeakRef<object>[] = [];
		for (let i = 0; i < n; i++) {
			const id = `${prefix}-${i}`;
			const entries = Array.from({ length: 200 }, () =>
				entry("message", {
					message: { role: "user", content: [{ type: "text", text: "x" }] },
				}),
			);
			getThreadStore(id).getState().patchLocal({ entries });
			refs.push(new WeakRef(entries));
			const { unmount } = renderHook(() => useThreadJobs(id), { wrapper });
			unmount();
			cleanup();
		}
		return refs;
	}

	it("打开过的线程 store 被 LRU 淘汰后，转录可被回收", async () => {
		const refs = visit("T-wh205", 20);
		// 非活跃 store 只留最近的几个：最早打开的已淘汰
		expect(peekThreadStore("T-wh205-0")).toBeUndefined();
		for (let i = 0; i < 5; i++) {
			await new Promise((r) => setTimeout(r, 0));
			gc();
		}
		expect(refs.slice(0, 12).filter((r) => r.deref() !== undefined)).toEqual(
			[],
		);
	});

	it("同一线程同一帧多处读取拿到同一个合成结果", () => {
		const { result } = renderHook(
			() => [useThreadJobs("T-wh205-same"), useThreadJobs("T-wh205-same")],
			{ wrapper },
		);
		expect(result.current[0]).toBe(result.current[1]);
	});
});

describe("活动快照的失效点：live.reset", () => {
	let cmd: MockInstance<typeof realtime.cmd>;
	const calls = () =>
		cmd.mock.calls.filter(([, f]) => f.type === "get_jobs").length;
	const running = {
		jobs: [],
		tree: [
			{
				depth: 0,
				cancellable: true,
				job: {
					id: "bg_9",
					type: "bash",
					status: "running",
					label: "serve",
					startTime: 9000,
				},
			},
		],
	} as unknown as JobsSnapshot;

	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	/** 转录里有一个运行中的后台任务、agent 就绪，挂上 `useThreadJobs` 并等到首份快照。 */
	async function mountRunning(id: string) {
		cmd = vi
			.spyOn(realtime, "cmd")
			.mockImplementation(async () => running as never);
		getThreadStore(id)
			.getState()
			.patchLocal({
				agentStatus: "ready",
				entries: backgroundCall("c9", "bg_9", "serve", 9000),
			});
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const { result } = renderHook(() => useThreadJobs(id), {
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={qc}>{children}</QueryClientProvider>
			),
		});
		await waitFor(() => expect(calls()).toBe(1));
		const status = () =>
			result.current.jobs.find((j) => j.id === "bg_9")?.status;
		await waitFor(() => expect(status()).toBe("running"));
		const send = (...m: ThreadMessage[]) =>
			act(() => getThreadStore(id).getState().apply(m));
		return { status, send };
	}

	it("processEnded:true：旧进程的快照作废，运行中的任务记为已结束，不再取 get_jobs", async () => {
		const { status, send } = await mountRunning("T-jobs-proc-ended");
		// 进程换代：控制面同时报 agent 在启动（新进程还不可查询）
		await send(
			{ type: "live.reset", processEnded: true },
			{ type: "agent.status", status: "starting" },
		);
		expect(status()).toBe("ended");
		await act(async () => {});
		expect(calls()).toBe(1);
	});

	it("processEnded:false：agent 就绪时重取一次 get_jobs", async () => {
		const { status, send } = await mountRunning("T-jobs-frames-lost");
		await send({ type: "live.reset", processEnded: false });
		await waitFor(() => expect(calls()).toBe(2));
		expect(status()).toBe("running");
	});
});
