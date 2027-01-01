/** 登录请求什么时候收成一行：右边确实画着同一件时才收，其余照旧整张，保证总有一处能作答。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import "../../i18n";
import type { Orb } from "../../api/client";
import { sendAskAnswer } from "../../state/ask-send";
import { getThreadStore } from "../../state/stores";
import { DeskBesideContext } from "./DeskAskLine";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/actions", async (orig) => ({
	...(await orig<typeof import("../../state/actions")>()),
	answerUi: vi.fn(async () => false),
}));

const ID = "T-desk-line";
const REASON = "登录 GitHub 测试号";
const orb = (requestId: string, state = "ready") =>
	({
		id: "orb-1",
		state,
		stateChangedAt: 1,
		desktop: {
			control: {
				state: "ask",
				userHeld: false,
				ask: { threadId: ID, requestId, kind: "sign_in", reason: REASON },
			},
		},
	}) as unknown as Orb;

function mount(beside: boolean, reported: Orb) {
	getThreadStore(ID).setState({ orb: reported });
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<div data-desk-ask="r1">
					<button type="button">我来登录</button>
				</div>
				<DeskBesideContext.Provider value={beside}>
					<UiRequestCard
						threadId={ID}
						req={{
							type: "extension_ui_request",
							id: "r1",
							method: "select",
							title: `需要你操作桌面（登录）：${REASON}`,
							options: ["完成", "跳过"],
						}}
						queued={0}
					/>
				</DeskBesideContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	Element.prototype.scrollIntoView = vi.fn();
	Element.prototype.animate = vi.fn() as never;
});
afterEach(cleanup);

it("右边开着桌面：只剩一行，写明原因和别在聊天里发密码；点一下焦点到右边的按钮", () => {
	mount(true, orb("r1"));
	expect(screen.queryByTestId("desktop-ask-card")).toBeNull();
	const line = screen.getByTestId("desktop-ask-line");
	expect(line).toHaveTextContent(REASON);
	expect(line).toHaveTextContent("不要把密码或验证码发到聊天里");
	fireEvent.click(line);
	expect(screen.getByRole("button", { name: "我来登录" })).toHaveFocus();
});

it.each([
	["面板没开", false, orb("r1")],
	["右边是另一件", true, orb("r2")],
	["环境停着，右边画不出请求", true, orb("r1", "frozen")],
])("%s：照旧整张，能直接作答", (_, beside, reported) => {
	mount(beside, reported);
	expect(screen.queryByTestId("desktop-ask-line")).toBeNull();
	expect(screen.getByRole("button", { name: "完成" })).toBeEnabled();
});

it("在这里作答没送达：展开成整张，写明原因", async () => {
	mount(true, orb("r1"));
	await act(async () => {
		await sendAskAnswer(ID, {
			type: "extension_ui_response",
			id: "r1",
			value: "完成",
		}).catch(() => {});
	});
	expect(await screen.findByTestId("desktop-ask-card")).toBeInTheDocument();
});
