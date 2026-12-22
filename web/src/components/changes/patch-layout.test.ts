/** 单栏 / 并排的排版与行号映射、展开上下文的位置（T45）。 */
import { describe, expect, it } from "vitest";
import { patchLines, patchRawLines, patchSideLines } from "./FileDiff";
import {
	changePairs,
	displayIndex,
	displayRows,
	hiddenGaps,
	rowsWithinContext,
	samePatchRow,
} from "./patch-layout";

const parse = (patch: string) => {
	const raw = patchRawLines(patch);
	return { raw, lines: patchLines(raw) };
};

/** 40 行的文件，改第 10 行（1 → 2 行）与第 30 行（删），按 `ctx` 行上下文给出 git 会输出的补丁。 */
function patchAt(ctx: number): string {
	const ops: { t: " " | "-" | "+"; s: string }[] = [];
	for (let n = 1; n <= 40; n++) {
		if (n === 10)
			ops.push(
				{ t: "-", s: "l10" },
				{ t: "+", s: "l10a" },
				{ t: "+", s: "l10b" },
			);
		else ops.push({ t: n === 30 ? "-" : " ", s: `l${n}` });
	}
	const near = ops.map((_, i) =>
		ops.some((o, j) => o.t !== " " && Math.abs(i - j) <= ctx),
	);
	const out = ["diff --git a/f b/f", "--- a/f", "+++ b/f"];
	let old = 1;
	let neu = 1;
	for (let i = 0; i < ops.length; ) {
		if (!near[i]) {
			old++;
			neu++;
			i++;
			continue;
		}
		const body: string[] = [];
		const [o0, n0] = [old, neu];
		for (; i < ops.length && near[i]; i++) {
			const { t, s } = ops[i] as (typeof ops)[number];
			body.push(t + s);
			if (t !== "+") old++;
			if (t !== "-") neu++;
		}
		out.push(`@@ -${o0},${old - o0} +${n0},${neu - n0} @@`, ...body);
	}
	return `${out.join("\n")}\n`;
}

describe("displayRows", () => {
	const { raw, lines } = parse(
		[
			"@@ -1,5 +1,5 @@",
			" keep",
			"-a1",
			"-a2",
			"+b1",
			" mid",
			"-c1",
			"\\ No newline at end of file",
			"+d1",
			"+d2",
			"\\ No newline at end of file",
		].join("\n"),
	);

	it("并排：左右各格取自同一份行号映射，每条补丁行恰好出现一次（上下文两侧各一次）", () => {
		const rows = displayRows(lines, true);
		const left = rows.flatMap((r) =>
			r.kind === "pair" && r.left !== null ? [r.left] : [],
		);
		const right = rows.flatMap((r) =>
			r.kind === "pair" && r.right !== null ? [r.right] : [],
		);
		const nos = (at: number[], side: "old" | "new") =>
			at.flatMap((i) => lines[i]?.[side] ?? []);
		expect(nos(left, "old")).toEqual(
			patchSideLines(raw, lines, "old").map((l) => l.line),
		);
		expect(nos(right, "new")).toEqual(
			patchSideLines(raw, lines, "new").map((l) => l.line),
		);
		expect(rows).toEqual([
			{ kind: "line", row: 0 },
			{ kind: "pair", left: 1, right: 1 },
			{ kind: "pair", left: 2, right: 4 },
			{ kind: "pair", left: 3, right: null },
			{ kind: "pair", left: 5, right: 5 },
			{ kind: "pair", left: 6, right: 8 },
			{ kind: "pair", left: 7, right: 9 },
			{ kind: "pair", left: null, right: 10 },
		]);
	});

	it("行下标能找回显示行，单栏与并排都一样", () => {
		for (const split of [false, true]) {
			const rows = displayRows(lines, split);
			const at = displayIndex(rows, lines.length);
			lines.forEach((_, i) => {
				const r = rows[at[i] as number];
				expect(
					r?.kind === "line"
						? r.row === i
						: r?.kind === "pair" && (r.left === i || r.right === i),
				).toBe(true);
			});
		}
	});

	it("成对的行：同一块里第 k 条删除对第 k 条新增，说明行不参与", () => {
		expect([...changePairs(lines)]).toEqual([
			[2, 4],
			[4, 2],
			[6, 8],
			[8, 6],
		]);
	});
});

describe("展开上下文", () => {
	it("hunk 前藏着的行数按旧行号算；到了文件头尾就不再给展开", () => {
		const three = parse(patchAt(3)).lines;
		const hunks = three.flatMap((p, i) => (p.kind === "hunk" ? [i] : []));
		const gaps = hiddenGaps(three, 3);
		expect([...gaps.before]).toEqual([
			[hunks[0], 6],
			[hunks[1], 13],
		]);
		expect(gaps.tail).toBe(true);
		const wide = hiddenGaps(parse(patchAt(23)).lines, 23);
		expect(wide.before.size).toBe(0);
		expect(wide.tail).toBe(false);
	});

	it("改动在文件第一行（没有前置上下文）时不给展开", () => {
		const { lines } = parse("@@ -1,2 +1,2 @@\n-a\n+b\n c\n");
		expect(hiddenGaps(lines, 3)).toEqual({ before: new Map(), tail: false });
	});

	it("从宽补丁筛出的 3 行上下文与直接请求 3 行的内容一致", () => {
		const narrow = parse(patchAt(3));
		const wide = parse(patchAt(23));
		for (const side of ["old", "new"] as const)
			expect(
				patchSideLines(
					wide.raw,
					wide.lines,
					side,
					rowsWithinContext(wide.lines, 3),
				),
			).toEqual(patchSideLines(narrow.raw, narrow.lines, side));
	});

	it("展开后按行号找回原来的行", () => {
		const narrow = parse(patchAt(3));
		const wide = parse(patchAt(23));
		narrow.raw.forEach((text, i) => {
			if (!/^[ +-]l/.test(text)) return;
			const to = samePatchRow(narrow.lines, i, wide.lines);
			expect(to === null ? null : wide.raw[to]).toBe(text);
		});
	});
});
