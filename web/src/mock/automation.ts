/**
 * mock 后端的 M9 部分：Space、全局助手对话（含 M19 的主线 `GET assistant/main`）、定时（线程内 / 每次新建线程）及其运行记录、
 * 定时的入站 Webhook（M31：开启 / 换新地址 / 签名密钥 / 关闭；不模拟公开的接收端）、操作记录、系统后台作业（M55）、协调宿主状态，
 * 格式与 orynd 一致。`MockServer.handleFetch` 开头先调 `handle`，不归这里的请求返回 null。
 * 协调宿主默认可用；`localStorage["oryn.mock.coordinator"] = "down"` 时模拟不可用（版本钉不符），新建 Space 与助手对话回 409。
 * 预览只认 cron 的数字 / `*` / 区间 / 列表 / 步长（够 mock 用），时区按浏览器本地时间算。
 * 定义版本 `rev` 与 `ifRev` 条件同 orynd（替换、暂停、恢复 +1；版本不符 409 `schedule_conflict`）；定时每次变化经
 * `schedulesChanged` 推送 WS `schedules.changed`。
 */
import type { Schemas, Thread } from "../api/client";
import {
	automationActions,
	coordinatorDown,
	coordinatorStatus,
	M9_IDS,
	scheduleRuns,
	schedules,
	spaceNotes,
	spaceProgress,
	spaces,
	systemJobs,
} from "./fixtures";

type Json = Record<string, unknown>;
type Schedule = Schemas["Schedule"];
type ScheduleInput = Schemas["ScheduleInput"];
type ScheduleRun = Schemas["ScheduleRun"];
type Space = Schemas["Space"];

const MIN = 60_000;

export interface AutomationDeps {
	threads: Map<string, Thread>;
	/** 新线程：登记条目 / 会话状态并推送 index.patch */
	addThread(t: Thread): void;
	upsertThread(t: Thread): void;
	removeThread(id: string): void;
	/** 某个定时的定义或运行记录变了：推送 `schedules.changed` */
	schedulesChanged(scheduleId: string): void;
	/** 某个 Space 的笔记变了：推送 `space_notes.changed` */
	spaceNotesChanged(spaceId: string): void;
	/** 多 Bot（M44）：某个 Bot 的状态（`ok` / `archived`；不存在 → undefined）。缺省只有主 Bot。 */
	botState?(id: string): "ok" | "archived" | undefined;
}

/** 主 Bot 的 id（同 orynd `bots.PrimaryID`）；助手对话与主线都带 `botId`。 */
const PRIMARY_BOT = "bot_primary";

/**
 * `ifRev` 条件（与 `internal/schedule` 的 `PutForThread` / `updateLocked` 相同）：没给不检查；
 * 线程内定时 `0` = 只在线程没有定时时新建。不满足时返回 409。
 */
function revConflict(
	ifRev: number | undefined,
	cur: Schedule | undefined,
): Response | null {
	if (ifRev === undefined) return null;
	if (!cur)
		return ifRev === 0
			? null
			: error(409, "schedule_conflict", "the schedule no longer exists");
	if (ifRev === 0)
		return error(409, "schedule_conflict", "the thread already has a schedule");
	if (cur.rev !== ifRev)
		return error(
			409,
			"schedule_conflict",
			`the schedule changed since it was loaded (rev ${cur.rev})`,
		);
	return null;
}

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

let seq = 0;
function ulid(prefix: string): string {
	seq++;
	return `${prefix}_01JDM${String(seq).padStart(21, "0")}`;
}

function coordinatorDownMocked(): boolean {
	try {
		return globalThis.localStorage?.getItem("oryn.mock.coordinator") === "down";
	} catch {
		return false;
	}
}

// ---------------------------------------------------------------- 时间计算

/** Go 时长串（`30m`、`6h0m0s`）→ 毫秒；不合法为 null。 */
function durationMs(s: string | undefined): number | null {
	if (!s) return null;
	const re = /(\d+)(h|m|s)/g;
	let total = 0;
	let consumed = 0;
	for (const m of s.matchAll(re)) {
		total += Number(m[1]) * (m[2] === "h" ? 3600 : m[2] === "m" ? 60 : 1);
		consumed += m[0].length;
	}
	return consumed === s.length && consumed > 0 ? total * 1000 : null;
}

