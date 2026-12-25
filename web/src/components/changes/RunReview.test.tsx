import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import { collectRunChanges } from "../../lib/run-changes";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { type ToolCallInput, toolFacts } from "../../tool-render/facts";
import { ContextMenuHost } from "../ui/ContextMenu";
import { changesRootKey } from "./git";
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
	it("新建文件的 write 没有 diff：按写入的全文显示新增内容，「打开当前文件」按工作目录补全路径打开", () => {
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
							args: { path: "docs/NOTES.md", content: "# x\n第二行\n" },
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
		// jsdom 里虚拟列表不出行（内容见 run-changes 的 newFileDiff 用例），这里认说明没了、diff 区在
		expect(screen.queryByText("新建文件，没有 diff 记录")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "打开当前文件" }));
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

	it("移动文件（Core 形状）：记在目标路径上，写明从原路径移动", () => {
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
		render(
			<RunReview
				threadId="T1"
				review={review([
					[
						"m1",
						{
							name: "edit",
							args: { path: "src/a.ts" },
							result: ok({
								path: "/repo/src/b.ts",
								move: "/repo/src/b.ts",
								sourcePath: "/repo/src/a.ts",
								op: "update",
								diff: "",
							}),
						},
					],
				])}
				onClose={() => {}}
			/>,
		);
		expect(screen.getByText("从 src/a.ts 移动")).toBeInTheDocument();
		expect(screen.queryByText("从 src/b.ts 移动")).toBeNull();
	});
});

describe("RunReview 精确引用", () => {
	const THREAD = "T-quote";
	let off: () => void = () => {};
	afterEach(() => {
		off();
		act(() => closeContextMenu());
		resetComposerDrafts();
		localStorage.clear();
		indexStore.setState((s) => {
			const { [THREAD]: _, ...rest } = s.threads;
			return { threads: rest };
		});
	});

	/** 渲染一次改动的回看，右键第 `row` 行点「请改这里」，返回插进输入框的文本。 */
	async function quoteRow(path: string, diff: string, row: number) {
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
		off = installContextMenu();
		render(
			<>
				<ContextMenuHost />
				<RunReview
					threadId={THREAD}
					review={review([
						[
							"c1",
							{ name: "edit", args: { path }, result: ok({ path, diff }) },
						],
					])}
					onClose={() => {}}
				/>
			</>,
		);
		const rows = await screen.findByTestId("diff-rows");
		const el = await vi.waitFor(() => {
			const r = rows.querySelector(`[data-row="${row}"]`);
			if (!r) throw new Error("行还没渲染");
			return r;
		});
		act(() => {
			fireEvent.contextMenu(el, { clientX: 5, clientY: 5 });
		});
		fireEvent.click(
			within(screen.getByTestId("context-menu")).getByRole("menuitem", {
				name: "请改这里",
			}),
		);
		return getComposerDraft(THREAD).insert?.text;
	}

	it("关联仓库里的文件：仓库写挂载名、路径写仓库内路径；没有 @@ 头的新增行两侧位置都对", async () => {
		indexStore.setState((s) => ({
			threads: {
				...s.threads,
				[THREAD]: {
					id: THREAD,
					linkedRepos: [
						{
							projectId: "P-core",
							projectName: "oryn-core",
							mountName: "oryn-core",
							state: "ready",
						},
					],
				} as (typeof s.threads)[string],
			},
		}));
		const text = await quoteRow(
			"/home/user/workspace/linked/oryn-core/src/x.ts",
			"-2|v0\n+2|v1",
			1,
		);
		expect(text).toBe(
			[
				"请修改这里：`src/x.ts` 新 2（仓库：oryn-core）",
				"```diff",
				"@@ -2,0 +2,1 @@",
				"+v1",
				"```",
			].join("\n"),
		);
	});

	it("改动面板选定的目录下的文件：仓库写「目录 <root>」", async () => {
		localStorage.setItem(changesRootKey(THREAD), "/repo/proj");
		const text = await quoteRow("proj/src/a.ts", "-2|v0\n+2|v1", 0);
		expect(text?.split("\n")[0]).toBe(
			"请修改这里：`src/a.ts` 旧 2（仓库：目录 /repo/proj）",
		);
		expect(text).toContain("@@ -2,1 +1,0 @@");
	});
});
