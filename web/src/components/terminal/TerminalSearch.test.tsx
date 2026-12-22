/**
 * 终端回滚搜索：「终端搜索」动作只在焦点位于终端时由快捷键（默认 Mod+F）触发；
 * 搜索条显示匹配计数、Enter / Shift+Enter 跳转，Esc 收起并把焦点还给终端。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { runAction } from "../../lib/actions";
import {
	type TerminalSession,
	type TermSearchResults,
	terminalHub,
} from "../../state/terminals";
import { TerminalView } from "./TerminalView";

afterEach(() => vi.restoreAllMocks());

function mountTerminal() {
	let textarea: HTMLTextAreaElement | null = null;
	let report: ((r: TermSearchResults) => void) | null = null;
	const term = {
		cols: 80,
		rows: 24,
		write: vi.fn(),
		reset: vi.fn(),
		resize: vi.fn(),
		dispose: vi.fn(),
		text: () => "",
		// 与 xterm 一样：容器里放 `.xterm` 和它的输入 textarea
		mount: (el: HTMLElement) => {
			if (textarea) return;
			const root = document.createElement("div");
			root.className = "xterm";
			textarea = document.createElement("textarea");
			textarea.className = "xterm-helper-textarea";
			root.append(textarea);
			el.append(root);
		},
		focus: vi.fn(() => textarea?.focus()),
		search: vi.fn(),
		clearSearch: vi.fn(),
		onSearchResults: (cb: (r: TermSearchResults) => void) => {
			report = cb;
			return () => {
				report = null;
			};
		},
	};
	const session = { term, refit: null } as unknown as TerminalSession;
	vi.spyOn(terminalHub, "ensure").mockReturnValue(session);
	vi.spyOn(terminalHub, "session").mockReturnValue(session);
	vi.spyOn(terminalHub, "claimSize").mockImplementation(() => {});
	render(
		<>
			<button type="button">outside</button>
			<TerminalView threadId="T-1" terminalId="t1" autoFocus={false} />
		</>,
	);
	return {
		term,
		textarea: () => textarea as unknown as HTMLTextAreaElement,
		report: (r: TermSearchResults) => act(() => report?.(r)),
	};
}

const modF = { key: "f", code: "KeyF", ctrlKey: true, metaKey: true };

describe("终端回滚搜索", () => {
	it("Mod+F 只在焦点位于终端时呼出搜索条", () => {
		const { textarea } = mountTerminal();
		const outside = screen.getByRole("button", { name: "outside" });
		act(() => outside.focus());
		fireEvent.keyDown(outside, modF);
		expect(runAction("terminalSearch")).toBe(false);
		expect(screen.queryByTestId("terminal-search")).toBeNull();

		act(() => textarea().focus());
		const prevented = !fireEvent.keyDown(textarea(), modF);
		expect(prevented).toBe(true);
		expect(screen.getByTestId("terminal-search")).toBeInTheDocument();
		expect(screen.getByRole("textbox", { name: "搜索终端输出" })).toHaveFocus();
		expect(
			screen.getByText("只搜当前缓存的回滚，最多 5000 行。"),
		).toBeInTheDocument();
	});

	it("计数、上一个 / 下一个；Esc 收起、清掉高亮并把焦点还给终端", () => {
		const { term, textarea, report } = mountTerminal();
		act(() => textarea().focus());
		fireEvent.keyDown(textarea(), modF);
		const input = screen.getByRole("textbox", { name: "搜索终端输出" });
		fireEvent.change(input, { target: { value: "error" } });
		expect(term.search).toHaveBeenLastCalledWith("error", "next", true);
		report({ index: 1, count: 3 });
		expect(screen.getByTestId("terminal-search-count").textContent).toBe("2/3");
		fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
		expect(term.search).toHaveBeenLastCalledWith("error", "prev", false);
		fireEvent.keyDown(input, { key: "Enter" });
		expect(term.search).toHaveBeenLastCalledWith("error", "next", false);
		report({ index: -1, count: 0 });
		expect(screen.getByTestId("terminal-search-count").textContent).toBe(
			"无结果",
		);

		// 输入法组字中的 Esc 是取消候选：搜索条不收起
		fireEvent.keyDown(input, { key: "Escape", isComposing: true });
		expect(screen.getByTestId("terminal-search")).toBeInTheDocument();
		fireEvent.keyDown(input, { key: "Escape" });
		expect(screen.queryByTestId("terminal-search")).toBeNull();
		expect(term.clearSearch).toHaveBeenCalled();
		expect(textarea()).toHaveFocus();
	});
});
