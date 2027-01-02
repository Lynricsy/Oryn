/**
 * mock 的跨 Bot「等你的」与「接下来」（M48，与控制面同形）：`GET assistant/attention?botId=`（省略 = 全部 Bot；不存在 → 404），
 * 变化时推无载荷的 `attention.changed`（同服务端节流 1 秒）。
 * `localStorage["oryn.mock.diskLow"]` 非空时带数据盘快满的提醒（`diskLow`）。
 * - waiting：助手对话（未归档、Bot 未归档）pendingUi 里的确认卡（`cfm_`）/ 守门人卡（`oryn.action = gate_review`）/ 其余待答请求
 *   （ask；desktop_ask_user 的 select 不算）；排队的守门人卡与电脑屏上的 desktop_ask_user 是本模块的夹具；Bot 派出（`originBotId`）、
 *   等你 / 出错的工作线程。按 createdAt 从旧到新。卡片的 `notificationId` / `quickAnswer` 取自通知 mock 里该请求开着的 input 通知
 *   （`deps.inputNote`；夹具只有主 Bot 闲聊那张确认卡有）。
 * - running：各 Bot 派出、working / provisioning 的线程数。
 * - upcoming：定时（enabled、有 nextRunAt，且交给助手、助手建的新线程定时（不在 Space）、专职 Bot 建的、或是该 Bot 主线上的提醒；
 *   按时间）→ GitHub 触发（交给助手且开着，跨项目，带 `owner/repo`）→ 研究话题（只属于主 Bot，active）。mock 的定时总带 `botId`
 *   （主 Bot 也带），「专职 Bot 建」近似为 agent 建、`botId` 不是主 Bot；同服务端，主 Bot 在非主线线程上设的线程内定时不显示。
 *   最后是巡视建议（M49，`deps.suggestions`，open 的，旧的在前）。
 * - 夹具（构造时只加不改）：主 Bot 闲聊上一张确认卡、研究员闲聊上一条 ask、研究员主线后一张排队的守门人卡、主 Bot 电脑屏上的
 *   desktop_ask_user、第二个项目上交给研究员的 GitHub 触发。主线的守门人卡、主 Bot 派出的 worker、定时与研究话题沿用已有夹具。
 * - `observe(msg)`：server 每次广播时调用；有可能影响「等你的」的消息到达后节流 1 秒重算，结果变了才推 `attention.changed`。
 */
import type { Project, Schemas, Thread } from "../api/client";
import { parseDesktopAsk } from "../lib/desktop-ask";
import { M9_IDS, M44_IDS } from "./fixtures";

type Json = Record<string, unknown>;
type Attention = Schemas["AssistantAttention"];
type Waiting = Schemas["AttentionWaiting"];
type Upcoming = Schemas["AttentionUpcoming"];

const PRIMARY_BOT = "bot_primary";
/** 同服务端 `realtime.AttentionEvery`。 */
export const ATTENTION_EVERY_MS = 1000;

/** 会影响「等你的」的广播：待答请求挂出 / 解决、线程变化、定时 / 触发 / Bot 变化。 */
const OBSERVED: Record<string, true> = {
	frame: true,
	"ui.resolved": true,
	"live.reset": true,
	"index.patch": true,
	"schedules.changed": true,
	"github.changed": true,
	"bots.changed": true,
};

export const M48_ATTENTION_IDS = {
	confirm: "cfm_01JDM48CONFIRM0000000001",
	/** 带结构化卡面的确认卡：一次性定时（有批准截止）与改全局 mcp.json（带打码后的前后对比） */
	scheduleCard: "cfm_01JDM48CONFIRM0000000002",
	configCard: "cfm_01JDM48CONFIRM0000000003",
	ask: "ui-m48-ask-1",
	queuedReview: "grv_01JDM48QUEUED00000000001",
	deskAsk: "ui-m48-desk-1",
	trigger: "ght_01JDM48TRIGGER000000000R",
} as const;

