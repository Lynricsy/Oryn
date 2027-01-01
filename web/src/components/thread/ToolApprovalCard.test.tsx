import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { mockApprovals } from "../../mock/approvals";
import type { ExtensionUiRequest } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import { getThreadStore } from "../../state/stores";
import { SETTLE_MS } from "../ui/twice";
import { OutsideContext } from "./ApprovalFooter";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

let now = 0;
const settle = () => {
	// 也够两下之间要隔的半秒
	now += SETTLE_MS + 100;
};
const click = (name: string) =>
	fireEvent.click(screen.getByRole("button", { name }));
/** 按钮眼下写着的字：点第二下才出来的那份叠在同一处，不算 */
const words = (b: Element) => {
	const copy = b.cloneNode(true) as Element;
	for (const el of copy.querySelectorAll('[aria-hidden="true"]')) el.remove();
	return copy.textContent;
};
/** 能按的动作；「无法判断」的说明也是按钮，不算 */
const names = () =>
	screen
		.getAllByRole("button")
		.filter((b) => !b.hasAttribute("aria-expanded"))
		.map(words);
const frame = (text: string, id = "a1") => {
	const [a] = mockApprovals(text);
	return {
		type: "extension_ui_request",
		id,
		method: "select",
		title: a?.title,
		options: a?.options,
		approval: true,
	} as ExtensionUiRequest;
};
const mount = (req: ExtensionUiRequest) =>
	render(<UiRequestCard threadId="T-tool" req={req} queued={0} />, {
		wrapper: ({ children }) => (
			<QueryClientProvider client={new QueryClient()}>
				{children}
			</QueryClientProvider>
		),
	});
const sent = () => vi.mocked(sendAskAnswer).mock.calls;
const reply = (value: string, id = "a1") => ({
	type: "extension_ui_response",
	id,
	value,
});

