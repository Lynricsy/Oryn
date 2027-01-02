/**
 * 没推送的代码的留存（`GET threads/{id}/kept-code` 等）。
 * `localStorage["oryn.mock.keptCode"]`：缺省只有现在环境的一份；`back` 换过环境、全部放回；`choose` 有一个仓库要选；
 * `cleared` 同 `choose`，但冲突后来没了；`failed` 有一个没放回；`base` 依赖的提交取不到；`list_failed` 删除确认的名单读不到，`many<份数>` 名单有这么多份、读得慢；其它值当作「还没存好」的原因（`unreachable`、`outdated`、`disk_full`、`failed_save`）。
 */
import type { Schemas } from "../api/client";

type Repo = Schemas["KeptCodeRepo"];

const PATCH =
	"diff --git a/src/login.ts b/src/login.ts\n--- a/src/login.ts\n+++ b/src/login.ts\n@@ -1,3 +1,4 @@\n export function login() {\n-  return null;\n+  const user = load();\n+  return user;\n }\n";

function repo(id: string, path: string, current: boolean): Repo {
	return {
		id,
		current,
		savedAt: Date.now() - 12 * 60_000,
		bytes: 48_213,
		turn: {
			threadId: "T-mock",
			seq: 42,
			text: "把登录页的表单校验改成实时提示",
		},
		repo: {
			path,
			tag: "t",
			clean: false,
			branch: "feat/login",
			commits: [
				{
					sha: "8d1f0c2ab3e94f0f8a1c55e2b7d9a0c4e6f81234",
					subject: "feat(login): 实时校验",
				},
				{
					sha: "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
					subject: "test(login): 补用例",
				},
			],
			commitCount: 2,
			changes: [
				{ path: "src/login.ts", status: "modified" },
				{ path: "src/login.css", status: "added" },
			],
			changeCount: 2,
			skipped: [
				{ path: ".env", reason: "ignored" },
				{ path: "node_modules/", reason: "ignored" },
			],
			skippedCount: 2,
			refs: [],
			bases: [],
			lfs: [],
		},
	};
}

export class MockKeptCode {
	private data: Schemas["KeptCode"] | null = null;

	private load(): Schemas["KeptCode"] {
		if (this.data) return this.data;
		const scene = localStorage.getItem("oryn.mock.keptCode");
		const main = repo("kpr_1", "workspace/repo", !scene);
		const other = repo("kpr_2", "workspace/linked/site", false);
		const back: Repo["result"] = {
			state: "restored",
			branch: "feat/login",
			changes: main.repo.changes,
			changeCount: 2,
		};
		const by: Record<string, Repo[]> = {
			back: [{ ...main, result: back }],
			choose: [
				{ ...main, result: back },
				{
					...other,
					result: {
						state: "choose",
						reason: "remote_ahead",
						inPlace: false,
						theirs: [
							{
								sha: "ffee00112233445566778899aabbccddeeff0011",
								subject: "fix: 修正登录跳转",
							},
						],
						changes: [
							{ path: "src/login.ts", status: "modified", both: true },
							{ path: "src/login.css", status: "added" },
						],
						changeCount: 2,
					},
				},
			],
			failed: [
				{
					...main,
					result: { state: "failed", code: "internal", detail: "disk full" },
				},
			],
			base: [
				{
					...main,
					result: {
						state: "failed",
						code: "keep_base_missing",
						detail: "commits this copy builds on are no longer available",
					},
				},
			],
		};
		const repos = by[scene === "cleared" ? "choose" : (scene ?? "")];
		this.data = {
			enabled: true,
			repos: repos ?? [{ ...main, current: true }],
			...(scene && !/^(list_failed|many\d+)$/.test(scene) && !repos
				? {
						pending: (scene === "failed_save"
							? "failed"
							: scene) as Schemas["KeptCode"]["pending"],
					}
				: {}),
		};
		return this.data;
	}

