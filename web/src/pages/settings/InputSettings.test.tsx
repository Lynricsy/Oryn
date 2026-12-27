/**
 * 设置 → 输入与快捷键：发送键（本机偏好，真实改变 composerKeyAction 的判定，快捷键一览随之更新）、
 * 输入预测两个开关写 config.yml、动作快捷键录制与冲突处理。jsdom 不是 mac：组合键显示 Ctrl。
 */
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { resetKeymap } from "../../lib/actions";
import {
	composerKeyAction,
	SEND_KEY_STORAGE,
	setSendKey,
} from "../../lib/composer";
import { readConfigDoc } from "../../lib/omp-config";
import {
	agentFetch,
	home,
	renderPage,
	resetHome,
} from "./agent/agent-config-mock";
import InputSettings from "./InputSettings";

beforeEach(() => {
	resetHome({});
	setSendKey("enter");
	resetKeymap();
	localStorage.clear();
	vi.stubGlobal("fetch", agentFetch);
});

const region = (name: string) => screen.getByRole("region", { name });

/** 某个分组里标题为 `title` 的那一行（开关的读屏名称与标题同字，取第一个即标题）。 */
function row(group: string, title: string): HTMLElement {
	const li = within(region(group)).getAllByText(title)[0]?.closest("li");
	if (!li) throw new Error(`no row ${title}`);
	return li;
}

describe("发送键", () => {
	it("默认 Enter 发送；改成 Ctrl+Enter 后存进本机、Enter 换行、Ctrl+Enter 发送，快捷键一览跟着变", async () => {
		renderPage(
			<>
				<InputSettings />
				<InputSettings tab="?tab=shortcuts" />
			</>,
		);
		const select = within(region("输入框")).getByRole("combobox", {
			name: "发送键",
		});
		expect(select).toHaveTextContent("Enter 发送，Shift+Enter 换行");
		expect(row("快捷键", "发送")).toHaveTextContent("Enter");
		expect(row("快捷键", "换行")).toHaveTextContent("Shift+Enter");

		fireEvent.click(select);
		fireEvent.click(
			screen.getByRole("option", { name: "Ctrl+Enter 发送，Enter 换行" }),
		);

		expect(select).toHaveTextContent("Ctrl+Enter 发送，Enter 换行");
		expect(localStorage.getItem(SEND_KEY_STORAGE)).toBe("mod");
		// 输入框不传发送键，读的就是这项偏好
		expect(composerKeyAction({ key: "Enter" }, false, null, 0).action).toBe(
			"newline",
		);
		expect(
			composerKeyAction({ key: "Enter", ctrlKey: true }, false, null, 0).action,
		).toBe("prompt");
		expect(
			composerKeyAction({ key: "Enter", metaKey: true }, true, null, 0).action,
		).toBe("steer");
		expect(row("快捷键", "发送")).toHaveTextContent("Ctrl+Enter");
		expect(row("快捷键", "换行").textContent).not.toContain("Shift");
		expect(row("快捷键", "排队，回合结束后发送")).toHaveTextContent(
			"Ctrl+Shift+Enter",
		);
	});
});

describe("输入预测", () => {
	it("两个开关写 config.yml（预测缺省开启）；关掉预测后「提供多个候选」不可用；写明每轮多一次计费", async () => {
		renderPage(
			<>
				<InputSettings />
				<InputSettings tab="?tab=shortcuts" />
			</>,
		);
		const predictions = within(region("输入框")).getByRole("switch", {
			name: "预测我的下一条消息",
		});
		const alternatives = within(region("输入框")).getByRole("switch", {
			name: "提供多个候选",
		});
		await waitFor(() => expect(predictions).toBeEnabled());
		expect(predictions).toBeChecked();
		expect(alternatives).toBeEnabled();
		expect(row("输入框", "预测我的下一条消息")).toHaveTextContent(
			"每轮多一次计费请求",
		);

		fireEvent.click(alternatives);
		await waitFor(() => expect(home.puts).toHaveLength(1));
		expect(readConfigDoc(home.puts[0]?.body ?? "").toJS()).toEqual({
			composer: { predictionAlternatives: true },
		});

		fireEvent.click(predictions);
		await waitFor(() => expect(home.puts).toHaveLength(2));
		expect(home.puts.map((p) => p.path)).toEqual(["config.yml", "config.yml"]);
		expect(readConfigDoc(home.puts[1]?.body ?? "").toJS()).toEqual({
			composer: { predictions: false, predictionAlternatives: true },
		});
		await waitFor(() => expect(alternatives).toBeDisabled());
		expect(row("输入框", "提供多个候选")).toHaveTextContent("先开启消息预测。");
	});
});

