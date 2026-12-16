/**
 * mock 的巡视与建议（M49，与控制面同形）：`GET / PUT bots/{id}/patrol`、`PUT bots/{id}/patrol/suggest-limit`、
 * `POST bots/{id}/patrol/run`、`POST bots/{id}/suggestions/{sid}/start | dismiss`；open 的建议经 `upcoming()` 并进
 * `GET assistant/attention` 的「接下来」。
 * - 默认：专职 Bot 开、主 Bot 关；`PUT {on: null}` 回到默认。关掉时这个 Bot 开着的规则建议一并过期（Bot 自己提的不受影响）。
 *   已归档的 Bot → 409 `bot_archived`。
 * - Bot 自己提建议的每日上限：默认 3，`PUT suggest-limit {daily}` 设 0–20，`null` 回到默认，越界 → 400 `invalid`。
 * - 范围：派出的工作线程（未归档）、归它的定时、没关的事项（mock 没有事项后端，按夹具计数）；全为 0 时 `nextAt` 省略。
 * - 「现在看一眼」：关着 → 409 `patrol_off`；否则把上次时间改成现在（mock 不生成新建议）。
 * - 开始：open → accepted，并往该 Bot 的主线追加自动消息（首行 `[Oryn suggestion · started by owner] <标题>`，其后是 ask）；
 *   不要了：open → dismissed。已处理 / 已过期 → 409 `suggestion_resolved`。处理后推 `attention.changed`。
 * - 夹具（只加不改）：研究员 4 条 open（PR 的 CI 没过（GitHub 链接 + 派出的线程）、事项停滞（站内 `/items/12`）、派出的线程
 *   超过 24 小时没动静、定时运行失败）与 3 条处理过的（已开始、不要了、已过期）；研究员上次巡视 12 分钟前。
 *   主 Bot 2 条 open（右栏「需要你」与事项行上的建议）：事项 #9 停滞（站内 `/items/9`，挂到那件在做的事项上）、PR #141 的 CI 没过；
 *   另有 1 条主 Bot 自己提的（`kind: bot`）：把 #141 的迁移测试拆成独立 job。
 *   M54：主 Bot 今早的每日回顾写出的 2 条（`kind: recap`）：合并 #142、查 #141 的迁移测试超时。
 */
import type { Schemas, Thread } from "../api/client";
import { M9_IDS, M44_IDS, M54_RECAP, NOW } from "./fixtures";

type Json = Record<string, unknown>;
type Suggestion = Schemas["BotSuggestion"];
type Upcoming = Schemas["AttentionUpcoming"];

const PRIMARY_BOT = "bot_primary";
/** 主 Bot 派出、在跑的线程（PR #141 来自它）。 */
const PRIMARY_WORKER = M9_IDS.spaceWorking;
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
/** 巡视间隔与 open 的有效期（同服务端）。 */
const EVERY = 30 * MIN;
const OPEN_TTL = 3 * DAY;
/** Bot 自己提建议每 24 小时的默认上限与最大值（同服务端）。 */
const SUGGEST_DAILY_DEFAULT = 3;
const SUGGEST_DAILY_MAX = 20;

/** 研究员派出、还在跑的 worker（`fixtures.ts`）。 */
const RESEARCHER_WORKER = "T-0193a1b2-0000-7000-8000-00000000a002";

export const M49_PATROL_IDS = {
	ciFailed: "bsg_01JDM49CIFAILED000000001",
	itemStale: "bsg_01JDM49ITEMSTALE00000001",
	threadStuck: "bsg_01JDM49THREADSTUCK00001",
	scheduleFailed: "bsg_01JDM49SCHEDFAILED00001",
	/** 主 Bot：事项 #9 停滞 */
	primaryItemStale: "bsg_01JDM49PRIMARYSTALE0001",
	/** 主 Bot：PR #141 的 CI 没过 */
	primaryCiFailed: "bsg_01JDM49PRIMARYCI000001",
	/** 主 Bot 自己提的：拆出迁移测试 */
	primaryOwn: "bsg_01JDM49PRIMARYOWN000001",
} as const;

