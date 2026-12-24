/**
 * orb 里改过的全局配置的留底（`GET threads/{id}/config-copies` 等）。
 * `localStorage["oryn.mock.configCopies"]`：缺省没有；`"seen"` 已看过；`"unsaved"` 另有没能留底的；其它非空值为刚换过。
 * 应用到全局或项目只记下结果，不改 mock 里的设置；`config.yml` 有一处冲突、一处密钥，撤回它时会遇到「之后又改过」。
 */
import type { Schemas } from "../api/client";

type Content = Schemas["ConfigCopyContent"];

const AGENTS = "# 全局约定\n\n- 只用简体中文回答\n- 提交前跑一遍测试\n";

function seed(scene: string | null): Map<string, Content> {
	const out = new Map<string, Content>();
	if (!scene) return out;
	const at = Date.now() - 4 * 60_000;
	const add = (
		n: number,
		path: string,
		outcome: Schemas["ConfigCopyOutcome"],
		content: Omit<Content, "copy">,
	) => {
		const id = `cfc_01JD50COPY0000000000000${n}`;
		out.set(id, {
			copy: {
				id,
				path,
				kind: outcome === "kept" ? "created" : "modified",
				outcome,
				size: content.text?.length ?? 48_213,
				createdAt: at,
				seen: scene === "seen",
			},
			...content,
		});
	};
	add(1, "config.yml", "replaced", {
		text: "compaction:\n  thresholdPercent: 70\nmodelRoles:\n  default: stencil/fast\nsearch:\n  apiKey: [REDACTED]\n",
		patch:
			"@@ -1,4 +1,6 @@\n compaction:\n-  thresholdPercent: 85\n+  thresholdPercent: 70\n modelRoles:\n   default: stencil/fast\n+search:\n+  apiKey: [REDACTED]\n",
		masked: 1,
	});
	add(2, "AGENTS.md", "removed", { text: AGENTS, masked: 0 });
	add(3, "skills/release-notes/SKILL.md", "kept", {
		text: "---\nname: release-notes\ndescription: 从提交记录整理发布说明\n---\n",
		masked: 0,
	});
	add(4, "skills/release-notes/assets/cover.png", "kept", {
		unavailable: "binary",
		masked: 0,
	});
	return out;
}

const REACH = {
	global: { projects: ["Oryn", "docs-site"], running: 2, later: 5 },
	project: { projects: ["Oryn"], running: 1, later: 2 },
};

function preview(
	{ copy, text }: Content,
	target: Schemas["ConfigApplyTarget"],
): Schemas["ConfigApplyPreview"] {
	const out: Schemas["ConfigApplyPreview"] = {
		mode: "create",
		changes: [],
		extras: [],
		skipped: [],
		deletions: 0,
		revision: `${copy.id}-${target}`,
		reach: REACH[target],
	};
	if (text === undefined) return { ...out, unavailable: "binary" };
	if (copy.path === "config.yml")
		return {
			...out,
			mode: "keys",
			changes: [
				{
					current: "compaction:\n  thresholdPercent: 80",
					next: "compaction:\n  thresholdPercent: 70",
					conflict: true,
					secret: false,
				},
				{ next: "search:\n  safe: true", conflict: false, secret: false },
				{
					next: "search:\n  apiKey: [REDACTED]",
					conflict: false,
					secret: true,
				},
			],
			deletions: target === "project" ? 1 : 0,
		};
	return {
		...out,
		changes: [{ next: text, conflict: false, secret: false }],
		skipped: copy.path.startsWith("skills/")
			? [{ path: "skills/release-notes/assets/cover.png", reason: "binary" }]
			: [],
	};
}

const undoPreview = (
	applied: Schemas["ConfigApplied"],
): Schemas["ConfigApplyPreview"] => ({
	mode: "keys",
	changes: [
		{
			current: "compaction:\n  thresholdPercent: 60",
			next: "compaction:\n  thresholdPercent: 80",
			conflict: true,
			secret: false,
		},
		{ current: "search:\n  safe: true", conflict: false, secret: false },
	],
	extras: [],
	skipped: [],
	deletions: 0,
	revision: applied.id,
	reach: REACH[applied.target],
});

