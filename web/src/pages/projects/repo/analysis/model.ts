/**
 * 分析页的计算：全部由「每次合入改了哪些文件、各多少行」（`ProjectRepoAnalysis`）推出来。按天、按时段的归类用浏览器所在时区。
 */
import type { Schemas } from "../../../../api/client";
import type { RepoCommit } from "../../../../api/repo-queries";
import { dayKey } from "../../../../lib/format";
import type { CommitTitle } from "../../../../lib/gitmoji";
import { commitTitle } from "../CommitLead";

export type RepoAnalysis = Schemas["ProjectRepoAnalysis"];

export interface Hit {
	file: number;
	add: number;
	del: number;
}
/** 一次合入，去掉了生成的文件。 */
export interface Merge {
	commit: RepoCommit;
	ts: number;
	title: CommitTitle;
	/** 谁做的：`role:<role>` 或 `author:<邮箱>` */
	who: string;
	hits: Hit[];
	fix: boolean;
	feat: boolean;
}
export interface RepoFile {
	path: string;
	/** 现在的行数；已经删掉的为 -1 */
	lines: number;
	/** 生成的文件、锁文件：哪里都不算 */
	generated: boolean;
	/** 文档、翻译、数据：不参与「容易出问题」 */
	soft: boolean;
	/** 最近一次改它的合入 */
	last?: Merge;
}
export interface Model {
	files: RepoFile[];
	/** 新的在前 */
	merges: Merge[];
	/** 多数提交标题写了类型（fix、feat 或 gitmoji） */
	typed: boolean;
	/** 主线上还有更早的合入没有列出 */
	truncated: boolean;
	now: number;
}

const GENERATED =
	/(\.gen\.|\.generated\.|\.(sql|pb)\.go$|_pb2\.py$|\.g\.dart$|schema\.d\.ts$|rpc-types\.d\.ts$|\.min\.(js|css)$|\.lock$|bun\.lockb$|package-lock\.json$|pnpm-lock\.yaml$|go\.sum$|\.snap$)/;
const SOFT =
	/(\/locales\/|\.(md|mdx|json|ya?ml|txt|toml|svg|png|webp|mod|csv)$|(^|\/)(LICENSE|Makefile|\.[a-z]+)$)/i;
const FIX_WORDS =
	/\b(fix(e[sd])?|bug|hotfix|regress\w*|revert)\b|修复|修正|回退|改正/i;

export function buildModel(a: RepoAnalysis, now: number): Model {
	const files = a.files.map(
		(f): RepoFile => ({
			path: f.path,
			lines: f.lines ?? -1,
			generated: GENERATED.test(f.path),
			soft: SOFT.test(f.path),
		}),
	);
	const read = a.commits.map((c) => {
		const commit: RepoCommit = {
			sha: c.sha,
			shortSha: c.sha.slice(0, 7),
			subject: c.subject,
			authorName: c.authorName,
			authorEmail: c.authorEmail,
			ts: c.committedAt,
			committedAt: c.committedAt,
			parents: [],
			...(c.title ? { title: c.title } : {}),
			...(c.pull ? { pull: c.pull } : {}),
			...(c.role ? { role: c.role } : {}),
			...(c.thread ? { thread: c.thread } : {}),
			...(c.firstSubject
				? {
						stat: {
							files: 0,
							additions: 0,
							deletions: 0,
							merged: 1,
							firstSubject: c.firstSubject,
						},
					}
				: {}),
		};
		return { commit, title: commitTitle(commit), changes: c.changes };
	});
	const typed =
		read.filter((r) => r.title.kind).length > Math.max(1, read.length) / 2;
	const merges = read.map(({ commit, title, changes }): Merge => {
		const revert = title.glyph === "⏪️" || /^revert\b/i.test(commit.subject);
		const m: Merge = {
			commit,
			title,
			ts: commit.committedAt,
			who: commit.role
				? `role:${commit.role.role}`
				: `author:${(commit.authorEmail || commit.authorName).toLowerCase()}`,
			hits: [],
			fix:
				revert ||
				(typed || title.kind
					? title.kind === "fix"
					: FIX_WORDS.test(commit.title ?? commit.subject)),
			feat: title.kind === "feat",
		};
		for (let k = 0; k + 2 < changes.length; k += 3) {
			const file = changes[k] as number;
			const f = files[file];
			if (!f || f.generated) continue;
			f.last ??= m;
			m.hits.push({ file, add: changes[k + 1] ?? 0, del: changes[k + 2] ?? 0 });
		}
		return m;
	});
	return { files, merges, typed, truncated: a.truncated, now };
}

