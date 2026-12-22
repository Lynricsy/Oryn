/** JSONL：切行与行号、无效行、部分载入、按字段等值筛选、摊平成树、分段扫描。 */
import { describe, expect, it } from "vitest";
import {
	collectFields,
	equalsText,
	flattenTree,
	type JsonlDoc,
	parseRecord,
	recordText,
	scanRecords,
	someAtPath,
	splitJsonl,
	textFor,
} from "./jsonl";

const texts = (doc: JsonlDoc) => doc.lines.map((_, i) => recordText(doc, i));

describe("splitJsonl", () => {
	it("空行不算记录但占行号；无效行保留；末尾没有换行的一行也算", () => {
		const doc = splitJsonl('\ufeff{"a":1}\r\n\n  \n{坏的\n{"a":2}');
		expect(texts(doc)).toEqual(['{"a":1}', "{坏的", '{"a":2}']);
		expect(doc.lines).toEqual([1, 4, 5]);
		expect(doc).toMatchObject({ truncated: false, loadedLines: 5 });
	});

	it("CR、LF、CRLF 混用时行号与编辑器的切行一致", () => {
		const text = "1\r2\r\n3\n\r4\n";
		const doc = splitJsonl(text);
		const all = text.split(/\r\n?|\n/);
		expect(doc.lines.map((n) => all[n - 1])).toEqual(["1", "2", "3", "4"]);
	});

	it("超过记录上限：标记截断并给出载入到第几行；后面只剩空行不算截断", () => {
		expect(splitJsonl("1\n\n2\n3\n", 2)).toMatchObject({
			lines: [1, 3],
			truncated: true,
			loadedLines: 3,
		});
		expect(splitJsonl("1\n2\n\n", 2).truncated).toBe(false);
	});

	it("只有文件开头时：残缺的最后一行不载入，不会被当成无效行", () => {
		const doc = splitJsonl('{"a":1}\n{"a":', 100, true);
		expect(texts(doc)).toEqual(['{"a":1}']);
		expect(doc).toMatchObject({ truncated: true, loadedLines: 1 });
	});

	it("空文件没有记录", () => {
		expect(splitJsonl("").lines).toEqual([]);
		expect(splitJsonl("\n\n").lines).toEqual([]);
	});
});

describe("按字段等值筛选", () => {
	const hit = (json: string, path: string, text: string) => {
		const r = parseRecord(json);
		return r.ok && someAtPath(r.value, path, equalsText(text));
	};

	it("嵌套字段、数组下标与含点的键名", () => {
		const rec = '{"user":{"id":"u1"},"m":[{"role":"user"}],"a.b":{"c.d":7}}';
		expect(hit(rec, "user.id", "u1")).toBe(true);
		expect(hit(rec, "m.0.role", "user")).toBe(true);
		expect(hit(rec, "a.b.c.d", "7")).toBe(true);
		expect(hit(rec, "user.name", "u1")).toBe(false);
		expect(hit(rec, "constructor", "x")).toBe(false);
		expect(hit(rec, "user", "[object Object]")).toBe(false);
	});

	it("是等值不是包含；直接写同时匹配字符串与数字，带引号只匹配字符串", () => {
		expect(hit('{"a":"ok!"}', "a", "ok")).toBe(false);
		expect(hit('{"a":1}', "a", "1")).toBe(true);
		expect(hit('{"a":"1"}', "a", "1")).toBe(true);
		expect(hit('{"a":1}', "a", '"1"')).toBe(false);
		expect(hit('{"a":"1"}', "a", '"1"')).toBe(true);
		expect(hit('{"a":""}', "a", '""')).toBe(true);
		expect(hit('{"a":null}', "a", "null")).toBe(true);
		expect(hit('{"a":false}', "a", "false")).toBe(true);
		expect(hit('{"a":0}', "a", " ")).toBe(false);
	});

	it("由值生成的筛选文字只匹配同类型的值", () => {
		for (const v of ["", " x", "1", "true", "null", '"q"', "a\nb", "普通"]) {
			expect(equalsText(textFor(v))(v)).toBe(true);
		}
		expect(equalsText(textFor("1"))(1)).toBe(false);
		expect(equalsText(textFor(null))(null)).toBe(true);
	});
});

describe("parseRecord", () => {
	it("超出安全范围的整数不丢末位", () => {
		expect(parseRecord('{"id":12345678901234567891,"n":1.5}')).toEqual({
			ok: true,
			value: { id: 12345678901234567891n, n: 1.5 },
		});
	});
});

describe("collectFields / flattenTree", () => {
	const value = { a: { b: { c: { d: 1 } } }, list: [{ x: 1 }] };

	it("字段收集到第三层，不进入数组", () => {
		const fields = new Set<string>();
		collectFields(value, fields);
		expect([...fields]).toEqual(["a", "a.b", "a.b.c", "list"]);
	});

	it("只摊平展开了的节点；路径可直接用于筛选", () => {
		expect(flattenTree(value, () => false).map((n) => n.path)).toEqual([
			"a",
			"list",
		]);
		const all = flattenTree(value, (id) => id.startsWith('["list"'));
		expect(all.map((n) => [n.path, n.depth])).toEqual([
			["a", 1],
			["list", 1],
			["list.0", 2],
			["list.0.x", 3],
		]);
		expect(someAtPath(value, all.at(-1)?.path ?? "", (v) => v === 1)).toBe(
			true,
		);
	});
});

describe("scanRecords", () => {
	it("逐条给出结果，包含无效行；中止后不再继续", async () => {
		const doc = splitJsonl('{"a":1}\n坏\n3');
		const seen: boolean[] = [];
		expect(
			await scanRecords(
				doc,
				(_, r) => seen.push(r.ok),
				new AbortController().signal,
			),
		).toBe(true);
		expect(seen).toEqual([true, false, true]);

		// 每条都超过一段的时长：第一次让出后中止，后面的不再解析
		const ctl = new AbortController();
		let visited = 0;
		const done = await scanRecords(
			splitJsonl("1\n".repeat(50)),
			() => {
				visited++;
				const until = performance.now() + 9;
				while (performance.now() < until);
			},
			ctl.signal,
			() => ctl.abort(),
		);
		expect(done).toBe(false);
		expect(visited).toBe(1);
	});
});
