/**
 * 收起的输入坞胶囊：Bot 主线（`plain`）不放模型、上下文、成本这些读数，只留草稿标记；普通线程照旧。
 */
import { act, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { DockPill } from "./DockPill";

const TID = "T-pill";

function mount(plain: boolean) {
	getThreadStore(TID).setState({
		state: {
			contextUsage: { tokens: 4200, contextWindow: 10000, percent: 42 },
		} as never,
	});
	return render(
		<DockPill
			threadId={TID}
			bodyRef={createRef()}
			measureRef={createRef()}
			draft
			shown
			onExpand={() => undefined}
			plain={plain}
		/>,
		{ wrapper: queryWrapper() },
	);
}

afterEach(() => resetThreadStores());

describe("DockPill", () => {
	it("plain：只有草稿标记，没有上下文百分比与成本", () => {
		mount(true);
		const readouts = screen.getByTestId("dock-pill-readouts");
		expect(readouts).toHaveTextContent("草稿");
		expect(readouts).not.toHaveTextContent("42%");
		expect(readouts).not.toHaveTextContent("$");
	});

	it("普通线程：读数齐全", () => {
		mount(false);
		const readouts = screen.getByTestId("dock-pill-readouts");
		expect(readouts).toHaveTextContent("42%");
		expect(readouts).toHaveTextContent("$");
	});
});

describe("DockPill 发送前压缩", () => {
	it("收起后仍能看出下一条消息会先压缩", () => {
		mount(false);
		expect(screen.queryByText(/发送前会先压缩/)).toBeNull();
		act(() =>
			getThreadStore(TID).setState({
				state: {
					pendingColdCompaction: { method: "shake", reason: "expired" },
				} as never,
			}),
		);
		expect(screen.getByText("发送前会先压缩：Shake")).toBeInTheDocument();
	});
});