export interface AttentionDeps {
	threads: Map<string, Thread>;
	pendingUi: Map<string, Json[]>;
	/** 某个 Bot 的状态（`ok` / `archived`；不存在 → undefined）。 */
	botState(id: string): "ok" | "archived" | undefined;
	schedules(): Schemas["Schedule"][];
	/** 项目 id → 该项目的 GitHub 触发。 */
	triggers: Map<string, Schemas["GitHubTrigger"][]>;
	projects(): Project[];
	topics(): Schemas["ResearchTopic"][];
	broadcast(msg: Json): void;
	now?: () => number;
	/** 巡视建议（M49，`MockPatrol.upcoming`）；省略 = 没有 */
	suggestions?: () => Upcoming[];
	/** 线程上对应这条请求、开着的 input 通知（server 接通知 mock 的 `openInputNote`）；省略 = 都没有。 */
	inputNote?: (
		threadId: string,
		requestId: string,
	) =>
		| { id: string; quickAnswer?: Schemas["NotificationQuickAnswer"] }
		| undefined;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

/** `https://github.com/<owner>/<repo>(.git)` → `owner/repo`；其余 undefined（同服务端 `HTTPSRepo` 口径）。 */
function githubRepo(url: string | undefined): string | undefined {
	const m = /^https:\/\/github\.com\/([^/]+\/[^/]+?)(?:\.git)?\/?$/.exec(
		url ?? "",
	);
	return m?.[1];
}

function str(v: unknown): string {
	return typeof v === "string" ? v : "";
}

export class MockAttention {
	private readonly deps: AttentionDeps;
	/** 排队的守门人卡与电脑屏上的 desktop_ask_user（夹具；mock 没有这两种状态的来源）。 */
	readonly queued: Waiting[];
	readonly deskAsks: Waiting[];
	private timer: ReturnType<typeof setTimeout> | undefined;
	private lastSent = 0;
	private last: string;

	constructor(deps: AttentionDeps) {
		this.deps = deps;
		const now = this.now();
		this.queued = [
			{
				kind: "gate_queued",
				botId: M44_IDS.researcher,
				threadId: M44_IDS.researcherMain,
				reviewId: M48_ATTENTION_IDS.queuedReview,
				title:
					"The bot wants to act outside Oryn: Post the pricing table to #research",
				summary:
					"The table quotes numbers from a vendor's private pricing page. It waits behind another card of this bot.",
				createdAt: now - 4 * 60_000,
			},
		];
		this.deskAsks = [
			{
				kind: "desktop_ask",
				botId: PRIMARY_BOT,
				threadId: M9_IDS.main,
				requestId: M48_ATTENTION_IDS.deskAsk,
				askKind: "sign_in",
				title: "在桌面的浏览器里登录 GitHub 测试号（含二次验证）",
				summary: "",
				createdAt: now - 2 * 60_000,
			},
		];
		this.seed(now);
		this.last = JSON.stringify(this.snapshot(""));
	}

	private now(): number {
		return this.deps.now?.() ?? Date.now();
	}

