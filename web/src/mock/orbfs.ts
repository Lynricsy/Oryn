/**
 * mock 模式的 orb 文件系统与 git 替身：每台 orb 一份内存文件树（`$HOME=/home/user`）与一组 git 假数据。
 * `MockServer.handleFetch` 开头调用 `handleOrbFetch`；非 `orbs/{id}/fs|git/*` 的请求返回 null。
 * 特例：id 以 `e4` 结尾的 orb 模拟旧版 orbd（409 `orbd_outdated`），以 `e8` 结尾的 orb 工作目录不是仓库。
 */

import type { components } from "../api/schema";
import { searchContents } from "./content-search";
import { chartBytes } from "./embeds";

type S = components["schemas"];

const HOME = "/home/user";
const REPO = `${HOME}/workspace/repo`;
/** 关联仓库的挂载目录（M53）：`<LINKED>/<挂载名>` */
const LINKED = `${HOME}/workspace/linked`;
const MAX_FILE = 512 * 1024 * 1024;

type Node =
	| { type: "dir"; mtime: number; mode: number }
	| { type: "file"; data: Uint8Array; mtime: number; mode: number };

type GitFile = S["GitFileChange"] & {
	hunk?: {
		removed: string[];
		added: string[];
		before: string[];
		after: string[];
	};
};

interface OrbFs {
	nodes: Map<string, Node>;
	workdir: string;
	git: {
		files: GitFile[];
		commits: (S["GitCommit"] & { files: GitFile[] })[];
	};
	/** 关联仓库的 git 假数据（挂载名 → 数据），第一次访问时生成 */
	linked: Map<string, OrbFs["git"]>;
	snapshots: Map<
		string,
		| { main: GitFile[]; core: GitFile[]; byAgent?: string[] }
		| S["GitSnapshotReason"]
	>;
	undos: S["TurnUndoRecord"][];
	/** 交付的那一轮 → 核对结果；`landed` 是推送过的路径（`挂载名\0路径`） */
	shipped: Map<string, S["GitTurnShipped"]>;
	landed: Set<string>;
}

const enc = new TextEncoder();
const NOW = Date.now();

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

function fail(status: number, code: string, message = code): Response {
	return json({ code, message }, status);
}

// 1×1 PNG（橙色像素）
const PIXEL_PNG = Uint8Array.from(
	atob(
		"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z/C/HgAGgwJ/lK3Q6wAAAABJRU5ErkJggg==",
	),
	(c) => c.charCodeAt(0),
);

