/**
 * mock 后端的清理分支（`/repo/cleanup*`），响应形状同 orynd（`internal/repos/cleanup.go`）。名单用假仓库的提交拼成，和分支列表
 * 无关；逐个删每个 150ms。演示的结果：第 2 个刚有了新提交，第 4 个被规则拦下，第 5、6 个头一次没有回应、重试就成；
 * 恢复第 3 个时已经有同名的分支。没有线程记录的另有 {@link LOOSE} 个，不带 `noThread` 时不删。没有名单数据的项目（托管、空仓库）回 `supported:false`。
 */
import type { Project, Schemas } from "../api/client";

type Item = Schemas["ProjectRepoCleanupItem"];
type Commit = Schemas["ProjectRepoCommit"];
type Outcome = NonNullable<Item["outcome"]>;

const STEP_MS = 150;
/** 没有线程记录的几个：地址带 `?loose=<个数>` 时按它来 */
const LOOSE = 3;
const looseCount = (): number =>
	Number(
		new URLSearchParams(globalThis.location?.search).get("loose") ?? LOOSE,
	);
const DAY = 24 * 3_600_000;

const json = (data: unknown, status = 200): Response =>
	Response.json(data, { status });
const error = (status: number, code: string, message: string): Response =>
	json({ error: { code, message } }, status);

const nameOf = (c: Commit, i: number): string =>
	`feat/${
		c.subject
			.toLowerCase()
			.replace(/[^a-z0-9]+/g, "-")
			.replace(/^-|-$/g, "") || "work"
	}-${i + 1}`;

export class MockRepoCleanup {
	private readonly items: Item[] = [];
	private readonly gone = new Set<string>();
	private readonly restored = new Set<string>();
	private running = false;
	private runs = 0;

	private readonly changed: (projectId: string) => void;

	constructor(changed: (projectId: string) => void) {
		this.changed = changed;
	}

	async handle(
		p: Project,
		rest: string,
		m: string,
		req: Request,
		commits: () => Commit[],
	): Promise<Response | null> {
		if (rest === "cleanup" && m === "GET") return json(this.list(p, commits()));
		if (rest === "cleanup/log" && m === "GET") return json(this.log());
		if (rest === "cleanup" && m === "POST")
			return this.start(
				p,
				(await req.json()) as Schemas["ProjectRepoCleanupInput"],
				commits(),
			);
		const id = /^cleanup\/log\/(\d+)\/restore$/.exec(rest)?.[1];
		return id && m === "POST" ? this.restore(p, Number(id)) : null;
	}

	private log(): Schemas["ProjectRepoCleanupLog"] {
		return { running: this.running, items: this.items };
	}

	private list(p: Project, commits: Commit[]): Schemas["ProjectRepoCleanup"] {
		if (p.hosted || commits.length === 0)
			return {
				supported: false,
				base: "main",
				canDelete: false,
				branches: [],
				noThread: [],
				kept: [],
				truncated: false,
				running: false,
				history: false,
			};
		return {
			supported: true,
			base: "main",
			canDelete: true,
			login: "can1357",
			truncated: false,
			running: this.running,
			history: this.items.length > 0,
			branches: commits
				.map((c, i) => {
					const name = nameOf(c, i);
					return {
						branch: {
							name,
							default: false,
							commit: c,
							pull: {
								number: 12 - i,
								title: c.subject,
								state: "merged" as const,
								draft: false,
								url: `https://github.com/can1357/oryn/pull/${12 - i}`,
							},
						},
						mergedAt: c.ts + i * DAY,
						restored: this.restored.has(name),
					};
				})
				.filter((b) => !this.gone.has(b.branch.name)),
			noThread: this.loose(commits),
			kept: [
				{
					reason: "used",
					branches: [
						{
							name: "feature/repo-browser",
							...(commits.find((c) => c.thread)?.thread && {
								thread: commits.find((c) => c.thread)?.thread,
							}),
						},
					],
				},
				{
					reason: "unmerged",
					branches: [{ name: "heavy/base" }, { name: "wip/old-idea" }],
				},
			],
		};
	}

	private loose(commits: Commit[]): Schemas["ProjectRepoCleanupBranch"][] {
		return Array.from({ length: looseCount() }, (_, i) => i).flatMap((i) => {
			const c = commits[(i * 3) % commits.length];
			if (!c) return [];
			const name = `${["legacy", "hotfix", "docs"][i % 3]}/${nameOf(c, i).slice(5)}`;
			if (this.gone.has(name)) return [];
			const { thread: _t, role: _r, ...rest } = c;
			const ts = c.ts - (i + 9) * 5 * DAY;
			return {
				branch: {
					name,
					default: false,
					commit: { ...rest, ts },
					pull: {
						number: 180 - i,
						title: c.subject,
						state: "merged" as const,
						draft: false,
						url: `https://github.com/can1357/oryn/pull/${180 - i}`,
					},
				},
				mergedAt: ts + DAY,
				restored: this.restored.has(name),
			};
		});
	}

	private start(
		p: Project,
		body: Schemas["ProjectRepoCleanupInput"],
		commits: Commit[],
	): Response {
		if (this.running)
			return error(409, "cleanup_running", "正在清理，等这次删完");
		const now = Date.now();
		if (body.retry) {
			const again = this.items.filter(
				(x) => x.run === body.retry && x.outcome === "offline",
			);
			if (again.length === 0)
				return error(400, "invalid_request", "没有要删的分支");
			for (const x of again) x.outcome = undefined;
			this.run(p, again, () => "done");
			return json(this.log(), 202);
		}
		const { branches, noThread } = this.list(p, commits);
		const asks = (b: Schemas["ProjectRepoCleanupBranch"]) =>
			body.branches?.find((x) => x.name === b.branch.name);
		const picked = [...branches.filter(asks), ...noThread.filter(asks)];
		if (picked.length === 0)
			return error(400, "invalid_request", "没有要删的分支");
		const run = `run-${++this.runs}`;
		const added = picked.map(
			({ branch }, i): Item => ({
				id: this.items.length + i + 1,
				run,
				branch,
				at: now,
				...(noThread.some((b) => b.branch === branch) &&
					!asks({ branch, restored: false })?.noThread && {
						outcome: "kept",
						keptReason: "no_thread",
					}),
			}),
		);
		this.items.push(...added);
		this.run(
			p,
			added.filter((x) => !x.outcome),
			(i) =>
				i === 1
					? "moved"
					: i === 3
						? "ruled"
						: i === 4 || i === 5
							? "offline"
							: "done",
		);
		return json(this.log(), 202);
	}

	private run(p: Project, items: Item[], outcomeOf: (i: number) => Outcome) {
		this.running = true;
		const step = (i: number) => {
			const it = items[i];
			if (!it) {
				this.running = false;
				this.changed(p.id);
				return;
			}
			it.outcome = outcomeOf(i);
			it.at = Date.now();
			if (it.outcome === "done") this.gone.add(it.branch.name);
			if (it.outcome === "ruled")
				it.detail =
					"Repository rule violations found: Cannot delete this branch";
			setTimeout(step, STEP_MS, i + 1);
		};
		setTimeout(step, STEP_MS, 0);
	}

	private restore(p: Project, id: number): Response {
		const it = this.items.find((x) => x.id === id && x.outcome === "done");
		if (!it) return error(404, "not_found", "没有这个删掉的分支");
		if (id === 3) it.restoreIssue = "exists";
		else {
			it.restoreIssue = undefined;
			it.restored = true;
			this.gone.delete(it.branch.name);
			this.restored.add(it.branch.name);
			this.changed(p.id);
		}
		return json(it);
	}
}