export interface PatrolDeps {
	threads: Map<string, Thread>;
	/** 某个 Bot 的状态（`ok` / `archived`；不存在 → undefined） */
	botState(id: string): "ok" | "archived" | undefined;
	schedules(): Schemas["Schedule"][];
	/** 往线程追加一条 user 自动消息 */
	appendAuto(threadId: string, text: string): void;
	broadcast(msg: Json): void;
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "content-type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

function fixtures(): Suggestion[] {
	const bot = M44_IDS.researcher;
	const base = { botId: bot } as const;
	const primary = { botId: PRIMARY_BOT } as const;
	return [
		{
			...primary,
			id: M49_PATROL_IDS.primaryItemStale,
			kind: "item_stale",
			title: "事项 #9 超过 3 天没动静",
			why: "事项「nightly 测试稳定性」在 working，已经 4 天没有动静，链接的运行线程也停了。",
			ask: "巡视发现事项 #9 已经超过 3 天没有动静。请对照它的完成标准看看现在卡在哪，告诉我下一步打算；派新线程或关闭它之前先等我同意。",
			link: "/items/9",
			status: "open",
			createdAt: NOW - 2 * HOUR,
		},
		{
			...primary,
			id: M49_PATROL_IDS.primaryCiFailed,
			kind: "ci_failed",
			title: "oryn-demo/webapp#141 的 CI 没过",
			why: "PR「发布 v2.3：版本号与迁移脚本」在迁移脚本的测试上失败了；它来自这个 Bot 派出的线程。",
			ask: `巡视发现 oryn-demo/webapp#141 的 CI 失败了，这个 PR 来自你派出的线程 ${PRIMARY_WORKER}。请查一下失败原因，告诉我打算怎么处理；改代码或重跑之前先等我同意。`,
			link: "https://github.com/oryn-demo/webapp/pull/141",
			threadId: PRIMARY_WORKER,
			status: "open",
			createdAt: NOW - 70 * MIN,
		},
		{
			...primary,
			id: M49_PATROL_IDS.primaryOwn,
			kind: "bot",
			title: "把 #141 的迁移测试拆成独立 job",
			why: "这周它失败了 3 次，每次都要等整条流水线重跑 18 分钟才看得到结果。",
			ask: "把 oryn-demo/webapp 的迁移脚本测试从主流水线拆成独立 job，先开一个 PR 给我看改动；合并之前等我同意。",
			link: "https://github.com/oryn-demo/webapp/pull/141",
			status: "open",
			createdAt: NOW - 40 * MIN,
		},
		{
			...base,
			id: M49_PATROL_IDS.ciFailed,
			kind: "ci_failed",
			title: "oryn-demo/webapp#142 的 CI 没过",
			why: "PR「重连退避改成指数退避」（作者 lynricsy）在提交 3f9a2c1 上的检查失败了；它来自这个 Bot 派出的线程。",
			ask: `巡视发现 oryn-demo/webapp#142 的 CI 在提交 3f9a2c1 上失败了，这个 PR 来自你派出的线程 ${RESEARCHER_WORKER}。请查一下失败原因，告诉我打算怎么处理；改代码或重跑之前先等我同意。`,
			link: "https://github.com/oryn-demo/webapp/pull/142",
			threadId: RESEARCHER_WORKER,
			status: "open",
			createdAt: NOW - 50 * MIN,
		},
		{
			...base,
			id: M49_PATROL_IDS.itemStale,
			kind: "item_stale",
			title: "事项 #12 超过 3 天没动静",
			why: "事项「RAG 评测基线对齐」在 working，已经 4 天没有动静，也没有在跑的线程。",
			ask: "巡视发现事项 #12 已经超过 3 天没有动静，也没有在跑的线程。请对照它的完成标准看看现在卡在哪，告诉我下一步打算；派新线程或关闭它之前先等我同意。",
			link: "/items/12",
			status: "open",
			createdAt: NOW - 3 * HOUR,
		},
		{
			...base,
			id: M49_PATROL_IDS.threadStuck,
			kind: "thread_stuck",
			title: "派出的线程超过 24 小时没有动静",
			why: "线程「整理 RAGBench-2 的评测指标」一直在 working，但已经 1 天 3 小时没有新消息。",
			ask: "巡视发现你派出的线程一直在 working，但超过 24 小时没有新消息。请看看它是不是卡住了，告诉我情况和建议；停掉或重启之前先等我同意。",
			status: "open",
			createdAt: NOW - 20 * HOUR,
		},
		{
			...base,
			id: M49_PATROL_IDS.scheduleFailed,
			kind: "schedule_failed",
			title: "定时最近一次运行失败",
			why: "定时「arXiv 早报」最近一次运行（9 小时前）失败了：fetch arxiv.org: 503 Service Unavailable",
			ask: "巡视发现你的定时「arXiv 早报」最近一次运行失败了。请查一下原因，告诉我要不要调整；改定时之前先等我同意。",
			status: "open",
			createdAt: NOW - 30 * HOUR,
		},
		{
			...base,
			id: "bsg_01JDM49ACCEPTED000000001",
			kind: "thread_error",
			title: "派出的线程出错了",
			why: "线程「抓取三家向量库的定价页」2 天前出错，停在那里没人接手。",
			ask: "巡视发现你派出的线程出错了。请读一下它的情况，告诉我出了什么问题、建议怎么处理；重试或改动之前先等我同意。",
			status: "accepted",
			createdAt: NOW - 2 * DAY,
			resolvedAt: NOW - 2 * DAY + 2 * HOUR,
		},
		{
			...base,
			id: "bsg_01JDM49DISMISSED00000001",
			kind: "pr_ready",
			title: "oryn-demo/webapp#138 已绿，超过 1 天没合并",
			why: "PR「文档：补充评测脚本用法」（作者 lynricsy）检查全部通过，已经 2 天没有更新；它来自这个 Bot 派出的线程。",
			ask: "巡视发现 oryn-demo/webapp#138 检查已全部通过，但超过 1 天还没合并。请看看它还差什么，告诉我下一步；合并之前先问我。",
			link: "https://github.com/oryn-demo/webapp/pull/138",
			status: "dismissed",
			createdAt: NOW - 3 * DAY,
			resolvedAt: NOW - 3 * DAY + 5 * HOUR,
		},
		{
			...base,
			id: "bsg_01JDM49EXPIRED0000000001",
			kind: "schedule_failed",
			title: "定时最近一次运行失败",
			why: "定时「arXiv 早报」最近一次运行（5 天前）失败了。",
			ask: "巡视发现你的定时「arXiv 早报」最近一次运行失败了。请查一下原因，告诉我要不要调整；改定时之前先等我同意。",
			status: "expired",
			createdAt: NOW - 6 * DAY,
			resolvedAt: NOW - 3 * DAY,
		},
		// M54：主 Bot 今早的每日回顾写出的两张建议卡（同主线里回顾卡的「今天建议」）
		...M54_RECAP.content.next.flatMap((n, i): Suggestion[] => {
			const id = M54_RECAP.suggestionIds[i];
			const ref = n.refs[0] ?? "";
			const pr = /^([\w.-]+\/[\w.-]+)#(\d+)$/.exec(ref);
			return id && "ask" in n
				? [
						{
							...primary,
							id,
							kind: "recap",
							title: n.title,
							why: n.why,
							ask: n.ask,
							...(pr
								? { link: `https://github.com/${pr[1]}/pull/${pr[2]}` }
								: {}),
							status: "open",
							createdAt: M54_RECAP.windowEnd + 2 * MIN,
						},
					]
				: [];
		}),
	];
}

export class MockPatrol {
	private readonly deps: PatrolDeps;
	/** 新的在前 */
	readonly suggestions: Suggestion[] = fixtures().sort(
		(a, b) => b.createdAt - a.createdAt,
	);
	/** 主人改过的开关；没有 = 跟随默认 */
	private readonly custom = new Map<string, boolean>();
	/** 主人设过的 Bot 自提建议每日上限；没有 = 默认 */
	private readonly suggestDaily = new Map<string, number>();
	private readonly lastRun = new Map<string, number>([
		[M44_IDS.researcher, NOW - 12 * MIN],
	]);
	/** 没关的事项数（mock 没有事项后端） */
	private readonly items: Record<string, number> = {
		[M44_IDS.researcher]: 1,
	};