const LOGO_SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle cx="32" cy="32" r="28" fill="#e8763a"/><circle cx="32" cy="32" r="12" fill="#fff"/></svg>\n`;

function seedFiles(): Record<string, string | Uint8Array> {
	const bin = new Uint8Array(4096);
	for (let i = 0; i < bin.length; i++) bin[i] = (i * 37) & 0xff;
	return {
		[`${HOME}/.bashrc`]: "export PS1='\\u@orb:\\w$ '\nalias ll='ls -la'\n",
		[`${HOME}/notes.txt`]: "orb 里的随手笔记。\n",
		[`${REPO}/README.md`]:
			"# Oryn\n\n为 omp 做的高级环境系统与跨平台客户端。\n\n- orb：每线程一台隔离机器\n- 终端 / 文件 / 改动面板\n",
		[`${REPO}/src/main.ts`]:
			'import { greet } from "./util";\n\nexport function main(): void {\n\tconsole.log(greet("oryn"));\n}\n\nmain();\n',
		[`${REPO}/src/util.ts`]:
			'export function greet(name: string): string {\n\treturn "hello, " + name;\n}\n',
		[`${REPO}/docs/guide.md`]: "# 指南\n\n见 README。\n",
		[`${REPO}/assets/logo.svg`]: LOGO_SVG,
		[`${REPO}/assets/pixel.png`]: PIXEL_PNG,
		[`${REPO}/data.bin`]: bin,
		[`${REPO}/docs/chart.png`]: chartBytes(),
		[`${REPO}/logs/big.log`]: Array.from(
			{ length: 60_000 },
			(_, i) =>
				`${new Date(NOW - (60_000 - i) * 1000).toISOString()} line ${i}`,
		).join("\n"),
		[`${REPO}/.gitignore`]: "node_modules/\ndist/\n",
	};
}

function change(
	path: string,
	status: GitFile["status"],
	removed: string[],
	added: string[],
	before: string[] = [],
	after: string[] = [],
): GitFile {
	return {
		path,
		status,
		staged: "none",
		binary: false,
		additions: added.length,
		deletions: removed.length,
		hunk: { removed, added, before, after },
	};
}

function patchOf({ path, oldPath, hunk }: GitFile, context: number): string {
	if (!hunk) return "";
	const { removed, added, before, after } = hunk;
	const offset = Math.max(0, before.length - context);
	const leading = before.slice(offset);
	const trailing = after.slice(0, context);
	const common = leading.length + trailing.length;
	const range = (count: number) =>
		`${offset + (count + common ? 1 : 0)},${count + common}`;
	const a = oldPath ?? path;
	return [
		`diff --git a/${a} b/${path}`,
		"index 3b18e51..a1c2d3e 100644",
		`--- a/${a}`,
		`+++ b/${path}`,
		`@@ -${range(removed.length)} +${range(added.length)} @@`,
		...leading.map((l) => ` ${l}`),
		...removed.map((l) => `-${l}`),
		...added.map((l) => `+${l}`),
		...trailing.map((l) => ` ${l}`),
		"",
	].join("\n");
}

function seedGit(): OrbFs["git"] {
	const f = (
		path: string,
		status: GitFile["status"],
		staged: GitFile["staged"],
		removed: string[],
		added: string[],
		extra: Partial<GitFile> = {},
	): GitFile => ({
		...change(path, status, removed, added),
		staged,
		...extra,
	});
	const files: GitFile[] = [
		f(
			"README.md",
			"modified",
			"full",
			["- orb：每线程一台机器"],
			["- orb：每线程一台隔离机器", "- 终端 / 文件 / 改动面板"],
		),
		{
			...change(
				"src/main.ts",
				"modified",
				["\tconsole.log(greet());"],
				['\tconsole.log(greet("oryn"));'],
				[],
				["}", "", "main();"],
			),
			staged: "partial",
		},
		f(
			"src/util.ts",
			"added",
			"none",
			[],
			[
				"export function greet(name: string): string {",
				'\treturn "hello, " + name;',
				"}",
			],
		),
		f("docs/guide.md", "renamed", "none", ["# Guide"], ["# 指南"], {
			oldPath: "docs/old-guide.md",
		}),
		f("legacy.txt", "deleted", "none", ["obsolete"], []),
		{
			path: "data.bin",
			status: "modified",
			staged: "none",
			binary: true,
		},
		f("notes/todo.md", "untracked", "none", [], ["- [ ] 冻结与唤醒验收"]),
	];
	const commits = [
		{
			sha: "9f1c2b7e4a3d5c6b7a8e9f0d1c2b3a4e5f6a7b8c",
			shortSha: "9f1c2b7",
			subject: "feat: 文件面板",
			authorName: "Oryn Agent",
			authorEmail: "agent@oryn.dev",
			ts: NOW - 40 * 60_000,
			files: [
				f("src/files.ts", "added", "none", [], ["export const files = true;"]),
			],
		},
		{
			sha: "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b",
			shortSha: "1a2b3c4",
			subject: "docs: 更新 README",
			authorName: "Lynricsy",
			authorEmail: "lyn@example.com",
			ts: NOW - 3 * 3_600_000,
			files: [f("README.md", "modified", "none", ["# oryn"], ["# Oryn"])],
		},
	];
	return { files, commits };
}

/** 关联仓库（M53）的 git 假数据：一个未推送的提交与两个未提交的文件。 */
function linkedGit(fs: OrbFs, mount: string): OrbFs["git"] {
	let git = fs.linked.get(mount);
	if (git) return git;
	git = {
		files: [
			change(
				"packages/coding-agent/src/modes/rpc/rpc-mode.ts",
				"modified",
				["\treturn { ok: true };"],
				["\treturn { ok: true, seq: session.seq };"],
			),
			change("notes/session-seq.md", "untracked", [], ["# 会话序号"]),
		],
		commits: [
			{
				sha: "7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d",
				shortSha: "7c8d9e0",
				subject: "feat(rpc): 暴露会话序号",
				authorName: "Oryn Agent",
				authorEmail: "agent@oryn.dev",
				ts: NOW - 25 * 60_000,
				files: [
					change(
						"packages/coding-agent/src/session/seq.ts",
						"added",
						[],
						["export let seq = 0;"],
					),
				],
			},
		],
	};
	fs.linked.set(mount, git);
	return git;
}

const orbs = new Map<string, OrbFs>();
/** 额外的种子文件（orb id → 相对 `$HOME` 的路径 → 内容）；`resetOrbFs` 不清它，下次建树时照放。 */
const extraSeeds = new Map<string, Record<string, string>>();

/** 给某台 orb 的文件树加种子文件（相对 `$HOME`；box 的 `apps/<app>/current/` 用）。 */
export function seedOrbFiles(
	orbId: string,
	files: Record<string, string>,
): void {
	extraSeeds.set(orbId, { ...extraSeeds.get(orbId), ...files });
	orbs.delete(orbId);
}

/** 给某台 orb 放一个克隆好的关联仓库（M53）：`~/workspace/linked/<mount>/` 下几份文件。 */
export function seedLinkedRepo(orbId: string, mount: string): void {
	const dir = `workspace/linked/${mount}`;
	seedOrbFiles(orbId, {
		[`${dir}/README.md`]: `# ${mount}\n\nOryn 的 agent 内核。\n`,
		[`${dir}/packages/coding-agent/src/modes/rpc/rpc-mode.ts`]:
			"export function hello() {\n\treturn { ok: true, seq: session.seq };\n}\n",
		[`${dir}/packages/coding-agent/src/session/seq.ts`]:
			"export let seq = 0;\n",
	});
}

/** 「回看命令」：这一轮只用 bash 改了一个较长的文件（两处改动，前后有可展开的上下文），没有工具改动记录。 */
export function seedBashSnapshot(orbId: string, turn: string): void {
	const fs = orbFs(orbId);
	const line = (n: number) => `export const option${n} = ${n * 10};`;
	const before = Array.from({ length: 60 }, (_, i) => line(i + 1));
	const file = change(
		"web/src/review/options.ts",
		"modified",
		[
			'export const retry = { limit: 3, delay: 500, label: "重试" };',
			"export const timeout = 30_000;",
		],
		[
			'export const retry = { limit: 5, delay: 800, label: "自动重试" };',
			"export const timeout = 45_000;",
			"export const jitter = true;",
		],
		before,
		Array.from({ length: 60 }, (_, i) => line(i + 61)),
	);
	fs.snapshots.set(turn, { main: [file], core: [] });
	// 工作区里也留着这处改动：改动面板能看到同一个文件
	if (!fs.git.files.some((f) => f.path === file.path)) fs.git.files.push(file);
}

