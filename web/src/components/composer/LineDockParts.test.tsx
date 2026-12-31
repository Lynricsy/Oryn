/** 手机输入坞收着时：折起的一行说最要紧的事，一行输入框里只留模型标与上下文。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { FoldedLead, LineReadout } from "./LineDockParts";

const TID = "T-line";
afterEach(() => resetThreadStores());

it("一行输入框：读得出模型与上下文，看得出发送前会先压缩，点它展开", () => {
	getThreadStore(TID).setState({
		state: {
			contextUsage: { tokens: 4200, contextWindow: 10000, percent: 42 },
			compactionBoundaries: { speculationPercent: 0, thresholdPercent: 90 },
			pendingColdCompaction: { method: "shake", reason: "expired" },
		} as never,
	});
	const onOpen = vi.fn();
	render(<LineReadout threadId={TID} drafting={false} onOpen={onOpen} />, {
		wrapper: queryWrapper(),
	});
	const button = screen.getByRole("button", { name: "展开输入框" });
	expect(button).toHaveAccessibleDescription(
		/42%.*0% 开始准备摘要.*90% 自动压缩.*发送前会先压缩：Shake/,
	);
	fireEvent.click(button);
	expect(onOpen).toHaveBeenCalledOnce();
});

it("折起的一行：没有事时不占地方，只在跑时是一句状态，有提示时点它铺开", () => {
	const body = document.createElement("div");
	body.innerHTML = "<div data-composer></div><div role='alert'>出错</div>";
	const note = body.lastElementChild as HTMLElement;
	let height = 0;
	Object.defineProperty(note, "scrollHeight", { get: () => height });
	const onUnfold = vi.fn();
	const lead = () => (
		<FoldedLead
			threadId={TID}
			bodyRef={{ current: body }}
			onUnfold={onUnfold}
		/>
	);
	const first = render(lead(), { wrapper: queryWrapper() });
	expect(screen.queryByTestId("dock-lead")).toBeNull();
	act(() =>
		getThreadStore(TID)
			.getState()
			.apply([{ type: "frame", frame: { type: "agent_start" } }]),
	);
	expect(screen.getByTestId("dock-lead")).toHaveTextContent("运行中");
	expect(screen.queryByRole("button")).toBeNull();
	first.unmount();

	height = 40;
	render(lead(), { wrapper: queryWrapper() });
	fireEvent.click(screen.getByRole("button", { name: /1 条提示/ }));
	expect(onUnfold).toHaveBeenCalledOnce();
});
