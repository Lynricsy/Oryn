/**
 * 终端随 agent / Core 重启结束（`lost`）：说明发生了什么，并给「新终端」——
 * 按会话信息里的工作目录开新 shell，不向任何终端发送输入（不重跑上一条命令）。
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RpcTerminalInfo } from "../../omp/types";
import { type TerminalEntry, terminalHub } from "../../state/terminals";
import { TerminalNotice } from "./TerminalNotice";

afterEach(() => vi.restoreAllMocks());

function entry(status: TerminalEntry["status"]): TerminalEntry {
	return {
		status,
		attention: false,
		info: {
			terminalId: "t1",
			kind: "shell",
			title: "zsh",
			cwd: "/home/user/workspace/repo/web",
			running: false,
			cols: 80,
			rows: 24,
		} as RpcTerminalInfo,
	};
}

describe("TerminalNotice", () => {
	it("lost：提示随 agent 重启结束，在原目录新开终端且不重跑命令", () => {
		const newShell = vi
			.spyOn(terminalHub, "newShell")
			.mockResolvedValue(undefined);
		const input = vi.spyOn(terminalHub, "input").mockImplementation(() => {});
		render(<TerminalNotice threadId="T-1" entry={entry("lost")} />);
		expect(screen.getByText("agent 重启，zsh 断开了")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "新终端" }));
		expect(newShell).toHaveBeenCalledWith(
			"T-1",
			"/home/user/workspace/repo/web",
		);
		expect(input).not.toHaveBeenCalled();
	});

	it.each([
		[undefined, "zsh 被强制结束"],
		[0, "zsh 结束了"],
		[1, "zsh 出错退出退出码 1"],
		[137, "zsh 被强制结束退出码 137"],
	])("进程自己退出（%s）：说清怎么结束的", (exitCode, text) => {
		const e = entry("exited");
		render(
			<TerminalNotice
				threadId="T-1"
				entry={{ ...e, info: { ...e.info, exitCode } }}
			/>,
		);
		expect(screen.getByRole("status").firstChild).toHaveTextContent(text);
	});
});