/** 规范化成 orynd 的时长串（`6h0m0s`）。 */
function normalizeEvery(ms: number): string {
	const sec = Math.round(ms / 1000);
	return `${Math.floor(sec / 3600)}h${Math.floor((sec % 3600) / 60)}m${sec % 60}s`;
}

const MACROS: Record<string, string> = {
	"@hourly": "0 * * * *",
	"@daily": "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly": "0 0 * * 0",
	"@monthly": "0 0 1 * *",
	"@yearly": "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
};

/** cron 一段 → 允许的取值集合；不合法为 null。 */
function field(spec: string, lo: number, hi: number): Set<number> | null {
	const out = new Set<number>();
	for (const part of spec.split(",")) {
		const m = /^(\*|(\d+)(?:-(\d+))?)(?:\/(\d+))?$/.exec(part);
		if (!m) return null;
		const start = m[1] === "*" ? lo : Number(m[2]);
		const end = m[1] === "*" ? hi : m[3] !== undefined ? Number(m[3]) : start;
		const step = m[4] !== undefined ? Number(m[4]) : 1;
		if (start < lo || end > hi || start > end || step < 1) return null;
		for (let v = start; v <= end; v += step) out.add(v);
	}
	return out;
}

/** 接下来至多 `n` 次触发（逐分钟扫描 14 天）；表达式不合法时抛错。 */
function cronNext(expr: string, from: number, n: number): number[] {
	const parts = (MACROS[expr.trim()] ?? expr).trim().split(/\s+/);
	if (parts.length !== 5) throw new Error("cron 须恰好 5 段");
	const [mi, ho, dom, mon, dow] = [
		field(parts[0] ?? "", 0, 59),
		field(parts[1] ?? "", 0, 23),
		field(parts[2] ?? "", 1, 31),
		field(parts[3] ?? "", 1, 12),
		field((parts[4] ?? "").replace(/\b7\b/g, "0"), 0, 6),
	];
	if (!mi || !ho || !dom || !mon || !dow)
		throw new Error(`cron 不合法：${expr}`);
	const out: number[] = [];
	const d = new Date(from);
	d.setSeconds(0, 0);
	for (let i = 0; i < 14 * 24 * 60 && out.length < n; i++) {
		d.setMinutes(d.getMinutes() + 1);
		if (
			mi.has(d.getMinutes()) &&
			ho.has(d.getHours()) &&
			dom.has(d.getDate()) &&
			mon.has(d.getMonth() + 1) &&
			dow.has(d.getDay())
		)
			out.push(d.getTime());
	}
	return out;
}

/** 按时间字段算接下来的触发；不合法时返回错误文字。 */
function nextRuns(b: ScheduleInput, n = 5): number[] | string {
	const now = Date.now();
	const until = (list: number[]) =>
		b.endsAt !== undefined ? list.filter((t) => t <= (b.endsAt ?? 0)) : list;
	if (b.kind === "every") {
		const ms = durationMs(b.every);
		if (ms === null || ms < MIN) return "every 须是 ≥1m 的时长串";
		return until(Array.from({ length: n }, (_, i) => now + ms * (i + 1)));
	}
	if (b.kind === "once") {
		if (b.at === undefined || b.at < now - MIN) return "at 不得早于当前时间";
		return [b.at];
	}
	if (b.kind === "cron") {
		try {
			return until(cronNext(b.cron ?? "", now, n));
		} catch (e) {
			return (e as Error).message;
		}
	}
	// manual：没有时间触发（只由手动或入站 Webhook 触发），不带任何时间字段
	if (b.kind === "manual")
		return b.cron !== undefined ||
			b.every !== undefined ||
			b.at !== undefined ||
			b.endsAt !== undefined
			? "manual 不得带 cron / every / at / endsAt"
			: [];
	return "kind 须为 cron / every / once / manual";
}

// ---------------------------------------------------------------- 状态

export class MockAutomation {
	private readonly deps: AutomationDeps;
	readonly spaces: Space[] = spaces.map((s) => ({ ...s }));
	/** Space 的两份笔记；没有 = 都是空的、修订号 0 */
	readonly spaceNotes = new Map<string, Schemas["SpaceNotes"]>(
		Object.entries(spaceNotes),
	);