	constructor(deps: PatrolDeps) {
		this.deps = deps;
	}

	private on(botId: string): boolean {
		return this.custom.get(botId) ?? botId !== PRIMARY_BOT;
	}

	private view(botId: string): Schemas["BotPatrol"] {
		let threads = 0;
		for (const t of this.deps.threads.values())
			if (
				t.originBotId === botId &&
				!t.archivedAt &&
				(t.kind ?? "work") === "work"
			)
				threads++;
		const schedules = this.deps
			.schedules()
			.filter((s) => (s.botId ?? PRIMARY_BOT) === botId).length;
		const scope = { threads, schedules, items: this.items[botId] ?? 0 };
		const on = this.on(botId);
		const last = this.lastRun.get(botId);
		const runs =
			on &&
			this.deps.botState(botId) === "ok" &&
			threads + schedules + scope.items > 0;
		return {
			on,
			default: botId !== PRIMARY_BOT,
			...(this.custom.has(botId) ? { custom: true } : {}),
			...(last !== undefined ? { lastRunAt: last } : {}),
			...(runs ? { nextAt: (last ?? Date.now()) + EVERY } : {}),
			scope,
			suggestDaily: this.suggestDaily.get(botId) ?? SUGGEST_DAILY_DEFAULT,
			suggestDailyDefault: SUGGEST_DAILY_DEFAULT,
			recent: this.suggestions
				.filter((s) => s.botId === botId)
				.slice(0, 20)
				.map((s) =>
					s.status === "open" ? { ...s, expiresAt: s.createdAt + OPEN_TTL } : s,
				),
		};
	}

