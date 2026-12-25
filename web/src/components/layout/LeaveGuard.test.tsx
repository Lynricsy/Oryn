/** 整页表单有没保存的内容时：链接、navigate() 与后退先确认；没有改动、已确认过的不问。用浏览器历史，才有真的后退事件。 */
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { useState } from "react";
import {
	BrowserRouter,
	Link,
	type NavigateFunction,
	Route,
	Routes,
	useLocation,
	useNavigate,
} from "react-router";
import { beforeEach, describe, expect, it } from "vitest";
import i18n from "../../i18n";
import { useBackGuard } from "../../lib/back-guard";
import { confirmStore } from "../../lib/confirm";
import { SIDEBAR_MARK } from "../../lib/intent";
import {
	installEditTracking,
	leaveThen,
	useUnsaved,
} from "../../lib/leave-page";
import { answerConfirm } from "../../test/confirm";
import { LeaveGuard } from "./LeaveGuard";

let go: NavigateFunction;
function Shell() {
	go = useNavigate();
	return (
		<>
			<Link to="/other">别处</Link>
			<Link to="/form?tab=2">本页的另一段</Link>
			<span data-testid="where">{useLocation().pathname}</span>
		</>
	);
}
function Form() {
	const [text, setText] = useState("");
	useUnsaved(text !== "");
	return (
		<input
			aria-label="内容"
			value={text}
			onChange={(e) => setText(e.target.value)}
		/>
	);
}
/** 开着的面板拦一次后退（手机线程页的「文件」等） */
function Panel() {
	const [open, setOpen] = useState(false);
	useBackGuard(open, () => setOpen(false));
	return (
		<button type="button" onClick={() => setOpen(true)}>
			{open ? "面板开着" : "打开面板"}
		</button>
	);
}
const where = () => screen.getByTestId("where").textContent;
const asked = () => confirmStore.getState().pending !== null;
const type = (value: string) =>
	fireEvent.change(screen.getByLabelText("内容"), { target: { value } });
/** 历史回退是异步的 */
const settle = () => act(() => new Promise((r) => setTimeout(r, 50)));

beforeEach(() => {
	window.history.pushState(null, "", "/before");
	render(
		<BrowserRouter>
			<LeaveGuard>
				<Shell />
				<Routes>
					<Route path="/form" element={<Form />} />
					<Route path="/panel" element={<Panel />} />
					<Route path="*" element={null} />
				</Routes>
			</LeaveGuard>
		</BrowserRouter>,
	);
	act(() => void go("/form"));
});

describe("LeaveGuard", () => {
	it("没有改动：链接、navigate 与后退都直接走", async () => {
		fireEvent.click(screen.getByText("别处"));
		expect(where()).toBe("/other");
		act(() => window.history.back());
		await waitFor(() => expect(where()).toBe("/form"));
		act(() => window.history.back());
		await waitFor(() => expect(where()).toBe("/before"));
		expect(asked()).toBe(false);
	});

	it("改过：点链接先确认，取消留在原页、内容还在，确认才走", async () => {
		type("写到一半");
		fireEvent.click(screen.getByText("别处"));
		expect((await answerConfirm(false)).title).toBe(
			i18n.t("uiOpen.leaveTitle"),
		);
		expect(where()).toBe("/form");
		expect(screen.getByLabelText("内容")).toHaveValue("写到一半");
		fireEvent.click(screen.getByText("别处"));
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe("/other"));
	});

	it("改过：后退先确认，取消留下，确认后退回上一页", async () => {
		type("写到一半");
		await settle();
		act(() => window.history.back());
		await answerConfirm(false);
		await settle();
		expect(where()).toBe("/form");
		expect(screen.getByLabelText("内容")).toHaveValue("写到一半");
		act(() => window.history.back());
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe("/before"));
	});

	it("改回原样：后退不问，仍只退一页", async () => {
		type("写到一半");
		await settle();
		type("");
		act(() => window.history.back());
		await waitFor(() => expect(where()).toBe("/before"));
		expect(asked()).toBe(false);
	});

	it("已经确认过的跳转不问第二遍；只改查询参数不算离开", async () => {
		type("写到一半");
		fireEvent.click(screen.getByText("本页的另一段"));
		expect(asked()).toBe(false);
		act(() => leaveThen(i18n.t, () => void go("/other")));
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe("/other"));
		expect(asked()).toBe(false);
	});

	it("开着面板直接去了别处：后退回来不用在原地多按一次", async () => {
		act(() => void go("/panel"));
		fireEvent.click(screen.getByRole("button", { name: "打开面板" }));
		await settle();
		act(() => void go("/other"));
		await settle();
		act(() => window.history.back());
		await waitFor(() => expect(where()).toBe("/panel"));
		await settle();
		act(() => window.history.back());
		await settle();
		expect(where()).toBe("/form");
	});

	it("手机侧栏收起的同时打开面板：侧栏自己退的那一步不算按了返回", async () => {
		act(() => void go("/panel"));
		window.history.pushState(
			{ ...window.history.state, [SIDEBAR_MARK]: true },
			"",
		);
		fireEvent.click(screen.getByRole("button", { name: "打开面板" }));
		act(() => window.history.back());
		await settle();
		expect(screen.getByText("面板开着")).toBeInTheDocument();
		// 之后真的按返回：关掉面板，留在本页
		act(() => window.history.back());
		expect(await screen.findByText("打开面板")).toBeInTheDocument();
		await settle();
		expect(where()).toBe("/panel");
	});

	it("失焦才保存的输入框：没离开输入框就后退，改动照样交去保存", async () => {
		const off = installEditTracking();
		const saved: string[] = [];
		const input = document.createElement("input");
		input.addEventListener("blur", () => saved.push(input.value));
		document.body.append(input);
		act(() => go("/other"));
		input.focus();
		input.value = "20";
		window.history.back();
		await settle();
		expect(saved).toEqual(["20"]);
		input.remove();
		off();
	});
});