	/** 同 orynd：修订号不符 → 409，否则写入、修订号加一并推送。 */
	private writeSpaceNotes(
		id: string,
		cur: Schemas["SpaceNotes"],
		stale: boolean,
		patch: Partial<Schemas["SpaceNotes"]>,
	): Response {
		if (stale) return error(409, "conflict", "the notes changed");
		const next = { ...cur, ...patch };
		this.spaceNotes.set(id, next);
		this.deps.spaceNotesChanged(id);
		return json(next);
	}
	readonly schedules: Schedule[] = schedules.map((s) => ({ ...s }));
	readonly runs = new Map<string, ScheduleRun[]>(
		Object.entries(scheduleRuns).map(([k, v]) => [k, v.map((r) => ({ ...r }))]),
	);
	readonly actions: Schemas["AutomationAction"][] = automationActions.map(
		(a) => ({ ...a }),
	);
	/** 系统后台作业总览（M55，只读） */
	readonly jobs: Schemas["SystemJob"][] = systemJobs.map((j) => ({ ...j }));

	constructor(deps: AutomationDeps) {
		this.deps = deps;
	}

	private coordinator(): Schemas["CoordinatorStatus"] {
		return coordinatorDownMocked() ? coordinatorDown : coordinatorStatus;
	}

	/** 新建一个挂在协调 orb 上的协调对话线程。 */
	private coordinatorThread(
		kind: "space" | "assistant",
		title: string,
		extra: Partial<Thread> = {},
	): Thread {
		const now = Date.now();
		const t: Thread = {
			id: `T-mock-coord-${(++seq).toString(16)}`,
			title,
			titleSource: "auto",
			state: "idle",
			stateChangedAt: now,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: now,
			updatedAt: now,
			kind,
			orbId: M9_IDS.coordOrb,
			...extra,
		};
		this.deps.addThread(t);
		return t;
	}

	private setThreadSummary(threadId: string) {
		const t = this.deps.threads.get(threadId);
		// 主线可有多条提醒，线程摘要里不带 schedule（同 orynd）
		if (!t || t.main) return;
		const s = this.schedules.find(
			(x) => x.mode === "thread" && x.threadId === threadId,
		);
		const { schedule: _, ...rest } = t;
		this.deps.upsertThread(
			s
				? {
						...rest,
						schedule: {
							enabled: s.enabled,
							...(s.nextRunAt !== undefined ? { nextRunAt: s.nextRunAt } : {}),
						},
					}
				: rest,
		);
	}