export const inside = (path: string, at: string): boolean =>
	!at || path === at || path.startsWith(`${at}/`);

/** 根目录的零散文件并成的那一行 */
export const LOOSE = ".";

/** 在 `at` 这一层，文件属于哪一块。 */
export function childOf(path: string, at: string, fold: boolean): string {
	const rest = at ? path.slice(at.length + 1) : path;
	const cut = rest.indexOf("/");
	if (cut >= 0) return rest.slice(0, cut);
	return fold ? LOOSE : rest;
}

/** 根目录的零散文件多时并成一行。 */
export function foldsLoose(m: Model, at: string): boolean {
	return (
		!at &&
		m.files.filter((f) => f.lines >= 0 && !f.path.includes("/")).length > 6
	);
}

/** 只有一个目录装着几乎所有文件时，直接从它里面看起。 */
export function startAt(m: Model): string {
	let at = "";
	for (let i = 0; i < 4; i++) {
		const dirs = new Map<string, number>();
		let all = 0;
		for (const f of m.files) {
			if (f.lines < 0 || f.generated || !inside(f.path, at)) continue;
			all++;
			const rest = at ? f.path.slice(at.length + 1) : f.path;
			const cut = rest.indexOf("/");
			if (cut > 0)
				dirs.set(rest.slice(0, cut), (dirs.get(rest.slice(0, cut)) ?? 0) + 1);
		}
		const [only] = dirs;
		if (dirs.size !== 1 || !only || only[1] < all * 0.8) break;
		at = at ? `${at}/${only[0]}` : only[0];
	}
	return at;
}

// ---------------------------------------------------------------- 时间

export const RANGES = ["w3", "w6", "h1"] as const;
export type Range = (typeof RANGES)[number];
const DAY = 86_400_000;

/** 近三周没什么动静的仓库，默认看更长的时间。 */
export function defaultRange(m: Model): Range {
	const since = (days: number) =>
		m.merges.filter((x) => x.ts > m.now - days * DAY).length;
	const enough = Math.min(5, m.merges.length);
	if (since(21) >= enough) return "w3";
	return since(42) >= enough ? "w6" : "h1";
}

export interface Column {
	/** 这一列第一天的 `YYYY-MM-DD` */
	key: string;
	start: number;
	end: number;
}

/** 从 `ts` 那天起第 `n` 天的零点（按日历算，跨夏令时也对）。 */
const midnight = (ts: number, n = 0): number => {
	const d = new Date(ts);
	return +new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
};

/** 每列一天；半年时每列一周（周一起）。仓库刚建好时只列到第一次提交那天，至少 7 列。 */
export function columns(m: Model, range: Range): Column[] {
	const first = m.merges.at(-1)?.ts ?? m.now;
	const today = midnight(m.now);
	const days = Math.round((today - midnight(first)) / DAY) + 1;
	const step = range === "h1" ? 7 : 1;
	const last =
		step === 7 ? midnight(today, -((new Date(today).getDay() + 6) % 7)) : today;
	const count =
		step === 7
			? Math.max(4, Math.min(26, Math.ceil(days / 7) + 1))
			: Math.max(7, Math.min(range === "w3" ? 21 : 42, days));
	return Array.from({ length: count }, (_, i): Column => {
		const start = midnight(last, -(count - 1 - i) * step);
		return { key: dayKey(start), start, end: midnight(start, step) };
	});
}

