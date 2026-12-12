/**
 * mock 后端的项目关联（M53）：三个操作（列表、新建或修改、删除一个方向），语义、校验与错误码同 orynd
 * （`internal/links`）：挂载名缺省取仓库地址最后一段（托管项目用项目名），与已有挂载名或其环境变量名冲突时加
 * `-2`、`-3`……；显式给的挂载名冲突 → 409 `mount_name_conflict`；每个项目最多 8 条（409 `link_limit`）；
 * 自己、已归档、没有仓库的项目不能被关联（400 `invalid`）；`reverse` 在对方项目里补一条（已有则不动）。
 * 写操作后 `deps.changed(projectId)` 对两端各推送一条 WS `project_links.changed`。
 * `MockServer.handleFetch` 调 `handle`，不归这里的请求返回 null。预置数据：Oryn 缺省挂载 oryn-core。
 */
import type { Project, Schemas } from "../api/client";
import {
	defaultMountName,
	mountNameTaken,
	uniqueMountName,
	validMountName,
} from "../lib/mount-name";
import { projects as fixtureProjects } from "./fixtures";

type Link = Schemas["ProjectLink"];
type Json = Record<string, unknown>;

const LIMIT_MSG = "a project can link at most 8 projects";
const MAX_PER_PROJECT = 8;
const MAX_NOTE = 500;

interface Row {
	projectId: string;
	linkedProjectId: string;
	mountName: string;
	autoMount: boolean;
	note: string;
}

export interface ProjectLinksDeps {
	/** 某个项目的关联变了：推送 WS `project_links.changed` */
	changed(projectId: string): void;
	/** 项目表（含已归档） */
	projects(): readonly Project[];
}

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

const available = (p: Project): boolean =>
	!p.archivedAt && (Boolean(p.hosted) || Boolean(p.repoUrl));

/** GitHub 仓库写 owner/repo，其它写仓库地址；托管仓库或没有仓库时省略。 */
function repoLabel(p: Project): string | undefined {
	if (p.hosted || !p.repoUrl) return undefined;
	const m = /^https:\/\/github\.com\/([^/]+\/[^/]+?)(?:\.git)?\/?$/.exec(
		p.repoUrl,
	);
	return m ? m[1] : p.repoUrl;
}

/** 预置：Oryn 关联 oryn-core（新线程缺省挂载），反方向没有。 */
function seed(): Row[] {
	const [oryn, core] = fixtureProjects;
	if (!oryn || !core) return [];
	return [
		{
			projectId: oryn.id,
			linkedProjectId: core.id,
			mountName: "oryn-core",
			autoMount: true,
			note: "Agent 内核；改 RPC 协议时两边一起改",
		},
	];
}

export class MockProjectLinks {
	private rows: Row[] = seed();
	private readonly deps: ProjectLinksDeps;

	constructor(deps: ProjectLinksDeps) {
		this.deps = deps;
	}

	private project(id: string): Project | undefined {
		return this.deps.projects().find((p) => p.id === id);
	}

	private toApi(r: Row): Link | null {
		const p = this.project(r.linkedProjectId);
		if (!p) return null;
		const repo = repoLabel(p);
		return {
			projectId: r.projectId,
			linkedProjectId: r.linkedProjectId,
			linkedProjectName: p.name,
			...(repo ? { repo } : {}),
			...(p.hosted ? { hosted: true } : {}),
			mountName: r.mountName,
			autoMount: r.autoMount,
			note: r.note,
			available: available(p),
		};
	}

	/** 项目的关联（按挂载名）。线程侧（建线程时的缺省挂载）也读它。 */
	links(projectId: string): Link[] {
		return this.rows
			.filter((r) => r.projectId === projectId)
			.sort((a, b) => (a.mountName < b.mountName ? -1 : 1))
			.flatMap((r) => this.toApi(r) ?? []);
	}

	private linkedBy(projectId: string): Schemas["ProjectLinkRef"][] {
		return this.rows
			.filter((r) => r.linkedProjectId === projectId)
			.flatMap((r) => {
				const p = this.project(r.projectId);
				return p
					? [{ projectId: p.id, projectName: p.name, mountName: r.mountName }]
					: [];
			})
			.sort((a, b) => (a.projectName < b.projectName ? -1 : 1));
	}

