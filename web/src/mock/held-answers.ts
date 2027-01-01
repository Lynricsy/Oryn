/**
 * mock 后端的暂存回答（同 orynd `internal/threads/heldanswers.go`）：存下后 3 秒送出，其间能撤回，每次变化推送
 * `held_answer.changed`。`localStorage["oryn.mock.held"]` 选送出时的情况：`slow` 环境睡着、要等一阵；`undelivered`、
 * `unconfirmed`、`stopped`、`expired` 没送成；`unasked` 是不确定送到没有、提问也还在等；`old` 是没有这组接口的旧控制面。
 */
import type { Schemas } from "../api/client";

type HeldAnswer = Schemas["HeldAnswer"];
type Body = Schemas["HoldAnswerRequest"];

const HOLD_MS = 3000;
/** `slow`：叫醒环境要多久 */
const WAKE_MS = 8000;
const FAILS = ["undelivered", "unconfirmed", "stopped", "expired"] as const;

interface Host {
	changed(a: HeldAnswer): void;
	/** 答的是哪个提问；没有这个提问时为 null，不能暂存时为 "direct" */
	target(
		b: Body,
	):
		| Pick<HeldAnswer, "threadId" | "requestId" | "notificationId">
		| "direct"
		| null;
	/** 真正交上去 */
	deliver(b: Body): Promise<void>;
}

const fail = (status: number, code: string) =>
	Response.json({ code, message: code }, { status });

export class MockHeldAnswers {
	private readonly rows = new Map<string, { a: HeldAnswer; body: Body }>();
	private readonly host: Host;
	private seq = 0;

	constructor(host: Host) {
		this.host = host;
	}

	private get scene(): string {
		return globalThis.localStorage?.getItem("oryn.mock.held") ?? "";
	}

	private view(a: HeldAnswer): HeldAnswer {
		return {
			...a,
			remainingMs: a.state === "held" ? Math.max(0, a.sendAt - Date.now()) : 0,
		};
	}

	private set(id: string, patch: Partial<HeldAnswer>): void {
		const row = this.rows.get(id);
		if (!row) return;
		row.a = { ...row.a, ...patch };
		this.host.changed(this.view(row.a));
	}

	/** `p` 是去掉 `/api/v1/` 的路径；不归这里的返回 null。 */
	async handle(
		p: string,
		method: string,
		readBody: () => Promise<unknown>,
	): Promise<Response | null> {
		if (!p.startsWith("held-answers") || this.scene === "old") return null;
		if (p === "held-answers" && method === "GET")
			return Response.json({
				answers: [...this.rows.values()].map((r) => this.view(r.a)).reverse(),
			});
		const undo = /^held-answers\/([^/]+)\/undo$/.exec(p)?.[1];
		if (undo && method === "POST") {
			const row = this.rows.get(undo);
			if (!row) return fail(404, "not_found");
			if (row.a.state === "held")
				this.set(undo, { state: "undone", settledAt: Date.now() });
			return Response.json(this.view(row.a));
		}
		if (p !== "held-answers" || method !== "POST") return null;
		const body = (await readBody()) as Body;
		const same = [...this.rows.values()].find((r) => r.a.key === body.key);
		if (same) return Response.json(this.view(same.a));
		const target = this.host.target(body);
		if (target === null) return fail(404, "not_found");
		if (target === "direct") return fail(422, "not_undoable");
		const busy = [...this.rows.values()].some(
			({ a }) =>
				a.requestId === target.requestId &&
				(a.state === "held" || a.state === "sending"),
		);
		if (busy) return fail(409, "answer_held");
		this.seq += 1;
		const id = `hla_${String(this.seq).padStart(26, "0")}`;
		const now = Date.now();
		const a: HeldAnswer = {
			...target,
			id,
			key: body.key,
			state: "held",
			heldAt: now,
			sendAt: now + HOLD_MS,
			remainingMs: HOLD_MS,
		};
		this.rows.set(id, { a, body });
		this.host.changed(this.view(a));
		// 按日期到点：浏览器用例会把页面的日期拨慢，好让慢机器也来得及点「撤回」
		const due = () => {
			const left = a.sendAt - Date.now();
			if (left > 0) setTimeout(due, left);
			else void this.send(id);
		};
		due();
		return Response.json(this.view(a));
	}

	/** 主人在那条对话里又发了消息：先把存着的送走。 */
	flush(threadId: string): void {
		for (const { a } of this.rows.values())
			if (a.threadId === threadId) void this.send(a.id);
	}

	private async send(id: string): Promise<void> {
		const row = this.rows.get(id);
		if (row?.a.state !== "held") return;
		const { scene } = this;
		this.set(id, { state: "sending" });
		if (scene === "slow") await new Promise((r) => setTimeout(r, WAKE_MS));
		// `unasked`：不确定送到没有，而提问还在等（服务重启时的样子）
		const waiting = scene === "unasked";
		const reason = waiting ? "unconfirmed" : FAILS.find((r) => r === scene);
		// 停下、过期的那几种，提问也不在了
		if (reason !== "undelivered" && !waiting) await this.host.deliver(row.body);
		this.set(id, {
			...(reason ? { state: "failed", reason } : { state: "sent" }),
			settledAt: Date.now(),
		});
	}
}