export function columnAt(
	cols: readonly Column[],
	ts: number,
): Column | undefined {
	return cols.findLast((c) => ts >= c.start);
}

// ---------------------------------------------------------------- 格子图

export interface Cell {
	add: number;
	del: number;
	merges: Merge[];
}
export interface HeatRow {
	name: string;
	dir: boolean;
	total: Cell;
	/** 列的 key → 那一列 */
	at: Map<string, Cell>;
}
export interface Heat {
	rows: HeatRow[];
	/** 不分块，每列合计 */
	all: Map<string, Cell>;
	/** 由少到多四档的分界 */
	cuts: [number, number, number];
}

export const cellSize = (c: Cell): number => c.add + c.del;

export function heat(
	m: Model,
	cols: readonly Column[],
	at: string,
	fold: boolean,
): Heat {
	const rows = new Map<string, HeatRow>();
	const all = new Map<string, Cell>();
	const put = (c: Cell, h: Hit, x: Merge) => {
		c.add += h.add;
		c.del += h.del;
		if (c.merges.at(-1) !== x) c.merges.push(x);
	};
	const cellOf = (map: Map<string, Cell>, key: string): Cell => {
		let c = map.get(key);
		if (!c) {
			c = { add: 0, del: 0, merges: [] };
			map.set(key, c);
		}
		return c;
	};
	for (const x of m.merges) {
		const col = columnAt(cols, x.ts);
		if (!col) continue;
		for (const h of x.hits) {
			const path = m.files[h.file]?.path ?? "";
			if (!inside(path, at)) continue;
			const name = childOf(path, at, fold);
			let row = rows.get(name);
			if (!row) {
				row = {
					name,
					dir: false,
					total: { add: 0, del: 0, merges: [] },
					at: new Map(),
				};
				rows.set(name, row);
			}
			row.dir ||= name !== LOOSE && path !== (at ? `${at}/${name}` : name);
			put(row.total, h, x);
			put(cellOf(row.at, col.key), h, x);
			put(cellOf(all, col.key), h, x);
		}
	}
	const sizes = [...rows.values()]
		.flatMap((r) => [...r.at.values()].map(cellSize))
		.sort((a, b) => a - b);
	return {
		rows: [...rows.values()].sort(
			(a, b) => cellSize(b.total) - cellSize(a.total),
		),
		all,
		cuts: [quantile(sizes, 0.25), quantile(sizes, 0.55), quantile(sizes, 0.85)],
	};
}

export const quantile = (sorted: readonly number[], p: number): number =>
	sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * p))] ?? 0;

/** 0 = 没有改动，1–4 由少到多。 */
export const levelOf = (
	n: number,
	cuts: readonly [number, number, number],
): number =>
	n <= 0 ? 0 : n <= cuts[0] ? 1 : n <= cuts[1] ? 2 : n <= cuts[2] ? 3 : 4;

/** 一次合入在 `at` 里（给了 `row` 时只算那一块）改了多少行。 */
export function sizeIn(
	m: Model,
	x: Merge,
	at: string,
	row?: string,
): { add: number; del: number } {
	let add = 0;
	let del = 0;
	for (const h of x.hits) {
		const path = m.files[h.file]?.path ?? "";
		if (!inside(path, at)) continue;
		if (row !== undefined && childOf(path, at, row === LOOSE) !== row) continue;
		add += h.add;
		del += h.del;
	}
	return { add, del };
}

// ---------------------------------------------------------------- 代码量

const LANGUAGES: Readonly<Record<string, string>> = {
	go: "Go",
	ts: "TypeScript",
	tsx: "TypeScript",
	mts: "TypeScript",
	js: "JavaScript",
	mjs: "JavaScript",
	jsx: "JavaScript",
	vue: "Vue",
	svelte: "Svelte",
	astro: "Astro",
	html: "HTML",
	css: "CSS",
	scss: "CSS",
	md: "Markdown",
	mdx: "Markdown",
	sql: "SQL",
	json: "JSON",
	yaml: "YAML",
	yml: "YAML",
	toml: "TOML",
	py: "Python",
	rs: "Rust",
	c: "C",
	h: "C",
	cc: "C++",
	cpp: "C++",
	hpp: "C++",
	cs: "C#",
	java: "Java",
	kt: "Kotlin",
	kts: "Kotlin",
	swift: "Swift",
	dart: "Dart",
	rb: "Ruby",
	php: "PHP",
	lua: "Lua",
	sh: "Shell",
	bash: "Shell",
	ets: "ArkTS",
};
/** 归不到哪一层的都在这里 */
export const OTHER = "\u0000other";