	/** 校验 target 能被 projectId 关联；不能时返回错误响应。 */
	private checkTarget(projectId: string, target: Project): Response | null {
		if (target.id === projectId)
			return error(400, "invalid", "a project cannot link itself");
		if (target.archivedAt)
			return error(400, "invalid", `project ${target.name} is archived`);
		if (!available(target))
			return error(400, "invalid", `project ${target.name} has no repository`);
		return null;
	}

	/** projectId 的其它关联（不含 exceptLinked）已用的挂载名。 */
	private names(projectId: string, exceptLinked: string): string[] {
		return this.rows
			.filter(
				(r) => r.projectId === projectId && r.linkedProjectId !== exceptLinked,
			)
			.map((r) => r.mountName);
	}

	private count(projectId: string): number {
		return this.rows.filter((r) => r.projectId === projectId).length;
	}

	private put(projectId: string, linkedId: string, b: Json): Response {
		const linked = this.project(linkedId);
		if (!linked) return error(404, "not_found", "project not found");
		const bad = this.checkTarget(projectId, linked);
		if (bad) return bad;
		const cur = this.rows.find(
			(r) => r.projectId === projectId && r.linkedProjectId === linkedId,
		);
		const row: Row = cur
			? { ...cur }
			: {
					projectId,
					linkedProjectId: linkedId,
					mountName: "",
					autoMount: false,
					note: "",
				};
		if (typeof b.autoMount === "boolean") row.autoMount = b.autoMount;
		if (typeof b.note === "string") {
			const note = b.note.trim();
			if ([...note].length > MAX_NOTE)
				return error(400, "invalid", "note must be at most 500 characters");
			row.note = note;
		}
		if (typeof b.mountName === "string") {
			if (!validMountName(b.mountName))
				return error(
					400,
					"invalid",
					"mount name must match ^[a-z0-9][a-z0-9._-]{0,39}$",
				);
			if (mountNameTaken(b.mountName, this.names(projectId, linkedId)))
				return error(
					409,
					"mount_name_conflict",
					`mount name ${b.mountName} is already used by another link of this project`,
				);
			row.mountName = b.mountName;
		} else if (!cur) {
			row.mountName = uniqueMountName(
				defaultMountName(linked),
				this.names(projectId, linkedId),
			);
		}
		if (!cur && this.count(projectId) >= MAX_PER_PROJECT)
			return error(409, "link_limit", LIMIT_MSG);
		// 反向一条：对方已有则不动；建不了时整个请求失败（同服务端的事务）
		let reverse: Row | null = null;
		const self = this.project(projectId);
		if (
			b.reverse === true &&
			self &&
			!this.rows.some(
				(r) => r.projectId === linkedId && r.linkedProjectId === projectId,
			)
		) {
			const rbad = this.checkTarget(linkedId, self);
			if (rbad) return rbad;
			if (this.count(linkedId) >= MAX_PER_PROJECT)
				return error(409, "link_limit", LIMIT_MSG);
			reverse = {
				projectId: linkedId,
				linkedProjectId: projectId,
				mountName: uniqueMountName(
					defaultMountName(self),
					this.names(linkedId, projectId),
				),
				autoMount: false,
				note: "",
			};
		}
		this.rows = cur
			? this.rows.map((r) => (r === cur ? row : r))
			: [...this.rows, row];
		if (reverse) this.rows.push(reverse);
		this.deps.changed(projectId);
		this.deps.changed(linkedId);
		return json(this.toApi(row));
	}

	async handle(
		p: string,
		m: string,
		body: () => Promise<Json>,
	): Promise<Response | null> {
		const match = /^projects\/([^/]+)\/links(?:\/([^/]+))?$/.exec(p);
		if (!match) return null;
		const pid = match[1] ?? "";
		const linkedId =
			match[2] === undefined ? undefined : decodeURIComponent(match[2]);
		if (!this.project(pid)) return error(404, "not_found", "project not found");
		if (linkedId === undefined) {
			if (m !== "GET") return null;
			return json({ links: this.links(pid), linkedBy: this.linkedBy(pid) });
		}
		if (m === "PUT") return this.put(pid, linkedId, await body());
		if (m !== "DELETE") return null;
		const before = this.rows.length;
		this.rows = this.rows.filter(
			(r) => !(r.projectId === pid && r.linkedProjectId === linkedId),
		);
		if (this.rows.length === before)
			return error(404, "not_found", "link not found");
		this.deps.changed(pid);
		this.deps.changed(linkedId);
		return new Response(null, { status: 204 });
	}
}
