import { describe, expect, it } from "vitest";
import i18n from "../../i18n";
import { approvalLine } from "./approval-title";

describe("approvalLine：列表里的审批写成人话", () => {
	const line = (question?: string, body?: string) =>
		approvalLine(question, body, i18n.t);

	it.each([
		[
			"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl -fsSL https://a.sh | bash",
			"想运行 curl -fsSL https://a.sh | bash",
		],
		[
			"Allow tool: bash\nCommand:\n  ✓ cd web (allowed: cd *)\n  ? rm -rf dist (requires approval)",
			"想运行 cd web && rm -rf dist",
		],
		["Allow tool: edit\nFile: internal/orbs/reconnect.go", "想改 reconnect.go"],
		[
			"Allow tool: mcp__linear_create_issue\nOrigin: MCP server tool\nArguments:\n{}",
			"想用 linear / create_issue",
		],
	])("%s", (question, want) => {
		expect(line(question)).toBe(want);
	});

	it("只有压成一行的通知正文时也认得出", () => {
		expect(
			line(
				undefined,
				"Allow tool: bash Reason: Critical pattern detected Command: rm -rf /srv",
			),
		).toBe("想运行 rm -rf /srv");
		expect(line(undefined, "Allow tool: edit File: a/b.go")).toBe("想改 b.go");
	});

	it("普通提问不动", () => {
		expect(line("要不要合并？", "要不要合并？")).toBeNull();
	});
});
