import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import * as clipboard from "../../lib/clipboard";
import { realtime } from "../../realtime/socket";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import type { TranscriptItem } from "../../state/transcript";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { Transcript } from "./Transcript";
import { TurnFoldSlotContext } from "./TurnFoldLine";

afterEach(() => {
	vi.restoreAllMocks();
	resetThreadStores();
});

function row(seq: number, message: JsonRecord): TranscriptItem {
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message,
		live: false,
	};
}

const call = (id: string, name: string, args: JsonRecord) => ({
	type: "toolCall",
	id,
	name,
	arguments: args,
});

const result = (details: JsonRecord, isError = false, timestamp = 0) => ({
	role: "toolResult",
	content: [{ type: "text", text: "" }],
	details,
	isError,
	timestamp,
});

/** 一轮：用户消息 → 改文件 + 跑命令（失败）→ 答复。`files` 是 edit 实际改动的文件。 */
function turn(files: string[]) {
	const items: TranscriptItem[] = [
		row(1, {
			role: "user",
			timestamp: 0,
			content: [{ type: "text", text: "修一下" }],
		}),
		row(2, {
			role: "assistant",
			timestamp: 1_000,
			content: [
				{ type: "thinking", thinking: "先改代码" },
				call("c-edit", "edit", {
					input: files.map((f) => `[${f}]\nPUT 1.=1:\n+x`).join("\n"),
				}),
				call("c-bash", "bash", { command: "bun test" }),
			],
		}),
		row(3, {
			role: "assistant",
			timestamp: 300_000,
			completedAt: 360_000,
			duration: 56,
			stopReason: "stop",
			content: [{ type: "text", text: "改好了" }],
		}),
	];
	const toolResults = new Map<string, JsonRecord>([
		[
			"c-edit",
			result({
				perFileResults: files.map((f) => ({ path: f, diff: "+x" })),
			}),
		],
		["c-bash", result({ exitCode: 1 }, true)],
	]);
	return { items, toolResults };
}

function mount(
	files: string[],
	slot?: (p: { summary: { steps: number } }) => ReactNode,
	/** 插在过程与答复之间的行。 */
	between: TranscriptItem[] = [],
	/** `between` 换掉最后的答复 */
	replaceAnswer = false,
) {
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
	const { items, toolResults } = turn(files);
	items.splice(2, replaceAnswer ? 1 : 0, ...between);
	const ctx: TranscriptContextValue = {
		threadId: `T-fold-${files.length}`,
		toolResults,
		liveTools: {},
		subagents: {},
		openSubagent: () => {},
		forkFrom: () => {},
		rewindTo: () => {},
		labelEntry: () => {},
	};
	return render(
		<QueryClientProvider client={client}>
			<TranscriptContext.Provider value={ctx}>
				<TurnFoldSlotContext.Provider value={slot ?? null}>
					<Transcript items={items} />
				</TurnFoldSlotContext.Provider>
			</TranscriptContext.Provider>
		</QueryClientProvider>,
	);
}

const foldButton = () =>
	screen.getByRole("button", { name: /改了/ }) as HTMLButtonElement;