const languageOf = (path: string): string =>
	LANGUAGES[path.slice(path.lastIndexOf(".") + 1).toLowerCase()] ?? OTHER;

export interface Growth {
	/** 每个点是那天结束时 */
	times: number[];
	/** 大的在前，`其他` 在最后 */
	layers: { key: string; values: number[] }[];
}

/** 每天结束时各层有多少行：从现在的行数往回减。 */
export function growth(
	m: Model,
	at: string,
	by: "dir" | "lang",
	fold: boolean,
	/** 至多单列几层，其余并进「其他」 */
	most = 5,
): Growth {
	const first = midnight(m.merges.at(-1)?.ts ?? m.now);
	const days = Math.round((midnight(m.now) - first) / DAY) + 1;
	const step = Math.max(1, Math.ceil(days / 120));
	const points = Math.ceil(days / step);
	const layers = new Map<string, number[]>();
	const layer = (path: string): number[] => {
		const key = by === "lang" ? languageOf(path) : childOf(path, at, fold);
		let v = layers.get(key);
		if (!v) {
			v = new Array<number>(points).fill(0);
			layers.set(key, v);
		}
		return v;
	};
	for (const f of m.files) {
		if (f.lines <= 0 || f.generated || !inside(f.path, at)) continue;
		const v = layer(f.path);
		v[points - 1] = (v[points - 1] ?? 0) + f.lines;
	}
	const now = new Map([...layers].map(([k, v]) => [k, v[points - 1] ?? 0]));
	// 先记每段的净增，再从后往前累减
	for (const v of layers.values()) v.fill(0);
	for (const x of m.merges) {
		const i = Math.max(
			0,
			Math.min(
				points - 1,
				Math.floor(Math.round((midnight(x.ts) - first) / DAY) / step),
			),
		);
		for (const h of x.hits) {
			const path = m.files[h.file]?.path ?? "";
			if (!inside(path, at)) continue;
			const v = layer(path);
			v[i] = (v[i] ?? 0) + h.add - h.del;
		}
	}
	const all = [...layers].map(([key, net]) => {
		const values = new Array<number>(points).fill(0);
		let n = now.get(key) ?? 0;
		for (let i = points - 1; i >= 0; i--) {
			values[i] = Math.max(0, n);
			n -= net[i] ?? 0;
		}
		return { key, values };
	});
	const end = (l: { values: number[] }) => l.values.at(-1) ?? 0;
	const live = all.filter((l) => end(l) > 0).sort((a, b) => end(b) - end(a));
	const top = live.filter((l) => l.key !== OTHER).slice(0, most);
	// 已经删光的层现在是 0 行，过去的行数也算进「其他」
	const rest = all.filter(
		(l) => !top.includes(l) && l.values.some((v) => v > 0),
	);
	if (rest.length)
		top.push({
			key: OTHER,
			values: Array.from({ length: points }, (_, i) =>
				rest.reduce((s, l) => s + (l.values[i] ?? 0), 0),
			),
		});
	return {
		times: Array.from({ length: points }, (_, i) =>
			midnight(first, Math.min(days - 1, i * step + step - 1)),
		),
		layers: top,
	};
}

// ---------------------------------------------------------------- 现在的构成

export interface TreeNode {
	path: string;
	dir: boolean;
	lines: number;
	files: number;
	/** 这段时间被改的次数（每个文件每次合入算一次） */
	hits: number;
	last: number;
	kids: Map<string, TreeNode>;
}

