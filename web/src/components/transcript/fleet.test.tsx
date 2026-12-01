import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Markdown } from "../markdown/Markdown";
import {
	type Fleet,
	FleetContext,
	type FleetItem,
	type FleetRun,
	resolveRun,
	useFleetMentions,
} from "./fleet";

/** Core 重启后复用了 `bg_1`：第一次 100ms 启动已完成，第二次 500ms 启动还在跑。 */
const OLD: FleetRun = { status: "done", key: "bg_1", startedAt: 100 };
const NEW: FleetRun = { status: "running", key: "bg_1#2", startedAt: 500 };
const REUSED: FleetItem = { kind: "job", runs: [OLD, NEW] };

function Reply({ text, at }: { text: string; at?: number }) {
	const mentions = useFleetMentions(text, false, at);
	return <Markdown text={text} mentions={mentions} />;
}

function renderReply(item: FleetItem, at: number | undefined) {
	const open = vi.fn();
	const fleet: Fleet = { items: new Map([["bg_1", item]]), open };
	render(
		<FleetContext.Provider value={fleet}>
			<Reply text="bg_1 跑完了" at={at} />
		</FleetContext.Provider>,
	);
	return open;
}

describe("任务提及按回复时间定到那次运行", () => {
	it("复用的 id：旧回复指向旧运行，新回复指向新运行，点开带各自的 key", () => {
		const open = renderReply(REUSED, 200);
		const chip = screen.getByTestId("fleet-chip");
		expect(chip.dataset.status).toBe("done");
		fireEvent.click(chip);
		expect(open).toHaveBeenCalledWith("bg_1", "job", OLD);
	});

	it("新运行启动之后的回复指向新运行", () => {
		const open = renderReply(REUSED, 600);
		fireEvent.click(screen.getByTestId("fleet-chip"));
		expect(open.mock.calls[0]?.[2]?.key).toBe("bg_1#2");
	});

	it("定不下来时保留纯文本：回复早于所有运行、回复时间未知、某次运行缺启动时刻", () => {
		expect(resolveRun(REUSED, 50)).toBeUndefined();
		expect(resolveRun(REUSED, undefined)).toBeUndefined();
		expect(
			resolveRun(
				{
					kind: "job",
					runs: [{ status: "done", key: "bg_1" }, NEW],
				},
				600,
			),
		).toBeUndefined();
		renderReply(REUSED, undefined);
		expect(screen.queryByTestId("fleet-chip")).toBeNull();
		expect(screen.getByText("bg_1 跑完了")).toBeTruthy();
	});

	it("同名子 agent 有多行（不同主会话的存档）时不当提及；只有一次运行时直接用它", () => {
		const agent: FleetItem = {
			kind: "agent",
			runs: [
				{ status: "ended", file: "a/Reviewer.jsonl" },
				{ status: "running" },
			],
		};
		expect(resolveRun(agent, 600)).toBeUndefined();
		expect(resolveRun({ kind: "job", runs: [OLD] }, 50)).toBe(OLD);
	});
});
