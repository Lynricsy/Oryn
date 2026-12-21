import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { uiStore } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../transcript/context";
import { Transcript } from "../transcript/Transcript";
import { TurnFoldSlotContext } from "../transcript/TurnFoldLine";
import { runChangesSlot } from "./RunChangesChip";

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

function view(turns: Turn[]) {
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
			<TurnFoldSlotContext.Provider value={runChangesSlot}>
				<Transcript items={turns.flatMap((t) => t.items)} />
			</TurnFoldSlotContext.Provider>
		</TranscriptContext.Provider>
	);
}

function mount(turns: Turn[]) {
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
		<QueryClientProvider client={client}>{view(t)}</QueryClientProvider>
	);
	const r = render(wrap(turns));
	return { ...r, update: (t: Turn[]) => r.rerender(wrap(t)) };
}

const foldButtons = () => screen.getAllByRole("button", { name: /已工作/ });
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

	it("K=1：只写「M 次改动」，不写文件数", () => {
		mount([turn(0, [editA("e1", "+1|x"), editA("e2", "+2|y")])]);
		expect(chips().map((c) => c.textContent)).toEqual(["2 次改动"]);
		expect(foldButtons()[0]?.textContent).not.toContain("个文件");
	});

	it("K≥2：芯片写「K 个文件 · M 次改动」，折叠行不再重复「编辑了 N 个文件」", () => {
		mount([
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
		]);
		expect(chips().map((c) => c.textContent)).toEqual(["3 个文件 · 4 次改动"]);
		const line = foldButtons()[0]?.closest("[data-turn-fold]");
		expect(line?.textContent?.match(/个文件/g)).toHaveLength(1);
		expect(foldButtons()[0]?.textContent).not.toContain("编辑了");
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