	/** 只加不改的夹具：确认卡、ask、交给研究员的 GitHub 触发。 */
	private seed(now: number) {
		const add = (threadId: string, req: Json) =>
			this.deps.pendingUi.set(threadId, [
				...(this.deps.pendingUi.get(threadId) ?? []),
				req,
			]);
		add(M9_IDS.assistant, {
			type: "extension_ui_request",
			id: M48_ATTENTION_IDS.confirm,
			method: "confirm",
			// 与控制面同形：删线程经 api_call deleteThread 出卡，操作名取 apiOpNames
			title: "允许 Bot 执行「删除线程 · 旧的发布检查清单」？",
			message: "",
			oryn: {
				action: "api_call",
				targetLabel: "删除线程 · 旧的发布检查清单",
				// 和协调者那件（20 分钟）错开：同一毫秒时先后会变
				createdAt: now - 19 * 60_000,
				card: {
					kind: "api_call",
					op: "deleteThread",
					object: "删除线程 · 旧的发布检查清单",
					target: {
						kind: "thread",
						name: "旧的发布检查清单",
						id: M9_IDS.run3,
					},
					recover: "none",
					reason: "api_sensitive",
					facts: [
						{
							key: "request",
							value: `DELETE /api/v1/threads/${M9_IDS.run3}`,
						},
					],
				},
			},
		});
		// 结构化卡面（`oryn.card`，与 internal/coord/confirm_card.go 同形）
		const at = now + 3 * 3600_000;
		add(M9_IDS.assistant, {
			type: "extension_ui_request",
			id: M48_ATTENTION_IDS.scheduleCard,
			method: "confirm",
			title: 'Create schedule "检查12-07 sub2api备份"?',
			message: `The assistant wants to create the schedule "检查12-07 sub2api备份" (once ${new Date(at).toISOString()}, mode thread) during a turn you did not start.\n\nPrompt:\n到点检查 sub2api 的备份是否完整，有缺失就告诉我。`,
			oryn: {
				action: "set_schedule",
				targetLabel: "检查12-07 sub2api备份",
				card: {
					kind: "schedule_create",
					object: "检查12-07 sub2api备份",
					at,
					deadline: at,
					reason: "unattended",
					facts: [{ key: "mode", value: "thread" }],
					params: "到点检查 sub2api 的备份是否完整，有缺失就告诉我。",
				},
			},
		});
		add(M9_IDS.assistant, {
			type: "extension_ui_request",
			id: M48_ATTENTION_IDS.configCard,
			method: "confirm",
			title: "允许 Bot 修改 Agent 配置文件 mcp.json？",
			message:
				'PUT /api/v1/agent-config/files/mcp.json\n{"body":"<196 bytes>","path":"mcp.json"}',
			oryn: {
				action: "api_call",
				targetLabel: "写入文件 · mcp.json",
				card: {
					kind: "config_put",
					object: "mcp.json",
					reason: "agent_config",
					facts: [
						{
							key: "request",
							value: "PUT /api/v1/agent-config/files/mcp.json",
						},
					],
					diff: {
						path: "mcp.json",
						unified:
							'@@ -1,10 +1,16 @@\n {\n   "mcpServers": {\n+    "github": {\n+      "env": {\n+        "GITHUB_TOKEN": "$GH_TOKEN"\n+      },\n+      "url": "https://api.githubcopilot.com/mcp"\n+    },\n     "linear": {\n       "headers": {\n-        "Authorization": "***"\n+        "Authorization": "*** (changed)"\n       },\n       "url": "https://mcp.linear.app/mcp"\n     }\n',
						beforeBytes: 120,
						afterBytes: 196,
					},
				},
			},
		});
		add(M44_IDS.researcherChat, {
			type: "extension_ui_request",
			id: M48_ATTENTION_IDS.ask,
			method: "select",
			title: "定价对比只看托管版，还是连自托管一起算？",
			options: ["只看托管版", "连自托管一起算"],
		});
		const project = this.deps.projects()[1];
		if (
			project &&
			!this.deps.triggers
				.get(project.id)
				?.some((t) => t.id === M48_ATTENTION_IDS.trigger)
		)
			this.deps.triggers.set(project.id, [
				...(this.deps.triggers.get(project.id) ?? []),
				{
					id: M48_ATTENTION_IDS.trigger,
					projectId: project.id,
					name: "新 PR 交给研究员先看依赖变化",
					event: "pull_request_opened",
					prompt: "看这个 PR 引入或升级了哪些依赖，列出许可证与已知漏洞。",
					enabled: true,
					announce: true,
					handToAssistant: true,
					botId: M44_IDS.researcher,
					runCount: 4,
					lastRunAt: now - 26 * 60 * 60_000,
					createdAt: now - 9 * 24 * 60 * 60_000,
					updatedAt: now - 9 * 24 * 60 * 60_000,
				} as Schemas["GitHubTrigger"],
			]);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p !== "assistant/attention" || m !== "GET") return null;
		const botId = new URL(req.url).searchParams.get("botId") ?? "";
		if (botId && !this.deps.botState(botId))
			return json({ code: "not_found", message: `no bot "${botId}"` }, 404);
		return json(this.snapshot(botId));
	}