	/** 请求体 → 定义（新建或替换）；不合法时返回错误响应。 */
	private build(
		b: ScheduleInput,
		existing: Schedule | undefined,
		forceThread?: string,
	): Schedule | Response {
		const mode = forceThread ? "thread" : (existing?.mode ?? b.mode);
		if (mode !== "thread" && mode !== "new_thread")
			return error(400, "invalid_schedule", "mode 须为 thread / new_thread");
		const threadId = forceThread ?? existing?.threadId ?? b.threadId;
		if (mode === "thread" && !threadId)
			return error(400, "invalid_schedule", "thread 模式须给 threadId");
		if (existing && b.mode && b.mode !== existing.mode)
			return error(400, "invalid_schedule", "mode 不可改");
		if (
			existing &&
			mode === "new_thread" &&
			b.projectId !== undefined &&
			b.projectId !== existing.projectId
		)
			return error(400, "invalid_schedule", "projectId 不可改");
		const name = (b.name ?? "").trim();
		if (mode === "new_thread" && !name)
			return error(400, "invalid_schedule", "new_thread 模式须给 name");
		if (mode === "thread" && b.handToAssistant)
			return error(
				400,
				"invalid_schedule",
				"handToAssistant 只用于 new_thread 模式",
			);
		if (mode === "thread" && b.kind === "manual")
			return error(400, "invalid_schedule", "manual 只用于 new_thread 模式");
		// 所属 Bot（M44）：thread 模式取目标线程所属的 Bot；new_thread 省略时新建归主 Bot、编辑沿用原值，
		// 指向不存在或已归档的 Bot → 400 invalid_request（同服务端）
		let botId = existing?.botId ?? PRIMARY_BOT;
		if (mode === "thread") {
			const th = threadId ? this.deps.threads.get(threadId) : undefined;
			botId =
				th?.kind === "assistant" ? (th.botId ?? PRIMARY_BOT) : PRIMARY_BOT;
		} else if (b.botId !== undefined) {
			const state =
				b.botId === PRIMARY_BOT ? "ok" : this.deps.botState?.(b.botId);
			if (state !== "ok")
				return error(
					400,
					"invalid_request",
					state ? `bot ${b.botId} is archived` : `no bot ${b.botId}`,
				);
			botId = b.botId;
		}
		if (mode === "new_thread" && b.role?.trim() && b.model)
			return error(400, "invalid_schedule", "role 与 model 只能给一个");
		if (!b.prompt?.trim())
			return error(400, "invalid_schedule", "prompt 不能为空");
		if (b.gate) {
			// 按契约（openapi `ScheduleGate`）：host 可选（省略 = 控制面本机的沙箱），给了不能是空白；
			// command 必填、至多 8000 字；超时 1–600 秒的整数
			const to = b.gate.timeoutSeconds;
			if (b.gate.host !== undefined && !b.gate.host.trim())
				return error(400, "invalid_schedule", "gate.host 给了就不能是空白");
			if (!b.gate.command?.trim() || b.gate.command.length > 8000)
				return error(400, "invalid_schedule", "gate.command 须为 1–8000 字");
			if (to !== undefined && (!Number.isInteger(to) || to < 1 || to > 600))
				return error(
					400,
					"invalid_schedule",
					"gate.timeoutSeconds 须为 1–600 的整数",
				);
		}
		if (mode === "thread") {
			const t = threadId ? this.deps.threads.get(threadId) : undefined;
			if (!t) return error(404, "not_found", "thread");
			if (t.archivedAt) return error(409, "thread_archived", "thread archived");
			if (t.main) {
				// 主线上的提醒：名字必填、在主线内唯一，新建时至多 50 条（同 orynd 的 checkMainSchedule）
				if (!name)
					return error(400, "invalid_schedule", "主线上的提醒须给 name");
				const mine = this.schedules.filter(
					(s) => s.threadId === t.id && s.id !== existing?.id,
				);
				if (mine.some((s) => s.name === name))
					return error(409, "schedule_name_taken", `主线上已有提醒「${name}」`);
				if (!existing && mine.length >= 50)
					return error(409, "schedule_limit", "主线至多 50 条提醒");
			}
		}
		const projectId =
			mode === "new_thread"
				? (existing?.projectId ?? b.projectId ?? undefined)
				: undefined;
		if (
			mode === "new_thread" &&
			this.schedules.some(
				(s) =>
					s.id !== existing?.id &&
					s.mode === "new_thread" &&
					(s.projectId ?? null) === (projectId ?? null) &&
					s.name === name,
			)
		)
			return error(409, "schedule_name_taken", `已有同名定时「${name}」`);
		const next = nextRuns(b);
		if (typeof next === "string") return error(400, "invalid_schedule", next);
		const enabled = b.enabled !== false;
		const now = Date.now();
		const every = b.kind === "every" ? durationMs(b.every) : null;
		const s: Schedule = {
			id: existing?.id ?? ulid("sch"),
			mode,
			...(threadId && mode === "thread" ? { threadId } : {}),
			...(projectId ? { projectId } : {}),
			...((existing?.spaceId ?? b.spaceId)
				? { spaceId: existing?.spaceId ?? b.spaceId }
				: {}),
			name,
			kind: b.kind,
			...(b.kind === "cron" ? { cron: b.cron?.trim() } : {}),
			...(every !== null ? { every: normalizeEvery(every) } : {}),
			...(b.kind === "once" ? { at: b.at } : {}),
			timezone: b.timezone || "UTC",
			...(b.endsAt !== undefined ? { endsAt: b.endsAt } : {}),
			prompt: b.prompt,
			enabled,
			...(mode === "new_thread" && b.role?.trim()
				? { role: b.role.trim() }
				: {}),
			...(mode === "new_thread" && b.model ? { model: b.model } : {}),
			...(mode === "new_thread" && b.thinkingLevel
				? { thinkingLevel: b.thinkingLevel }
				: {}),
			...(mode === "new_thread" && b.provider ? { provider: b.provider } : {}),
			...(mode === "new_thread" && b.orbType ? { orbType: b.orbType } : {}),
			overlap: mode === "new_thread" ? (b.overlap ?? "skip") : "skip",
			keepLast: mode === "new_thread" ? (b.keepLast ?? 5) : 5,
			handToAssistant:
				mode === "new_thread"
					? (b.handToAssistant ?? existing?.handToAssistant ?? false)
					: false,
			botId,
			// 整份替换：请求里没有 gate 即去掉
			...(b.gate ? { gate: { ...b.gate } } : {}),
			...(enabled ? {} : { pausedReason: "user" as const }),
			...(enabled && next[0] !== undefined ? { nextRunAt: next[0] } : {}),
			...(existing?.lastRunAt !== undefined
				? { lastRunAt: existing.lastRunAt }
				: {}),
			runCount: existing?.runCount ?? 0,
			failures: 0,
			createdBy: existing?.createdBy ?? "user",
			createdAt: existing?.createdAt ?? now,
			updatedAt: now,
			...(existing?.lastRun ? { lastRun: existing.lastRun } : {}),
			// 入站 Webhook 单独管理（`PUT/DELETE schedules/{id}/webhook`），替换定义时保留
			...(existing?.webhook ? { webhook: existing.webhook } : {}),
			openRuns: existing?.openRuns ?? 0,
			rev: existing ? existing.rev + 1 : 1,
		};
		return s;
	}

