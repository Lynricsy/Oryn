/**
 * 等额度的演示：`localStorage["oryn.mock.recovery"]` 选一种情况，示例线程的末尾补上失败的那一轮。
 * 换角色、手动重试、登录后继续都真的接着写一段；`__orynMock.recovery.to(线程, 情况)` 可以当场换到另一种（到点、停下）。
 */
import type { Thread } from "../api/client";
import type { Recovery } from "../lib/recovery";
import { assistant } from "./fixtures";

const MIN = 60_000;
const DAY = 86_400_000;

type Draft = Pick<Recovery, "phase" | "reason" | "actions"> & Partial<Recovery>;
type Actions = Recovery["actions"];
const WAIT: Actions = ["stop_waiting", "change_role"];
const AGAIN: Actions = ["change_role", "retry"];

/** 每种情况的登记，动作与控制面 `recoverySummary` 给的一致。 */
const SCENES: Record<string, (now: number) => Draft> = {
	waiting: (now) => ({
		phase: "waiting",
		reason: "quota",
		since: now - 218 * MIN,
		resumeAt: now + 42 * MIN,
		checkAt: now + 42 * MIN,
		actions: WAIT,
	}),
	late: (now) => ({
		phase: "waiting",
		reason: "quota",
		since: now - 48 * MIN,
		resumeAt: now + 762 * MIN,
		actions: WAIT,
	}),
	unknown: (now) => ({
		phase: "checking",
		reason: "quota_unknown",
		checkAt: now + 5 * MIN,
		actions: WAIT,
	}),
	account: (now) => ({
		phase: "waiting",
		reason: "credential_changed",
		resumeAt: now + 42 * MIN,
		actions: WAIT,
	}),
	key: () => ({ phase: "checking", reason: "key_unknown", actions: WAIT }),
	offline: (now) => ({
		phase: "waiting",
		reason: "wake_failed",
		checkAt: now + 3 * MIN,
		wakeAttempts: 1,
		actions: ["stop_waiting"],
	}),
	queued: (now) => ({
		phase: "queued",
		reason: "quota",
		resumeAt: now - MIN,
		actions: WAIT,
	}),
	waking: () => ({
		phase: "resuming",
		reason: "quota",
		actions: ["stop_waiting"],
	}),
	resuming: () => ({ phase: "resuming", reason: "quota", actions: [] }),
	signed_out: () => ({
		phase: "stopped",
		reason: "signed_out",
		actions: ["login", "change_role"],
	}),
	login_ready: () => ({
		phase: "stopped",
		reason: "login_ready",
		actions: ["continue", "change_role"],
	}),
	stopped: (now) => ({
		phase: "stopped",
		reason: "weekly",
		resumeAt: now + 3 * DAY,
		actions: ["change_role", "wait"],
	}),
	no_reset: () => ({ phase: "stopped", reason: "no_reset", actions: AGAIN }),
	attempt_limit: () => ({
		phase: "stopped",
		reason: "attempt_limit",
		attempt: 3,
		actions: AGAIN,
	}),
	timeout: () => ({ phase: "stopped", reason: "timeout", actions: AGAIN }),
	balance: () => ({ phase: "stopped", reason: "balance", actions: AGAIN }),
	budget: () => ({
		phase: "stopped",
		reason: "budget",
		actions: ["view_budget"],
	}),
	unreadable: () => ({
		phase: "stopped",
		reason: "unreadable",
		actions: ["settings", "change_role"],
	}),
	unsafe_retry: () => ({
		phase: "stopped",
		reason: "unsafe_retry",
		actions: ["view_previous", "retry"],
	}),
	delivery_unknown: () => ({
		phase: "stopped",
		reason: "delivery_unknown",
		actions: ["retry"],
	}),
	environment: () => ({
		phase: "stopped",
		reason: "wake_failed",
		actions: ["view_environment"],
	}),
	owner_stopped: () => ({
		phase: "stopped",
		reason: "owner_stopped",
		actions: AGAIN,
	}),
	disabled: () => ({
		phase: "stopped",
		reason: "disabled",
		actions: ["continue", "change_role"],
	}),
	model_waking: () => ({
		phase: "waiting",
		reason: "model_waking",
		actions: ["stop_waiting"],
	}),
	workspace_saved: () => ({
		phase: "stopped",
		reason: "workspace_saved",
		actions: ["continue", "change_role"],
	}),
	model_unavailable: () => ({
		phase: "stopped",
		reason: "model_unavailable",
		actions: AGAIN,
	}),
	model_start_failed: () => ({
		phase: "stopped",
		reason: "model_start_failed",
		actions: AGAIN,
	}),
};

