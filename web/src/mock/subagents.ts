/**
 * mock 的子 agent 运行（T41）：一次 `task` 调用派出四个后台子 agent，同 Core 推 `subagent_*` 帧与返回后的
 * `tool_execution_update`。进度只在换工具时推一帧（真实的长工具执行期间也没有帧），两帧之间的计时由前端自己走。
 */
type Json = Record<string, unknown>;

interface Step {
	/** 这一步持续多久（毫秒）。 */
	ms: number;
	tool?: string;
	intent?: string;
	context?: number;
}

interface Script {
	id: string;
	agent: string;
	description: string;
	/** 占用条的窗口按它在模型目录里查；目录里没有的不画。 */
	model: string;
	steps: Step[];
	end: "completed" | "failed" | "aborted";
	parent?: string;
}

/** 每个子 agent 开头都做过的几步（进度里的「最近几次工具调用」）。 */
const PAST = [
	{ tool: "read", args: "docs/protocol.md", intent: "读协议里断线那一节" },
	{ tool: "grep", args: "afterSeq web/src", intent: "找用到 afterSeq 的地方" },
];

const SCRIPTS: Script[] = [
	{
		id: "Reconnect",
		agent: "task",
		description: "改重连退避并补测试",
		model: "anthropic/claude-sonnet-5",
		steps: [
			{ ms: 6000, tool: "read", intent: "读 socket.ts", context: 24_000 },
			{ ms: 1500, context: 61_000 },
			{ ms: 14_000, tool: "edit", intent: "改退避上限", context: 98_000 },
			{ ms: 60_000, tool: "bash", intent: "跑重连测试", context: 142_000 },
		],
		end: "completed",
	},
	{
		id: "Docs",
		agent: "scout",
		description: "核对协议文档与实现",
		model: "google/gemini-4-carbon",
		steps: [
			{
				ms: 80_000,
				tool: "mcp__documentation__search_protocol_sections",
				intent:
					"在协议文档里逐节核对重连、补拉与背压的描述是否与当前实现一致，并列出对不上的段落",
				context: 912_000,
			},
		],
		end: "completed",
	},
	{
		id: "Review",
		agent: "reviewer",
		description: "审一遍并发改动",
		model: "anthropic/claude-sonnet-5",
		steps: [
			{ ms: 9000, tool: "grep", intent: "找共享状态", context: 30_000 },
			{ ms: 9000, tool: "bash", intent: "跑竞态检测", context: 47_000 },
		],
		end: "failed",
	},
	{
		id: "Lint",
		agent: "sonic",
		description: "清理告警",
		model: "local/not-in-catalog",
		steps: [{ ms: 70_000, tool: "bash", context: 12_000 }],
		end: "completed",
	},
];

// 前端的 lib 目标还没有 Promise.withResolvers
const sleep = (ms: number) =>
	new Promise<void>((resolve) => setTimeout(resolve, ms));

export class MockSubagents {
	private readonly rows = new Map<string, Map<string, Json>>();
	private readonly frame: (threadId: string, frame: Json) => void;

	constructor(frame: (threadId: string, frame: Json) => void) {
		this.frame = frame;
	}

	/** `get_subagents` 的应答。 */
	list(threadId: string): Json[] {
		return [...(this.rows.get(threadId)?.values() ?? [])];
	}

	/** `get_jobs` 的应答：每个子 agent 是一个后台任务，任务 id 就是子 agent 的 id。 */
	jobs(threadId: string): Json {
		return {
			jobs: this.list(threadId).map((r) => ({
				id: r.id,
				type: "task",
				status: r.status === "aborted" ? "cancelled" : r.status,
				label: r.description,
				startTime: r.spawnedAt,
				...(r.status === "running" ? {} : { endTime: r.lastUpdate }),
			})),
		};
	}

	args(): Json {
		return {
			tasks: SCRIPTS.map((s) => ({
				name: s.id,
				agent: s.agent,
				task: s.description,
			})),
			i: "分头改重连、核对文档、审查与清理",
		};
	}

