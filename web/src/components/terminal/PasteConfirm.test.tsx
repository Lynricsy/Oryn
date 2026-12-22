/**
 * 终端粘贴确认 `confirmPaste`：单行直接粘贴；多行 / 末尾换行 / 控制字符进预览。
 * 目标终端按 xterm 的 `paste()` 语义建模（换行转 CR，开启 bracketed paste 时整块包起来），
 * 断言的是实际写进 PTY 的字节。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { PasteConfirmHost } from "./PasteConfirm";
import { confirmPaste, type PasteTarget, settlePaste } from "./paste";

function fakeTerminal(bracketed: boolean) {
	const pty: string[] = [];
	const target: PasteTarget & { mode: boolean } = {
		name: "zsh",
		mode: bracketed,
		bracketed: () => target.mode,
		paste: (text) => {
			const data = text.replace(/\r?\n/g, "\r");
			pty.push(target.mode ? `\x1b[200~${data}\x1b[201~` : data);
		},
		enter: () => pty.push("\r"),
	};
	return { target, pty, written: () => pty.join("") };
}

function open(text: string, target: PasteTarget) {
	render(<PasteConfirmHost />);
	let outcome: Promise<string> | undefined;
	act(() => {
		outcome = confirmPaste(text, target);
	});
	return outcome as Promise<string>;
}

const insertButton = () => screen.getByTestId("paste-insert");

afterEach(() => {
	act(() => {
		settlePaste("cancel", "");
	});
});

describe("confirmPaste", () => {
	it("单行且末尾无换行：直接粘贴，不弹预览", async () => {
		const { target, pty } = fakeTerminal(false);
		await expect(open("git status", target)).resolves.toBe("pasted");
		expect(pty).toEqual(["git status"]);
		expect(screen.queryByTestId("paste-insert")).toBeNull();
	});

	it("开启 bracketed paste 的多行：预览显示行数 / 目标 / 末尾换行，默认插入去掉末尾换行后整块粘贴", async () => {
		const { target, pty } = fakeTerminal(true);
		const outcome = open("echo a\necho b\n", target);
		expect(screen.getByText("粘贴到「zsh」")).toBeInTheDocument();
		const facts = screen.getByTestId("paste-facts").textContent;
		expect(facts).toContain("2 行");
		expect(facts).toContain("末尾有换行");
		expect(facts).toContain("bracketed paste：已开启");
		expect(insertButton()).toHaveFocus();
		fireEvent.click(insertButton());
		await expect(outcome).resolves.toBe("inserted");
		expect(pty).toEqual(["\x1b[200~echo a\recho b\x1b[201~"]);
	});

	it("关闭 bracketed paste 时粘贴两行：默认操作写进 PTY 的数据没有 CR/LF", async () => {
		const { target, written } = fakeTerminal(false);
		const outcome = open("echo a\nrm -rf build", target);
		expect(screen.getByTestId("paste-facts").textContent).toContain(
			"bracketed paste：未开启",
		);
		expect(screen.getByTestId("paste-hint").textContent).toContain(
			"每个换行都会让前面那行立即执行",
		);
		expect(insertButton()).toBeDisabled();
		fireEvent.click(insertButton());
		expect(written()).not.toMatch(/[\r\n]/);
		// 编辑成单行后才能插入，且依旧不带 CR/LF
		fireEvent.change(screen.getByRole("textbox"), {
			target: { value: "echo a\n" },
		});
		expect(insertButton()).toBeEnabled();
		fireEvent.click(insertButton());
		await expect(outcome).resolves.toBe("inserted");
		expect(written()).toBe("echo a");
	});

	it("关闭 bracketed paste 时只有明确点「执行」才逐行执行", async () => {
		const { target, written } = fakeTerminal(false);
		const outcome = open("echo a\necho b\n", target);
		fireEvent.click(screen.getByTestId("paste-execute"));
		await expect(outcome).resolves.toBe("executed");
		expect(written()).toBe("echo a\recho b\r");
	});

	it("单行但末尾带换行：进预览，插入时去掉换行不执行", async () => {
		const { target, written } = fakeTerminal(false);
		const outcome = open("make test\r\n", target);
		const facts = screen.getByTestId("paste-facts").textContent;
		expect(facts).toContain("1 行");
		expect(facts).toContain("末尾有换行");
		fireEvent.click(insertButton());
		await expect(outcome).resolves.toBe("inserted");
		expect(written()).toBe("make test");
	});

	it("预览期间程序关掉 bracketed paste：多行插入被拒，预览保持打开", () => {
		const { target, pty } = fakeTerminal(true);
		open("echo a\necho b", target);
		target.mode = false;
		fireEvent.click(insertButton());
		expect(pty).toEqual([]);
		expect(insertButton()).toBeDisabled();
	});

	it("控制字符不能借伪造的 bracketed paste 结束符跳出整块粘贴", async () => {
		const { target, written } = fakeTerminal(true);
		const outcome = open("ls\x1b[201~\x0frm -rf ~", target);
		expect(screen.getByText("已去掉 2 个控制字符。")).toBeInTheDocument();
		fireEvent.click(insertButton());
		await expect(outcome).resolves.toBe("inserted");
		expect(written()).toBe("\x1b[200~ls[201~rm -rf ~\x1b[201~");
	});
});