/** 「回看很多」：一次改名带动的大改动，命令改的几十个文件，外加编辑工具改的两个。 */
export function seedLargeSnapshot(orbId: string, turn: string): void {
	const names =
		"Badge Button Callout Checkbox Dialog Dropdown EmptyState Field Icon Input Kbd Menu Popover Progress Radio Select Sheet Skeleton Slider Spinner Switch Table Tabs Textarea Toast Toggle Tooltip Tree".split(
			" ",
		);
	const main = [
		change(
			"web/src/theme/tokens.ts",
			"modified",
			["export const radius = 8;", "export const gap = 8;"],
			[
				"export const radius = { sm: 9, md: 12, lg: 18 };",
				"export const gap = { sm: 6, md: 8, lg: 12 };",
				"export type Radius = keyof typeof radius;",
			],
		),
		change(
			"web/src/theme/useRadius.ts",
			"added",
			[],
			[
				'import { radius, type Radius } from "./tokens";',
				"",
				"export function useRadius(size: Radius): number {",
				"\treturn radius[size];",
				"}",
			],
		),
		...names.map((n, i) =>
			change(
				`web/src/components/ui/${n}.tsx`,
				"modified",
				[`\tconst r = radius;`, ...Array(i % 4).fill("\t// 旧的圆角写法")],
				[`\tconst r = useRadius("${i % 3 ? "sm" : "md"}");`],
				[
					'import type { ComponentProps, ReactNode } from "react";',
					"",
					`export interface ${n}Props extends ComponentProps<"div"> {`,
					'\ttone?: "neutral" | "accent";',
					"}",
					"",
					`export function ${n}({ tone = "neutral", ...props }: ${n}Props): ReactNode {`,
				],
				[
					"\treturn (",
					`\t\t<div data-ui="${n.toLowerCase()}" data-tone={tone} style={{ borderRadius: r }} {...props} />`,
					"\t);",
					"}",
					...Array.from(
						{ length: 24 },
						(_, k) => `export const ${n.toLowerCase()}Size${k} = ${k * 4};`,
					),
				],
			),
		),
		{
			...change(
				"web/bun.lock",
				"modified",
				['"radii": "1.0.0"'],
				['"radii": "1.1.0"'],
			),
		},
	];
	for (const [dir, line] of [
		["theme", 'export { radius, gap, type Radius } from "./tokens";'],
		[
			"components/ui",
			`export type { ${names.map((n) => `${n}Props`).join(", ")} } from "./props";`,
		],
		["hooks", 'export { useRadius } from "../theme/useRadius";'],
	] as const)
		main.splice(
			2,
			0,
			change(
				`web/src/${dir}/index.ts`,
				"modified",
				[],
				[line],
				['export * from "./types";'],
			),
		);
	orbFs(orbId).snapshots.set(turn, {
		main,
		core: [],
		byAgent: main.map((f) => f.path).filter((f) => f !== "web/bun.lock"),
	});
}

/** 只保留该轮收拍时的净改动，后续「回看」请求不读工作区。 */
/** 记下一次交付的核对结果；推上去了的之后不再列。 */
export function seedShipped(
	orbId: string,
	turn: string,
	repos: S["GitTurnShippedRepo"][],
): void {
	const fs = orbFs(orbId);
	fs.shipped.set(turn, { repos });
	for (const r of repos)
		if (r.landed || r.pushed)
			for (const p of r.committed ?? [])
				fs.landed.add(`${r.mount ?? ""}\0${p}`);
}

export function seedReviewSnapshot(
	orbId: string,
	turn: string,
	round: number | "timeout",
): void {
	const { snapshots, nodes } = orbFs(orbId);
	if (round === "timeout") {
		snapshots.set(turn, round);
		return;
	}
	const dir = "web/src/review";
	const first = round === 1;
	const main = [
		change(
			`${dir}/a.ts`,
			"modified",
			[
				`export const version = ${first ? 0 : round};`,
				...(first ? ["export default name;"] : []),
			],
			[
				`export const version = ${round + 1};`,
				...(first ? ["export default { name };"] : []),
			],
			['export const name = "a";'],
			first ? [] : ["export default { name };"],
		),
	];
	const core: GitFile[] = [];
	if (first) {
		main.push(
			change(`${dir}/NOTES.md`, "added", [], ["# 说明", "", "回看示例。"]),
			{
				...change(
					`${dir}/c.ts`,
					"renamed",
					[],
					["export const b = a;"],
					['import a from "./a";'],
				),
				oldPath: `${dir}/b.ts`,
			},
			change(`${dir}/build.txt`, "added", [], ["ready"]),
		);
		// 没挂关联仓库的环境，轮次列表里也不会有它
		if (nodes.get(`${LINKED}/oryn-core`)?.type === "dir")
			core.push(
				change(
					"src/session.ts",
					"modified",
					["export const seq = 0;"],
					["export const seq = 1;"],
				),
			);
	}
	snapshots.set(turn, { main, core });
}

function orbFs(orbId: string): OrbFs {
	let fs = orbs.get(orbId);
	if (fs) return fs;
	const nodes = new Map<string, Node>();
	const dir = (p: string) => {
		for (
			let cur = p;
			cur.length >= HOME.length;
			cur = cur.slice(0, cur.lastIndexOf("/"))
		)
			if (!nodes.has(cur))
				nodes.set(cur, { type: "dir", mtime: NOW - 86_400_000, mode: 0o755 });
	};
	dir(HOME);
	dir(`${HOME}/.oryn`);
	const extra = Object.fromEntries(
		Object.entries(extraSeeds.get(orbId) ?? {}).map(([k, v]) => [
			`${HOME}/${k}`,
			v,
		]),
	);
	for (const [p, content] of Object.entries({ ...seedFiles(), ...extra })) {
		dir(p.slice(0, p.lastIndexOf("/")));
		nodes.set(p, {
			type: "file",
			data: typeof content === "string" ? enc.encode(content) : content,
			mtime: NOW - 3_600_000,
			mode: 0o644,
		});
	}
	fs = {
		nodes,
		workdir: orbId.endsWith("e8") ? `${HOME}/workspace` : REPO,
		git: seedGit(),
		linked: new Map(),
		snapshots: new Map(),
		shipped: new Map(),
		landed: new Set(),
		undos: [],
	};
	orbs.set(orbId, fs);
	return fs;
}

/**
 * 模拟 agent 动了工作区：`commit` 把文件提交成新的 HEAD（离开「未提交」，仍在「全部改动」里），
 * `restore` 还原到与基线一致（两个范围都没有它了）。
 */
