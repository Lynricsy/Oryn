/** 审批卡的底栏：点两次的时间、换件、拒绝与键盘。按钮挪没挪在真实浏览器里量（e2e/regress/ask-footer.e2e.ts）。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "../../i18n";
import { ARM_MS, SETTLE_MS } from "../ui/twice";
import {
	ApprovalFooter,
	type ApprovalMore,
	OutsideContext,
} from "./ApprovalFooter";

const onApprove = vi.fn();
const onDeny = vi.fn();
const onSession = vi.fn();
const onAlways = vi.fn();
const session: ApprovalMore = {
	key: "session",
	label: "本会话都允许",
	scope: "本会话里都不再问。",
	onConfirm: onSession,
};
const always: ApprovalMore = {
	key: "always",
	label: "以后都允许",
	scope: "所有对话里都不再问。",
	onConfirm: onAlways,
};
const footer = (armKey = "a", more: ApprovalMore[] = []) => (
	<ApprovalFooter
		armKey={armKey}
		level="high"
		approve="运行"
		onApprove={onApprove}
		onDeny={onDeny}
		note
		more={more}
	/>
);
const pass = (ms: number) => act(() => vi.advanceTimersByTime(ms));
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const mount = (ui = footer()) => {
	const view = render(ui);
	pass(SETTLE_MS);
	return view;
};

describe("审批卡底栏", () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => {
		vi.useRealTimers();
		vi.clearAllMocks();
	});

	it("快速连点不批准，隔半秒后的第二下只批准一次", () => {
		mount();
		click("运行");
		for (let i = 0; i < 4; i++) {
			pass(100);
			click("再点一次，运行");
		}
		expect(onApprove).not.toHaveBeenCalled();
		pass(100);
		click("再点一次，运行");
		expect(onApprove).toHaveBeenCalledOnce();
		click("运行");
		pass(100);
		click("再点一次，运行");
		expect(onApprove).toHaveBeenCalledOnce();
	});

	it("4 秒不点就复原：之后的一下又是第一下", () => {
		mount();
		click("运行");
		pass(ARM_MS - 1);
		expect(button("再点一次，运行")).toBeVisible();
		pass(1);
		click("运行");
		expect(onApprove).not.toHaveBeenCalled();
	});

	it("切到后台定时器停了，回来点的一下不算第二下", () => {
		mount();
		click("运行");
		const late = performance.now() + ARM_MS * 10;
		vi.spyOn(performance, "now").mockReturnValue(late);
		click("再点一次，运行");
		expect(onApprove).not.toHaveBeenCalled();
		vi.mocked(performance.now).mockRestore();
	});

	it("换了一件：第一下清掉，刚换完的点击不算", () => {
		const { rerender } = mount();
		click("运行");
		pass(600);
		rerender(footer("b"));
		click("运行");
		pass(SETTLE_MS);
		click("运行");
		expect(onApprove).not.toHaveBeenCalled();
		pass(600);
		click("再点一次，运行");
		expect(onApprove).toHaveBeenCalledOnce();
	});

	it("「拒绝」什么时候点都是拒绝", () => {
		mount(footer("a", [session]));
		const deny = button("拒绝");
		click("运行");
		expect(button("拒绝")).toBe(deny);
		fireEvent.click(deny);
		click("本会话都允许");
		fireEvent.click(deny);
		expect(onDeny).toHaveBeenCalledTimes(2);
		expect(onApprove).not.toHaveBeenCalled();
	});

	it("键盘：回车不算，Esc 取消第一下且不往外传", () => {
		const outer = vi.fn();
		// biome-ignore lint/a11y/noStaticElementInteractions: 只看 Esc 有没有传出来
		mount(<div onKeyDown={outer}>{footer()}</div>);
		expect(fireEvent.keyDown(button("运行"), { key: "Enter" })).toBe(false);
		click("运行");
		outer.mockClear();
		fireEvent.keyDown(button("再点一次，运行"), { key: "Escape" });
		expect(button("运行")).toBeVisible();
		expect(outer).not.toHaveBeenCalled();
		// 没有要取消的：照常交给外面
		fireEvent.keyDown(button("运行"), { key: "Escape" });
		expect(outer).toHaveBeenCalledOnce();
	});

	it("读屏念得出「再点一次」，复原后不留", () => {
		mount();
		const heard = () =>
			screen
				.getAllByRole("status")
				.map((s) => s.textContent)
				.join("");
		expect(heard()).toBe("");
		click("运行");
		expect(heard()).toBe("再点一次，运行");
		pass(ARM_MS);
		expect(heard()).toBe("");
	});

	it("换一个按钮点：前一个的第一下作废", () => {
		mount(footer("a", [session]));
		click("运行");
		pass(600);
		click("本会话都允许");
		pass(600);
		click("运行");
		expect(onApprove).not.toHaveBeenCalled();
		expect(onSession).not.toHaveBeenCalled();
	});

	it("有几种范围：展开后每行写着管到哪，各点两次；Esc 先取消再收起", () => {
		mount(footer("a", [session, always]));
		click("更多");
		expect(screen.getByText("本会话里都不再问。")).toBeVisible();
		fireEvent.click(button("以后都允许"));
		expect(onAlways).not.toHaveBeenCalled();
		const armed = button("再点一次，以后都允许");
		fireEvent.keyDown(armed, { key: "Escape" });
		const row = button("以后都允许");
		fireEvent.click(row);
		pass(600);
		fireEvent.click(row);
		expect(onAlways).toHaveBeenCalledOnce();
		fireEvent.keyDown(row, { key: "Escape" });
		expect(screen.queryByText("所有对话里都不再问。")).toBeNull();
	});

	it("对话以外：高风险一点就批", () => {
		mount(<OutsideContext value="/t/x">{footer()}</OutsideContext>);
		click("运行");
		expect(onApprove).toHaveBeenCalledOnce();
	});
});
