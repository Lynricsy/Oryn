import { describe, expect, it } from "vitest";
import { ensureLanguage, highlightLinesSync } from "./highlight";
import {
	clipSegments,
	escapeHtml,
	indentOf,
	keepWords,
	shellSegments,
} from "./shell-layout";

const text = (html: string) => {
	const el = document.createElement("div");
	el.innerHTML = html;
	return el;
};
const words = (html: string) =>
	[...text(html).querySelectorAll(".cmd-word")].map((e) => e.textContent);

describe("命令折行", () => {
	it("参数、路径整块换行；纯字母的词和中文照常；字一个不多一个不少", () => {
		const line = `  git grep -v "a b" origin/main && echo 备份-完成 > a<b>&amp;`;
		const html = keepWords(line, escapeHtml(line));
		expect(words(html)).toEqual([
			"-v",
			'"a',
			'b"',
			"origin/main",
			"&&",
			"a<b>&amp;",
		]);
		expect(text(html).textContent).toBe(line);
	});

	it("打头的一块另有类名，长到要从中间断时也往里缩", () => {
		const html = keepWords("  ./run.sh ./b", "  ./run.sh ./b");
		expect(
			[...text(html).querySelectorAll(".cmd-word-head")].map(
				(e) => e.textContent,
			),
		).toEqual(["./run.sh"]);
	});

	it("上过色的标签跨过一块的边界，颜色和字都不丢", async () => {
		await ensureLanguage("oryn-command");
		const line = `git commit -m "修好 origin/main 的提示" --no-verify "$FILE".bak`;
		const [colored = ""] = highlightLinesSync(line, "oryn-command") ?? [];
		const el = text(keepWords(line, colored));
		expect(el.textContent).toBe(line);
		expect(el.querySelector(".hljs-title")?.textContent).toBe("git");
		expect(
			[...el.querySelectorAll(".hljs-type")].map((e) => e.textContent),
		).toEqual(["-m", "--no-verify"]);
		expect(
			[...el.querySelectorAll(".hljs-string")]
				.map((e) => e.textContent)
				.join(""),
		).toBe(`"修好 origin/main 的提示""$FILE"`);
	});

	it("缩进按格算，制表符补到 4 的倍数，太深的封顶", () => {
		expect(["a", "  a", "\ta", " \ta", " ".repeat(40)].map(indentOf)).toEqual([
			0, 2, 4, 4, 12,
		]);
	});
});

describe("夹在命令里的别的语言", () => {
	const PY = "python - <<'E'\nfor x in y:\n  pass\nE\ngit status";

	it("从下一行到结束标记不当 shell；拼起来就是原文", () => {
		expect(shellSegments(PY)).toEqual([
			{ text: "python - <<'E'\n", shell: true },
			{ text: "for x in y:\n  pass\nE\n", shell: false },
			{ text: "git status", shell: true },
		]);
	});

	it.each([
		["没写完的", "cat <<EOF\nabc"],
		["移位", "echo $((1 << n))\necho n"],
		["三个箭头", "cat <<< word\nword"],
	])("%s 仍当 shell", (_, command) => {
		const got = shellSegments(command);
		expect(got.every((s) => s.shell)).toBe(true);
		expect(got.map((s) => s.text).join("")).toBe(command);
	});

	it("`<<-` 的结束标记可以缩进；一行两段各找各的", () => {
		expect(shellSegments("cat <<-A\n\tx\n\tA\nls").map((s) => s.shell)).toEqual(
			[true, false, true],
		);
		expect(
			shellSegments("diff <<A <<B\n1\nA\n2\nB").map((s) => s.text),
		).toEqual(["diff <<A <<B\n", "1\nA\n", "2\nB"]);
	});

	it("收着时截在别的语言中间，仍不当 shell", () => {
		const cut = clipSegments(shellSegments(PY), "python - <<'E'\nfor x".length);
		expect(cut.at(-1)).toEqual({ text: "for x", shell: false });
	});
});

describe("命令名和参数的颜色", () => {
	const names = (command: string) => {
		const el = text(
			(highlightLinesSync(command, "oryn-command") ?? []).join("\n"),
		);
		return [...el.querySelectorAll(".hljs-title")].map((e) => e.textContent);
	};

	it("每条命令的第一个词；内建命令、赋值和参数不算", async () => {
		await ensureLanguage("oryn-command");
		expect(
			names(
				"cd x && git push | tee a\nfor l in a; do gh pr view $l; done\nA=1\nsudo rm -rf b\nnpm \\\n  install",
			),
		).toEqual(["git", "tee", "gh", "sudo", "rm", "npm"]);
	});

	it("一大串空格不会算得很慢", async () => {
		await ensureLanguage("oryn-command");
		const at = performance.now();
		highlightLinesSync(`git${" ".repeat(60_000)}x`, "oryn-command");
		expect(performance.now() - at).toBeLessThan(1000);
	});
});