	private save(s: Schedule) {
		const i = this.schedules.findIndex((x) => x.id === s.id);
		if (i >= 0) this.schedules[i] = s;
		else this.schedules.push(s);
		if (s.mode === "thread" && s.threadId) this.setThreadSummary(s.threadId);
		this.deps.schedulesChanged(s.id);
	}

	private remove(s: Schedule) {
		const i = this.schedules.findIndex((x) => x.id === s.id);
		if (i >= 0) this.schedules.splice(i, 1);
		this.runs.delete(s.id);
		if (s.mode === "thread" && s.threadId) this.setThreadSummary(s.threadId);
		this.deps.schedulesChanged(s.id);
	}

	/**
	 * 入站 Webhook（M31）：`PUT` 没有时新建、`rotateKey` 换新密钥（都回一次性的完整地址 `url`），`secret` 省略 = 保留、
	 * 空串 = 去掉签名；`DELETE` 幂等关闭。只用于 `new_thread`。Webhook 单独存放，不改定义版本 `rev`（同 orynd）。
	 */
	private webhook(s: Schedule, m: string, url: URL, b: Json): Response {
		if (m === "DELETE") {
			if (s.webhook) {
				const { webhook: _, ...rest } = s;
				this.save(rest);
			}
			return new Response(null, { status: 204 });
		}
		if (m !== "PUT") return error(405, "method_not_allowed", m);
		if (s.mode !== "new_thread")
			return error(400, "invalid_schedule", "Webhook 只用于 new_thread 定时");
		const secret = typeof b.secret === "string" ? b.secret : undefined;
		if (secret !== undefined && secret.length > 256)
			return error(400, "invalid_request", "secret 至多 256 个字符");
		const now = Date.now();
		const cur = s.webhook;
		const rotate = !cur || b.rotateKey === true;
		const webhook: Schemas["ScheduleWebhook"] = {
			hasSecret:
				secret === undefined ? (cur?.hasSecret ?? false) : secret !== "",
			createdAt: cur?.createdAt ?? now,
			rotatedAt: rotate ? now : (cur?.rotatedAt ?? now),
			...(cur?.lastCalledAt !== undefined
				? { lastCalledAt: cur.lastCalledAt }
				: {}),
		};
		this.save({ ...s, webhook });
		const key = `owh_${crypto.randomUUID().replaceAll("-", "")}`;
		return json({
			webhook,
			...(rotate ? { url: `${url.origin}/api/v1/public/hooks/${key}` } : {}),
		});
	}

