import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import "../../i18n";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import {
	applyAgentStatus,
	type ThreadViewState,
} from "../../state/thread-reducer";
import { WaitingBar } from "../composer/WaitingBar";
import { WorkingFooter } from "./WorkingFooter";

const TID = "T-footer";
afterEach(() => {
	cleanup();
	resetThreadStores();
});

function show(error?: Thread["error"], state: Thread["state"] = "error") {
	act(() =>
		getThreadStore(TID)
			.getState()
			.patchLocal({
				agentStatus: "exited",
				thread: { id: TID, state, error } as Thread,
				waiting: ["a", "b"].map((key) => ({
					key,
					text: key,
					dispatched: false,
				})) as never,
			}),
	);
	render(
		<>
			<WorkingFooter threadId={TID} />
			<WaitingBar threadId={TID} />
		</>,
	);
}

describe("等模型回应", () => {
	const ID = "T-silent";
	const NOW = 1_800_000_000_000;
	const entry = (
		role: string,
		ts: number,
		entryId = `e-${role}`,
		parentId?: string,
	) => ({
		seq: 1,
		file: "s.jsonl",
		entryId,
		parentId,
		type: "message",
		ts,
		payload: { type: "message", message: { role, content: "x" } },
	});
	const patch = (p: object) =>
		act(() => getThreadStore(ID).setState(p as never));
	const hint = () => screen.queryByText(/还没有回应/);

	it("30 秒没有动静才说明已经等了多久；有工具在跑、开始输出后不提", () => {
		vi.useFakeTimers({ now: NOW });
		try {
			patch({
				running: true,
				agentStatus: "ready",
				thread: { id: ID, state: "working" },
				entries: [entry("user", NOW - 10_000)],
				leafEntryId: "e-user",
			});
			render(<WorkingFooter threadId={ID} />);
			expect(hint()).toBeNull();
			act(() => void vi.advanceTimersByTime(35_000));
			expect(hint()).toHaveTextContent("45s");

			patch({
				liveToolOrder: ["c1"],
				liveTools: { c1: { toolCallId: "c1", ended: false } },
			});
			expect(hint()).toBeNull();
			// 后台任务的进度没有结束标记，也不在次序表里：不算在跑的工具
			patch({
				liveTools: {
					c1: { toolCallId: "c1", ended: true },
					bg: { toolCallId: "bg", ended: false },
				},
			});
			expect(hint()).not.toBeNull();

			patch({
				liveMessage: {
					role: "assistant",
					ended: false,
					message: { role: "assistant", content: [] },
				},
			});
			expect(hint()).not.toBeNull();
			patch({
				liveMessage: {
					role: "assistant",
					ended: false,
					message: {
						role: "assistant",
						content: [{ type: "thinking", thinking: "嗯" }],
					},
				},
			});
			expect(hint()).toBeNull();
		} finally {
			vi.useRealTimers();
		}
	});

	it("只看主对话：子 agent 的条目不算；刚压缩完从压缩算起", () => {
		vi.useFakeTimers({ now: NOW });
		try {
			const base = [
				entry("user", NOW - 60_000),
				entry("assistant", NOW - 1000, "sub"),
			];
			patch({
				running: true,
				agentStatus: "ready",
				thread: { id: ID, state: "working" },
				entries: base,
				leafEntryId: "e-user",
			});
			render(<WorkingFooter threadId={ID} />);
			expect(hint()).toHaveTextContent("1m");
			patch({
				entries: [
					...base,
					{
						seq: 3,
						file: "s.jsonl",
						entryId: "cp",
						parentId: "e-user",
						type: "compaction",
						ts: NOW - 2000,
						payload: { type: "compaction" },
					},
				],
				leafEntryId: "cp",
			});
			expect(hint()).toBeNull();
		} finally {
			vi.useRealTimers();
		}
	});
});

describe("agent 退出之后", () => {
	it("没能启动、不会自动重启：不说等待重启，消息写明点「重试」后继续发送", async () => {
		show({ kind: "agent_failed", reason: "x" });
		expect(screen.queryByText(/等待重启/)).toBeNull();
		expect(
			await screen.findByText("2 条消息已保留，点「重试」后按顺序继续发送"),
		).toBeInTheDocument();
	});

	it("还会重启：照旧显示等待重启与继续发送", async () => {
		show(undefined, "idle");
		expect(screen.getByText("agent 已退出，等待重启…")).toBeInTheDocument();
		expect(
			await screen.findByText("2 条消息还没送出，会继续发送"),
		).toBeInTheDocument();
	});

	it("一直没能就绪、还在重试：说启动较慢；就绪或停止（取回消息）之后不再提", () => {
		const status = (status: "starting" | "exited" | "ready") =>
			act(() => {
				getThreadStore(TID).setState((s) => applyAgentStatus(s, status));
			});
		const slow = () => screen.queryByText("启动较慢，仍在重试…");
		show(undefined, "idle");
		status("starting");
		expect(slow()).toBeNull();
		status("exited");
		expect(slow()).toBeInTheDocument();
		status("starting");
		expect(slow()).toBeInTheDocument();
		status("ready");
		expect(slow()).toBeNull();

		status("starting");
		status("exited");
		const waiting = getThreadStore(TID).getState().waiting;
		const wait = (waiting: ThreadViewState["waiting"]) =>
			act(() =>
				getThreadStore(TID)
					.getState()
					.apply([{ type: "agent.waiting", waiting }]),
			);
		wait([]);
		expect(slow()).toBeNull();
		expect(screen.getByText(/发送消息会重新启动它/)).toBeInTheDocument();

		status("exited");
		wait(waiting);
		status("starting");
		expect(slow()).toBeNull(); // 停止之后再发一条：这次还没有失败过
		status("exited");
		show({ kind: "agent_failed", reason: "x" });
		expect(slow()).toBeNull(); // 没能启动、不会再试
	});

	it("新线程还没就绪过：准备中的那一行同样换成启动较慢", () => {
		show(undefined, "provisioning");
		act(() => getThreadStore(TID).setState({ startSlow: true }));
		expect(screen.getByText("启动较慢，仍在重试…")).toBeInTheDocument();
	});

	it("就绪过之后重启用尽：说明发送消息会重新启动", () => {
		show();
		expect(screen.queryByText(/等待重启/)).toBeNull();
		expect(screen.getByText(/发送消息会重新启动它/)).toBeInTheDocument();
	});
});
