import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Entry, Orb } from "../../api/client";
import { qk } from "../../api/queries";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore } from "../../state/stores";
import type { TranscriptItem } from "../../state/transcript";
import { uiStore } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { Transcript } from "../transcript/Transcript";
import {
	type TurnFoldSlot,
	TurnFoldSlotContext,
} from "../transcript/TurnFoldLine";
import { runChangesDialogSlot, runChangesSlot } from "./RunChangesChip";
import { RunReviewDialog } from "./RunReviewDialog";

afterEach(() => {
	vi.restoreAllMocks();
	uiStore.setState({ runReview: {} });
});

let seq = 0;
function row(message: JsonRecord): TranscriptItem {
	seq++;
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message,
		live: false,
	};
}

const result = (details: JsonRecord, isError = false) => ({
	role: "toolResult",
	content: [{ type: "text", text: "" }],
	details,
	isError,
	timestamp: 0,
});

interface Step {
	id: string;
	name: string;
	args: JsonRecord;
	details: JsonRecord;
	isError?: boolean;
}

interface Turn {
	items: TranscriptItem[];
	results: [string, JsonRecord][];
}

/** 一轮：用户消息 → 一条带全部工具调用的助手消息 → 答复。 */
function turn(at: number, steps: Step[]): Turn {
	const items = [
		row({
			role: "user",
			timestamp: at,
			content: [{ type: "text", text: "改" }],
		}),
		row({
			role: "assistant",
			timestamp: at + 1_000,
			content: steps.map((s) => ({
				type: "toolCall",
				id: s.id,
				name: s.name,
				arguments: s.args,
			})),
		}),
		row({
			role: "assistant",
			timestamp: at + 60_000,
			completedAt: at + 61_000,
			content: [{ type: "text", text: "好了" }],
		}),
	];
	const results = steps.map(
		(s) => [s.id, result(s.details, s.isError)] as [string, JsonRecord],
	);
	return { items, results };
}

const editA = (id: string, diff: string): Step => ({
	id,
	name: "edit",
	args: { path: "a.ts" },
	details: { path: "a.ts", diff },
});

const THREAD = "T-run-changes";

function view(
	turns: Turn[],
	slot: TurnFoldSlot = runChangesSlot,
	panel = true,
) {
	const ctx: TranscriptContextValue = {
		threadId: THREAD,
		toolResults: new Map(turns.flatMap((t) => t.results)),
		liveTools: {},
		subagents: {},
		openSubagent: () => {},
		forkFrom: () => {},
		rewindTo: () => {},
		labelEntry: () => {},
	};
	return (
		<TranscriptContext.Provider value={ctx}>
			<TurnFoldSlotContext.Provider value={slot}>
				<Transcript items={turns.flatMap((t) => t.items)} />
			</TurnFoldSlotContext.Provider>
			<RunReviewDialog threadId={THREAD} panel={panel} />
		</TranscriptContext.Provider>
	);
}

function mount(turns: Turn[], slot?: TurnFoldSlot, panel?: boolean) {
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
	vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
	const client = new QueryClient({
		defaultOptions: {
			queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
		},
	});
	client.setQueryData(qk.agentIdentity, {});
	client.setQueryData(qk.userIdentity, {});
	client.setQueryData(qk.gitIdentity, {});
	const wrap = (t: Turn[]) => (
		<QueryClientProvider client={client}>
			{view(t, slot, panel)}
		</QueryClientProvider>
	);
	const r = render(wrap(turns));
	return { ...r, update: (t: Turn[]) => r.rerender(wrap(t)) };
}

const foldButtons = () =>
	Array.from(
		document.querySelectorAll<HTMLButtonElement>("[data-turn-fold] > button"),
	);
const chips = () =>
	Array.from(
		document.querySelectorAll<HTMLButtonElement>("[data-run-changes]"),
	);

