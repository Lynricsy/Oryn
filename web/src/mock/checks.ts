import type { components } from "../api/schema";

type Check = components["schemas"]["ThreadCheck"];

const READY_MS = 2_000;
const DONE_MS = 8_000;

/** 换人查（同 orynd `internal/crosscheck`）：按时间推进；一条线程第一遍要改，之后都没问题；重点里写「没查成」就失败。 */
export class MockChecks {
	private readonly byThread = new Map<string, Check[]>();

	list(threadId: string): Check[] {
		const checks = (this.byThread.get(threadId) ?? []).map((c, i, all) =>
			advance(c, i === all.length - 1),
		);
		this.byThread.set(threadId, checks);
		return checks;
	}

	running(threadId: string): boolean {
		return this.list(threadId).some((c) => c.finishedAt === undefined);
	}

	start(
		threadId: string,
		id: string,
		body: components["schemas"]["StartThreadCheckRequest"],
	): Check {
		const check: Check = {
			id,
			threadId,
			state: "preparing",
			costUsd: 0,
			createdAt: Date.now(),
			role: body.role,
			model: body.model && `${body.model.provider}/${body.model.id}`,
			focus: body.focus,
		};
		this.byThread.set(threadId, [check, ...this.list(threadId)]);
		return check;
	}

	cancel(threadId: string, id: string): Check | undefined {
		const checks = this.list(threadId).map((c) =>
			c.id === id && c.finishedAt === undefined
				? { ...c, state: "canceled" as const, finishedAt: Date.now() }
				: c,
		);
		this.byThread.set(threadId, checks);
		return checks.find((c) => c.id === id);
	}
}

function advance(c: Check, first: boolean): Check {
	if (c.finishedAt !== undefined) return c;
	const age = Date.now() - c.createdAt;
	if (age < READY_MS) return c;
	const running: Check = {
		...c,
		state: "running",
		readyAt: c.createdAt + READY_MS,
		costUsd: 0.04,
	};
	if (age < DONE_MS) return running;
	const done = { ...running, finishedAt: c.createdAt + DONE_MS, costUsd: 0.21 };
	if (c.focus?.includes("没查成"))
		return {
			...done,
			state: "failed",
			reason: "quota",
			detail: "You exceeded your current quota",
		};
	if (!first)
		return {
			...done,
			state: "passed",
			verdict: {
				pass: true,
				summary: "上次说的都改好了",
				checked: ["重跑了 12 个相关测试"],
				items: [],
			},
		};
	return {
		...done,
		state: "changes",
		verdict: {
			pass: false,
			summary: "断线重连时会丢一条消息",
			checked: ["看了全部改动", "断网重连试了 3 次"],
			items: [
				{
					title: "重连后少补一条",
					detail: "补拉从 lastSeq 之后开始，但 lastSeq 在写入之前就加了一。",
					path: "web/src/realtime/socket.ts",
					line: 214,
				},
			],
		},
	};
}
