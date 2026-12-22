/**
 * mock 后端的提问卡：列出、回答、忽略，校验与错误码同 orynd（`internal/coord/questions.go`）。结卡后 `deps.changed` 推送 WS
 * `owner_questions.changed`。`MockServer.handleFetch` 调 `handle`，不归这里的请求返回 null。
 */
import type { Schemas } from "../api/client";
import { ownerQuestions } from "./fixtures";

type Json = Record<string, unknown>;

export class MockOwnerQuestions {
	/** 待答的卡，先问的在前。 */
	readonly open: Schemas["OwnerQuestion"][] = [...ownerQuestions];
	private readonly settled = new Map<string, string>();

	private readonly changed: (threadId: string) => void;

	constructor(changed: (threadId: string) => void) {
		this.changed = changed;
	}

	/** `p` 是去掉 `/api/v1/` 的路径。 */
	async handle(
		p: string,
		method: string,
		readBody: () => Promise<Json>,
	): Promise<Response | null> {
		if (p === "owner-questions" && method === "GET")
			return Response.json({ questions: this.open });
		const m = /^owner-questions\/([^/]+)\/(answer|dismiss)$/.exec(p);
		if (!m || method !== "POST") return null;
		const id = m[1] ?? "";
		const body = await readBody();
		const fail = (status: number, code: string) =>
			Response.json({ code, message: code }, { status });
		const done = this.settled.get(id);
		if (done) return fail(409, `question_${done}`);
		const at = this.open.findIndex(
			(q) => q.id === id && q.threadId === body.threadId,
		);
		const q = this.open[at];
		if (!q) return fail(404, "not_found");
		if (m[2] === "answer") {
			const selected = (body.selected ?? []) as number[];
			const text = String(body.text ?? "").trim();
			if (
				(selected.length === 0 && !text) ||
				(selected.length > 1 && !q.multi) ||
				selected.some((i) => !q.options[i])
			)
				return fail(400, "invalid_request");
		}
		this.open.splice(at, 1);
		this.settled.set(id, m[2] === "answer" ? "answered" : "dismissed");
		this.changed(q.threadId);
		return new Response(null, { status: 204 });
	}
}
