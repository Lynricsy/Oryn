/**
 * 多问题 ask 的分步填写（T21）：前进后退、汇总页修改后回到汇总、数字键的作用范围（文本框、组字、别的卡、快答浮层）、
 * 重新挂载后接着填。提交载荷与旧界面的对照在 `AskBody.payload.test.tsx`。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import type { AskQuestion, ExtensionUiRequestOf } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import { QuickAnswerOverlay } from "../attention/QuickAnswerOverlay";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

const QUESTIONS: AskQuestion[] = [
	{
		id: "db",
		question: "用哪个数据库？",
		options: [{ label: "SQLite" }, { label: "Postgres" }],
	},
	{
		id: "os",
		question: "发布到哪些平台？",
		options: [{ label: "Linux" }, { label: "macOS" }],
		multi: true,
	},
	{ id: "name", question: "叫什么名字？", options: [{ label: "随便" }] },
];

let seq = 0;
let reqId = "";
beforeEach(() => {
	vi.mocked(sendAskAnswer).mockClear();
	reqId = `ask-${seq++}`;
});
afterEach(() => vi.unstubAllGlobals());

const request = (id = reqId): ExtensionUiRequestOf<"ask"> => ({
	type: "extension_ui_request",
	id,
	method: "ask",
	questions: QUESTIONS,
});
const mount = () =>
	render(<UiRequestCard threadId="T-steps" req={request()} queued={0} />);
const click = (name: string | RegExp) =>
	fireEvent.click(screen.getByRole("button", { name }));
const steps = () => screen.getByTestId("ask-steps");
const radio = (name: string) => screen.getByRole("radio", { name });
const box = (name: string) => screen.getByRole("checkbox", { name });
const custom = () => screen.getByPlaceholderText("其他回答…");
const digit = (el: Element, n: number, init = {}) =>
	fireEvent.keyDown(el, { key: String(n), code: `Digit${n}`, ...init });

/** 答完三题停在汇总页 */
function fill() {
	fireEvent.click(radio("SQLite"));
	click("下一步");
	fireEvent.click(box("Linux"));
	click("下一步");
	fireEvent.change(custom(), { target: { value: "猫头鹰" } });
	click("检查回答");
}

const titleOf = (text: string) =>
	screen.getByText(text).closest("[data-ask-title]");

describe("多问题 ask 分步填写", () => {
	it("一步一题，前进后退保留已填内容，焦点落在新一步的题干，进度跟着走", () => {
		mount();
		// 出现时不抢焦点
		expect(document.body).toHaveFocus();
		expect(steps()).toHaveTextContent("1/3");
		expect(screen.queryByText("发布到哪些平台？")).toBeNull();
		expect(screen.queryByRole("button", { name: "上一步" })).toBeNull();
		fireEvent.click(radio("Postgres"));
		click("下一步");
		expect(titleOf("发布到哪些平台？")).toHaveFocus();
		expect(screen.getByRole("progressbar")).toHaveAttribute(
			"aria-valuenow",
			"2",
		);
		fireEvent.change(custom(), { target: { value: "BSD" } });
		click("上一步");
		expect(titleOf("用哪个数据库？")).toHaveFocus();
		expect(radio("Postgres")).toBeChecked();
		click("下一步");
		expect(custom()).toHaveValue("BSD");
		expect(sendAskAnswer).not.toHaveBeenCalled();
	});

	it("汇总页点一项回去改，改完回到汇总并聚焦那一项，最后只提交一次", () => {
		mount();
		fill();
		expect(screen.getByText("检查你的回答")).toHaveFocus();
		click(/用哪个数据库/);
		fireEvent.click(radio("Postgres"));
		click("回到汇总");
		const item = screen.getByRole("button", { name: /用哪个数据库/ });
		expect(item).toHaveTextContent("Postgres");
		expect(item).toHaveFocus();
		expect(sendAskAnswer).not.toHaveBeenCalled();
		click("提交");
		expect(vi.mocked(sendAskAnswer).mock.calls).toEqual([
			[
				"T-steps",
				{
					type: "extension_ui_response",
					id: reqId,
					answers: [
						{ id: "db", selectedOptions: ["Postgres"] },
						{ id: "os", selectedOptions: ["Linux"] },
						{ id: "name", selectedOptions: [], customInput: "猫头鹰" },
					],
				},
			],
		]);
	});

	it("跳过的题在汇总页标出，补答之前不能提交", () => {
		mount();
		click("下一步");
		fireEvent.click(box("macOS"));
		click("下一步");
		fireEvent.click(radio("随便"));
		click("检查回答");
		expect(screen.getByRole("button", { name: "提交" })).toBeDisabled();
		const item = screen.getByRole("button", { name: /用哪个数据库/ });
		expect(item).toHaveTextContent("还没回答");
		fireEvent.click(item);
		fireEvent.click(radio("SQLite"));
		click("回到汇总");
		expect(screen.getByRole("button", { name: "提交" })).toBeEnabled();
	});

	it("卡片卸载后重新挂载接着填；换了请求从头开始", () => {
		const first = mount();
		fireEvent.click(radio("Postgres"));
		click("下一步");
		fireEvent.change(custom(), { target: { value: "BSD" } });
		first.unmount();
		const again = mount();
		expect(steps()).toHaveTextContent("2/3");
		expect(custom()).toHaveValue("BSD");
		again.unmount();
		reqId = `ask-${seq++}`;
		mount();
		expect(steps()).toHaveTextContent("1/3");
		expect(radio("Postgres")).not.toBeChecked();
	});
});