describe("本轮改动芯片", () => {
	it("K=0：没有成功的文件改动时不显示芯片（失败的改动不算）", () => {
		mount([
			turn(0, [
				{
					id: "b1",
					name: "bash",
					args: { command: "ls" },
					details: { exitCode: 0 },
				},
				{ ...editA("e1", "+1|x"), isError: true },
			]),
		]);
		expect(foldButtons()).toHaveLength(1);
		expect(chips()).toHaveLength(0);
	});

	it("部分操作被拒、其余已落地的编辑：芯片计入已落地的改动，折叠行照样标失败", () => {
		mount([
			turn(0, [
				{
					...editA("e1", "-2|v0\n+2|v1"),
					details: {
						path: "a.ts",
						op: "update",
						diff: "-2|v0\n+2|v1",
						rejected: "Operation 2 makes no change",
					},
					isError: true,
				},
			]),
		]);
		expect(chips().map((c) => c.textContent)).toEqual(["1 次改动"]);
		expect(foldButtons()[0]?.textContent).toContain("1 步失败");
	});

	it("没有右栏的对话（协调对话）：点芯片在弹层里打开回看，不切右栏标签", async () => {
		uiStore.setState({ panelTab: "info" });
		mount(
			[turn(0, [editA("e1", "-2|v0\n+2|v1")])],
			runChangesDialogSlot,
			false,
		);
		const [chip] = chips();
		if (!chip) throw new Error("没有芯片");
		fireEvent.click(chip);
		expect(uiStore.getState().runReview[THREAD]?.dialog).toBe(true);
		expect(uiStore.getState().panelTab).toBe("info");
		const dialog = await screen.findByRole("dialog", { name: "回看本轮改动" });
		expect(
			await within(dialog).findByText("不含命令改的文件"),
		).toBeInTheDocument();
		// 弹层里没有能打开文件的地方：不给「打开当前文件」
		expect(
			within(dialog).queryByRole("button", { name: "打开当前文件" }),
		).toBeNull();
		fireEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
		expect(uiStore.getState().runReview[THREAD]).toBeUndefined();
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("右栏没有 Changes 标签（未声明 Git 的 runner orb）：同样开在弹层里", async () => {
		getThreadStore(THREAD).setState({
			orb: {
				id: "orb-runner",
				kind: "runner",
				features: ["fs", "terminal"],
				state: "ready",
				stateChangedAt: 1,
			} as Orb,
		});
		try {
			mount([turn(0, [editA("e1", "-2|v0\n+2|v1")])]);
			fireEvent.click(chips()[0] as HTMLButtonElement);
			expect(uiStore.getState().runReview[THREAD]?.dialog).toBe(true);
			const dialog = await screen.findByRole("dialog", {
				name: "回看本轮改动",
			});
			// 右栏有 Files 标签：弹层里可以打开文件（关掉弹层、在右栏打开）
			const [open] = await within(dialog).findAllByRole("button", {
				name: "打开当前文件",
			});
			fireEvent.click(open as HTMLElement);
			expect(uiStore.getState().runReview[THREAD]).toBeUndefined();
			expect(uiStore.getState().fileSel[THREAD]?.path).toBe("a.ts");
		} finally {
			getThreadStore(THREAD).setState({ orb: undefined });
		}
	});

	it("普通 orb 线程没有 cwd：按 Core 会话的工作目录把绝对路径与相对路径归到同一个文件", () => {
		getThreadStore(THREAD).setState({
			entries: [
				{
					entryId: "S1",
					seq: 1,
					file: "main.jsonl",
					type: "session",
					payload: { type: "session", cwd: "/home/user/workspace/repo" },
				},
			] as unknown as Entry[],
		});
		try {
			mount(
				[
					turn(0, [
						editA("e1", "+1|x"),
						{
							id: "e2",
							name: "edit",
							args: { path: "web/b.ts" },
							details: {
								path: "/home/user/workspace/repo/a.ts",
								move: "/home/user/workspace/repo/a.ts",
								sourcePath: "/home/user/workspace/repo/web/b.ts",
								op: "update",
								diff: "",
							},
						},
					]),
				],
				runChangesDialogSlot,
			);
			// 折叠行与芯片同一口径：只写一个 a.ts
			expect(
				foldButtons()[0]?.querySelector("[data-fold-lead]")?.textContent,
			).toBe("改了 a.ts");
			fireEvent.click(chips()[0] as HTMLButtonElement);
			const run = uiStore.getState().runReview[THREAD]?.run;
			expect(
				run?.files.map((f) => [f.path, f.changes.map((c) => c.from)]),
			).toEqual([["a.ts", [undefined, "web/b.ts"]]]);
		} finally {
			getThreadStore(THREAD).setState({ entries: [] });
		}
	});

	it("有右栏的线程：回看开在右栏 Changes 标签，不弹层", () => {
		mount([turn(0, [editA("e1", "-2|v0\n+2|v1")])]);
		fireEvent.click(chips()[0] as HTMLButtonElement);
		expect(uiStore.getState().runReview[THREAD]?.dialog).toBeUndefined();
		expect(uiStore.getState().panelTab).toBe("changes");
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("K=1：只写「M 次改动」，不写文件数", () => {
		mount([turn(0, [editA("e1", "+1|x"), editA("e2", "+2|y")])]);
		expect(chips().map((c) => c.textContent)).toEqual(["2 次改动"]);
		expect(foldButtons()[0]?.textContent).not.toContain("个文件");
	});

	it("没有改动卡的对话，K≥2：芯片写「K 个文件 · M 次改动」，折叠行只写文件名，不再重复数量", () => {
		mount(
			[
				turn(0, [
					editA("e1", "+1|x"),
					{
						id: "e2",
						name: "edit",
						args: { input: "[a.ts]\nPUT 1.=1:\n+y\n[b.ts]\nPUT 1.=1:\n+z" },
						details: {
							perFileResults: [
								{ path: "a.ts", diff: "+2|y" },
								{ path: "b.ts", diff: "+1|z" },
							],
						},
					},
					{
						id: "w1",
						name: "write",
						args: { path: "new.md", content: "x" },
						details: {},
					},
				]),
			],
			runChangesDialogSlot,
		);
		expect(chips().map((c) => c.textContent)).toEqual(["3 个文件 · 4 次改动"]);
		const line = foldButtons()[0]?.closest("[data-turn-fold]");
		expect(line?.textContent?.match(/个文件/g)).toHaveLength(1);
		expect(foldButtons()[0]?.textContent).toContain("改了 a.ts、b.ts 等");
	});

	it("复查第 N 轮时 agent 在第 N+1 轮又改了同一文件：第 N 轮的回看内容不变", () => {
		const first = turn(0, [editA("e1", "-2|v0\n+2|v1")]);
		const { update } = mount([first]);
		const [chip] = chips();
		if (!chip) throw new Error("没有芯片");
		fireEvent.click(chip);
		const opened = uiStore.getState().runReview[THREAD];
		expect(opened?.run.files[0]?.changes.map((c) => c.diff)).toEqual([
			"-2|v0\n+2|v1",
		]);
		expect(uiStore.getState().panelTab).toBe("changes");

		update([first, turn(600_000, [editA("e2", "-2|v1\n+2|v2")])]);
		expect(chips()).toHaveLength(2);
		const after = uiStore.getState().runReview[THREAD];
		expect(after?.key).toBe(opened?.key);
		expect(after?.run.files[0]?.changes.map((c) => [c.callId, c.diff])).toEqual(
			[["e1", "-2|v0\n+2|v1"]],
		);

		// 点开第 N+1 轮：只含这一轮的那次改动
		fireEvent.click(chips()[1] as HTMLButtonElement);
		expect(
			uiStore
				.getState()
				.runReview[THREAD]?.run.files[0]?.changes.map((c) => c.callId),
		).toEqual(["e2"]);
	});
});