export function codeTree(m: Model, at: string, since: number): TreeNode {
	const hits = new Map<number, number>();
	for (const x of m.merges) {
		if (x.ts < since) continue;
		for (const h of x.hits) hits.set(h.file, (hits.get(h.file) ?? 0) + 1);
	}
	const node = (path: string, dir: boolean): TreeNode => ({
		path,
		dir,
		lines: 0,
		files: 0,
		hits: 0,
		last: 0,
		kids: new Map(),
	});
	const root = node(at, true);
	m.files.forEach((f, i) => {
		if (f.lines <= 0 || f.generated || !inside(f.path, at)) return;
		const segs = (at ? f.path.slice(at.length + 1) : f.path).split("/");
		let cur = root;
		const count = (n: TreeNode) => {
			n.lines += f.lines;
			n.files++;
			n.hits += hits.get(i) ?? 0;
			n.last = Math.max(n.last, f.last?.ts ?? 0);
		};
		count(root);
		segs.slice(0, 4).forEach((seg, d) => {
			let kid = cur.kids.get(seg);
			if (!kid) {
				kid = node(cur.path ? `${cur.path}/${seg}` : seg, d < segs.length - 1);
				cur.kids.set(seg, kid);
			}
			count(kid);
			cur = kid;
		});
	});
	return root;
}

/** 改动的浓淡：一个目录里文件多，次数按文件数折算。 */
export const heatOf = (n: TreeNode): number => n.hits / Math.sqrt(n.files);

export interface Box {
	x: number;
	y: number;
	w: number;
	h: number;
}

/** 矩形图：把一块面积按值切成尽量方的格子。 */
export function squarify<T>(
	items: readonly { value: number; item: T }[],
	area: Box,
): (Box & { item: T })[] {
	const out: (Box & { item: T })[] = [];
	const total = items.reduce((s, i) => s + i.value, 0);
	let { x, y, w, h } = area;
	if (total <= 0 || w <= 0 || h <= 0) return out;
	const scale = (w * h) / total;
	const queue = items
		.map((i) => ({ item: i.item, a: i.value * scale }))
		.sort((p, q) => q.a - p.a);
	let row: typeof queue = [];
	const sum = (r: typeof queue) => r.reduce((s, i) => s + i.a, 0);
	const worst = (r: typeof queue, side: number) => {
		const s = sum(r);
		return Math.max(
			...r.map((i) =>
				Math.max((side * side * i.a) / (s * s), (s * s) / (side * side * i.a)),
			),
		);
	};
	const flush = () => {
		const s = sum(row);
		if (w >= h) {
			const cw = s / h;
			let top = y;
			for (const i of row) {
				out.push({ x, y: top, w: cw, h: i.a / cw, item: i.item });
				top += i.a / cw;
			}
			x += cw;
			w -= cw;
		} else {
			const rh = s / w;
			let left = x;
			for (const i of row) {
				out.push({ x: left, y, w: i.a / rh, h: rh, item: i.item });
				left += i.a / rh;
			}
			y += rh;
			h -= rh;
		}
		row = [];
	};
	for (const i of queue) {
		const side = Math.min(w, h);
		if (row.length && worst([...row, i], side) > worst(row, side)) flush();
		row.push(i);
	}
	if (row.length) flush();
	return out;
}

// ---------------------------------------------------------------- 容易出问题

export interface Churn {
	path: string;
	/** 文件在 `files` 里的序号；目录为 -1 */
	file: number;
	/** 新的在前 */
	merges: Merge[];
	fixes: number;
	/** 同一个文件加完功能 3 天内又修的那几次 */
	quick: Set<Merge>;
}

const QUICK = 3 * DAY;

/** 刚加完功能又修：这次是修复，而且之前 3 天里同一个文件加过功能。`merges` 新的在前，`feat` 是更早那次加功能的时刻。 */
function quickFixes(merges: readonly Merge[], feat = 0): Set<Merge> {
	const out = new Set<Merge>();
	for (let i = merges.length - 1; i >= 0; i--) {
		const m = merges[i] as Merge;
		if (m.fix && m.ts - feat < QUICK) out.add(m);
		if (m.feat) feat = Math.max(feat, m.ts);
	}
	return out;
}