	/** 立即运行：`new_thread` 建一个运行线程（带 `scheduleRun`），`thread` 只记一条运行。 */
	private runNow(s: Schedule): Response {
		const busy =
			s.openRuns > 0 && (s.mode === "thread" || s.overlap === "skip");
		if (busy) return error(409, "schedule_busy", "上一次运行还没结束");
		const now = Date.now();
		const n = s.runCount + 1;
		let threadId = s.mode === "thread" ? s.threadId : undefined;
		if (s.mode === "new_thread") {
			const d = new Date(now);
			const pad = (v: number) => String(v).padStart(2, "0");
			const t: Thread = {
				id: `T-mock-run-${(++seq).toString(16)}`,
				title: `${s.name} · ${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`,
				titleSource: "auto",
				state: "working",
				stateChangedAt: now,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: now,
				updatedAt: now,
				lastMessageAt: now,
				...(s.projectId ? { projectId: s.projectId } : {}),
				...(s.spaceId ? { spaceId: s.spaceId } : {}),
				scheduleRun: { scheduleId: s.id, run: n },
			};
			this.deps.addThread(t);
			threadId = t.id;
		}
		const r: ScheduleRun = {
			id: ulid("srn"),
			scheduleId: s.id,
			...(threadId ? { threadId } : {}),
			trigger: "manual",
			scheduledFor: now,
			missed: 0,
			startedAt: now,
			deliveredAt: now,
			status: "running",
		};
		this.runs.set(s.id, [r, ...(this.runs.get(s.id) ?? [])]);
		this.save({
			...s,
			runCount: n,
			lastRunAt: now,
			lastRun: r,
			openRuns: s.openRuns + 1,
		});
		return json(r);
	}

