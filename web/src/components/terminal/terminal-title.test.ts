import { describe, expect, it } from "vitest";
import type { RpcTerminalInfo } from "../../omp/types";
import type { TerminalEntry, TerminalStatus } from "../../state/terminals";
import { terminalLabels } from "./terminal-title";

const entry = (
	info: Partial<RpcTerminalInfo> = {},
	status: TerminalStatus = "live",
): TerminalEntry => ({
	info: {
		terminalId: "x",
		kind: "shell",
		title: "bash",
		cwd: "/home/user/workspace/repo",
		running: status === "live",
		cols: 80,
		rows: 24,
		...info,
	},
	status,
	attention: false,
});

const labels = (list: [TerminalEntry, string?][]): (string | undefined)[] => {
	const order = list.map((_, i) => String(i));
	const out = terminalLabels({
		order,
		terminals: Object.fromEntries(list.map(([e], i) => [String(i), e])),
		titles: Object.fromEntries(
			list.flatMap(([, title], i) =>
				title === undefined ? [] : [[String(i), title]],
			),
		),
	});
	return order.map((id) => out[id]);
};

describe("终端标签的名字", () => {
	it("在跑命令时写命令，回到提示符时写所在文件夹，还没有标题时用打开的目录", () => {
		expect(
			labels([
				[entry(), "bun run dev"],
				[entry(), "~/workspace/repo/web"],
				[entry()],
				[entry(), "~"],
				[entry(), "/"],
			]),
		).toEqual(["bun run dev", "web", "repo", "~", "/"]);
	});

	it("重名从第二个起加数字", () => {
		expect(
			labels([[entry()], [entry(), "~/workspace/repo"], [entry(), "vitest"]]),
		).toEqual(["repo", "repo 2", "vitest"]);
	});

	it("已经结束的 shell 不写最后那条命令；agent 的命令一直写命令本身", () => {
		expect(
			labels([
				[entry({}, "exited"), "exit"],
				[entry({ kind: "command", title: "make test" }), "/tmp"],
			]),
		).toEqual(["repo", "make test"]);
	});
});
