import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { collectRunChanges } from "../../lib/run-changes";
import { uiStore } from "../../state/ui";
import { type ToolCallInput, toolFacts } from "../../tool-render/facts";
import RunReview from "./RunReview";

afterEach(() => vi.restoreAllMocks());

const ok = (details: Record<string, unknown>) => ({
	content: [{ type: "text" as const, text: "ok" }],
	details,
});

function review(calls: [string, ToolCallInput][]) {
	return {
		key: "turn-1",
		cwd: "/repo",
		run: collectRunChanges(
			calls.map(([id]) => ({ id })),
			calls.map(([, c]) => toolFacts(c)),
			"/repo",
		),
	};
}

describe("RunReview", () => {
	it("新建文件的 write 没有 diff：写明没有 diff 记录，「打开当前文件」按工作目录补全路径打开", () => {
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
		const openFile = vi.spyOn(uiStore.getState(), "openFile");
		render(
			<RunReview
				threadId="T1"
				review={review([
					[
						"w1",
						{
							name: "write",
							args: { path: "docs/NOTES.md", content: "# x\n" },
							result: ok({}),
						},
					],
				])}
				onClose={() => {}}
				headerExtra={<span>完整对比</span>}
			/>,
		);
		expect(
			screen.getByText("只含已记录的编辑；bash 等命令改动的文件不在其中"),
		).toBeInTheDocument();
		expect(screen.getByText("完整对比")).toBeInTheDocument();
		expect(screen.getByText("新建文件，没有 diff 记录")).toBeInTheDocument();
		const [, inCallout] = screen.getAllByRole("button", {
			name: "打开当前文件",
		});
		fireEvent.click(inCallout as HTMLElement);
		expect(openFile).toHaveBeenCalledWith("T1", "/repo/docs/NOTES.md");
	});

	it("同一文件的逐次改动按顺序各有一段 diff", () => {
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
		render(
			<RunReview
				threadId="T1"
				review={review([
					[
						"c1",
						{
							name: "edit",
							args: { path: "a.ts" },
							result: ok({
								path: "a.ts",
								diff: "-2|v0\n+2|v1",
								firstChangedLine: 2,
							}),
						},
					],
					[
						"c2",
						{
							name: "edit",
							args: { path: "a.ts" },
							result: ok({
								path: "a.ts",
								diff: "-2|v1\n+2|v2",
								firstChangedLine: 2,
							}),
						},
					],
				])}
				onClose={() => {}}
			/>,
		);
		const sections = Array.from(
			document.querySelectorAll("[data-run-change]"),
		).map((el) => el.getAttribute("data-run-change"));
		expect(sections).toEqual(["c1", "c2"]);
		expect(screen.getByText("第 1 次 · edit")).toBeInTheDocument();
		expect(screen.getByText("第 2 次 · edit")).toBeInTheDocument();
	});
});