export function settleRepoFile(
	orbId: string,
	path: string,
	how: "commit" | "restore",
	mount?: string,
): void {
	const fs = orbFs(orbId);
	const git = mount ? linkedGit(fs, mount) : fs.git;
	const files = git.files.filter((f) => f.path === path);
	git.files = git.files.filter((f) => f.path !== path);
	if (how === "restore") {
		for (const c of git.commits)
			c.files = c.files.filter((f) => f.path !== path);
		return;
	}
	const sha = mockSha(git.commits.length);
	git.commits.unshift({
		sha,
		shortSha: sha.slice(0, 7),
		subject: `chore: 提交 ${path}`,
		authorName: "Oryn Agent",
		authorEmail: "agent@oryn.dev",
		ts: NOW,
		files,
	});
}

/** 第 `n` 个模拟提交的 sha（40 位十六进制）。 */
function mockSha(n: number): string {
	return `c0${n.toString(16).padStart(38, "0")}`;
}

/** 测试用：清空全部 orb 的内存状态。 */
export function resetOrbFs(): void {
	orbs.clear();
}

function normalize(p: string): string | null {
	if (!p) return null;
	const abs =
		p === "~" ? HOME : p.startsWith("~/") ? `${HOME}/${p.slice(2)}` : p;
	if (!abs.startsWith("/")) return null;
	const out: string[] = [];
	for (const seg of abs.split("/")) {
		if (!seg || seg === ".") continue;
		if (seg === "..") out.pop();
		else out.push(seg);
	}
	return `/${out.join("/")}`;
}

function etagOf(n: Node & { type: "file" }): string {
	return `"${n.mtime * 1_000_000}-${n.data.length}"`;
}

const MIME: Record<string, string> = {
	md: "text/markdown; charset=utf-8",
	ts: "text/plain; charset=utf-8",
	txt: "text/plain; charset=utf-8",
	log: "text/plain; charset=utf-8",
	svg: "image/svg+xml",
	png: "image/png",
	bin: "application/octet-stream",
};

function isText(data: Uint8Array): boolean {
	const head = data.subarray(0, 8192);
	if (head.includes(0)) return false;
	try {
		new TextDecoder("utf-8", { fatal: true }).decode(head, { stream: true });
		return true;
	} catch {
		return false;
	}
}

function entry(path: string, n: Node, withType = false): S["FsEntry"] {
	const name = path === "/" ? "/" : path.slice(path.lastIndexOf("/") + 1);
	if (n.type === "dir")
		return { path, name, type: "dir", size: 0, mtime: n.mtime, mode: n.mode };
	const ext = name.includes(".") ? (name.split(".").pop() ?? "") : "";
	const text = isText(n.data);
	return {
		path,
		name,
		type: "file",
		size: n.data.length,
		mtime: n.mtime,
		mode: n.mode,
		etag: etagOf(n),
		...(withType
			? {
					mime: (
						MIME[ext] ??
						(text ? "text/plain; charset=utf-8" : "application/octet-stream")
					).split(";")[0],
					text,
				}
			: {}),
	};
}

function children(fs: OrbFs, dir: string): string[] {
	const prefix = dir === "/" ? "/" : `${dir}/`;
	return [...fs.nodes.keys()].filter(
		(p) =>
			p.startsWith(prefix) &&
			p !== dir &&
			!p.slice(prefix.length).includes("/"),
	);
}

/** 文件 / 改动接口的范围：普通 orb 是 `$HOME` 与 orb 的工作目录，runner 线程两者都是线程的工作目录（M11b）。 */
interface Scope {
	home: string;
	workdir: string;
}

/** 只解码选定目录中的文本；模拟 rg 跳过隐藏路径及夹具 .gitignore 中的目录。 */
function* searchFiles(
	fs: OrbFs,
	root: string,
	dir: string,
): Iterable<[string, string]> {
	const decoder = new TextDecoder();
	const ignore = fs.nodes.get(`${root}/.gitignore`);
	const ignored = new Set(
		ignore?.type === "file"
			? decoder
					.decode(ignore.data)
					.split(/\r?\n/)
					.filter((p) => p.endsWith("/"))
			: [],
	);
	const prefix = `${dir}/`;
	for (const [path, node] of fs.nodes) {
		if (node.type !== "file" || !path.startsWith(prefix)) continue;
		const relative = path.slice(root.length + 1);
		if (
			relative
				.split("/")
				.some((p) => p.startsWith(".") || ignored.has(`${p}/`)) ||
			!isText(node.data)
		)
			continue;
		yield [relative, decoder.decode(node.data)];
	}
}