describe("快捷键", () => {
	it("应用级与线程页组合键来自清单，非 mac 显示 Ctrl；输入框按键带上忙时说明", () => {
		renderPage(<InputSettings tab="?tab=shortcuts" />);
		expect(row("快捷键", "命令面板")).toHaveTextContent("Ctrl+K");
		expect(row("快捷键", "新对话")).toHaveTextContent("Ctrl+Shift+O");
		expect(row("快捷键", "收起 / 展开侧边栏")).toHaveTextContent(
			"焦点不在输入框时",
		);
		expect(row("快捷键", "上一个角色模型")).toHaveTextContent("Ctrl+Shift+P");
		const abort = row("输入框快捷键（只读）", "中断回合");
		expect(abort).toHaveTextContent("回合进行中");
		expect(abort).toHaveTextContent("EscEsc");
		expect(within(abort).queryByRole("button")).toBeNull();
	});

	it("四个分区可以分别改键，禁用、单项恢复和全部恢复互不混淆", () => {
		renderPage(<InputSettings tab="?tab=shortcuts" />);
		const shortcuts = within(region("快捷键"));
		const first = row("快捷键", "切换到线程分区");
		const second = shortcuts.getByText("Ctrl+2").closest("li");
		if (!second) throw new Error("missing second section");
		expect(first).toHaveTextContent("Ctrl+1");
		const edit = within(first).getByRole("button", { name: /录制快捷键/ });
		fireEvent.click(edit);
		fireEvent.keyDown(edit, { key: "g", code: "KeyG", ctrlKey: true });
		expect(first).toHaveTextContent("Ctrl+G");
		expect(first).not.toHaveTextContent("Ctrl+1");
		expect(second).toHaveTextContent("Ctrl+2");

		fireEvent.click(within(second).getByRole("button", { name: /禁用快捷键/ }));
		expect(second).toHaveTextContent("已禁用");
		expect(second).not.toHaveTextContent("Ctrl+2");
		fireEvent.click(
			within(first).getByRole("button", { name: /恢复默认快捷键/ }),
		);
		expect(first).toHaveTextContent("Ctrl+1");
		expect(second).toHaveTextContent("已禁用");
		fireEvent.click(shortcuts.getByRole("button", { name: "全部恢复默认" }));
		expect(second).toHaveTextContent("Ctrl+2");
		for (const digit of [3, 4]) {
			const section = shortcuts.getByText(`Ctrl+${digit}`).closest("li");
			expect(section).toHaveTextContent("录制快捷键");
		}
	});

	it("冲突保留双方原键位，录制不冒泡；释放键位后恢复默认也要检查冲突", () => {
		renderPage(<InputSettings tab="?tab=shortcuts" />);
		const palette = row("快捷键", "命令面板");
		const thread = row("快捷键", "新对话");
		const edit = within(thread).getByRole("button", { name: /录制快捷键/ });
		const key = { key: "k", code: "KeyK", ctrlKey: true };
		const bubbled: string[] = [];
		const listen = (e: KeyboardEvent) => bubbled.push(e.key);
		window.addEventListener("keydown", listen);
		try {
			fireEvent.click(edit);
			expect(fireEvent.keyDown(edit, key)).toBe(false);
			expect(bubbled).toEqual([]);
			expect(within(thread).getByRole("alert")).toHaveTextContent("命令面板");
			expect(thread).toHaveTextContent("Ctrl+Shift+O");
			expect(palette).toHaveTextContent("Ctrl+K");
			fireEvent.keyDown(edit, { key: "Escape" });
			expect(within(thread).queryByRole("alert")).toBeNull();
		} finally {
			window.removeEventListener("keydown", listen);
		}

		fireEvent.click(
			within(palette).getByRole("button", { name: /禁用快捷键/ }),
		);
		fireEvent.click(edit);
		fireEvent.keyDown(edit, key);
		expect(thread).toHaveTextContent("Ctrl+K");
		fireEvent.click(
			within(palette).getByRole("button", { name: /恢复默认快捷键/ }),
		);
		expect(within(palette).getByRole("alert")).toHaveTextContent("新对话");
		expect(palette).toHaveTextContent("已禁用");
		expect(thread).toHaveTextContent("Ctrl+K");
	});

	it("键盘启动录制，忽略组字，Esc、Tab 与失焦取消录制", async () => {
		const user = userEvent.setup();
		renderPage(<InputSettings tab="?tab=shortcuts" />);
		const palette = within(row("快捷键", "命令面板"));
		const edit = palette.getByRole("button", { name: /录制快捷键/ });
		edit.focus();
		await user.keyboard("{Enter}");
		fireEvent.keyDown(edit, {
			key: "g",
			code: "KeyG",
			ctrlKey: true,
			isComposing: true,
		});
		expect(edit).toHaveAccessibleName(/取消录制/);
		await user.keyboard("{Escape}");
		expect(edit).toHaveAccessibleName(/录制快捷键/);
		expect(palette.getByText("Ctrl+K")).toBeVisible();

		await user.keyboard("{Enter}");
		await user.tab();
		expect(palette.getByRole("button", { name: /禁用快捷键/ })).toHaveFocus();
		expect(edit).toHaveAccessibleName(/录制快捷键/);
		await user.click(edit);
		await user.click(document.body);
		expect(edit).toHaveAccessibleName(/录制快捷键/);
		expect(palette.getByText("Ctrl+K")).toBeVisible();
	});
});