const QUOTA_ERROR =
	'429 {"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed your account\'s usage limit."}}';
const LOGIN_ERROR =
	'401 {"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired."}}';

export interface RecoveryHost {
	thread: (id: string) => Thread | undefined;
	upsert: (thread: Thread) => void;
	/** 落一条消息，返回条目 id */
	append: (id: string, message: Record<string, unknown>) => string;
	/** 接着上一轮往下写 */
	resume: (id: string) => void;
}

export class RecoveryDemo {
	private rounds = 0;
	/** 各线程失败那条的条目 id */
	private failed = new Map<string, string>();
	private readonly host: RecoveryHost;
	constructor(host: RecoveryHost) {
		this.host = host;
	}

	static knows(scene: string | null | undefined): scene is string {
		return !!scene && (scene === "model_error" || Object.hasOwn(SCENES, scene));
	}

	/** 先补上失败的那一轮，再登记。普通模型报错（`model_error`）没有登记。 */
	start(id: string, scene: string): void {
		const thread = this.host.thread(id);
		if (!thread) return;
		this.host.upsert({ ...thread, modelRole: "Hyacinthia" });
		const { model } = thread;
		const made = model ? { provider: model.provider, model: model.id } : {};
		const now = Date.now();
		this.host.append(id, {
			role: "user",
			content: "把重连的等待时间改成越等越久，再补上测试。",
			timestamp: now - 9 * MIN,
		});
		this.host.append(
			id,
			assistant(
				[
					{ type: "text", text: "先看现在的重连写在哪里，再动手改。" },
					{
						type: "toolCall",
						id: "toolu_quota_1",
						name: "bash",
						arguments: {
							command: "rg -n 'backoff|reconnect' src/realtime",
							i: "找重连代码",
						},
					},
				],
				now - 8 * MIN,
				made,
			),
		);
		this.host.append(id, {
			role: "toolResult",
			toolCallId: "toolu_quota_1",
			toolName: "bash",
			content: [
				{
					type: "text",
					text: "src/realtime/socket.ts:41:const RECONNECT_MS = 2000;\nsrc/realtime/socket.ts:118:\tprivate reconnect() {",
				},
			],
			isError: false,
			timestamp: now - 8 * MIN + 900,
		});
		this.fail(id, scene, now - 7 * MIN);
		this.to(id, scene);
	}

	private fail(id: string, scene: string, at: number): void {
		const model = this.host.thread(id)?.model;
		this.failed.set(
			id,
			this.host.append(
				id,
				assistant([], at, {
					...(model && { provider: model.provider, model: model.id }),
					stopReason: "error",
					errorMessage:
						scene === "signed_out" || scene === "login_ready"
							? LOGIN_ERROR
							: QUOTA_ERROR,
				}),
			),
		);
	}

	/** 换到另一种情况：同一轮，版本加一。 */
	to(id: string, scene: string, patch: Partial<Recovery> = {}): void {
		const thread = this.host.thread(id);
		const make = SCENES[scene];
		if (!thread || !make) return;
		const was = thread.recovery;
		const now = Date.now();
		this.host.upsert({
			...thread,
			state: scene === "resuming" ? "working" : "error",
			recovery: {
				id: was?.id ?? `rec_demo_${++this.rounds}`,
				revision: (was?.revision ?? 0) + 1,
				entryId: this.failed.get(id) ?? "",
				provider: thread.model?.provider ?? "anthropic",
				model: thread.model?.id ?? "demo",
				role: thread.modelRole,
				since: was?.since ?? now - 7 * MIN,
				attempt: 0,
				maxAttempts: 3,
				wakeAttempts: 0,
				...make(now),
				...patch,
			},
		});
	}

	/** 已经发给模型：登记撤下，线程转为工作中，过一会儿才写出第一个字。 */
	go(id: string, role?: string, model?: Thread["model"]): void {
		const thread = this.host.thread(id);
		if (!thread) return;
		const { recovery: _, ...rest } = thread;
		this.host.upsert({
			...rest,
			state: "working",
			...(role && { modelRole: role, modelRoleAlias: undefined }),
			...(model && { model }),
		});
		this.host.resume(id);
	}
}