async function handleFs(
	fs: OrbFs,
	scope: Scope,
	op: string,
	req: Request,
	url: URL,
): Promise<Response> {
	const m = req.method.toUpperCase();
	if (op === "roots" && m === "GET") {
		// 关联仓库（M53）：`~/workspace/linked/` 下的目录，按挂载名；runner 线程没有
		const linked =
			scope.home === HOME
				? children(fs, LINKED)
						.filter((p) => fs.nodes.get(p)?.type === "dir")
						.sort()
						.map((path) => ({
							mountName: path.slice(LINKED.length + 1),
							path,
						}))
				: [];
		return json({
			home: scope.home,
			workdir: scope.workdir,
			...(linked.length > 0 ? { linked } : {}),
		} satisfies S["FsRoots"]);
	}
	let body: Record<string, unknown> = {};
	if (m === "POST") {
		try {
			body = (await req.json()) as Record<string, unknown>;
		} catch {
			return fail(400, "invalid_request");
		}
	}
	const resolve = (raw: unknown, mutate: boolean): string | Response => {
		const p = normalize(typeof raw === "string" ? raw : "");
		if (!p) return fail(400, "invalid_path");
		if (p !== scope.home && !p.startsWith(`${scope.home}/`))
			return fail(403, "outside_home");
		if (
			mutate &&
			(p === scope.home ||
				p === `${HOME}/.oryn` ||
				p.startsWith(`${HOME}/.oryn/`))
		)
			return fail(403, "protected_path");
		return p;
	};
	const qpath = url.searchParams.get("path");

	if (op === "search" && m === "GET") {
		const q = url.searchParams;
		const mount = q.get("mount");
		const base = q.get("root");
		if (mount && (base || !/^[a-z0-9][a-z0-9._-]{0,39}$/.test(mount)))
			return fail(400, "invalid_request");
		const raw = mount ? `${LINKED}/${mount}` : base || scope.workdir;
		if (raw.includes("\0") || raw.length > 4096)
			return fail(400, "invalid_path");
		const root = resolve(raw, false);
		if (typeof root !== "string") return root;
		if (
			qpath &&
			(qpath.length > 4096 ||
				qpath.startsWith("/") ||
				qpath.includes("\0") ||
				qpath.includes("\\") ||
				qpath.split("/").includes(".."))
		)
			return fail(400, "invalid_path");
		const dir = qpath ? normalize(`${root}/${qpath}`) : root;
		if (!dir || (qpath && dir === root)) return fail(400, "invalid_path");
		const node = fs.nodes.get(dir);
		if (!node) return fail(404, "not_found");
		if (node.type !== "dir") return fail(400, "invalid_path");
		return searchContents(req, q, searchFiles(fs, root, dir));
	}
	if (op === "list" && m === "GET") {
		const p = resolve(qpath, false);
		if (typeof p !== "string") return p;
		const n = fs.nodes.get(p);
		if (!n) return fail(404, "not_found");
		if (n.type !== "dir") return fail(409, "not_a_directory");
		const entries = children(fs, p)
			.map((c) => entry(c, fs.nodes.get(c) as Node))
			.sort((a, b) =>
				a.type !== b.type
					? a.type === "dir"
						? -1
						: 1
					: a.name.localeCompare(b.name, undefined, { sensitivity: "base" }),
			);
		return json({ path: p, entries, truncated: false });
	}
	if (op === "stat" && m === "GET") {
		const p = resolve(qpath, false);
		if (typeof p !== "string") return p;
		const n = fs.nodes.get(p);
		return n ? json(entry(p, n, true)) : fail(404, "not_found");
	}
	if (op === "file" && m === "GET") {
		const p = resolve(qpath, false);
		if (typeof p !== "string") return p;
		const n = fs.nodes.get(p);
		if (!n) return fail(404, "not_found");
		if (n.type === "dir") return fail(409, "is_a_directory");
		const headers: Record<string, string> = {
			"Content-Type": "application/octet-stream",
			ETag: etagOf(n),
			"Content-Disposition": `attachment; filename*=UTF-8''${encodeURIComponent(p.slice(p.lastIndexOf("/") + 1))}`,
		};
		const range = /^bytes=(\d+)-(\d*)$/.exec(req.headers.get("Range") ?? "");
		if (range) {
			const size = n.data.length;
			const start = Number(range[1]);
			const end = Math.min(range[2] ? Number(range[2]) : size - 1, size - 1);
			if (start >= size) return new Response(null, { status: 416, headers });
			return new Response(n.data.slice(start, end + 1), {
				status: 206,
				headers: {
					...headers,
					"Content-Range": `bytes ${start}-${end}/${size}`,
				},
			});
		}
		return new Response(n.data.slice(), { status: 200, headers });
	}
	if (op === "file" && m === "PUT") {
		const p = resolve(qpath, true);
		if (typeof p !== "string") return p;
		const parent = fs.nodes.get(p.slice(0, p.lastIndexOf("/")) || "/");
		if (parent?.type !== "dir") return fail(409, "not_a_directory", "parent");
		const cur = fs.nodes.get(p);
		if (cur?.type === "dir") return fail(409, "is_a_directory");
		if (cur && url.searchParams.get("overwrite") === "false")
			return fail(409, "exists");
		const ifMatch = req.headers.get("If-Match");
		if (ifMatch && (!cur || etagOf(cur) !== ifMatch))
			return fail(412, "modified");
		const data = new Uint8Array(await req.arrayBuffer());
		if (data.length > MAX_FILE) return fail(413, "too_large");
		const n: Node = {
			type: "file",
			data,
			mtime: Math.max(Date.now(), (cur?.mtime ?? 0) + 1),
			mode: cur?.mode ?? 0o644,
		};
		fs.nodes.set(p, n);
		return json(entry(p, n));
	}
	if (op === "mkdir" && m === "POST") {
		const p = resolve(body.path, true);
		if (typeof p !== "string") return p;
		const cur = fs.nodes.get(p);
		if (cur && cur.type !== "dir") return fail(409, "exists");
		for (
			let c = p;
			c.length > HOME.length;
			c = c.slice(0, c.lastIndexOf("/"))
		) {
			const n = fs.nodes.get(c);
			if (n && n.type !== "dir") return fail(409, "not_a_directory");
			if (!n) fs.nodes.set(c, { type: "dir", mtime: Date.now(), mode: 0o755 });
		}
		return json(entry(p, fs.nodes.get(p) as Node));
	}
	if (op === "rename" && m === "POST") {
		const from = resolve(body.from, true);
		if (typeof from !== "string") return from;
		const to = resolve(body.to, true);
		if (typeof to !== "string") return to;
		if (from === scope.workdir) return fail(403, "protected_path");
		if (!fs.nodes.has(from)) return fail(404, "not_found");
		if (fs.nodes.has(to) && body.overwrite !== true) return fail(409, "exists");
		if (!fs.nodes.has(to.slice(0, to.lastIndexOf("/"))))
			return fail(409, "not_a_directory");
		for (const [k, v] of [...fs.nodes]) {
			if (k === from || k.startsWith(`${from}/`)) {
				fs.nodes.delete(k);
				fs.nodes.set(to + k.slice(from.length), v);
			}
		}
		return json(entry(to, fs.nodes.get(to) as Node));
	}
	if (op === "delete" && m === "POST") {
		const p = resolve(body.path, true);
		if (typeof p !== "string") return p;
		if (p === scope.workdir) return fail(403, "protected_path");
		for (const k of [...fs.nodes.keys()])
			if (k === p || k.startsWith(`${p}/`)) fs.nodes.delete(k);
		return new Response(null, { status: 204 });
	}
	return fail(404, "not_found", `mock: ${m} fs/${op}`);
}

