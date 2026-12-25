import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { Transcript } from "./Transcript";
import { TurnFoldSlotContext } from "./TurnFoldLine";

afterEach(() => vi.restoreAllMocks());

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
	items.splice(2, 0, ...between);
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
	screen.getByRole("button", { name: /已工作/ }) as HTMLButtonElement;

describe("整轮折叠行", () => {
	it("已结束回合收成一行：时长按真实起止、步数、文件数与失败标记；过程卡收起，答复与用户消息照常", () => {
		const { container } = mount(["a.ts", "b.ts"]);
		const line = foldButton();
		expect(line).toHaveAttribute("aria-expanded", "false");
		expect(line.textContent).toContain(
			"已工作 6 分钟 · 2 步 · 编辑了 2 个文件",
		);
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

	it("只改了一个文件时不写文件数", () => {
		mount(["a.ts"]);
		expect(foldButton().textContent).not.toContain("编辑了");
	});

	it("插槽拿到这一轮的汇总，内容挂在折叠行上（不在展开按钮里）", () => {
		mount(["a.ts"], ({ summary }) => (
			<button type="button">回看 {summary.steps}</button>
		));
		const chip = screen.getByRole("button", { name: "回看 2" });
		expect(foldButton().contains(chip)).toBe(false);
	});

	it("回合下方的时间写明是模型用时，不与上方的「已工作」混同", () => {
		mount(["a.ts"]);
		expect(foldButton().textContent).toContain("已工作");
		expect(screen.getByText("模型用时 56ms")).toBeInTheDocument();
	});

	it("最新回复下常显「复制 / 重新生成」", () => {
		mount(["a.ts"]);
		expect(screen.getByTestId("latest-copy")).toBeInTheDocument();
		expect(screen.getByTestId("latest-regenerate")).toBeInTheDocument();
	});
});