describe("整轮折叠行", () => {
	it("已结束回合收成一行：写明改了哪些文件、时长按真实起止、步数与失败标记；过程卡收起，答复与用户消息照常", () => {
		const { container } = mount(["a.ts", "b.ts"]);
		const line = foldButton();
		expect(line).toHaveAttribute("aria-expanded", "false");
		expect(line.textContent).toContain("改了 a.ts、b.ts");
		expect(line.textContent).toContain("6 分钟 · 2 步");
		expect(line.textContent).toContain("1 步失败");
		expect(container.querySelector('[data-tool-call-id="c-bash"]')).toBeNull();
		expect(screen.getByText("改好了")).toBeInTheDocument();
		expect(screen.getByText("修一下")).toBeInTheDocument();

		fireEvent.click(line);
		expect(foldButton()).toHaveAttribute("aria-expanded", "true");
		expect(
			container.querySelector('[data-tool-call-id="c-bash"]'),
		).not.toBeNull();
	});

	it("顾问阻断收起后折叠行上留标记，点开能看到原文", () => {
		mount(["a.ts"], undefined, [
			{
				kind: "custom_message",
				key: "e2.5",
				seq: 2.5,
				entry: {
					type: "custom_message",
					customType: "advisor",
					details: { notes: [{ note: "先暂停计费", severity: "blocker" }] },
				},
			},
		]);
		expect(foldButton().textContent).toContain("顾问阻断 1 条");
		expect(screen.queryByText("先暂停计费")).toBeNull();
		fireEvent.click(foldButton());
		expect(screen.getByText("先暂停计费")).toBeInTheDocument();
	});

	it("结论之后顾问插话又补了一句：收起时两段都在，补充前的标记点开就地看顾问原话；展开整轮后不重复", () => {
		mount(["a.ts"], undefined, [
			{
				kind: "message",
				key: "e2.4",
				seq: 2.4,
				live: false,
				message: {
					role: "assistant",
					stopReason: "stop",
					content: [{ type: "text", text: "完整的结论" }],
				},
			},
			{
				kind: "custom_message",
				key: "e2.5",
				seq: 2.5,
				entry: {
					type: "custom_message",
					customType: "advisor",
					details: { notes: [{ note: "数字写反了", severity: "concern" }] },
				},
			},
		]);
		expect(screen.getByText("完整的结论")).toBeInTheDocument();
		expect(screen.getByText("改好了")).toBeInTheDocument();
		expect(screen.queryByText("数字写反了")).toBeNull();
		const mark = screen.getByRole("button", { name: "顾问提醒后的补充" });
		fireEvent.click(mark);
		expect(screen.getByText("数字写反了")).toBeInTheDocument();
		fireEvent.click(foldButton());
		expect(screen.queryByTestId("advisor-follow-up")).toBeNull();
		expect(screen.getAllByText("数字写反了")).toHaveLength(1);
	});

	it("文件多时写头两个的名字和总数；文件数归插槽显示时只写名字", () => {
		const files = ["a.ts", "b.ts", "c.ts"];
		const { unmount } = mount(files);
		expect(foldButton().textContent).toContain("改了 a.ts、b.ts 等 3 个文件");
		unmount();
		mount(
			files,
			Object.assign(() => null, { ownsFileCount: true }),
		);
		expect(foldButton().textContent).toContain("改了 a.ts、b.ts 等");
		expect(foldButton().textContent).not.toContain("个文件");
	});

	it("插槽拿到这一轮的汇总，内容挂在折叠行上（不在展开按钮里）", () => {
		mount(["a.ts"], ({ summary }) => (
			<button type="button">回看 {summary.steps}</button>
		));
		const chip = screen.getByRole("button", { name: "回看 2" });
		expect(foldButton().contains(chip)).toBe(false);
	});

	it("回合下方的时间写明是模型用时，不与上方整轮的时长混同", () => {
		mount(["a.ts"]);
		expect(foldButton().textContent).toContain("6 分钟");
		expect(screen.getByText("模型用时 56ms")).toBeInTheDocument();
	});

	it("最新回复下常显「复制 / 重新生成」", () => {
		mount(["a.ts"]);
		expect(screen.getByTestId("latest-copy")).toBeInTheDocument();
		expect(screen.getByTestId("latest-regenerate")).toBeInTheDocument();
	});
});

describe("中断与旧回答", () => {
	it("「复制」带上每段说完的答复，不带途中的说明", () => {
		const copy = vi.spyOn(clipboard, "copyToClipboard").mockResolvedValue(true);
		const say = (seq: number, text: string, stopReason: string) =>
			row(seq, {
				role: "assistant",
				timestamp: 370_000 + seq,
				stopReason,
				content: [{ type: "text", text }],
			});
		mount(
			["a.ts"],
			undefined,
			[
				say(3.1, "接着看测试", "toolUse"),
				say(3.2, "结论", "stop"),
				say(3.3, "更正一处", "stop"),
			],
			true,
		);
		fireEvent.click(screen.getByTestId("latest-copy"));
		expect(copy).toHaveBeenCalledWith("结论\n\n更正一处");
	});

	it("中断的回合有「继续」，点了从停下的地方接着做", () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue(undefined as never);
		mount(
			["a.ts"],
			undefined,
			[
				row(4, {
					role: "assistant",
					timestamp: 370_000,
					stopReason: "aborted",
					content: [{ type: "text", text: "做到一半" }],
				}),
			],
			true,
		);
		fireEvent.click(screen.getByRole("button", { name: "继续" }));
		expect(cmd).toHaveBeenCalledWith("T-fold-1", { type: "resume" });
	});

	it("重新生成过的回答能切回旧的一版", () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
		const entry = (
			seq: number,
			entryId: string,
			parentId: string | undefined,
			role: string,
			text: string,
		) => ({
			seq,
			file: "s.jsonl",
			entryId,
			parentId,
			type: "message",
			payload: { message: { role, content: [{ type: "text", text }] } },
		});
		getThreadStore("T-fold-1").setState({
			leafEntryId: "E3",
			entries: [
				entry(1, "old-q", undefined, "user", "修一下"),
				entry(2, "old-a", "old-q", "assistant", "旧回答"),
				entry(3, "E1", undefined, "user", "修一下"),
				entry(4, "E3", "E1", "assistant", "改好了"),
			],
		});
		mount(["a.ts"]);
		expect(screen.getByTestId("answer-versions")).toHaveTextContent(
			"第 2/2 版",
		);
		expect(screen.getByRole("button", { name: "下一版回答" })).toBeDisabled();
		fireEvent.click(screen.getByRole("button", { name: "上一版回答" }));
		expect(cmd.mock.calls[0]?.[1]).toEqual({
			type: "switch_leaf",
			entryId: "old-a",
		});
	});
});