	/** 广播钩子：可能影响「等你的」的消息到达后节流重算，变了才推 `attention.changed`。 */
	observe(msg: Json) {
		if (!OBSERVED[str(msg.type)]) return;
		if (
			msg.type === "frame" &&
			(msg.frame as Json | undefined)?.type !== "extension_ui_request"
		)
			return;
		if (this.timer) return;
		const wait = Math.max(0, this.lastSent + ATTENTION_EVERY_MS - this.now());
		this.timer = setTimeout(() => {
			this.timer = undefined;
			const next = JSON.stringify(this.snapshot(""));
			if (next === this.last) return;
			this.last = next;
			this.lastSent = this.now();
			this.deps.broadcast({ type: "attention.changed" });
		}, wait);
	}

	/** 聚合；botId 为空 = 全部 Bot。 */
	snapshot(botId: string): Attention {
		const mine = (id: string) =>
			(!botId || id === botId) && this.deps.botState(id) === "ok";
		const waiting: Waiting[] = [];
		const running: Record<string, number> = {};
		const desk = new Set(this.deskAsks.map((w) => w.requestId));
		for (const t of this.deps.threads.values()) {
			if (t.archivedAt) continue;
			if (t.kind === "assistant") {
				const bot = t.botId ?? PRIMARY_BOT;
				if (!mine(bot)) continue;
				for (const r of this.deps.pendingUi.get(t.id) ?? []) {
					const w = this.card(t, bot, r, desk);
					if (w) waiting.push(w);
				}
				continue;
			}
			const origin = t.originBotId;
			if (!origin || (t.kind ?? "work") !== "work" || !mine(origin)) continue;
			if (t.state === "working" || t.state === "provisioning")
				running[origin] = (running[origin] ?? 0) + 1;
			else if (t.state === "awaiting_input" || t.state === "error")
				waiting.push({
					kind: "worker",
					botId: origin,
					threadId: t.id,
					state: t.state,
					title: t.title,
					summary: "",
					createdAt: t.stateChangedAt,
				});
		}
		for (const w of [...this.queued, ...this.deskAsks])
			if (mine(w.botId)) waiting.push(w);
		waiting.sort(
			(a, b) =>
				a.createdAt - b.createdAt || a.threadId.localeCompare(b.threadId),
		);
		return {
			waiting,
			running,
			upcoming: this.upcoming(mine, botId),
			...(!botId && globalThis.localStorage?.getItem("oryn.mock.diskLow")
				? {
						diskLow: { freeBytes: 21_474_836_480, totalBytes: 536_870_912_000 },
					}
				: {}),
		};
	}

	/** pendingUi 里的一项 → 卡（desktop_ask_user 的 select 与夹具里列过的不算）。 */
	private card(
		t: Thread,
		bot: string,
		r: Json,
		desk: Set<string | undefined>,
	): Waiting | null {
		const id = str(r.id);
		if (!id || desk.has(id)) return null;
		const options = Array.isArray(r.options) ? r.options.map(String) : [];
		if (r.method === "select" && parseDesktopAsk(str(r.title), options))
			return null;
		const oryn = (r.oryn ?? {}) as Json;
		const createdAt =
			typeof oryn.createdAt === "number"
				? oryn.createdAt
				: (t.lastMessageAt ?? t.stateChangedAt);
		const note = this.deps.inputNote?.(t.id, id);
		const base = {
			botId: bot,
			threadId: t.id,
			requestId: id,
			request: r,
			createdAt,
			...(note ? { notificationId: note.id } : {}),
			...(note?.quickAnswer ? { quickAnswer: note.quickAnswer } : {}),
		};
		if (id.startsWith("cfm_") && oryn.action === "gate_review")
			return {
				...base,
				kind: "gate",
				confirmationId: id,
				reviewId: str(oryn.reviewId) || undefined,
				title: str(oryn.actionDescription) || str(r.title).split("\n")[0] || "",
				summary: str(oryn.reason),
			};
		if (id.startsWith("cfm_"))
			return {
				...base,
				kind: "confirm",
				confirmationId: id,
				title: str(r.title),
				summary: str(r.message),
			};
		const questions = Array.isArray(r.questions) ? (r.questions as Json[]) : [];
		return {
			...base,
			kind: "ask",
			title: str(r.title) || str(questions[0]?.question) || t.title,
			summary: str(r.message),
		};
	}