/**
 * 与 orbd 一致：重命名的文件只给新路径（不带 `oldPath`）时做不了重命名检测，diff 是新路径的纯新增
 * （原 patch 里的新增行与上下文行），旧侧没有任何行。
 */
function addedOnly({ path, hunk }: GitFile): string {
	if (!hunk) return "";
	const lines = [...hunk.before, ...hunk.added, ...hunk.after].map(
		(l) => `+${l}`,
	);
	return [
		`diff --git a/${path} b/${path}`,
		"new file mode 100644",
		"index 0000000..a1c2d3e",
		"--- /dev/null",
		`+++ b/${path}`,
		`@@ -0,0 +1,${lines.length} @@`,
		...lines,
		"",
	].join("\n");
}

/** 模拟内容版本：工作区随 fs/file 的写入变化，提交及仅存在于 Git 夹具的文件使用固定内容。 */
function contentVersion(
	fs: OrbFs,
	repo: string,
	file: GitFile,
	commit: boolean,
): string | undefined {
	if (file.status === "deleted") return undefined;
	const node = commit ? undefined : fs.nodes.get(`${repo}/${file.path}`);
	const hunk = file.hunk;
	const data =
		node?.type === "file"
			? node.data
			: enc.encode(
					hunk ? [...hunk.before, ...hunk.added, ...hunk.after].join("\n") : "",
				);
	let h = 0x811c9dc5;
	for (const b of data) h = Math.imul(h ^ b, 0x01000193);
	return `mock-${(h >>> 0).toString(16)}`;
}

async function handleGit(
	fs: OrbFs,
	scope: Scope,
	op: string,
	req: Request,
	url: URL,
): Promise<Response> {
	const m = req.method.toUpperCase();
	// 暂存类请求的仓库参数在请求体里，其余在查询串里
	const body =
		m === "POST" ? ((await req.json()) as S["GitPathsRequest"]) : undefined;
	const root = body ? (body.root ?? null) : url.searchParams.get("root");
	const mount = body ? (body.mount ?? null) : url.searchParams.get("mount");
	if (root !== null && mount !== null)
		return fail(400, "invalid_request", "root and mount are exclusive");
	const q = url.searchParams;
	const rawContext = q.get("context") ?? "3";
	const context = Number(rawContext);
	if (
		(op === "diff" || op === "snapshot-diff") &&
		(!/^\d+$/.test(rawContext) || context > 200)
	)
		return fail(400, "invalid_request", "context");
	let repoDir = REPO;
	let git = fs.git;
	let branch = "oryn/files-panel";
	let base: S["GitBase"] = {
		name: "main",
		ref: "refs/remotes/origin/main",
		mergeBase: "0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e",
		approximate: false,
	};
	// 关联仓库（M53）：`$HOME/workspace/linked/<mount>`，基线是控制面注入的关联项目基线（mock 固定 oryn）；
	// 目录不存在时与「不是仓库」相同
	if (mount !== null) {
		repoDir = `${LINKED}/${mount}`;
		if (fs.nodes.get(repoDir)?.type !== "dir") {
			if (op === "snapshot-diff")
				return json({ available: false, reason: "missing" });
			return op === "status"
				? json({
						repo: false,
						scope: "all",
						files: [],
						truncated: false,
					} satisfies S["GitStatus"])
				: fail(409, "not_a_repo");
		}
		git = linkedGit(fs, mount);
		branch = "oryn/session-seq";
		base = {
			name: "oryn",
			ref: "refs/remotes/origin/oryn",
			mergeBase: "5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f",
			approximate: false,
		};
	}
	const inRepo = (r: string | null | undefined) => {
		if (mount !== null) return true;
		const p = normalize(r ?? scope.workdir);
		return p !== null && (p === REPO || p.startsWith(`${REPO}/`));
	};
	const fileChange = (file: GitFile, frozen: boolean, light = false) => {
		const { hunk: _hunk, ...item } = file;
		if (!light || frozen)
			item.contentVersion = contentVersion(fs, repoDir, file, frozen);
		return item;
	};
	const fileDiff = (
		path: string,
		files: GitFile[],
		frozen: boolean,
	): S["GitFileDiff"] => {
		const file = files.find((f) => f.path === path);
		if (!file) return { path, kind: "text", patch: "", truncated: false };
		const renamed =
			file.oldPath !== undefined && q.get("oldPath") === file.oldPath;
		return {
			path,
			oldPath: renamed ? file.oldPath : undefined,
			contentVersion: contentVersion(fs, repoDir, file, frozen),
			kind: file.binary ? "binary" : "text",
			patch:
				file.oldPath !== undefined && !renamed
					? addedOnly(file)
					: patchOf(file, context),
			truncated: false,
		};
	};
	if (op === "snapshot-diff" && m === "GET") {
		const turn = q.get("turn");
		const path = q.get("path");
		const oldPath = q.get("oldPath");
		if (!turn || !/^[a-zA-Z0-9_-]{1,128}$/.test(turn))
			return fail(400, "invalid_request", "turn");
		if (
			(oldPath !== null && path === null) ||
			[path, oldPath].some(
				(p) =>
					p !== null &&
					(!p ||
						p.startsWith("/") ||
						p.includes("\0") ||
						p.split("/").includes("..")),
			)
		)
			return fail(400, "invalid_request", "path");
		const saved = inRepo(root) ? fs.snapshots.get(turn) : undefined;
		if (!saved || typeof saved === "string")
			return json({
				available: false,
				reason: saved ?? "missing",
			} satisfies S["GitSnapshotDiff"]);
		const files =
			mount === null ? saved.main : mount === "oryn-core" ? saved.core : [];
		return json({
			available: true,
			...(path
				? { diff: fileDiff(path, files, true) }
				: {
						files: files.map((f) => fileChange(f, true)),
						byAgent: saved.byAgent,
						truncated: false,
					}),
		} satisfies S["GitSnapshotDiff"]);
	}
	if (op === "status" && m === "GET") {
		if (!inRepo(root))
			return json({
				repo: false,
				candidates: [REPO],
				scope: "all",
				files: [],
				truncated: false,
			} satisfies S["GitStatus"]);
		const scope = (url.searchParams.get("scope") ?? "all") as S["GitScope"];
		let files: GitFile[];
		if (scope === "commit") {
			const c = git.commits.find((x) =>
				x.sha.startsWith(url.searchParams.get("commit") ?? "-"),
			);
			if (!c) return fail(500, "git_failed", "unknown commit");
			files = c.files;
		} else if (scope === "uncommitted") files = git.files;
		else files = [...git.commits.flatMap((c) => c.files), ...git.files];
		const byPath = new Map(files.map((f) => [f.path, f]));
		const light = ["1", "true"].includes(url.searchParams.get("light") ?? "");
		return json({
			repo: true,
			root: repoDir,
			branch,
			head: git.commits[0]?.sha,
			base,
			scope,
			files: [...byPath.values()].map((f) =>
				fileChange(f, scope === "commit", light),
			),
			truncated: false,
		} satisfies S["GitStatus"]);
	}
	if (!inRepo(root) && op !== "commits") return fail(409, "not_a_repo");
	if (op === "diff" && m === "GET") {
		const path = url.searchParams.get("path") ?? "";
		const scope = url.searchParams.get("scope");
		const pool =
			scope === "commit"
				? (git.commits.find((c) =>
						c.sha.startsWith(url.searchParams.get("commit") ?? "-"),
					)?.files ?? [])
				: scope === "uncommitted"
					? git.files
					: [...git.files, ...git.commits.flatMap((c) => c.files)];
		return json(fileDiff(path, pool, scope === "commit"));
	}
	if (op === "commits" && m === "GET") {
		if (!inRepo(root)) return fail(409, "not_a_repo");
		return json({
			commits: git.commits.map(({ files: _f, ...c }) => c),
			truncated: false,
		} satisfies S["GitCommitList"]);
	}
	if ((op === "stage" || op === "unstage") && body) {
		for (const f of git.files)
			if (body.paths.includes(f.path))
				f.staged = op === "stage" ? "full" : "none";
		return new Response(null, { status: 204 });
	}
	return fail(404, "not_found", `mock: ${m} git/${op}`);
}

