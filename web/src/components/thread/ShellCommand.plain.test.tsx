import { render } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ensureLanguage } from "../../lib/highlight";
import { ShellCommand } from "./ShellCommand";

// 单独一个文件：highlight.js 的语言表全局一份，别的用例登记过就试不出来
vi.mock("../../lib/shell-grammar", () => {
	throw new SyntaxError("Invalid regular expression: invalid group specifier");
});

it("上色的规则取不到（旧 Safari 不认里面的写法）：照样看得到整条命令，只是没有颜色", async () => {
	expect(await ensureLanguage("oryn-command")).toBe(false);
	// 别的语言不受影响
	expect(await ensureLanguage("bash")).toBe(true);
	const command = "git push origin --delete x";
	render(<ShellCommand command={command} />);
	expect(document.querySelector("[data-command]")?.textContent).toBe(command);
	expect(document.querySelector("[class^=hljs]")).toBeNull();
});
