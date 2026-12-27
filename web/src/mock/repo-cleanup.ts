/**
 * mock 后端的清理分支（`/repo/cleanup*`），响应形状同 orynd（`internal/repos/cleanup.go`）。名单用假仓库的提交拼成，和分支列表
 * 无关；逐个删每个 150ms。演示的结果：第 2 个刚有了新提交，第 4 个被规则拦下，第 5、6 个头一次没有回应、重试就成；
 * 恢复第 3 个时已经有同名的分支。没有名单数据的项目（托管、空仓库）回 `supported:false`。
 */
import type { Project, Schemas } from "../api/client";

type Item = Schemas["ProjectRepoCleanupItem"];
type Commit = Schemas["ProjectRepoCommit"];
type Outcome = NonNullable<Item["outcome"]>;

const STEP_MS = 150;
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
								number: 30 - i,
								title: c.subject,
								state: "merged" as const,
								draft: false,
								url: `https://github.com/can1357/oryn/pull/${30 - i}`,
							},
						},
						mergedAt: c.ts + i * DAY,
						restored: this.restored.has(name),
					};
				})
				.filter((b) => !this.gone.has(b.branch.name)),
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
		const can = this.list(p, commits).branches;
		const picked = can.filter((b) =>
			body.branches?.some((x) => x.name === b.branch.name),
		);
		if (picked.length === 0)
			return error(400, "invalid_request", "没有要删的分支");
		const run = `run-${++this.runs}`;
		const added = picked.map(
			({ branch }, i): Item => ({
				id: this.items.length + i + 1,
				run,
				branch,
				at: now,
			}),
		);
		this.items.push(...added);
		this.run(p, added, (i) =>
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
		if (id === 3 && !it.restoreIssue) it.restoreIssue = "exists";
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