export class MockConfigCopies {
	private readonly byThread = new Map<string, Map<string, Content>>();

	private readonly mainThread: string;

	constructor(mainThread: string) {
		this.mainThread = mainThread;
	}

	private of(threadId: string): Map<string, Content> {
		let copies = this.byThread.get(threadId);
		if (!copies) {
			copies = seed(
				threadId === this.mainThread
					? localStorage.getItem("oryn.mock.configCopies")
					: null,
			);
			this.byThread.set(threadId, copies);
		}
		return copies;
	}

	/** 认得的路径返回应答；不归这里管时返回 null。 */
	async handle(
		method: string,
		path: string,
		url: URL,
		body: () => Promise<unknown>,
	): Promise<Response | null> {
		const applying =
			/^threads\/([^/]+)\/config-copies\/([^/]+)\/apply(?:\/([^/]+))?$/.exec(
				path,
			);
		if (applying) {
			const content = this.of(applying[1] ?? "").get(applying[2] ?? "");
			return content
				? this.apply(method, content, applying[3], url, body)
				: Response.json(
						{ code: "not_found", message: "config copy not found" },
						{ status: 404 },
					);
		}
		const match =
			/^threads\/([^/]+)\/config-copies(?:\/([^/]+)(\/download)?)?$/.exec(path);
		if (!match) return null;
		const copies = this.of(match[1] ?? "");
		const id = match[2];
		if (!id) {
			const unsaved: Schemas["ConfigUnsaved"][] =
				localStorage.getItem("oryn.mock.configCopies") === "unsaved" &&
				copies.size > 0
					? [
							{ path: "mcp.json", reason: "disk_full", inUse: false },
							{ path: "rules/review.md", reason: "disk_full", inUse: true },
						]
					: [];
			return Response.json({
				copies: [...copies.values()].map((c) => c.copy),
				unsaved,
			} satisfies Schemas["ConfigCopyList"]);
		}
		if (id === "seen" && method === "POST") {
			for (const c of copies.values()) c.copy.seen = true;
			return new Response(null, { status: 204 });
		}
		const content = copies.get(id);
		if (!content)
			return Response.json(
				{ code: "not_found", message: "config copy not found" },
				{ status: 404 },
			);
		if (match[3])
			return new Response(
				url.searchParams.get("original") === "true"
					? (content.text ?? "").replace("[REDACTED]", "mock-key")
					: content.text,
				{
					headers: {
						"Content-Disposition": `attachment; filename="${content.copy.path.split("/").at(-1)}"`,
					},
				},
			);
		if (method === "DELETE") {
			copies.delete(id);
			return new Response(null, { status: 204 });
		}
		return Response.json(content);
	}

	private async apply(
		method: string,
		content: Content,
		applyId: string | undefined,
		url: URL,
		body: () => Promise<unknown>,
	): Promise<Response> {
		const { copy } = content;
		if (!applyId) {
			if (method === "GET")
				return Response.json(
					preview(
						content,
						url.searchParams.get("target") === "project" ? "project" : "global",
					),
				);
			const { target } = (await body()) as Schemas["ConfigApplyRequest"];
			const done: Schemas["ConfigApplied"] = {
				id: `cfa_${Date.now()}`,
				target,
				createdAt: Date.now(),
				...(target === "project" ? { projectName: "Oryn" } : {}),
			};
			copy.applied = [done, ...(copy.applied ?? [])];
			return Response.json(done);
		}
		const applied = copy.applied?.find((a) => a.id === applyId);
		if (!applied)
			return Response.json(
				{ code: "not_found", message: "config copy not found" },
				{ status: 404 },
			);
		if (method === "GET") return Response.json(undoPreview(applied));
		if (method === "DELETE" && copy.path === "config.yml")
			return Response.json(
				{
					code: "config_changed_since",
					message:
						"the file was changed after it was applied; nothing was undone",
				},
				{ status: 409 },
			);
		copy.applied = copy.applied?.filter((a) => a !== applied);
		return new Response(null, { status: 204 });
	}
}