	/** 「接下来」里的建议：open、Bot 未归档，旧的在前（同服务端）。 */
	upcoming(): Upcoming[] {
		return this.suggestions
			.filter(
				(s) => s.status === "open" && this.deps.botState(s.botId) === "ok",
			)
			.sort((a, b) => a.createdAt - b.createdAt || a.id.localeCompare(b.id))
			.map((s) => ({
				kind: "suggestion",
				botId: s.botId,
				id: s.id,
				name: s.title,
				title: s.title,
				why: s.why,
				ask: s.ask,
				...(s.link ? { link: s.link } : {}),
				...(s.threadId ? { threadId: s.threadId } : {}),
				...(s.projectId ? { projectId: s.projectId } : {}),
				createdAt: s.createdAt,
				expiresAt: s.createdAt + OPEN_TTL,
				kindDetail: s.kind,
			}));
	}

	private changed() {
		this.deps.broadcast({ type: "attention.changed" });
	}

	/** 该 Bot 的主线（助手对话、`main`）。 */
	private mainOf(botId: string): Thread | undefined {
		for (const t of this.deps.threads.values())
			if (
				t.kind === "assistant" &&
				t.main &&
				(t.botId ?? PRIMARY_BOT) === botId
			)
				return t;
		return undefined;
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		const sub =
			/^bots\/([^/]+)\/(patrol|patrol\/run|patrol\/suggest-limit|suggestions\/([^/]+)\/(start|dismiss))$/.exec(
				p,
			);
		if (!sub) return null;
		const botId = decodeURIComponent(sub[1] ?? "");
		const state = this.deps.botState(botId);
		if (!state) return fail(404, "not_found", `no bot ${botId}`);
		const rest = sub[2] ?? "";
		if (rest === "patrol/suggest-limit") {
			if (m !== "PUT") return null;
			if (state === "archived") return fail(409, "bot_archived", "Bot 已归档");
			const b = (await req.json()) as { daily?: unknown };
			if (b.daily === null) this.suggestDaily.delete(botId);
			else if (
				typeof b.daily === "number" &&
				Number.isInteger(b.daily) &&
				b.daily >= 0 &&
				b.daily <= SUGGEST_DAILY_MAX
			)
				this.suggestDaily.set(botId, b.daily);
			else
				return fail(
					400,
					"invalid",
					`daily must be between 0 and ${SUGGEST_DAILY_MAX}`,
				);
			return json(this.view(botId));
		}
		if (rest === "patrol") {
			if (m === "GET") return json(this.view(botId));
			if (m !== "PUT") return null;
			if (state === "archived") return fail(409, "bot_archived", "Bot 已归档");
			const b = (await req.json()) as { on?: unknown };
			if (b.on !== null && typeof b.on !== "boolean")
				return fail(400, "invalid_request", "on 只能是 true、false 或 null");
			if (b.on === null) this.custom.delete(botId);
			else this.custom.set(botId, b.on);
			if (!this.on(botId)) {
				const at = Date.now();
				for (const s of this.suggestions)
					if (
						s.botId === botId &&
						s.status === "open" &&
						s.kind !== "bot" &&
						s.kind !== "recap"
					) {
						s.status = "expired";
						s.resolvedAt = at;
					}
			}
			this.changed();
			return json(this.view(botId));
		}
		if (m !== "POST") return null;
		if (rest === "patrol/run") {
			if (state === "archived") return fail(409, "bot_archived", "Bot 已归档");
			if (!this.on(botId)) return fail(409, "patrol_off", "巡视关着");
			this.lastRun.set(botId, Date.now());
			return json(this.view(botId));
		}
		const sid = decodeURIComponent(sub[3] ?? "");
		const s = this.suggestions.find((x) => x.id === sid && x.botId === botId);
		if (!s) return fail(404, "not_found", `no suggestion ${sid}`);
		if (s.status !== "open")
			return fail(409, "suggestion_resolved", "这条建议已经处理过或过期了");
		s.status = sub[4] === "start" ? "accepted" : "dismissed";
		s.resolvedAt = Date.now();
		if (s.status === "accepted") {
			const main = this.mainOf(botId);
			if (main)
				this.deps.appendAuto(
					main.id,
					`[Oryn suggestion · started by owner] ${s.title}\n${s.ask}`,
				);
		}
		this.changed();
		const { expiresAt: _e, ...out } = s;
		return json(out);
	}
}
