/**
 * mock 的每日回顾（M54，与控制面同形）：`GET / PUT bots/{id}/recap`、`POST bots/{id}/recap/run`。
 * - 默认关、工作日 09:00、时区 Asia/Shanghai；开着时按设置算下次到点（按所选时区的当地时间）。
 * - PUT：时区认不出 → 400 `invalid_timezone`；`minute` 不在 0–1439 或 `days` 不在 1–127 → 400 `invalid`；
 *   已归档的 Bot → 409 `bot_archived`。写入后推 `attention.changed`。
 * - 「现在回顾一次」：mock 里上次回顾之后没有新动静，记一次 `skipped`（`no_activity`），不调模型；同样推 `attention.changed`。
 *   已归档 → 409 `bot_archived`。
 * - 夹具：主 Bot 开着，最近一次是今早送达的那份（与主线里的回顾卡同一份内容），之前有没活动跳过、看过素材没写、
 *   更早送达的各一次；研究员关着，最近一次是连续 5 次没看后的自动暂停。
 */
import type { Schemas } from "../api/client";
import { M44_IDS, M54_RECAP, m54RecapContent, NOW } from "./fixtures";

type Json = Record<string, unknown>;
type Recap = Schemas["BotRecap"];
type Run = Schemas["BotRecapRun"];
type Settings = Schemas["BotRecapInput"];

const PRIMARY_BOT = "bot_primary";
const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** 最多保留的运行数（同服务端） */
const RUNS = 10;

export interface RecapDeps {
	/** 某个 Bot 的状态（`ok` / `archived`；不存在 → undefined） */
	botState(id: string): "ok" | "archived" | undefined;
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

const DEFAULTS: Settings = {
	enabled: false,
	minute: 540,
	days: 31,
	timezone: "Asia/Shanghai",
};

function validZone(tz: string): boolean {
	try {
		new Intl.DateTimeFormat("en", { timeZone: tz });
		return true;
	} catch {
		return false;
	}
}

/** `at` 在时区里的墙上时间比 UTC 快多少毫秒。 */
function zoneOffset(at: number, tz: string): number {
	const parts = new Intl.DateTimeFormat("en-US", {
		timeZone: tz,
		hourCycle: "h23",
		year: "numeric",
		month: "numeric",
		day: "numeric",
		hour: "numeric",
		minute: "numeric",
		second: "numeric",
	}).formatToParts(at);
	const v = (type: string) =>
		Number(parts.find((p) => p.type === type)?.value ?? 0);
	return (
		Date.UTC(
			v("year"),
			v("month") - 1,
			v("day"),
			v("hour"),
			v("minute"),
			v("second"),
		) -
		at +
		(at % 1000)
	);
}

/** 下次到点：从今天起按时区的当地日期找第一个选中的、还没过的那天。 */
function nextAt(s: Settings, now: number): number | undefined {
	if (!s.enabled || s.days === 0) return undefined;
	const offset = zoneOffset(now, s.timezone);
	const local = new Date(now + offset);
	for (let k = 0; k < 8; k++) {
		const day = Date.UTC(
			local.getUTCFullYear(),
			local.getUTCMonth(),
			local.getUTCDate() + k,
		);
		// getUTCDay：周日 = 0；位图周一 = 1 … 周日 = 64
		const bit = 1 << ((new Date(day).getUTCDay() + 6) % 7);
		const at = day + s.minute * 60_000 - offset;
		if ((s.days & bit) !== 0 && at > now) return at;
	}
	return undefined;
}

function fixtureRuns(): Map<string, Run[]> {
	const end = M54_RECAP.windowEnd;
	const base = { botId: PRIMARY_BOT, trigger: "schedule" as const };
	const primary: Run[] = [
		{
			...base,
			id: M54_RECAP.runId,
			windowStart: M54_RECAP.windowStart,
			windowEnd: end,
			status: "delivered",
			content: m54RecapContent(),
			mainMessageId: M54_RECAP.messageId,
			createdAt: end,
			deliveredAt: end + 90_000,
		},
		{
			...base,
			id: "brr_01JDM54RECAP0000000000002",
			windowStart: end - 2 * DAY,
			windowEnd: end - DAY,
			status: "silent",
			createdAt: end - DAY,
		},
		{
			...base,
			id: "brr_01JDM54RECAP0000000000003",
			windowStart: end - 3 * DAY,
			windowEnd: end - 2 * DAY,
			status: "skipped",
			reason: "no_activity",
			createdAt: end - 2 * DAY,
		},
		{
			...base,
			id: "brr_01JDM54RECAP0000000000004",
			windowStart: end - 4 * DAY,
			windowEnd: end - 3 * DAY,
			status: "delivered",
			content: {
				headline: "上周五合了 #138，nightly 连续 3 天全绿。",
				done: [{ text: "#138 文档补充合并了", refs: ["oryn-demo/webapp#138"] }],
			},
			mainMessageId: "mmsg_mock_m54_recap_old",
			createdAt: end - 3 * DAY,
			deliveredAt: end - 3 * DAY + 70_000,
			seenAt: end - 3 * DAY + 2 * HOUR,
		},
	];
	const researcher: Run[] = [
		{
			botId: M44_IDS.researcher,
			trigger: "schedule",
			id: "brr_01JDM54RECAPRESEARCH0001",
			windowStart: NOW - 2 * DAY,
			windowEnd: NOW - DAY,
			status: "skipped",
			reason: "auto_paused",
			createdAt: NOW - DAY,
		},
	];
	return new Map([
		[PRIMARY_BOT, primary],
		[M44_IDS.researcher, researcher],
	]);
}

export class MockRecap {
	private readonly deps: RecapDeps;
	private readonly settings = new Map<string, Settings>([
		[PRIMARY_BOT, { ...DEFAULTS, enabled: true }],
	]);
	private readonly runs = fixtureRuns();
	private seq = 0;