describe("工具审批卡", () => {
	beforeEach(() => {
		vi.mocked(sendAskAnswer).mockClear();
		now = 1000;
		vi.spyOn(performance, "now").mockImplementation(() => now);
	});
	afterEach(() => vi.restoreAllMocks());

	it("普通命令标「无法判断」，点一次运行；刚弹出和刚换成下一件时的点击不算", () => {
		const { rerender } = mount(frame("审批"));
		expect(screen.getByRole("heading")).toHaveTextContent(
			"agent 想运行一条命令",
		);
		expect(screen.getByText("无法判断")).toBeVisible();
		expect(screen.getByText("bun run test realtime")).toBeVisible();
		click("运行");
		expect(sent()).toEqual([]);
		settle();
		rerender(
			<UiRequestCard threadId="T-tool" req={frame("审批", "a2")} queued={0} />,
		);
		click("运行");
		click("拒绝");
		expect(sent()).toEqual([]);
		settle();
		click("运行");
		expect(sent()).toEqual([["T-tool", reply("Approve", "a2")]]);
	});

	it("高风险：第一下只变字，焦点留在它上面；隔够时间的第二下才批准", () => {
		mount(frame("审批 高风险"));
		expect(screen.getByText("高风险")).toBeVisible();
		expect(
			screen.getByText("命中危险命令规则，运行后可能无法恢复。"),
		).toBeVisible();
		settle();
		click("运行");
		expect(names()).toEqual(["拒绝", "说明原因", "再点一次，运行"]);
		expect(
			screen.getByRole("button", { name: "再点一次，运行" }),
		).toHaveFocus();
		click("再点一次，运行");
		expect(sent()).toEqual([]);
		settle();
		click("再点一次，运行");
		expect(sent()).toEqual([["T-tool", reply("Approve")]]);
	});

	it("本会话都允许：先写明范围，再点一次", () => {
		mount(frame("审批"));
		settle();
		click("本会话都允许");
		expect(sent()).toEqual([]);
		expect(screen.getByText("本会话里 bash 都不再问。")).toBeVisible();
		expect(
			screen.getByRole("button", { name: "再点一次，本会话都允许" }),
		).toHaveAccessibleDescription("本会话里 bash 都不再问。");
		settle();
		click("再点一次，本会话都允许");
		expect(sent()).toEqual([
			["T-tool", reply("Approve bash for this session")],
		]);
	});

	it("说明原因：回车只会拒绝，说明随拒绝一起交；空着或正在用输入法时不交", () => {
		mount(frame("审批"));
		settle();
		click("说明原因");
		const field = screen.getByRole("textbox", { name: "说明原因" });
		expect(field).toHaveFocus();
		fireEvent.keyDown(field, { key: "Enter" });
		fireEvent.change(field, { target: { value: "只跑这一个文件" } });
		fireEvent.keyDown(field, { key: "Enter", isComposing: true });
		// 刚换到这一步（或从别的件切回来）按的不算
		fireEvent.keyDown(field, { key: "Enter" });
		click("拒绝并说明");
		expect(sent()).toEqual([]);
		settle();
		fireEvent.keyDown(field, { key: "Enter" });
		expect(sent()).toEqual([
			["T-tool", reply("Deny"), { note: { text: "只跑这一个文件" } }],
		]);
	});

	it("长脚本先看全文才出现「运行」", () => {
		mount(frame("审批 脚本"));
		expect(screen.getByText(/还有 \d+ 行没显示/)).toBeVisible();
		expect(names()).toEqual(["拒绝", "说明原因", "看全文"]);
		act(() => click("看全文"));
		// 一行里有几个标签，按整条命令核对
		expect(
			screen.getByText(
				(_, el) =>
					el?.hasAttribute("data-command") === true &&
					/git status --short/.test(el.textContent ?? ""),
			),
		).toBeVisible();
		expect(names()).toContain("运行");
	});

	it("长改动、长参数和长脚本一样，看过全文才能允许；换出来的按钮重新防误触", () => {
		const req = {
			...frame("审批 MCP"),
			title: `Allow tool: mcp__a_b\nArguments:\n${Array.from({ length: 40 }, (_, i) => `line ${i}`).join("\n")}`,
		} as ExtensionUiRequest;
		mount(req);
		settle();
		expect(screen.queryByText(/line 39/)).toBeNull();
		expect(names()).toEqual(["拒绝", "说明原因", "看全文"]);
		act(() => click("看全文"));
		expect(screen.getByText(/line 39/)).toBeVisible();
		click("允许");
		expect(sent()).toEqual([]);
		settle();
		click("允许");
		expect(sent()).toEqual([["T-tool", reply("Approve")]]);
	});

	it("「允许」只批这一次；记住的选项写明管什么、管多久，再确认一次", () => {
		mount({
			...frame("审批"),
			title: "Allow tool: read\nTarget: src",
			options: ["Approve", "Always Approve", "Approve Once", "Deny"],
		} as ExtensionUiRequest);
		settle();
		click("更多");
		click("以后都允许");
		expect(sent()).toEqual([]);
		expect(
			screen.getByText("以后所有对话里，对同一个对象的同类操作都不再问。"),
		).toBeVisible();
		click("允许");
		expect(sent()).toEqual([["T-tool", reply("Approve Once")]]);
	});

	it("只有文件名、看不到改动内容的编辑不能批准；短字符多行的嵌套改动也要看全文", () => {
		const { unmount } = mount({
			...frame("审批 改文件"),
			title: "Allow tool: edit\nFile: a.ts",
		} as ExtensionUiRequest);
		expect(names()).toEqual(["拒绝", "说明原因"]);
		unmount();
		getThreadStore("T-tool")
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "tool_execution_start",
						toolCallId: "t1",
						toolName: "edit",
						args: {
							path: "a.ts",
							edits: [{ op: "create", diff: "+x\n".repeat(20) }],
						},
					},
				},
			]);
		render(
			<QueryClientProvider client={new QueryClient()}>
				<UiRequestCard
					threadId="T-tool"
					req={
						{
							...frame("审批 改文件"),
							title: "Allow tool: edit\nFile: a.ts",
							toolCallId: "t1",
						} as ExtensionUiRequest
					}
					queued={0}
				/>
			</QueryClientProvider>,
		);
		expect(names()).toEqual(["拒绝", "说明原因", "看全文"]);
		const read = screen.getByRole("button", { name: "看全文" });
		read.focus();
		fireEvent.click(read);
		expect(names()).toContain("允许");
		// 再按一次回车不会变成批准
		expect(screen.getByRole("button", { name: "拒绝" })).toHaveFocus();
	});

	it("对话以外的高风险只批这一次：不给「本会话都允许」；普通命令照给", () => {
		const options = ["Approve", "Approve bash for this session", "Deny"];
		const outside = (text: string) =>
			render(
				<QueryClientProvider client={new QueryClient()}>
					<OutsideContext value="/t/T-tool">
						<UiRequestCard
							threadId="T-tool"
							req={{ ...frame(text), options } as ExtensionUiRequest}
							queued={0}
						/>
					</OutsideContext>
				</QueryClientProvider>,
			);
		const { unmount } = outside("审批 高风险");
		expect(names()).toEqual(["拒绝", "说明原因", "运行"]);
		unmount();
		outside("审批");
		expect(names()).toEqual(["拒绝", "说明原因", "本会话都允许", "运行"]);
	});

	it("点「无法判断」写明判断不了什么", () => {
		mount(frame("审批"));
		click("无法判断");
		expect(screen.getByRole("tooltip")).toHaveTextContent(
			"看不出这条命令有没有风险",
		);
	});

	it("看不全的只能拒绝", () => {
		mount(frame("审批 看不全"));
		expect(names()).toEqual(["拒绝", "说明原因"]);
		expect(screen.getByText("内容不完整，只能拒绝。")).toBeVisible();
	});
});
