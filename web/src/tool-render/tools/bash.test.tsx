/**
 * bash 卡片：读数（T08：非零退出码与测试计数并列）与输出段的命令透镜（T11：结构化 / 原文切换、
 * 截断说明、路径跳行、失败片段引用到输入框、认不出时显示原文）。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it } from "vitest";
import type { Orb } from "../../api/client";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../../components/transcript/context";
import { getComposerDraft } from "../../state/composer-drafts";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import vitestOutput from "../lens/fixtures/vitest.txt?raw";
import { ToolView } from "../ToolView";
import type { ToolResultLike } from "../types";

const T = "t-bash-lens";

function result(
	text: string,
	details: Record<string, unknown>,
): ToolResultLike {
	return { content: [{ type: "text", text }], details };
}

const CTX: TranscriptContextValue = {
	threadId: T,
	toolResults: new Map(),
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
};

function inThread(node: ReactNode): ReactNode {
	return (
		<TranscriptContext.Provider value={CTX}>{node}</TranscriptContext.Provider>
	);
}

describe("bash 读数（T08）", () => {
	it("退出码非零时仍解析测试计数：退出码、失败数、通过数同时显示", () => {
		const { container } = render(
			<ToolView
				name="bash"
				args={{ command: "bun run test" }}
				result={result(
					" Test Files  1 failed | 3 passed (4)\n      Tests  1 failed | 5 passed (6)\n",
					{ exitCode: 1, wallTimeMs: 2300 },
				)}
			/>,
		);
		const meta = container.querySelector(".tv-meta");
		expect(meta?.querySelector(".tv-meta-err")).toHaveTextContent("exit 1");
		expect(meta).toHaveTextContent("1 failed");
		expect(meta?.querySelector(".tv-meta-ok")).toHaveTextContent("5 passed");
	});

	it("截断后看不到汇总行：不拿可见部分数出来的数充当读数", () => {
		const { container } = render(
			<ToolView
				name="bash"
				args={{ command: "go test -v ./..." }}
				result={result(
					"--- PASS: TestA (0.00s)\n--- PASS: TestB (0.00s)\n\n[Showing lines 1-2 of 900. Use :3- to continue]",
					{ exitCode: 0 },
				)}
			/>,
		);
		expect(container.querySelector(".tv-meta")).not.toHaveTextContent("passed");
	});
});

describe("bash 输出段的命令透镜（T11）", () => {
	beforeEach(() => {
		act(() => {
			getThreadStore(T)
				.getState()
				.patchLocal({
					orb: { id: "orb-lens", state: "ready", stateChangedAt: 1 } as Orb,
				});
		});
	});

	it("默认结构化：失败用例、位置跳行、引用到输入框；可切回原文", () => {
		const { container } = render(
			inThread(
				<ToolView
					name="bash"
					args={{ command: "npx vitest run" }}
					defaultOpen
					result={result(vitestOutput, { exitCode: 1 })}
				/>,
			),
		);
		expect(screen.getByText("Vitest")).toBeInTheDocument();
		expect(
			screen.getByText("src/price.test.ts > price > adds tax"),
		).toBeInTheDocument();
		expect(screen.getByText("有失败")).toBeInTheDocument();

		// 相对路径按 vitest RUN 行的根目录解析，打开文件面板并跳到该行
		fireEvent.click(
			screen.getByRole("button", { name: "src/price.test.ts:6:22" }),
		);
		expect(uiStore.getState().fileSel[T]).toMatchObject({
			path: "/home/dev/shop/web/src/price.test.ts",
			line: 6,
		});

		// 引用只填进输入框，不发送
		fireEvent.click(screen.getByRole("button", { name: "引用到输入框" }));
		const inserted = getComposerDraft(T).insert?.text ?? "";
		expect(inserted).toContain("src/price.test.ts > price > adds tax");
		expect(inserted).toContain("expected 110.00000000000001 to be 110");
		expect(inserted).toMatch(/^```$/m);

		fireEvent.click(screen.getByRole("button", { name: "原文" }));
		expect(screen.queryByText("有失败")).toBeNull();
		expect(container.querySelector(".tv-lens pre")).toHaveTextContent(
			"RUN v5.1.0 /home/dev/shop/web",
		);
	});

	it("截断时写明只解析了哪一段，且不给「全部通过」", () => {
		render(
			<ToolView
				name="bash"
				args={{ command: "go test ./..." }}
				defaultOpen
				result={result(
					"ok  \texample.com/shop/str\t0.002s\n\n[Showing lines 41-41 of 41. Read local://3.log for full output]",
					{ exitCode: 0 },
				)}
			/>,
		);
		expect(
			screen.getByText("输出被截断：只解析了第 41–41 行（共 41 行）"),
		).toBeInTheDocument();
		expect(screen.queryByText("全部通过")).toBeNull();
		expect(screen.getByText("没有看到汇总行，结果不完整")).toBeInTheDocument();
	});

	it("认不出的输出显示原文，没有视图切换", () => {
		const { container } = render(
			<ToolView
				name="bash"
				args={{ command: "ls -la" }}
				defaultOpen
				result={result("total 8\n-rw-r--r-- 1 dev dev 12 notes.md", {
					exitCode: 0,
				})}
			/>,
		);
		expect(screen.getByText(/notes\.md/)).toBeInTheDocument();
		expect(container.querySelector(".tv-lens")).toBeNull();
		expect(screen.queryByRole("button", { name: "结构化" })).toBeNull();
	});

	it("只读或不在线程里：位置只显示、不可点，也没有引用按钮", () => {
		render(
			<ToolView
				name="bash"
				args={{ command: "npx vitest run" }}
				defaultOpen
				result={result(vitestOutput, { exitCode: 1 })}
			/>,
		);
		expect(screen.getByText("src/price.test.ts:6:22").tagName).toBe("SPAN");
		expect(screen.queryByRole("button", { name: "引用到输入框" })).toBeNull();
	});
});