/**
 * 撤回一轮的文件改动：只改「撤过哪些」的记录，不改模拟工作区。后面的轮次又改过同一个文件（且没有一起撤）算冲突。
 */
async function handleTurnUndo(
	fs: OrbFs,
	op: string,
	req: Request,
	url: URL,
): Promise<Response> {
	const all = [...fs.snapshots].map(([turn, saved]) => ({ turn, saved }));
	const undoneIn = (turn: string, mount: string | undefined, path: string) =>
		fs.undos.some((u) =>
			u.repos.some(
				(r) =>
					r.mount === mount &&
					r.files.some((f) => f.path === path && f.turns.includes(turn)),
			),
		);
	const token = JSON.stringify([fs.undos.map((u) => u.id), all.length]);
	const preview = (turns: string[]): S["TurnUndoPreview"] => {
		const repo = (mount: string | undefined, root: string) => {
			const items = new Map<string, S["TurnUndoItem"]>();
			const unavailable: S["TurnUndoMissingTurn"][] = [];
			for (const [i, { turn, saved }] of all.entries()) {
				if (!turns.includes(turn)) continue;
				if (typeof saved === "string") {
					unavailable.push({ turn, reason: saved });
					continue;
				}
				for (const f of mount ? saved.core : saved.main) {
					const later = all
						.slice(i + 1)
						.some(
							(x) =>
								!turns.includes(x.turn) &&
								typeof x.saved !== "string" &&
								(mount ? x.saved.core : x.saved.main).some(
									(y) => y.path === f.path,
								) &&
								!undoneIn(x.turn, mount, f.path),
						);
					items.set(f.path, {
						file: {
							path: f.path,
							oldPath: f.oldPath,
							action:
								f.status === "added"
									? "delete"
									: f.status === "deleted"
										? "create"
										: f.status === "renamed"
											? "rename"
											: "modify",
							paths: f.oldPath ? [f.path, f.oldPath] : [f.path],
							turns: [...(items.get(f.path)?.file.turns ?? []), turn],
						},
						status: undoneIn(turn, mount, f.path)
							? "done"
							: later
								? "conflict"
								: "ready",
						merged: false,
						saved: false,
						byAgent: saved.byAgent?.includes(f.path),
						end: "end",
					});
				}
			}
			return {
				mount,
				root,
				unavailable,
				mixed: false,
				items: [...items.values()],
				now: "now",
				target: "target",
			};
		};
		const core = repo("oryn-core", `${LINKED}/oryn-core`);
		return {
			token,
			repos: [repo(undefined, REPO), ...(core.items.length ? [core] : [])],
		};
	};
	const counted = (turn: string, files: GitFile[]): S["GitTurnRepo"] =>
		files.length && url.searchParams.getAll("lines").includes(turn)
			? {
					files: files.length,
					additions: files.reduce((n, f) => n + (f.additions ?? 0), 0),
					deletions: files.reduce((n, f) => n + (f.deletions ?? 0), 0),
					paths: files.slice(0, 3).map((f) => f.path),
				}
			: { files: files.length };
	if (op === "turns")
		return json({
			turns: url.searchParams.get("undos")
				? []
				: all.map(({ turn, saved }) => ({
						turn,
						repos:
							typeof saved === "string"
								? [{ files: 0, reason: saved }]
								: [
										counted(turn, saved.main),
										...(saved.core.length
											? [{ mount: "oryn-core", ...counted(turn, saved.core) }]
											: []),
									],
					})),
			undos: fs.undos,
		} satisfies S["GitTurnList"]);
	if (op === "turn-ship") {
		const at = all.findIndex((x) => x.turn === url.searchParams.get("turn"));
		const saved = all[at]?.saved;
		const repo = (
			mount: string | undefined,
			key: "main" | "core",
		): S["GitTurnShipRepo"][] => {
			if (!saved || typeof saved === "string" || saved[key].length === 0)
				return [];
			const before = all
				.slice(0, at)
				.flatMap((x) => (typeof x.saved === "string" ? [] : x.saved[key]))
				.map((f) => f.path);
			const ahead = mount ? 0 : fs.git.commits.length;
			return [
				{
					mount,
					branch: mount ? "oryn" : "oryn/session-seq",
					base: {
						name: mount ? "oryn" : "main",
						ref: `refs/remotes/origin/${mount ? "oryn" : "main"}`,
						mergeBase: "0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e",
						approximate: false,
					},
					ahead,
					beyond: ahead,
					unsure: false,
					mixed: false,
					files: saved[key].flatMap((f) =>
						[f.path, ...(f.oldPath ? [f.oldPath] : [])].map((path) => {
							const landed = fs.landed.has(`${mount ?? ""}\0${path}`);
							return {
								path,
								state: landed ? ("landed" as const) : ("to_commit" as const),
								earlier: !landed && before.includes(path),
							};
						}),
					),
				},
			];
		};
		return json({
			repos: [...repo(undefined, "main"), ...repo("oryn-core", "core")],
		} satisfies S["GitTurnShip"]);
	}
	if (op === "turn-shipped")
		return json(
			fs.shipped.get(url.searchParams.get("turn") ?? "") ??
				({ repos: [] } satisfies S["GitTurnShipped"]),
		);
	if (op === "turn-undo/preview")
		return json(
			preview(((await req.json()) as S["TurnUndoPreviewRequest"]).turns),
		);
	if (op === "turn-undo/diff") {
		const q = url.searchParams;
		const path = q.get("path") ?? "";
		const files = all.flatMap(({ saved }) =>
			typeof saved === "string" ? [] : [...saved.main, ...saved.core],
		);
		const file = files.findLast((f) => f.path === path || f.oldPath === path);
		const back = q.get("to") === "target";
		const { removed = [], added = [], ...rest } = file?.hunk ?? {};
		return json({
			path,
			kind: "text",
			patch: file
				? patchOf(
						{
							...file,
							hunk: {
								before: [],
								after: [],
								...rest,
								removed: back ? added : removed,
								added: back ? removed : added,
							},
						},
						Number(q.get("context") ?? 3),
					)
				: "",
			truncated: false,
		} satisfies S["GitFileDiff"]);
	}
	if (op === "turn-undo") {
		const body = (await req.json()) as S["TurnUndoRequest"];
		if (body.token !== token)
			return fail(409, "turn_undo_stale", "the workspace changed");
		const rec: S["TurnUndoRecord"] = {
			id: `undo${fs.undos.length + 1}_${Date.now().toString(36)}`,
			at: Date.now(),
			turns: body.turns,
			repos: preview(body.turns).repos.flatMap((r) => {
				const paths = body.select.find((x) => x.mount === r.mount)?.paths ?? [];
				const files = r.items
					.map((x) => x.file)
					.filter((f) => paths.includes(f.path));
				return files.length > 0 ? [{ mount: r.mount, files }] : [];
			}),
		};
		fs.undos.push(rec);
		return json(rec);
	}
	const { id } = (await req.json()) as { id: string };
	const rec = fs.undos.find((u) => u.id === id);
	if (!rec) return fail(404, "not_found", "undo");
	fs.undos = fs.undos.filter((u) => u !== rec);
	return json({
		restored: rec.repos.reduce((n, r) => n + r.files.length, 0),
		kept: [],
	} satisfies S["TurnUndoRestoreResult"]);
}