	async handle(
		m: string,
		p: string,
		body: () => Promise<unknown>,
	): Promise<Response | null> {
		const many = Number(
			/^many(\d+)$/.exec(
				localStorage.getItem("oryn.mock.keptCode") ?? "",
			)?.[1] ?? 0,
		);
		if (/^projects\/[^/]+\/kept-code\/list$/.test(p)) {
			const scene = localStorage.getItem("oryn.mock.keptCode");
			// 慢一点，看得到读的时候
			if (many || scene === "list_failed")
				await new Promise((r) => setTimeout(r, 1500));
			if (scene === "list_failed")
				return Response.json(
					{ code: "internal", message: "list failed" },
					{ status: 500 },
				);
			const ago = (min: number) => Date.now() - min * 60_000;
			const two: Schemas["KeptCodeItem"][] = [
				{
					id: "kpr_left",
					path: "workspace/repo",
					branch: "fix/reconnect",
					commitCount: 5,
					changeCount: 1,
					savedAt: ago(6 * 24 * 60),
					onlyCopy: true,
					thread: {
						id: "T-mock-left",
						title: "重构 WebSocket 重连与 afterSeq 补齐",
						agentRole: "reviewer",
					},
				},
				{
					id: "kpr_here",
					path: "workspace/repo",
					branch: "feat/login",
					commitCount: 2,
					changeCount: 2,
					savedAt: ago(12),
					onlyCopy: false,
					thread: {
						id: "T-mock",
						title: "共用 orb 试另一种退避策略",
						modelRole: "smol",
					},
				},
			];
			const items = Array.from({ length: Math.min(many || 2, 50) }, (_, i) => ({
				...(two[i === 0 ? 0 : 1] as Schemas["KeptCodeItem"]),
				id: `kpr_${i}`,
			}));
			return Response.json({
				items: this.load().repos.length ? items : [],
				more: Math.max(0, many - 50),
				moreOnlyCopy: many > 50 ? 3 : 0,
			} satisfies Schemas["KeptCodeList"]);
		}
		if (/^projects\/[^/]+\/kept-code$/.test(p)) {
			if (m === "DELETE") {
				this.data = { enabled: true, repos: [] };
				return new Response(null, { status: 204 });
			}
			const { repos } = this.load();
			return Response.json({
				repos: repos.length && (many || repos.length),
				bytes: repos.reduce((n, r) => n + r.bytes, 0),
			});
		}
		const hit = /^threads\/[^/]+\/kept-code(?:\/([^/]+)(\/restore)?)?$/.exec(p);
		if (!hit) return null;
		const data = this.load();
		if (!hit[1]) return Response.json(data);
		const item = data.repos.find((r) => r.id === hit[1]);
		if (!item)
			return Response.json(
				{ code: "not_found", message: "no such copy" },
				{ status: 404 },
			);
		if (!hit[2]) {
			this.data = { ...data, repos: data.repos.filter((r) => r !== item) };
			return new Response(null, { status: 204 });
		}
		const { mode } = (await body()) as {
			mode: Schemas["KeptRestoreMode"];
		};
		if (item.result?.state === "choose") {
			const cleared = localStorage.getItem("oryn.mock.keptCode") === "cleared";
			if (mode === "compare" && cleared)
				return Response.json({
					state: "ready",
					changes: item.repo.changes,
					changeCount: 2,
					patch: PATCH,
				} satisfies Schemas["KeptRestoreResult"]);
			if (mode === "compare" || (mode === "auto" && !cleared))
				return Response.json({ ...item.result, patch: PATCH });
		}
		const result: Schemas["KeptRestoreResult"] = {
			state: "restored",
			branch: mode === "branch" ? "restored/feat/login" : "feat/login",
			changes: item.repo.changes,
			changeCount: 2,
		};
		this.data = {
			...data,
			repos: data.repos.map((r) => (r === item ? { ...r, result } : r)),
		};
		return Response.json(result);
	}
}
