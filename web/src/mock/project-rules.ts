/**
 * mock 后端的项目规矩：列表、新写、改（含生效、停用、不要）、删，校验与错误码同 orynd（`internal/rules`）。
 * `MockServer.handleFetch` 调 `handle`，不归这里的请求返回 null。
 */
import type { Project, Schemas } from "../api/client";
import { projectRules as fixtureRules } from "./fixtures";

type Rule = Schemas["ProjectRule"];
type Json = Record<string, unknown>;

const MAX_TEXT = 120;
const MAX_TOPIC = 12;
const MAX_CHARS = 2000;

const json = (body: unknown, status = 200): Response =>
	Response.json(body, { status });
const error = (status: number, code: string, message: string): Response =>
	json({ code, message }, status);
const size = (s: string): number => [...s].length;
const oneLine = (v: unknown): string =>
	typeof v === "string" ? v.split(/\s+/).filter(Boolean).join(" ") : "";
const chars = (rules: readonly Rule[]): number =>
	rules
		.filter((r) => r.state === "active")
		.reduce((n, r) => n + size(r.text) + size(r.topic), 0);

export class MockProjectRules {
	private readonly byProject = new Map<string, Rule[]>(
		Object.entries(fixtureRules).map(([k, v]) => [k, v.map((r) => ({ ...r }))]),
	);
	private seq = 0;
	private readonly projects: () => readonly Project[];

	constructor(projects: () => readonly Project[]) {
		this.projects = projects;
	}

	/** 校验要写入的规矩；没问题时返回 null。 */
	private check(rest: readonly Rule[], r: Rule): Response | null {
		const bad = (m: string) => error(400, "invalid_request", m);
		if (!r.text || size(r.text) > MAX_TEXT)
			return bad(`text must be 1 to ${MAX_TEXT} characters`);
		if (size(r.topic) > MAX_TOPIC)
			return bad(`topic must be at most ${MAX_TOPIC} characters`);
		if ((r.scope === "space") !== (r.spaceId !== undefined))
			return bad("spaceId goes with scope space");
		const total = chars([...rest, r]);
		if (r.state === "active" && total > MAX_CHARS)
			return error(
				409,
				"rules_full",
				`active rules would total ${total} characters, over the limit of ${MAX_CHARS}; pause or shorten one first`,
			);
		return null;
	}

	async handle(
		p: string,
		m: string,
		body: () => Promise<Json>,
	): Promise<Response | null> {
		const match = /^projects\/([^/]+)\/rules(?:\/([^/]+))?$/.exec(p);
		if (!match) return null;
		const pid = match[1] ?? "";
		const id = match[2];
		const project = this.projects().find((x) => x.id === pid);
		if (!project) return error(404, "not_found", "project not found");
		const all = this.byProject.get(pid) ?? [];
		if (id === undefined && m === "GET")
			return json({ rules: all, chars: chars(all), maxChars: MAX_CHARS });
		if (project.archivedAt !== undefined)
			return error(
				409,
				"project_archived",
				"rules of an archived project are read-only",
			);
		const now = Date.now();
		if (id === undefined && m === "POST") {
			const b = await body();
			this.seq += 1;
			const text = oneLine(b.text);
			const rule: Rule = {
				id: `prl_01JCZ00000000000000000N${String(this.seq).padStart(3, "0")}`,
				text,
				topic: oneLine(b.topic),
				scope: b.scope as Rule["scope"],
				...(b.spaceId === undefined ? {} : { spaceId: String(b.spaceId) }),
				state: "active",
				rev: 1,
				sources: [
					{ kind: "written", quote: text, saidAt: now, verified: false },
				],
				createdAt: now,
				updatedAt: now,
			};
			const bad = this.check(all, rule);
			if (bad) return bad;
			this.byProject.set(pid, [...all, rule]);
			return json(rule, 201);
		}
		const old = all.find((r) => r.id === id);
		if (!old) return error(404, "not_found", "rule not found");
		const rest = all.filter((r) => r !== old);
		if (m === "DELETE") {
			this.byProject.set(pid, rest);
			return new Response(null, { status: 204 });
		}
		if (m !== "PATCH") return null;
		const b = await body();
		if (b.rev !== old.rev)
			return error(
				409,
				"conflict",
				"the rule was changed elsewhere; reload it",
			);
		const { spaceId, ...kept } = old;
		const space = b.scope === undefined ? spaceId : b.spaceId;
		const next: Rule = {
			...kept,
			...(space === undefined ? {} : { spaceId: String(space) }),
			...(b.text === undefined ? {} : { text: oneLine(b.text) }),
			...(b.topic === undefined ? {} : { topic: oneLine(b.topic) }),
			...(b.scope === undefined ? {} : { scope: b.scope as Rule["scope"] }),
			...(b.state === undefined ? {} : { state: b.state as Rule["state"] }),
			rev: old.rev + 1,
			updatedAt: now,
		};
		const bad = this.check(rest, next);
		if (bad) return bad;
		this.byProject.set(
			pid,
			all.map((r) => (r === old ? next : r)),
		);
		return json(next);
	}
}