const ROUTE =
	/^\/api\/v1\/orbs\/([^/]+)\/(fs|git)\/([a-z-]+|turn-undo\/[a-z]+)$/;

/**
 * 线程决定的范围：runner 的 orb（M11b）给 `cwd`（家目录与工作目录都是它；缺 `thread` 等错误直接给 Response）；
 * box 线程（M23）给 `workdir`（`$HOME` 不变，工作目录换成线程的 cwd，`~` 开头照展开；目录不存在时退回缺省，同 orbd）；
 * 普通 orb 返回 undefined（范围照旧）。
 */
export type RunnerScope = (
	orbId: string,
	threadId: string | null,
) => { cwd: string } | { workdir: string } | Response | undefined;

/** orb 文件 / git 接口的 mock 应答；其它请求返回 null。 */
export async function handleOrbFetch(
	req: Request,
	runnerScope?: RunnerScope,
): Promise<Response | null> {
	const url = new URL(
		req.url,
		globalThis.location?.origin ?? "http://localhost",
	);
	const match = ROUTE.exec(url.pathname);
	if (!match) return null;
	const [, rawId = "", area, op = ""] = match;
	const orbId = decodeURIComponent(rawId);
	if (orbId.endsWith("e4"))
		return fail(409, "orbd_outdated", "orbd does not support fs/git");
	const runner = runnerScope?.(orbId, url.searchParams.get("thread"));
	if (runner instanceof Response) return runner;
	const fs = orbFs(orbId);
	const boxDir =
		runner && "workdir" in runner ? normalize(runner.workdir) : null;
	const scope: Scope =
		runner && "cwd" in runner
			? { home: runner.cwd, workdir: runner.cwd }
			: {
					home: HOME,
					workdir:
						boxDir && fs.nodes.get(boxDir)?.type === "dir"
							? boxDir
							: fs.workdir,
				};
	if (area === "git" && (op === "turns" || op.startsWith("turn-")))
		return handleTurnUndo(fs, op, req, url);
	return area === "fs"
		? handleFs(fs, scope, op, req, url)
		: handleGit(fs, scope, op, req, url);
}