describe("分步填写的键盘", () => {
	it("数字键：单选改选、多选切换，超出选项数不动；回车进入下一步", () => {
		mount();
		digit(steps(), 1);
		digit(steps(), 2);
		expect(radio("Postgres")).toBeChecked();
		expect(radio("Postgres")).toHaveFocus();
		digit(steps(), 9);
		expect(radio("Postgres")).toBeChecked();
		fireEvent.keyDown(radio("Postgres"), { key: "Enter" });
		const title = screen.getByText("发布到哪些平台？");
		digit(title, 1);
		digit(title, 2);
		digit(title, 1);
		expect(box("Linux")).not.toBeChecked();
		expect(box("macOS")).toBeChecked();
		// 按住不放只算一次；带修饰键的是别的快捷键
		digit(title, 1, { repeat: true });
		digit(title, 1, { ctrlKey: true });
		expect(box("Linux")).not.toBeChecked();
	});

	it("焦点在文本框里时数字键不选选项；组字中的数字与回车都不响应", () => {
		mount();
		digit(custom(), 1);
		expect(radio("SQLite")).not.toBeChecked();
		// 组字期间个别引擎的 keydown 不带 isComposing：靠组字起止判断
		fireEvent.compositionStart(custom());
		digit(steps(), 1);
		expect(radio("SQLite")).not.toBeChecked();
		fireEvent.compositionEnd(custom());
		digit(steps(), 1, { isComposing: true });
		digit(steps(), 1, { keyCode: 229 });
		expect(radio("SQLite")).not.toBeChecked();
		fireEvent.change(custom(), { target: { value: "猫" } });
		fireEvent.keyDown(custom(), { key: "Enter", keyCode: 229 });
		expect(steps()).toHaveTextContent("1/3");
		fireEvent.keyDown(custom(), { key: "Enter" });
		expect(steps()).toHaveTextContent("2/3");
	});

	it("两张卡同屏：只作用于有焦点的那张；焦点在卡外时都不响应", () => {
		render(
			<>
				<section aria-label="甲">
					<UiRequestCard threadId="T-1" req={request("k1")} queued={0} />
				</section>
				<section aria-label="乙">
					<UiRequestCard threadId="T-2" req={request("k2")} queued={0} />
				</section>
			</>,
		);
		const inside = (name: string) =>
			within(screen.getByRole("region", { name }));
		digit(document.body, 1);
		expect(
			screen.getAllByRole<HTMLInputElement>("radio").filter((r) => r.checked),
		).toEqual([]);
		digit(inside("甲").getByTestId("ask-steps"), 2);
		digit(inside("乙").getByTestId("ask-steps"), 1);
		// 两张卡的题目 id 相同：单选不能串成一组，乙作答后甲已选的仍在
		expect(inside("甲").getByRole("radio", { name: "Postgres" })).toBeChecked();
		expect(inside("乙").getByRole("radio", { name: "SQLite" })).toBeChecked();
	});

	it("快答浮层开着时一次按键只触发一处：浮层作答，卡片不动；反过来也一样", async () => {
		const posts: string[] = [];
		vi.stubGlobal(
			"fetch",
			async (req: RequestInfo | URL, init?: RequestInit) => {
				const r = req instanceof Request ? req : new Request(req, init);
				if (r.method === "POST") posts.push(new URL(r.url).pathname);
				return Response.json({ threadId: "x" });
			},
		);
		const now = Date.now();
		const note = {
			id: "n-1",
			kind: "input",
			threadId: "other",
			title: "另一个线程",
			body: "继续吗？",
			url: "/t/other",
			createdAt: now,
			deliveries: [],
			quickAnswer: {
				question: "继续吗？",
				options: [
					{ i: 0, label: "继续" },
					{ i: 1, label: "停下" },
				],
			},
		} satisfies Schemas["Notification"];
		render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<UiRequestCard threadId="T-steps" req={request()} queued={0} />
					<QuickAnswerOverlay
						queue={[
							{
								key: "thread:other",
								threadId: "other",
								since: now,
								input: note,
							},
						]}
						onClose={() => {}}
					/>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		const overlay = screen.getByRole("dialog", { name: "等你作答" });
		expect(overlay).toHaveFocus();
		digit(steps(), 2);
		expect(radio("Postgres")).toBeChecked();
		await act(async () => {});
		expect(posts).toEqual([]);
		digit(overlay, 1);
		await waitFor(() =>
			expect(posts).toEqual(["/api/v1/notifications/n-1/answer"]),
		);
		expect(radio("SQLite")).not.toBeChecked();
		expect(radio("Postgres")).toBeChecked();
	});
});
