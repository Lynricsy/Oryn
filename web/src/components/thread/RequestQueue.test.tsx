import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { mockApprovals } from "../../mock/approvals";
import type { ExtensionUiRequest } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import { SETTLE_MS } from "../ui/twice";
import { RequestQueue } from "./RequestQueue";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

let now = 0;
const settle = () => {
	// 也够两下之间要隔的半秒
	now += SETTLE_MS + 100;
};
const command = (n: number, high = false): ExtensionUiRequest => {
	const [a] = mockApprovals(high ? "高风险" : "审批");
	return {
		type: "extension_ui_request",
		id: `r${n}`,
		method: "select",
		title: `${high ? "Allow tool: bash\nReason: Critical pattern detected" : "Allow tool: bash"}\nCommand: echo ${n}`,
		options: a?.options,
		approval: true,
	} as ExtensionUiRequest;
};
const queue = (...reqs: ExtensionUiRequest[]) => (
	<RequestQueue threadId="T-queue" reqs={reqs} />
);
const list = () => screen.getByRole("navigation", { name: "等你处理" });
const pick = (n: number) =>
	fireEvent.click(within(list()).getByTitle(`echo ${n}`));
const click = (name: string) =>
	fireEvent.click(screen.getByRole("button", { name }));
const current = () =>
	list().querySelector("[aria-current=true]")?.getAttribute("title");
const sent = () =>
	vi
		.mocked(sendAskAnswer)
		.mock.calls.map(([, r]) => [r.id, "value" in r ? r.value : undefined]);

/** 标题里写谁想做，要读身份设置。 */
function mount(ui: ReactElement) {
	const client = new QueryClient();
	return render(ui, {
		wrapper: ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={client}>{children}</QueryClientProvider>
		),
	});
}

describe("几件一起等", () => {
	beforeEach(() => {
		vi.mocked(sendAskAnswer).mockClear();
		now = 1000;
		vi.spyOn(performance, "now").mockImplementation(() => now);
	});
	afterEach(() => vi.restoreAllMocks());

	it("先处理第三件：答的就是第三件；刚切过去的点击不算", () => {
		mount(queue(command(1), command(2), command(3), command(4)));
		settle();
		pick(3);
		click("运行");
		expect(sent()).toEqual([]);
		settle();
		click("运行");
		expect(sent()).toEqual([["r3", "Approve"]]);
	});

	it("别的件先被处理掉、又来新的：正在看的不变，停在的那一步也还在", () => {
		const { rerender } = mount(queue(command(1), command(2, true), command(3)));
		settle();
		pick(2);
		settle();
		click("运行");
		expect(
			screen.getByRole("button", { name: "再点一次，运行" }),
		).toBeVisible();
		rerender(queue(command(2, true), command(3), command(5)));
		expect(current()).toBe("echo 2");
		settle();
		click("再点一次，运行");
		expect(sent()).toEqual([["r2", "Approve"]]);
	});

	it("只有一件时写了一半的说明，第二件到来后还在", () => {
		const { rerender } = mount(queue(command(1)));
		expect(screen.queryByRole("navigation")).toBeNull();
		settle();
		click("说明原因");
		fireEvent.change(screen.getByRole("textbox", { name: "说明原因" }), {
			target: { value: "只列出来" },
		});
		rerender(queue(command(1), command(2)));
		expect(screen.getByRole("textbox", { name: "说明原因" })).toHaveValue(
			"只列出来",
		);
	});

	it("说明写了一半去看别的件，回来还在；没有串到别的件", () => {
		mount(queue(command(1), command(2)));
		settle();
		click("说明原因");
		fireEvent.change(screen.getByRole("textbox", { name: "说明原因" }), {
			target: { value: "只列出来" },
		});
		pick(2);
		expect(screen.queryByRole("textbox", { name: "说明原因" })).toBeNull();
		pick(1);
		expect(screen.getByRole("textbox", { name: "说明原因" })).toHaveValue(
			"只列出来",
		);
	});

	it("处理完一件换到下一件：按钮重新防误触，焦点落在列表而不是批准上", () => {
		const { rerender } = mount(queue(command(1), command(2), command(3)));
		settle();
		pick(2);
		settle();
		const run = screen.getByRole("button", { name: "运行" });
		run.focus();
		click("运行");
		rerender(queue(command(1), command(3)));
		expect(current()).toBe("echo 3");
		expect(within(list()).getByTitle("echo 3")).toHaveFocus();
		click("运行");
		expect(sent()).toEqual([["r2", "Approve"]]);
	});

	it("别处处理掉了正在看的那件：不抢焦点", () => {
		const { rerender } = mount(queue(command(1), command(2)));
		rerender(queue(command(2)));
		expect(document.body).toHaveFocus();
	});

	it("窄处收成一行：写明第几件、别的件里有没有高风险，点开再选", () => {
		mount(queue(command(1), command(2, true)));
		const bar = screen.getByRole("button", { name: /第 1 件，共 2 件/ });
		expect(bar).toHaveTextContent("还有高风险");
		fireEvent.click(bar);
		expect(bar).toHaveAttribute("aria-expanded", "true");
		pick(2);
		expect(bar).toHaveAttribute("aria-expanded", "false");
		expect(bar).toHaveTextContent("第 2 件，共 2 件");
		expect(bar).not.toHaveTextContent("还有高风险");
	});
});
