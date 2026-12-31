import { cleanup, render } from "@testing-library/react";
import { type ReactNode, useLayoutEffect } from "react";
import { afterEach, expect, it } from "vitest";
import { ensureLanguage } from "../../lib/highlight";
import { ShellCommand } from "./ShellCommand";

afterEach(cleanup);

const text = () => document.querySelector("[data-command]")?.textContent;

const painted: (string | null | undefined)[] = [];

/** 排在命令后面：每次提交后、浏览器画之前读一遍 */
function Probe(): ReactNode {
	useLayoutEffect(() => {
		painted.push(text());
	});
	return null;
}

it("换命令、点「看全文」：每次画到屏幕上的都是当前这条，不会先闪上一条", async () => {
	await ensureLanguage("oryn-command");
	painted.length = 0;
	const show = (command: string, shown?: number) => (
		<>
			<ShellCommand command={command} shown={shown} />
			<Probe />
		</>
	);
	const first = "git push origin --delete release/0.4.1";
	const second = "rm -rf build\npython - <<'E'\nprint(1)\nE\ngit status";
	const { rerender } = render(show(first));
	expect(document.querySelector(".hljs-title")?.textContent).toBe("git");
	rerender(show(second, 12));
	rerender(show(second));
	expect(painted).toEqual([first, "rm -rf build", second]);
});