/** 这段时间里每个代码文件改了几次、几次是修复。文档、翻译、已经删掉的不算。 */
export function fileChurn(m: Model, since: number, at: string): Churn[] {
	const by = new Map<number, Churn>();
	/** 文件 → 这段时间之前 3 天里最近一次加功能 */
	const before = new Map<number, number>();
	for (const x of m.merges) {
		if (x.ts < since) {
			if (x.feat && x.ts > since - QUICK)
				for (const h of x.hits)
					before.set(h.file, Math.max(x.ts, before.get(h.file) ?? 0));
			continue;
		}
		for (const h of x.hits) {
			const f = m.files[h.file];
			if (!f || f.lines < 0 || f.soft || !inside(f.path, at)) continue;
			let c = by.get(h.file);
			if (!c) {
				c = {
					path: f.path,
					file: h.file,
					merges: [],
					fixes: 0,
					quick: new Set(),
				};
				by.set(h.file, c);
			}
			c.merges.push(x);
			if (x.fix) c.fixes++;
		}
	}
	for (const c of by.values())
		c.quick = quickFixes(c.merges, before.get(c.file));
	return [...by.values()];
}

/** 文件的改动归到目录：看整个仓库时归到两层，进到里面后归到下一层。 */
export function dirChurn(files: readonly Churn[], at: string): Churn[] {
	const by = new Map<string, { merges: Set<Merge>; quick: Set<Merge> }>();
	for (const f of files) {
		const segs = (at ? f.path.slice(at.length + 1) : f.path).split("/");
		if (segs.length < 2) continue;
		const own = segs.slice(0, at ? 1 : Math.min(segs.length - 1, 2)).join("/");
		const path = at ? `${at}/${own}` : own;
		let d = by.get(path);
		if (!d) {
			d = { merges: new Set(), quick: new Set() };
			by.set(path, d);
		}
		for (const x of f.merges) d.merges.add(x);
		for (const x of f.quick) d.quick.add(x);
	}
	return [...by].map(([path, d]): Churn => {
		const merges = [...d.merges].sort((a, b) => b.ts - a.ts);
		return {
			path,
			file: -1,
			merges,
			fixes: merges.filter((x) => x.fix).length,
			quick: d.quick,
		};
	});
}

export interface Pair {
	a: Churn;
	b: Churn;
	/** 同时改了两个的合入 */
	merges: Merge[];
}
export const PAIR_MIN = 8;
const PAIR_SHARE = 0.6;
/** 一次改这么多文件以上的（格式化、大改名）说明不了两个文件有关系 */
const PAIR_WIDE = 40;

const stem = (path: string): string =>
	path.replace(/(_test|\.test|\.spec|_e2e\w*)?\.\w+$/, "");

/** 总是一起改的两个文件；文件和它自己的测试不算，同一个文件至多出现在两对里。 */
export function pairs(
	m: Model,
	since: number,
	files: readonly Churn[],
): Pair[] {
	const often = new Map(
		files.filter((f) => f.merges.length >= PAIR_MIN).map((f) => [f.file, f]),
	);
	const by = new Map<string, Pair>();
	for (const x of m.merges) {
		if (x.ts < since || x.hits.length > PAIR_WIDE) continue;
		const own = x.hits
			.map((h) => often.get(h.file))
			.filter((f) => f !== undefined)
			.sort((p, q) => p.file - q.file);
		own.forEach((a, i) => {
			for (const b of own.slice(i + 1)) {
				const key = `${a.file}|${b.file}`;
				const p = by.get(key);
				if (p) p.merges.push(x);
				else by.set(key, { a, b, merges: [x] });
			}
		});
	}
	const closeness = (p: Pair) =>
		p.merges.length / (p.a.merges.length + p.b.merges.length - p.merges.length);
	const used = new Map<Churn, number>();
	return [...by.values()]
		.filter(
			(p) =>
				p.merges.length >= PAIR_MIN &&
				p.merges.length / Math.min(p.a.merges.length, p.b.merges.length) >=
					PAIR_SHARE &&
				stem(p.a.path) !== stem(p.b.path),
		)
		.sort((p, q) => closeness(q) - closeness(p))
		.filter((p) => {
			const a = used.get(p.a) ?? 0;
			const b = used.get(p.b) ?? 0;
			if (a >= 2 || b >= 2) return false;
			used.set(p.a, a + 1);
			used.set(p.b, b + 1);
			return true;
		});
}