	private upcoming(mine: (id: string) => boolean, botId: string): Upcoming[] {
		const out: Upcoming[] = [];
		const mainOf = new Map<string, string>();
		for (const t of this.deps.threads.values())
			if (t.kind === "assistant" && t.main)
				mainOf.set(t.id, t.botId ?? PRIMARY_BOT);
		const scheds = this.deps
			.schedules()
			.filter((s) => {
				const bot = s.botId ?? PRIMARY_BOT;
				return (
					s.enabled &&
					s.nextRunAt !== undefined &&
					mine(bot) &&
					(s.handToAssistant ||
						(s.createdBy === "agent" &&
							((s.mode === "new_thread" && !s.spaceId) ||
								bot !== PRIMARY_BOT)) ||
						(s.mode === "thread" &&
							!!s.threadId &&
							mainOf.get(s.threadId) === bot))
				);
			})
			.sort(
				(a, b) =>
					(a.nextRunAt ?? 0) - (b.nextRunAt ?? 0) || a.id.localeCompare(b.id),
			);
		for (const s of scheds)
			out.push({
				kind: "schedule",
				botId: s.botId ?? PRIMARY_BOT,
				id: s.id,
				name: s.name,
				nextRunAt: s.nextRunAt,
				...(s.mode === "thread" && s.threadId ? { threadId: s.threadId } : {}),
			});
		const projects = new Map(this.deps.projects().map((p) => [p.id, p]));
		const trigs = [...this.deps.triggers.values()]
			.flat()
			.filter((t) => {
				const p = projects.get(t.projectId);
				return (
					t.enabled &&
					t.handToAssistant &&
					p &&
					!p.archivedAt &&
					mine(t.botId ?? PRIMARY_BOT)
				);
			})
			.sort((a, b) => a.createdAt - b.createdAt || a.id.localeCompare(b.id));
		for (const t of trigs) {
			const repo = githubRepo(projects.get(t.projectId)?.repoUrl);
			out.push({
				kind: "trigger",
				botId: t.botId ?? PRIMARY_BOT,
				id: t.id,
				name: t.name,
				event: t.event,
				...(t.label ? { label: t.label } : {}),
				projectId: t.projectId,
				...(repo ? { repo } : {}),
				...(t.lastRunAt !== undefined ? { lastRunAt: t.lastRunAt } : {}),
				runCount: t.runCount,
			});
		}
		if (!botId || botId === PRIMARY_BOT)
			for (const r of this.deps
				.topics()
				.filter((x) => x.state === "active")
				.sort(
					(a, b) =>
						(a.nextRunAt ?? Number.MAX_SAFE_INTEGER) -
							(b.nextRunAt ?? Number.MAX_SAFE_INTEGER) ||
						a.id.localeCompare(b.id),
				))
				out.push({
					kind: "topic",
					botId: PRIMARY_BOT,
					id: r.id,
					name: r.title,
					...(r.nextRunAt !== undefined ? { nextRunAt: r.nextRunAt } : {}),
				});
		for (const s of this.deps.suggestions?.() ?? [])
			if (mine(s.botId)) out.push(s);
		return out;
	}
}