	constructor(deps: RecapDeps) {
		this.deps = deps;
	}

	private view(botId: string): Recap {
		const s = this.settings.get(botId) ?? DEFAULTS;
		const at =
			this.deps.botState(botId) === "ok" ? nextAt(s, Date.now()) : undefined;
		return {
			...s,
			...(at !== undefined ? { nextAt: at } : {}),
			runs: (this.runs.get(botId) ?? []).slice(0, RUNS),
		};
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		const sub = /^bots\/([^/]+)\/recap(\/run)?$/.exec(p);
		if (!sub) return null;
		const botId = decodeURIComponent(sub[1] ?? "");
		const state = this.deps.botState(botId);
		if (!state) return fail(404, "not_found", `no bot ${botId}`);
		if (sub[2]) {
			if (m !== "POST") return null;
			if (state === "archived") return fail(409, "bot_archived", "Bot 已归档");
			const now = Date.now();
			const list = this.runs.get(botId) ?? [];
			const run: Run = {
				id: `brr_mock_${(++this.seq).toString().padStart(4, "0")}`,
				botId,
				trigger: "manual",
				windowStart: list[0]?.windowEnd ?? now - DAY,
				windowEnd: now,
				status: "skipped",
				reason: "no_activity",
				createdAt: now,
			};
			this.runs.set(botId, [run, ...list].slice(0, RUNS));
			this.deps.broadcast({ type: "attention.changed" });
			return json(run);
		}
		if (m === "GET") return json(this.view(botId));
		if (m !== "PUT") return null;
		if (state === "archived") return fail(409, "bot_archived", "Bot 已归档");
		const b = (await req.json()) as Partial<Settings>;
		if (typeof b.timezone !== "string" || !validZone(b.timezone))
			return fail(400, "invalid_timezone", `unknown time zone ${b.timezone}`);
		if (
			typeof b.enabled !== "boolean" ||
			!Number.isInteger(b.minute) ||
			(b.minute ?? -1) < 0 ||
			(b.minute ?? 0) > 1439 ||
			!Number.isInteger(b.days) ||
			(b.days ?? 0) < 1 ||
			(b.days ?? 0) > 127
		)
			return fail(400, "invalid", "minute 或 days 越界");
		this.settings.set(botId, {
			enabled: b.enabled,
			minute: b.minute as number,
			days: b.days as number,
			timezone: b.timezone,
		});
		this.deps.broadcast({ type: "attention.changed" });
		return json(this.view(botId));
	}
}