export interface Quiet {
	path: string;
	lines: number;
	files: number;
	last: Merge;
	days: number;
}
const QUIET_DAYS = 21;
const QUIET_LINES = 300;

/** 很久没动的大块：整个目录三周没人碰，而且有 300 行以上；只列最外面的一层。 */
export function quietDirs(m: Model, at: string): Quiet[] {
	const by = new Map<string, Quiet>();
	const skip = new Set<string>();
	for (const f of m.files) {
		if (f.lines < 0 || f.generated || !inside(f.path, at)) continue;
		const segs = f.path.split("/");
		for (let d = 1; d < Math.min(segs.length, 5); d++) {
			const path = segs.slice(0, d).join("/");
			if (at && path.length <= at.length) continue;
			// 最早的合入没有列出时，没改过的文件不知道上次是哪天
			if (!f.last) {
				skip.add(path);
				continue;
			}
			const q = by.get(path);
			if (!q)
				by.set(path, {
					path,
					lines: f.lines,
					files: 1,
					last: f.last,
					days: 0,
				});
			else {
				q.lines += f.lines;
				q.files++;
				if (f.last.ts > q.last.ts) q.last = f.last;
			}
		}
	}
	const out: Quiet[] = [];
	for (const q of [...by.values()].sort(
		(a, b) => a.path.length - b.path.length,
	)) {
		q.days = Math.floor((m.now - q.last.ts) / DAY);
		if (q.days < QUIET_DAYS || q.lines < QUIET_LINES || skip.has(q.path))
			continue;
		if (/(^|\/)(testdata|fixtures|vendor|third_party)(\/|$)/.test(q.path))
			continue;
		if (!out.some((o) => inside(q.path, o.path))) out.push(q);
	}
	return out.sort((a, b) => b.lines - a.lines);
}

// ---------------------------------------------------------------- 谁在做

export interface Person {
	who: string;
	/** 最近一次合入，取头像和名字 */
	last: Merge;
	/** 哪一块 → 动过它的合入 */
	at: Map<string, Merge[]>;
}

/** 每个人在各块合入的次数；一次动了几块，每块都算。有 role 的在前，各按次数排。 */
export function peopleByArea(
	m: Model,
	merges: readonly Merge[],
	at: string,
	fold: boolean,
): Person[] {
	const by = new Map<string, Person & { n: number }>();
	for (const x of merges) {
		let p = by.get(x.who);
		if (!p) {
			p = { who: x.who, last: x, at: new Map(), n: 0 };
			by.set(x.who, p);
		}
		p.n++;
		const areas = new Set<string>();
		for (const h of x.hits) {
			const path = m.files[h.file]?.path ?? "";
			if (inside(path, at)) areas.add(childOf(path, at, fold));
		}
		for (const a of areas) {
			const list = p.at.get(a);
			if (list) list.push(x);
			else p.at.set(a, [x]);
		}
	}
	const role = (p: Person) => (p.last.commit.role ? 0 : 1);
	return [...by.values()].sort((a, b) => role(a) - role(b) || b.n - a.n);
}

/** 周一到周日、0 到 23 点，各有哪些合入。 */
export function byHour(merges: readonly Merge[]): Merge[][][] {
	const week = Array.from({ length: 7 }, () =>
		Array.from({ length: 24 }, (): Merge[] => []),
	);
	for (const x of merges) {
		const d = new Date(x.ts);
		week[(d.getDay() + 6) % 7]?.[d.getHours()]?.push(x);
	}
	return week;
}
