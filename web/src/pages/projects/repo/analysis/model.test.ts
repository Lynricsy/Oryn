import { describe, expect, it } from "vitest";
import {
	buildModel,
	columns,
	defaultRange,
	dirChurn,
	fileChurn,
	growth,
	heat,
	type Model,
	OTHER,
	pairs,
	peopleByArea,
	quietDirs,
	type RepoAnalysis,
	squarify,
	startAt,
} from "./model";

const NOW = +new Date(2026, 5, 30, 12);
const DAY = 86_400_000;

type Change = [path: string, add: number, del?: number];
/** 每项：几天前、标题、改动；`lines` 里没有的文件算已经删掉。新的写在前面。 */
function model(
	commits: [
		ago: number,
		subject: string,
		changes: Change[],
		extra?: Partial<RepoAnalysis["commits"][number]>,
	][],
	lines: Record<string, number>,
	truncated = false,
): Model {
	const files: RepoAnalysis["files"] = Object.entries(lines).map(
		([path, n]) => ({ path, lines: n }),
	);
	const id = (path: string) => {
		const i = files.findIndex((f) => f.path === path);
		return i >= 0 ? i : files.push({ path }) - 1;
	};
	return buildModel(
		{
			ref: "main",
			commit: "",
			total: commits.length,
			done: commits.length,
			pending: false,
			truncated,
			commits: commits.map(([ago, subject, changes, extra], i) => ({
				sha: String(i).padStart(40, "0"),
				subject,
				authorName: "Ann",
				authorEmail: "Ann@example.com",
				committedAt: NOW - ago * DAY,
				changes: changes.flatMap(([p, a, d = 0]) => [id(p), a, d]),
				...extra,
			})),
			files,
		},
		NOW,
	);
}

describe("格子图", () => {
	const m = model(
		[
			[
				0,
				"feat: a",
				[
					["web/a.ts", 10, 2],
					["go.sum", 900],
				],
			],
			[
				1,
				"fix: b",
				[
					["web/a.ts", 5],
					["web/b.ts", 1],
					["api/x.go", 3],
				],
			],
			[30, "feat: 早", [["api/x.go", 100]]],
		],
		{ "web/a.ts": 13, "web/b.ts": 1, "api/x.go": 103, "go.sum": 900 },
	);
	const cols = columns(m, "w3");

	it("按天归到各块，锁文件不算，时间范围外的不算", () => {
		const h = heat(m, cols, "", false);
		expect(
			h.rows.map((r) => [r.name, r.dir, r.total.add, r.total.del]),
		).toEqual([
			["web", true, 16, 2],
			["api", true, 3, 0],
		]);
		// 一次合入动了两个文件，只算一次
		expect(h.rows[0]?.at.get("2026-06-29")?.merges).toHaveLength(1);
		expect(h.all.get("2026-06-29")).toMatchObject({ add: 9, del: 0 });
	});

	it("进到目录里按文件分", () => {
		expect(
			heat(m, cols, "web", false).rows.map((r) => [r.name, r.dir]),
		).toEqual([
			["a.ts", false],
			["b.ts", false],
		]);
	});

	it("最近没动静的仓库默认看更长时间", () => {
		const quiet = model(
			[30, 31, 32, 33, 34].map((d) => [d, "x", [["a.ts", 1]]]),
			{ "a.ts": 5 },
		);
		expect(defaultRange(quiet)).toBe("w6");
		expect(columns(quiet, "h1").at(-1)?.end).toBeGreaterThan(NOW);
	});
});

it("代码量从现在的行数往回减，已经删掉的文件在它还在的时候算数", () => {
	const m = model(
		[
			[0, "chore: 删", [["old/gone.ts", 0, 40]]],
			[1, "feat: 加", [["web/a.ts", 30]]],
			[
				2,
				"feat: 开头",
				[
					["web/a.ts", 20],
					["old/gone.ts", 40],
				],
			],
		],
		{ "web/a.ts": 50 },
	);
	const g = growth(m, "", "dir", false);
	expect(g.layers).toEqual([
		{ key: "web", values: [20, 50, 50] },
		{ key: OTHER, values: [40, 40, 0] },
	]);
	expect(growth(m, "", "lang", false).layers[0]).toEqual({
		key: "TypeScript",
		values: [60, 90, 50],
	});
	expect(
		growth(model([[0, "x", [["a.zzz", 3]]]], { "a.zzz": 3 }), "", "lang", false)
			.layers[0]?.key,
	).toBe(OTHER);
});

it("几乎所有文件都在一个目录里时从它里面看起", () => {
	const lines = Object.fromEntries(
		Array.from({ length: 9 }, (_, i) => [`src/m${i % 3}/f${i}.ts`, 1]),
	);
	expect(startAt(model([], { ...lines, "README.md": 1 }))).toBe("src");
	expect(startAt(model([], { ...lines, "docs/a.md": 1 }))).toBe("");
});