	/** 登记四个子 agent（同 Core，先于调用返回），给出调用返回那一刻的快照：都在排队。 */
	spawn(threadId: string, toolCallId: string): Json {
		const now = Date.now();
		this.rows.set(
			threadId,
			new Map(
				SCRIPTS.map((s, index) => [
					s.id,
					{
						id: s.id,
						index,
						agent: s.agent,
						agentSource: "bundled",
						description: s.description,
						parentToolCallId: toolCallId,
						status: "running",
						lastUpdate: now,
						spawnedAt: now,
					},
				]),
			),
		);
		return this.card(new Map());
	}

	/** 调用返回后开跑（先 `spawn`）；全部结束才 resolve。 */
	async run(threadId: string, toolCallId: string): Promise<void> {
		const cards = new Map<string, Json>();
		const rows = this.rows.get(threadId) ?? new Map<string, Json>();
		await Promise.all(
			SCRIPTS.map(async (s, index) => {
				const startedAt = Date.now();
				const base = {
					id: s.id,
					index,
					agent: s.agent,
					agentSource: "bundled",
					description: s.description,
					parentToolCallId: toolCallId,
				};
				const lifecycle = (status: string) =>
					this.frame(threadId, {
						type: "subagent_lifecycle",
						payload: { ...base, status },
					});
				const emit = (step: Step | undefined, status: string, n: number) => {
					const progress: Json = {
						index,
						id: s.id,
						agent: s.agent,
						status,
						description: s.description,
						currentTool: step?.tool,
						currentToolIntent: step?.intent,
						lastIntent: s.steps.slice(0, n).findLast((x) => x.intent)?.intent,
						toolCount: n * 4,
						cost: n * 0.012,
						recentTools: [
							...PAST.map((x) => ({ ...x, endMs: startedAt })),
							...s.steps.slice(0, Math.max(0, n - 1)).map((x) => ({
								tool: x.tool,
								args: "",
								intent: x.intent,
								endMs: startedAt,
							})),
						].toReversed(),
						tokens: n * 210_000,
						contextTokens: step?.context,
						resolvedModel: s.model,
						durationMs: Date.now() - startedAt,
					};
					rows.set(s.id, {
						...base,
						status,
						lastUpdate: Date.now(),
						spawnedAt: startedAt,
						progress,
					});
					this.frame(threadId, {
						type: "subagent_progress",
						payload: { ...base, progress },
					});
					// 同 Core：后台任务的卡片帧里，运行中没有时长
					cards.set(
						s.id,
						status === "running" ? { ...progress, durationMs: 0 } : progress,
					);
					this.frame(threadId, {
						type: "tool_execution_update",
						toolCallId,
						toolName: "task",
						partialResult: this.card(cards),
					});
				};
				lifecycle("started");
				for (const [n, step] of s.steps.entries()) {
					emit(step, "running", n + 1);
					await sleep(step.ms);
				}
				emit(undefined, s.end, s.steps.length);
				lifecycle(s.end);
			}),
		);
	}

	private card(progress: ReadonlyMap<string, Json>): Json {
		const rows = SCRIPTS.map(
			(s, index) =>
				progress.get(s.id) ?? {
					index,
					id: s.id,
					agent: s.agent,
					description: s.description,
					status: "pending",
					durationMs: 0,
				},
		);
		const busy = rows.some(
			(r) => r.status === "running" || r.status === "pending",
		);
		const state = busy
			? "running"
			: rows.some((r) => r.status === "failed")
				? "failed"
				: "completed";
		return {
			content: [{ type: "text", text: `Spawned ${rows.length} agents` }],
			details: {
				results: [],
				progress: rows,
				async: {
					state,
					jobId: "Reconnect",
					jobIds: SCRIPTS.map((s) => s.id),
					type: "task",
				},
			},
		};
	}
}
