/** 往模拟对话里推真实形状的工具步骤：跑完的一轮，或一条正在跑、由用例一步步推进的命令。 */
import type { Page } from "@playwright/test";

export const WORK = "T-0193a1b2-0000-7000-8000-00000000a001";

export interface Call {
	name?: string;
	args: Record<string, unknown>;
	out?: string;
	details?: Record<string, unknown>;
	isError?: boolean;
}

interface Stage {
	frame(id: string, raw: unknown): void;
	appendEntry(id: string, message: unknown): string;
	commit(id: string, messageId: string, entryId: string): void;
	threads: Map<string, Record<string, unknown>>;
	upsertThread(thread: Record<string, unknown>): void;
}

/** 说一句、一批步骤、结果；`live` 时停在跑着的样子，返回各步的 id。 */
export async function push(
	page: Page,
	calls: readonly Call[],
	{ live = false, say = "跑几条看看。" }: { live?: boolean; say?: string } = {},
): Promise<string[]> {
	await page.waitForFunction(() => "__orynMock" in globalThis);
	return page.evaluate(
		({ id, calls, live, say }) => {
			const mock = (globalThis as unknown as { __orynMock: Stage }).__orynMock;
			const now = Date.now();
			const tag = `st${now.toString(36)}${Math.random().toString(36).slice(2, 6)}`;
			const ids = calls.map((_, i) => `${tag}_${i}`);
			const base = {
				role: "assistant",
				api: "anthropic-messages",
				provider: "anthropic",
				model: "claude-sonnet-5",
				usage: {
					input: 1,
					output: 1,
					cacheRead: 0,
					cacheWrite: 0,
					totalTokens: 2,
					cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
				},
			};
			const thread = mock.threads.get(id) ?? {};
			mock.upsertThread({ ...thread, state: "working", lastMessageAt: now });
			// 另起一回合：不然并进上一轮已经折起来的过程里
			mock.appendEntry(id, {
				role: "user",
				content: [{ type: "text", text: "跑一下" }],
				timestamp: now - 1,
			});
			mock.frame(id, { type: "agent_start" });
			const message = {
				...base,
				content: [
					{ type: "text", text: say },
					...calls.map((c, i) => ({
						type: "toolCall",
						id: ids[i],
						name: c.name ?? "bash",
						arguments: c.args,
					})),
				],
				stopReason: "toolUse",
				timestamp: now,
			};
			mock.frame(id, { type: "message_start", messageId: tag, message });
			mock.frame(id, { type: "message_end", messageId: tag, message });
			mock.commit(id, tag, mock.appendEntry(id, message));
			calls.forEach((c, i) => {
				mock.frame(id, {
					type: "tool_execution_start",
					toolCallId: ids[i],
					toolName: c.name ?? "bash",
					args: c.args,
					intent: c.args.i,
				});
			});
			if (live) return ids;
			calls.forEach((c, i) => {
				const result = {
					content: [{ type: "text", text: c.out ?? "" }],
					details: c.details ?? { exitCode: c.isError ? 1 : 0 },
				};
				mock.frame(id, {
					type: "tool_execution_end",
					toolCallId: ids[i],
					toolName: c.name ?? "bash",
					result,
					isError: c.isError === true,
				});
				mock.appendEntry(id, {
					role: "toolResult",
					toolCallId: ids[i],
					toolName: c.name ?? "bash",
					...result,
					isError: c.isError === true,
					timestamp: now + i + 1,
				});
			});
			return ids;
		},
		{ id: WORK, calls: [...calls], live, say },
	);
}

/** 跑着的那条又出了些东西。 */
export const update = (
	page: Page,
	toolCallId: string,
	text: string,
	details?: Record<string, unknown>,
): Promise<void> =>
	page.evaluate(
		({ id, toolCallId, text, details }) => {
			const mock = (globalThis as unknown as { __orynMock: Stage }).__orynMock;
			mock.frame(id, {
				type: "tool_execution_update",
				toolCallId,
				toolName: "bash",
				partialResult: {
					content: text ? [{ type: "text", text }] : [],
					...(details ? { details } : {}),
				},
			});
		},
		{ id: WORK, toolCallId, text, details },
	);

export const finish = (
	page: Page,
	toolCallId: string,
	text: string,
	details: Record<string, unknown> = { exitCode: 0 },
	isError = false,
): Promise<void> =>
	page.evaluate(
		({ id, toolCallId, text, details, isError }) => {
			const mock = (globalThis as unknown as { __orynMock: Stage }).__orynMock;
			const result = { content: [{ type: "text", text }], details };
			mock.frame(id, {
				type: "tool_execution_end",
				toolCallId,
				toolName: "bash",
				result,
				isError,
			});
			mock.appendEntry(id, {
				role: "toolResult",
				toolCallId,
				toolName: "bash",
				...result,
				isError,
				timestamp: Date.now(),
			});
		},
		{ id: WORK, toolCallId, text, details, isError },
	);

/** 一步在 `details.orynPseudo` 里的样子（同 Core 的压缩格式）。 */
export interface Step {
	text: string;
	depth?: number;
	state?: "ok" | "fail" | "pending" | "running" | "skipped";
	meta?: string;
	effects?: string[];
	emb?: boolean;
}

export const pseudo = (steps: readonly Step[]) => ({
	v: 1,
	running: steps.some((s) => s.state === "running") || undefined,
	rows: steps.map((s) => ({
		depth: s.depth ?? 0,
		...(s.state ? { state: s.state } : {}),
		...(s.state === "running" ? { active: true } : {}),
		...(s.meta ? { meta: s.meta } : {}),
		...(s.effects ? { effects: s.effects } : {}),
		segments: s.emb
			? [{ text: s.text, style: "emb" }]
			: [
					{
						text: s.text.split(" ")[0] ?? "",
						style: "cmd",
						...(s.state ? { state: s.state } : {}),
						...(s.state === "fail" ? { failMark: true } : {}),
					},
					{
						text: s.text.slice(s.text.split(" ")[0]?.length ?? 0),
						style: "str",
						...(s.state ? { state: s.state } : {}),
					},
				],
	})),
});

const MODULES = [
	"auth",
	"sync",
	"inbox",
	"schedule",
	"threads",
	"gate",
	"notify",
	"orbs",
];

/** 60 步的检查脚本，第 `at` 步（从 1 数）在跑或没成，之前的都成了。 */
export const sixty = (at: number, state: "running" | "fail" | "ok"): Step[] =>
	Array.from({ length: 60 }, (_, i) => {
		const text = `go test ./internal/${MODULES[i % MODULES.length]}/... -run 'Case${i + 1}$' -count=1`;
		if (state === "ok" || i + 1 < at)
			return { text, state: "ok" as const, meta: `${120 + i * 7}ms` };
		if (i + 1 > at) return { text, state: "pending" as const };
		return state === "running"
			? { text, state }
			: { text, state, meta: "exit 1 · 1.42s" };
	});

export const heredoc = (lines: number): string[] =>
	Array.from(
		{ length: lines },
		(_, i) =>
			`\texpect(backoff(${i})).toBe(${Math.min(15_000, 500 * 2 ** Math.min(i, 5))}); // 第 ${i + 1} 次`,
	);