describe("修复与新功能", () => {
	it("合并提交看它带进来的第一个提交", () => {
		const m = model(
			[
				[
					0,
					"merge(web): 🔀 修好了",
					[["a.ts", 1]],
					{ firstSubject: "fix: 🐛 x" },
				],
				[1, 'Revert "feat: y"', [["a.ts", 1]]],
				[2, "feat: y", [["a.ts", 1]]],
			],
			{ "a.ts": 3 },
		);
		expect(m.merges.map((x) => [x.fix, x.feat])).toEqual([
			[true, false],
			[true, false],
			[false, true],
		]);
	});

	it("多数标题不写类型的仓库按关键字认", () => {
		const m = model(
			[
				[0, "修复登录", [["a.ts", 1]]],
				[1, "Fixed crash", [["a.ts", 1]]],
				[2, "Add prefix option", [["a.ts", 1]]],
			],
			{ "a.ts": 3 },
		);
		expect(m.typed).toBe(false);
		expect(m.merges.map((x) => x.fix)).toEqual([true, true, false]);
	});

	it("同一个文件加完功能 3 天内又修才算刚加完就修", () => {
		const m = model(
			[
				[0, "fix: 晚了", [["p/a/x.ts", 1]]],
				[5, "fix: 马上", [["p/a/x.ts", 1]]],
				[6, "fix: 别的文件", [["p/a/y.ts", 1]]],
				[
					7,
					"feat: 新",
					[
						["p/a/x.ts", 1],
						["p/README.md", 1],
					],
				],
			],
			{ "p/a/x.ts": 3, "p/a/y.ts": 1, "p/README.md": 1 },
		);
		const files = fileChurn(m, 0, "");
		expect(files.map((f) => [f.path, f.fixes, f.quick.size])).toEqual([
			["p/a/x.ts", 2, 1],
			["p/a/y.ts", 1, 0],
		]);
		expect(
			dirChurn(files, "").map((d) => [
				d.path,
				d.merges.length,
				d.fixes,
				d.quick.size,
			]),
		).toEqual([["p/a", 4, 3, 1]]);
	});
});

it("总是一起改：要够多次、够高比例，自己的测试和大范围改动不算", () => {
	const wide = Array.from({ length: 41 }, (_, i): Change => [`w/${i}.ts`, 1]);
	const m = model(
		[
			...Array.from(
				{ length: 8 },
				(_, i) =>
					[
						i,
						"feat: x",
						[
							["a/one.ts", 1],
							["b/two.ts", 1],
							["a/one.test.ts", 1],
							["c/often.ts", 1],
						],
					] as [number, string, Change[]],
			),
			...Array.from(
				{ length: 20 },
				(_, i) =>
					[9 + i * 0.1, "feat: y", [["c/often.ts", 1]]] as [
						number,
						string,
						Change[],
					],
			),
			[12, "style: 全部格式化", [...wide, ["a/one.ts", 1], ["d/far.ts", 1]]],
		],
		{
			"a/one.ts": 1,
			"b/two.ts": 1,
			"a/one.test.ts": 1,
			"c/often.ts": 1,
			"d/far.ts": 1,
		},
	);
	const got = pairs(m, 0, fileChurn(m, 0, ""));
	const names = got.map((p) => [p.a.path, p.b.path].sort().join(" "));
	expect(names).toContain("a/one.ts b/two.ts");
	expect(names).not.toContain("a/one.test.ts a/one.ts");
	expect(got[0]?.merges).toHaveLength(8);
});

it("很久没人动只列最外层的大目录；不知道上次是哪天的不列", () => {
	const commits: Parameters<typeof model>[0] = [
		[1, "feat: 新", [["hot/a.ts", 1]]],
		[
			40,
			"feat: 旧",
			[
				["cold/in/a.ts", 400],
				["tiny/a.ts", 9],
			],
		],
	];
	const lines = {
		"hot/a.ts": 500,
		"cold/in/a.ts": 400,
		"tiny/a.ts": 9,
		"unknown/a.ts": 900,
	};
	expect(
		quietDirs(model(commits, lines, true), "").map((q) => [
			q.path,
			q.lines,
			q.days,
		]),
	).toEqual([["cold", 400, 40]]);
});

it("谁在做哪块：有 agent 或 role 的在前，同名的 agent 与 role 不算一个，一次动两块各算一次", () => {
	const m = model(
		[
			[
				0,
				"feat: a",
				[
					["web/a.ts", 1],
					["api/x.go", 1],
				],
			],
			[1, "feat: b", [["web/a.ts", 1]]],
			[2, "feat: c", [["web/a.ts", 1]], { role: { role: "slow" } }],
			[
				3,
				"feat: d",
				[["web/a.ts", 1]],
				{ role: { role: "slow", agent: true } },
			],
		],
		{ "web/a.ts": 3, "api/x.go": 1 },
	);
	expect(
		peopleByArea(m, m.merges, "", false).map((p) => [
			p.who,
			[...p.at].map(([k, v]) => [k, v.length]),
		]),
	).toEqual([
		["role:slow", [["web", 1]]],
		["agent:slow", [["web", 1]]],
		[
			"author:ann@example.com",
			[
				["web", 2],
				["api", 1],
			],
		],
	]);
});

it("矩形图铺满整块，面积按值分", () => {
	const boxes = squarify(
		[6, 3, 1].map((value) => ({ value, item: value })),
		{ x: 0, y: 0, w: 100, h: 50 },
	);
	expect(boxes.map((b) => [b.item, Math.round((b.w * b.h) / 500)])).toEqual([
		[6, 6],
		[3, 3],
		[1, 1],
	]);
	expect(squarify([], { x: 0, y: 0, w: 10, h: 10 })).toEqual([]);
});

it("这段时间开始前两天加的功能，开始后就修，也算刚加完又修", () => {
	const m = model(
		[
			[1, "fix: 修", [["a.ts", 1]]],
			[3, "feat: 加", [["a.ts", 9]]],
			[20, "fix: 早先的修复", [["a.ts", 1]]],
		],
		{ "a.ts": 11 },
	);
	const since = NOW - 2 * DAY;
	expect(fileChurn(m, since, "")[0]?.quick.size).toBe(1);
	expect(fileChurn(m, 0, "")[0]?.quick.size).toBe(1);
	expect(fileChurn(m, 0, "")[0]?.fixes).toBe(2);
});