	async handle(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		const body = async (): Promise<Json> => {
			try {
				return (await req.json()) as Json;
			} catch {
				return {};
			}
		};
		if (p === "coordinator" && m === "GET") return json(this.coordinator());
		if (p === "automation/jobs" && m === "GET")
			return json({ jobs: this.jobs });
		if (p === "automation/actions" && m === "GET") {
			const limit = Number(url.searchParams.get("limit") ?? 50);
			const thread = url.searchParams.get("thread");
			const list = this.actions.filter(
				(a) =>
					!thread || a.actorThreadId === thread || a.targetThreadId === thread,
			);
			return json({ actions: list.slice(0, limit) });
		}
		if (p === "assistant/conversations" && m === "POST") {
			const c = this.coordinator();
			if (!c.available)
				return error(409, "coordinator_unavailable", c.reason ?? "unavailable");
			const b = await body();
			const botId =
				typeof b.botId === "string" && b.botId ? b.botId : PRIMARY_BOT;
			const state = botId === PRIMARY_BOT ? "ok" : this.deps.botState?.(botId);
			if (!state) return error(404, "not_found", `no bot ${botId}`);
			if (state === "archived")
				return error(400, "invalid_request", `bot ${botId} is archived`);
			return json(
				{
					thread: this.coordinatorThread("assistant", "新对话", { botId }),
				},
				201,
			);
		}
		const botMain = /^bots\/([^/]+)\/main$/.exec(p);
		if ((p === "assistant/main" || botMain) && m === "GET") {
			// 同 orynd 的 EnsureMain：每个 Bot 一条，有则返回，没有则在协调宿主可用时新建（主线由夹具预置）
			const botId = botMain
				? decodeURIComponent(botMain[1] ?? "")
				: PRIMARY_BOT;
			if (botId !== PRIMARY_BOT && !this.deps.botState?.(botId))
				return error(404, "not_found", `no bot ${botId}`);
			for (const t of this.deps.threads.values())
				if (t.main && (t.botId ?? PRIMARY_BOT) === botId)
					return json({ thread: t });
			const c = this.coordinator();
			if (!c.available)
				return error(409, "coordinator_unavailable", c.reason ?? "unavailable");
			return json({
				thread: this.coordinatorThread("assistant", "Main", {
					main: true,
					titleSource: "user",
					botId,
				}),
			});
		}
		if (p === "spaces") {
			if (m === "GET") {
				const archived = url.searchParams.get("archived") === "true";
				return json({
					spaces: this.spaces
						.filter((s) => Boolean(s.archivedAt) === archived)
						.sort((a, b) => a.name.localeCompare(b.name)),
				});
			}
			if (m === "POST") {
				const b = (await body()) as Schemas["SpaceCreate"];
				const c = this.coordinator();
				if (!c.available)
					return error(
						409,
						"coordinator_unavailable",
						c.reason ?? "unavailable",
					);
				const name = (b.name ?? "").trim();
				if (!name) return error(400, "invalid_request", "name 不能为空");
				if (this.spaces.some((s) => s.name === name))
					return error(409, "space_name_taken", `已有同名空间「${name}」`);
				const id = ulid("spc");
				const chat = this.coordinatorThread("space", name, {
					spaceId: id,
					...(b.projectId ? { projectId: b.projectId } : {}),
				});
				const now = Date.now();
				const s: Space = {
					id,
					name,
					goal: b.goal ?? "",
					...(b.icon ? { icon: b.icon } : {}),
					...(b.projectId ? { projectId: b.projectId } : {}),
					notifyLevel: "important",
					reviewMode: "off",
					threadId: chat.id,
					createdAt: now,
					updatedAt: now,
				};
				this.spaces.push(s);
				return json(s, 201);
			}
		}
		const notesMatch =
			/^spaces\/([^/]+)\/notes(?:\/(owner|coordinator))?$/.exec(p);
		if (notesMatch) {
			const id = notesMatch[1] ?? "";
			if (!this.spaces.some((s) => s.id === id))
				return error(404, "space_not_found", "space");
			const cur = this.spaceNotes.get(id) ?? {
				ownerNotes: "",
				ownerRevision: 0,
				notes: "",
				notesRevision: 0,
			};
			if (!notesMatch[2] && m === "GET") return json(cur);
			if (notesMatch[2] === "owner" && m === "PUT") {
				const b = (await body()) as Schemas["SpaceOwnerNotesInput"];
				return this.writeSpaceNotes(
					id,
					cur,
					b.baseRevision !== cur.ownerRevision,
					{
						ownerNotes: b.text.trim(),
						ownerRevision: cur.ownerRevision + 1,
						ownerUpdatedAt: Date.now(),
					},
				);
			}
			if (notesMatch[2] === "coordinator" && m === "DELETE")
				return this.writeSpaceNotes(
					id,
					cur,
					Number(url.searchParams.get("baseRevision")) !== cur.notesRevision,
					{
						notes: "",
						notesRevision: cur.notesRevision + 1,
						notesUpdatedAt: Date.now(),
					},
				);
		}
		const spaceMatch = /^spaces\/([^/]+)(\/progress)?$/.exec(p);
		if (spaceMatch) {
			const i = this.spaces.findIndex((s) => s.id === spaceMatch[1]);
			const cur = this.spaces[i];
			if (!cur) return error(404, "space_not_found", "space");
			if (spaceMatch[2]) {
				const days = Number(url.searchParams.get("days") ?? 30);
				return json({ days: spaceProgress(days) });
			}
			if (m === "PATCH") {
				const b = (await body()) as Schemas["SpacePatch"];
				const next: Space = { ...cur, updatedAt: Date.now() };
				if (typeof b.name === "string") next.name = b.name.trim();
				if (typeof b.goal === "string") next.goal = b.goal;
				if (b.notifyLevel) next.notifyLevel = b.notifyLevel;
				if (b.reviewMode) next.reviewMode = b.reviewMode;
				if (b.icon !== undefined) next.icon = b.icon || undefined;
				if (b.projectId !== undefined) {
					if (b.projectId) next.projectId = b.projectId;
					else delete next.projectId;
				}
				if (b.archived !== undefined)
					next.archivedAt = b.archived ? Date.now() : undefined;
				this.spaces[i] = next;
				const chat = this.deps.threads.get(cur.threadId);
				if (chat)
					this.deps.upsertThread({
						...chat,
						title: next.name,
						archivedAt: next.archivedAt,
					});
				return json(next);
			}
			if (m === "DELETE") {
				this.spaces.splice(i, 1);
				this.deps.removeThread(cur.threadId);
				for (const t of [...this.deps.threads.values()])
					if (t.spaceId === cur.id) {
						const { spaceId: _, ...rest } = t;
						this.deps.upsertThread(rest);
					}
				for (const s of this.schedules)
					if (s.spaceId === cur.id) delete s.spaceId;
				return new Response(null, { status: 204 });
			}
			return json(cur);
		}
		if (p === "schedules/preview" && m === "POST") {
			const next = nextRuns((await body()) as ScheduleInput);
			return typeof next === "string"
				? error(400, "invalid_schedule", next)
				: json({ next });
		}
		if (p === "schedules") {
			if (m === "GET") {
				const q = url.searchParams;
				const mode = q.get("mode");
				const project = q.get("project");
				const space = q.get("space");
				const thread = q.get("thread");
				const spaceThreads = new Set(
					[...this.deps.threads.values()]
						.filter((t) => space && t.spaceId === space)
						.map((t) => t.id),
				);
				return json({
					schedules: this.schedules.filter(
						(s) =>
							(!mode || s.mode === mode) &&
							(!project ||
								(project === "none"
									? s.mode === "new_thread" && !s.projectId
									: s.projectId === project)) &&
							(!space ||
								s.spaceId === space ||
								(s.threadId !== undefined && spaceThreads.has(s.threadId))) &&
							(!thread || s.threadId === thread),
					),
				});
			}
			if (m === "POST") {
				const b = (await body()) as ScheduleInput;
				if (!b.mode) return error(400, "invalid_schedule", "必须给 mode");
				if (
					b.mode === "thread" &&
					!(b.threadId && this.deps.threads.get(b.threadId)?.main) &&
					this.schedules.some((s) => s.threadId === b.threadId)
				)
					return error(409, "conflict", "该线程已有定时");
				const s = this.build(b, undefined);
				if (s instanceof Response) return s;
				this.save(s);
				return json(s, 201);
			}
		}
		const threadSchedule = /^threads\/([^/]+)\/schedule$/.exec(p);
		if (threadSchedule) {
			const threadId = threadSchedule[1] ?? "";
			if (this.deps.threads.get(threadId)?.main)
				return error(
					409,
					"conflict",
					"主线可有多条提醒，须按 id 经 /schedules 管理",
				);
			const cur = this.schedules.find(
				(s) => s.mode === "thread" && s.threadId === threadId,
			);
			if (m === "PUT") {
				const b = (await body()) as ScheduleInput;
				const stale = revConflict(b.ifRev, cur);
				if (stale) return stale;
				const s = this.build(b, cur, threadId);
				if (s instanceof Response) return s;
				this.save(s);
				return json(s);
			}
			if (!cur) return error(404, "schedule_not_found", "schedule");
			if (m === "DELETE") {
				this.remove(cur);
				return new Response(null, { status: 204 });
			}
			return json(cur);
		}
		const one =
			/^schedules\/([^/]+)(?:\/(pause|resume|run|runs|webhook))?$/.exec(p);
		if (one) {
			const cur = this.schedules.find((s) => s.id === one[1]);
			if (!cur) return error(404, "schedule_not_found", "schedule");
			const action = one[2];
			if (action === "runs") {
				const limit = Number(url.searchParams.get("limit") ?? 20);
				return json({ runs: (this.runs.get(cur.id) ?? []).slice(0, limit) });
			}
			if (action === "run") return this.runNow(cur);
			if (action === "webhook") return this.webhook(cur, m, url, await body());
			if (action === "pause") {
				const { nextRunAt: _, ...rest } = cur;
				const next: Schedule = {
					...rest,
					enabled: false,
					pausedReason: "user",
					updatedAt: Date.now(),
					rev: cur.rev + 1,
				};
				this.save(next);
				return json(next);
			}
			if (action === "resume") {
				const at = nextRuns({ ...cur, prompt: cur.prompt });
				// manual 没有下次运行，恢复后照样只等手动或 Webhook 触发
				if (
					typeof at === "string" ||
					(at.length === 0 && cur.kind !== "manual")
				)
					return error(400, "invalid_schedule", "已结束的定时不能恢复");
				const { pausedReason: _, ...rest } = cur;
				const next: Schedule = {
					...rest,
					enabled: true,
					failures: 0,
					...(at[0] !== undefined ? { nextRunAt: at[0] } : {}),
					updatedAt: Date.now(),
					rev: cur.rev + 1,
				};
				this.save(next);
				return json(next);
			}
			if (m === "PUT") {
				const b = (await body()) as ScheduleInput;
				const stale = revConflict(b.ifRev, cur);
				if (stale) return stale;
				const s = this.build(b, cur);
				if (s instanceof Response) return s;
				this.save(s);
				return json(s);
			}
			if (m === "DELETE") {
				this.remove(cur);
				return new Response(null, { status: 204 });
			}
			return json(cur);
		}
		return null;
	}
}
